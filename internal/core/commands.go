package core

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

func commandRequestHash(cmd protocol.DeviceCommand) (string, *protocol.Error) {
	b, err := json.Marshal(cmd)
	if err != nil {
		return "", protocol.E(protocol.CodeInvalidArgument, "command cannot be canonicalized")
	}
	canon, pe := protocol.CanonicalJSON(b)
	if pe != nil {
		return "", pe
	}
	return protocol.SHA256Hex(canon), nil
}

func commandOK(cmd protocol.DeviceCommand, result any, seq int64, replay bool) protocol.CommandResponse {
	res, _ := json.Marshal(result)
	return protocol.CommandResponse{
		V: protocol.Version, MsgID: cmd.MsgID, Status: protocol.StatusOK,
		Result: res, EventSeq: seq, Replay: replay,
	}
}

func commandError(err error) protocol.CommandResponse {
	pe := publicError(err)
	return protocol.CommandResponse{
		V: protocol.Version, Status: protocol.StatusError, Error: pe,
	}
}

// commandReplayTx checks the unified (device principal, msg_id) idempotency
// record. Same digest returns the stored receipt; a different digest or a
// different action is ID_CONFLICT.
func (h *Hub) commandReplayTx(ctx context.Context, q *store.Queries, principalID string, cmd protocol.DeviceCommand, requestHash string) (protocol.CommandResponse, bool, *protocol.Error) {
	op, err := q.GetOperationByMsg(ctx, principalID, cmd.MsgID)
	if errors.Is(err, store.ErrNotFound) {
		return protocol.CommandResponse{}, false, nil
	}
	if err != nil {
		return protocol.CommandResponse{}, false, protocol.E(protocol.CodeUnavailable, "command idempotency lookup failed")
	}
	if op.Kind != cmd.Action || op.RequestHash != requestHash {
		return protocol.CommandResponse{}, false, protocol.E(protocol.CodeIDConflict, "msg_id was already used with a different request")
	}
	var cached protocol.CommandResponse
	if err := json.Unmarshal([]byte(op.ResultJSON), &cached); err != nil {
		return protocol.CommandResponse{}, false, protocol.E(protocol.CodeInternal, "stored command receipt is unreadable")
	}
	cached.Replay = true
	return cached, true, nil
}

func (h *Hub) insertCommandOpTx(ctx context.Context, q *store.Queries, principalID string, cmd protocol.DeviceCommand, requestHash string, epoch int64, resp protocol.CommandResponse, now int64) error {
	opID, err := idOrError("op")
	if err != nil {
		return err
	}
	payload, _ := json.Marshal(cmd)
	resJSON, _ := json.Marshal(resp)
	return q.InsertOperation(ctx, store.Operation{
		ID: opID, PrincipalID: principalID, MsgID: cmd.MsgID, RequestHash: requestHash,
		Kind: cmd.Action, Depth: 0, Epoch: epoch, PayloadJSON: string(payload),
		ResultJSON: string(resJSON), State: "completed", Rev: 1, CreatedAt: now, UpdatedAt: now,
	})
}

