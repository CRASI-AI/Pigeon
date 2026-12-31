package core

import (
	"context"
	"errors"
	"time"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

type LeaseView struct {
	WorkspaceKey string `json:"workspace_key"`
	Fence        int64  `json:"fence"`
	OwnerSession string `json:"owner_session"`
	TurnID       string `json:"turn_id"`
	Epoch        int64  `json:"epoch"`
	ExpiresAt    string `json:"expires_at"`
	State        string `json:"state"`
	Rev          int64  `json:"rev"`
}

func leaseView(l store.Lease) LeaseView {
	return LeaseView{
		WorkspaceKey: l.WorkspaceKey, Fence: l.Fence, OwnerSession: l.OwnerSession,
		TurnID: l.TurnID, Epoch: l.Epoch, ExpiresAt: nowRFC(l.ExpiresAt),
		State: l.State, Rev: l.Rev,
	}
}

func (h *Hub) leaseTTL(ttl time.Duration) (time.Duration, *protocol.Error) {
	if ttl == 0 {
		ttl = h.opts.LeaseTTL
	}
	if ttl < time.Millisecond || ttl > maxLeaseTTL {
		return 0, protocol.E(protocol.CodeInvalidArgument, "lease ttl must be between 1ms and 5m")
	}
	return ttl, nil
}

func (h *Hub) leaseSession(ctx context.Context, q *store.Queries, sessionID, turnID string) (store.Session, store.Run, store.ControlState, *protocol.Error) {
	var zeroSession store.Session
	var zeroRun store.Run
	var zeroControl store.ControlState
	if h.failClosed.Load() {
		return zeroSession, zeroRun, zeroControl, protocol.E(protocol.CodeStopped, "hub is stopped")
	}
	ctrl, err := q.GetControl(ctx)
	if err != nil {
		return zeroSession, zeroRun, zeroControl, protocol.E(protocol.CodeUnavailable, "control state unavailable")
	}
	if ctrl.Stopped {
		return zeroSession, zeroRun, zeroControl, protocol.E(protocol.CodeStopped, "hub is stopped")
	}
	sess, err := q.GetSession(ctx, sessionID)
	if err != nil {
		return zeroSession, zeroRun, zeroControl, protocol.E(protocol.CodeDenied, "session is not available")
	}
	if !sess.Active {
		return zeroSession, zeroRun, zeroControl, protocol.E(protocol.CodeStaleGeneration, "session is not active")
	}
	if sess.ActiveTurnID == "" || sess.ActiveTurnID != turnID {
		return zeroSession, zeroRun, zeroControl, protocol.E(protocol.CodeSessionBusy, "lease requires the session's active turn")
	}
	run, err := q.GetRun(ctx, sess.RunID)
	if err != nil {
		return zeroSession, zeroRun, zeroControl, protocol.E(protocol.CodeDenied, "session run is not available")
	}
	if run.State != "active" {
		return zeroSession, zeroRun, zeroControl, protocol.E(protocol.CodeRunInactive, "run is no longer active")
	}
	return sess, run, ctrl, nil
}

// AcquireLease grants one workspace writer. Granting a new owner always
// increments the persisted fence, including after release, expiry, or Kill.
// Re-acquiring within the same live owner/turn is treated as a renewal at the
// same fence rather than a new grant.
func (h *Hub) AcquireLease(ctx context.Context, workspaceKey, sessionID, turnID string, ttl time.Duration) (LeaseView, error) {
	if pe := h.failClosedStopped(); pe != nil {
		return LeaseView{}, pe
	}
	if !protocol.IsSafeRef(workspaceKey, 256) || !protocol.IsSafeRef(sessionID, 128) || !protocol.IsSafeRef(turnID, 128) {
		return LeaseView{}, protocol.E(protocol.CodeInvalidArgument, "workspace_key, session_id, and turn_id are required")
	}
	ttl, pe := h.leaseTTL(ttl)
	if pe != nil {
		return LeaseView{}, pe
	}
	var out LeaseView
	err := h.st.Write(ctx, func(q *store.Queries) error {
		sess, _, ctrl, pe := h.leaseSession(ctx, q, sessionID, turnID)
		if pe != nil {
			return pe
		}
		now := h.nowMS()
		expires := now + ttl.Milliseconds()
		l, err := q.GetLease(ctx, workspaceKey)
		if errors.Is(err, store.ErrNotFound) {
			l = store.Lease{WorkspaceKey: workspaceKey, Fence: 0, Rev: 0}
		} else if err != nil {
			return err
		}
		if l.State == "active" && l.ExpiresAt > now {
			if l.OwnerSession != sess.ID || l.TurnID != turnID {
				return protocol.E(protocol.CodeLeaseBusy, "workspace already has a live writer")
			}
			if l.Epoch != ctrl.Epoch {
				return protocol.E(protocol.CodeLeaseStale, "lease epoch is stale")
			}
			l.ExpiresAt = expires
			l.Rev++
		} else {
			l.Fence++
			l.OwnerSession = sess.ID
			l.TurnID = turnID
			l.Epoch = ctrl.Epoch
			l.ExpiresAt = expires
			l.State = "active"
			l.Rev++
		}
		if err := q.SaveLease(ctx, l); err != nil {
			return err
		}
		if err := q.AppendEvent(ctx, &store.Event{
			MissionID: sess.MissionID, Kind: "lease.acquired", EntityRef: workspaceKey, EntityRev: l.Rev,
			ProjectionJSON: string(marshalRaw(leaseView(l))), At: now,
		}); err != nil {
			return err
		}
		out = leaseView(l)
		return nil
	})
	if err != nil {
		return LeaseView{}, err
	}
	return out, nil
}

// RenewLease extends the caller's matching live lease without minting a new
// fence. A missing, expired, released, invalidated or mismatched lease is
// rejected; only AcquireLease may grant a new fence.
func (h *Hub) RenewLease(ctx context.Context, workspaceKey, sessionID, turnID string, expectedFence int64, ttl time.Duration) (LeaseView, error) {
	if pe := h.failClosedStopped(); pe != nil {
		return LeaseView{}, pe
	}
	if !protocol.IsSafeRef(workspaceKey, 256) || !protocol.IsSafeRef(sessionID, 128) || !protocol.IsSafeRef(turnID, 128) {
		return LeaseView{}, protocol.E(protocol.CodeInvalidArgument, "workspace_key, session_id, and turn_id are required")
	}
	ttl, pe := h.leaseTTL(ttl)
	if pe != nil {
		return LeaseView{}, pe
	}
	var out LeaseView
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
		l, err := q.GetLease(ctx, workspaceKey)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.E(protocol.CodeLeaseStale, "workspace has no lease")
		}
		if err != nil {
			return err
		}
		now := h.nowMS()
		if l.State == "expired" || now >= l.ExpiresAt {
			return protocol.E(protocol.CodeLeaseExpired, "lease has expired")
		}
		if l.State != "active" || l.OwnerSession != sessionID || l.TurnID != turnID ||
			l.Fence != expectedFence || l.Epoch != ctrl.Epoch {
			return protocol.E(protocol.CodeLeaseStale, "lease fence or owner is stale")
		}
		// P0-03: the lease row alone is not sufficient ownership proof. The
		// session must still be active on this turn and its run must still be
		// active, otherwise a rebound/unbound or finished execution could keep
		// extending a writer lease it no longer owns.
		if _, _, _, pe := h.leaseSession(ctx, q, sessionID, turnID); pe != nil {
			return pe
		}
		l.ExpiresAt = now + ttl.Milliseconds()
		l.Rev++
		if err := q.SaveLease(ctx, l); err != nil {
			return err
		}
		missionID := ""
		if sess, se := q.GetSession(ctx, sessionID); se == nil {
			missionID = sess.MissionID
		}
		if err := q.AppendEvent(ctx, &store.Event{
			MissionID: missionID, Kind: "lease.acquired", EntityRef: workspaceKey, EntityRev: l.Rev,
			ProjectionJSON: string(marshalRaw(leaseView(l))), At: now,
		}); err != nil {
			return err
		}
		out = leaseView(l)
		return nil
	})
	if err != nil {
		return LeaseView{}, err
	}
	return out, nil
}

