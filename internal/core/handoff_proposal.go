// Handoff dispatch proposals (B3) and approved handoff consumption (B5).
//
// Pure structural move from internal/core/gates.go (Wave 7c): behavior, SQL,
// error codes, and lock usage are unchanged.
//
// insertHandoffGateTx and ensureHandoffRunBudgetTx are the *Tx helpers owned
// by this file; each requires the caller's single h.st.Write transaction.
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
	"strings"
	"unicode/utf8"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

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

const (
	handoffDispatchKind      = "handoff_dispatch"
	handoffMetaPrefix        = "handoff_dispatch|"
	handoffDefaultObjective  = "objective:handoff-dispatch"
	handoffProposalOpKind    = "handoff.dispatch"
	handoffProposalPrincipal = "hub:handoff"
)

// handoffDispatchPayload is the durable envelope for a cross-role dispatch
// proposal. The human decision is always required; the payload carries the
// complete execution template so a single approval can be consumed exactly
// once. The embedded gatePayload keeps the generic card projection readable
// by older clients without adding a second gate format.
type handoffDispatchPayload struct {
	gatePayload
	DispatchKind    string               `json:"dispatch_kind"`
	TargetSlot      string               `json:"target_slot"`
	TargetProvider  string               `json:"target_provider,omitempty"`
	SessionMode     string               `json:"session_mode"`
	PermissionTier  string               `json:"permission_tier"`
	Prompt          string               `json:"prompt"`
	TaskSummary     string               `json:"task_summary"`
	SourceSlot      string               `json:"source_slot,omitempty"`
	SourceSessionID string               `json:"source_session_id,omitempty"`
	NativeRef       string               `json:"native_ref,omitempty"`
	Job             protocol.DispatchJob `json:"job"`
}

// handoffGateResult bundles the committed proposal card with the event that
// must be pushed after the transaction commits.
type handoffGateResult struct {
	Gate  store.Gate
	Event *store.Event
}

func parseHandoffDispatchPayload(g store.Gate) (handoffDispatchPayload, bool) {
	if g.Kind != "handoff" {
		return handoffDispatchPayload{}, false
	}
	var p handoffDispatchPayload
	if err := json.Unmarshal([]byte(g.PayloadJSON), &p); err != nil {
		return handoffDispatchPayload{}, false
	}
	if p.DispatchKind != handoffDispatchKind || p.TargetSlot == "" || p.Prompt == "" ||
		p.Job.MissionID == "" {
		return handoffDispatchPayload{}, false
	}
	return p, true
}

