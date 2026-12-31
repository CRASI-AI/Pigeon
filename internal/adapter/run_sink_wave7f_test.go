package adapter

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"pigeon/internal/protocol"
)

// Wave 7f-1 P1-05: the done report carries TurnID and a failed final report is
// never swallowed: it must fall back to a failed report with the same
// OperationID/SessionID/TurnID identity, and only a committed fallback may
// mark the terminal report as stored.
func TestRunSinkOnDoneCarriesTurnIDAndFailureFallback(t *testing.T) {
	t.Run("successful final report carries TurnID without failure report", func(t *testing.T) {
		sink, hub := newWave7eRunSink(t)
		sink.OnDone("最终答复")
		hub.mu.Lock()
		defer hub.mu.Unlock()
		if len(hub.done) != 1 {
			t.Fatalf("done reports = %+v, want exactly 1", hub.done)
		}
		report := hub.done[0]
		if report.TurnID != "trn_wave7e" || report.OperationID != "op_test" ||
			report.SessionID != "ses_wave7e" || report.MissionID != "mis_test" ||
			report.RunID != "run_test" {
			t.Fatalf("done report identity = %+v, want TurnID trn_wave7e", report)
		}
		if len(hub.failed) != 0 {
			t.Fatalf("successful final report triggered failure reports: %+v", hub.failed)
		}
		if !sink.reportCommitted() || !sink.terminalReported() {
			t.Fatalf("sink committed=%v terminalReported=%v, want true/true",
				sink.reportCommitted(), sink.terminalReported())
		}
	})

	t.Run("done report failure falls back to one failed report with same identity", func(t *testing.T) {
		sink, hub := newWave7eRunSink(t)
		hub.doneErr = errors.New("done report could not be stored")
		sink.OnDone("最终答复")
		// A second terminal callback must stay idempotent.
		sink.OnDone("重复答复")
		sink.OnFailed("RUN_FAILED", "重复失败")

		hub.mu.Lock()
		defer hub.mu.Unlock()
		if len(hub.done) != 1 || len(hub.failed) != 1 {
			t.Fatalf("done=%d failed=%d, want exactly 1 each: done=%+v failed=%+v",
				len(hub.done), len(hub.failed), hub.done, hub.failed)
		}
		done := hub.done[0]
		if done.TurnID != "trn_wave7e" {
			t.Fatalf("done report TurnID = %q, want trn_wave7e", done.TurnID)
		}
		failed := hub.failed[0]
		if failed.MissionID != "mis_test" || failed.RunID != "run_test" ||
			failed.OperationID != "op_test" || failed.SessionID != "ses_wave7e" ||
			failed.TurnID != "trn_wave7e" || failed.AuthorID != "executor" {
			t.Fatalf("fallback failure identity = %+v, want same operation/session/turn", failed)
		}
		if failed.Code != "FINAL_REPORT_FAILED" {
			t.Fatalf("fallback failure code = %q, want FINAL_REPORT_FAILED", failed.Code)
		}
		if !strings.Contains(failed.Message, "done report could not be stored") {
			t.Fatalf("fallback failure message = %q, want sanitized cause", failed.Message)
		}
		if sink.reportCommitted() {
			t.Fatal("final answer report failure still marked reportCommitted")
		}
		if !sink.terminalReported() {
			t.Fatal("stored fallback failure did not mark terminalReported")
		}
	})

	t.Run("stale rejection keeps no message and uncommitted", func(t *testing.T) {
		sink, hub := newWave7eRunSink(t)
		stale := protocol.E(protocol.CodeStopped, "hub is stopped")
		hub.doneErr = stale
		hub.failErr = stale
		sink.OnDone("最终答复")
		hub.mu.Lock()
		defer hub.mu.Unlock()
		if len(hub.done) != 1 || len(hub.failed) != 1 {
			t.Fatalf("done=%d failed=%d, want one attempted report each", len(hub.done), len(hub.failed))
		}
		if hub.failed[0].Code != "FINAL_REPORT_FAILED" || hub.failed[0].TurnID != "trn_wave7e" {
			t.Fatalf("stale fallback failure = %+v", hub.failed[0])
		}
		if sink.reportCommitted() {
			t.Fatal("stale rejection marked reportCommitted")
		}
		if sink.terminalReported() {
			t.Fatal("rejected fallback failure marked terminalReported")
		}
	})

	t.Run("failure reason is sanitized and bounded", func(t *testing.T) {
		sink, hub := newWave7eRunSink(t)
		hub.doneErr = errors.New("store failed password=hunter2 authorization: Bearer topsecret\n" + strings.Repeat("长原因", 400))
		sink.OnDone("最终答复")
		hub.mu.Lock()
		defer hub.mu.Unlock()
		if len(hub.failed) != 1 {
			t.Fatalf("failed reports = %+v, want 1", hub.failed)
		}
		message := hub.failed[0].Message
		if strings.Contains(message, "hunter2") || strings.Contains(message, "password=hunter2") ||
			strings.Contains(message, "topsecret") {
			t.Fatalf("failure message leaked a credential: %q", message)
		}
		if strings.Contains(message, "\n") {
			t.Fatalf("failure message kept a newline: %q", message)
		}
		if !strings.Contains(message, "store failed") {
			t.Fatalf("failure message dropped the cause: %q", message)
		}
		if utf8.RuneCountInString(message) > 600 {
			t.Fatalf("failure message runes = %d, want <= 600", utf8.RuneCountInString(message))
		}
	})
}

