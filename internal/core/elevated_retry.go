// One-shot elevated retry gates (B4).
//
// Pure structural move from internal/core/gates.go (Wave 7c): behavior, SQL,
// error codes, and lock usage are unchanged.
//
// elevatedRetryRunTx is the *Tx helper owned by this file; it requires the
// caller's single h.st.Write transaction.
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
	"errors"
	"fmt"
	"strings"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

const (
	elevatedRetryPrincipal = "hub:elevated-retry"
	elevatedRetryIntent    = "elevated_retry:"
	elevatedRetryObjective = "objective:elevated-retry"
)

func elevatedRetryPrompt(original, nativeSessionID string) string {
	if strings.TrimSpace(nativeSessionID) == "" {
		return original
	}
	return "用户已批准本次单次提权授权。请基于当前会话进度，仅继续完成刚才因沙箱/权限受限而未完成的剩余步骤，不要重复已完成的修改。\n\n原任务指令：\n" + original
}

func elevatedRetryReason(reason string) string {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return "该单次提权仅对本次续跑生效，结束或失败后立即释放，不会常驻高权限。"
	}
	return reason + "；该单次提权仅对本次续跑生效，结束或失败后立即释放。"
}

func (h *Hub) elevatedRetryRunTx(
	ctx context.Context, q *store.Queries, mission store.Mission, ctrl store.ControlState,
	runID string, now int64,
) (string, error) {
	runID = strings.TrimSpace(runID)
	if runID != "" {
		run, err := q.GetRun(ctx, runID)
		if errors.Is(err, store.ErrNotFound) {
			return "", protocol.E(protocol.CodeNotFound, "run not found")
		}
		if err != nil {
			return "", err
		}
		if run.MissionID != mission.ID {
			return "", protocol.E(protocol.CodeDenied, "run does not belong to this mission")
		}
		return run.ID, nil
	}
	runs, err := q.ListRunsByMission(ctx, mission.ID)
	if err != nil {
		return "", err
	}
	if len(runs) > 0 {
		return runs[len(runs)-1].ID, nil
	}
	newRunID, ie := idOrError("run")
	if ie != nil {
		return "", protocol.E(protocol.CodeInternal, "run id could not be generated")
	}
	limits, le := resolveLimits(nil)
	if le != nil {
		return "", le
	}
	run := store.Run{
		ID: newRunID, MissionID: mission.ID, PolicyRef: "core/0.1",
		ScopeRef: "scope:local", BaselineRef: "baseline:local", Epoch: ctrl.Epoch,
		LimitsJSON: encodeLimits(limits), State: "active", Rev: 1, CreatedAt: now,
	}
	if err := q.InsertRun(ctx, run); err != nil {
		return "", err
	}
	if err := q.AppendEvent(ctx, &store.Event{
		MissionID: mission.ID, Kind: "run.created", EntityRef: run.ID, EntityRev: 1,
		ProjectionJSON: string(marshalRaw(runView(run))), At: now,
	}); err != nil {
		return "", err
	}
	return run.ID, nil
}