func normalizeHandoffProposal(in protocol.HandoffDispatchProposal) (protocol.HandoffDispatchProposal, *protocol.Error) {
	out := in
	out.MissionID = strings.TrimSpace(out.MissionID)
	if !protocol.IsSafeRef(out.MissionID, 128) {
		return protocol.HandoffDispatchProposal{}, protocol.E(protocol.CodeInvalidArgument, "mission_id is required")
	}
	out.RunID = strings.TrimSpace(out.RunID)
	if out.RunID != "" && !protocol.IsSafeRef(out.RunID, 128) {
		return protocol.HandoffDispatchProposal{}, protocol.E(protocol.CodeInvalidArgument, "run_id is invalid")
	}
	out.SourceSessionID = strings.TrimSpace(out.SourceSessionID)
	if out.SourceSessionID != "" && !protocol.IsSafeRef(out.SourceSessionID, 128) {
		return protocol.HandoffDispatchProposal{}, protocol.E(protocol.CodeInvalidArgument, "source_session_id is invalid")
	}
	out.SourceSlot = strings.TrimSpace(out.SourceSlot)
	if out.SourceSlot != "" && !localSlotRE.MatchString(out.SourceSlot) {
		return protocol.HandoffDispatchProposal{}, protocol.E(protocol.CodeInvalidArgument, "source_slot is invalid")
	}
	out.TargetSlot = strings.TrimSpace(out.TargetSlot)
	if !localSlotRE.MatchString(out.TargetSlot) {
		return protocol.HandoffDispatchProposal{}, protocol.E(protocol.CodeInvalidArgument, "target_slot is invalid")
	}
	out.SessionMode = strings.ToLower(strings.TrimSpace(out.SessionMode))
	if out.SessionMode == "" {
		out.SessionMode = protocol.HandoffSessionResume
	}
	if out.SessionMode != protocol.HandoffSessionResume && out.SessionMode != protocol.HandoffSessionNew {
		return protocol.HandoffDispatchProposal{}, protocol.E(protocol.CodeInvalidArgument, "session_mode must be resume or new")
	}
	out.PermissionTier = strings.ToLower(strings.TrimSpace(out.PermissionTier))
	if out.PermissionTier == "" {
		out.PermissionTier = protocol.HandoffPermissionReadOnly
	}
	switch out.PermissionTier {
	case protocol.HandoffPermissionReadOnly, protocol.HandoffPermissionWorkspace, protocol.HandoffPermissionElevatedOnce:
	default:
		return protocol.HandoffDispatchProposal{}, protocol.E(protocol.CodeInvalidArgument,
			"permission_tier must be readonly, workspace, or elevated_once")
	}
	out.Prompt = strings.TrimSpace(out.Prompt)
	if out.Prompt == "" {
		return protocol.HandoffDispatchProposal{}, protocol.E(protocol.CodeInvalidArgument, "prompt is required")
	}
	if len(out.Prompt) > protocol.MaxHandoffPromptBytes {
		return protocol.HandoffDispatchProposal{}, protocol.E(protocol.CodeInvalidArgument, "prompt is too long")
	}
	out.NativeSessionID = strings.TrimSpace(out.NativeSessionID)
	if out.SessionMode == protocol.HandoffSessionNew {
		out.NativeSessionID = ""
	}
	if out.NativeSessionID != "" && !protocol.ValidNativeSessionRef(out.NativeSessionID) {
		return protocol.HandoffDispatchProposal{}, protocol.E(protocol.CodeInvalidArgument, "native_session_id is invalid")
	}
	out.Title = strings.TrimSpace(out.Title)
	if utf8.RuneCountInString(out.Title) > 200 {
		out.Title = string([]rune(out.Title)[:200])
	}
	return out, nil
}

// handoffMetaToken encodes one display-only value into the proposal reference
// carried by the existing GateView.ProposalRef field. Keeping the metadata in
// that generic field means older clients still decode the card while newer
// clients can reconstruct every field without changing the frozen Wave 1 gate
// JSON surface.
func handoffMetaToken(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "-"
	}
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			continue
		}
		return "-"
	}
	return value
}

func handoffMetaRef(proposal protocol.HandoffDispatchProposal, provider string) string {
	return handoffMetaPrefix +
		"target_slot=" + handoffMetaToken(proposal.TargetSlot) +
		"|target_provider=" + handoffMetaToken(provider) +
		"|session_mode=" + handoffMetaToken(proposal.SessionMode) +
		"|permission_tier=" + handoffMetaToken(proposal.PermissionTier) +
		"|source_slot=" + handoffMetaToken(proposal.SourceSlot) +
		"|native_ref=" + handoffMetaToken(redactedSessionRef(proposal.NativeSessionID))
}

func handoffTaskSummary(proposal protocol.HandoffDispatchProposal) string {
	if strings.TrimSpace(proposal.Title) != "" {
		return summarizeText(proposal.Title, 200)
	}
	return summarizeText(proposal.Prompt, 200)
}

