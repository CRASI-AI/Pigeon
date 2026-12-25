package core

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

func canonicalSHA(v any) (string, *protocol.Error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", protocol.E(protocol.CodeInvalidArgument, "value cannot be canonicalized")
	}
	c, pe := protocol.CanonicalJSON(b)
	if pe != nil {
		return "", pe
	}
	return protocol.SHA256Hex(c), nil
}

func askIntentKey(req *protocol.Request, b *protocol.AskHuman) (string, *protocol.Error) {
	// msg_id, timestamps, and wait_ms are deliberately excluded: a different
	// message about the same unresolved question must reuse the same gate.
	return canonicalSHA(map[string]any{
		"mission_id": req.MissionID, "run_id": req.RunID, "session_id": req.SessionID,
		"generation": req.Generation, "turn_id": req.TurnID, "kind": b.Kind,
		"question": b.Question, "options": b.Options, "proposal_ref": b.ProposalRef, "reason": b.Reason,
	})
}

func askSubject(req *protocol.Request, b *protocol.AskHuman, intent string, epoch, expiresAt int64, slot string) (string, *protocol.Error) {
	questionDigest := protocol.SHA256Hex([]byte(b.Question))
	return canonicalSHA(map[string]any{
		"mission_id": req.MissionID, "run_id": req.RunID, "proposer_session": req.SessionID,
		"slot": slot, "generation": req.Generation, "turn_id": req.TurnID, "kind": b.Kind,
		"intent_key": intent, "question_digest": questionDigest, "options": b.Options,
		"proposal_ref": b.ProposalRef, "reason": b.Reason, "epoch": epoch, "expires_at": expiresAt,
	})
}

func (h *Hub) defaultWaitMS(p *int64) int64 {
	if p != nil {
		return *p
	}
	ms := h.opts.DefaultWait.Milliseconds()
	if ms > 20000 {
		ms = 20000
	}
	if ms < 0 {
		ms = 0
	}
	return ms
}