// ProposeElevatedRetryGate persists the standard one-shot elevation risk card
// for a sandbox-blocked execution. Repeating the same source operation while a
// pending gate exists returns that gate id without inserting a second card.
// Nothing is dispatched here: Decide consumes the approved gate once and then
// fires the preserved retry job exactly once.
func (h *Hub) ProposeElevatedRetryGate(ctx context.Context, req protocol.ElevatedRetryProposal) (string, error) {
	if pe := h.failClosedStopped(); pe != nil {
		return "", pe
	}
	req.MissionID = strings.TrimSpace(req.MissionID)
	req.RunID = strings.TrimSpace(req.RunID)
	req.OperationID = strings.TrimSpace(req.OperationID)
	req.Slot = strings.TrimSpace(req.Slot)
	req.ProviderKind = strings.ToLower(strings.TrimSpace(req.ProviderKind))
	req.WorkspaceKey = strings.TrimSpace(req.WorkspaceKey)
	req.Prompt = strings.TrimSpace(req.Prompt)
	req.NativeSessionID = strings.TrimSpace(req.NativeSessionID)
	req.ObjectiveRef = strings.TrimSpace(req.ObjectiveRef)
	req.Model = strings.TrimSpace(req.Model)
	req.ReasoningEffort = strings.TrimSpace(req.ReasoningEffort)
	if !protocol.IsSafeRef(req.MissionID, 128) {
		return "", protocol.E(protocol.CodeInvalidArgument, "mission_id is required")
	}
	if req.OperationID == "" || !protocol.IsSafeRef(req.OperationID, 256) {
		return "", protocol.E(protocol.CodeInvalidArgument, "operation_id is required")
	}
	if req.Slot == "" || !localSlotRE.MatchString(req.Slot) {
		return "", protocol.E(protocol.CodeInvalidArgument, "slot is invalid")
	}
	if req.Prompt == "" {
		return "", protocol.E(protocol.CodeInvalidArgument, "prompt is required")
	}
	if len(req.Prompt) > maxDispatchPromptBytes {
		return "", protocol.E(protocol.CodeInvalidArgument, "prompt is too long")
	}
	if req.NativeSessionID != "" && !protocol.IsSafeRef(req.NativeSessionID, 256) {
		return "", protocol.E(protocol.CodeInvalidArgument, "native_session_id is invalid")
	}
	intentKey := elevatedRetryIntent + req.OperationID
	var gateID string
	var push *store.Event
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
		mission, err := q.GetMission(ctx, req.MissionID)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.E(protocol.CodeNotFound, "mission not found")
		}
		if err != nil {
			return err
		}
		if mission.State == "archived" {
			return protocol.E(protocol.CodeDenied, "mission is archived")
		}
		bindingRow, err := q.GetWorkspaceBinding(ctx, mission.WorkspaceKey)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return protocol.E(protocol.CodeInvalidArgument, "workspace binding is not configured")
			}
			return err
		}
		bindingView, bpe := workspaceBindingView(bindingRow)
		if bpe != nil {
			return bpe
		}
		scopeDigest := workspaceScopeDigest(bindingView)
		role, err := q.GetRole(ctx, req.Slot)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.E(protocol.CodeDenied, "target role is not enabled")
		}
		if err != nil {
			return err
		}
		if !role.Enabled {
			return protocol.E(protocol.CodeDenied, "target role is not enabled")
		}
		existing, findErr := q.FindOpenGateByIntent(ctx, intentKey)
		if findErr == nil {
			if existing.State == "pending_human" || existing.State == "approved" {
				gateID = existing.ID
				return nil
			}
		} else if !errors.Is(findErr, store.ErrNotFound) {
			return findErr
		}
		now := h.nowMS()
		runID, pe := h.elevatedRetryRunTx(ctx, q, mission, ctrl, req.RunID, now)
		if pe != nil {
			return pe
		}
		newGateID, err := idOrError("gate")
		if err != nil {
			return protocol.E(protocol.CodeInternal, "gate id could not be generated")
		}
		retryOpID, err := idOrError("op")
		if err != nil {
			return protocol.E(protocol.CodeInternal, "operation id could not be generated")
		}
		msgID, err := idOrError("msg")
		if err != nil {
			return protocol.E(protocol.CodeInternal, "message id could not be generated")
		}
		expiresAt := now + h.opts.GateTTL.Milliseconds()
		permission := "elevated_once"
		provider := req.ProviderKind
		if provider == "" {
			provider = strings.ToLower(strings.TrimSpace(role.ProviderKind))
		}
		retryPrompt := elevatedRetryPrompt(req.Prompt, req.NativeSessionID)
		roleDisplayName := strings.TrimSpace(role.DisplayName)
		if roleDisplayName == "" {
			roleDisplayName = req.Slot
		}
		objective := req.ObjectiveRef
		if objective == "" {
			objective = elevatedRetryObjective
		}
		job := protocol.DispatchJob{
			MissionID: mission.ID, RunID: runID, OperationID: retryOpID,
			Slot: req.Slot, ProviderKind: provider, WorkspaceKey: mission.WorkspaceKey,
			Permission: permission, Prompt: retryPrompt,
			NativeSessionID: req.NativeSessionID, GateID: newGateID,
			ObjectiveRef: objective, Model: req.Model, ReasoningEffort: req.ReasoningEffort,
			AttachmentIDs: append([]string(nil), req.AttachmentIDs...),
			Epoch:         ctrl.Epoch, WorkspaceScopeDigest: scopeDigest,
		}
		subject, se := canonicalSHA(map[string]any{
			"mission_id": mission.ID, "run_id": runID, "slot": req.Slot,
			"provider_kind": provider, "permission_tier": permission,
			"prompt_digest":     protocol.SHA256Hex([]byte(retryPrompt)),
			"native_session_id": req.NativeSessionID, "objective_ref": objective,
			"model": job.Model, "reasoning_effort": job.ReasoningEffort,
			"attachment_ids": job.AttachmentIDs, "source_operation_id": req.OperationID,
			"epoch": ctrl.Epoch, "expires_at": expiresAt,
			"workspace_scope_digest": scopeDigest,
		})
		if se != nil {
			return se
		}
		payload := elevatedDispatchPayload{
			gatePayload: gatePayload{
				Question:    fmt.Sprintf("「%s」执行受沙箱限制，是否批准单次提权并继续完成？", roleDisplayName),
				Reason:      elevatedRetryReason(req.Reason),
				ProposalRef: "dispatch:" + retryOpID,
			},
			DispatchKind: "elevated_dispatch", TargetSlot: req.Slot, PermissionTier: permission,
			TaskSummary: summarizeText(req.Prompt, 200),
			SessionRef:  redactedSessionRef(req.NativeSessionID),
			Job:         job,
		}
		gate := store.Gate{
			ID: newGateID, MissionID: mission.ID, RunID: runID, Kind: "risk",
			IntentKey: intentKey, SubjectHash: subject,
			PayloadJSON: string(marshalRaw(payload)), State: "pending_human",
			ExpiresAt: expiresAt, Rev: 1, CreatedAt: now, UpdatedAt: now,
		}
		if err := q.InsertGate(ctx, gate); err != nil {
			return protocol.E(protocol.CodeInternal, "elevated retry gate could not be stored")
		}
		view := gateView(gate)
		if err := q.InsertMessage(ctx, store.Message{
			ID: msgID, MissionID: mission.ID, RunID: runID,
			AuthorID: elevatedRetryPrincipal, Kind: "gate.card",
			BodyJSON: string(marshalRaw(view)), EntityRef: gate.ID, OpID: retryOpID, CreatedAt: now,
		}); err != nil {
			return protocol.E(protocol.CodeInternal, "elevated retry card could not be stored")
		}
		evt := &store.Event{
			MissionID: mission.ID, Kind: "gate.created", EntityRef: gate.ID, EntityRev: gate.Rev,
			OpID: retryOpID, ProjectionJSON: string(marshalRaw(view)), At: now,
		}
		if err := q.AppendEvent(ctx, evt); err != nil {
			return protocol.E(protocol.CodeInternal, "elevated retry event could not be stored")
		}
		if err := q.InsertOperation(ctx, store.Operation{
			ID: retryOpID, PrincipalID: elevatedRetryPrincipal,
			MsgID: "elevated-retry:" + newGateID, RequestHash: subject,
			Kind: "dispatch", RunID: runID, Epoch: ctrl.Epoch,
			PayloadJSON: string(marshalRaw(map[string]any{
				"slot": req.Slot, "objective_ref": objective, "permission_tier": permission,
				"provider_kind": provider, "workspace_key": mission.WorkspaceKey,
				"native_ref": req.NativeSessionID, "prompt": retryPrompt,
				"model": job.Model, "reasoning_effort": job.ReasoningEffort,
				"attachment_ids": job.AttachmentIDs, "gate_id": gate.ID,
				"source_operation_id":    req.OperationID,
				"workspace_scope_digest": scopeDigest,
			})),
			ResultJSON: string(marshalRaw(map[string]any{
				"run_id": runID, "state": "pending_human", "slot": req.Slot,
				"objective_ref": objective, "permission_tier": permission,
				"provider_kind": provider, "workspace_key": mission.WorkspaceKey,
				"gate_id": gate.ID,
			})),
			State: "pending_human", Rev: 1, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return protocol.E(protocol.CodeInternal, "elevated retry operation could not be stored")
		}
		gateID = newGateID
		push = evt
		return nil
	})
	if err != nil {
		return "", err
	}
	h.notify.Broadcast()
	if push != nil {
		h.firePushEvent(neutralEventView(push.Seq, push.MissionID, "gate.created", push.EntityRef, push.EntityRev, push.OpID, push.At))
	}
	return gateID, nil
}
