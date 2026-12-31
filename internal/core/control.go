package core

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

// stopPersistTimeout bounds the independent persistence context used by the
// kill switch. Stop must survive a cancelled caller context, but it must not
// hang forever waiting for a wedged database.
const stopPersistTimeout = 5 * time.Second

type ControlView struct {
	StreamID string `json:"stream_id"`
	Epoch    int64  `json:"epoch"`
	Stopped  bool   `json:"stopped"`
	Rev      int64  `json:"rev"`
	EventSeq int64  `json:"event_seq,omitempty"`
}

func controlView(c store.ControlState, eventSeq int64) ControlView {
	return ControlView{StreamID: c.StreamID, Epoch: c.Epoch, Stopped: c.Stopped, Rev: c.Rev, EventSeq: eventSeq}
}

// failClosedStopped reports the fail-closed latch as STOPPED for execution,
// dispatch, approval and lease entry points.
func (h *Hub) failClosedStopped() *protocol.Error {
	if h.failClosed.Load() {
		return protocol.E(protocol.CodeStopped, "hub is stopped")
	}
	return nil
}

// ControlState returns the persisted kill-switch position. It never rearms.
func (h *Hub) ControlState(ctx context.Context) (ControlView, error) {
	var c store.ControlState
	err := h.st.Read(ctx, func(q *store.Queries) error {
		var e error
		c, e = q.GetControl(ctx)
		return e
	})
	if err != nil {
		return ControlView{}, protocol.E(protocol.CodeUnavailable, "control state unavailable")
	}
	return controlView(c, 0), nil
}

// applyStopTx performs the idempotent kill-switch transition inside the
// caller's single write transaction. A repeated stop leaves the persisted
// state unchanged and reports a zero event sequence.
func (h *Hub) applyStopTx(ctx context.Context, q *store.Queries, reason string, now int64) (ControlView, int64, int64, error) {
	ctrl, err := q.GetControl(ctx)
	if err != nil {
		return ControlView{}, 0, 0, err
	}
	if ctrl.Stopped {
		return controlView(ctrl, 0), 0, 0, nil
	}
	ctrl.Stopped = true
	ctrl.Epoch++
	ctrl.Rev++
	if err := q.SaveControl(ctx, ctrl); err != nil {
		return ControlView{}, 0, 0, err
	}
	gates, err := q.ListOpenGates(ctx)
	if err != nil {
		return ControlView{}, 0, 0, err
	}
	for _, g := range gates {
		g.State = "invalidated"
		g.Rev++
		g.UpdatedAt = now
		if err := q.SaveGate(ctx, g); err != nil {
			return ControlView{}, 0, 0, err
		}
		if err := q.AppendEvent(ctx, &store.Event{
			MissionID: g.MissionID, Kind: "gate.changed", EntityRef: g.ID, EntityRev: g.Rev,
			ProjectionJSON: string(marshalRaw(gateView(g))), At: now,
		}); err != nil {
			return ControlView{}, 0, 0, err
		}
	}
	leases, err := q.ListActiveLeases(ctx)
	if err != nil {
		return ControlView{}, 0, 0, err
	}
	for _, l := range leases {
		l.State = "invalidated"
		l.Rev++
		if err := q.SaveLease(ctx, l); err != nil {
			return ControlView{}, 0, 0, err
		}
		if err := q.AppendEvent(ctx, &store.Event{
			Kind: "lease.invalidated", EntityRef: l.WorkspaceKey, EntityRev: l.Rev,
			ProjectionJSON: string(marshalRaw(map[string]any{"state": "invalidated", "fence": l.Fence})), At: now,
		}); err != nil {
			return ControlView{}, 0, 0, err
		}
	}
	if _, err := q.CancelPendingProposals(ctx, now); err != nil {
		return ControlView{}, 0, 0, err
	}
	evt := &store.Event{
		Kind: "control.stopped", EntityRef: "control:global", EntityRev: ctrl.Rev,
		ProjectionJSON: string(marshalRaw(map[string]any{
			"stopped": true, "epoch": ctrl.Epoch, "rev": ctrl.Rev, "reason": reason,
		})), At: now,
	}
	if err := q.AppendEvent(ctx, evt); err != nil {
		return ControlView{}, 0, 0, err
	}
	return controlView(ctrl, evt.Seq), evt.Seq, now, nil
}

