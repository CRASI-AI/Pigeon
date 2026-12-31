// Package core is Pigeon's domain engine. It owns missions, budgets, gates,
// capability tokens, leases and events; it never imports an MCP transport or
// any model/Harness adapter.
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
	"sync"
	"sync/atomic"
	"time"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

const (
	defaultMaxArtifactBytes = 8 << 20
	defaultWait             = 20 * time.Second
	defaultGateTTL          = 24 * time.Hour
	defaultTokenTTL         = 5 * time.Minute
	defaultLeaseTTL         = 30 * time.Second
	maxLeaseTTL             = 5 * time.Minute
)

// Options tunes local limits. Zero values select safe defaults.
type Options struct {
	StagingDir       string
	ObjectsDir       string
	MaxArtifactBytes int64
	DefaultWait      time.Duration
	GateTTL          time.Duration
	TokenTTL         time.Duration
	LeaseTTL         time.Duration
}

type Hub struct {
	st     *store.Store
	opts   Options
	tokens *tokenRegistry
	notify *notifier
	now    func() time.Time
	// failClosed latches after a Stop transaction fails so the process refuses
	// further capability-token work until restart instead of pretending Stop
	// never happened.
	failClosed atomic.Bool
	closeOnce  sync.Once
	// cmdMu serializes unified device commands so the idempotency check and
	// mutation cannot race within this process.
	cmdMu            sync.Mutex
	revokeHookMu     sync.Mutex
	revokeHook       func(deviceID string)
	rolesHookMu      sync.Mutex
	rolesChangedHook func()
	pushHookMu       sync.Mutex
	pushEventHook    func(protocol.EventView)
	dispatchHookMu   sync.Mutex
	dispatchHook     DispatchHook
	stopHookMu       sync.Mutex
	stopHook         StopHook
	missionEndedMu   sync.Mutex
	missionEndedHook MissionEndedHook
	// pushGateSeen deduplicates the gate.created notification hint. It is
	// process-local and never persisted; no domain state depends on it.
	pushGateSeen sync.Map
}

func NewHub(st *store.Store, opts Options) (*Hub, error) {
	base := filepath.Dir(st.Path())
	if opts.StagingDir == "" {
		opts.StagingDir = filepath.Join(base, "staging")
	}
	if opts.ObjectsDir == "" {
		opts.ObjectsDir = filepath.Join(base, "objects")
	}
	if opts.MaxArtifactBytes <= 0 {
		opts.MaxArtifactBytes = defaultMaxArtifactBytes
	}
	if opts.DefaultWait <= 0 {
		opts.DefaultWait = defaultWait
	}
	if opts.DefaultWait > 20*time.Second {
		opts.DefaultWait = 20 * time.Second
	}
	if opts.GateTTL <= 0 {
		opts.GateTTL = defaultGateTTL
	}
	if opts.TokenTTL <= 0 {
		opts.TokenTTL = defaultTokenTTL
	}
	if opts.LeaseTTL <= 0 {
		opts.LeaseTTL = defaultLeaseTTL
	}
	if opts.LeaseTTL > maxLeaseTTL {
		opts.LeaseTTL = maxLeaseTTL
	}
	for _, d := range []string{opts.StagingDir, opts.ObjectsDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, fmt.Errorf("core: create private data directory: %w", err)
		}
		if err := os.Chmod(d, 0o700); err != nil {
			return nil, fmt.Errorf("core: secure data directory: %w", err)
		}
	}
	return &Hub{
		st:     st,
		opts:   opts,
		tokens: newTokenRegistry(),
		notify: newNotifier(),
		now:    time.Now,
	}, nil
}

func (h *Hub) nowMS() int64 { return h.now().UTC().UnixMilli() }

func (h *Hub) clockNow() time.Time { return h.now() }

// SetRolesChangedHook installs a callback that runs asynchronously after a
// committed role change. The callback must not block on the caller; it is the
// composition layer's bridge to rebuilding derived projections such as quota
// entries. Passing nil removes the hook.
func (h *Hub) SetRolesChangedHook(fn func()) {
	h.rolesHookMu.Lock()
	h.rolesChangedHook = fn
	h.rolesHookMu.Unlock()
}

func (h *Hub) fireRolesChanged() {
	h.rolesHookMu.Lock()
	fn := h.rolesChangedHook
	h.rolesHookMu.Unlock()
	if fn == nil {
		return
	}
	go func() {
		defer func() { _ = recover() }()
		fn()
	}()
}

