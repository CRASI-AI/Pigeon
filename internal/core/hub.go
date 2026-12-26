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
		r, err = h.handleAskHuman(ctx, claims, req)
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