// HandleDeviceCommand is the single mutation router for paired clients. It is
// serialized in-process, enforces optimistic revisions, and shares one
// (device principal, msg_id) idempotency namespace across all actions.
func (h *Hub) HandleDeviceCommand(ctx context.Context, deviceID string, cmd protocol.DeviceCommand) (protocol.CommandResponse, error) {
	if cmd.V != "" && cmd.V != protocol.Version {
		return protocol.CommandResponse{}, protocol.E(protocol.CodeInvalidArgument, "unsupported protocol version")
	}
	if !protocol.IsSafeRef(cmd.MsgID, 128) {
		return protocol.CommandResponse{}, protocol.E(protocol.CodeInvalidArgument, "msg_id is required")
	}
	if !protocol.ValidCommandAction(cmd.Action) {
		return protocol.CommandResponse{}, protocol.E(protocol.CodeUnsupported, "unsupported command action")
	}
	if cmd.ExpectedRev < 0 {
		return protocol.CommandResponse{}, protocol.E(protocol.CodeInvalidArgument, "expected_rev must be non-negative")
	}
	// A fail-closed hub refuses every device command except the rearm that
	// clears the latch (rearm still enforces its own epoch/rev validation).
	if cmd.Action != protocol.CommandRearm {
		if pe := h.failClosedStopped(); pe != nil {
			return protocol.CommandResponse{}, pe
		}
	}
	active, err := h.DeviceActive(ctx, deviceID)
	if err != nil {
		return protocol.CommandResponse{}, protocol.E(protocol.CodeUnavailable, "device state unavailable")
	}
	if !active {
		return protocol.CommandResponse{}, protocol.E(protocol.CodeUnauthenticated, "device is not active")
	}
	h.cmdMu.Lock()
	defer h.cmdMu.Unlock()
	var (
		resp protocol.CommandResponse
		cerr error
	)
	switch cmd.Action {
	case protocol.CommandCreateMission:
		resp, cerr = h.commandCreateMission(ctx, deviceID, cmd)
	case protocol.CommandRenameMission:
		resp, cerr = h.commandRenameMission(ctx, deviceID, cmd)
	case protocol.CommandPost:
		resp, cerr = h.commandPost(ctx, deviceID, cmd)
	case protocol.CommandDispatch:
		resp, cerr = h.commandDispatch(ctx, deviceID, cmd)
	case protocol.CommandDecide:
		resp, cerr = h.commandDecide(ctx, deviceID, cmd)
	case protocol.CommandRearm:
		resp, cerr = h.commandRearm(ctx, deviceID, cmd)
	case protocol.CommandArchiveMission:
		resp, cerr = h.commandArchiveMission(ctx, deviceID, cmd)
	case protocol.CommandDeleteMission:
		resp, cerr = h.commandDeleteMission(ctx, deviceID, cmd)
	case protocol.CommandUpsertRole:
		resp, cerr = h.commandUpsertRole(ctx, deviceID, cmd)
	case protocol.CommandDeleteRole:
		resp, cerr = h.commandDeleteRole(ctx, deviceID, cmd)
	case protocol.CommandUpsertWorkspace:
		resp, cerr = h.commandUpsertWorkspace(ctx, deviceID, cmd)
	case protocol.CommandDeleteWorkspace:
		resp, cerr = h.commandDeleteWorkspace(ctx, deviceID, cmd)
	case protocol.CommandBindSession:
		resp, cerr = h.commandBindSession(ctx, deviceID, cmd)
	case protocol.CommandUnbindSession:
		resp, cerr = h.commandUnbindSession(ctx, deviceID, cmd)
	default:
		return protocol.CommandResponse{}, protocol.E(protocol.CodeUnsupported, "unsupported command action")
	}
	if cerr == nil && (cmd.Action == protocol.CommandArchiveMission || cmd.Action == protocol.CommandDeleteMission) && cmd.MissionID != "" {
		h.fireMissionEnded(cmd.MissionID)
	}
	return resp, cerr
}

func (h *Hub) commandCreateMission(ctx context.Context, deviceID string, cmd protocol.DeviceCommand) (protocol.CommandResponse, error) {
	if cmd.ExpectedRev != 0 {
		return protocol.CommandResponse{}, protocol.E(protocol.CodeStaleRev, "create_mission requires expected_rev 0")
	}
	hash, pe := commandRequestHash(cmd)
	if pe != nil {
		return protocol.CommandResponse{}, pe
	}
	title := strings.TrimSpace(cmd.Title)
	if !protocol.IsSafeRef(title, 256) || !protocol.IsSafeRef(cmd.WorkspaceKey, 256) {
		return protocol.CommandResponse{}, protocol.E(protocol.CodeInvalidArgument, "title and workspace_key are required")
	}
	template := cmd.TemplateRef
	if template == "" {
		template = "core/0.1"
	}
	if !protocol.IsSafeRef(template, 256) {
		return protocol.CommandResponse{}, protocol.E(protocol.CodeInvalidArgument, "template_ref is invalid")
	}
	principal := "device:" + deviceID
	var out protocol.CommandResponse
	err := h.st.Write(ctx, func(q *store.Queries) error {
		ctrl, err := q.GetControl(ctx)
		if err != nil {
			return protocol.E(protocol.CodeUnavailable, "control state unavailable")
		}
		if ctrl.Stopped {
			return protocol.E(protocol.CodeStopped, "hub is stopped")
		}
		if r, ok, pe := h.commandReplayTx(ctx, q, principal, cmd, hash); pe != nil {
			return pe
		} else if ok {
			out = r
			return nil
		}
		id, err := idOrError("mis")
		if err != nil {
			return err
		}
		now := h.nowMS()
		m := store.Mission{
			ID: id, Title: title, WorkspaceKey: cmd.WorkspaceKey, TemplateRef: template,
			LedgerRev: 0, State: "active", Rev: 1, CreatedAt: now, UpdatedAt: now,
		}
		if err := q.InsertMission(ctx, m); err != nil {
			return err
		}
		evt := &store.Event{
			MissionID: m.ID, Kind: "mission.created", EntityRef: m.ID, EntityRev: m.Rev,
			ProjectionJSON: string(marshalRaw(map[string]any{
				"title": m.Title, "workspace_key": m.WorkspaceKey, "template_ref": m.TemplateRef,
			})), At: now,
		}
		if err := q.AppendEvent(ctx, evt); err != nil {
			return err
		}
		resp := commandOK(cmd, missionView(m), evt.Seq, false)
		if err := h.insertCommandOpTx(ctx, q, principal, cmd, hash, ctrl.Epoch, resp, now); err != nil {
			return err
		}
		out = resp
		return nil
	})
	if err != nil {
		return protocol.CommandResponse{}, err
	}
	h.notify.Broadcast()
	return out, nil
}