// SetPushEventHook installs a neutral, read-only notification sink. It is
// called asynchronously after a committed event for one of the four benign
// push kinds (gate.created, control.stopped, report.ready, report.done). The
// hook receives only summary identity fields and never projection bodies or
// message contents. Core never imports or knows about the APNs transport.
// Passing nil removes the hook.
func (h *Hub) SetPushEventHook(fn func(protocol.EventView)) {
	h.pushHookMu.Lock()
	h.pushEventHook = fn
	h.pushHookMu.Unlock()
}

// firePushEvent invokes the push hook asynchronously so a slow observer can
// never block a committed write transaction or its caller.
func (h *Hub) firePushEvent(evt protocol.EventView) {
	h.pushHookMu.Lock()
	fn := h.pushEventHook
	h.pushHookMu.Unlock()
	if fn == nil {
		return
	}
	go func() {
		defer func() { _ = recover() }()
		fn(evt)
	}()
}

// neutralEventView builds the deliberately small, read-only event summary
// handed to the push hook: identity and timing only, no projection payload.
func neutralEventView(seq int64, missionID, kind, entityRef string, entityRev int64, opID string, atMS int64) protocol.EventView {
	return protocol.EventView{
		Seq: seq, MissionID: missionID, Kind: kind, EntityRef: entityRef,
		EntityRev: entityRev, OpID: opID, At: nowRFC(atMS),
	}
}

// MissionTitle returns just the mission display title for a push summary. It
// never exposes gate payloads, message bodies, ledger entries or paths.
func (h *Hub) MissionTitle(ctx context.Context, missionID string) (string, bool) {
	if missionID == "" || !protocol.IsSafeRef(missionID, 128) {
		return "", false
	}
	var title string
	err := h.st.Read(ctx, func(q *store.Queries) error {
		m, e := q.GetMission(ctx, missionID)
		if e != nil {
			return e
		}
		title = m.Title
		return nil
	})
	if err != nil {
		return "", false
	}
	return title, true
}

// PushEventMetadata returns the narrow, read-only structural summary used by
// the optional lock-screen push hook. It reads mission identity, gate kind and
// owner role, handoff target role, report author role and report outcome class
// in one read transaction. It never copies message bodies, gate questions,
// options, reasons, paths, error details, balances or tokens into the result.
// It is the zero-preview baseline: Preview is always empty.
func (h *Hub) PushEventMetadata(ctx context.Context, ev protocol.EventView) protocol.PushMetadata {
	return h.PushEventMetadataWithPreview(ctx, ev, false)
}

// PushEventMetadataWithPreview is the opt-in variant of PushEventMetadata. It
// reads exactly the same bounded metadata and, only when includePreview is
// true, copies a rune-bounded raw candidate (report outcome or gate prompt/
// question/reason) into Preview. The candidate is never logged and is forced
// through the sanitizer in internal/apns before it can reach an APNs payload.
func (h *Hub) PushEventMetadataWithPreview(ctx context.Context, ev protocol.EventView, includePreview bool) protocol.PushMetadata {
	var meta protocol.PushMetadata
	if ev.MissionID != "" && !protocol.IsSafeRef(ev.MissionID, 128) {
		return meta
	}
	err := h.st.Read(ctx, func(q *store.Queries) error {
		if ev.MissionID != "" {
			if m, err := q.GetMission(ctx, ev.MissionID); err == nil {
				meta.MissionTitle = m.Title
				meta.WorkspaceKey = m.WorkspaceKey
			}
		}
		switch ev.Kind {
		case "gate.created":
			fillGatePushMetadata(ctx, q, ev, &meta, includePreview)
		case "report.ready", "report.done":
			fillReportPushMetadata(ctx, q, ev, &meta, includePreview)
		}
		return nil
	})
	if err != nil {
		return protocol.PushMetadata{}
	}
	return meta
}

const maxPushPreviewSourceRunes = 512

func truncatePushPreviewSource(raw string) string {
	value := strings.TrimSpace(raw)
	runes := []rune(value)
	if len(runes) > maxPushPreviewSourceRunes {
		runes = runes[:maxPushPreviewSourceRunes]
	}
	return strings.TrimSpace(string(runes))
}

