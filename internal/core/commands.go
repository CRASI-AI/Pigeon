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
	active, err := h.DeviceActive(ctx, deviceID)
	if err != nil {
		return protocol.CommandResponse{}, protocol.E(protocol.CodeUnavailable, "device state unavailable")
	}
	if !active {
		return protocol.CommandResponse{}, protocol.E(protocol.CodeUnauthenticated, "device is not active")
	}
	h.cmdMu.Lock()
	defer h.cmdMu.Unlock()
	switch cmd.Action {
	case protocol.CommandCreateMission:
		return h.commandCreateMission(ctx, deviceID, cmd)
	case protocol.CommandPost:
		return h.commandPost(ctx, deviceID, cmd)
	case protocol.CommandDispatch:
		return h.commandDispatch(ctx, deviceID, cmd)
	case protocol.CommandDecide:
		return h.commandDecide(ctx, deviceID, cmd)
	case protocol.CommandRearm:
		return h.commandRearm(ctx, deviceID, cmd)
	case protocol.CommandArchiveMission:
		return h.commandArchiveMission(ctx, deviceID, cmd)
	case protocol.CommandDeleteMission:
		return h.commandDeleteMission(ctx, deviceID, cmd)
	case protocol.CommandUpsertRole:
		return h.commandUpsertRole(ctx, deviceID, cmd)
	case protocol.CommandDeleteRole:
		return h.commandDeleteRole(ctx, deviceID, cmd)
	default:
		return protocol.CommandResponse{}, protocol.E(protocol.CodeUnsupported, "unsupported command action")
	}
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
	hash, pe := commandRequestHash(cmd)
	if pe != nil {
		return protocol.CommandResponse{}, pe
	}
	slot := cmd.Slot
	if slot == "" {
		slot = "executor"
	}
	if !localSlotRE.MatchString(slot) {
		return protocol.CommandResponse{}, protocol.E(protocol.CodeInvalidArgument, "slot is invalid")
	}
	objective := cmd.ObjectiveRef
	if objective == "" {
		objective = "objective:dispatch"
	}
	if !protocol.IsSafeRef(objective, 256) {
		return protocol.CommandResponse{}, protocol.E(protocol.CodeInvalidArgument, "objective_ref is invalid")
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
		runID, err := idOrError("run")
		if err != nil {
			return err
		}
		intentOpID, err := idOrError("op")
		if err != nil {
			return err
		}
		msgID, err := idOrError("msg")
		if err != nil {
			return err
		}
		limits, pe := resolveLimits(nil)
		if pe != nil {
			return pe
		}
		run := store.Run{
			ID: runID, MissionID: m.ID, PolicyRef: "core/0.1", ScopeRef: "scope:local",
			BaselineRef: "baseline:local", Epoch: ctrl.Epoch, LimitsJSON: encodeLimits(limits),
			State: "active", Rev: 1, CreatedAt: now,
		}
		if err := q.InsertRun(ctx, run); err != nil {
			return err
		}
		runEvt := &store.Event{
			MissionID: m.ID, Kind: "run.created", EntityRef: runID, EntityRev: 1,
			ProjectionJSON: string(marshalRaw(runView(run))), At: now,
		}
		if err := q.AppendEvent(ctx, runEvt); err != nil {
			return err
		}
		// A dispatch records intent only. Wave 2 never triggers a downstream
		// Harness Adapter; the queued operation is the future handoff point.
		intentResult := map[string]any{"run_id": runID, "state": "queued", "slot": slot, "objective_ref": objective}
		if err := q.InsertOperation(ctx, store.Operation{
			ID: intentOpID, PrincipalID: principal, MsgID: "dispatch:" + cmd.MsgID,
			RequestHash: hash, Kind: "dispatch", RunID: runID, Epoch: ctrl.Epoch,
			PayloadJSON: string(marshalRaw(map[string]any{"slot": slot, "objective_ref": objective})),
			ResultJSON:  string(marshalRaw(intentResult)), State: "queued", Rev: 1,
			CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return err
		}
		if err := q.InsertMessage(ctx, store.Message{
			ID: msgID, MissionID: m.ID, RunID: runID, AuthorID: principal, Kind: "command.dispatch",
			BodyJSON: string(marshalRaw(map[string]any{
				"run_id": runID, "operation_id": intentOpID, "slot": slot, "objective_ref": objective,
			})), OpID: intentOpID, CreatedAt: now,
		}); err != nil {
			return err
		}
		evt := &store.Event{
			MissionID: m.ID, Kind: "dispatch.recorded", EntityRef: runID, EntityRev: 1, OpID: intentOpID,
			ProjectionJSON: string(marshalRaw(map[string]any{
				"run_id": runID, "operation_id": intentOpID, "slot": slot,
				"objective_ref": objective, "state": "queued",
			})), At: now,
		}
		if err := q.AppendEvent(ctx, evt); err != nil {
			return err
		}
		m.Rev++
		m.UpdatedAt = now
		if err := q.SaveMission(ctx, m); err != nil {
			return err
		}
		resp := commandOK(cmd, intentResult, evt.Seq, false)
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

func (h *Hub) commandDecide(ctx context.Context, deviceID string, cmd protocol.DeviceCommand) (protocol.CommandResponse, error) {
	stopped := false
	if err := h.st.Read(ctx, func(q *store.Queries) error {
		ctrl, e := q.GetControl(ctx)
		if e != nil {
			return e
		}
		stopped = ctrl.Stopped
		return nil
	}); err != nil {
		return protocol.CommandResponse{}, protocol.E(protocol.CodeUnavailable, "control state unavailable")
	}
	if stopped {
		return protocol.CommandResponse{}, protocol.E(protocol.CodeStopped, "hub is stopped")
	}
	principal := "device:" + deviceID
	in := DecideInput{
		MsgID: cmd.MsgID, GateID: cmd.GateID, ExpectedRev: cmd.ExpectedRev, Subject: cmd.Subject,
		Decision: cmd.Decision, ReplyText: cmd.ReplyText, SelectedOption: cmd.SelectedOption,
		DeciderID: principal,
	}
	replay := false
	if in.MsgID != "" {
		if _, pe := decideRequestHash(in); pe == nil {
			_ = h.st.Read(ctx, func(q *store.Queries) error {
				_, found, pe := decideReplay(ctx, q, principal, in.MsgID, mustDecideHash(in))
				if pe == nil && found {
					replay = true
				}
				return nil
			})
		}
	}
	gv, err := h.decideAs(ctx, in, principal)
	if err != nil {
		return protocol.CommandResponse{}, err
	}
	seq := h.gateDecisionEventSeq(ctx, store.Gate{ID: gv.GateID, Rev: gv.Rev})
	return commandOK(cmd, gv, seq, replay), nil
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
	err := h.st.Write(ctx, func(q *store.Queries) error {
		ctrl, err := q.GetControl(ctx)
		if err != nil {
			return protocol.E(protocol.CodeUnavailable, "control state unavailable")
		}
		if r, ok, pe := h.commandReplayTx(ctx, q, principal, cmd, hash); pe != nil {
			return pe
		} else if ok {
			out = r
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
	h.failClosed.Store(false)
	h.notify.Broadcast()
	return out, nil
}