// Stop is the atomic global kill switch. It first revokes all in-memory
// capability tokens, then in one immediate transaction advances epoch,
// persists stopped=true, invalidates every open gate and active lease, and
// cancels queued/held handoff proposals. Persistence uses an independent,
// bounded context so a cancelled caller cannot leave a stop half-applied. If
// persistence fails the hub latches fail-closed and still fires the stop hook
// with maxEpoch=-1 so executors cancel everything. A repeated Stop leaves the
// persisted state and epoch unchanged, but still notifies the independent stop
// hook with the epoch invalidated by that stop so late-arriving executions are
// cancelled.
func (h *Hub) Stop(ctx context.Context, reason string) (ControlView, error) {
	if len(reason) > 1024 {
		return ControlView{}, protocol.E(protocol.CodeInvalidArgument, "stop reason is too long")
	}
	// Revoke before the DB transaction: a failed transaction leaves the hub
	// fail-closed rather than silently accepting old tokens.
	h.tokens.revokeAll()
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopPersistTimeout)
	defer cancel()
	var out ControlView
	var (
		stoppedSeq int64
		stoppedAt  int64
	)
	err := h.st.Write(stopCtx, func(q *store.Queries) error {
		var e error
		out, stoppedSeq, stoppedAt, e = h.applyStopTx(stopCtx, q, reason, h.nowMS())
		return e
	})
	if err != nil {
		h.failClosed.Store(true)
		h.fireStopHook(-1)
		return ControlView{}, protocol.E(protocol.CodeInternal, "stop could not be persisted; hub remains fail-closed")
	}
	// Cancelling executors is an explicit post-commit action, independent of
	// push delivery and of whether this Stop advanced the epoch. Repeated Stop
	// calls still notify executors so a late-arriving dispatch is cancelled.
	h.fireStopHook(out.Epoch - 1)
	if stoppedSeq > 0 {
		h.firePushEvent(neutralEventView(stoppedSeq, "", "control.stopped", "control:global", out.Rev, "", stoppedAt))
	}
	h.notify.Broadcast()
	return out, nil
}

// StopCommand is the idempotent device-facing kill switch. A Stop is recorded
// under the same unified (device principal, msg_id) namespace as other device
// commands, so retrying the same msg_id after a Rearm replays the original
// receipt instead of stopping the new generation. Replays still notify the stop
// hook for the epoch the original stop invalidated, but never advance the
// epoch/rev or fire another push. An empty msgID degrades to Stop.
func (h *Hub) StopCommand(ctx context.Context, deviceID, msgID, reason string) (ControlView, error) {
	if msgID == "" {
		return h.Stop(ctx, reason)
	}
	if !protocol.IsSafeRef(deviceID, 256) {
		return ControlView{}, protocol.E(protocol.CodeInvalidArgument, "device_id is invalid")
	}
	if !protocol.IsSafeRef(msgID, 128) {
		return ControlView{}, protocol.E(protocol.CodeInvalidArgument, "msg_id is invalid")
	}
	if len(reason) > 1024 {
		return ControlView{}, protocol.E(protocol.CodeInvalidArgument, "stop reason is too long")
	}
	principal := "device:" + deviceID
	requestHash, pe := canonicalSHA(map[string]any{"kind": "stop", "reason": reason})
	if pe != nil {
		return ControlView{}, pe
	}
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopPersistTimeout)
	defer cancel()

	// Serialize with device commands (including Rearm) so the replay check and
	// the token revocation cannot interleave with a rearm. The lock is released
	// before the stop hook runs.
	h.cmdMu.Lock()
	out, stoppedSeq, stoppedAt, replay, err := h.stopCommandLocked(stopCtx, principal, msgID, reason, requestHash)
	h.cmdMu.Unlock()
	if err != nil {
		var pe *protocol.Error
		if errors.As(err, &pe) && pe.Code == protocol.CodeIDConflict {
			return ControlView{}, pe
		}
		h.failClosed.Store(true)
		h.fireStopHook(-1)
		return ControlView{}, protocol.E(protocol.CodeInternal, "stop could not be persisted; hub remains fail-closed")
	}
	h.fireStopHook(out.Epoch - 1)
	if !replay {
		if stoppedSeq > 0 {
			h.firePushEvent(neutralEventView(stoppedSeq, "", "control.stopped", "control:global", out.Rev, "", stoppedAt))
		}
		h.notify.Broadcast()
	}
	return out, nil
}

