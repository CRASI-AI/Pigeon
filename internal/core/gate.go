package core

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

type DecideInput struct {
	MsgID          string `json:"msg_id,omitempty"`
	GateID         string `json:"gate_id"`
	ExpectedRev    int64  `json:"expected_rev"`
	Subject        string `json:"subject"`
	Decision       string `json:"decision"`
	ReplyText      string `json:"reply_text,omitempty"`
	SelectedOption string `json:"selected_option,omitempty"`
	DeciderID      string `json:"decider_id,omitempty"`
}

const localAdminPrincipal = "admin:local"

func decideRequestHash(in DecideInput) (string, *protocol.Error) {
	return canonicalSHA(map[string]any{
		"kind": "decide", "gate_id": in.GateID, "expected_rev": in.ExpectedRev,
		"subject": in.Subject, "decision": in.Decision, "reply_text": in.ReplyText,
		"selected_option": in.SelectedOption, "decider_id": in.DeciderID,
	})
}

func decideReplay(ctx context.Context, q *store.Queries, principalID, msgID, requestHash string) (GateView, bool, *protocol.Error) {
	if msgID == "" {
		return GateView{}, false, nil
	}
	op, err := q.GetOperationByMsg(ctx, principalID, msgID)
	if errors.Is(err, store.ErrNotFound) {
		return GateView{}, false, nil
	}
	if err != nil {
		return GateView{}, false, protocol.E(protocol.CodeUnavailable, "decision idempotency lookup failed")
	}
	if op.Kind != "decide" || op.RequestHash != requestHash {
		return GateView{}, false, protocol.E(protocol.CodeIDConflict, "msg_id was already used with a different request")
	}
	var gv GateView
	if err := json.Unmarshal([]byte(op.ResultJSON), &gv); err != nil {
		return GateView{}, false, protocol.E(protocol.CodeInternal, "stored decision receipt is unreadable")
	}
	return gv, true, nil
}

type ConsumeGateInput struct {
	GateID       string `json:"gate_id"`
	ExpectedRev  int64  `json:"expected_rev"`
	ConsumerOpID string `json:"consumer_op_id"`
}

// Decide applies the first valid optimistic-concurrency decision. Revision and
// subject are checked before a conditional SaveGate in one immediate
// transaction; the single SQLite connection serializes two racing deciders.
func (h *Hub) Decide(ctx context.Context, in DecideInput) (GateView, error) {
	return h.decideAs(ctx, in, localAdminPrincipal)
}

