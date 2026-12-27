package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

const (
	maxDispatchPromptBytes = 32 << 10
	maxWorkspaceExtraPaths = 32
	maxWorkspaceHints      = 16
	defaultWorkspacePerm   = protocol.WorkspacePermissionReadOnly
)

// DispatchHook receives one committed dispatch job that is ready to leave the
// Hub. StopHook cancels every in-flight job after a committed global stop.
// MissionEndedHook cancels jobs for one archived or deleted mission.
type DispatchHook = func(protocol.DispatchJob)
type StopHook = func()
type MissionEndedHook = func(missionID string)

func (h *Hub) SetDispatchHook(fn DispatchHook) {
	h.dispatchHookMu.Lock()
	h.dispatchHook = fn
	h.dispatchHookMu.Unlock()
}

func (h *Hub) SetStopHook(fn StopHook) {
	h.stopHookMu.Lock()
	h.stopHook = fn
	h.stopHookMu.Unlock()
}

func (h *Hub) SetMissionEndedHook(fn MissionEndedHook) {
	h.missionEndedMu.Lock()
	h.missionEndedHook = fn
	h.missionEndedMu.Unlock()
}

func (h *Hub) hasDispatchHook() bool {
	h.dispatchHookMu.Lock()
	defer h.dispatchHookMu.Unlock()
	return h.dispatchHook != nil
}

func (h *Hub) fireDispatch(job protocol.DispatchJob) {
	if strings.TrimSpace(job.Prompt) == "" {
		return
	}
	h.dispatchHookMu.Lock()
	fn := h.dispatchHook
	h.dispatchHookMu.Unlock()
	if fn == nil {
		return
	}
	go func() {
		defer func() { _ = recover() }()
		fn(job)
	}()
}

func (h *Hub) fireStopHook() {
	h.stopHookMu.Lock()
	fn := h.stopHook
	h.stopHookMu.Unlock()
	if fn == nil {
		return
	}
	defer func() { _ = recover() }()
	fn()
}

func (h *Hub) fireMissionEnded(missionID string) {
	if missionID == "" {
		return
	}
	h.missionEndedMu.Lock()
	fn := h.missionEndedHook
	h.missionEndedMu.Unlock()
	if fn == nil {
		return
	}
	go func() {
		defer func() { _ = recover() }()
		fn(missionID)
	}()
}

// --- Workspace bindings ----------------------------------------------------

func workspaceBindingView(b store.WorkspaceBinding) (protocol.WorkspaceBinding, *protocol.Error) {
	extra := make([]string, 0)
	if strings.TrimSpace(b.ExtraPathsJSON) != "" {
		if err := json.Unmarshal([]byte(b.ExtraPathsJSON), &extra); err != nil {
			return protocol.WorkspaceBinding{}, protocol.E(protocol.CodeInternal, "workspace binding extra_paths are unreadable")
		}
	}
	if extra == nil {
		extra = make([]string, 0)
	}
	hints := make(map[string]string)
	if strings.TrimSpace(b.ProviderHintsJSON) != "" {
		if err := json.Unmarshal([]byte(b.ProviderHintsJSON), &hints); err != nil {
			return protocol.WorkspaceBinding{}, protocol.E(protocol.CodeInternal, "workspace binding provider_hints are unreadable")
		}
	}
	if hints == nil {
		hints = make(map[string]string)
	}
	perm := strings.TrimSpace(b.DefaultPermission)
	if !protocol.ValidWorkspacePermission(perm) {
		perm = defaultWorkspacePerm
	}
	return protocol.WorkspaceBinding{
		WorkspaceKey: b.WorkspaceKey, PrimaryPath: b.PrimaryPath, ExtraPaths: extra,
		ProviderHints: hints, DefaultPermission: perm, Rev: b.Rev,
		CreatedAt: nowRFC(b.CreatedAt), UpdatedAt: nowRFC(b.UpdatedAt),
	}, nil
}

func existingDirectory(path, label string) (string, *protocol.Error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" || !filepath.IsAbs(trimmed) {
		return "", protocol.E(protocol.CodeInvalidArgument, label+" must be a non-empty absolute path")
	}
	clean := filepath.Clean(trimmed)
	info, err := os.Stat(clean)
	if err != nil || !info.IsDir() {
		return "", protocol.E(protocol.CodeInvalidArgument, label+" must be an existing directory")
	}
	return clean, nil
}

func normalizeWorkspaceInput(primary string, extras []string, hints map[string]string, permission string) (
	string, []string, map[string]string, string, *protocol.Error) {
	primaryPath, pe := existingDirectory(primary, "primary_path")
	if pe != nil {
		return "", nil, nil, "", pe
	}
	if len(extras) > maxWorkspaceExtraPaths {
		return "", nil, nil, "", protocol.E(protocol.CodeInvalidArgument, "too many extra_paths")
	}
	seen := map[string]struct{}{primaryPath: {}}
	cleanExtras := make([]string, 0, len(extras))
	for _, raw := range extras {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		path, err := existingDirectory(raw, "extra_paths")
		if err != nil {
			return "", nil, nil, "", err
		}
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		cleanExtras = append(cleanExtras, path)
	}
	if len(hints) > maxWorkspaceHints {
		return "", nil, nil, "", protocol.E(protocol.CodeInvalidArgument, "too many provider_hints")
	}
	cleanHints := make(map[string]string, len(hints))
	for key, raw := range hints {
		k := strings.TrimSpace(key)
		v := strings.TrimSpace(raw)
		if k == "" || v == "" {
			continue
		}
		if !protocol.IsSafeRef(k, 64) || !protocol.IsSafeRef(v, 256) {
			return "", nil, nil, "", protocol.E(protocol.CodeInvalidArgument, "provider_hints keys and values must be short safe references")
		}
		cleanHints[k] = v
	}
	perm := strings.TrimSpace(permission)
	if perm == "" {
		perm = defaultWorkspacePerm
	}
	if !protocol.ValidWorkspacePermission(perm) {
		return "", nil, nil, "", protocol.E(protocol.CodeInvalidArgument, "workspace default_permission must be readonly or workspace")
	}
	return primaryPath, cleanExtras, cleanHints, perm, nil
}

