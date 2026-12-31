package adapter

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pigeon/internal/protocol"
)

// --- Wave 7a-1 A2: atomic conflict detection and placeholder registration ---

// a2Hub blocks the first failure report so a conflicting execution cannot
// remove its placeholder before the other goroutine performs its own check.
type a2Hub struct {
	*fakeHub
	blockRunID    string
	failedEntered chan struct{}
	enteredOnce   sync.Once
	failGate      chan struct{}
}

func (h *a2Hub) ReportExecutionFailed(_ context.Context, report protocol.RunFailedReport) error {
	h.mu.Lock()
	h.failed = append(h.failed, report)
	h.mu.Unlock()
	if report.RunID == h.blockRunID {
		h.enteredOnce.Do(func() { close(h.failedEntered) })
		<-h.failGate
	}
	return nil
}

// TestManagerConcurrentWritesAcceptExactlyOne drives two same-workspace write
// dispatches that both reach the manager before either execution starts.
// Before the fix each dispatch registered its placeholder before checking
// conflicts, so both execution goroutines observed each other and rejected
// both jobs. After the fix the conflict check and placeholder registration
// share one critical section and exactly one job is accepted.
func TestManagerConcurrentWritesAcceptExactlyOne(t *testing.T) {
	previous := runtime.GOMAXPROCS(1)
	t.Cleanup(func() { runtime.GOMAXPROCS(previous) })

	workspace := t.TempDir()
	hub := &a2Hub{
		fakeHub: newFakeHub(protocol.WorkspaceBinding{
			WorkspaceKey: "repo:test", PrimaryPath: workspace,
		}),
		blockRunID:    "run_wave7_b",
		failedEntered: make(chan struct{}), failGate: make(chan struct{}),
	}
	var failGateOnce sync.Once
	releaseFailures := func() { failGateOnce.Do(func() { close(hub.failGate) }) }
	t.Cleanup(releaseFailures)
	manager := NewManager(hub, ManagerOptions{ProgressEvery: time.Hour})

	started := make(chan string, 2)
	var startedCount atomic.Int64
	runnerRelease := make(chan struct{})
	var runnerReleaseOnce sync.Once
	unblockRunner := func() { runnerReleaseOnce.Do(func() { close(runnerRelease) }) }
	t.Cleanup(unblockRunner)

	manager.Register(&funcRunner{kind: "engine-a", run: func(_ context.Context, spec DispatchSpec, sink EventSink) (RunOutcome, error) {
		startedCount.Add(1)
		started <- spec.RunID
		<-runnerRelease
		sink.OnDone("已完成 " + spec.RunID)
		return RunOutcome{Summary: "已完成 " + spec.RunID}, nil
	}})

	job1 := baseJob("workspace")
	job1.RunID, job1.OperationID = "run_wave7_a", "op_wave7_a"
	job2 := baseJob("workspace")
	job2.RunID, job2.OperationID, job2.Slot = "run_wave7_b", "op_wave7_b", "reviewer"

	// Dispatch job1 synchronously (it only queues its execution goroutine) and
	// then queue job2 ahead of that execution goroutine. Both jobs therefore
	// register their placeholders before either execution goroutine runs.
	manager.HandleDispatch(job1)
	go manager.HandleDispatch(job2)

	select {
	case <-hub.failedEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("no conflicting dispatch reached the failure report")
	}
	// The blocked failure report keeps job2's placeholder in place long enough
	// for job1's execution goroutine to perform its own conflict check.
	waitForAdapter(t, 2*time.Second, "one accepted or both rejected", func() bool {
		hub.mu.Lock()
		failures := len(hub.failed)
		hub.mu.Unlock()
		return startedCount.Load() > 0 || failures >= 2
	})
	releaseFailures()

	hub.mu.Lock()
	failures := append([]protocol.RunFailedReport(nil), hub.failed...)
	hub.mu.Unlock()
	if got := startedCount.Load(); got != 1 {
		t.Fatalf("started runs = %d, want exactly 1 (failures=%+v)", got, failures)
	}
	if len(failures) != 1 {
		t.Fatalf("failure reports = %+v, want exactly 1", failures)
	}
	if failures[0].Code != protocol.CodeLeaseBusy && failures[0].Code != protocol.CodeSessionBusy {
		t.Fatalf("conflicting dispatch failure code = %q, want LEASE_BUSY or SESSION_BUSY", failures[0].Code)
	}
	accepted := <-started
	if failures[0].RunID == accepted {
		t.Fatalf("run %q was both accepted and rejected: failure=%+v", accepted, failures[0])
	}
	unblockRunner()
	waitForAdapter(t, 3*time.Second, "accepted run completion", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return len(hub.done) == 1 && len(hub.finished) == 1
	})
}