func handoffPayloadFor(
	proposal protocol.HandoffDispatchProposal,
	role store.RoleProfile,
	mission store.Mission,
	gateID string,
	scopeDigest string,
	expiresAt int64,
) handoffDispatchPayload {
	provider := strings.ToLower(strings.TrimSpace(role.ProviderKind))
	summary := handoffTaskSummary(proposal)
	job := protocol.DispatchJob{
		MissionID: mission.ID, Slot: proposal.TargetSlot, ProviderKind: provider,
		WorkspaceKey: mission.WorkspaceKey, Permission: proposal.PermissionTier,
		Prompt: proposal.Prompt, NativeSessionID: proposal.NativeSessionID,
		GateID: gateID, ObjectiveRef: handoffDefaultObjective,
		WorkspaceScopeDigest: scopeDigest,
	}
	return handoffDispatchPayload{
		gatePayload: gatePayload{
			Question:    summary,
			Reason:      proposal.Prompt,
			ProposalRef: handoffMetaRef(proposal, provider),
		},
		DispatchKind:    handoffDispatchKind,
		TargetSlot:      proposal.TargetSlot,
		TargetProvider:  provider,
		SessionMode:     proposal.SessionMode,
		PermissionTier:  proposal.PermissionTier,
		Prompt:          proposal.Prompt,
		TaskSummary:     summary,
		SourceSlot:      proposal.SourceSlot,
		SourceSessionID: proposal.SourceSessionID,
		NativeRef:       redactedSessionRef(proposal.NativeSessionID),
		Job:             job,
	}
}

func handoffSubject(proposal protocol.HandoffDispatchProposal, provider string, scopeDigest string, epoch, expiresAt int64) (string, *protocol.Error) {
	return canonicalSHA(map[string]any{
		"mission_id": proposal.MissionID, "run_id": proposal.RunID,
		"target_slot": proposal.TargetSlot, "target_provider": provider,
		"session_mode": proposal.SessionMode, "permission_tier": proposal.PermissionTier,
		"prompt_digest":     protocol.SHA256Hex([]byte(proposal.Prompt)),
		"native_session_id": proposal.NativeSessionID,
		"source_slot":       proposal.SourceSlot, "source_session_id": proposal.SourceSessionID,
		"epoch": epoch, "expires_at": expiresAt,
		"workspace_scope_digest": scopeDigest,
	})
}