// GetWorkspaceBinding returns the neutral, authenticated control-plane view of
// one local project binding.
func (h *Hub) GetWorkspaceBinding(ctx context.Context, key string) (protocol.WorkspaceBinding, error) {
	if !protocol.ValidWorkspaceKey(key) {
		return protocol.WorkspaceBinding{}, protocol.E(protocol.CodeInvalidArgument, "workspace_key is invalid")
	}
	var row store.WorkspaceBinding
	err := h.st.Read(ctx, func(q *store.Queries) error {
		var e error
		row, e = q.GetWorkspaceBinding(ctx, key)
		return e
	})
	if errors.Is(err, store.ErrNotFound) {
		return protocol.WorkspaceBinding{}, protocol.E(protocol.CodeNotFound, "workspace binding not found")
	}
	if err != nil {
		return protocol.WorkspaceBinding{}, protocol.E(protocol.CodeUnavailable, "workspace binding unavailable")
	}
	view, pe := workspaceBindingView(row)
	if pe != nil {
		return protocol.WorkspaceBinding{}, pe
	}
	return view, nil
}

// ListWorkspaceBindings returns every binding in lexical key order.
func (h *Hub) ListWorkspaceBindings(ctx context.Context) ([]protocol.WorkspaceBinding, error) {
	var rows []store.WorkspaceBinding
	err := h.st.Read(ctx, func(q *store.Queries) error {
		var e error
		rows, e = q.ListWorkspaceBindings(ctx)
		return e
	})
	if err != nil {
		return nil, protocol.E(protocol.CodeUnavailable, "workspace bindings unavailable")
	}
	out := make([]protocol.WorkspaceBinding, 0, len(rows))
	for _, row := range rows {
		view, pe := workspaceBindingView(row)
		if pe != nil {
			return nil, pe
		}
		out = append(out, view)
	}
	return out, nil
}