// --- Wave 7a-1 A3: strict renewal and goroutine shutdown ordering ----------

// leaseInterleaveHub blocks the first renewal until the test releases it so
// the run can finish while a renewal is still in flight.
type leaseInterleaveHub struct {
	*fakeHub

	mu2 sync.Mutex

	renewStarted   chan struct{}
	renewStartOnce sync.Once
	allowRenew     chan struct{}

	renewInFlight      bool
	renewCalls         int
	renewFences        []int64
	releaseCalls       int
	releaseFences      []int64
	releaseDuringRenew bool
	releaseAttempted   chan struct{}
	releaseOnce        sync.Once
}

func (h *leaseInterleaveHub) RenewWorkspaceLease(_ context.Context, workspaceKey, sessionID, turnID string, expectedFence int64, _ int64) (protocol.WorkspaceLease, error) {
	h.mu2.Lock()
	h.renewInFlight = true
	h.renewCalls++
	h.renewFences = append(h.renewFences, expectedFence)
	calls := h.renewCalls
	h.mu2.Unlock()
	h.renewStartOnce.Do(func() { close(h.renewStarted) })
	<-h.allowRenew
	h.mu2.Lock()
	h.renewInFlight = false
	h.mu2.Unlock()
	return protocol.WorkspaceLease{
		WorkspaceKey: workspaceKey, Fence: expectedFence, OwnerSession: sessionID,
		TurnID: turnID, State: "active", Rev: int64(calls),
	}, nil
}

func (h *leaseInterleaveHub) ReleaseWorkspaceLease(_ context.Context, _, _, _ string, fence int64) error {
	h.mu2.Lock()
	h.releaseCalls++
	h.releaseFences = append(h.releaseFences, fence)
	if h.renewInFlight {
		h.releaseDuringRenew = true
		h.releaseOnce.Do(func() { close(h.releaseAttempted) })
	}
	h.mu2.Unlock()
	return nil
}

func TestManagerRenewalWaitsForRenewGoroutineBeforeReleasingOriginalFence(t *testing.T) {
	workspace := t.TempDir()
	hub := &leaseInterleaveHub{
		fakeHub: newFakeHub(protocol.WorkspaceBinding{
			WorkspaceKey: "repo:test", PrimaryPath: workspace,
		}),
		renewStarted: make(chan struct{}), allowRenew: make(chan struct{}),
		releaseAttempted: make(chan struct{}),
	}
	var allowOnce sync.Once
	allow := func() { allowOnce.Do(func() { close(hub.allowRenew) }) }
	t.Cleanup(allow)
	manager := NewManager(hub, ManagerOptions{LeaseTTL: 60 * time.Millisecond, ProgressEvery: time.Hour})
	manager.Register(&funcRunner{kind: "engine-a", run: func(ctx context.Context, _ DispatchSpec, sink EventSink) (RunOutcome, error) {
		select {
		case <-hub.renewStarted:
		case <-ctx.Done():
			return RunOutcome{}, ctx.Err()
		}
		sink.OnDone("已完成")
		return RunOutcome{Summary: "已完成"}, nil
	}})
	job := baseJob("workspace")
	job.RunID, job.OperationID = "run_interleave", "op_interleave"
	manager.HandleDispatch(job)

	waitForAdapter(t, 2*time.Second, "in-flight renewal and committed final report", func() bool {
		hub.mu.Lock()
		done := len(hub.done)
		hub.mu.Unlock()
		hub.mu2.Lock()
		entered := hub.renewCalls > 0
		hub.mu2.Unlock()
		return done == 1 && entered
	})

	// The run has committed its final report while the renewal call is still
	// blocked. Release must wait for the renewal goroutine instead of racing it.
	select {
	case <-hub.releaseAttempted:
		t.Fatal("lease release overlapped the in-flight renewal goroutine")
	case <-time.After(200 * time.Millisecond):
	}

	allow()
	waitForAdapter(t, 2*time.Second, "lease release after renewal returns", func() bool {
		hub.mu2.Lock()
		defer hub.mu2.Unlock()
		return hub.releaseCalls == 1
	})
	hub.mu2.Lock()
	defer hub.mu2.Unlock()
	if hub.releaseDuringRenew {
		t.Fatal("lease release overlapped the in-flight renewal goroutine")
	}
	if len(hub.releaseFences) != 1 || hub.releaseFences[0] != 7 {
		t.Fatalf("release fences = %v, want [7] (the original acquired fence)", hub.releaseFences)
	}
	if hub.renewCalls == 0 {
		t.Fatal("renewal never happened")
	}
	for _, fence := range hub.renewFences {
		if fence != 7 {
			t.Fatalf("renew fences = %v, want only the original acquired fence 7", hub.renewFences)
		}
	}
}

