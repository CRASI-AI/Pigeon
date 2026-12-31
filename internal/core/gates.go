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
	"unicode"
	"unicode/utf8"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

const (
	maxDispatchPromptBytes = 32 << 10
	maxWorkspaceExtraPaths = 32
	maxWorkspaceHints      = 16
	maxExecutionReplyBytes = 128 << 10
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
	expiresAt int64,
) handoffDispatchPayload {
	provider := strings.ToLower(strings.TrimSpace(role.ProviderKind))
	summary := handoffTaskSummary(proposal)
	job := protocol.DispatchJob{
		MissionID: mission.ID, Slot: proposal.TargetSlot, ProviderKind: provider,
		WorkspaceKey: mission.WorkspaceKey, Permission: proposal.PermissionTier,
		Prompt: proposal.Prompt, NativeSessionID: proposal.NativeSessionID,
		GateID: gateID, ObjectiveRef: handoffDefaultObjective,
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

func handoffSubject(proposal protocol.HandoffDispatchProposal, provider string, epoch, expiresAt int64) (string, *protocol.Error) {
	return canonicalSHA(map[string]any{
		"mission_id": proposal.MissionID, "run_id": proposal.RunID,
		"target_slot": proposal.TargetSlot, "target_provider": provider,
		"session_mode": proposal.SessionMode, "permission_tier": proposal.PermissionTier,
		"prompt_digest":     protocol.SHA256Hex([]byte(proposal.Prompt)),
		"native_session_id": proposal.NativeSessionID,
		"source_slot":       proposal.SourceSlot, "source_session_id": proposal.SourceSessionID,
		"epoch": epoch, "expires_at": expiresAt,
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
	subject, se := handoffSubject(proposal, provider, ctrl.Epoch, expiresAt)
	if se != nil {
		return handoffGateResult{}, se
	}
	payload := handoffPayloadFor(proposal, role, mission, gateID, expiresAt)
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
		if _, err := q.GetWorkspaceBinding(ctx, mission.WorkspaceKey); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return protocol.E(protocol.CodeInvalidArgument, "workspace binding is not configured")
			}
			return err
		}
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
		}
		subject, se := canonicalSHA(map[string]any{
			"mission_id": mission.ID, "run_id": runID, "slot": req.Slot,
			"provider_kind": provider, "permission_tier": permission,
			"prompt_digest":     protocol.SHA256Hex([]byte(retryPrompt)),
			"native_session_id": req.NativeSessionID, "objective_ref": objective,
			"model": job.Model, "reasoning_effort": job.ReasoningEffort,
			"attachment_ids": job.AttachmentIDs, "source_operation_id": req.OperationID,
			"epoch": ctrl.Epoch, "expires_at": expiresAt,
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
				"source_operation_id": req.OperationID,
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
		if err := q.InsertOperation(ctx, store.Operation{
			ID: opID, PrincipalID: handoffProposalPrincipal, MsgID: "handoff-approved:" + gate.ID,
			RequestHash: gate.SubjectHash, Kind: "dispatch", RunID: runID,
			SessionID: gate.OwnerSession, TurnID: gate.TurnID, Epoch: ctrl.Epoch,
			PayloadJSON: string(marshalRaw(map[string]any{
				"slot": payload.TargetSlot, "objective_ref": objective,
				"permission_tier": permission, "provider_kind": payload.TargetProvider,
				"workspace_key": mission.WorkspaceKey, "native_ref": nativeRef,
				"prompt": payload.Prompt, "gate_id": gate.ID,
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
		ctrl, m, err := validateExecutionScope(ctx, q, job.MissionID, job.RunID)
		if err != nil {
			return err
		}
		if strings.TrimSpace(job.OperationID) == "" {
			return protocol.E(protocol.CodeInvalidArgument, "execution job operation id is required")
		}
		op, opErr := q.GetOperationByID(ctx, job.OperationID)
		if errors.Is(opErr, store.ErrNotFound) {
			return protocol.E(protocol.CodeStaleEpoch, "dispatch operation is not available")
		}
		if opErr != nil {
			return opErr
		}
		// A delayed dispatch hook may run after Stop/Rearm. Only the original
		// persisted operation's epoch can authorize execution; a fresh
		// operation on the same run (for example an elevated retry) stays legal.
		if op.Epoch != ctrl.Epoch {
			return protocol.E(protocol.CodeStaleEpoch, "dispatch operation epoch is stale")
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
		permission := strings.ToLower(strings.TrimSpace(job.Permission))
		if permission == "workspace" || permission == "elevated_once" {
			lease, leaseErr := q.GetLease(ctx, job.WorkspaceKey)
			if leaseErr != nil && !errors.Is(leaseErr, store.ErrNotFound) {
				return leaseErr
			}
			if leaseErr == nil && lease.State == "active" && lease.ExpiresAt > now {
				return protocol.E(protocol.CodeLeaseBusy, "workspace already has a live writer")
			}
		}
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

// RenewWorkspaceLease extends the caller's matching live fence through the
// strict renewal state machine and returns its neutral protocol projection.
func (h *Hub) RenewWorkspaceLease(ctx context.Context, workspaceKey, sessionID, turnID string, expectedFence int64, ttlMS int64) (protocol.WorkspaceLease, error) {
	lease, err := h.RenewLease(ctx, workspaceKey, sessionID, turnID, expectedFence, time.Duration(ttlMS)*time.Millisecond)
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
	summary := truncatedUTF8(strings.TrimSpace(report.Summary), maxExecutionReplyBytes)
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