func fillGatePushMetadata(ctx context.Context, q *store.Queries, ev protocol.EventView, meta *protocol.PushMetadata, includePreview bool) {
	gateID := strings.TrimSpace(ev.EntityRef)
	if gateID == "" || !protocol.IsSafeRef(gateID, 256) {
		return
	}
	gate, err := q.GetGate(ctx, gateID)
	if err != nil || (ev.MissionID != "" && gate.MissionID != ev.MissionID) {
		return
	}
	meta.GateKind = normalizePushGateKind(gate.Kind)
	if gate.OwnerSession != "" && protocol.IsSafeRef(gate.OwnerSession, 256) {
		if sess, err := q.GetSession(ctx, gate.OwnerSession); err == nil {
			meta.RoleName = pushRoleDisplayName(ctx, q, sess.Slot)
		}
	}
	var payload struct {
		TargetSlot   string `json:"target_slot"`
		Question     string `json:"question"`
		Reason       string `json:"reason"`
		Prompt       string `json:"prompt"`
		ObjectiveRef string `json:"objective_ref"`
	}
	if err := json.Unmarshal([]byte(gate.PayloadJSON), &payload); err != nil {
		return
	}
	if includePreview {
		meta.Preview = truncatePushPreviewSource(gatePushPreviewSource(meta.GateKind, payload.Reason, payload.Question, payload.Prompt, payload.ObjectiveRef))
	}
	if gate.Kind == "handoff" {
		targetSlot := strings.TrimSpace(payload.TargetSlot)
		if targetSlot != "" && protocol.ValidSlot(targetSlot) {
			meta.TargetRoleName = pushRoleDisplayName(ctx, q, targetSlot)
		}
	}
}

func gatePushPreviewSource(gateKind, reason, question, prompt, objectiveRef string) string {
	switch gateKind {
	case "risk":
		if value := strings.TrimSpace(reason); value != "" {
			return value
		}
		return strings.TrimSpace(question)
	case "handoff":
		if value := strings.TrimSpace(prompt); value != "" {
			return value
		}
		return strings.TrimSpace(objectiveRef)
	default:
		return strings.TrimSpace(question)
	}
}

func fillReportPushMetadata(ctx context.Context, q *store.Queries, ev protocol.EventView, meta *protocol.PushMetadata, includePreview bool) {
	msg, ok := lookupPushReportMessage(ctx, q, ev)
	if !ok {
		return
	}
	slot := ""
	if msg.SessionID != "" && protocol.IsSafeRef(msg.SessionID, 256) {
		if sess, err := q.GetSession(ctx, msg.SessionID); err == nil {
			slot = sess.Slot
		}
	}
	if slot == "" {
		slot = strings.TrimSpace(msg.AuthorID)
	}
	meta.RoleName = pushRoleDisplayName(ctx, q, slot)
	if ev.Kind != "report.done" {
		return
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal([]byte(msg.BodyJSON), &body); err != nil {
		return
	}
	if raw, ok := body["artifact_ids"]; ok {
		var ids []json.RawMessage
		if json.Unmarshal(raw, &ids) == nil {
			meta.ArtifactCount = len(ids)
		}
	}
	meta.OutcomeStatus = classifyPushOutcome(body)
	if includePreview {
		meta.Preview = truncatePushPreviewSource(pushRawString(body["outcome"]))
	}
}

func lookupPushReportMessage(ctx context.Context, q *store.Queries, ev protocol.EventView) (store.Message, bool) {
	matchesEvent := func(m store.Message) bool {
		return m.Kind == ev.Kind && (ev.MissionID == "" || m.MissionID == ev.MissionID)
	}
	if id := strings.TrimSpace(ev.EntityRef); id != "" && protocol.IsSafeRef(id, 256) {
		if m, err := q.GetMessage(ctx, id); err == nil && matchesEvent(m) {
			return m, true
		}
	}
	if ev.OpID == "" || ev.MissionID == "" || !protocol.IsSafeRef(ev.MissionID, 128) {
		return store.Message{}, false
	}
	messages, err := q.ListMessagesByMission(ctx, ev.MissionID)
	if err != nil {
		return store.Message{}, false
	}
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		if m.OpID == ev.OpID && matchesEvent(m) {
			return m, true
		}
	}
	return store.Message{}, false
}