// insertHandoffGateTx creates the pending human gate, its chat card and the
// gate.created event in the caller's transaction. The caller owns budget
// accounting and idempotency; this helper only constructs one immutable
// proposal record.
func (h *Hub) insertHandoffGateTx(
	ctx context.Context, q *store.Queries, mission store.Mission, ctrl store.ControlState,
	proposal protocol.HandoffDispatchProposal, role store.RoleProfile,
	ownerSession, ownerTurn string, now int64,
) (handoffGateResult, *protocol.Error) {
	gateID, err := idOrError("gate")
	if err != nil {
		return handoffGateResult{}, protocol.E(protocol.CodeInternal, "gate id could not be generated")
	}
	expiresAt := now + h.opts.GateTTL.Milliseconds()
	provider := strings.ToLower(strings.TrimSpace(role.ProviderKind))
	scopeDigest, pe := h.currentWorkspaceScopeDigestTx(ctx, q, mission.WorkspaceKey)
	if pe != nil {
		return handoffGateResult{}, pe
	}
	subject, se := handoffSubject(proposal, provider, scopeDigest, ctrl.Epoch, expiresAt)
	if se != nil {
		return handoffGateResult{}, se
	}
	payload := handoffPayloadFor(proposal, role, mission, gateID, scopeDigest, expiresAt)
	payload.Job.Epoch = ctrl.Epoch
	gate := store.Gate{
		ID: gateID, MissionID: mission.ID, RunID: proposal.RunID,
		OwnerSession: ownerSession, TurnID: ownerTurn,
		Kind: "handoff", IntentKey: "handoff_dispatch:" + gateID,
		SubjectHash: subject, PayloadJSON: string(marshalRaw(payload)),
		State: "pending_human", ExpiresAt: expiresAt, Rev: 1, CreatedAt: now, UpdatedAt: now,
	}
	if err := q.InsertGate(ctx, gate); err != nil {
		return handoffGateResult{}, protocol.E(protocol.CodeInternal, "handoff proposal could not be stored")
	}
	opID, err := idOrError("op")
	if err != nil {
		return handoffGateResult{}, protocol.E(protocol.CodeInternal, "proposal operation id could not be generated")
	}
	msgID, err := idOrError("msg")
	if err != nil {
		return handoffGateResult{}, protocol.E(protocol.CodeInternal, "proposal message id could not be generated")
	}
	view := gateView(gate)
	if err := q.InsertMessage(ctx, store.Message{
		ID: msgID, MissionID: mission.ID, RunID: proposal.RunID,
		SessionID: ownerSession, AuthorID: handoffProposalPrincipal, Kind: "gate.card",
		BodyJSON: string(marshalRaw(view)), EntityRef: gate.ID, OpID: opID, CreatedAt: now,
	}); err != nil {
		return handoffGateResult{}, protocol.E(protocol.CodeInternal, "handoff proposal card could not be stored")
	}
	evt := &store.Event{
		MissionID: mission.ID, Kind: "gate.created", EntityRef: gate.ID, EntityRev: gate.Rev,
		OpID: opID, ProjectionJSON: string(marshalRaw(view)), At: now,
	}
	if err := q.AppendEvent(ctx, evt); err != nil {
		return handoffGateResult{}, protocol.E(protocol.CodeInternal, "handoff proposal event could not be stored")
	}
	if err := q.InsertOperation(ctx, store.Operation{
		ID: opID, PrincipalID: handoffProposalPrincipal, MsgID: "handoff-proposal:" + gateID,
		RequestHash: subject, Kind: handoffProposalOpKind, RunID: proposal.RunID,
		SessionID: ownerSession, TurnID: ownerTurn, Epoch: ctrl.Epoch,
		PayloadJSON: string(marshalRaw(proposal)), ResultJSON: string(marshalRaw(view)),
		State: "pending_human", Rev: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		return handoffGateResult{}, protocol.E(protocol.CodeInternal, "handoff proposal operation could not be stored")
	}
	return handoffGateResult{Gate: gate, Event: evt}, nil
}

// ensureHandoffRunBudgetTx resolves the owning run, checks MaxHandoffs and
// advances the counter before a proposal is materialized. Rejected proposals
// never reach this point, so the budget can only ever tighten.
func (h *Hub) ensureHandoffRunBudgetTx(
	ctx context.Context, q *store.Queries, proposal *protocol.HandoffDispatchProposal,
	mission store.Mission, ctrl store.ControlState, now int64,
) (store.Run, error) {
	var run store.Run
	if proposal.RunID != "" {
		current, err := q.GetRun(ctx, proposal.RunID)
		if errors.Is(err, store.ErrNotFound) {
			return store.Run{}, protocol.E(protocol.CodeNotFound, "run not found")
		}
		if err != nil {
			return store.Run{}, err
		}
		if current.MissionID != mission.ID {
			return store.Run{}, protocol.E(protocol.CodeDenied, "run does not belong to this mission")
		}
		run = current
	} else {
		runs, err := q.ListRunsByMission(ctx, mission.ID)
		if err != nil {
			return store.Run{}, err
		}
		if len(runs) > 0 {
			run = runs[len(runs)-1]
			proposal.RunID = run.ID
		} else {
			runID, ie := idOrError("run")
			if ie != nil {
				return store.Run{}, protocol.E(protocol.CodeInternal, "run id could not be generated")
			}
			limits, le := resolveLimits(nil)
			if le != nil {
				return store.Run{}, le
			}
			run = store.Run{
				ID: runID, MissionID: mission.ID, PolicyRef: "core/0.1",
				ScopeRef: "scope:local", BaselineRef: "baseline:local", Epoch: ctrl.Epoch,
				LimitsJSON: encodeLimits(limits), State: "active", Rev: 1, CreatedAt: now,
			}
			if err := q.InsertRun(ctx, run); err != nil {
				return store.Run{}, err
			}
			if err := q.AppendEvent(ctx, &store.Event{
				MissionID: mission.ID, Kind: "run.created", EntityRef: run.ID, EntityRev: 1,
				ProjectionJSON: string(marshalRaw(runView(run))), At: now,
			}); err != nil {
				return store.Run{}, err
			}
			proposal.RunID = run.ID
		}
	}
	limits, err := parseLimits(run.LimitsJSON)
	if err != nil {
		return store.Run{}, protocol.E(protocol.CodeInternal, "run limits are unreadable")
	}
	if run.Handoffs >= limits.MaxHandoffs {
		return store.Run{}, protocol.E(protocol.CodeBudgetExceeded, "handoff budget exhausted")
	}
	run.Handoffs++
	run.Rev++
	if err := q.SaveRun(ctx, run); err != nil {
		return store.Run{}, err
	}
	return run, nil
}

// ProposeHandoffDispatch validates one neutral dispatch proposal, consumes the
// source run's handoff budget and persists a pending human approval gate. It
// never creates a DispatchJob and never starts an executor.
func (h *Hub) ProposeHandoffDispatch(ctx context.Context, proposal protocol.HandoffDispatchProposal) (string, error) {
	if pe := h.failClosedStopped(); pe != nil {
		return "", pe
	}
	normalized, pe := normalizeHandoffProposal(proposal)
	if pe != nil {
		return "", pe
	}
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
		mission, err := q.GetMission(ctx, normalized.MissionID)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.E(protocol.CodeNotFound, "mission not found")
		}
		if err != nil {
			return err
		}
		if mission.State == "archived" {
			return protocol.E(protocol.CodeDenied, "mission is archived")
		}
		role, err := q.GetRole(ctx, normalized.TargetSlot)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.E(protocol.CodeDenied, "target role is not enabled")
		}
		if err != nil {
			return err
		}
		if !role.Enabled {
			return protocol.E(protocol.CodeDenied, "target role is not enabled")
		}
		now := h.nowMS()
		if _, pe := h.ensureHandoffRunBudgetTx(ctx, q, &normalized, mission, ctrl, now); pe != nil {
			return pe
		}
		result, pe := h.insertHandoffGateTx(ctx, q, mission, ctrl, normalized, role,
			normalized.SourceSessionID, "", now)
		if pe != nil {
			return pe
		}
		gateID = result.Gate.ID
		push = result.Event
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

