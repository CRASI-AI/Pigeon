package adapter

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"pigeon/internal/protocol"
)

// Wave 7f-1 P0-01: stop() must latch cancellation so a late startManagedCommand
// can never spawn a child after the run was already canceled. All barriers are
// channel or process-stdout based; no sleep-based synchronization is used.
func TestStartManagedCommandRefusesAfterRunControlStop(t *testing.T) {
	newMarker := func(t *testing.T) string { return filepath.Join(t.TempDir(), "marker") }
	assertNotStarted := func(t *testing.T, err error, marker string) {
		t.Helper()
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("startManagedCommand error = %v, want context.Canceled", err)
		}
		if _, statErr := os.Stat(marker); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("marker was created despite cancellation (stat err = %v)", statErr)
		}
	}
	touchCommand := func(marker string) *exec.Cmd {
		return exec.Command("sh", "-c", `touch "${1}"`, "sh", marker)
	}

	t.Run("latched stop without context cancellation", func(t *testing.T) {
		marker := newMarker(t)
		ctrl := newRunControl(nil)
		ctrl.stop()
		ctx := withRunControl(context.Background(), ctrl)
		_, err := startManagedCommand(ctx, touchCommand(marker))
		assertNotStarted(t, err, marker)
	})

	t.Run("stopped run control with context cancel", func(t *testing.T) {
		marker := newMarker(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		ctrl := newRunControl(cancel)
		ctx = withRunControl(ctx, ctrl)
		ctrl.stop()
		_, err := startManagedCommand(ctx, touchCommand(marker))
		assertNotStarted(t, err, marker)
	})

	t.Run("canceled context without run control", func(t *testing.T) {
		marker := newMarker(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := startManagedCommand(ctx, touchCommand(marker))
		assertNotStarted(t, err, marker)
	})
}

// A process registered before stop() must still be terminated. The child
// announces readiness on the managed stdout pipe so the test never races the
// spawn with cancellation.
func TestStartManagedCommandStopAfterStartTerminatesRegisteredProcess(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctrl := newRunControl(cancel)
	ctx = withRunControl(ctx, ctrl)

	proc, err := startManagedCommand(ctx, exec.Command("sh", "-c", "echo ready; exec sleep 30"))
	if err != nil {
		t.Fatalf("startManagedCommand: %v", err)
	}
	ready := make(chan error, 1)
	go func() {
		line, readErr := bufio.NewReader(proc.stdout).ReadString('\n')
		if readErr == nil && strings.TrimSpace(line) != "ready" {
			readErr = fmt.Errorf("unexpected readiness line %q", line)
		}
		ready <- readErr
	}()
	select {
	case readErr := <-ready:
		if readErr != nil {
			proc.Terminate()
			t.Fatalf("waiting for child readiness: %v", readErr)
		}
	case <-time.After(3 * time.Second):
		proc.Terminate()
		t.Fatal("child did not announce readiness")
	}

	ctrl.stop()
	waited := make(chan error, 1)
	go func() { waited <- proc.Wait() }()
	select {
	case <-waited:
	case <-time.After(3 * time.Second):
		_ = syscall.Kill(-proc.pid, syscall.SIGKILL)
		t.Fatal("stop did not terminate the registered child")
	}
	waitForAdapter(t, 2*time.Second, "registered child exit", func() bool {
		return errors.Is(syscall.Kill(proc.pid, 0), syscall.ESRCH)
	})
}

// Manager-level: a runner waiting on its canceled context must be unable to
// spawn a managed command after stop, and the marker must never appear.
func TestManagerCanceledRunCannotSpawnManagedCommand(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "marker")
	hub := newFakeHub(baseBinding(t))
	manager := NewManager(hub, ManagerOptions{ProgressEvery: time.Hour})
	started := make(chan struct{})
	result := make(chan error, 1)
	manager.Register(&funcRunner{kind: "engine-a", run: func(ctx context.Context, _ DispatchSpec, _ EventSink) (RunOutcome, error) {
		close(started)
		<-ctx.Done()
		_, err := startManagedCommand(ctx, exec.Command("sh", "-c", `touch "${1}"`, "sh", marker))
		result <- err
		return RunOutcome{}, err
	}})
	job := baseJob("readonly")
	manager.HandleDispatch(job)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("runner did not start")
	}
	manager.CancelAll()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("startManagedCommand error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("canceled runner did not attempt startManagedCommand")
	}
	if _, statErr := os.Stat(marker); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("marker was created after cancellation (stat err = %v)", statErr)
	}
	waitForAdapter(t, 2*time.Second, "canceled run cleanup", func() bool {
		return !manager.HasActiveDispatch(job.MissionID, job.Slot)
	})
}

