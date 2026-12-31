package main

import (
	"context"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const lifecycleWait = 5 * time.Second

// waitRecv is a guarded channel receive. The timeout only turns a stuck test
// into a failure; ordering assertions rely on the channel itself.
func waitRecv[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(lifecycleWait):
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

func waitClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(lifecycleWait):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// requireStillOpen proves a channel has not fired yet. Callers only use it
// after a channel/mutex handshake that makes premature completion impossible.
func requireStillOpen(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
		t.Fatalf("%s happened before it was permitted", what)
	default:
	}
}

func requireNoCall[T any](t *testing.T, ch <-chan T, what string) {
	t.Helper()
	select {
	case value := <-ch:
		t.Fatalf("unexpected %s: %+v", what, value)
	default:
	}
}

func TestRoleRefreshCoalescerSerializesAndCoalescesBurst(t *testing.T) {
	var state atomic.Int64
	state.Store(1)

	var active atomic.Int32
	var maxActive atomic.Int32

	var mu sync.Mutex
	observed := make([]int64, 0, 4)
	calls := 0

	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	applied := make(chan int64, 8)

	rebuild := func() {
		current := active.Add(1)
		for {
			peak := maxActive.Load()
			if current <= peak || maxActive.CompareAndSwap(peak, current) {
				break
			}
		}
		defer active.Add(-1)

		snapshot := state.Load()
		mu.Lock()
		calls++
		call := calls
		observed = append(observed, snapshot)
		mu.Unlock()

		if call == 1 {
			close(firstStarted)
			<-releaseFirst
		}
		applied <- snapshot
	}

	coalescer := newRoleRefreshCoalescer(rebuild)
	defer coalescer.Close()

	if !coalescer.Trigger() {
		t.Fatal("first Trigger refused before Close")
	}
	waitClosed(t, firstStarted, "first rebuild to start")

	// Burst while the first rebuild is blocked. Every Trigger must return
	// immediately and coalesce into exactly one follow-up pass.
	for _, next := range []int64{2, 3, 4, 5} {
		state.Store(next)
		if !coalescer.Trigger() {
			t.Fatalf("Trigger at state %d refused before Close", next)
		}
	}

	mu.Lock()
	startedCalls := calls
	mu.Unlock()
	if startedCalls != 1 {
		t.Fatalf("rebuilds started while the first was still blocked = %d, want 1", startedCalls)
	}

	close(releaseFirst)

	if got := waitRecv(t, applied, "first rebuild apply"); got != 1 {
		t.Fatalf("first applied snapshot = %d, want 1", got)
	}
	if got := waitRecv(t, applied, "coalesced follow-up apply"); got != 5 {
		t.Fatalf("coalesced follow-up applied snapshot = %d, want latest 5", got)
	}

	// Close waits for the worker to become idle, so after it returns no extra
	// rebuild can still be pending.
	coalescer.Close()

	mu.Lock()
	totalCalls := calls
	gotObserved := append([]int64(nil), observed...)
	mu.Unlock()
	if totalCalls != 2 {
		t.Fatalf("total rebuilds = %d, want 2 (initial + one coalesced follow-up)", totalCalls)
	}
	if !reflect.DeepEqual(gotObserved, []int64{1, 5}) {
		t.Fatalf("applied snapshots in order = %v, want [1 5] (no overlap, no stale reorder)", gotObserved)
	}
	if peak := maxActive.Load(); peak != 1 {
		t.Fatalf("max concurrent rebuilds = %d, want 1", peak)
	}
	if got := len(applied); got != 0 {
		t.Fatalf("unexpected extra rebuilds after Close: %d", got)
	}
	if coalescer.Trigger() {
		t.Fatal("Trigger accepted after Close")
	}
}

func TestRoleRefreshCoalescerCloseWaitsAndRefusesNewTriggers(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})

	rebuild := func() {
		mu.Lock()
		calls++
		call := calls
		mu.Unlock()
		if call == 1 {
			close(firstStarted)
			<-releaseFirst
		}
	}
	coalescer := newRoleRefreshCoalescer(rebuild)

	if !coalescer.Trigger() {
		t.Fatal("first Trigger refused")
	}
	waitClosed(t, firstStarted, "first rebuild to start")

	// Coalesced work accepted before Close must still finish.
	if !coalescer.Trigger() {
		t.Fatal("second Trigger refused before Close")
	}

	closeDone := make(chan struct{})
	go func() {
		coalescer.Close()
		close(closeDone)
	}()

	waitClosed(t, coalescer.Closed(), "Close to start refusing triggers")
	requireStillOpen(t, closeDone, "Close returning while a rebuild was in flight")
	if coalescer.Trigger() {
		t.Fatal("Trigger accepted after Close began")
	}

	close(releaseFirst)
	waitClosed(t, closeDone, "Close after the in-flight rebuild was released")

	mu.Lock()
	total := calls
	mu.Unlock()
	if total != 2 {
		t.Fatalf("rebuilds = %d, want 2 (in-flight + coalesced follow-up drained before Close returned)", total)
	}
	if coalescer.Trigger() {
		t.Fatal("Trigger accepted after Close returned")
	}
	coalescer.Close() // idempotent
	mu.Lock()
	total = calls
	mu.Unlock()
	if total != 2 {
		t.Fatalf("rebuilds after second Close = %d, want 2", total)
	}
}

