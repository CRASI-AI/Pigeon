package core

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

func TestAskHumanBlocksOutsideTxAndDecisionWakes(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	body := map[string]any{
		"kind": "question", "question": "may we continue?", "options": []string{"yes", "no"},
		"wait_ms": 20000,
	}
	args := env.argsFor(env.attach, "m_ask_wake", env.attach.TurnID, env.attach.ObserveOpID, body)
	resCh := make(chan protocol.Receipt, 1)
	go func() { resCh <- env.callRaw(protocol.ToolAskHuman, args) }()

	var gate store.Gate
	waitUntil(t, 3*time.Second, "ask_human gate insertion", func() bool {
		gs := env.gates()
		if len(gs) > 0 {
			gate = gs[0]
			return true
		}
		return false
	})
	// While the caller is blocked waiting, unrelated short Hub work must still
	// complete: the wait is not inside a SQLite transaction.
	controlDone := make(chan error, 1)
	go func() { _, err := env.h.ControlState(context.Background()); controlDone <- err }()
	select {
	case err := <-controlDone:
		if err != nil {
			t.Fatalf("concurrent ControlState during wait: %v", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("long wait appears to hold a DB transaction")
	}
	if gate.State != "pending_human" || gate.Rev != 1 || gate.OwnerSession != env.attach.SessionID {
		t.Fatalf("unexpected inserted gate: %+v", gate)
	}
	// The session is WAIT_HUMAN while blocked.
	if sess := getSession(t, env, env.attach.SessionID); sess.State != "waiting_human" || sess.ActiveTurnID != env.attach.TurnID {
		t.Fatalf("session during wait = %+v", sess)
	}

	start := time.Now()
	gv, err := env.h.Decide(context.Background(), DecideInput{
		GateID: gate.ID, ExpectedRev: gate.Rev, Subject: gate.SubjectHash,
		Decision: "approve", ReplyText: "go ahead", SelectedOption: "yes", DeciderID: "human-test",
	})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if gv.State != "approved" || gv.Rev != 2 {
		t.Fatalf("decision view = %+v", gv)
	}
	select {
	case r := <-resCh:
		if r.Status != protocol.StatusOK || r.Error != nil {
			t.Fatalf("resolved ask result: %+v", r)
		}
		m := decodeResult(t, r)
		if m["gate_id"] != gate.ID || m["state"] != "approved" || m["blocked"] != false ||
			m["decision"] != "approve" || m["reply_text"] != "go ahead" || m["selected_option"] != "yes" {
			t.Fatalf("resolved structured gate view: %s", r.Result)
		}
		if time.Since(start) > 3*time.Second {
			t.Fatalf("waiter was not woken promptly: %v", time.Since(start))
		}
		// Stored operation now returns the resolved receipt on retry.
		var op store.Operation
		if err := env.st.Read(context.Background(), func(q *store.Queries) error {
			var e error
			op, e = q.GetOperationByID(context.Background(), r.ReceiptID)
			return e
		}); err != nil {
			t.Fatal(err)
		}
		if op.State != "completed" {
			t.Fatalf("resolved ask op state=%q", op.State)
		}
		replay := env.callRaw(protocol.ToolAskHuman, args)
		if replay.Status != protocol.StatusOK || replay.ReceiptID != r.ReceiptID {
			t.Fatalf("replay after resolution: %+v", replay)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ask_human did not wake after Decide")
	}
}

func TestAskHumanTimeoutIsPendingAndGateWaitWakes(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	body := map[string]any{"kind": "question", "question": "short wait?", "options": []string{"yes", "no"}, "wait_ms": 25}
	start := time.Now()
	r := env.call(protocol.ToolAskHuman, body)
	if r.Status != protocol.StatusPending || r.Error != nil {
		t.Fatalf("timeout receipt should be pending with no error: %+v", r)
	}
	if time.Since(start) < 20*time.Millisecond || time.Since(start) > 2*time.Second {
		t.Fatalf("timeout wait duration unexpected: %v", time.Since(start))
	}
	m := decodeResult(t, r)
	gateID, _ := m["gate_id"].(string)
	if gateID == "" || m["blocked"] != true || m["state"] != "pending_human" {
		t.Fatalf("timeout did not return pending gate: %s", r.Result)
	}
	// Timeout is not an approval and not a closed gate.
	if g := env.gate(gateID); g.State != "pending_human" {
		t.Fatalf("gate after timeout state=%q", g.State)
	}
	// Another message id with the same stable intent reuses the same gate.
	rDup := env.call(protocol.ToolAskHuman, map[string]any{
		"kind": "question", "question": "short wait?", "options": []string{"yes", "no"}, "wait_ms": 0,
	})
	if rDup.Status != protocol.StatusPending {
		t.Fatalf("dedupe receipt: %+v", rDup)
	}
	mDup := decodeResult(t, rDup)
	if mDup["gate_id"] != gateID {
		t.Fatalf("same intent created another gate: %v vs %v", mDup["gate_id"], gateID)
	}
	gates := env.gates()
	if len(gates) != 1 {
		t.Fatalf("same intent gate count=%d, want 1", len(gates))
	}
	// gate_wait with wait_ms=0 reads pending without being an error.
	rs := env.call(protocol.ToolGateWait, map[string]any{"gate_id": gateID, "wait_ms": 0})
	if rs.Status != protocol.StatusPending || rs.Error != nil {
		t.Fatalf("gate_wait pending receipt: %+v", rs)
	}
	// A long gate_wait is woken by a decision, not by its timeout.
	g := env.gate(gateID)
	waitCh := make(chan protocol.Receipt, 1)
	go func() {
		waitCh <- env.call(protocol.ToolGateWait, map[string]any{"gate_id": gateID, "wait_ms": 20000})
	}()
	time.Sleep(20 * time.Millisecond)
	if _, err := env.h.Decide(context.Background(), DecideInput{
		GateID: g.ID, ExpectedRev: g.Rev, Subject: g.SubjectHash,
		Decision: "approve", ReplyText: "approved after wait", SelectedOption: "yes", DeciderID: "human-test",
	}); err != nil {
		t.Fatalf("Decide: %v", err)
	}
	select {
	case rr := <-waitCh:
		if rr.Status != protocol.StatusOK || rr.Error != nil {
			t.Fatalf("gate_wait after wake: %+v", rr)
		}
		rm := decodeResult(t, rr)
		if rm["state"] != "approved" || rm["reply_text"] != "approved after wait" || rm["selected_option"] != "yes" || rm["blocked"] != false {
			t.Fatalf("gate_wait structured result: %s", rr.Result)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("gate_wait was not woken by Decide")
	}
}

func TestCancelledWaitsReturnPendingNeverApproval(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	askArgs := env.argsFor(env.attach, "m_cancel_ask", env.attach.TurnID, env.attach.ObserveOpID, map[string]any{
		"kind": "question", "question": "please wait", "options": []string{"yes"}, "wait_ms": 20000,
	})
	askCh := make(chan protocol.Receipt, 1)
	go func() { askCh <- env.h.Call(ctx, env.attach.Token, protocol.ToolAskHuman, askArgs) }()
	var gate store.Gate
	waitUntil(t, 3*time.Second, "cancelled ask gate", func() bool {
		gs := env.gates()
		if len(gs) == 1 {
			gate = gs[0]
			return true
		}
		return false
	})
	cancel()
	select {
	case r := <-askCh:
		if r.Status != protocol.StatusPending || r.Error != nil {
			t.Fatalf("cancelled ask receipt = %+v, want pending/no error", r)
		}
		if m := decodeResult(t, r); m["gate_id"] != gate.ID || m["state"] != "pending_human" {
			t.Fatalf("cancelled ask result = %s", r.Result)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled ask_human did not return")
	}
	if got := env.gate(gate.ID); got.State != "pending_human" {
		t.Fatalf("cancellation changed gate to %q", got.State)
	}

	// gate_wait cancellation also persists a pending (isError=false) query receipt.
	wctx, wcancel := context.WithCancel(context.Background())
	waitArgs := env.argsFor(env.attach, "m_cancel_gate_wait", env.attach.TurnID, env.attach.ObserveOpID, map[string]any{
		"gate_id": gate.ID, "wait_ms": 20000,
	})
	waitCh := make(chan protocol.Receipt, 1)
	go func() { waitCh <- env.h.Call(wctx, env.attach.Token, protocol.ToolGateWait, waitArgs) }()
	time.Sleep(35 * time.Millisecond)
	wcancel()
	select {
	case r := <-waitCh:
		if r.Status != protocol.StatusPending || r.Error != nil {
			t.Fatalf("cancelled gate_wait receipt = %+v, want pending/no error", r)
		}
		if m := decodeResult(t, r); m["gate_id"] != gate.ID || m["blocked"] != true {
			t.Fatalf("cancelled gate_wait result = %s", r.Result)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled gate_wait did not return")
	}
	if got := env.gate(gate.ID); got.State != "pending_human" {
		t.Fatalf("cancelled wait changed gate to %q", got.State)
	}
}

func TestRejectedGateCannotBeReopenedAutomatically(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	body := map[string]any{"kind": "plan", "question": "approve plan?", "proposal_ref": "artifact-plan-1", "options": []string{"yes", "no"}, "wait_ms": 20000}
	args := env.argsFor(env.attach, "m_ask_reject", env.attach.TurnID, env.attach.ObserveOpID, body)
	resCh := make(chan protocol.Receipt, 1)
	go func() { resCh <- env.callRaw(protocol.ToolAskHuman, args) }()
	var g store.Gate
	waitUntil(t, 3*time.Second, "plan gate", func() bool {
		gs := env.gates()
		if len(gs) == 1 {
			g = gs[0]
			return true
		}
		return false
	})
	if _, err := env.h.Decide(context.Background(), DecideInput{
		GateID: g.ID, ExpectedRev: g.Rev, Subject: g.SubjectHash, Decision: "reject",
		ReplyText: "not safe", DeciderID: "human-test",
	}); err != nil {
		t.Fatalf("reject Decide: %v", err)
	}
	select {
	case r := <-resCh:
		if r.Status != protocol.StatusOK || r.Error != nil {
			t.Fatalf("rejected answer should be a structured result, not error: %+v", r)
		}
		m := decodeResult(t, r)
		if m["state"] != "rejected" || m["decision"] != "reject" || m["reply_text"] != "not safe" {
			t.Fatalf("rejected view = %s", r.Result)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ask_human did not wake on reject")
	}
	if gs := env.gates(); len(gs) != 1 || gs[0].State != "rejected" {
		t.Fatalf("gate state after reject: %+v", gs)
	}
	// A new msg_id with the exact same intent must not silently create a fresh gate.
	rNew := env.call(protocol.ToolAskHuman, map[string]any{
		"kind": "plan", "question": "approve plan?", "proposal_ref": "artifact-plan-1",
		"options": []string{"yes", "no"}, "wait_ms": 0,
	})
	if rNew.Status != protocol.StatusError {
		t.Fatalf("rejected intent reopened: %+v", rNew)
	}
	requireCode(t, rNew, protocol.CodeGateRejected)
	if got := len(env.gates()); got != 1 {
		t.Fatalf("rejected intent created %d gates, want 1", got)
	}
}

func TestReportDoneDoesNotClosePendingHumanGate(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	r := env.call(protocol.ToolAskHuman, map[string]any{
		"kind": "scope_change", "question": "widen path scope?", "proposal_ref": "scope-proposal-1",
		"options": []string{"yes", "no"}, "wait_ms": 0,
	})
	if r.Status != protocol.StatusPending {
		t.Fatalf("scope_change ask: %+v", r)
	}
	gateID, _, _ := gateResult(t, r)
	done := env.call(protocol.ToolReport, map[string]any{
		"kind": "done", "outcome": "self-reported complete", "artifact_ids": []string{},
	})
	if done.Status != protocol.StatusOK {
		t.Fatalf("report done while gate pending: %+v", done)
	}
	if g := env.gate(gateID); g.State != "pending_human" || g.Rev != 1 {
		t.Fatalf("report.done changed the human gate: %+v", g)
	}
	// The session's logical turn lock was released, but the human gate remains
	// authoritative and can still be answered by the device path.
	if sess := getSession(t, env, env.attach.SessionID); sess.ActiveTurnID != "" {
		t.Fatalf("active_turn_id=%q after done", sess.ActiveTurnID)
	}
}

func TestConcurrentDecideOnlyFirstExpectedRevWinsAndConsumeOnce(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	r := env.call(protocol.ToolAskHuman, map[string]any{
		"kind": "risk", "question": "approve risky push?", "proposal_ref": "proposal-1",
		"options": []string{"yes", "no"}, "wait_ms": 0,
	})
	if r.Status != protocol.StatusPending {
		t.Fatalf("ask pending: %+v", r)
	}
	gateID, subject, rev := gateResult(t, r)
	g := env.gate(gateID)

	// Wrong subject and invalid selected option do not consume the revision.
	if _, err := env.h.Decide(context.Background(), DecideInput{
		GateID: gateID, ExpectedRev: g.Rev, Subject: "not-the-subject", Decision: "approve",
	}); err == nil || err.(*protocol.Error).Code != protocol.CodeSubjectMismatch {
		t.Fatalf("wrong subject err=%v", err)
	}
	if _, err := env.h.Decide(context.Background(), DecideInput{
		GateID: gateID, ExpectedRev: g.Rev, Subject: g.SubjectHash, Decision: "approve", SelectedOption: "bogus",
	}); err == nil || err.(*protocol.Error).Code != protocol.CodeInvalidArgument {
		t.Fatalf("invalid option err=%v", err)
	}
	if g2 := env.gate(gateID); g2.Rev != g.Rev || g2.State != "pending_human" {
		t.Fatalf("invalid attempts mutated gate: %+v", g2)
	}

	type outcome struct {
		gv  GateView
		err error
	}
	outs := make(chan outcome, 2)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for _, who := range []string{"phone", "mac"} {
		who := who
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			gv, err := env.h.Decide(context.Background(), DecideInput{
				GateID: gateID, ExpectedRev: g.Rev, Subject: g.SubjectHash,
				Decision: "approve", ReplyText: "double click from " + who, DeciderID: who,
			})
			outs <- outcome{gv: gv, err: err}
		}()
	}
	close(start)
	wg.Wait()
	close(outs)
	wins, stale := 0, 0
	for out := range outs {
		if out.err == nil {
			wins++
			if out.gv.State != "approved" || out.gv.Rev != 2 {
				t.Fatalf("winner view=%+v", out.gv)
			}
			continue
		}
		pe, ok := out.err.(*protocol.Error)
		if !ok || pe.Code != protocol.CodeStaleRev {
			t.Fatalf("loser err=%v, want STALE_REV", out.err)
		}
		stale++
	}
	if wins != 1 || stale != 1 {
		t.Fatalf("decisions: wins=%d stale=%d, want 1/1", wins, stale)
	}
	gAfter := env.gate(gateID)
	if gAfter.State != "approved" || gAfter.Rev != 2 {
		t.Fatalf("post-race gate = %+v", gAfter)
	}
	if _, err := env.h.Decide(context.Background(), DecideInput{
		GateID: gateID, ExpectedRev: rev, Subject: subject, Decision: "approve",
	}); err == nil || err.(*protocol.Error).Code != protocol.CodeStaleRev {
		t.Fatalf("stale sequential decide err=%v", err)
	}
	// A twin using the already-incremented revision gets NOT_PENDING, not another decision.
	if _, err := env.h.Decide(context.Background(), DecideInput{
		GateID: gateID, ExpectedRev: 2, Subject: subject, Decision: "approve",
	}); err == nil || err.(*protocol.Error).Code != protocol.CodeGateNotPending {
		t.Fatalf("second fresh-rev decide err=%v", err)
	}

	// One-shot consumption bound to one consumer operation.
	cv, err := env.h.ConsumeGate(context.Background(), ConsumeGateInput{
		GateID: gateID, ExpectedRev: 2, ConsumerOpID: "op_consumer_once",
	})
	if err != nil || cv.State != "consumed" || cv.Rev != 3 {
		t.Fatalf("ConsumeGate first: %+v err=%v", cv, err)
	}
	stored := env.gate(gateID)
	if stored.ConsumedOp != "op_consumer_once" {
		t.Fatalf("consumed_op = %q, want op_consumer_once", stored.ConsumedOp)
	}
	if _, err := env.h.ConsumeGate(context.Background(), ConsumeGateInput{
		GateID: gateID, ExpectedRev: 3, ConsumerOpID: "op_consumer_twice",
	}); err == nil || err.(*protocol.Error).Code != protocol.CodeGateAlreadyConsumed {
		t.Fatalf("second consume err=%v", err)
	}
	// Same intent after consumption cannot mint a fresh live gate.
	rNew := env.call(protocol.ToolAskHuman, map[string]any{
		"kind": "risk", "question": "approve risky push?", "proposal_ref": "proposal-1",
		"options": []string{"yes", "no"}, "wait_ms": 0,
	})
	if rNew.Status != protocol.StatusError {
		t.Fatalf("consumed intent recreated: %+v", rNew)
	}
	requireCode(t, rNew, protocol.CodeGateAlreadyConsumed)
}

func TestDecideMsgIDReplaysOriginalDecisionAndRejectsDigestChange(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	r := env.call(protocol.ToolAskHuman, map[string]any{
		"kind": "question", "question": "idempotent decide?", "options": []string{"yes", "no"}, "wait_ms": 0,
	})
	gateID, subject, rev := gateResult(t, r)
	in := DecideInput{
		MsgID: "admin_decide_fixed", GateID: gateID, ExpectedRev: rev, Subject: subject,
		Decision: "approve", ReplyText: "yes once", DeciderID: "human-test",
	}
	g1, err := env.h.Decide(context.Background(), in)
	if err != nil || g1.State != "approved" || g1.Rev != rev+1 {
		t.Fatalf("first decide: %+v err=%v", g1, err)
	}
	// Retry with the same msg_id + same canonical request returns the original
	// decision even though the gate revision has already advanced.
	g2, err := env.h.Decide(context.Background(), in)
	if err != nil {
		t.Fatalf("idempotent decide replay: %v", err)
	}
	b1, _ := json.Marshal(g1)
	b2, _ := json.Marshal(g2)
	if string(b1) != string(b2) {
		t.Fatalf("replayed decision changed\nfirst=%s\nsecond=%s", b1, b2)
	}
	in.Decision = "reject"
	if _, err := env.h.Decide(context.Background(), in); err == nil || err.(*protocol.Error).Code != protocol.CodeIDConflict {
		t.Fatalf("same msg_id with changed digest err=%v, want ID_CONFLICT", err)
	}
	// A fresh msg_id sees the advanced revision and must be stale.
	in.MsgID = "admin_decide_fresh"
	if _, err := env.h.Decide(context.Background(), in); err == nil || err.(*protocol.Error).Code != protocol.CodeStaleRev {
		t.Fatalf("fresh msg stale decide err=%v", err)
	}
}
