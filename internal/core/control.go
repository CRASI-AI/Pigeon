package core

import (
	"context"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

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

// Stop is the atomic global kill switch. It first revokes all in-memory
// capability tokens, then in one immediate transaction advances epoch,
// persists stopped=true, invalidates every open gate and active lease, and
// cancels queued/held handoff proposals. A repeated Stop leaves the persisted
// state and epoch unchanged, but still notifies the independent stop hook so
// late-arriving executions are cancelled.
func (h *Hub) Stop(ctx context.Context, reason string) (ControlView, error) {
	if len(reason) > 1024 {
		return ControlView{}, protocol.E(protocol.CodeInvalidArgument, "stop reason is too long")
	}
	// Revoke before the DB transaction: a failed transaction leaves the hub
	// fail-closed rather than silently accepting old tokens.
	h.tokens.revokeAll()
	var out ControlView
	var (
		stoppedSeq int64
		stoppedAt  int64
	)
	err := h.st.Write(ctx, func(q *store.Queries) error {
		ctrl, err := q.GetControl(ctx)
		if err != nil {
			return err
		}
		now := h.nowMS()
		if ctrl.Stopped {
			out = controlView(ctrl, 0)
			return nil
		}
		ctrl.Stopped = true
		ctrl.Epoch++
		ctrl.Rev++
		if err := q.SaveControl(ctx, ctrl); err != nil {
			return err
		}
		gates, err := q.ListOpenGates(ctx)
		if err != nil {
			return err
		}
		for _, g := range gates {
			g.State = "invalidated"
			g.Rev++
			g.UpdatedAt = now
			if err := q.SaveGate(ctx, g); err != nil {
				return err
			}
			if err := q.AppendEvent(ctx, &store.Event{
				MissionID: g.MissionID, Kind: "gate.changed", EntityRef: g.ID, EntityRev: g.Rev,
				ProjectionJSON: string(marshalRaw(gateView(g))), At: now,
			}); err != nil {
				return err
			}
		}
		leases, err := q.ListActiveLeases(ctx)
		if err != nil {
			return err
		}
		for _, l := range leases {
			l.State = "invalidated"
			l.Rev++
			if err := q.SaveLease(ctx, l); err != nil {
				return err
			}
			if err := q.AppendEvent(ctx, &store.Event{
				Kind: "lease.invalidated", EntityRef: l.WorkspaceKey, EntityRev: l.Rev,
				ProjectionJSON: string(marshalRaw(map[string]any{"state": "invalidated", "fence": l.Fence})), At: now,
			}); err != nil {
				return err
			}
		}
		if _, err := q.CancelPendingProposals(ctx, now); err != nil {
			return err
		}
		evt := &store.Event{
			Kind: "control.stopped", EntityRef: "control:global", EntityRev: ctrl.Rev,
			ProjectionJSON: string(marshalRaw(map[string]any{
				"stopped": true, "epoch": ctrl.Epoch, "rev": ctrl.Rev, "reason": reason,
			})), At: now,
		}
		if err := q.AppendEvent(ctx, evt); err != nil {
			return err
		}
		stoppedSeq = evt.Seq
		stoppedAt = now
		out = controlView(ctrl, evt.Seq)
		return nil
	})
	if err != nil {
		h.failClosed.Store(true)
		return ControlView{}, protocol.E(protocol.CodeInternal, "stop could not be persisted; hub remains fail-closed")
	}
	// Cancelling executors is an explicit post-commit action, independent of
	// push delivery and of whether this Stop advanced the epoch. Repeated Stop
	// calls still notify executors so a late-arriving dispatch is cancelled.
	h.fireStopHook()
	if stoppedSeq > 0 {
		h.firePushEvent(neutralEventView(stoppedSeq, "", "control.stopped", "control:global", out.Rev, "", stoppedAt))
	}
	h.notify.Broadcast()
	return out, nil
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