// --- Handoff consume (B5) --------------------------------------------------

func handoffResolvedNativeRef(
	ctx context.Context, q *store.Queries, mission store.Mission, payload handoffDispatchPayload,
) (string, *protocol.Error) {
	if payload.SessionMode == protocol.HandoffSessionNew {
		return "", nil
	}
	if payload.Job.NativeSessionID != "" && protocol.ValidNativeSessionRef(payload.Job.NativeSessionID) {
		return payload.Job.NativeSessionID, nil
	}
	sessions, err := q.ListSessionsByMission(ctx, mission.ID)
	if err != nil {
		return "", protocol.E(protocol.CodeUnavailable, "sessions unavailable")
	}
	var nativeRef string
	var generation int64
	for _, session := range sessions {
		if !session.Active || session.Slot != payload.TargetSlot || session.Generation < generation {
			continue
		}
		generation = session.Generation
		if protocol.ValidNativeSessionRef(session.NativeRef) {
			nativeRef = session.NativeRef
		} else {
			nativeRef = ""
		}
	}
	return nativeRef, nil
}

// gateEventProjection keeps every existing GateView field while adding the
// mission revision to gate event projections only. The gate.card message body
// remains a pure GateView.
type gateEventProjection struct {
	GateView
	MissionRev int64 `json:"mission_rev"`
}

