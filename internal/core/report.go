package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

func budgetView(run store.Run, limits RunLimits) map[string]any {
	return map[string]any{
		"turns_used":     run.Turns,
		"handoffs_used":  run.Handoffs,
		"max_turns":      limits.MaxTurns,
		"max_handoffs":   limits.MaxHandoffs,
		"max_depth":      limits.MaxDepth,
		"max_active_ms":  limits.MaxActiveMS,
		"active_ms_used": run.ActiveMS,
	}
}

// claimTurn enforces the session single-turn lock and charges a newly seen turn
// against the root budget. It mutates sess/run; the caller saves both in the
// same transaction. Replays return before this function is called.
func (h *Hub) claimTurn(ctx context.Context, q *store.Queries, sess *store.Session, run *store.Run, req *protocol.Request) *protocol.Error {
	now := h.nowMS()
	if sess.ActiveTurnID != "" && sess.ActiveTurnID != req.TurnID {
		return protocol.E(protocol.CodeSessionBusy, "session already has an active turn")
	}
	if sess.ActiveTurnID == "" {
		sess.ActiveTurnID = req.TurnID
		sess.State = "active"
		sess.Rev++
		sess.UpdatedAt = now
	}
	limits, err := parseLimits(run.LimitsJSON)
	if err != nil {
		return protocol.E(protocol.CodeInternal, "run limits are unreadable")
	}
	seen, err := q.CountTurnOperations(ctx, run.ID, req.TurnID)
	if err != nil {
		return protocol.E(protocol.CodeUnavailable, "turn budget unavailable")
	}
	if seen == 0 {
		if run.Turns >= limits.MaxTurns {
			return protocol.E(protocol.CodeBudgetExceeded, "root turn budget exhausted")
		}
		run.Turns++
		run.Rev++
	}
	return nil
}