func (h *Hub) handleAskHuman(ctx context.Context, claims tokenClaims, req *protocol.Request) (protocol.Receipt, error) {
	b := req.Body.(*protocol.AskHuman)
	var (
		initial    protocol.Receipt
		gateID     string
		opID       string
		waitMS     int64
		fromReplay bool
	)
	err := h.st.Write(ctx, func(q *store.Queries) error {
		_, sess, run, pe := h.bindRequestTx(ctx, q, claims, req)
		if pe != nil {
			return pe
		}
		if r, ok, pe := h.existingReceiptTx(ctx, q, claims, req); pe != nil {
			return pe
		} else if ok {
			initial, fromReplay = r, true
			return nil
		}
		if pe := h.requireRunActive(run); pe != nil {
			return pe
		}
		parent, pe := h.parentForRequest(ctx, q, req)
		if pe != nil {
			return pe
		}
		if pe := h.claimTurn(ctx, q, &sess, &run, req); pe != nil {
			return pe
		}
		now := h.nowMS()
		intent, pe := askIntentKey(req, b)
		if pe != nil {
			return pe
		}
		var gate store.Gate
		open, err := q.FindOpenGateByIntent(ctx, intent)
		switch {
		case err == nil:
			gate = open
		case errors.Is(err, store.ErrNotFound):
			latest, le := q.FindLatestGateByIntent(ctx, intent)
			if le == nil {
				switch latest.State {
				case "rejected":
					return protocol.E(protocol.CodeGateRejected, "this proposal was already rejected and cannot be reopened automatically")
				case "consumed":
					return protocol.E(protocol.CodeGateAlreadyConsumed, "this intent was already consumed")
				}
			} else if !errors.Is(le, store.ErrNotFound) {
				return le
			}
			gateID, err = idOrError("gate")
			if err != nil {
				return err
			}
			expiresAt := now + h.opts.GateTTL.Milliseconds()
			subject, se := askSubject(req, b, intent, claims.Epoch, expiresAt, sess.Slot)
			if se != nil {
				return se
			}
			gate = store.Gate{
				ID: gateID, MissionID: req.MissionID, RunID: req.RunID, OwnerSession: sess.ID,
				TurnID: req.TurnID, Kind: b.Kind, IntentKey: intent, SubjectHash: subject,
				PayloadJSON: string(marshalRaw(gatePayload{
					Question: b.Question, Options: b.Options, ProposalRef: b.ProposalRef, Reason: b.Reason,
				})),
				State: "pending_human", ExpiresAt: expiresAt, Rev: 1, CreatedAt: now, UpdatedAt: now,
			}
			if err := q.InsertGate(ctx, gate); err != nil {
				return err
			}
		default:
			return err
		}
		gateID = gate.ID

		opID, err = idOrError("op")
		if err != nil {
			return err
		}
		msgID, err := idOrError("msg")
		if err != nil {
			return err
		}
		if err := q.InsertMessage(ctx, store.Message{
			ID: msgID, MissionID: req.MissionID, RunID: req.RunID, SessionID: req.SessionID,
			TurnID: req.TurnID, AuthorID: claims.ActorID, Kind: "gate.card",
			BodyJSON: string(marshalRaw(gateView(gate))), EntityRef: gate.ID, OpID: opID, CreatedAt: now,
		}); err != nil {
			return err
		}
		evt := &store.Event{
			MissionID: req.MissionID, Kind: "gate.created", EntityRef: gate.ID, EntityRev: gate.Rev,
			OpID: opID, ProjectionJSON: string(marshalRaw(gateView(gate))), At: now,
		}
		if gate.State != "pending_human" {
			evt.Kind = "gate.attached"
		} else if gate.CreatedAt != now {
			// A different message reuses an existing open gate.
			evt.Kind = "gate.reused"
		}
		if err := q.AppendEvent(ctx, evt); err != nil {
			return err
		}
		status := protocol.StatusPending
		if gate.State != "pending_human" {
			status = protocol.StatusOK
		}
		initial = protocol.NewReceipt(req.MsgID, opID, status, gateView(gate), evt.Seq)
		if err := h.insertOperationTx(ctx, q, claims, req, opID, parent.Depth, "pending_human", initial, now); err != nil {
			return err
		}
		if gate.State == "pending_human" {
			sess.State = "waiting_human"
			sess.Rev++
			sess.UpdatedAt = now
		}
		if err := q.SaveSession(ctx, sess); err != nil {
			return err
		}
		if err := q.SaveRun(ctx, run); err != nil {
			return err
		}
		waitMS = h.defaultWaitMS(b.WaitMS)
		return nil
	})
	if err != nil {
		return protocol.Receipt{}, err
	}
	if fromReplay {
		return initial, nil
	}

	// Waiting is deliberately outside every SQLite transaction.
	g, pe := h.waitForGate(ctx, gateID, waitMS)
	if pe != nil {
		return initial, nil
	}
	if g.State == "pending_human" {
		return initial, nil
	}
	// The gate became terminal during the bounded wait. Update the receipt in
	// a new short transaction so idempotent replay returns the resolved view.
	// Use the decision event sequence (not the original gate-created sequence)
	// so a device that resumes from the receipt's cursor also observes the
	// gate.changed event it just learned about.
	finalSeq := initial.EventSeq
	if seq := h.gateDecisionEventSeq(ctx, g); seq > 0 {
		finalSeq = seq
	}
	final := protocol.NewReceipt(req.MsgID, opID, protocol.StatusOK, gateView(g), finalSeq)
	if ctx.Err() == nil {
		_ = h.storeFinalGateReceipt(ctx, claims, opID, g, final)
	}
	return final, nil
}

func (h *Hub) storeFinalGateReceipt(ctx context.Context, claims tokenClaims, opID string, g store.Gate, final protocol.Receipt) error {
	return h.st.Write(ctx, func(q *store.Queries) error {
		op, err := q.GetOperationByID(ctx, opID)
		if err != nil {
			return err
		}
		res, err := json.Marshal(final)
		if err != nil {
			return err
		}
		op.ResultJSON = string(res)
		op.State = "completed"
		op.Rev++
		op.UpdatedAt = h.nowMS()
		return q.SaveOperation(ctx, op)
	})
}