// commandBindSession is a pure control-plane mount: it makes one discovered
// native session the active observation target of a mission seat. It never
// fires a dispatch hook, starts a process, or sends anything to an engine.
func (h *Hub) commandBindSession(ctx context.Context, deviceID string, cmd protocol.DeviceCommand) (protocol.CommandResponse, error) {
	if !protocol.IsSafeRef(cmd.MissionID, 128) {
		return protocol.CommandResponse{}, protocol.E(protocol.CodeInvalidArgument, "mission_id is required")
	}
	if !protocol.ValidSlot(cmd.Slot) {
		return protocol.CommandResponse{}, protocol.E(protocol.CodeInvalidArgument, "slot is invalid")
	}
	if !protocol.ValidNativeSessionRef(cmd.NativeRef) {
		return protocol.CommandResponse{}, protocol.E(protocol.CodeInvalidArgument, "native_ref is required and must not contain a path separator")
	}
	hash, pe := commandRequestHash(cmd)
	if pe != nil {
		return protocol.CommandResponse{}, pe
	}
	principal := "device:" + deviceID
	var out protocol.CommandResponse
	err := h.st.Write(ctx, func(q *store.Queries) error {
		ctrl, err := q.GetControl(ctx)
		if err != nil {
			return protocol.E(protocol.CodeUnavailable, "control state unavailable")
		}
		if ctrl.Stopped {
			return protocol.E(protocol.CodeStopped, "hub is stopped")
		}
		if r, ok, pe := h.commandReplayTx(ctx, q, principal, cmd, hash); pe != nil {
			return pe
		} else if ok {
			out = r
			return nil
		}
		m, err := q.GetMission(ctx, cmd.MissionID)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.E(protocol.CodeNotFound, "mission not found")
		}
		if err != nil {
			return err
		}
		if m.State == "archived" {
			return protocol.E(protocol.CodeDenied, "mission is archived")
		}
		if m.Rev != cmd.ExpectedRev {
			return protocol.E(protocol.CodeStaleRev, "mission revision is stale")
		}
		now := h.nowMS()
		if err := q.DeactivateSlotSessions(ctx, m.ID, cmd.Slot, now); err != nil {
			return err
		}
		actor := executionActorID(m.ID, cmd.Slot)
		var sess store.Session
		existing, existingErr := q.GetSessionByActorNative(ctx, actor, cmd.NativeRef)
		switch {
		case existingErr == nil:
			sess = existing
			sess.Active = true
			sess.ActorID = actor
			sess.BindingRef = m.WorkspaceKey
			sess.NativeRef = cmd.NativeRef
			sess.State = "idle"
			sess.RunID = ""
			sess.ActiveTurnID = ""
			sess.Rev++
			sess.UpdatedAt = now
			if err := q.SaveSession(ctx, sess); err != nil {
				return err
			}
		case errors.Is(existingErr, store.ErrNotFound):
			generation, err := q.NextSessionGeneration(ctx, m.ID, cmd.Slot)
			if err != nil {
				return err
			}
			sessionID, err := idOrError("ses")
			if err != nil {
				return protocol.E(protocol.CodeInternal, "session id could not be generated")
			}
			sess = store.Session{
				ID: sessionID, MissionID: m.ID, Slot: cmd.Slot, Generation: generation,
				Active: true, ActorID: actor, BindingRef: m.WorkspaceKey,
				NativeRef: cmd.NativeRef, State: "idle", Rev: 1, UpdatedAt: now,
			}
			if err := q.InsertSession(ctx, sess); err != nil {
				return err
			}
		default:
			return existingErr
		}
		m.Rev++
		m.UpdatedAt = now
		if err := q.SaveMission(ctx, m); err != nil {
			return err
		}
		view := sessionSnapshotView(sess)
		// Preserve every existing SessionSnapshot field at the projection's
		// top level and add the mission revision the session event advanced.
		projection := struct {
			protocol.SessionSnapshot
			MissionRev int64 `json:"mission_rev"`
		}{SessionSnapshot: view, MissionRev: m.Rev}
		evt := &store.Event{
			MissionID: m.ID, Kind: "session.attached", EntityRef: sess.ID, EntityRev: sess.Rev,
			ProjectionJSON: string(marshalRaw(projection)), At: now,
		}
		if err := q.AppendEvent(ctx, evt); err != nil {
			return err
		}
		resp := commandOK(cmd, view, evt.Seq, false)
		if err := h.insertCommandOpTx(ctx, q, principal, cmd, hash, ctrl.Epoch, resp, now); err != nil {
			return err
		}
		out = resp
		return nil
	})
	if err != nil {
		return protocol.CommandResponse{}, err
	}
	h.notify.Broadcast()
	return out, nil
}