func TestManagerStopsRunAndReleasesOriginalFenceWhenRenewalFails(t *testing.T) {
	workspace := t.TempDir()
	hub := newFakeHub(protocol.WorkspaceBinding{
		WorkspaceKey: "repo:test", PrimaryPath: workspace,
	})
	hub.acquireFn = func() (protocol.WorkspaceLease, error) {
		return protocol.WorkspaceLease{
			WorkspaceKey: "repo:test", Fence: 7, OwnerSession: "ses_fake",
			TurnID: "trn_fake", State: "active", Rev: 1,
		}, nil
	}
	hub.renewErr = protocol.E(protocol.CodeLeaseExpired, "lease has expired")
	manager := NewManager(hub, ManagerOptions{LeaseTTL: 60 * time.Millisecond, ProgressEvery: time.Hour})
	started := make(chan struct{})
	cancelled := make(chan struct{})
	manager.Register(&funcRunner{kind: "engine-a", run: func(ctx context.Context, _ DispatchSpec, _ EventSink) (RunOutcome, error) {
		close(started)
		<-ctx.Done()
		close(cancelled)
		return RunOutcome{}, ctx.Err()
	}})
	job := baseJob("workspace")
	job.RunID, job.OperationID = "run_renew", "op_renew"
	manager.HandleDispatch(job)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("runner did not start")
	}

	waitForAdapter(t, 2*time.Second, "renewal failure report", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return len(hub.failed) == 1
	})
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("runner context was not canceled after renewal failure")
	}
	waitForAdapter(t, 2*time.Second, "lease release after renewal failure", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return hub.releaseCalls == 1 && len(hub.finished) == 1
	})

	hub.mu.Lock()
	defer hub.mu.Unlock()
	if hub.failed[0].Code != protocol.CodeLeaseExpired ||
		hub.failed[0].Message != "工作区写租约已失效，任务已取消" {
		t.Fatalf("renewal failure report = %+v", hub.failed[0])
	}
	if len(hub.done) != 0 {
		t.Fatalf("done reports after renewal failure = %+v, want none", hub.done)
	}
	if hub.acquireCalls != 1 {
		t.Fatalf("acquire calls = %d, want 1 (renewals must not re-acquire)", hub.acquireCalls)
	}
	if hub.renewCalls == 0 {
		t.Fatal("RenewWorkspaceLease was never called")
	}
	for _, fence := range hub.renewFences {
		if fence != 7 {
			t.Fatalf("renew fences = %v, want only the original fence 7", hub.renewFences)
		}
	}
	if len(hub.releaseFences) != 1 || hub.releaseFences[0] != 7 {
		t.Fatalf("release fences = %v, want [7] (the original acquired fence)", hub.releaseFences)
	}
}