func TestRoleRefreshCoalescerRecoversRebuildPanic(t *testing.T) {
	var calls atomic.Int32
	panicStarted := make(chan struct{})
	secondRan := make(chan struct{})
	coalescer := newRoleRefreshCoalescer(func() {
		switch calls.Add(1) {
		case 1:
			close(panicStarted)
			panic("role rebuild exploded")
		case 2:
			close(secondRan)
		}
	})
	defer coalescer.Close()

	if !coalescer.Trigger() {
		t.Fatal("first Trigger refused")
	}
	waitClosed(t, panicStarted, "panicking rebuild to start")
	if !coalescer.Trigger() {
		t.Fatal("Trigger after panic refused")
	}
	// The worker must survive the panic and still run the follow-up trigger;
	// an unrecovered panic in the worker goroutine would crash the test binary.
	waitClosed(t, secondRan, "worker to survive the panic and run the follow-up")
	if got := calls.Load(); got != 2 {
		t.Fatalf("rebuild calls = %d, want 2", got)
	}
}

type drainCall struct {
	active  int
	already bool
}

// controlledDrainer mirrors adapter.Manager.RequestDrain: the first call
// records the callback and returns already=false; later calls return
// already=true without replacing the registered callback. Tests release the
// callback explicitly with release.
type controlledDrainer struct {
	mu       sync.Mutex
	active   int
	calls    int
	callback func()
	callsOut chan drainCall
}

func newControlledDrainer(active int) *controlledDrainer {
	return &controlledDrainer{active: active, callsOut: make(chan drainCall, 16)}
}

func (d *controlledDrainer) RequestDrain(onDrained func()) (int, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls++
	if d.callback != nil {
		d.callsOut <- drainCall{active: d.active, already: true}
		return d.active, true
	}
	d.callback = onDrained
	d.callsOut <- drainCall{active: d.active, already: false}
	return d.active, false
}

func (d *controlledDrainer) release() bool {
	d.mu.Lock()
	callback := d.callback
	d.mu.Unlock()
	if callback == nil {
		return false
	}
	callback()
	return true
}

