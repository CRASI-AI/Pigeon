package core

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

// notifier is a broadcast edge-triggered wake mechanism. Every waiter takes a
// channel before re-reading state, so a decision committed concurrently cannot
// be missed between the read and the wait.
type notifier struct {
	mu sync.Mutex
	ch chan struct{}
}

func newNotifier() *notifier { return &notifier{ch: make(chan struct{})} }

func (n *notifier) Chan() <-chan struct{} {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.ch
}

func (n *notifier) Broadcast() {
	n.mu.Lock()
	close(n.ch)
	n.ch = make(chan struct{})
	n.mu.Unlock()
}

type gatePayload struct {
	Question    string   `json:"question"`
	Options     []string `json:"options,omitempty"`
	ProposalRef string   `json:"proposal_ref,omitempty"`
	Reason      string   `json:"reason,omitempty"`
}

type gateDecision struct {
	Decision       string `json:"decision"`
	ReplyText      string `json:"reply_text,omitempty"`
	SelectedOption string `json:"selected_option,omitempty"`
	DeciderID      string `json:"decider_id,omitempty"`
	DecidedAt      int64  `json:"decided_at,omitempty"`
	Epoch          int64  `json:"epoch,omitempty"`
}

// GateView is the stable structured card state returned by ask_human and
// gate_wait. It contains no capability token, host path, or raw log.
type GateView struct {
	GateID         string   `json:"gate_id"`
	Kind           string   `json:"kind"`
	State          string   `json:"state"`
	Rev            int64    `json:"rev"`
	Blocked        bool     `json:"blocked"`
	Subject        string   `json:"subject"`
	ExpiresAt      string   `json:"expires_at,omitempty"`
	Question       string   `json:"question,omitempty"`
	Options        []string `json:"options,omitempty"`
	ProposalRef    string   `json:"proposal_ref,omitempty"`
	Reason         string   `json:"reason,omitempty"`
	Decision       string   `json:"decision,omitempty"`
	ReplyText      string   `json:"reply_text"`
	SelectedOption string   `json:"selected_option"`
	DeciderID      string   `json:"decider_id,omitempty"`
	DecidedAt      string   `json:"decided_at,omitempty"`
}

func gateView(g store.Gate) GateView {
	var p gatePayload
	_ = jsonUnmarshal(g.PayloadJSON, &p)
	v := GateView{
		GateID:      g.ID,
		Kind:        g.Kind,
		State:       g.State,
		Rev:         g.Rev,
		Blocked:     g.State == "pending_human",
		Subject:     g.SubjectHash,
		ExpiresAt:   nowRFC(g.ExpiresAt),
		Question:    p.Question,
		Options:     p.Options,
		ProposalRef: p.ProposalRef,
		Reason:      p.Reason,
	}
	if g.DecisionJSON != "" {
		var d gateDecision
		if jsonUnmarshal(g.DecisionJSON, &d) == nil {
			v.Decision = d.Decision
			v.ReplyText = d.ReplyText
			v.SelectedOption = d.SelectedOption
			v.DeciderID = d.DeciderID
			v.DecidedAt = nowRFC(d.DecidedAt)
		}
	}
	return v
}

func jsonUnmarshal(s string, dst any) error {
	return json.Unmarshal([]byte(s), dst)
}

// loadGate reads a gate and lazily expires it if its deadline has passed. The
// expired transition is persisted before returning, so a late decide cannot
// revive it.
func (h *Hub) loadGate(ctx context.Context, gateID string) (store.Gate, *protocol.Error) {
	var g store.Gate
	err := h.st.Read(ctx, func(q *store.Queries) error {
		var e error
		g, e = q.GetGate(ctx, gateID)
		return e
	})
	if errors.Is(err, store.ErrNotFound) {
		return store.Gate{}, protocol.E(protocol.CodeNotFound, "gate not found")
	}
	if err != nil {
		return store.Gate{}, protocol.E(protocol.CodeUnavailable, "gate state unavailable")
	}
	if g.State == "pending_human" && g.ExpiresAt > 0 && g.ExpiresAt <= h.nowMS() {
		if e := h.expireGate(ctx, gateID); e != nil {
			return store.Gate{}, e
		}
		// Re-read after the conditional expiry transition.
		err := h.st.Read(ctx, func(q *store.Queries) error {
			var x error
			g, x = q.GetGate(ctx, gateID)
			return x
		})
		if err != nil {
			return store.Gate{}, protocol.E(protocol.CodeUnavailable, "gate state unavailable")
		}
	}
	return g, nil
}

func (h *Hub) expireGate(ctx context.Context, gateID string) *protocol.Error {
	now := h.nowMS()
	err := h.st.Write(ctx, func(q *store.Queries) error {
		g, err := q.GetGate(ctx, gateID)
		if err != nil {
			return err
		}
		if g.State != "pending_human" || g.ExpiresAt == 0 || g.ExpiresAt > now {
			return nil
		}
		g.State = "expired"
		g.Rev++
		g.UpdatedAt = now
		if err := q.SaveGate(ctx, g); err != nil {
			return err
		}
		return q.AppendEvent(ctx, &store.Event{
			MissionID: g.MissionID, Kind: "gate.expired", EntityRef: g.ID,
			EntityRev: g.Rev, ProjectionJSON: string(marshalRaw(map[string]any{"state": "expired", "rev": g.Rev})), At: now,
		})
	})
	if err != nil {
		return protocol.E(protocol.CodeUnavailable, "gate expiry could not be recorded")
	}
	h.notify.Broadcast()
	return nil
}

// waitForGate is a bounded, transaction-free wait. Timeout and cancellation
// return the current pending gate; they never synthesize an approval.
func (h *Hub) waitForGate(ctx context.Context, gateID string, waitMS int64) (store.Gate, *protocol.Error) {
	if waitMS <= 0 {
		return h.loadGate(ctx, gateID)
	}
	timer := time.NewTimer(time.Duration(waitMS) * time.Millisecond)
	defer timer.Stop()
	for {
		ch := h.notify.Chan()
		g, err := h.loadGate(ctx, gateID)
		if err != nil {
			return store.Gate{}, err
		}
		if g.State != "pending_human" {
			return g, nil
		}
		select {
		case <-ctx.Done():
			// Do not turn a cancelled wait into an affirmative result. The
			// caller already persisted a pending gate and a pending receipt.
			return g, nil
		case <-ch:
			continue
		case <-timer.C:
			g2, e := h.loadGate(context.WithoutCancel(ctx), gateID)
			if e != nil {
				return g, nil
			}
			return g2, nil
		}
	}
}