func TestManagerRenewsLeaseWithExpectedFenceWithoutReacquiring(t *testing.T) {
	workspace := t.TempDir()
	hub := newFakeHub(protocol.WorkspaceBinding{
		WorkspaceKey: "repo:test", PrimaryPath: workspace,
	})
	renewedTwice := make(chan struct{})
	var renewCount atomic.Int64
	hub.renewFn = func(_ context.Context, workspaceKey, sessionID, turnID string, expectedFence int64) (protocol.WorkspaceLease, error) {
		if renewCount.Add(1) == 2 {
			close(renewedTwice)
		}
		return protocol.WorkspaceLease{
			WorkspaceKey: workspaceKey, Fence: expectedFence, OwnerSession: sessionID,
			TurnID: turnID, State: "active", Rev: renewCount.Load() + 1,
		}, nil
	}
	manager := NewManager(hub, ManagerOptions{LeaseTTL: 60 * time.Millisecond, ProgressEvery: time.Hour})
	manager.Register(&funcRunner{kind: "engine-a", run: func(ctx context.Context, _ DispatchSpec, sink EventSink) (RunOutcome, error) {
		select {
		case <-renewedTwice:
		case <-ctx.Done():
			return RunOutcome{}, ctx.Err()
		case <-time.After(500 * time.Millisecond):
			return RunOutcome{}, errors.New("lease was not renewed through RenewWorkspaceLease")
		}
		sink.OnDone("已完成")
		return RunOutcome{Summary: "已完成"}, nil
	}})
	job := baseJob("workspace")
	job.RunID, job.OperationID = "run_ok", "op_ok"
	manager.HandleDispatch(job)
	waitForAdapter(t, 3*time.Second, "renewals and run completion", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return len(hub.done) == 1 && len(hub.finished) == 1 && hub.releaseCalls == 1
	})
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if hub.acquireCalls != 1 {
		t.Fatalf("acquire calls = %d, want 1 (successful renewals must not re-acquire)", hub.acquireCalls)
	}
	if hub.renewCalls < 2 {
		t.Fatalf("renew calls = %d, want >= 2", hub.renewCalls)
	}
	for _, fence := range hub.renewFences {
		if fence != 7 {
			t.Fatalf("renew fences = %v, want only the original acquired fence 7", hub.renewFences)
		}
	}
	if len(hub.releaseFences) != 1 || hub.releaseFences[0] != 7 {
		t.Fatalf("release fences = %v, want [7]", hub.releaseFences)
	}
}

// --- Wave 7a-1 A4: antigravity provider alias -------------------------------

func TestManagerResolvesAntigravityAliasToAgyRunner(t *testing.T) {
	hub := newFakeHub(baseBinding(t))
	manager := NewManager(hub, ManagerOptions{ProgressEvery: time.Hour})
	agy := NewAgyRunner("agy")
	manager.Register(agy)
	for _, kind := range []string{"agy", "antigravity", "Antigravity", " ANTIGRAVITY "} {
		got, ok := manager.runner(kind)
		if !ok || got != agy {
			t.Fatalf("manager.runner(%q) = %v ok=%v, want agy runner", kind, got, ok)
		}
	}
	if got := normalizeProviderKind("antigravity"); got != "agy" {
		t.Fatalf("normalizeProviderKind(antigravity) = %q, want agy", got)
	}

	// Full dispatch path: a job naming "antigravity" must reach the agy runner.
	seen := make(chan DispatchSpec, 1)
	manager.Register(&funcRunner{kind: "agy", run: func(_ context.Context, spec DispatchSpec, _ EventSink) (RunOutcome, error) {
		seen <- spec
		return RunOutcome{Summary: "完成"}, nil
	}})
	job := baseJob("readonly")
	job.ProviderKind = "antigravity"
	job.RunID, job.OperationID = "run_antigravity", "op_antigravity"
	manager.HandleDispatch(job)
	select {
	case spec := <-seen:
		if spec.ProviderKind != "antigravity" {
			t.Fatalf("runner spec provider = %q, want antigravity", spec.ProviderKind)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("antigravity dispatch did not reach the agy runner")
	}
	waitForAdapter(t, 2*time.Second, "antigravity run completion", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return len(hub.done) == 1 && len(hub.finished) == 1
	})

	// With no agy runner registered the chat failure must use the canonical
	// Antigravity display name rather than the raw alias.
	missing := newFakeHub(baseBinding(t))
	missingManager := NewManager(missing, ManagerOptions{ProgressEvery: time.Hour})
	missingJob := baseJob("readonly")
	missingJob.ProviderKind = "antigravity"
	missingManager.HandleDispatch(missingJob)
	waitForAdapter(t, 2*time.Second, "unsupported antigravity failure", func() bool {
		missing.mu.Lock()
		defer missing.mu.Unlock()
		return len(missing.failed) == 1
	})
	missing.mu.Lock()
	defer missing.mu.Unlock()
	if missing.failed[0].Code != "ENGINE_NOT_READY" ||
		!strings.Contains(missing.failed[0].Message, "Antigravity") ||
		!strings.Contains(missing.failed[0].Message, "尚未接入") {
		t.Fatalf("unsupported antigravity failure = %+v", missing.failed[0])
	}
}