func TestShutdownSignalDrainsBeforeTransportShutdown(t *testing.T) {
	drainer := newControlledDrainer(2)
	coordinator := newShutdownCoordinator(drainer, 400*time.Millisecond)
	var graceCalls atomic.Int32
	coordinator.sleep = func(time.Duration) {
		graceCalls.Add(1)
		t.Error("signal shutdown must not apply the reload response grace")
	}

	sigCtx, cancelSig := context.WithCancel(context.Background())
	defer cancelSig()
	shutdownCalls := make(chan struct{}, 4)
	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		runShutdown(sigCtx, coordinator, func(context.Context) {
			shutdownCalls <- struct{}{}
		})
	}()

	requireNoCall(t, drainer.callsOut, "drain requested before the signal")
	cancelSig()

	first := waitRecv(t, drainer.callsOut, "signal to call RequestDrain")
	if first.active != 2 || first.already {
		t.Fatalf("signal RequestDrain = %+v, want active=2 already=false", first)
	}
	requireStillOpen(t, runDone, "transport shutdown before the drain callback fired")
	if got := len(shutdownCalls); got != 0 {
		t.Fatalf("transport shutdown calls before drain callback = %d, want 0", got)
	}

	// Repeated signal and reload requests reuse the single drain in flight.
	if active, already := coordinator.RequestShutdown(); active != 2 || !already {
		t.Fatalf("repeat RequestShutdown = (%d, %v), want (2, true)", active, already)
	}
	if active, already := coordinator.RequestReload(); active != 2 || !already {
		t.Fatalf("RequestReload after signal = (%d, %v), want (2, true)", active, already)
	}
	second := waitRecv(t, drainer.callsOut, "repeat RequestShutdown drain call")
	third := waitRecv(t, drainer.callsOut, "RequestReload drain call")
	if !second.already || !third.already {
		t.Fatalf("repeat drain calls = %+v %+v, want alreadyScheduled=true", second, third)
	}
	if got := graceCalls.Load(); got != 0 {
		t.Fatalf("signal/repeat path applied reload grace %d times, want 0", got)
	}

	if !drainer.release() {
		t.Fatal("no drain callback registered")
	}
	waitClosed(t, runDone, "shutdown after drain callback")
	if got := len(shutdownCalls); got != 1 {
		t.Fatalf("transport shutdown calls = %d, want 1", got)
	}
	// A duplicate callback cannot shut transports down twice.
	if !drainer.release() {
		t.Fatal("drain callback disappeared")
	}
	if got := len(shutdownCalls); got != 1 {
		t.Fatalf("transport shutdown calls after duplicate callback = %d, want 1", got)
	}
}

func TestShutdownReloadUsesSharedDrainAndKeepsResponseGrace(t *testing.T) {
	drainer := newControlledDrainer(1)
	coordinator := newShutdownCoordinator(drainer, 400*time.Millisecond)

	var graceCalls atomic.Int32
	graceStarted := make(chan struct{}, 2)
	releaseGrace := make(chan struct{})
	coordinator.sleep = func(delay time.Duration) {
		if delay != 400*time.Millisecond {
			t.Errorf("reload grace = %v, want 400ms", delay)
		}
		graceCalls.Add(1)
		graceStarted <- struct{}{}
		<-releaseGrace
	}

	sigCtx, cancelSig := context.WithCancel(context.Background())
	defer cancelSig()
	shutdownCalls := make(chan struct{}, 4)
	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		runShutdown(sigCtx, coordinator, func(context.Context) {
			shutdownCalls <- struct{}{}
		})
	}()

	active, already := coordinator.RequestReload()
	if active != 1 || already {
		t.Fatalf("RequestReload = (%d, %v), want (1, false)", active, already)
	}
	call := waitRecv(t, drainer.callsOut, "reload to call RequestDrain")
	if call.active != 1 || call.already {
		t.Fatalf("reload RequestDrain = %+v, want active=1 already=false", call)
	}
	requireStillOpen(t, runDone, "transport shutdown while runs are still draining")

	released := make(chan struct{})
	go func() {
		drainer.release()
		close(released)
	}()
	waitClosed(t, graceStarted, "reload response grace to start")
	requireStillOpen(t, runDone, "transport shutdown during the reload response grace")
	if got := len(shutdownCalls); got != 0 {
		t.Fatalf("transport shutdown calls during grace = %d, want 0", got)
	}

	// A signal arriving during the reload grace joins the same drain: the
	// callback registered by reload is kept and the grace is not applied twice.
	cancelSig()
	signalCall := waitRecv(t, drainer.callsOut, "signal to join the reload drain")
	if signalCall.active != 1 || !signalCall.already {
		t.Fatalf("signal during reload = %+v, want active=1 already=true", signalCall)
	}
	if got := graceCalls.Load(); got != 1 {
		t.Fatalf("grace invocations = %d, want 1", got)
	}

	close(releaseGrace)
	waitClosed(t, released, "drain callback to finish grace")
	waitClosed(t, runDone, "shutdown after reload grace")
	if got := len(shutdownCalls); got != 1 {
		t.Fatalf("transport shutdown calls = %d, want 1", got)
	}
	if got := graceCalls.Load(); got != 1 {
		t.Fatalf("grace invocations after shutdown = %d, want 1", got)
	}
}