func classifyPushOutcome(body map[string]json.RawMessage) string {
	bodyKind := pushRawString(body["kind"])
	status := strings.ToLower(strings.TrimSpace(pushRawString(body["status"])))
	outcome := pushRawString(body["outcome"])
	origin := strings.ToLower(strings.TrimSpace(pushRawString(body["origin"])))
	outcomeStatus := strings.ToLower(strings.TrimSpace(pushRawString(body["outcome_status"])))
	legacyExternalMarker := pushRawBool(body["external_sync"]) ||
		strings.EqualFold(strings.TrimSpace(pushRawString(body["external_sync"])), "external_sync") ||
		status == "external_sync" ||
		strings.EqualFold(strings.TrimSpace(bodyKind), "external_sync") ||
		strings.Contains(outcome, "【外部会话同步】") ||
		strings.Contains(strings.ToLower(outcome), "external_sync")
	// Structured origin wins over every legacy marker and over outcome_status.
	if origin == "external_sync" {
		return "external_sync"
	}
	// Legacy external markers only apply when no structured origin was stored.
	if origin == "" && legacyExternalMarker {
		return "external_sync"
	}
	// Structured outcome_status wins over conflicting legacy text/booleans.
	if outcomeStatus == "failed" || outcomeStatus == "interrupted" {
		return "failed"
	}
	if outcomeStatus == "done" {
		return "done"
	}
	if pushRawBool(body["failed"]) || status == "failed" || status == "error" ||
		strings.HasPrefix(strings.TrimSpace(outcome), "执行失败") {
		return "failed"
	}
	return "done"
}

func pushRawString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	return value
}

func pushRawBool(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var value bool
	if json.Unmarshal(raw, &value) != nil {
		return false
	}
	return value
}

func normalizePushGateKind(kind string) string {
	switch strings.TrimSpace(kind) {
	case "risk", "handoff", "plan", "scope_change", "question":
		return strings.TrimSpace(kind)
	default:
		return "question"
	}
}

func pushRoleDisplayName(ctx context.Context, q *store.Queries, slot string) string {
	slot = strings.TrimSpace(slot)
	if slot == "" || !protocol.ValidSlot(slot) {
		return ""
	}
	role, err := q.GetRole(ctx, slot)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(role.DisplayName)
}

// Call is the single business entry point for all four upstream tools. Auth
// happens before request parsing; all writes happen in short transactions.
func (h *Hub) Call(ctx context.Context, token, tool string, rawArgs []byte) (out protocol.Receipt) {
	defer func() {
		if r := recover(); r != nil {
			out = protocol.NewErrorReceipt("", "", protocol.CodeInternal, "internal engine failure", false)
		}
	}()
	claims, aerr := h.preAuth(ctx, token, tool)
	if aerr != nil {
		return protocol.NewErrorReceipt("", "", aerr.Code, aerr.Message, aerr.Retryable)
	}
	req, derr := protocol.DecodeRequest(tool, rawArgs)
	if derr != nil {
		return protocol.NewErrorReceipt("", "", derr.Code, derr.Message, derr.Retryable)
	}
	if e := matchesEnvelope(claims, req); e != nil {
		return protocol.NewErrorReceipt(req.MsgID, "", e.Code, e.Message, e.Retryable)
	}

	var (
		r   protocol.Receipt
		err error
	)
	switch tool {
	case protocol.ToolReport:
		r, err = h.handleReport(ctx, claims, req)
	case protocol.ToolAskHuman:
		r, err = h.handleAskHumanWithPush(ctx, claims, req)
	case protocol.ToolGateWait:
		r, err = h.handleGateWait(ctx, claims, req)
	case protocol.ToolHandoff:
		r, err = h.handleHandoff(ctx, claims, req)
	default:
		err = protocol.E(protocol.CodeUnsupported, "unsupported tool")
	}
	if err != nil {
		pe := publicError(err)
		return protocol.NewErrorReceipt(req.MsgID, "", pe.Code, pe.Message, pe.Retryable)
	}
	if r.V == "" {
		r.V = protocol.Version
	}
	if r.MsgID == "" {
		r.MsgID = req.MsgID
	}
	return r
}

// handleAskHumanWithPush watches the committed event log while ask_human is
// waiting for a decision. gate.created is appended by handleAskHuman, which
// may then block for up to 20 seconds; watching committed rows from Call lets
// the neutral push hook observe it promptly without changing ask.go's
// business flow. The hook only receives the zero-projection EventView.
func (h *Hub) handleAskHumanWithPush(ctx context.Context, claims tokenClaims, req *protocol.Request) (protocol.Receipt, error) {
	h.pushHookMu.Lock()
	enabled := h.pushEventHook != nil
	h.pushHookMu.Unlock()
	if !enabled {
		return h.handleAskHuman(ctx, claims, req)
	}
	start, err := h.HighWater(ctx)
	if err != nil {
		return h.handleAskHuman(ctx, claims, req)
	}
	watchCtx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		h.watchGateCreatedEvents(watchCtx, start)
	}()
	defer func() {
		cancel()
		wg.Wait()
	}()
	receipt, callErr := h.handleAskHuman(ctx, claims, req)
	// A wait_ms == 0 ask returns before the watcher's next tick. Scan once
	// synchronously (with a short detached context) before stopping the
	// watcher; sync.Map deduplication makes this race-free with the ticker.
	scanCtx, scanCancel := context.WithTimeout(context.Background(), 2*time.Second)
	h.scanGateCreatedEvents(scanCtx, start)
	scanCancel()
	return receipt, callErr
}

