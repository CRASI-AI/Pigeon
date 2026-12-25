package core

import (
	"context"
	"encoding/json"
	"errors"
	"sort"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

type handoffPayloadRecord struct {
	Body      protocol.Handoff `json:"body"`
	LedgerRev int64            `json:"ledger_rev"`
}

func fingerprintDigests(digests []string) string {
	sorted := append([]string(nil), digests...)
	sort.Strings(sorted)
	b, _ := json.Marshal(sorted)
	return protocol.SHA256Hex(b)
}

func (h *Hub) artifactDigestsForHandoff(ctx context.Context, q *store.Queries, missionID string, ids []string) ([]string, *protocol.Error) {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		a, err := q.GetArtifact(ctx, id)
		if errors.Is(err, store.ErrNotFound) || (err == nil && a.MissionID != missionID) {
			return nil, protocol.E(protocol.CodeNotFound, "handoff references an artifact outside this mission")
		}
		if err != nil {
			return nil, protocol.E(protocol.CodeUnavailable, "artifact lookup failed")
		}
		out = append(out, a.Digest)
	}
	return out, nil
}

func (h *Hub) foldbackDetected(ctx context.Context, q *store.Queries, runID, missionID, currentFingerprint string) (bool, error) {
	prev, err := q.ListQueuedHandoffsByRun(ctx, runID)
	if err != nil {
		return false, err
	}
	for _, op := range prev {
		var rec handoffPayloadRecord
		if err := json.Unmarshal([]byte(op.PayloadJSON), &rec); err != nil {
			// Be conservative: an unreadable historical payload is not proof
			// of new evidence, so skip only that record.
			continue
		}
		digests, pe := h.artifactDigestsForHandoff(ctx, q, missionID, rec.Body.ArtifactIDs)
		if pe != nil {
			continue
		}
		if fingerprintDigests(digests) != currentFingerprint {
			continue
		}
		fresh, err := q.HasEvidenceAfter(ctx, missionID, rec.LedgerRev)
		if err != nil {
			return false, err
		}
		if !fresh {
			return true, nil
		}
	}
	return false, nil
}

func (h *Hub) handleHandoff(ctx context.Context, claims tokenClaims, req *protocol.Request) (protocol.Receipt, error) {
	b := req.Body.(*protocol.Handoff)
	var resp protocol.Receipt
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
		digests, pe := h.artifactDigestsForHandoff(ctx, q, req.MissionID, b.ArtifactIDs)
		if pe != nil {
			return pe
		}
		mission, err := q.GetMission(ctx, req.MissionID)
		if err != nil {
			return protocol.E(protocol.CodeDenied, "mission is not available")
		}
		pending, err := q.ListPendingGatesByMission(ctx, req.MissionID)
		if err != nil {
			return err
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
		nextDepth := parent.Depth + 1
		budget := budgetView(run, limits)

		// All three outcomes below are recorded receipts: callers get
		// queued/held/rejected without losing the audit trail.
		finish := func(status, state, kind string, result map[string]any, pe *protocol.Error) error {
			evt := &store.Event{
				MissionID: req.MissionID, Kind: kind, EntityRef: opID, EntityRev: 1, OpID: opID,
				ProjectionJSON: string(marshalRaw(result)), At: now,
			}
			if err := q.AppendEvent(ctx, evt); err != nil {
				return err
			}
			if err := q.InsertMessage(ctx, store.Message{
				ID: msgID, MissionID: req.MissionID, RunID: req.RunID, SessionID: req.SessionID,
				TurnID: req.TurnID, AuthorID: claims.ActorID, Kind: kind, BodyJSON: string(marshalRaw(result)),
				EntityRef: opID, OpID: opID, CreatedAt: now,
			}); err != nil {
				return err
			}
			resp = protocol.NewReceipt(req.MsgID, opID, status, result, evt.Seq)
			resp.Error = pe
			payload := string(marshalRaw(handoffPayloadRecord{Body: *b, LedgerRev: mission.LedgerRev}))
			if err := h.insertOperationPayloadTx(ctx, q, claims, req, opID, nextDepth, state, resp, now, payload); err != nil {
				return err
			}
			if err := q.SaveSession(ctx, sess); err != nil {
				return err
			}
			return q.SaveRun(ctx, run)
		}

		if len(pending) > 0 {
			result := map[string]any{
				"reason": "PRECONDITION_GATE", "gate_id": pending[0].ID, "budget": budget,
			}
			return finish(protocol.StatusHeld, "held", "handoff.held", result, nil)
		}
		if nextDepth > limits.MaxDepth || run.Handoffs >= limits.MaxHandoffs {
			result := map[string]any{
				"reason": protocol.CodeBudgetExceeded, "depth": nextDepth, "budget": budget,
			}
			run.State = "needs_human"
			run.Rev++
			return finish(protocol.StatusRejected, "rejected", "handoff.rejected", result,
				protocol.E(protocol.CodeBudgetExceeded, "root handoff depth or count budget exhausted"))
		}
		currentFP := fingerprintDigests(digests)
		loop, err := h.foldbackDetected(ctx, q, run.ID, req.MissionID, currentFP)
		if err != nil {
			return err
		}
		if loop {
			result := map[string]any{
				"reason": protocol.CodeLoopDetected, "depth": nextDepth, "budget": budget,
				"artifact_fingerprint": currentFP,
			}
			run.State = "needs_human"
			run.Rev++
			return finish(protocol.StatusRejected, "rejected", "handoff.rejected", result,
				protocol.E(protocol.CodeLoopDetected, "same artifact set folded back without new evidence"))
		}

		run.Handoffs++
		run.Rev++
		result := map[string]any{
			"proposal_id": opID, "target_slot": b.TargetSlot, "depth": nextDepth,
			"artifact_fingerprint": currentFP, "budget": budgetView(run, limits),
		}
		return finish(protocol.StatusQueued, "queued", "handoff.queued", result, nil)
	})
	if err != nil {
		return protocol.Receipt{}, err
	}
	return resp, nil
}