// consumeHandoffDispatch marks an approved proposal consumed and creates the
// independently tracked run, operation and command.dispatch message in one
// immediate transaction. Replaying the decision observes the consumed gate
// and returns the same view without ever firing a second job.
func (h *Hub) consumeHandoffDispatch(ctx context.Context, approved store.Gate) (GateView, protocol.DispatchJob, *protocol.Error) {
	var out GateView
	var job protocol.DispatchJob
	fired := false
	err := h.st.Write(ctx, func(q *store.Queries) error {
		if h.failClosed.Load() {
			return protocol.E(protocol.CodeStopped, "hub is stopped")
		}
		gate, err := q.GetGate(ctx, approved.ID)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.E(protocol.CodeNotFound, "gate not found")
		}
		if err != nil {
			return err
		}
		if gate.Kind != "handoff" {
			return protocol.E(protocol.CodeInternal, "gate is not a handoff proposal")
		}
		if gate.State == "consumed" || gate.ConsumedOp != "" {
			out = gateView(gate)
			return nil
		}
		if gate.State != "approved" {
			return protocol.E(protocol.CodeGateNotPending, "gate is not approved for consumption")
		}
		if gate.Rev != approved.Rev {
			return protocol.E(protocol.CodeStaleRev, "gate revision is stale")
		}
		payload, ok := parseHandoffDispatchPayload(gate)
		if !ok {
			return protocol.E(protocol.CodeInternal, "handoff proposal payload is unreadable")
		}
		ctrl, err := q.GetControl(ctx)
		if err != nil {
			return protocol.E(protocol.CodeUnavailable, "control state unavailable")
		}
		if ctrl.Stopped {
			return protocol.E(protocol.CodeStopped, "hub is stopped")
		}
		mission, err := q.GetMission(ctx, gate.MissionID)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.E(protocol.CodeNotFound, "mission not found")
		}
		if err != nil {
			return err
		}
		if mission.State == "archived" {
			return protocol.E(protocol.CodeDenied, "mission is archived")
		}
		// Recompute the current binding scope and compare it with the digest
		// pinned in the approved proposal. A mismatch means the workspace was
		// rebound after the human approved this exact scope: refuse to consume
		// the gate or dispatch anything. Legacy proposals without a pinned
		// digest stay admissible.
		currentDigest, derr := h.currentWorkspaceScopeDigestTx(ctx, q, mission.WorkspaceKey)
		if derr != nil {
			return derr
		}
		if payload.Job.WorkspaceScopeDigest != "" && payload.Job.WorkspaceScopeDigest != currentDigest {
			return protocol.E(protocol.CodeStaleGeneration, "workspace binding changed since the handoff was approved")
		}
		permission, pe := normalizeDispatchPermission(payload.PermissionTier)
		if pe != nil {
			return pe
		}
		nativeRef, pe := handoffResolvedNativeRef(ctx, q, mission, payload)
		if pe != nil {
			return pe
		}
		now := h.nowMS()
		runID, err := idOrError("run")
		if err != nil {
			return protocol.E(protocol.CodeInternal, "run id could not be generated")
		}
		opID, err := idOrError("op")
		if err != nil {
			return protocol.E(protocol.CodeInternal, "operation id could not be generated")
		}
		msgID, err := idOrError("msg")
		if err != nil {
			return protocol.E(protocol.CodeInternal, "message id could not be generated")
		}
		limits, le := resolveLimits(nil)
		if le != nil {
			return le
		}
		run := store.Run{
			ID: runID, MissionID: mission.ID, PolicyRef: "core/0.1", ScopeRef: "scope:local",
			BaselineRef: "baseline:local", Epoch: ctrl.Epoch, LimitsJSON: encodeLimits(limits),
			State: "active", Rev: 1, CreatedAt: now,
		}
		if err := q.InsertRun(ctx, run); err != nil {
			return err
		}
		if err := q.AppendEvent(ctx, &store.Event{
			MissionID: mission.ID, Kind: "run.created", EntityRef: runID, EntityRev: 1,
			ProjectionJSON: string(marshalRaw(runView(run))), At: now,
		}); err != nil {
			return err
		}
		objective := strings.TrimSpace(payload.Job.ObjectiveRef)
		if objective == "" {
			objective = handoffDefaultObjective
		}
		currentJob := protocol.DispatchJob{
			MissionID: mission.ID, RunID: runID, OperationID: opID,
			Slot: payload.TargetSlot, ProviderKind: payload.TargetProvider,
			WorkspaceKey: mission.WorkspaceKey, Permission: permission, Prompt: payload.Prompt,
			NativeSessionID: nativeRef, GateID: gate.ID, ObjectiveRef: objective,
			Epoch: ctrl.Epoch, WorkspaceScopeDigest: currentDigest,
		}
		state := "queued"
		if h.hasDispatchHook() {
			state = "dispatched"
		}
		opResult := map[string]any{
			"run_id": runID, "state": state, "slot": payload.TargetSlot,
			"objective_ref": objective, "permission_tier": permission,
			"provider_kind": payload.TargetProvider, "workspace_key": mission.WorkspaceKey,
			"gate_id": gate.ID, "dispatch_kind": handoffDispatchKind,
		}
		// This dispatch operation is a fresh execution target, not the source
		// MCP turn. Keep the source session/turn only on the gate and proposal
		// records; the execution boundary is written by BeginExecution. Filling
		// it here would let a pre-BeginExecution failure report finalize the
		// still-active source turn or be rejected after that turn ended.
		if err := q.InsertOperation(ctx, store.Operation{
			ID: opID, PrincipalID: handoffProposalPrincipal, MsgID: "handoff-approved:" + gate.ID,
			RequestHash: gate.SubjectHash, Kind: "dispatch", RunID: runID,
			Epoch: ctrl.Epoch,
			PayloadJSON: string(marshalRaw(map[string]any{
				"slot": payload.TargetSlot, "objective_ref": objective,
				"permission_tier": permission, "provider_kind": payload.TargetProvider,
				"workspace_key": mission.WorkspaceKey, "native_ref": nativeRef,
				"prompt": payload.Prompt, "gate_id": gate.ID,
				"workspace_scope_digest": currentDigest,
			})),
			ResultJSON: string(marshalRaw(opResult)), State: "queued",
			Rev: 1, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return err
		}
		dispatchBody := map[string]any{
			"run_id": runID, "operation_id": opID, "slot": payload.TargetSlot,
			"objective_ref": objective, "permission_tier": permission,
			"provider_kind": payload.TargetProvider, "workspace_key": mission.WorkspaceKey,
			"prompt": payload.Prompt, "native_session_id": nativeRef, "state": state,
			"gate_id": gate.ID, "source_slot": payload.SourceSlot,
		}
		if err := q.InsertMessage(ctx, store.Message{
			ID: msgID, MissionID: mission.ID, RunID: runID, SessionID: gate.OwnerSession,
			AuthorID: handoffProposalPrincipal, Kind: "command.dispatch",
			BodyJSON: string(marshalRaw(dispatchBody)), OpID: opID, CreatedAt: now,
		}); err != nil {
			return err
		}
		mission.Rev++
		mission.UpdatedAt = now
		if err := q.SaveMission(ctx, mission); err != nil {
			return err
		}
		if err := q.AppendEvent(ctx, &store.Event{
			MissionID: mission.ID, Kind: "dispatch.recorded", EntityRef: runID, EntityRev: 1,
			OpID: opID,
			ProjectionJSON: string(marshalRaw(map[string]any{
				"run_id": runID, "operation_id": opID, "slot": payload.TargetSlot,
				"objective_ref": objective, "state": state, "permission_tier": permission,
				"provider_kind": payload.TargetProvider, "gate_id": gate.ID,
				"mission_rev": mission.Rev,
			})), At: now,
		}); err != nil {
			return err
		}
		gate.State = "consumed"
		gate.ConsumedOp = opID
		gate.Rev++
		gate.UpdatedAt = now
		if err := q.SaveGate(ctx, gate); err != nil {
			return err
		}
		if err := q.AppendEvent(ctx, &store.Event{
			MissionID: mission.ID, Kind: "gate.consumed", EntityRef: gate.ID, EntityRev: gate.Rev,
			OpID: opID,
			ProjectionJSON: string(marshalRaw(gateEventProjection{
				GateView: gateView(gate), MissionRev: mission.Rev,
			})), At: now,
		}); err != nil {
			return err
		}
		out = gateView(gate)
		job = currentJob
		fired = true
		return nil
	})
	if err != nil {
		return GateView{}, protocol.DispatchJob{}, publicError(err)
	}
	h.notify.Broadcast()
	if !fired {
		return out, protocol.DispatchJob{}, nil
	}
	return out, job, nil
}