// watchGateCreatedEvents polls committed events (never uncommitted
// transactions) while an ask_human call waits. Polling stops as soon as the
// ask handler returns or the process shuts down.
func (h *Hub) watchGateCreatedEvents(ctx context.Context, after int64) {
	cursor := after
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		batch, err := h.EventsAfter(ctx, cursor, 200)
		if err != nil {
			continue
		}
		for _, ev := range batch.Events {
			if ev.Seq > cursor {
				cursor = ev.Seq
			}
			h.noteGateCreatedEvent(ev)
		}
	}
}

func (h *Hub) scanGateCreatedEvents(ctx context.Context, after int64) {
	cursor := after
	for i := 0; i < 100; i++ {
		batch, err := h.EventsAfter(ctx, cursor, 200)
		if err != nil || len(batch.Events) == 0 {
			return
		}
		for _, ev := range batch.Events {
			cursor = ev.Seq
			h.noteGateCreatedEvent(ev)
		}
		if !batch.HasMore {
			return
		}
	}
}

func (h *Hub) noteGateCreatedEvent(ev protocol.EventView) {
	if ev.Kind != "gate.created" {
		return
	}
	if ev.EntityRef == "" {
		return
	}
	if _, loaded := h.pushGateSeen.LoadOrStore(ev.EntityRef, struct{}{}); loaded {
		return
	}
	h.firePushEvent(protocol.EventView{
		Seq: ev.Seq, MissionID: ev.MissionID, Kind: ev.Kind, EntityRef: ev.EntityRef,
		EntityRev: ev.EntityRev, OpID: ev.OpID, At: ev.At,
	})
}

func (h *Hub) preAuth(ctx context.Context, token, tool string) (tokenClaims, *protocol.Error) {
	if h.failClosed.Load() {
		return tokenClaims{}, protocol.E(protocol.CodeStopped, "hub is stopped")
	}
	var (
		ctrl store.ControlState
		err  error
	)
	readErr := h.st.Read(ctx, func(q *store.Queries) error {
		ctrl, err = q.GetControl(ctx)
		return err
	})
	if readErr != nil {
		return tokenClaims{}, protocol.E(protocol.CodeUnavailable, "hub state unavailable")
	}
	if ctrl.Stopped {
		return tokenClaims{}, protocol.E(protocol.CodeStopped, "hub is stopped")
	}
	claims, te := h.tokens.lookup(token, h.clockNow())
	if te != nil {
		return tokenClaims{}, te
	}
	if claims.Epoch != ctrl.Epoch {
		return tokenClaims{}, protocol.E(protocol.CodeStaleEpoch, "capability token is from an older epoch")
	}
	if !claims.allows(tool) {
		return tokenClaims{}, protocol.E(protocol.CodeDenied, "capability token does not allow this tool")
	}
	return claims, nil
}

func matchesEnvelope(c tokenClaims, r *protocol.Request) *protocol.Error {
	if c.MissionID != r.MissionID || c.RunID != r.RunID || c.SessionID != r.SessionID {
		return protocol.E(protocol.CodeDenied, "identity binding does not match capability token")
	}
	if c.Generation != r.Generation {
		return protocol.E(protocol.CodeStaleGeneration, "session generation does not match capability token")
	}
	return nil
}

