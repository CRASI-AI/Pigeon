package core

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

var localSlotRE = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,63}$`)

const (
	adminReportDefaultSlot     = "executor"
	adminReportDefaultStatus   = "done"
	adminReportMaxSummaryBytes = 8000
	adminReportFailurePrefix   = "执行失败"
	adminReportProgressPhase   = "进度"
	adminReportStatusDone      = "done"
	adminReportStatusProgress  = "progress"
	adminReportStatusFailed    = "failed"
)

type CreateMissionInput struct {
	Title        string `json:"title"`
	WorkspaceKey string `json:"workspace_key"`
	TemplateRef  string `json:"template_ref,omitempty"`
}

type MissionView struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	WorkspaceKey string `json:"workspace_key"`
	TemplateRef  string `json:"template_ref"`
	LedgerRev    int64  `json:"ledger_rev"`
	State        string `json:"state"`
	Rev          int64  `json:"rev"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`
}

// AdminReportInput is the local-only one-line progress/result report request.
// MissionID wins when both selectors are supplied; otherwise WorkspaceKey
// selects the most recently updated active, non-archived mission.
type AdminReportInput struct {
	MissionID    string `json:"mission_id,omitempty"`
	WorkspaceKey string `json:"workspace_key,omitempty"`
	Slot         string `json:"slot,omitempty"`
	Status       string `json:"status,omitempty"`
	Summary      string `json:"summary"`
}

// AdminReportResult identifies the committed report message and its event.
type AdminReportResult struct {
	MissionID    string `json:"mission_id"`
	WorkspaceKey string `json:"workspace_key,omitempty"`
	Slot         string `json:"slot"`
	Status       string `json:"status"`
	AuthorID     string `json:"author_id"`
	MessageID    string `json:"message_id"`
	MessageKind  string `json:"message_kind"`
	EventSeq     int64  `json:"event_seq"`
	At           string `json:"at"`
}

// AdminReport writes a local operator report into a mission's chat history.
// It never fabricates a session or run: the message author is the target slot
// itself, which the clients resolve through the role table for name/avatar.
// Progress reports append an event only; done/failed reports also expose the
// neutral summary event to the optional push hook. The hook receives no body.
func (h *Hub) AdminReport(ctx context.Context, in AdminReportInput) (AdminReportResult, error) {
	if h.failClosed.Load() {
		return AdminReportResult{}, protocol.E(protocol.CodeStopped, "hub is stopped")
	}
	var stopped bool
	if err := h.st.Read(ctx, func(q *store.Queries) error {
		ctrl, err := q.GetControl(ctx)
		if err != nil {
			return err
		}
		stopped = ctrl.Stopped
		return nil
	}); err != nil {
		return AdminReportResult{}, protocol.E(protocol.CodeUnavailable, "control state unavailable")
	}
	if stopped {
		return AdminReportResult{}, protocol.E(protocol.CodeStopped, "hub is stopped")
	}
	missionID := strings.TrimSpace(in.MissionID)
	workspaceKey := strings.TrimSpace(in.WorkspaceKey)
	if missionID == "" && workspaceKey == "" {
		return AdminReportResult{}, protocol.E(protocol.CodeInvalidArgument, "mission_id or workspace_key is required")
	}
	if missionID != "" && !protocol.IsSafeRef(missionID, 128) {
		return AdminReportResult{}, protocol.E(protocol.CodeInvalidArgument, "mission_id is invalid")
	}
	if missionID == "" && !protocol.ValidWorkspaceKey(workspaceKey) {
		return AdminReportResult{}, protocol.E(protocol.CodeInvalidArgument, "workspace_key is invalid")
	}
	slot := strings.TrimSpace(in.Slot)
	if slot == "" {
		slot = adminReportDefaultSlot
	}
	if !protocol.ValidSlot(slot) {
		return AdminReportResult{}, protocol.E(protocol.CodeInvalidArgument, "slot is invalid")
	}
	status := strings.ToLower(strings.TrimSpace(in.Status))
	if status == "" {
		status = adminReportDefaultStatus
	}
	switch status {
	case adminReportStatusDone, adminReportStatusProgress, adminReportStatusFailed:
	default:
		return AdminReportResult{}, protocol.E(protocol.CodeInvalidArgument, "status must be done, progress or failed")
	}
	summary := strings.TrimSpace(in.Summary)
	if summary == "" {
		return AdminReportResult{}, protocol.E(protocol.CodeInvalidArgument, "summary is required")
	}
	if len(summary) > adminReportMaxSummaryBytes {
		return AdminReportResult{}, protocol.E(protocol.CodeInvalidArgument, "summary is too long (max 8000 bytes)")
	}

	var out AdminReportResult
	var pushEvt *protocol.EventView
	err := h.st.Write(ctx, func(q *store.Queries) error {
		ctrl, err := q.GetControl(ctx)
		if err != nil {
			return protocol.E(protocol.CodeUnavailable, "control state unavailable")
		}
		if ctrl.Stopped {
			return protocol.E(protocol.CodeStopped, "hub is stopped")
		}
		var mission store.Mission
		if missionID != "" {
			mission, err = q.GetMission(ctx, missionID)
			if errors.Is(err, store.ErrNotFound) {
				return protocol.E(protocol.CodeNotFound, "mission not found")
			}
			if err != nil {
				return err
			}
		} else {
			missions, listErr := q.ListMissions(ctx)
			if listErr != nil {
				return listErr
			}
			found := false
			for _, candidate := range missions {
				if candidate.State == "archived" || candidate.WorkspaceKey != workspaceKey {
					continue
				}
				if !found || candidate.UpdatedAt > mission.UpdatedAt ||
					(candidate.UpdatedAt == mission.UpdatedAt && candidate.ID > mission.ID) {
					mission = candidate
					found = true
				}
			}
			if !found {
				return protocol.E(protocol.CodeNotFound, "no active mission for workspace")
			}
		}
		if mission.State == "archived" {
			return protocol.E(protocol.CodeDenied, "mission is archived")
		}
		now := h.nowMS()
		msgID, err := idOrError("msg")
		if err != nil {
			return err
		}
		kind := "report.done"
		body := ""
		switch status {
		case adminReportStatusProgress:
			kind = "report.progress"
			body = string(marshalRaw(protocol.ReportProgress{
				Kind: "progress", Phase: adminReportProgressPhase, Text: summary,
			}))
		case adminReportStatusFailed:
			outcome := summary
			if !strings.HasPrefix(outcome, adminReportFailurePrefix) {
				outcome = adminReportFailurePrefix + "：" + outcome
			}
			body = string(marshalRaw(protocol.ReportDone{
				Kind: "done", Outcome: outcome, ArtifactIDs: []string{},
				OutcomeStatus: "failed", Origin: "admin_report",
			}))
		default:
			body = string(marshalRaw(protocol.ReportDone{
				Kind: "done", Outcome: summary, ArtifactIDs: []string{},
				OutcomeStatus: "done", Origin: "admin_report",
			}))
		}
		if err := q.InsertMessage(ctx, store.Message{
			ID: msgID, MissionID: mission.ID, AuthorID: slot, Kind: kind,
			BodyJSON: body, CreatedAt: now,
		}); err != nil {
			return err
		}
		evt := &store.Event{
			MissionID: mission.ID, Kind: "message.appended", EntityRef: msgID, EntityRev: 1,
			ProjectionJSON: string(marshalRaw(map[string]any{
				"message_id": msgID, "kind": kind,
			})), At: now,
		}
		if err := q.AppendEvent(ctx, evt); err != nil {
			return err
		}
		out = AdminReportResult{
			MissionID: mission.ID, WorkspaceKey: mission.WorkspaceKey, Slot: slot,
			Status: status, AuthorID: slot, MessageID: msgID, MessageKind: kind,
			EventSeq: evt.Seq, At: nowRFC(now),
		}
		if status != adminReportStatusProgress {
			pushEvt = &protocol.EventView{
				Seq: evt.Seq, MissionID: mission.ID, Kind: kind, EntityRef: msgID,
				EntityRev: 1, At: nowRFC(now),
			}
		}
		return nil
	})
	if err != nil {
		return AdminReportResult{}, err
	}
	h.notify.Broadcast()
	if pushEvt != nil {
		h.firePushEvent(*pushEvt)
	}
	return out, nil
}

func missionView(m store.Mission) MissionView {
	return MissionView{
		ID: m.ID, Title: m.Title, WorkspaceKey: m.WorkspaceKey, TemplateRef: m.TemplateRef,
		LedgerRev: m.LedgerRev, State: m.State, Rev: m.Rev,
		CreatedAt: nowRFC(m.CreatedAt), UpdatedAt: nowRFC(m.UpdatedAt),
	}
}

func (h *Hub) CreateMission(ctx context.Context, in CreateMissionInput) (MissionView, error) {
	if !protocol.IsSafeRef(in.Title, 256) || !protocol.IsSafeRef(in.WorkspaceKey, 256) {
		return MissionView{}, protocol.E(protocol.CodeInvalidArgument, "title and workspace_key are required")
	}
	if in.TemplateRef == "" {
		in.TemplateRef = "core/0.1"
	}
	if !protocol.IsSafeRef(in.TemplateRef, 256) {
		return MissionView{}, protocol.E(protocol.CodeInvalidArgument, "template_ref is invalid")
	}
	id, err := idOrError("mis")
	if err != nil {
		return MissionView{}, err
	}
	now := h.nowMS()
	m := store.Mission{
		ID: id, Title: in.Title, WorkspaceKey: in.WorkspaceKey, TemplateRef: in.TemplateRef,
		LedgerRev: 0, State: "active", Rev: 1, CreatedAt: now, UpdatedAt: now,
	}
	err = h.st.Write(ctx, func(q *store.Queries) error {
		ctrl, err := q.GetControl(ctx)
		if err != nil {
			return protocol.E(protocol.CodeUnavailable, "control state unavailable")
		}
		if ctrl.Stopped {
			return protocol.E(protocol.CodeStopped, "hub is stopped")
		}
		if err := q.InsertMission(ctx, m); err != nil {
			return err
		}
		return q.AppendEvent(ctx, &store.Event{
			MissionID: m.ID, Kind: "mission.created", EntityRef: m.ID, EntityRev: m.Rev,
			ProjectionJSON: string(marshalRaw(map[string]any{
				"title": m.Title, "workspace_key": m.WorkspaceKey, "template_ref": m.TemplateRef,
			})), At: now,
		})
	})
	if err != nil {
		return MissionView{}, err
	}
	return missionView(m), nil
}

type CreateRunInput struct {
	MissionID   string       `json:"mission_id"`
	PolicyRef   string       `json:"policy_ref,omitempty"`
	ScopeRef    string       `json:"scope_ref,omitempty"`
	BaselineRef string       `json:"baseline_ref,omitempty"`
	Limits      *LimitsInput `json:"limits,omitempty"`
}

type RunView struct {
	ID          string    `json:"id"`
	MissionID   string    `json:"mission_id"`
	PolicyRef   string    `json:"policy_ref"`
	ScopeRef    string    `json:"scope_ref"`
	BaselineRef string    `json:"baseline_ref"`
	Epoch       int64     `json:"epoch"`
	Limits      RunLimits `json:"limits"`
	Turns       int64     `json:"turns"`
	Handoffs    int64     `json:"handoffs"`
	Attempts    int64     `json:"attempts"`
	ActiveMS    int64     `json:"active_ms"`
	State       string    `json:"state"`
	Rev         int64     `json:"rev"`
	CreatedAt   string    `json:"created_at"`
}

func runView(r store.Run) RunView {
	limits, _ := parseLimits(r.LimitsJSON)
	return RunView{
		ID: r.ID, MissionID: r.MissionID, PolicyRef: r.PolicyRef, ScopeRef: r.ScopeRef,
		BaselineRef: r.BaselineRef, Epoch: r.Epoch, Limits: limits, Turns: r.Turns,
		Handoffs: r.Handoffs, Attempts: r.Attempts, ActiveMS: r.ActiveMS, State: r.State,
		Rev: r.Rev, CreatedAt: nowRFC(r.CreatedAt),
	}
}

func (h *Hub) CreateRun(ctx context.Context, in CreateRunInput) (RunView, error) {
	if pe := h.failClosedStopped(); pe != nil {
		return RunView{}, pe
	}
	if !protocol.IsSafeRef(in.MissionID, 128) {
		return RunView{}, protocol.E(protocol.CodeInvalidArgument, "mission_id is required")
	}
	if in.PolicyRef == "" {
		in.PolicyRef = "core/0.1"
	}
	if in.ScopeRef == "" {
		in.ScopeRef = "scope:local"
	}
	if in.BaselineRef == "" {
		in.BaselineRef = "baseline:local"
	}
	if !protocol.IsSafeRef(in.PolicyRef, 256) || !protocol.IsSafeRef(in.ScopeRef, 256) || !protocol.IsSafeRef(in.BaselineRef, 256) {
		return RunView{}, protocol.E(protocol.CodeInvalidArgument, "run references are invalid")
	}
	limits, pe := resolveLimits(in.Limits)
	if pe != nil {
		return RunView{}, pe
	}
	id, err := idOrError("run")
	if err != nil {
		return RunView{}, err
	}
	var out store.Run
	err = h.st.Write(ctx, func(q *store.Queries) error {
		ctrl, err := q.GetControl(ctx)
		if err != nil {
			return protocol.E(protocol.CodeUnavailable, "control state unavailable")
		}
		if ctrl.Stopped || h.failClosed.Load() {
			return protocol.E(protocol.CodeStopped, "hub is stopped")
		}
		mission, err := q.GetMission(ctx, in.MissionID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return protocol.E(protocol.CodeNotFound, "mission not found")
			}
			return err
		}
		if mission.State == "archived" {
			return protocol.E(protocol.CodeDenied, "mission is archived")
		}
		now := h.nowMS()
		out = store.Run{
			ID: id, MissionID: in.MissionID, PolicyRef: in.PolicyRef, ScopeRef: in.ScopeRef,
			BaselineRef: in.BaselineRef, Epoch: ctrl.Epoch, LimitsJSON: encodeLimits(limits),
			State: "active", Rev: 1, CreatedAt: now,
		}
		if err := q.InsertRun(ctx, out); err != nil {
			return err
		}
		return q.AppendEvent(ctx, &store.Event{
			MissionID: in.MissionID, Kind: "run.created", EntityRef: id, EntityRev: 1,
			ProjectionJSON: string(marshalRaw(runView(out))), At: now,
		})
	})
	if err != nil {
		return RunView{}, err
	}
	return runView(out), nil
}

type AttachObserveInput struct {
	MissionID  string `json:"mission_id"`
	RunID      string `json:"run_id"`
	Slot       string `json:"slot"`
	ActorID    string `json:"actor_id,omitempty"`
	NativeRef  string `json:"native_ref,omitempty"`
	BindingRef string `json:"binding_ref,omitempty"`
	TTLSeconds int64  `json:"ttl_seconds,omitempty"`
}

type AttachObserveResult struct {
	SessionID   string `json:"session_id"`
	Generation  int64  `json:"generation"`
	TurnID      string `json:"turn_id"`
	ObserveOpID string `json:"observe_op_id"`
	Epoch       int64  `json:"epoch"`
	ExpiresAt   string `json:"expires_at"`
	MissionID   string `json:"mission_id"`
	RunID       string `json:"run_id"`
	Slot        string `json:"slot"`
	Token       string `json:"token"`
}

// AttachObserve is the local-only observation grant used by the Wave 1 MCP
// smoke path. It creates one active session generation and returns the only
// plaintext capability token; only its SHA-256 digest remains in memory.
func (h *Hub) AttachObserve(ctx context.Context, in AttachObserveInput) (AttachObserveResult, error) {
	if pe := h.failClosedStopped(); pe != nil {
		return AttachObserveResult{}, pe
	}
	if !protocol.IsSafeRef(in.MissionID, 128) || !protocol.IsSafeRef(in.RunID, 128) || !localSlotRE.MatchString(in.Slot) {
		return AttachObserveResult{}, protocol.E(protocol.CodeInvalidArgument, "mission_id, run_id and a valid slot are required")
	}
	if in.ActorID == "" {
		in.ActorID = "local-observer"
	}
	if !protocol.IsSafeRef(in.ActorID, 128) {
		return AttachObserveResult{}, protocol.E(protocol.CodeInvalidArgument, "actor_id is invalid")
	}
	if in.NativeRef != "" && !protocol.IsSafeRef(in.NativeRef, 256) {
		return AttachObserveResult{}, protocol.E(protocol.CodeInvalidArgument, "native_ref is invalid")
	}
	if in.BindingRef != "" && !protocol.IsSafeRef(in.BindingRef, 256) {
		return AttachObserveResult{}, protocol.E(protocol.CodeInvalidArgument, "binding_ref is invalid")
	}
	ttl := h.opts.TokenTTL
	if in.TTLSeconds != 0 {
		if in.TTLSeconds < 1 || in.TTLSeconds > 3600 {
			return AttachObserveResult{}, protocol.E(protocol.CodeInvalidArgument, "ttl_seconds must be between 1 and 3600")
		}
		ttl = time.Duration(in.TTLSeconds) * time.Second
	}
	now := h.nowMS()
	expiresAt := h.clockNow().UTC().Add(ttl)

	var (
		sessionID string
		turnID    string
		opID      string
		gen       int64
		epoch     int64
		err       error
	)
	sessionID, err = idOrError("ses")
	if err != nil {
		return AttachObserveResult{}, err
	}
	turnID, err = idOrError("trn")
	if err != nil {
		return AttachObserveResult{}, err
	}
	opID, err = idOrError("op")
	if err != nil {
		return AttachObserveResult{}, err
	}
	if in.BindingRef == "" {
		in.BindingRef = "observe:" + sessionID
	}
	principal := principalForActor(in.ActorID)
	err = h.st.Write(ctx, func(q *store.Queries) error {
		ctrl, err := q.GetControl(ctx)
		if err != nil {
			return protocol.E(protocol.CodeUnavailable, "control state unavailable")
		}
		if ctrl.Stopped || h.failClosed.Load() {
			return protocol.E(protocol.CodeStopped, "hub is stopped")
		}
		mission, err := q.GetMission(ctx, in.MissionID)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.E(protocol.CodeNotFound, "mission not found")
		}
		if err != nil {
			return err
		}
		if mission.State == "archived" {
			return protocol.E(protocol.CodeDenied, "mission is archived")
		}
		run, err := q.GetRun(ctx, in.RunID)
		if errors.Is(err, store.ErrNotFound) || (err == nil && run.MissionID != in.MissionID) {
			return protocol.E(protocol.CodeNotFound, "run not found for mission")
		}
		if err != nil {
			return err
		}
		if run.State != "active" {
			return protocol.E(protocol.CodeRunInactive, "run is no longer active")
		}
		if err := q.DeactivateSlotSessions(ctx, in.MissionID, in.Slot, now); err != nil {
			return err
		}
		gen, err = q.NextSessionGeneration(ctx, in.MissionID, in.Slot)
		if err != nil {
			return err
		}
		epoch = ctrl.Epoch
		sess := store.Session{
			ID: sessionID, MissionID: in.MissionID, Slot: in.Slot, Generation: gen,
			Active: true, ActorID: in.ActorID, BindingRef: in.BindingRef, NativeRef: in.NativeRef,
			State: "active", RunID: in.RunID, ActiveTurnID: turnID, Rev: 1, UpdatedAt: now,
		}
		if err := q.InsertSession(ctx, sess); err != nil {
			return err
		}
		// Direct observation grants start at depth zero. They are the
		// authenticated root for all later caused_by references in this run.
		resJSON := string(marshalRaw(map[string]any{
			"observe_op_id": opID, "session_id": sessionID, "generation": gen, "turn_id": turnID,
		}))
		payload := string(marshalRaw(map[string]any{
			"slot": in.Slot, "actor_id": in.ActorID, "native_ref": in.NativeRef,
			"binding_ref": in.BindingRef, "allowed_tools": protocol.ToolNames,
		}))
		if err := q.InsertOperation(ctx, store.Operation{
			ID: opID, PrincipalID: localAdminPrincipal, MsgID: "admin:" + opID, RequestHash: protocol.SHA256Hex([]byte("observe:" + sessionID)),
			Kind: "observe_grant", RunID: in.RunID, SessionID: sessionID, TurnID: turnID, Depth: 0,
			Epoch: epoch, PayloadJSON: payload, ResultJSON: resJSON, State: "completed", Attempt: 0,
			Rev: 1, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return err
		}
		if run.Epoch != epoch {
			run.Epoch = epoch
			run.Rev++
			if err := q.SaveRun(ctx, run); err != nil {
				return err
			}
		}
		evt := &store.Event{
			MissionID: in.MissionID, Kind: "session.attached", EntityRef: sessionID, EntityRev: 1, OpID: opID,
			ProjectionJSON: string(marshalRaw(map[string]any{
				"session_id": sessionID, "slot": in.Slot, "generation": gen,
				"turn_id": turnID, "observe_op_id": opID, "epoch": epoch,
			})), At: now,
		}
		return q.AppendEvent(ctx, evt)
	})
	if err != nil {
		return AttachObserveResult{}, err
	}
	claims := tokenClaims{
		PrincipalID: principal, ActorID: in.ActorID, MissionID: in.MissionID, RunID: in.RunID,
		SessionID: sessionID, Slot: in.Slot, Generation: gen, Epoch: epoch,
		ExpiresAt: expiresAt, Tools: append([]string(nil), protocol.ToolNames...),
	}
	token, err := h.tokens.issue(claims)
	if err != nil {
		return AttachObserveResult{}, protocol.E(protocol.CodeInternal, "capability token could not be issued")
	}
	return AttachObserveResult{
		SessionID: sessionID, Generation: gen, TurnID: turnID, ObserveOpID: opID,
		Epoch: epoch, ExpiresAt: expiresAt.UTC().Format(time.RFC3339), MissionID: in.MissionID,
		RunID: in.RunID, Slot: in.Slot, Token: token,
	}, nil
}
