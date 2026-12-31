package adapter

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"pigeon/internal/protocol"
)

type dispatchFinishedCall struct {
	missionID string
	slot      string
	nativeRef string
	committed bool
	active    bool
}

// TestManagerDispatchFinishedHookReportsCommittedFinalAnswerOnly pins the
// Wave 7a-1 contract: committed is true only when runSink.OnDone truly
// committed the final answer. Failed reports, cancellations and runs that
// never reached a final answer must carry committed=false so the observer
// never advances its watermark past an answer that never landed in chat.
func TestManagerDispatchFinishedHookReportsCommittedFinalAnswerOnly(t *testing.T) {
	newCallRecorder := func(manager *Manager) chan dispatchFinishedCall {
		calls := make(chan dispatchFinishedCall, 4)
		manager.SetDispatchFinishedHook(func(missionID, slot, nativeRef string, committed bool) {
			calls <- dispatchFinishedCall{
				missionID: missionID, slot: slot, nativeRef: nativeRef, committed: committed,
				active: manager.HasActiveDispatch(missionID, slot),
			}
		})
		return calls
	}
	waitCall := func(t *testing.T, calls chan dispatchFinishedCall) dispatchFinishedCall {
		t.Helper()
		select {
		case call := <-calls:
			return call
		case <-time.After(2 * time.Second):
			t.Fatal("dispatch finished hook was not called")
			return dispatchFinishedCall{}
		}
	}

	t.Run("committed final answer", func(t *testing.T) {
		hub := newFakeHub(baseBinding(t))
		manager := NewManager(hub, ManagerOptions{ProgressEvery: time.Hour})
		calls := newCallRecorder(manager)
		manager.Register(&funcRunner{kind: "engine-a", run: func(_ context.Context, _ DispatchSpec, sink EventSink) (RunOutcome, error) {
			sink.OnSessionRef("native-done")
			sink.OnDone("最终答复")
			return RunOutcome{Summary: "最终答复"}, nil
		}})
		job := baseJob("readonly")
		manager.HandleDispatch(job)
		call := waitCall(t, calls)
		if !call.committed || call.nativeRef != "native-done" ||
			call.missionID != job.MissionID || call.slot != job.Slot || !call.active {
			t.Fatalf("committed finished hook = %+v, want committed=true nativeRef=native-done active=true", call)
		}
		waitForAdapter(t, 2*time.Second, "run placeholder cleanup", func() bool {
			return !manager.HasActiveDispatch(job.MissionID, job.Slot)
		})
		hub.mu.Lock()
		defer hub.mu.Unlock()
		if len(hub.done) != 1 {
			t.Fatalf("done reports = %+v, want 1", hub.done)
		}
	})

	t.Run("final answer report failure", func(t *testing.T) {
		hub := newFakeHub(baseBinding(t))
		hub.doneErr = errors.New("done report could not be stored")
		manager := NewManager(hub, ManagerOptions{ProgressEvery: time.Hour})
		calls := newCallRecorder(manager)
		block := "```pigeon-dispatch\n" + `{"target_slot":"reviewer","prompt":"请评审"}` + "\n```"
		manager.Register(&funcRunner{kind: "engine-a", run: func(_ context.Context, _ DispatchSpec, sink EventSink) (RunOutcome, error) {
			sink.OnDone("reply\n" + block)
			return RunOutcome{}, nil
		}})
		job := baseJob("readonly")
		manager.HandleDispatch(job)
		call := waitCall(t, calls)
		if call.committed || !call.active {
			t.Fatalf("failed final report hook = %+v, want committed=false active=true", call)
		}
		hub.mu.Lock()
		defer hub.mu.Unlock()
		if len(hub.proposals) != 0 {
			t.Fatalf("proposals opened after uncommitted final report: %+v", hub.proposals)
		}
	})

	t.Run("failed execution report", func(t *testing.T) {
		hub := newFakeHub(baseBinding(t))
		manager := NewManager(hub, ManagerOptions{ProgressEvery: time.Hour})
		calls := newCallRecorder(manager)
		manager.Register(&funcRunner{kind: "engine-a", run: func(context.Context, DispatchSpec, EventSink) (RunOutcome, error) {
			return RunOutcome{}, errors.New("runner exploded")
		}})
		job := baseJob("readonly")
		job.NativeSessionID = "native-job"
		manager.HandleDispatch(job)
		call := waitCall(t, calls)
		if call.committed || call.nativeRef != "native-job" || !call.active {
			t.Fatalf("failed execution hook = %+v, want committed=false nativeRef=native-job active=true", call)
		}
		hub.mu.Lock()
		defer hub.mu.Unlock()
		if len(hub.failed) != 1 || hub.failed[0].RunID != job.RunID {
			t.Fatalf("failure reports = %+v", hub.failed)
		}
	})

	t.Run("canceled execution", func(t *testing.T) {
		hub := newFakeHub(baseBinding(t))
		manager := NewManager(hub, ManagerOptions{ProgressEvery: time.Hour})
		calls := newCallRecorder(manager)
		started := make(chan struct{})
		manager.Register(&funcRunner{kind: "engine-a", run: func(ctx context.Context, _ DispatchSpec, _ EventSink) (RunOutcome, error) {
			close(started)
			<-ctx.Done()
			return RunOutcome{}, ctx.Err()
		}})
		job := baseJob("readonly")
		manager.HandleDispatch(job)
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("runner did not start")
		}
		manager.CancelAll()
		call := waitCall(t, calls)
		if call.committed {
			t.Fatalf("canceled execution hook = %+v, want committed=false", call)
		}
		hub.mu.Lock()
		defer hub.mu.Unlock()
		if len(hub.done) != 0 {
			t.Fatalf("canceled run committed a final answer: %+v", hub.done)
		}
		if len(hub.failed) != 1 || hub.failed[0].Code != "CANCELLED" {
			t.Fatalf("canceled run failure reports = %+v", hub.failed)
		}
	})

	t.Run("execution never reaches final answer", func(t *testing.T) {
		hub := newFakeHub(baseBinding(t))
		hub.acquireErr = protocol.E(protocol.CodeLeaseBusy, "workspace already has a live writer")
		manager := NewManager(hub, ManagerOptions{ProgressEvery: time.Hour})
		calls := newCallRecorder(manager)
		runnerCalls := 0
		manager.Register(&funcRunner{kind: "engine-a", run: func(context.Context, DispatchSpec, EventSink) (RunOutcome, error) {
			runnerCalls++
			return RunOutcome{Summary: "should not run"}, nil
		}})
		job := baseJob("workspace")
		manager.HandleDispatch(job)
		call := waitCall(t, calls)
		if call.committed || !call.active {
			t.Fatalf("lease-busy hook = %+v, want committed=false active=true", call)
		}
		if runnerCalls != 0 {
			t.Fatalf("runner ran %d times despite busy lease", runnerCalls)
		}
		hub.mu.Lock()
		defer hub.mu.Unlock()
		if len(hub.failed) != 1 || hub.failed[0].Code != protocol.CodeLeaseBusy {
			t.Fatalf("lease-busy failure reports = %+v", hub.failed)
		}
	})

	t.Run("unsupported engine never starts", func(t *testing.T) {
		hub := newFakeHub(baseBinding(t))
		manager := NewManager(hub, ManagerOptions{ProgressEvery: time.Hour})
		calls := newCallRecorder(manager)
		job := baseJob("readonly")
		job.ProviderKind = "engine-missing"
		manager.HandleDispatch(job)
		call := waitCall(t, calls)
		if call.committed || !call.active {
			t.Fatalf("unsupported-engine hook = %+v, want committed=false active=true", call)
		}
		hub.mu.Lock()
		defer hub.mu.Unlock()
		if len(hub.failed) != 1 || hub.failed[0].Code != "ENGINE_NOT_READY" {
			t.Fatalf("unsupported-engine failure reports = %+v", hub.failed)
		}
	})

	t.Run("conflict is rejected before registration", func(t *testing.T) {
		hub := newFakeHub(baseBinding(t))
		manager := NewManager(hub, ManagerOptions{ProgressEvery: time.Hour})
		calls := newCallRecorder(manager)
		started := make(chan struct{})
		release := make(chan struct{})
		var releaseOnce sync.Once
		unblock := func() { releaseOnce.Do(func() { close(release) }) }
		defer unblock()
		manager.Register(&funcRunner{kind: "engine-a", run: func(_ context.Context, _ DispatchSpec, sink EventSink) (RunOutcome, error) {
			close(started)
			<-release
			sink.OnDone("已完成")
			return RunOutcome{Summary: "已完成"}, nil
		}})
		job1 := baseJob("workspace")
		manager.HandleDispatch(job1)
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("first run did not start")
		}
		conflicting := baseJob("workspace")
		conflicting.RunID, conflicting.OperationID, conflicting.Slot = "run_conflict", "op_conflict", "reviewer"
		manager.HandleDispatch(conflicting)
		hub.mu.Lock()
		failures := append([]protocol.RunFailedReport(nil), hub.failed...)
		hub.mu.Unlock()
		if len(failures) != 1 || failures[0].Code != protocol.CodeLeaseBusy {
			t.Fatalf("conflicting dispatch failure = %+v, want one LEASE_BUSY", failures)
		}
		rejected := waitCall(t, calls)
		if rejected.committed || rejected.missionID != conflicting.MissionID ||
			rejected.slot != conflicting.Slot || rejected.active {
			t.Fatalf("conflicting dispatch finished hook = %+v, want committed=false active=false (no placeholder)", rejected)
		}
		unblock()
		call := waitCall(t, calls)
		if !call.committed || call.missionID != job1.MissionID {
			t.Fatalf("accepted run finished hook = %+v, want committed=true", call)
		}
	})

	t.Run("drain rejection reports uncommitted", func(t *testing.T) {
		hub := newFakeHub(baseBinding(t))
		manager := NewManager(hub, ManagerOptions{ProgressEvery: time.Hour})
		calls := newCallRecorder(manager)
		if _, already := manager.RequestDrain(func() {}); already {
			t.Fatal("first RequestDrain reported already scheduled")
		}
		job := baseJob("readonly")
		job.NativeSessionID = "native-drain"
		manager.HandleDispatch(job)
		call := waitCall(t, calls)
		if call.committed || call.missionID != job.MissionID || call.slot != job.Slot ||
			call.nativeRef != "native-drain" || call.active {
			t.Fatalf("drain rejection finished hook = %+v, want committed=false active=false", call)
		}
		hub.mu.Lock()
		defer hub.mu.Unlock()
		if len(hub.failed) != 1 || hub.failed[0].Code != "RELOADING" {
			t.Fatalf("drain rejection failure reports = %+v", hub.failed)
		}
	})

	t.Run("invalid permission reports uncommitted", func(t *testing.T) {
		hub := newFakeHub(baseBinding(t))
		manager := NewManager(hub, ManagerOptions{ProgressEvery: time.Hour})
		calls := newCallRecorder(manager)
		job := baseJob("root")
		job.NativeSessionID = "native-permission"
		manager.HandleDispatch(job)
		call := waitCall(t, calls)
		if call.committed || call.missionID != job.MissionID || call.slot != job.Slot ||
			call.nativeRef != "native-permission" || call.active {
			t.Fatalf("invalid-permission finished hook = %+v, want committed=false active=false", call)
		}
		hub.mu.Lock()
		defer hub.mu.Unlock()
		if len(hub.failed) != 1 || hub.failed[0].Code != "INVALID_PERMISSION" {
			t.Fatalf("invalid-permission failure reports = %+v", hub.failed)
		}
	})

	t.Run("failed report still allows escalation", func(t *testing.T) {
		base := newFakeHub(baseBinding(t))
		hub := &escalationFakeHub{fakeHub: base}
		manager := NewManager(hub, ManagerOptions{ProgressEvery: time.Hour})
		calls := newCallRecorder(manager)
		manager.Register(&funcRunner{kind: "engine-a", run: func(context.Context, DispatchSpec, EventSink) (RunOutcome, error) {
			return RunOutcome{}, errors.New("cp: /Applications/Pigeon.app: Operation not permitted")
		}})
		job := baseJob("workspace")
		manager.HandleDispatch(job)
		call := waitCall(t, calls)
		if call.committed {
			t.Fatalf("sandbox-blocked hook = %+v, want committed=false", call)
		}
		hub.proposalMu.Lock()
		defer hub.proposalMu.Unlock()
		if len(hub.escalations) != 1 {
			t.Fatalf("escalation proposals = %+v, want 1 (terminalReported must remain true after a stored failure report)", hub.escalations)
		}
		base.mu.Lock()
		defer base.mu.Unlock()
		if len(base.failed) != 1 {
			t.Fatalf("sandbox failure reports = %+v", base.failed)
		}
	})
}