// bindRequestTx rechecks the current database binding inside the transaction
// that will mutate state. It deliberately does not require run.state=active so
// that an idempotent receipt can still be replayed before that check.
func (h *Hub) bindRequestTx(ctx context.Context, q *store.Queries, claims tokenClaims, req *protocol.Request) (store.ControlState, store.Session, store.Run, *protocol.Error) {
	var zero store.ControlState
	ctrl, err := q.GetControl(ctx)
	if err != nil {
		return zero, store.Session{}, store.Run{}, protocol.E(protocol.CodeUnavailable, "hub state unavailable")
	}
	if ctrl.Stopped {
		return zero, store.Session{}, store.Run{}, protocol.E(protocol.CodeStopped, "hub is stopped")
	}
	if claims.Epoch != ctrl.Epoch {
		return zero, store.Session{}, store.Run{}, protocol.E(protocol.CodeStaleEpoch, "capability token is from an older epoch")
	}
	sess, err := q.GetSession(ctx, req.SessionID)
	if err != nil {
		return zero, store.Session{}, store.Run{}, protocol.E(protocol.CodeDenied, "session is not available")
	}
	if sess.MissionID != req.MissionID || sess.RunID != req.RunID || sess.Generation != req.Generation || !sess.Active || sess.ActorID != claims.ActorID {
		return zero, store.Session{}, store.Run{}, protocol.E(protocol.CodeStaleGeneration, "session generation is no longer active")
	}
	run, err := q.GetRun(ctx, req.RunID)
	if err != nil || run.MissionID != req.MissionID {
		return zero, store.Session{}, store.Run{}, protocol.E(protocol.CodeDenied, "run is not available")
	}
	return ctrl, sess, run, nil
}

func (h *Hub) requireRunActive(run store.Run) *protocol.Error {
	if run.State != "active" {
		return protocol.E(protocol.CodeRunInactive, "run is no longer active")
	}
	return nil
}

// parentForRequest validates caused_by and returns the operation depth to use
// for a new non-handoff request.
func (h *Hub) parentForRequest(ctx context.Context, q *store.Queries, req *protocol.Request) (store.Operation, *protocol.Error) {
	parent, err := q.GetOperationByID(ctx, req.CausedBy)
	if err != nil {
		return store.Operation{}, protocol.E(protocol.CodeDenied, "caused_by is not a known operation")
	}
	if parent.RunID != req.RunID {
		return store.Operation{}, protocol.E(protocol.CodeDenied, "caused_by belongs to another run")
	}
	switch parent.Kind {
	case "observe_grant", protocol.ToolReport, protocol.ToolAskHuman, protocol.ToolGateWait, protocol.ToolHandoff:
	default:
		return store.Operation{}, protocol.E(protocol.CodeDenied, "caused_by is not an admissible causal operation")
	}
	// Within a session a request may refer to its own prior operation. A
	// handoff proposal is the one cross-session causal edge (it is how a
	// successor turn would reference the old slot's proposal). Do not let a
	// caller splice an unrelated session's operation into this authorization
	// chain.
	if parent.SessionID != req.SessionID && parent.Kind != protocol.ToolHandoff {
		return store.Operation{}, protocol.E(protocol.CodeDenied, "caused_by belongs to another session")
	}
	return parent, nil
}

func (h *Hub) existingReceiptTx(ctx context.Context, q *store.Queries, claims tokenClaims, req *protocol.Request) (protocol.Receipt, bool, *protocol.Error) {
	op, err := q.GetOperationByMsg(ctx, claims.PrincipalID, req.MsgID)
	if errors.Is(err, store.ErrNotFound) {
		return protocol.Receipt{}, false, nil
	}
	if err != nil {
		return protocol.Receipt{}, false, protocol.E(protocol.CodeInternal, "idempotency lookup failed")
	}
	if op.RequestHash != req.Hash {
		return protocol.Receipt{}, false, protocol.E(protocol.CodeIDConflict, "msg_id was already used with a different request")
	}
	r, err := protocol.UnmarshalReceipt([]byte(op.ResultJSON))
	if err != nil {
		return protocol.Receipt{}, false, protocol.E(protocol.CodeInternal, "stored receipt is unreadable")
	}
	return r, true, nil
}

func publicError(err error) *protocol.Error {
	var pe *protocol.Error
	if errors.As(err, &pe) {
		return pe
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return protocol.ER(protocol.CodeUnavailable, "request was cancelled")
	}
	return protocol.E(protocol.CodeInternal, "internal engine failure")
}

func marshalRaw(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return b
}

func nowRFC(ms int64) string {
	if ms == 0 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format(time.RFC3339)
}

func principalForActor(actor string) string {
	sum := sha256.Sum256([]byte(actor))
	return "prn_" + hex.EncodeToString(sum[:16])
}

func idOrError(prefix string) (string, error) {
	id, err := protocol.NewID(prefix)
	if err != nil {
		return "", fmt.Errorf("generate %s id: %w", prefix, err)
	}
	return id, nil
}