func (h *Hub) handleGateWait(ctx context.Context, claims tokenClaims, req *protocol.Request) (protocol.Receipt, error) {
	b := req.Body.(*protocol.GateWait)
	waitMS := int64(0)
	if b.WaitMS != nil {
		waitMS = *b.WaitMS
	}
	// Pre-wait validation and idempotent replay check. All reads are in a
	// short transaction; no transaction spans the wait below.
	var (
		found   bool
		replay  protocol.Receipt
		preGate store.Gate
	)
	err := h.st.Read(ctx, func(q *store.Queries) error {
		_, sess, _, pe := h.bindRequestTx(ctx, q, claims, req)
		if pe != nil {
			return pe
		}
		if r, ok, pe := h.existingReceiptTx(ctx, q, claims, req); pe != nil {
			return pe
		} else if ok {
			replay, found = r, true
			return nil
		}
		if sess.ActiveTurnID != "" && sess.ActiveTurnID != req.TurnID {
			return protocol.E(protocol.CodeSessionBusy, "session already has an active turn")
		}
		g, err := q.GetGate(ctx, b.GateID)
		if errors.Is(err, store.ErrNotFound) || (err == nil && (g.MissionID != req.MissionID || g.OwnerSession != req.SessionID)) {
			return protocol.E(protocol.CodeNotFound, "gate not found for this session")
		}
		if err != nil {
			return err
		}
		preGate = g
		return nil
	})
	if err != nil {
		return protocol.Receipt{}, err
	}
	if found {
		return replay, nil
	}
	if preGate.State == "pending_human" && preGate.ExpiresAt > 0 && preGate.ExpiresAt <= h.nowMS() {
		if pe := h.expireGate(ctx, preGate.ID); pe != nil {
			return protocol.Receipt{}, pe
		}
	}
	if waitMS > 0 {
		if _, pe := h.waitForGate(ctx, b.GateID, waitMS); pe != nil {
			return protocol.Receipt{}, pe
		}
	}

	// If the caller cancelled during the wait, still record a pending query
	// result (never an approval). Use a short detached context so cancellation
	// cannot force the handler to lose the fact that the gate stayed pending.
	workCtx := ctx
	if ctx.Err() != nil {
		var cancel context.CancelFunc
		workCtx, cancel = context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
	}
	var resp protocol.Receipt
	err = h.st.Write(workCtx, func(q *store.Queries) error {
		_, sess, _, pe := h.bindRequestTx(workCtx, q, claims, req)
		if pe != nil {
			return pe
		}
		if r, ok, pe := h.existingReceiptTx(workCtx, q, claims, req); pe != nil {
			return pe
		} else if ok {
			resp = r
			return nil
		}
		if sess.ActiveTurnID != "" && sess.ActiveTurnID != req.TurnID {
			return protocol.E(protocol.CodeSessionBusy, "session already has an active turn")
		}
		g, err := q.GetGate(workCtx, b.GateID)
		if errors.Is(err, store.ErrNotFound) || (err == nil && (g.MissionID != req.MissionID || g.OwnerSession != req.SessionID)) {
			return protocol.E(protocol.CodeNotFound, "gate not found for this session")
		}
		if err != nil {
			return err
		}
		now := h.nowMS()
		if g.State == "pending_human" && g.ExpiresAt > 0 && g.ExpiresAt <= now {
			g.State = "expired"
			g.Rev++
			g.UpdatedAt = now
			if err := q.SaveGate(workCtx, g); err != nil {
				return err
			}
			if err := q.AppendEvent(workCtx, &store.Event{
				MissionID: g.MissionID, Kind: "gate.expired", EntityRef: g.ID, EntityRev: g.Rev,
				ProjectionJSON: string(marshalRaw(gateView(g))), At: now,
			}); err != nil {
				return err
			}
		}
		parent, pe := h.parentForRequest(workCtx, q, req)
		if pe != nil {
			return pe
		}
		opID, err := idOrError("op")
		if err != nil {
			return err
		}
		status := protocol.StatusOK
		if g.State == "pending_human" {
			status = protocol.StatusPending
		}
		resp = protocol.NewReceipt(req.MsgID, opID, status, gateView(g), 0)
		if err := h.insertOperationTx(workCtx, q, claims, req, opID, parent.Depth, "completed", resp, now); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return protocol.Receipt{}, err
	}
	return resp, nil
}