func TestRunSinkOnFailedCarriesTurnID(t *testing.T) {
	sink, hub := newWave7eRunSink(t)
	sink.OnFailed("E_RUN", "boom")
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if len(hub.failed) != 1 || len(hub.done) != 0 {
		t.Fatalf("failed=%+v done=%+v, want one failed report and no done report", hub.failed, hub.done)
	}
	report := hub.failed[0]
	if report.TurnID != "trn_wave7e" || report.OperationID != "op_test" ||
		report.SessionID != "ses_wave7e" || report.Code != "E_RUN" {
		t.Fatalf("failed report identity = %+v, want TurnID trn_wave7e", report)
	}
	if sink.reportCommitted() {
		t.Fatal("failure-only run reported committed final answer")
	}
	if !sink.terminalReported() {
		t.Fatal("stored failure report did not mark terminalReported")
	}
}

// FinishExecution must carry the same OperationID/TurnID as the terminal
// report so core can make it an idempotent no-op after a committed final turn.
func TestManagerFinishExecutionCarriesOperationAndTurnID(t *testing.T) {
	hub := newFakeHub(baseBinding(t))
	manager := NewManager(hub, ManagerOptions{ProgressEvery: time.Hour})
	committed := make(chan bool, 1)
	manager.SetDispatchFinishedHook(func(_, _, _ string, ok bool) { committed <- ok })
	manager.Register(&funcRunner{kind: "engine-a", run: func(_ context.Context, _ DispatchSpec, sink EventSink) (RunOutcome, error) {
		sink.OnDone("已完成")
		return RunOutcome{Summary: "已完成"}, nil
	}})
	job := baseJob("readonly")
	job.RunID = "run_finish"
	job.OperationID = "op_finish"
	manager.HandleDispatch(job)

	select {
	case ok := <-committed:
		if !ok {
			t.Fatal("successful run dispatch-finished hook reported committed=false")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("dispatch finished hook was not called")
	}
	waitForAdapter(t, 3*time.Second, "finish execution receipt", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return len(hub.finished) == 1
	})
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if len(hub.done) != 1 || len(hub.failed) != 0 {
		t.Fatalf("done=%+v failed=%+v, want one done report and no failed report", hub.done, hub.failed)
	}
	if hub.done[0].TurnID != "trn_fake" || hub.done[0].OperationID != "op_finish" {
		t.Fatalf("done report = %+v, want op_finish/trn_fake", hub.done[0])
	}
	finish := hub.finished[0]
	if finish.SessionID != "ses_fake" || finish.OperationID != "op_finish" || finish.TurnID != "trn_fake" {
		t.Fatalf("FinishExecution = %+v, want ses_fake/op_finish/trn_fake", finish)
	}
}