func (h *Hub) handleReport(ctx context.Context, claims tokenClaims, req *protocol.Request) (protocol.Receipt, error) {
	if _, ok := req.Body.(*protocol.ReportArtifact); ok {
		return h.handleReportArtifact(ctx, claims, req)
	}
	var resp protocol.Receipt
	var pushEvt *protocol.EventView
	err := h.st.Write(ctx, func(q *store.Queries) error {
		_, sess, run, pe := h.bindRequestTx(ctx, q, claims, req)
		if pe != nil {
			return pe
		}
		if r, ok, pe := h.existingReceiptTx(ctx, q, claims, req); pe != nil {
			return pe
		} else if ok {
			resp = r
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
		limits, err := parseLimits(run.LimitsJSON)
		if err != nil {
			return protocol.E(protocol.CodeInternal, "run limits are unreadable")
		}
		now := h.nowMS()
		opID, err := idOrError("op")
		if err != nil {
			return err
		}
		msgID, err := idOrError("msg")
		if err != nil {
			return err
		}
		var (
			bodyJSON = string(marshalRaw(req.Body))
			kind     = "report.unknown"
			result   = map[string]any{"message_id": msgID, "budget": budgetView(run, limits)}
		)

		switch b := req.Body.(type) {
		case *protocol.ReportProgress:
			kind = "report.progress"
			result["kind"] = "progress"
			result["phase"] = b.Phase
		case *protocol.ReportReady:
			kind = "report.ready"
			result["kind"] = "ready"
			result["pack_digest"] = b.PackDigest
			result["scope_ref"] = b.ScopeRef
			result["next_ref"] = b.NextRef
		case *protocol.ReportDone:
			kind = "report.done"
			for _, id := range b.ArtifactIDs {
				a, e := q.GetArtifact(ctx, id)
				if errors.Is(e, store.ErrNotFound) || (e == nil && a.MissionID != req.MissionID) {
					return protocol.E(protocol.CodeNotFound, "done references an artifact outside this mission")
				}
				if e != nil {
					return e
				}
			}
			// The MCP report producer always attributes a report(kind=done) to
			// the MCP origin and never claims truncation; clients do not have
			// to supply the Wave 7e structured fields.
			bodyJSON = string(marshalRaw(protocol.ReportDone{
				Kind: b.Kind, Outcome: b.Outcome, ArtifactIDs: b.ArtifactIDs,
				OutcomeStatus: "done", Origin: "mcp_report",
			}))
			// A self-reported done never touches gates. It only releases the
			// current session's logical turn lock.
			sess.ActiveTurnID = ""
			sess.State = "idle"
			sess.Rev++
			sess.UpdatedAt = now
			result["kind"] = "done"
			result["outcome"] = b.Outcome
			result["artifact_ids"] = b.ArtifactIDs
			result["turn_released"] = true
		default:
			return protocol.E(protocol.CodeInternal, "report body was not parsed")
		}

		if err := q.InsertMessage(ctx, store.Message{
			ID: msgID, MissionID: req.MissionID, RunID: req.RunID, SessionID: req.SessionID,
			TurnID: req.TurnID, AuthorID: claims.ActorID, Kind: kind, BodyJSON: bodyJSON,
			OpID: opID, CreatedAt: now,
		}); err != nil {
			return err
		}
		evt := &store.Event{
			MissionID: req.MissionID, Kind: "message.appended", EntityRef: msgID, EntityRev: 1, OpID: opID,
			ProjectionJSON: string(marshalRaw(map[string]any{"message_id": msgID, "kind": kind})), At: now,
		}
		if err := q.AppendEvent(ctx, evt); err != nil {
			return err
		}
		// report.ready / report.done are committed here as a message plus a
		// message.appended event. Expose a neutral, zero-projection summary to
		// the optional push hook after this transaction succeeds.
		if kind == "report.ready" || kind == "report.done" {
			pushEvt = &protocol.EventView{
				Seq: evt.Seq, MissionID: req.MissionID, Kind: kind,
				EntityRef: evt.EntityRef, EntityRev: evt.EntityRev, OpID: evt.OpID,
				At: nowRFC(now),
			}
		}
		resp = protocol.NewReceipt(req.MsgID, opID, protocol.StatusOK, result, evt.Seq)
		if err := h.insertOperationTx(ctx, q, claims, req, opID, parent.Depth, "completed", resp, now); err != nil {
			return err
		}
		if err := q.SaveSession(ctx, sess); err != nil {
			return err
		}
		if err := q.SaveRun(ctx, run); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return protocol.Receipt{}, err
	}
	if pushEvt != nil {
		h.firePushEvent(*pushEvt)
	}
	return resp, nil
}

// insertOperationTx records the idempotency receipt and envelope payload.
func (h *Hub) insertOperationTx(ctx context.Context, q *store.Queries, claims tokenClaims, req *protocol.Request, opID string, depth int64, state string, receipt protocol.Receipt, now int64) error {
	payload, err := json.Marshal(req.Body)
	if err != nil {
		return fmt.Errorf("marshal request payload: %w", err)
	}
	return h.insertOperationPayloadTx(ctx, q, claims, req, opID, depth, state, receipt, now, string(payload))
}

func (h *Hub) insertOperationPayloadTx(ctx context.Context, q *store.Queries, claims tokenClaims, req *protocol.Request, opID string, depth int64, state string, receipt protocol.Receipt, now int64, payload string) error {
	res, err := json.Marshal(receipt)
	if err != nil {
		return fmt.Errorf("marshal receipt: %w", err)
	}
	return q.InsertOperation(ctx, store.Operation{
		ID: opID, PrincipalID: claims.PrincipalID, MsgID: req.MsgID, RequestHash: req.Hash,
		Kind: req.Tool, ParentID: req.CausedBy, RunID: req.RunID, SessionID: req.SessionID,
		TurnID: req.TurnID, Depth: depth, Epoch: claims.Epoch, PayloadJSON: string(payload),
		ResultJSON: string(res), State: state, Attempt: 0, NativeRef: "", Rev: 1,
		CreatedAt: now, UpdatedAt: now,
	})
}

// findExistingReceipt does a cheap read-only idempotency check before external
// file I/O. The write transaction repeats the check authoritatively.
func (h *Hub) findExistingReceipt(ctx context.Context, claims tokenClaims, req *protocol.Request) (protocol.Receipt, bool, *protocol.Error) {
	var (
		out   protocol.Receipt
		found bool
		biz   *protocol.Error
	)
	err := h.st.Read(ctx, func(q *store.Queries) error {
		if _, _, _, pe := h.bindRequestTx(ctx, q, claims, req); pe != nil {
			biz = pe
			return nil
		}
		r, ok, pe := h.existingReceiptTx(ctx, q, claims, req)
		if pe != nil {
			biz = pe
			return nil
		}
		out, found = r, ok
		return nil
	})
	if err != nil {
		return protocol.Receipt{}, false, protocol.E(protocol.CodeUnavailable, "hub state unavailable")
	}
	if biz != nil {
		return protocol.Receipt{}, false, biz
	}
	return out, found, nil
}