func (h *Hub) commandUpsertWorkspace(ctx context.Context, deviceID string, cmd protocol.DeviceCommand) (protocol.CommandResponse, error) {
	if !protocol.ValidWorkspaceKey(cmd.WorkspaceKey) {
		return protocol.CommandResponse{}, protocol.E(protocol.CodeInvalidArgument, "workspace_key is invalid")
	}
	primary, extras, hints, permission, pe := normalizeWorkspaceInput(
		cmd.WorkspacePrimaryPath, cmd.WorkspaceExtraPaths, cmd.WorkspaceProviderHints,
		cmd.WorkspaceDefaultPermission,
	)
	if pe != nil {
		return protocol.CommandResponse{}, pe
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
		current, err := q.GetWorkspaceBinding(ctx, cmd.WorkspaceKey)
		exists := err == nil
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		now := h.nowMS()
		row := store.WorkspaceBinding{
			WorkspaceKey: cmd.WorkspaceKey, PrimaryPath: primary,
			DefaultPermission: permission, CreatedAt: now, UpdatedAt: now,
		}
		extraJSON, _ := json.Marshal(extras)
		hintsJSON, _ := json.Marshal(hints)
		row.ExtraPathsJSON = string(extraJSON)
		row.ProviderHintsJSON = string(hintsJSON)
		if exists {
			if cmd.ExpectedRev != current.Rev {
				return protocol.E(protocol.CodeStaleRev, "workspace revision is stale")
			}
			row.Rev = current.Rev + 1
			row.CreatedAt = current.CreatedAt
			if err := q.SaveWorkspaceBinding(ctx, row); err != nil {
				return err
			}
		} else {
			if cmd.ExpectedRev != 0 {
				return protocol.E(protocol.CodeStaleRev, "creating a workspace binding requires expected_rev 0")
			}
			row.Rev = 1
			if err := q.InsertWorkspaceBinding(ctx, row); err != nil {
				return err
			}
		}
		view, pe := workspaceBindingView(row)
		if pe != nil {
			return pe
		}
		evt := &store.Event{
			Kind: "workspace.upserted", EntityRef: row.WorkspaceKey, EntityRev: row.Rev,
			ProjectionJSON: string(marshalRaw(view)), At: now,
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

func (h *Hub) commandDeleteWorkspace(ctx context.Context, deviceID string, cmd protocol.DeviceCommand) (protocol.CommandResponse, error) {
	if !protocol.ValidWorkspaceKey(cmd.WorkspaceKey) {
		return protocol.CommandResponse{}, protocol.E(protocol.CodeInvalidArgument, "workspace_key is invalid")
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
		current, err := q.GetWorkspaceBinding(ctx, cmd.WorkspaceKey)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.E(protocol.CodeNotFound, "workspace binding not found")
		}
		if err != nil {
			return err
		}
		if cmd.ExpectedRev != current.Rev {
			return protocol.E(protocol.CodeStaleRev, "workspace revision is stale")
		}
		if err := q.DeleteWorkspaceBinding(ctx, cmd.WorkspaceKey); err != nil {
			return err
		}
		now := h.nowMS()
		rev := current.Rev + 1
		result := map[string]any{"workspace_key": cmd.WorkspaceKey, "rev": rev, "deleted": true}
		evt := &store.Event{
			Kind: "workspace.deleted", EntityRef: cmd.WorkspaceKey, EntityRev: rev,
			ProjectionJSON: string(marshalRaw(result)), At: now,
		}
		if err := q.AppendEvent(ctx, evt); err != nil {
			return err
		}
		resp := commandOK(cmd, result, evt.Seq, false)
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

// --- Dispatch and one-shot elevation --------------------------------------

type elevatedDispatchPayload struct {
	gatePayload
	DispatchKind   string               `json:"dispatch_kind"`
	TargetSlot     string               `json:"target_slot"`
	PermissionTier string               `json:"permission_tier"`
	TaskSummary    string               `json:"task_summary"`
	SessionRef     string               `json:"session_ref"`
	Job            protocol.DispatchJob `json:"job"`
}

func normalizeDispatchPermission(raw string) (string, *protocol.Error) {
	permission := strings.ToLower(strings.TrimSpace(raw))
	if permission == "" {
		permission = "readonly"
	}
	switch permission {
	case "readonly", "workspace", "elevated_once":
		return permission, nil
	default:
		return "", protocol.E(protocol.CodeInvalidArgument, "permission_tier must be readonly, workspace, or elevated_once")
	}
}

func summarizeText(raw string, max int) string {
	value := strings.TrimSpace(strings.Join(strings.Fields(raw), " "))
	if max <= 0 || utf8.RuneCountInString(value) <= max {
		return value
	}
	runes := []rune(value)
	return string(runes[:max]) + "…"
}

func truncatedUTF8(raw string, maxBytes int) string {
	if maxBytes <= 0 || len(raw) <= maxBytes {
		return raw
	}
	raw = raw[:maxBytes]
	for len(raw) > 0 && !utf8.ValidString(raw) {
		raw = raw[:len(raw)-1]
	}
	return raw
}

func redactedSessionRef(nativeRef string) string {
	value := strings.TrimSpace(nativeRef)
	if value == "" {
		return "new"
	}
	value = strings.TrimPrefix(value, "session-")
	if len(value) > 12 {
		value = value[:12]
	}
	if value == "" {
		return "new"
	}
	return value
}

func parseElevatedDispatchPayload(g store.Gate) (protocol.DispatchJob, bool) {
	if g.Kind != "risk" {
		return protocol.DispatchJob{}, false
	}
	var p elevatedDispatchPayload
	if err := json.Unmarshal([]byte(g.PayloadJSON), &p); err != nil {
		return protocol.DispatchJob{}, false
	}
	if p.DispatchKind != "elevated_dispatch" || p.Job.MissionID == "" || p.Job.RunID == "" {
		return protocol.DispatchJob{}, false
	}
	return p.Job, true
}

func dispatchStateFor(permission, prompt string, hasHook bool) string {
	if permission == "elevated_once" {
		return "pending_approval"
	}
	if strings.TrimSpace(prompt) != "" && hasHook {
		return "dispatched"
	}
	return "queued"
}

func (h *Hub) dispatchCommand(ctx context.Context, deviceID string, cmd protocol.DeviceCommand) (protocol.CommandResponse, error) {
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
	permission, pe := normalizeDispatchPermission(cmd.PermissionTier)
	if pe != nil {
		return protocol.CommandResponse{}, pe
	}
	prompt := cmd.Text
	if len(prompt) > maxDispatchPromptBytes {
		return protocol.CommandResponse{}, protocol.E(protocol.CodeInvalidArgument, "text is too long")
	}
	if cmd.NativeRef != "" && !protocol.IsSafeRef(cmd.NativeRef, 256) {
		return protocol.CommandResponse{}, protocol.E(protocol.CodeInvalidArgument, "native_ref is invalid")
	}
	if permission == "elevated_once" && strings.TrimSpace(prompt) == "" {
		return protocol.CommandResponse{}, protocol.E(protocol.CodeInvalidArgument, "elevated_once requires a non-empty task prompt")
	}
	providerOverride := strings.ToLower(strings.TrimSpace(cmd.ProviderKind))
	if providerOverride != "" && !roleEnginePattern.MatchString(providerOverride) {
		return protocol.CommandResponse{}, protocol.E(protocol.CodeInvalidArgument, "provider_kind is invalid")
	}
	var suppliedBinding *protocol.WorkspaceBinding
	if strings.TrimSpace(cmd.WorkspacePrimaryPath) != "" {
		primary, extras, hints, defPermission, err := normalizeWorkspaceInput(
			cmd.WorkspacePrimaryPath, cmd.WorkspaceExtraPaths, cmd.WorkspaceProviderHints,
			cmd.WorkspaceDefaultPermission,
		)
		if err != nil {
			return protocol.CommandResponse{}, err
		}
		suppliedBinding = &protocol.WorkspaceBinding{
			WorkspaceKey: cmd.WorkspaceKey, PrimaryPath: primary, ExtraPaths: extras,
			ProviderHints: hints, DefaultPermission: defPermission, Rev: 1,
		}
	}
	principal := "device:" + deviceID
	var out protocol.CommandResponse
	var job *protocol.DispatchJob
	var gateEvent *protocol.EventView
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
		binding, bindingFound, bindingErr := h.dispatchWorkspaceBindingTx(ctx, q, m, suppliedBinding, now)
		if bindingErr != nil {
			return bindingErr
		}
		if permission == "elevated_once" && !bindingFound {
			return protocol.E(protocol.CodeInvalidArgument, "workspace binding is required for elevated_once dispatch")
		}
		provider := providerOverride
		if provider == "" {
			if role, roleErr := q.GetRole(ctx, slot); roleErr == nil {
				provider = strings.ToLower(strings.TrimSpace(role.ProviderKind))
			} else if !errors.Is(roleErr, store.ErrNotFound) {
				return roleErr
			}
		}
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
		limits, limitErr := resolveLimits(nil)
		if limitErr != nil {
			return limitErr
		}
		run := store.Run{
			ID: runID, MissionID: m.ID, PolicyRef: "core/0.1", ScopeRef: "scope:local",
			BaselineRef: "baseline:local", Epoch: ctrl.Epoch, LimitsJSON: encodeLimits(limits),
			State: "active", Rev: 1, CreatedAt: now,
		}
		if err := q.InsertRun(ctx, run); err != nil {
			return err
		}
		if err := q.AppendEvent(ctx, &store.Event{
			MissionID: m.ID, Kind: "run.created", EntityRef: runID, EntityRev: 1,
			ProjectionJSON: string(marshalRaw(runView(run))), At: now,
		}); err != nil {
			return err
		}
		state := dispatchStateFor(permission, prompt, h.hasDispatchHook())
		currentJob := protocol.DispatchJob{
			MissionID: m.ID, RunID: runID, OperationID: intentOpID, Slot: slot,
			ProviderKind: provider, WorkspaceKey: m.WorkspaceKey, Permission: permission,
			Prompt: prompt, NativeSessionID: cmd.NativeRef, ObjectiveRef: objective,
		}
		gateID := ""
		var gate store.Gate
		if permission == "elevated_once" {
			gateID, err = idOrError("gate")
			if err != nil {
				return err
			}
			currentJob.GateID = gateID
			expiresAt := now + h.opts.GateTTL.Milliseconds()
			intentKey := "elevated_dispatch:" + cmd.MsgID
			subject, se := canonicalSHA(map[string]any{
				"mission_id": m.ID, "run_id": runID, "slot": slot,
				"permission_tier": permission, "prompt_digest": protocol.SHA256Hex([]byte(prompt)),
				"native_ref": cmd.NativeRef, "epoch": ctrl.Epoch, "expires_at": expiresAt,
			})
			if se != nil {
				return se
			}
			question := fmt.Sprintf("批准将本次任务单次提权给「%s」执行？", slot)
			reason := "该权限仅对这一次任务生效，执行结束或失败后立即释放，不会常驻高权限。"
			payload := elevatedDispatchPayload{
				gatePayload: gatePayload{
					Question: question, Reason: reason, ProposalRef: "dispatch:" + intentOpID,
				},
				DispatchKind: "elevated_dispatch", TargetSlot: slot, PermissionTier: permission,
				TaskSummary: summarizeText(prompt, 200), SessionRef: redactedSessionRef(cmd.NativeRef),
				Job: currentJob,
			}
			gate = store.Gate{
				ID: gateID, MissionID: m.ID, RunID: runID, Kind: "risk", IntentKey: intentKey,
				SubjectHash: subject, PayloadJSON: string(marshalRaw(payload)), State: "pending_human",
				ExpiresAt: expiresAt, Rev: 1, CreatedAt: now, UpdatedAt: now,
			}
			if err := q.InsertGate(ctx, gate); err != nil {
				return err
			}
		}
		intentResult := map[string]any{
			"run_id": runID, "state": state, "slot": slot, "objective_ref": objective,
			"permission_tier": permission, "provider_kind": provider, "workspace_key": m.WorkspaceKey,
		}
		if gateID != "" {
			intentResult["gate_id"] = gateID
		}
		opState := "queued"
		if permission == "elevated_once" {
			opState = "pending_human"
		}
		if err := q.InsertOperation(ctx, store.Operation{
			ID: intentOpID, PrincipalID: principal, MsgID: "dispatch:" + cmd.MsgID,
			RequestHash: hash, Kind: "dispatch", RunID: runID, Epoch: ctrl.Epoch,
			PayloadJSON: string(marshalRaw(map[string]any{
				"slot": slot, "objective_ref": objective, "permission_tier": permission,
				"provider_kind": provider, "workspace_key": m.WorkspaceKey,
				"native_ref": cmd.NativeRef, "prompt": prompt,
			})),
			ResultJSON: string(marshalRaw(intentResult)), State: opState, Rev: 1,
			CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return err
		}
		dispatchBody := map[string]any{
			"run_id": runID, "operation_id": intentOpID, "slot": slot, "objective_ref": objective,
			"permission_tier": permission, "provider_kind": provider, "workspace_key": m.WorkspaceKey,
			"prompt": prompt, "native_session_id": cmd.NativeRef, "state": state,
		}
		if gateID != "" {
			dispatchBody["gate_id"] = gateID
		}
		if err := q.InsertMessage(ctx, store.Message{
			ID: msgID, MissionID: m.ID, RunID: runID, AuthorID: principal, Kind: "command.dispatch",
			BodyJSON: string(marshalRaw(dispatchBody)), OpID: intentOpID, CreatedAt: now,
		}); err != nil {
			return err
		}
		dispatchEvt := &store.Event{
			MissionID: m.ID, Kind: "dispatch.recorded", EntityRef: runID, EntityRev: 1, OpID: intentOpID,
			ProjectionJSON: string(marshalRaw(map[string]any{
				"run_id": runID, "operation_id": intentOpID, "slot": slot,
				"objective_ref": objective, "state": state, "permission_tier": permission,
				"provider_kind": provider, "gate_id": gateID,
			})), At: now,
		}
		if err := q.AppendEvent(ctx, dispatchEvt); err != nil {
			return err
		}
		if permission == "elevated_once" {
			gateMsgID, err := idOrError("msg")
			if err != nil {
				return err
			}
			if err := q.InsertMessage(ctx, store.Message{
				ID: gateMsgID, MissionID: m.ID, RunID: runID, AuthorID: principal, Kind: "gate.card",
				BodyJSON: string(marshalRaw(gateView(gate))), EntityRef: gate.ID, OpID: intentOpID, CreatedAt: now,
			}); err != nil {
				return err
			}
			gateEvt := &store.Event{
				MissionID: m.ID, Kind: "gate.created", EntityRef: gate.ID, EntityRev: gate.Rev,
				OpID: intentOpID, ProjectionJSON: string(marshalRaw(gateView(gate))), At: now,
			}
			if err := q.AppendEvent(ctx, gateEvt); err != nil {
				return err
			}
			view := neutralEventView(gateEvt.Seq, m.ID, "gate.created", gate.ID, gate.Rev, intentOpID, now)
			gateEvent = &view
		}
		m.Rev++
		m.UpdatedAt = now
		if err := q.SaveMission(ctx, m); err != nil {
			return err
		}
		resp := commandOK(cmd, intentResult, dispatchEvt.Seq, false)
		if err := h.insertCommandOpTx(ctx, q, principal, cmd, hash, ctrl.Epoch, resp, now); err != nil {
			return err
		}
		out = resp
		job = &currentJob
		_ = binding
		return nil
	})
	if err != nil {
		return protocol.CommandResponse{}, err
	}
	h.notify.Broadcast()
	if gateEvent != nil {
		h.firePushEvent(*gateEvent)
	}
	if job != nil {
		switch job.Permission {
		case "elevated_once":
			// Nothing executes until commandDecide atomically consumes the gate.
		default:
			h.fireDispatch(*job)
		}
	}
	return out, nil
}

// dispatchWorkspaceBindingTx resolves the existing binding or persists the
// optional unsaved binding carried by a dispatch command. The latter keeps
// older integrations working while still giving the execution manager one
// authoritative row to read after the dispatch transaction commits.
func (h *Hub) dispatchWorkspaceBindingTx(
	ctx context.Context, q *store.Queries, m store.Mission,
	supplied *protocol.WorkspaceBinding, now int64,
) (protocol.WorkspaceBinding, bool, error) {
	row, err := q.GetWorkspaceBinding(ctx, m.WorkspaceKey)
	if err == nil {
		view, pe := workspaceBindingView(row)
		if pe != nil {
			return protocol.WorkspaceBinding{}, false, pe
		}
		return view, true, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return protocol.WorkspaceBinding{}, false, err
	}
	if supplied == nil {
		return protocol.WorkspaceBinding{}, false, nil
	}
	supplied.WorkspaceKey = m.WorkspaceKey
	supplied.Rev = 1
	extraJSON, _ := json.Marshal(supplied.ExtraPaths)
	hintsJSON, _ := json.Marshal(supplied.ProviderHints)
	row = store.WorkspaceBinding{
		WorkspaceKey: m.WorkspaceKey, PrimaryPath: supplied.PrimaryPath,
		ExtraPathsJSON: string(extraJSON), ProviderHintsJSON: string(hintsJSON),
		DefaultPermission: supplied.DefaultPermission, Rev: 1, CreatedAt: now, UpdatedAt: now,
	}
	if err := q.InsertWorkspaceBinding(ctx, row); err != nil {
		return protocol.WorkspaceBinding{}, false, err
	}
	view, pe := workspaceBindingView(row)
	if pe != nil {
		return protocol.WorkspaceBinding{}, false, pe
	}
	if err := q.AppendEvent(ctx, &store.Event{
		Kind: "workspace.upserted", EntityRef: row.WorkspaceKey, EntityRev: row.Rev,
		ProjectionJSON: string(marshalRaw(view)), At: now,
	}); err != nil {
		return protocol.WorkspaceBinding{}, false, err
	}
	return view, true, nil
}

func (h *Hub) decideCommand(ctx context.Context, deviceID string, cmd protocol.DeviceCommand) (protocol.CommandResponse, error) {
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
	if in.Decision == "approve" {
		var gate store.Gate
		_ = h.st.Read(ctx, func(q *store.Queries) error {
			g, e := q.GetGate(ctx, in.GateID)
			if e == nil {
				gate = g
			}
			return nil
		})
		if job, ok := parseElevatedDispatchPayload(gate); ok {
			switch gate.State {
			case "approved":
				consumer := job.OperationID
				if consumer == "" {
					consumer, _ = idOrError("op")
				}
				consumed, ce := h.ConsumeGate(ctx, ConsumeGateInput{
					GateID: gate.ID, ExpectedRev: gate.Rev, ConsumerOpID: consumer,
				})
				if ce != nil {
					return protocol.CommandResponse{}, ce
				}
				gv = consumed
				h.fireDispatch(job)
			case "consumed":
				// Idempotent replay: the approval and its single execution were
				// already recorded. Never fire the job twice.
				gv = gateView(gate)
			}
		}
	}
	seq := h.gateDecisionEventSeq(ctx, store.Gate{ID: gv.GateID, Rev: gv.Rev})
	return commandOK(cmd, gv, seq, replay), nil
}

// --- Non-engine execution reporting ---------------------------------------

func executionActorID(missionID, slot string) string {
	actor := "runner:" + slot + ":" + missionID
	if len(actor) <= 128 {
		return actor
	}
	sum := sha256.Sum256([]byte(missionID))
	return "runner:" + slot + ":" + hex.EncodeToString(sum[:12])
}

func validateExecutionScope(ctx context.Context, q *store.Queries, missionID, runID string) (store.ControlState, store.Mission, error) {
	ctrl, err := q.GetControl(ctx)
	if err != nil {
		return store.ControlState{}, store.Mission{}, protocol.E(protocol.CodeUnavailable, "control state unavailable")
	}
	if ctrl.Stopped {
		return store.ControlState{}, store.Mission{}, protocol.E(protocol.CodeStopped, "hub is stopped")
	}
	m, err := q.GetMission(ctx, missionID)
	if errors.Is(err, store.ErrNotFound) {
		return store.ControlState{}, store.Mission{}, protocol.E(protocol.CodeNotFound, "mission not found")
	}
	if err != nil {
		return store.ControlState{}, store.Mission{}, err
	}
	if m.State == "archived" {
		return store.ControlState{}, store.Mission{}, protocol.E(protocol.CodeDenied, "mission is archived")
	}
	if runID != "" {
		run, re := q.GetRun(ctx, runID)
		if errors.Is(re, store.ErrNotFound) || (re == nil && run.MissionID != missionID) {
			return store.ControlState{}, store.Mission{}, protocol.E(protocol.CodeNotFound, "run not found for mission")
		}
		if re != nil {
			return store.ControlState{}, store.Mission{}, re
		}
	}
	return ctrl, m, nil
}

func updateDispatchOperationTx(ctx context.Context, q *store.Queries, operationID, state string, result any, now int64) error {
	if operationID == "" {
		return nil
	}
	op, err := q.GetOperationByID(ctx, operationID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	op.State = state
	op.Rev++
	op.UpdatedAt = now
	if result != nil {
		op.ResultJSON = string(marshalRaw(result))
	}
	return q.SaveOperation(ctx, op)
}

func finishExecutionSessionTx(ctx context.Context, q *store.Queries, sessionID, state string, now int64) (store.Session, bool, error) {
	if sessionID == "" {
		return store.Session{}, false, nil
	}
	sess, err := q.GetSession(ctx, sessionID)
	if errors.Is(err, store.ErrNotFound) {
		return store.Session{}, false, nil
	}
	if err != nil {
		return store.Session{}, false, err
	}
	if state == "" {
		state = "idle"
	}
	sess.ActiveTurnID = ""
	sess.State = state
	sess.Rev++
	sess.UpdatedAt = now
	if err := q.SaveSession(ctx, sess); err != nil {
		return store.Session{}, false, err
	}
	return sess, true, nil
}

// BeginExecution creates or reactivates one session generation for a
// background job and marks it running.
func (h *Hub) BeginExecution(ctx context.Context, job protocol.DispatchJob) (protocol.ExecutionSession, error) {
	if !protocol.IsSafeRef(job.MissionID, 128) || !protocol.IsSafeRef(job.RunID, 128) ||
		!localSlotRE.MatchString(job.Slot) || !protocol.ValidWorkspaceKey(job.WorkspaceKey) {
		return protocol.ExecutionSession{}, protocol.E(protocol.CodeInvalidArgument, "execution job identity is invalid")
	}
	if job.NativeSessionID != "" && !protocol.IsSafeRef(job.NativeSessionID, 256) {
		return protocol.ExecutionSession{}, protocol.E(protocol.CodeInvalidArgument, "native session reference is invalid")
	}
	actor := executionActorID(job.MissionID, job.Slot)
	var out protocol.ExecutionSession
	err := h.st.Write(ctx, func(q *store.Queries) error {
		_, m, err := validateExecutionScope(ctx, q, job.MissionID, job.RunID)
		if err != nil {
			return err
		}
		if _, err := q.GetWorkspaceBinding(ctx, job.WorkspaceKey); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return protocol.E(protocol.CodeInvalidArgument, "workspace binding is not configured")
			}
			return err
		}
		turnID, err := idOrError("trn")
		if err != nil {
			return err
		}
		now := h.nowMS()
		if err := q.DeactivateSlotSessions(ctx, m.ID, job.Slot, now); err != nil {
			return err
		}
		var sess store.Session
		if job.NativeSessionID != "" {
			existing, ge := q.GetSessionByActorNative(ctx, actor, job.NativeSessionID)
			if ge == nil {
				sess = existing
				sess.Active = true
				sess.ActorID = actor
				sess.BindingRef = job.WorkspaceKey
				sess.State = "running"
				sess.RunID = job.RunID
				sess.ActiveTurnID = turnID
				sess.Rev++
				sess.UpdatedAt = now
				if err := q.SaveSession(ctx, sess); err != nil {
					return err
				}
			} else if !errors.Is(ge, store.ErrNotFound) {
				return ge
			}
		}
		if sess.ID == "" {
			generation, err := q.NextSessionGeneration(ctx, m.ID, job.Slot)
			if err != nil {
				return err
			}
			sessionID, err := idOrError("ses")
			if err != nil {
				return err
			}
			sess = store.Session{
				ID: sessionID, MissionID: m.ID, Slot: job.Slot, Generation: generation,
				Active: true, ActorID: actor, BindingRef: job.WorkspaceKey,
				NativeRef: job.NativeSessionID, State: "running", RunID: job.RunID,
				ActiveTurnID: turnID, Rev: 1, UpdatedAt: now,
			}
			if err := q.InsertSession(ctx, sess); err != nil {
				return err
			}
		}
		if err := q.AppendEvent(ctx, &store.Event{
			MissionID: m.ID, Kind: "session.attached", EntityRef: sess.ID, EntityRev: sess.Rev,
			OpID: job.OperationID,
			ProjectionJSON: string(marshalRaw(map[string]any{
				"session_id": sess.ID, "mission_id": m.ID, "slot": job.Slot,
				"generation": sess.Generation, "turn_id": turnID, "run_id": job.RunID,
				"state": "running",
			})), At: now,
		}); err != nil {
			return err
		}
		if err := updateDispatchOperationTx(ctx, q, job.OperationID, "running",
			map[string]any{"state": "running", "run_id": job.RunID, "session_id": sess.ID}, now); err != nil {
			return err
		}
		out = protocol.ExecutionSession{
			SessionID: sess.ID, TurnID: turnID, Generation: sess.Generation,
			ActorID: actor, RunID: job.RunID,
		}
		return nil
	})
	if err != nil {
		return protocol.ExecutionSession{}, err
	}
	h.notify.Broadcast()
	return out, nil
}

// SetExecutionSessionNativeRef persists the native session identifier emitted
// by an external runner so a later dispatch can resume it.
func (h *Hub) SetExecutionSessionNativeRef(ctx context.Context, sessionID, nativeRef string) error {
	if !protocol.IsSafeRef(sessionID, 128) || !protocol.IsSafeRef(nativeRef, 256) {
		return protocol.E(protocol.CodeInvalidArgument, "session_id and native_ref are required")
	}
	err := h.st.Write(ctx, func(q *store.Queries) error {
		sess, err := q.GetSession(ctx, sessionID)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.E(protocol.CodeNotFound, "session not found")
		}
		if err != nil {
			return err
		}
		if sess.NativeRef == nativeRef {
			return nil
		}
		if other, oe := q.GetSessionByActorNative(ctx, sess.ActorID, nativeRef); oe == nil && other.ID != sess.ID {
			return protocol.E(protocol.CodeIDConflict, "native session reference is already attached")
		} else if oe != nil && !errors.Is(oe, store.ErrNotFound) {
			return oe
		}
		now := h.nowMS()
		sess.NativeRef = nativeRef
		sess.Rev++
		sess.UpdatedAt = now
		if err := q.SaveSession(ctx, sess); err != nil {
			return err
		}
		return q.AppendEvent(ctx, &store.Event{
			MissionID: sess.MissionID, Kind: "session.updated", EntityRef: sess.ID, EntityRev: sess.Rev,
			ProjectionJSON: string(marshalRaw(map[string]any{
				"session_id": sess.ID, "state": sess.State, "rev": sess.Rev,
			})), At: now,
		})
	})
	if err != nil {
		return err
	}
	h.notify.Broadcast()
	return nil
}

// FinishExecution releases the active logical turn while keeping the session
// row available as a resumable, idle generation.
func (h *Hub) FinishExecution(ctx context.Context, finish protocol.ExecutionFinish) error {
	if !protocol.IsSafeRef(finish.SessionID, 128) {
		return protocol.E(protocol.CodeInvalidArgument, "session_id is invalid")
	}
	err := h.st.Write(ctx, func(q *store.Queries) error {
		now := h.nowMS()
		sess, ok, err := finishExecutionSessionTx(ctx, q, finish.SessionID, finish.State, now)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		return q.AppendEvent(ctx, &store.Event{
			MissionID: sess.MissionID, Kind: "session.updated", EntityRef: sess.ID, EntityRev: sess.Rev,
			ProjectionJSON: string(marshalRaw(map[string]any{
				"session_id": sess.ID, "state": sess.State, "rev": sess.Rev,
			})), At: now,
		})
	})
	if err == nil {
		h.notify.Broadcast()
	}
	return err
}

// AcquireWorkspaceLease grants the single writer lease through the existing
// Hub fence state machine and returns its neutral protocol projection.
func (h *Hub) AcquireWorkspaceLease(ctx context.Context, workspaceKey, sessionID, turnID string, ttlMS int64) (protocol.WorkspaceLease, error) {
	lease, err := h.AcquireLease(ctx, workspaceKey, sessionID, turnID, time.Duration(ttlMS)*time.Millisecond)
	if err != nil {
		return protocol.WorkspaceLease{}, err
	}
	return protocol.WorkspaceLease{
		WorkspaceKey: lease.WorkspaceKey, Fence: lease.Fence, OwnerSession: lease.OwnerSession,
		TurnID: lease.TurnID, ExpiresAt: lease.ExpiresAt, State: lease.State, Rev: lease.Rev,
	}, nil
}

// ReleaseWorkspaceLease releases a previously acquired fence.
func (h *Hub) ReleaseWorkspaceLease(ctx context.Context, workspaceKey, sessionID, turnID string, fence int64) error {
	return h.ReleaseLease(ctx, workspaceKey, sessionID, turnID, fence)
}

func (h *Hub) ReportExecutionProgress(ctx context.Context, report protocol.RunProgressReport) error {
	if !protocol.IsSafeRef(report.MissionID, 128) || !protocol.IsSafeRef(report.RunID, 128) ||
		strings.TrimSpace(report.Text) == "" {
		return protocol.E(protocol.CodeInvalidArgument, "progress report identity and text are required")
	}
	text := truncatedUTF8(strings.TrimSpace(report.Text), 8000)
	phase := strings.TrimSpace(report.Phase)
	if phase == "" {
		phase = "执行"
	}
	author := report.AuthorID
	if author == "" {
		author = "external-runner"
	}
	var event *store.Event
	err := h.st.Write(ctx, func(q *store.Queries) error {
		_, m, err := validateExecutionScope(ctx, q, report.MissionID, report.RunID)
		if err != nil {
			return err
		}
		now := h.nowMS()
		msgID, err := idOrError("msg")
		if err != nil {
			return err
		}
		opID, err := idOrError("op")
		if err != nil {
			return err
		}
		body := map[string]any{"kind": "progress", "phase": phase, "text": text}
		if err := q.InsertMessage(ctx, store.Message{
			ID: msgID, MissionID: m.ID, RunID: report.RunID, SessionID: report.SessionID,
			AuthorID: author, Kind: "report.progress", BodyJSON: string(marshalRaw(body)),
			OpID: opID, CreatedAt: now,
		}); err != nil {
			return err
		}
		evt := &store.Event{
			MissionID: m.ID, Kind: "message.appended", EntityRef: msgID, EntityRev: 1, OpID: opID,
			ProjectionJSON: string(marshalRaw(map[string]any{"message_id": msgID, "kind": "report.progress"})),
			At:             now,
		}
		if err := q.AppendEvent(ctx, evt); err != nil {
			return err
		}
		event = evt
		return nil
	})
	if err != nil {
		return err
	}
	_ = event
	h.notify.Broadcast()
	return nil
}

func (h *Hub) storeExecutionMessageDoneTx(
	ctx context.Context, q *store.Queries, m store.Mission, runID, sessionID, operationID,
	author, outcome string, artifactIDs []string, now int64,
) (*store.Event, error) {
	msgID, err := idOrError("msg")
	if err != nil {
		return nil, err
	}
	opID, err := idOrError("op")
	if err != nil {
		return nil, err
	}
	body := map[string]any{"kind": "done", "outcome": outcome, "artifact_ids": artifactIDs}
	if err := q.InsertMessage(ctx, store.Message{
		ID: msgID, MissionID: m.ID, RunID: runID, SessionID: sessionID, AuthorID: author,
		Kind: "report.done", BodyJSON: string(marshalRaw(body)), OpID: opID, CreatedAt: now,
	}); err != nil {
		return nil, err
	}
	evt := &store.Event{
		MissionID: m.ID, Kind: "message.appended", EntityRef: msgID, EntityRev: 1, OpID: opID,
		ProjectionJSON: string(marshalRaw(map[string]any{"message_id": msgID, "kind": "report.done"})),
		At:             now,
	}
	if err := q.AppendEvent(ctx, evt); err != nil {
		return nil, err
	}
	if _, _, err := finishExecutionSessionTx(ctx, q, sessionID, "idle", now); err != nil {
		return nil, err
	}
	if err := updateDispatchOperationTx(ctx, q, operationID, "completed", map[string]any{
		"state": "completed", "run_id": runID, "summary": truncatedUTF8(outcome, 512),
		"artifact_ids": artifactIDs,
	}, now); err != nil {
		return nil, err
	}
	return evt, nil
}

func (h *Hub) ReportExecutionDone(ctx context.Context, report protocol.RunDoneReport) error {
	if !protocol.IsSafeRef(report.MissionID, 128) || !protocol.IsSafeRef(report.RunID, 128) ||
		strings.TrimSpace(report.Summary) == "" {
		return protocol.E(protocol.CodeInvalidArgument, "done report identity and summary are required")
	}
	summary := truncatedUTF8(strings.TrimSpace(report.Summary), 4000)
	author := report.AuthorID
	if author == "" {
		author = "external-runner"
	}
	var evt *store.Event
	err := h.st.Write(ctx, func(q *store.Queries) error {
		_, m, err := validateExecutionScope(ctx, q, report.MissionID, report.RunID)
		if err != nil {
			return err
		}
		for _, id := range report.ArtifactIDs {
			artifact, ae := q.GetArtifact(ctx, id)
			if errors.Is(ae, store.ErrNotFound) || (ae == nil && artifact.MissionID != m.ID) {
				return protocol.E(protocol.CodeNotFound, "done references an artifact outside this mission")
			}
			if ae != nil {
				return ae
			}
		}
		now := h.nowMS()
		e, err := h.storeExecutionMessageDoneTx(ctx, q, m, report.RunID, report.SessionID,
			report.OperationID, author, summary, report.ArtifactIDs, now)
		if err != nil {
			return err
		}
		evt = e
		return nil
	})
	if err != nil {
		return err
	}
	h.notify.Broadcast()
	if evt != nil {
		h.firePushEvent(neutralEventView(evt.Seq, report.MissionID, "report.done", evt.EntityRef, evt.EntityRev, evt.OpID, h.nowMS()))
	}
	return nil
}

func (h *Hub) ReportExecutionFailed(ctx context.Context, report protocol.RunFailedReport) error {
	if !protocol.IsSafeRef(report.MissionID, 128) || !protocol.IsSafeRef(report.RunID, 128) {
		return protocol.E(protocol.CodeInvalidArgument, "failure report identity is required")
	}
	code := strings.TrimSpace(report.Code)
	if code == "" {
		code = "RUN_FAILED"
	}
	message := summarizeText(report.Message, 600)
	if message == "" {
		message = "执行器未提供具体失败原因"
	}
	outcome := truncatedUTF8("执行失败 ["+code+"]："+message, 4000)
	author := report.AuthorID
	if author == "" {
		author = "external-runner"
	}
	var evt *store.Event
	err := h.st.Write(ctx, func(q *store.Queries) error {
		_, m, err := validateExecutionScope(ctx, q, report.MissionID, report.RunID)
		if err != nil {
			return err
		}
		now := h.nowMS()
		e, err := h.storeExecutionMessageDoneTx(ctx, q, m, report.RunID, report.SessionID,
			report.OperationID, author, outcome, []string{}, now)
		if err != nil {
			return err
		}
		if report.OperationID != "" {
			if err := updateDispatchOperationTx(ctx, q, report.OperationID, "failed", map[string]any{
				"state": "failed", "run_id": report.RunID, "code": code,
			}, now); err != nil {
				return err
			}
		}
		evt = e
		return nil
	})
	if err != nil {
		return err
	}
	h.notify.Broadcast()
	if evt != nil {
		h.firePushEvent(neutralEventView(evt.Seq, report.MissionID, "report.done", evt.EntityRef, evt.EntityRev, evt.OpID, h.nowMS()))
	}
	return nil
}

// StoreExecutionArtifact writes runner output bytes into the immutable object
// store and appends a read-only artifact card to the mission chat.
func (h *Hub) StoreExecutionArtifact(ctx context.Context, in protocol.RunArtifactInput) (string, error) {
	if !protocol.IsSafeRef(in.MissionID, 128) || !protocol.IsSafeRef(in.RunID, 128) {
		return "", protocol.E(protocol.CodeInvalidArgument, "artifact identity is invalid")
	}
	if in.MediaType == "" {
		in.MediaType = "text/plain"
	}
	if !strings.HasPrefix(strings.ToLower(in.MediaType), "text/") &&
		!strings.HasPrefix(strings.ToLower(in.MediaType), "application/json") {
		return "", protocol.E(protocol.CodeInvalidArgument, "artifact media type must be text or JSON")
	}
	if int64(len(in.Data)) > h.opts.MaxArtifactBytes {
		return "", protocol.E(protocol.CodeArtifactTooLarge, "artifact exceeds the configured byte limit")
	}
	sum := sha256.Sum256(in.Data)
	digest := hex.EncodeToString(sum[:])
	if err := h.writeImmutableArtifact(digest, in.Data); err != nil {
		return "", err
	}
	author := in.AuthorID
	if author == "" {
		author = "external-runner"
	}
	artifactID := ""
	err := h.st.Write(ctx, func(q *store.Queries) error {
		_, m, err := validateExecutionScope(ctx, q, in.MissionID, in.RunID)
		if err != nil {
			return err
		}
		existing, ae := q.FindArtifactByDigest(ctx, m.ID, digest)
		if ae == nil {
			artifactID = existing.ID
			return nil
		}
		if !errors.Is(ae, store.ErrNotFound) {
			return ae
		}
		now := h.nowMS()
		id, err := idOrError("art")
		if err != nil {
			return err
		}
		if err := q.InsertArtifact(ctx, store.Artifact{
			ID: id, MissionID: m.ID, Digest: digest, Bytes: int64(len(in.Data)),
			MediaType: in.MediaType, ObjectKey: digest, SourcePath: "runner-output",
			CreatedAt: now,
		}); err != nil {
			return err
		}
		msgID, err := idOrError("msg")
		if err != nil {
			return err
		}
		opID, err := idOrError("op")
		if err != nil {
			return err
		}
		body := map[string]any{
			"kind": "artifact", "digest": digest, "media_type": in.MediaType,
			"size": int64(len(in.Data)),
		}
		if err := q.InsertMessage(ctx, store.Message{
			ID: msgID, MissionID: m.ID, RunID: in.RunID, SessionID: in.SessionID,
			AuthorID: author, Kind: "report.artifact", BodyJSON: string(marshalRaw(body)),
			EntityRef: id, OpID: opID, CreatedAt: now,
		}); err != nil {
			return err
		}
		if err := q.AppendEvent(ctx, &store.Event{
			MissionID: m.ID, Kind: "message.appended", EntityRef: msgID, EntityRev: 1, OpID: opID,
			ProjectionJSON: string(marshalRaw(map[string]any{
				"message_id": msgID, "kind": "report.artifact", "artifact_id": id,
			})), At: now,
		}); err != nil {
			return err
		}
		artifactID = id
		return nil
	})
	if err != nil {
		return "", err
	}
	h.notify.Broadcast()
	return artifactID, nil
}

func (h *Hub) writeImmutableArtifact(digest string, data []byte) error {
	tmp, err := os.CreateTemp(h.opts.ObjectsDir, ".tmp-*")
	if err != nil {
		return protocol.E(protocol.CodeArtifactUnavailable, "cannot create artifact staging file")
	}
	tmpPath := tmp.Name()
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return protocol.E(protocol.CodeArtifactUnavailable, "artifact write failed")
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return protocol.E(protocol.CodeArtifactUnavailable, "artifact could not be persisted")
	}
	if err := tmp.Chmod(0o400); err != nil {
		_ = tmp.Close()
		return protocol.E(protocol.CodeArtifactUnavailable, "artifact permissions could not be secured")
	}
	if err := tmp.Close(); err != nil {
		return protocol.E(protocol.CodeArtifactUnavailable, "artifact could not be persisted")
	}
	if err := os.Rename(tmpPath, filepath.Join(h.opts.ObjectsDir, digest)); err != nil {
		return protocol.E(protocol.CodeArtifactUnavailable, "artifact could not be published")
	}
	keep = true
	return nil
}
