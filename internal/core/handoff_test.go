package core

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"pigeon/internal/protocol"
)

func handoffBody(artifactID string) map[string]any {
	return map[string]any{
		"target_slot": "reviewer", "objective_ref": "obj:wave1",
		"artifact_ids": []string{artifactID}, "acceptance_ref": "acceptance:wave1",
		"session_mode": "new",
	}
}

func TestHandoffFoldbackStopsFirstThenCanContinueOnlyWithEvidence(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	_, idA := env.reportArtifact("a.txt", []byte("artifact A"))
	_, idB := env.reportArtifact("b.txt", []byte("artifact B"))
	hA := env.call(protocol.ToolHandoff, handoffBody(idA))
	if hA.Status != protocol.StatusQueued {
		t.Fatalf("first handoff: %+v", hA)
	}
	hB := env.call(protocol.ToolHandoff, handoffBody(idB))
	if hB.Status != protocol.StatusQueued {
		t.Fatalf("second handoff: %+v", hB)
	}
	// A -> B -> A, no new evidence: first fold-back is rejected and pauses the run.
	hA2 := env.call(protocol.ToolHandoff, handoffBody(idA))
	if hA2.Status != protocol.StatusRejected {
		t.Fatalf("foldback status=%q result=%s", hA2.Status, hA2.Result)
	}
	requireCode(t, hA2, protocol.CodeLoopDetected)
	m := decodeResult(t, hA2)
	if m["reason"] != protocol.CodeLoopDetected || m["depth"] != float64(1) {
		t.Fatalf("foldback result=%s", hA2.Result)
	}
	rs := env.runState()
	if rs.State != "needs_human" || rs.Handoffs != 2 {
		t.Fatalf("run after foldback = %+v", rs)
	}
	more := env.call(protocol.ToolHandoff, handoffBody(idA))
	if more.Status != protocol.StatusError {
		t.Fatalf("paused run accepted more work: %+v", more)
	}
	requireCode(t, more, protocol.CodeRunInactive)
	if got := len(env.gates()); got != 0 {
		t.Fatalf("foldback unexpectedly opened %d gates", got)
	}

	// Fresh run: explicit ledger evidence breaks the fold-back until a second
	// cycle without new evidence immediately trips again.
	env2 := newTestEnv(t, nil, nil)
	_, idA = env2.reportArtifact("a.txt", []byte("artifact A"))
	_, idB = env2.reportArtifact("b.txt", []byte("artifact B"))
	if r := env2.call(protocol.ToolHandoff, handoffBody(idA)); r.Status != protocol.StatusQueued {
		t.Fatalf("fresh A: %+v", r)
	}
	if r := env2.call(protocol.ToolHandoff, handoffBody(idB)); r.Status != protocol.StatusQueued {
		t.Fatalf("fresh B: %+v", r)
	}
	if _, err := env2.h.AppendLedgerEntry(context.Background(), LedgerInput{
		MissionID: env2.mission.ID, Kind: "evidence", ItemKey: "new-evidence-1",
		Body: json.RawMessage(`{"summary":"new benchmark attachment"}`), Authority: "human", ActorID: "human-test",
	}); err != nil {
		t.Fatalf("append evidence: %v", err)
	}
	if r := env2.call(protocol.ToolHandoff, handoffBody(idA)); r.Status != protocol.StatusQueued {
		t.Fatalf("A after new evidence should queue: %+v", r)
	}
	if r := env2.call(protocol.ToolHandoff, handoffBody(idA)); r.Status != protocol.StatusRejected {
		t.Fatalf("immediate A repeat after evidence should stop: %+v", r)
	} else {
		requireCode(t, r, protocol.CodeLoopDetected)
	}
}

func TestHandoffDefaultDepthBudgetIsFour(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	artifacts := make([]string, 5)
	for i := range artifacts {
		_, artifacts[i] = env.reportArtifact(fmt.Sprintf("depth-%d.txt", i), []byte(fmt.Sprintf("depth artifact %d", i)))
	}
	cause := env.attach.ObserveOpID
	for i := 0; i < 4; i++ {
		r := env.callTurn(env.attach, protocol.ToolHandoff, env.attach.TurnID, cause, handoffBody(artifacts[i]))
		if r.Status != protocol.StatusQueued {
			t.Fatalf("depth handoff %d: status=%q err=%v result=%s", i+1, r.Status, r.Error, r.Result)
		}
		m := decodeResult(t, r)
		if int(m["depth"].(float64)) != i+1 {
			t.Fatalf("handoff %d depth=%v, want %d", i+1, m["depth"], i+1)
		}
		cause = r.ReceiptID
	}
	over := env.callTurn(env.attach, protocol.ToolHandoff, env.attach.TurnID, cause, handoffBody(artifacts[4]))
	if over.Status != protocol.StatusRejected {
		t.Fatalf("5th-deep handoff status=%q result=%s", over.Status, over.Result)
	}
	requireCode(t, over, protocol.CodeBudgetExceeded)
	m := decodeResult(t, over)
	if m["depth"] != float64(5) {
		t.Fatalf("over-depth result=%s", over.Result)
	}
	rs := env.runState()
	if rs.Handoffs != 4 || rs.State != "needs_human" {
		t.Fatalf("run after depth budget: %+v", rs)
	}
}

func TestHandoffDefaultCountBudgetIsEight(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	artifacts := make([]string, 9)
	for i := range artifacts {
		_, artifacts[i] = env.reportArtifact(fmt.Sprintf("count-%d.txt", i), []byte(fmt.Sprintf("count artifact %d", i)))
	}
	for i := 0; i < 8; i++ {
		r := env.call(protocol.ToolHandoff, handoffBody(artifacts[i]))
		if r.Status != protocol.StatusQueued {
			t.Fatalf("handoff %d status=%q err=%v", i+1, r.Status, r.Error)
		}
	}
	over := env.call(protocol.ToolHandoff, handoffBody(artifacts[8]))
	if over.Status != protocol.StatusRejected {
		t.Fatalf("9th handoff status=%q result=%s", over.Status, over.Result)
	}
	requireCode(t, over, protocol.CodeBudgetExceeded)
	rs := env.runState()
	if rs.Handoffs != 8 || rs.State != "needs_human" {
		t.Fatalf("run after count budget: %+v", rs)
	}
}

func TestHandoffHeldByPendingGateDoesNotConsumeBudget(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	_, artifactID := env.reportArtifact("held.txt", []byte("held artifact"))
	ask := env.call(protocol.ToolAskHuman, map[string]any{
		"kind": "question", "question": "resolve before handoff?", "options": []string{"ok"}, "wait_ms": 0,
	})
	if ask.Status != protocol.StatusPending {
		t.Fatalf("ask: %+v", ask)
	}
	gateID, _, _ := gateResult(t, ask)
	held := env.call(protocol.ToolHandoff, handoffBody(artifactID))
	if held.Status != protocol.StatusHeld || held.Error != nil {
		t.Fatalf("held status=%q err=%v result=%s", held.Status, held.Error, held.Result)
	}
	m := decodeResult(t, held)
	if m["gate_id"] != gateID || m["reason"] != "PRECONDITION_GATE" {
		t.Fatalf("held result=%s", held.Result)
	}
	if rs := env.runState(); rs.Handoffs != 0 {
		t.Fatalf("held handoff consumed %d handoffs", rs.Handoffs)
	}
}