type epochStartedRun struct {
	runID string
	ctx   context.Context
}

type spawnAttempt struct {
	runID string
	err   error
}

// Attach must register the epoch-aware stop hook. A stop for maxEpoch cancels
// epoch 0 and every epoch <= maxEpoch, leaves newer epochs running, and a
// maxEpoch < 0 fail-closed stop cancels everything. Canceled runners must not
// be able to spawn a child after the latch is set.
func TestManagerStopHookCancelsOnlyStoppedEpochsAndBlocksSpawn(t *testing.T) {
	markerDir := t.TempDir()
	hub := newFakeHub(baseBinding(t))
	manager := NewManager(hub, ManagerOptions{ProgressEvery: time.Hour})
	if !manager.Attach() {
		t.Fatal("Attach should register hooks into the fake Hub")
	}
	if hub.stopHook == nil {
		t.Fatal("Attach did not register the stop hook")
	}
	started := make(chan epochStartedRun, 4)
	attempts := make(chan spawnAttempt, 4)
	markerFor := func(runID string) string { return filepath.Join(markerDir, "marker-"+runID) }
	manager.Register(&funcRunner{kind: "engine-a", run: func(ctx context.Context, spec DispatchSpec, _ EventSink) (RunOutcome, error) {
		started <- epochStartedRun{runID: spec.RunID, ctx: ctx}
		<-ctx.Done()
		_, err := startManagedCommand(ctx, exec.Command("sh", "-c", `touch "${1}"`, "sh", markerFor(spec.RunID)))
		attempts <- spawnAttempt{runID: spec.RunID, err: err}
		return RunOutcome{}, err
	}})

	epochs := map[string]int64{"run_0": 0, "run_2": 2, "run_3": 3, "run_4": 4}
	order := []string{"run_0", "run_2", "run_3", "run_4"}
	contexts := make(map[string]context.Context, len(order))
	for _, runID := range order {
		job := baseJob("readonly")
		job.Slot = "slot-" + runID
		job.RunID = runID
		job.OperationID = "op-" + runID
		job.Epoch = epochs[runID]
		manager.HandleDispatch(job)
	}
	for range order {
		select {
		case run := <-started:
			contexts[run.runID] = run.ctx
		case <-time.After(3 * time.Second):
			t.Fatal("runner did not start")
		}
	}

	// Stop the generation up to epoch 3: epoch 0 (legacy/unstarted marker),
	// epoch 2 and epoch 3 are old; epoch 4 is the new generation.
	hub.stopHook(3)
	for _, runID := range []string{"run_0", "run_2", "run_3"} {
		if contexts[runID].Err() == nil {
			t.Errorf("%s context was not canceled by stop(maxEpoch=3)", runID)
		}
	}
	if err := contexts["run_4"].Err(); err != nil {
		t.Fatalf("new epoch run_4 was canceled by stop(maxEpoch=3): %v", err)
	}
	for range []string{"run_0", "run_2", "run_3"} {
		select {
		case attempt := <-attempts:
			if !errors.Is(attempt.err, context.Canceled) {
				t.Errorf("%s startManagedCommand error = %v, want context.Canceled", attempt.runID, attempt.err)
			}
			if _, statErr := os.Stat(markerFor(attempt.runID)); !errors.Is(statErr, os.ErrNotExist) {
				t.Errorf("%s marker was created after cancellation (stat err = %v)", attempt.runID, statErr)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("canceled runner did not attempt startManagedCommand")
		}
	}
	select {
	case attempt := <-attempts:
		t.Fatalf("new epoch run %s was canceled before its epoch was stopped: %v", attempt.runID, attempt.err)
	default:
	}

	// Fail-closed stop with maxEpoch < 0 cancels the new generation too.
	hub.stopHook(-1)
	if contexts["run_4"].Err() == nil {
		t.Fatal("run_4 context was not canceled by fail-closed stop(-1)")
	}
	select {
	case attempt := <-attempts:
		if attempt.runID != "run_4" || !errors.Is(attempt.err, context.Canceled) {
			t.Fatalf("run_4 attempt = %+v, want context.Canceled", attempt)
		}
		if _, statErr := os.Stat(markerFor("run_4")); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("run_4 marker was created after cancellation (stat err = %v)", statErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("run_4 did not attempt startManagedCommand after stop(-1)")
	}

	waitForAdapter(t, 3*time.Second, "epoch runs cleanup", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return len(hub.finished) == len(order)
	})
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if len(hub.done) != 0 {
		t.Fatalf("canceled epoch runs committed final answers: %+v", hub.done)
	}
	if len(hub.failed) != len(order) {
		t.Fatalf("canceled epoch failure reports = %+v, want %d CANCELLED reports", hub.failed, len(order))
	}
	for _, report := range hub.failed {
		if report.Code != "CANCELLED" {
			t.Errorf("failure report = %+v, want CANCELLED", report)
		}
	}
}

// handle.epoch starts from job.Epoch before BeginExecution, then follows the
// durable ExecutionSession.Epoch returned by the Hub.
func TestManagerHandleEpochStartsFromDispatchAndFollowsExecutionSession(t *testing.T) {
	t.Run("dispatch epoch covers the window before BeginExecution", func(t *testing.T) {
		hub := &gatedBeginHub{
			fakeHub:      newFakeHub(baseBinding(t)),
			beginEntered: make(chan struct{}),
			beginGate:    make(chan struct{}),
		}
		manager := NewManager(hub, ManagerOptions{ProgressEvery: time.Hour})
		started := make(chan context.Context, 1)
		manager.Register(&funcRunner{kind: "engine-a", run: func(ctx context.Context, _ DispatchSpec, _ EventSink) (RunOutcome, error) {
			started <- ctx
			<-ctx.Done()
			return RunOutcome{}, ctx.Err()
		}})
		job := baseJob("readonly")
		job.Epoch = 9
		manager.HandleDispatch(job)
		select {
		case <-hub.beginEntered:
		case <-time.After(3 * time.Second):
			t.Fatal("BeginExecution did not start")
		}
		// The execution has not reached BeginExecution's return yet; the
		// handle must already carry job.Epoch=9, so stop(8) cannot cancel it.
		manager.CancelStoppedEpochs(8)
		close(hub.beginGate)
		var runCtx context.Context
		select {
		case runCtx = <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("runner did not start")
		}
		if err := runCtx.Err(); err != nil {
			t.Fatalf("run was canceled by stop(8) while its dispatch epoch was 9: %v", err)
		}
		manager.CancelStoppedEpochs(9)
		if runCtx.Err() == nil {
			t.Fatal("run was not canceled by stop(9)")
		}
		waitForAdapter(t, 3*time.Second, "dispatch epoch run cleanup", func() bool {
			hub.mu.Lock()
			defer hub.mu.Unlock()
			return len(hub.finished) == 1
		})
	})

	t.Run("execution session epoch overrides dispatch epoch", func(t *testing.T) {
		hub := newFakeHub(baseBinding(t))
		hub.sessionEpochSet = true
		hub.sessionEpoch = 7
		manager := NewManager(hub, ManagerOptions{ProgressEvery: time.Hour})
		started := make(chan context.Context, 1)
		manager.Register(&funcRunner{kind: "engine-a", run: func(ctx context.Context, _ DispatchSpec, _ EventSink) (RunOutcome, error) {
			started <- ctx
			<-ctx.Done()
			return RunOutcome{}, ctx.Err()
		}})
		job := baseJob("readonly")
		job.Epoch = 3
		manager.HandleDispatch(job)
		var runCtx context.Context
		select {
		case runCtx = <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("runner did not start")
		}
		manager.CancelStoppedEpochs(3)
		if err := runCtx.Err(); err != nil {
			t.Fatalf("run was canceled by stale dispatch epoch 3 although session epoch is 7: %v", err)
		}
		manager.CancelStoppedEpochs(6)
		if err := runCtx.Err(); err != nil {
			t.Fatalf("run was canceled by stop(6) although session epoch is 7: %v", err)
		}
		manager.CancelStoppedEpochs(7)
		if runCtx.Err() == nil {
			t.Fatal("run was not canceled by stop(7) after session epoch update")
		}
		waitForAdapter(t, 3*time.Second, "session epoch run cleanup", func() bool {
			hub.mu.Lock()
			defer hub.mu.Unlock()
			return len(hub.finished) == 1
		})
	})
}

// gatedBeginHub blocks BeginExecution after the dispatch placeholder has
// already been registered, so tests can observe the pre-BeginExecution epoch.
type gatedBeginHub struct {
	*fakeHub
	beginEntered chan struct{}
	beginGate    chan struct{}
	beginOnce    sync.Once
}

func (h *gatedBeginHub) BeginExecution(ctx context.Context, job protocol.DispatchJob) (protocol.ExecutionSession, error) {
	h.beginOnce.Do(func() { close(h.beginEntered) })
	<-h.beginGate
	return h.fakeHub.BeginExecution(ctx, job)
}
