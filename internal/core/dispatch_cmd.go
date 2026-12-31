// Dispatch commands (B6) and the approval decision path (B7).
//
// Pure structural move from internal/core/gates.go (Wave 7c): behavior, SQL,
// error codes, and lock usage are unchanged.
//
// dispatchCommand and decideCommand run inside the commands.go:99 h.cmdMu
// critical section. validateDispatchAttachmentsTx and
// dispatchWorkspaceBindingTx are the *Tx helpers owned by this file; each
// requires the caller's single h.st.Write transaction.
//
// Concurrency and transaction contract:
//   - commands.go:99 h.cmdMu serializes the workspace/dispatch/approval command
//     paths; command handlers in this file assume the caller already holds it
//     and never re-acquire it.
//   - Every *Tx helper requires the caller's single h.st.Write transaction; it
//     never starts, commits, or retries a transaction on its own.
//   - No lock or transaction boundary changed during this split.

package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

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

func normalizeDispatchOption(raw, field string, maxBytes int) (string, *protocol.Error) {
	value := strings.TrimSpace(raw)
	if len(value) > maxBytes {
		return "", protocol.E(protocol.CodeInvalidArgument, field+" is too long")
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return "", protocol.E(protocol.CodeInvalidArgument, field+" is invalid")
		}
	}
	return value, nil
}

func normalizeDispatchAttachmentIDs(raw []string) ([]string, *protocol.Error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if len(raw) > 4 {
		return nil, protocol.E(protocol.CodeInvalidArgument, "a message may carry at most 4 images")
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, value := range raw {
		id := strings.TrimSpace(value)
		if !artifactIDRE.MatchString(id) {
			return nil, protocol.E(protocol.CodeInvalidArgument, "attachment id is invalid")
		}
		if _, ok := seen[id]; ok {
			return nil, protocol.E(protocol.CodeInvalidArgument, "attachment ids must be unique")
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, nil
}

func validateDispatchAttachmentsTx(
	ctx context.Context, q *store.Queries, missionID string, ids []string,
) *protocol.Error {
	for _, id := range ids {
		a, err := q.GetArtifact(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.E(protocol.CodeNotFound, "attachment not found")
		}
		if err != nil {
			return protocol.E(protocol.CodeUnavailable, "attachment metadata unavailable")
		}
		if a.MissionID != missionID {
			return protocol.E(protocol.CodeDenied, "attachment does not belong to this mission")
		}
		if !allowedImageMediaType(a.MediaType) {
			return protocol.E(protocol.CodeInvalidArgument, "attachment is not an allowed image")
		}
	}
	return nil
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
	if pe := h.failClosedStopped(); pe != nil {
		return protocol.CommandResponse{}, pe
	}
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
	model, pe := normalizeDispatchOption(cmd.Model, "model", 256)
	if pe != nil {
		return protocol.CommandResponse{}, pe
	}
	effort, pe := normalizeDispatchOption(cmd.ReasoningEffort, "reasoning_effort", 64)
	if pe != nil {
		return protocol.CommandResponse{}, pe
	}
	attachmentIDs, pe := normalizeDispatchAttachmentIDs(cmd.AttachmentIDs)
	if pe != nil {
		return protocol.CommandResponse{}, pe
	}
	if strings.TrimSpace(prompt) == "" && len(attachmentIDs) > 0 {
		prompt = "请查看附图"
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
		if h.failClosed.Load() {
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
		if pe := validateDispatchAttachmentsTx(ctx, q, m.ID, attachmentIDs); pe != nil {
			return pe
		}
		now := h.nowMS()
		binding, bindingFound, bindingErr := h.dispatchWorkspaceBindingTx(ctx, q, m, suppliedBinding, now)
		if bindingErr != nil {
			return bindingErr
		}
		if permission == "elevated_once" && !bindingFound {
			return protocol.E(protocol.CodeInvalidArgument, "workspace binding is required for elevated_once dispatch")
		}
		scopeDigest := workspaceScopeUnbound
		if bindingFound {
			scopeDigest = workspaceScopeDigest(binding)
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
			Model: model, ReasoningEffort: effort, AttachmentIDs: append([]string(nil), attachmentIDs...),
			Epoch: ctrl.Epoch, WorkspaceScopeDigest: scopeDigest,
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
				"model": model, "reasoning_effort": effort, "attachment_ids": attachmentIDs,
				"workspace_scope_digest": scopeDigest,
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
				"model": model, "reasoning_effort": effort, "attachment_ids": attachmentIDs,
				"workspace_scope_digest": scopeDigest,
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
		if model != "" {
			dispatchBody["model"] = model
		}
		if effort != "" {
			dispatchBody["reasoning_effort"] = effort
		}
		if len(attachmentIDs) > 0 {
			dispatchBody["attachment_ids"] = attachmentIDs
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
		m.Rev++
		m.UpdatedAt = now
		if err := q.SaveMission(ctx, m); err != nil {
			return err
		}
		dispatchEvt := &store.Event{
			MissionID: m.ID, Kind: "dispatch.recorded", EntityRef: runID, EntityRev: 1, OpID: intentOpID,
			ProjectionJSON: string(marshalRaw(map[string]any{
				"run_id": runID, "operation_id": intentOpID, "slot": slot,
				"objective_ref": objective, "state": state, "permission_tier": permission,
				"provider_kind": provider, "gate_id": gateID,
				"mission_rev": m.Rev,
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
				OpID: intentOpID,
				ProjectionJSON: string(marshalRaw(gateEventProjection{
					GateView: gateView(gate), MissionRev: m.Rev,
				})), At: now,
			}
			if err := q.AppendEvent(ctx, gateEvt); err != nil {
				return err
			}
			view := neutralEventView(gateEvt.Seq, m.ID, "gate.created", gate.ID, gate.Rev, intentOpID, now)
			gateEvent = &view
		}
		resp := commandOK(cmd, intentResult, dispatchEvt.Seq, false)
		if err := h.insertCommandOpTx(ctx, q, principal, cmd, hash, ctrl.Epoch, resp, now); err != nil {
			return err
		}
		out = resp
		job = &currentJob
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

// --- Approval decision (B7) ------------------------------------------------

func (h *Hub) decideCommand(ctx context.Context, deviceID string, cmd protocol.DeviceCommand) (protocol.CommandResponse, error) {
	if pe := h.failClosedStopped(); pe != nil {
		return protocol.CommandResponse{}, pe
	}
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
	if stopped || h.failClosed.Load() {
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
	// Refuse a fresh approval for a dispatch proposal whose pinned workspace
	// scope no longer matches the current binding before any approval state is
	// committed. Replays keep returning their cached receipt.
	if !replay && in.Decision == "approve" {
		if pe := h.verifyApprovalScopeDigest(ctx, in.GateID); pe != nil {
			return protocol.CommandResponse{}, pe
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
				// The binding may have changed between approval and consumption;
				// refuse to consume the gate or fire the job if it did.
				if pe := h.verifyJobWorkspaceScope(ctx, job); pe != nil {
					return protocol.CommandResponse{}, pe
				}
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
		} else if _, ok := parseHandoffDispatchPayload(gate); ok {
			switch gate.State {
			case "approved":
				consumed, job, ce := h.consumeHandoffDispatch(ctx, gate)
				if ce != nil {
					return protocol.CommandResponse{}, ce
				}
				gv = consumed
				if job.RunID != "" {
					h.fireDispatch(job)
				}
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