// stopCommandLocked implements StopCommand under h.cmdMu. It reports replay
// so the caller can skip push/notify for a cached receipt.
func (h *Hub) stopCommandLocked(ctx context.Context, principal, msgID, reason, requestHash string) (ControlView, int64, int64, bool, error) {
	// Cheap replay check before revoking capability tokens: a retried Stop
	// must not revoke the current generation's tokens while merely replaying.
	var cached *ControlView
	err := h.st.Read(ctx, func(q *store.Queries) error {
		op, e := q.GetOperationByMsg(ctx, principal, msgID)
		if errors.Is(e, store.ErrNotFound) {
			return nil
		}
		if e != nil {
			return protocol.E(protocol.CodeUnavailable, "stop idempotency lookup failed")
		}
		if op.Kind != "stop" || op.RequestHash != requestHash {
			return protocol.E(protocol.CodeIDConflict, "msg_id was already used with a different request")
		}
		var view ControlView
		if ue := json.Unmarshal([]byte(op.ResultJSON), &view); ue != nil {
			return protocol.E(protocol.CodeInternal, "stored stop receipt is unreadable")
		}
		cached = &view
		return nil
	})
	if err != nil {
		return ControlView{}, 0, 0, false, err
	}
	if cached != nil {
		return *cached, 0, 0, true, nil
	}

	// Revoke before the DB transaction: a failed transaction leaves the hub
	// fail-closed rather than silently accepting old tokens.
	h.tokens.revokeAll()
	var (
		out        ControlView
		stoppedSeq int64
		stoppedAt  int64
		replay     bool
	)
	err = h.st.Write(ctx, func(q *store.Queries) error {
		op, e := q.GetOperationByMsg(ctx, principal, msgID)
		switch {
		case e == nil:
			if op.Kind != "stop" || op.RequestHash != requestHash {
				return protocol.E(protocol.CodeIDConflict, "msg_id was already used with a different request")
			}
			var view ControlView
			if ue := json.Unmarshal([]byte(op.ResultJSON), &view); ue != nil {
				return protocol.E(protocol.CodeInternal, "stored stop receipt is unreadable")
			}
			out = view
			replay = true
			return nil
		case errors.Is(e, store.ErrNotFound):
		default:
			return protocol.E(protocol.CodeUnavailable, "stop idempotency lookup failed")
		}
		now := h.nowMS()
		var se error
		out, stoppedSeq, stoppedAt, se = h.applyStopTx(ctx, q, reason, now)
		if se != nil {
			return se
		}
		opID, ie := idOrError("op")
		if ie != nil {
			return ie
		}
		resJSON, _ := json.Marshal(out)
		payload, _ := json.Marshal(map[string]any{"kind": "stop", "reason": reason})
		return q.InsertOperation(ctx, store.Operation{
			ID: opID, PrincipalID: principal, MsgID: msgID, RequestHash: requestHash,
			Kind: "stop", Depth: 0, Epoch: out.Epoch,
			PayloadJSON: string(payload), ResultJSON: string(resJSON),
			State: "completed", Rev: 1, CreatedAt: now, UpdatedAt: now,
		})
	})
	if err != nil {
		return ControlView{}, 0, 0, false, err
	}
	return out, stoppedSeq, stoppedAt, replay, nil
}

// Rearm only accepts the currently persisted epoch. It keeps epoch unchanged,
// clears the latch, and never revives old gates, leases, tokens or proposals.
func (h *Hub) Rearm(ctx context.Context, expectedEpoch int64) (ControlView, error) {
	if expectedEpoch < 1 {
		return ControlView{}, protocol.E(protocol.CodeInvalidArgument, "expected_epoch is required")
	}
	var out ControlView
	err := h.st.Write(ctx, func(q *store.Queries) error {
		ctrl, err := q.GetControl(ctx)
		if err != nil {
			return err
		}
		if expectedEpoch != ctrl.Epoch {
			return protocol.E(protocol.CodeStaleEpoch, "rearm requires the current epoch")
		}
		if !ctrl.Stopped {
			out = controlView(ctrl, 0)
			return nil
		}
		ctrl.Stopped = false
		ctrl.Rev++
		if err := q.SaveControl(ctx, ctrl); err != nil {
			return err
		}
		evt := &store.Event{
			Kind: "control.rearmed", EntityRef: "control:global", EntityRev: ctrl.Rev,
			ProjectionJSON: string(marshalRaw(map[string]any{
				"stopped": false, "epoch": ctrl.Epoch, "rev": ctrl.Rev,
			})), At: h.nowMS(),
		}
		if err := q.AppendEvent(ctx, evt); err != nil {
			return err
		}
		out = controlView(ctrl, evt.Seq)
		return nil
	})
	if err != nil {
		return ControlView{}, err
	}
	h.failClosed.Store(false)
	h.notify.Broadcast()
	return out, nil
}