// decideAs applies a decision under an explicit idempotency principal. The
// local admin path and paired-device command path share the same state machine
// but keep separate (principal_id, msg_id) namespaces.
func (h *Hub) decideAs(ctx context.Context, in DecideInput, principalID string) (GateView, error) {
	if pe := h.failClosedStopped(); pe != nil {
		return GateView{}, pe
	}
	if in.GateID == "" || in.ExpectedRev < 1 {
		return GateView{}, protocol.E(protocol.CodeInvalidArgument, "gate_id and expected_rev are required")
	}
	if in.Decision != "approve" && in.Decision != "reject" {
		return GateView{}, protocol.E(protocol.CodeInvalidArgument, "decision must be approve or reject")
	}
	if strings.TrimSpace(in.Subject) == "" {
		return GateView{}, protocol.E(protocol.CodeInvalidArgument, "subject is required")
	}
	if len(in.ReplyText) > 16*1024 {
		return GateView{}, protocol.E(protocol.CodeInvalidArgument, "reply_text is too long")
	}
	if in.DeciderID == "" {
		in.DeciderID = "local-human"
	}
	if in.MsgID != "" && !protocol.IsSafeRef(in.MsgID, 128) {
		return GateView{}, protocol.E(protocol.CodeInvalidArgument, "msg_id is invalid")
	}
	reqHash := ""
	if in.MsgID != "" {
		var pe *protocol.Error
		reqHash, pe = decideRequestHash(in)
		if pe != nil {
			return GateView{}, pe
		}
		// Fast path: an already-committed decision is returned before touching
		// optimistic revision or expiry again. This is device-command idempotency.
		var cached GateView
		var found bool
		if err := h.st.Read(ctx, func(q *store.Queries) error {
			var pe *protocol.Error
			cached, found, pe = decideReplay(ctx, q, principalID, in.MsgID, reqHash)
			if pe != nil {
				return pe
			}
			return nil
		}); err != nil {
			return GateView{}, err
		}
		if found {
			return cached, nil
		}
	}
	if _, pe := h.loadGate(ctx, in.GateID); pe != nil {
		return GateView{}, pe
	}
	var out GateView
	err := h.st.Write(ctx, func(q *store.Queries) error {
		if in.MsgID != "" {
			cached, found, pe := decideReplay(ctx, q, principalID, in.MsgID, reqHash)
			if pe != nil {
				return pe
			}
			if found {
				out = cached
				return nil
			}
		}
		g, err := q.GetGate(ctx, in.GateID)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.E(protocol.CodeNotFound, "gate not found")
		}
		if err != nil {
			return err
		}
		if g.Rev != in.ExpectedRev {
			return protocol.E(protocol.CodeStaleRev, "gate revision is stale")
		}
		if g.SubjectHash != in.Subject {
			return protocol.E(protocol.CodeSubjectMismatch, "gate subject does not match")
		}
		if g.State != "pending_human" {
			switch g.State {
			case "expired":
				return protocol.E(protocol.CodeGateExpired, "gate expired")
			case "invalidated":
				return protocol.E(protocol.CodeGateInvalidated, "gate was invalidated")
			case "consumed":
				return protocol.E(protocol.CodeGateAlreadyConsumed, "gate was already consumed")
			default:
				return protocol.E(protocol.CodeGateNotPending, "gate is not pending human decision")
			}
		}
		now := h.nowMS()
		if g.ExpiresAt > 0 && g.ExpiresAt <= now {
			return protocol.E(protocol.CodeGateExpired, "gate expired")
		}
		var p gatePayload
		_ = json.Unmarshal([]byte(g.PayloadJSON), &p)
		if in.SelectedOption != "" {
			found := false
			for _, opt := range p.Options {
				if opt == in.SelectedOption {
					found = true
					break
				}
			}
			if !found {
				return protocol.E(protocol.CodeInvalidArgument, "selected_option is not one of the offered options")
			}
		}
		next := "approved"
		if in.Decision == "reject" {
			next = "rejected"
		}
		ctrl, ce := q.GetControl(ctx)
		if ce != nil {
			return ce
		}
		dj, _ := json.Marshal(gateDecision{
			Decision: in.Decision, ReplyText: in.ReplyText, SelectedOption: in.SelectedOption,
			DeciderID: in.DeciderID, DecidedAt: now, Epoch: ctrl.Epoch,
		})
		g.State = next
		g.DeciderID = in.DeciderID
		g.DecisionJSON = string(dj)
		g.Rev++
		g.UpdatedAt = now
		if err := q.SaveGate(ctx, g); err != nil {
			return err
		}
		// A decision wakes the same turn so it can observe the reply. It does
		// not release the active_turn_id lock: that belongs to report.done or
		// an explicitly reconciled consumer.
		sess, se := q.GetSession(ctx, g.OwnerSession)
		if se == nil && sess.ActiveTurnID == g.TurnID && sess.State == "waiting_human" {
			sess.State = "active"
			sess.Rev++
			sess.UpdatedAt = now
			if err := q.SaveSession(ctx, sess); err != nil {
				return err
			}
		} else if se != nil && !errors.Is(se, store.ErrNotFound) {
			return se
		}
		opID := ""
		if in.MsgID != "" {
			opID, err = idOrError("op")
			if err != nil {
				return err
			}
		}
		if err := q.AppendEvent(ctx, &store.Event{
			MissionID: g.MissionID, Kind: "gate.changed", EntityRef: g.ID, EntityRev: g.Rev,
			OpID: opID, ProjectionJSON: string(marshalRaw(gateView(g))), At: now,
		}); err != nil {
			return err
		}
		out = gateView(g)
		if in.MsgID != "" {
			resJSON, _ := json.Marshal(out)
			payload := string(marshalRaw(map[string]any{
				"gate_id": g.ID, "expected_rev": in.ExpectedRev, "subject": in.Subject,
				"decision": in.Decision, "reply_text": in.ReplyText,
				"selected_option": in.SelectedOption, "decider_id": in.DeciderID,
			}))
			if err := q.InsertOperation(ctx, store.Operation{
				ID: opID, PrincipalID: principalID, MsgID: in.MsgID,
				RequestHash: reqHash, Kind: "decide", RunID: g.RunID, SessionID: g.OwnerSession,
				TurnID: g.TurnID, Depth: 0, Epoch: ctrl.Epoch, PayloadJSON: payload,
				ResultJSON: string(resJSON), State: "completed", Rev: 1, CreatedAt: now, UpdatedAt: now,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return GateView{}, err
	}
	h.notify.Broadcast()
	return out, nil
}

// ConsumeGate is the one-shot transition from approved to consumed. It must be
// called in the same transaction as the consumer's command enqueue in future
// waves; Wave 1 exposes it to domain tests and the narrow local API only.
func (h *Hub) ConsumeGate(ctx context.Context, in ConsumeGateInput) (GateView, error) {
	if pe := h.failClosedStopped(); pe != nil {
		return GateView{}, pe
	}
	if in.GateID == "" || in.ExpectedRev < 1 || strings.TrimSpace(in.ConsumerOpID) == "" {
		return GateView{}, protocol.E(protocol.CodeInvalidArgument, "gate_id, expected_rev, and consumer_op_id are required")
	}
	var out GateView
	err := h.st.Write(ctx, func(q *store.Queries) error {
		if h.failClosed.Load() {
			return protocol.E(protocol.CodeStopped, "hub is stopped")
		}
		g, err := q.GetGate(ctx, in.GateID)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.E(protocol.CodeNotFound, "gate not found")
		}
		if err != nil {
			return err
		}
		if g.Rev != in.ExpectedRev {
			return protocol.E(protocol.CodeStaleRev, "gate revision is stale")
		}
		if g.State == "consumed" || g.ConsumedOp != "" {
			return protocol.E(protocol.CodeGateAlreadyConsumed, "gate was already consumed")
		}
		if g.State != "approved" {
			if g.State == "pending_human" {
				return protocol.E(protocol.CodeDenied, "gate is not approved")
			}
			return protocol.E(protocol.CodeGateNotPending, "gate is not approved for consumption")
		}
		now := h.nowMS()
		g.State = "consumed"
		g.ConsumedOp = in.ConsumerOpID
		g.Rev++
		g.UpdatedAt = now
		if err := q.SaveGate(ctx, g); err != nil {
			return err
		}
		if err := q.AppendEvent(ctx, &store.Event{
			MissionID: g.MissionID, Kind: "gate.consumed", EntityRef: g.ID, EntityRev: g.Rev,
			OpID: in.ConsumerOpID, ProjectionJSON: string(marshalRaw(gateView(g))), At: now,
		}); err != nil {
			return err
		}
		out = gateView(g)
		return nil
	})
	if err != nil {
		return GateView{}, err
	}
	h.notify.Broadcast()
	return out, nil
}