// --- Wave 7b: shared engine registry aliases --------------------------------

func TestManagerResolvesAllRegistryAliases(t *testing.T) {
	hub := newFakeHub(baseBinding(t))
	manager := NewManager(hub, ManagerOptions{ProgressEvery: time.Hour})
	agy := NewAgyRunner("agy")
	codex := NewCodexRunner("codex")
	dsh := NewDSHRunner("dsh")
	mcode := NewMCodeRunner("mcode")
	manager.Register(agy)
	manager.Register(codex)
	manager.Register(dsh)
	manager.Register(mcode)

	cases := []struct {
		kind string
		want Runner
	}{
		{"agy", agy}, {"antigravity", agy}, {"Antigravity", agy}, {" ANTIGRAVITY ", agy},
		{"codex", codex}, {" Codex ", codex},
		{"dsh", dsh}, {"dsf", dsh}, {"DSF", dsh}, {"deepseek", dsh}, {"deepseek-flash", dsh},
		{" DeepSeek-Flash ", dsh},
		{"mcode", mcode}, {"m4", mcode}, {"M4", mcode}, {"minimax", mcode},
		{"minimax-code", mcode}, {" MiniMax-Code ", mcode},
	}
	for _, tc := range cases {
		got, ok := manager.runner(tc.kind)
		if !ok || got != tc.want {
			t.Fatalf("manager.runner(%q) = %v ok=%v, want registered runner", tc.kind, got, ok)
		}
	}
	if got, ok := manager.runner("unknown-engine"); ok || got != nil {
		t.Fatalf("manager.runner(unknown-engine) = %v ok=%v, want no runner", got, ok)
	}
}

func TestUnsupportedEngineMessageUsesRegistryDisplayName(t *testing.T) {
	cases := []struct {
		kind string
		want string
	}{
		{"", "尚未配置执行引擎，请先为角色绑定引擎"},
		{"   ", "尚未配置执行引擎，请先为角色绑定引擎"},
		{"agy", "Antigravity 执行器尚未接入，请先检查角色引擎配置"},
		{"antigravity", "Antigravity 执行器尚未接入，请先检查角色引擎配置"},
		{"codex", "Codex 执行器尚未接入，请先检查角色引擎配置"},
		{"dsh", "DSF 执行器尚未接入，请先检查角色引擎配置"},
		{"dsf", "DSF 执行器尚未接入，请先检查角色引擎配置"},
		{"deepseek", "DSF 执行器尚未接入，请先检查角色引擎配置"},
		{"deepseek-flash", "DSF 执行器尚未接入，请先检查角色引擎配置"},
		{"mcode", "MiniMax 执行器尚未接入，请先检查角色引擎配置"},
		{"m4", "MiniMax 执行器尚未接入，请先检查角色引擎配置"},
		{"minimax", "MiniMax 执行器尚未接入，请先检查角色引擎配置"},
		{"minimax-code", "MiniMax 执行器尚未接入，请先检查角色引擎配置"},
		{"custom-engine", "custom-engine 执行器尚未接入，请先检查角色引擎配置"},
		{"  custom-engine  ", "custom-engine 执行器尚未接入，请先检查角色引擎配置"},
	}
	for _, tc := range cases {
		got := unsupportedEngineMessage(tc.kind)
		if got != tc.want {
			t.Errorf("unsupportedEngineMessage(%q) = %q, want %q", tc.kind, got, tc.want)
		}
		if strings.Contains(got, "Wave 4b-2") {
			t.Errorf("unsupportedEngineMessage(%q) still mentions the obsolete Wave 4b-2 claim: %q", tc.kind, got)
		}
	}
}