// commandUnbindSession is a pure control-plane detach: it retires the active
// session of one mission role so the next dispatch starts a fresh native
// session. It is engine-neutral, never fires a dispatch hook, never starts a
// process, and never sends anything to an engine.
func (h *Hub) commandUnbindSession(ctx context.Context, deviceID string, cmd protocol.DeviceCommand) (protocol.CommandResponse, error) {
	if !protocol.IsSafeRef(cmd.MissionID, 128) {
		return protocol.CommandResponse{}, protocol.E(protocol.CodeInvalidArgument, "mission_id is required")
	}
	if !protocol.ValidSlot(cmd.Slot) {
		return protocol.CommandResponse{}, protocol.E(protocol.CodeInvalidArgument, "slot is invalid")
	}
	hash, pe := commandRequestHash(cmd)
	if pe != nil {
		return protocol.CommandResponse{}, pe
	}
	principal := "device:" + deviceID
	var out protocol.CommandResponse
	err := h.st.Write(ctx, func(q *store.Queries) error {
		ctrl, err := q.GetControl(ctx)
		if err != nil {
			return protocol.E(protocol.CodeUnavailable, "control state unavailable")
		}
		if ctrl.Stopped {
			return protocol.E(protocol.CodeStopped, "hub is stopped")
		}
		if r, ok, pe := h.commandReplayTx(ctx, q, principal, cmd, hash); pe != nil {
			return pe
		} else if ok {
			out = r
			return nil
		}
		m, err := q.GetMission(ctx, cmd.MissionID)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.E(protocol.CodeNotFound, "mission not found")
		}
		if err != nil {
			return err
		}
		if m.State == "archived" {
			return protocol.E(protocol.CodeDenied, "mission is archived")
		}
		if m.Rev != cmd.ExpectedRev {
			return protocol.E(protocol.CodeStaleRev, "mission revision is stale")
		}
		now := h.nowMS()
		if err := q.DeactivateSlotSessions(ctx, m.ID, cmd.Slot, now); err != nil {
			return err
		}
		m.Rev++
		m.UpdatedAt = now
		if err := q.SaveMission(ctx, m); err != nil {
			return err
		}
		// The command receipt keeps its exact legacy shape; only the broadcast
		// event projection adds the advanced mission revision.
		legacy := map[string]any{
			"mission_id": m.ID, "slot": cmd.Slot, "detached": true, "rev": m.Rev,
		}
		projection := map[string]any{
			"mission_id": m.ID, "slot": cmd.Slot, "detached": true, "rev": m.Rev,
			"mission_rev": m.Rev,
		}
		evt := &store.Event{
			MissionID: m.ID, Kind: "session.detached", EntityRef: m.ID, EntityRev: m.Rev,
			ProjectionJSON: string(marshalRaw(projection)), At: now,
		}
		if err := q.AppendEvent(ctx, evt); err != nil {
			return err
		}
		resp := commandOK(cmd, legacy, evt.Seq, false)
		if err := h.insertCommandOpTx(ctx, q, principal, cmd, hash, ctrl.Epoch, resp, now); err != nil {
			return err
		}
		out = resp
		return nil
	})
	if err != nil {
		return protocol.CommandResponse{}, err
	}
	h.notify.Broadcast()
	return out, nil
}