// ReleaseLease releases the caller's matching live fence. It never deletes the
// row, so the fence high-water mark survives forever.
func (h *Hub) ReleaseLease(ctx context.Context, workspaceKey, sessionID, turnID string, fence int64) error {
	var out error
	err := h.st.Write(ctx, func(q *store.Queries) error {
		l, err := q.GetLease(ctx, workspaceKey)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.E(protocol.CodeLeaseNotFound, "workspace has no lease")
		}
		if err != nil {
			return err
		}
		if l.State != "active" || l.Fence != fence || l.OwnerSession != sessionID || l.TurnID != turnID {
			return protocol.E(protocol.CodeLeaseStale, "lease fence or owner is stale")
		}
		now := h.nowMS()
		l.State = "released"
		l.Rev++
		if err := q.SaveLease(ctx, l); err != nil {
			return err
		}
		if err := q.AppendEvent(ctx, &store.Event{
			Kind: "lease.released", EntityRef: l.WorkspaceKey, EntityRev: l.Rev,
			ProjectionJSON: string(marshalRaw(map[string]any{"state": "released", "fence": l.Fence})), At: now,
		}); err != nil {
			return err
		}
		out = nil
		return nil
	})
	if err != nil {
		return err
	}
	return out
}

// CheckLease is the write-point fence check: owner, turn, fence, epoch, global
// stop latch, and expiry must all match.
func (h *Hub) CheckLease(ctx context.Context, workspaceKey, sessionID, turnID string, fence int64) error {
	if pe := h.failClosedStopped(); pe != nil {
		return pe
	}
	var result *protocol.Error
	err := h.st.Read(ctx, func(q *store.Queries) error {
		if h.failClosed.Load() {
			result = protocol.E(protocol.CodeStopped, "hub is stopped")
			return nil
		}
		ctrl, err := q.GetControl(ctx)
		if err != nil {
			result = protocol.E(protocol.CodeUnavailable, "control state unavailable")
			return nil
		}
		if ctrl.Stopped {
			result = protocol.E(protocol.CodeStopped, "hub is stopped")
			return nil
		}
		l, err := q.GetLease(ctx, workspaceKey)
		if errors.Is(err, store.ErrNotFound) {
			result = protocol.E(protocol.CodeLeaseNotFound, "workspace has no lease")
			return nil
		}
		if err != nil {
			result = protocol.E(protocol.CodeUnavailable, "lease state unavailable")
			return nil
		}
		if l.State == "expired" {
			result = protocol.E(protocol.CodeLeaseExpired, "lease has expired")
			return nil
		}
		if l.State != "active" || l.Fence != fence || l.OwnerSession != sessionID ||
			l.TurnID != turnID || l.Epoch != ctrl.Epoch {
			result = protocol.E(protocol.CodeLeaseStale, "lease fence or owner is stale")
			return nil
		}
		if l.ExpiresAt <= h.nowMS() {
			result = protocol.E(protocol.CodeLeaseExpired, "lease has expired")
			return nil
		}
		return nil
	})
	if err != nil {
		return protocol.E(protocol.CodeUnavailable, "lease check unavailable")
	}
	if result != nil {
		return result
	}
	return nil
}