func (h *Hub) commandPost(ctx context.Context, deviceID string, cmd protocol.DeviceCommand) (protocol.CommandResponse, error) {
	hash, pe := commandRequestHash(cmd)
	if pe != nil {
		return protocol.CommandResponse{}, pe
	}
	principal := "device:" + deviceID
	var out protocol.CommandResponse
	err := h.st.Write(ctx, func(q *store.Queries) error {
		ctrl, err := q.GetControl(ctx)
		if err != nil {
			return protocol.E(protocol.CodeUnavailable, "control state unavailable")
		}
		if ctrl.Stopped {
			return protocol.E(protocol.CodeStopped, "hub is stopped")
		}
		if r, ok, pe := h.commandReplayTx(ctx, q, principal, cmd, hash); pe != nil {
			return pe
		} else if ok {
			out = r
			return nil
		}
		now := h.nowMS()
		res, pe := h.postMessageTx(ctx, q, PostMessageInput{
			MissionID: cmd.MissionID, AuthorID: principal, Text: cmd.Text, ExpectedRev: cmd.ExpectedRev,
		}, now)
		if pe != nil {
			return pe
		}
		resp := commandOK(cmd, res, res.EventSeq, false)
		if err := h.insertCommandOpTx(ctx, q, principal, cmd, hash, ctrl.Epoch, resp, now); err != nil {
			return err
		}
		out = resp
		return nil
	})
	if err != nil {
		return protocol.CommandResponse{}, err
	}
	h.notify.Broadcast()
	return out, nil
}

func (h *Hub) commandDispatch(ctx context.Context, deviceID string, cmd protocol.DeviceCommand) (protocol.CommandResponse, error) {
	return h.dispatchCommand(ctx, deviceID, cmd)
}

func (h *Hub) commandDecide(ctx context.Context, deviceID string, cmd protocol.DeviceCommand) (protocol.CommandResponse, error) {
	return h.decideCommand(ctx, deviceID, cmd)
}

func mustDecideHash(in DecideInput) string {
	h, _ := decideRequestHash(in)
	return h
}

func (h *Hub) commandRearm(ctx context.Context, deviceID string, cmd protocol.DeviceCommand) (protocol.CommandResponse, error) {
	hash, pe := commandRequestHash(cmd)
	if pe != nil {
		return protocol.CommandResponse{}, pe
	}
	if cmd.ExpectedEpoch < 1 {
		return protocol.CommandResponse{}, protocol.E(protocol.CodeInvalidArgument, "expected_epoch is required")
	}
	principal := "device:" + deviceID
	var out protocol.CommandResponse
	replay := false
	err := h.st.Write(ctx, func(q *store.Queries) error {
		ctrl, err := q.GetControl(ctx)
		if err != nil {
			return protocol.E(protocol.CodeUnavailable, "control state unavailable")
		}
		if r, ok, pe := h.commandReplayTx(ctx, q, principal, cmd, hash); pe != nil {
			return pe
		} else if ok {
			out = r
			replay = true
			return nil
		}
		if ctrl.Rev != cmd.ExpectedRev {
			return protocol.E(protocol.CodeStaleRev, "control revision is stale")
		}
		if ctrl.Epoch != cmd.ExpectedEpoch {
			return protocol.E(protocol.CodeStaleEpoch, "rearm requires the current epoch")
		}
		now := h.nowMS()
		view := controlView(ctrl, 0)
		if ctrl.Stopped {
			ctrl.Stopped = false
			ctrl.Rev++
			if err := q.SaveControl(ctx, ctrl); err != nil {
				return err
			}
			evt := &store.Event{
				Kind: "control.rearmed", EntityRef: "control:global", EntityRev: ctrl.Rev,
				ProjectionJSON: string(marshalRaw(map[string]any{
					"stopped": false, "epoch": ctrl.Epoch, "rev": ctrl.Rev,
				})), At: now,
			}
			if err := q.AppendEvent(ctx, evt); err != nil {
				return err
			}
			view = controlView(ctrl, evt.Seq)
		}
		resp := commandOK(cmd, view, view.EventSeq, false)
		if err := h.insertCommandOpTx(ctx, q, principal, cmd, hash, ctrl.Epoch, resp, now); err != nil {
			return err
		}
		out = resp
		return nil
	})
	if err != nil {
		return protocol.CommandResponse{}, err
	}
	// Only a fresh (non-replay) rearm that committed may clear the fail-closed
	// latch. Replaying an old rearm receipt must never re-enable execution.
	if !replay {
		h.failClosed.Store(false)
	}
	h.notify.Broadcast()
	return out, nil
}
