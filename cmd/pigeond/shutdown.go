package main

import (
	"context"
	"sync"
	"time"
)

const shutdownTimeout = 25 * time.Second

// drainRequester is implemented by *adapter.Manager. RequestDrain stops new
// dispatches, reports the in-flight run count, and invokes onDrained once every
// in-flight execution has finished. Repeated calls are idempotent and return
// alreadyScheduled=true without replacing the first callback.
type drainRequester interface {
	RequestDrain(onDrained func()) (activeRuns int, alreadyScheduled bool)
}

// shutdownCoordinator unifies the two graceful-exit entry points:
//   - admin reload: request the shared drain and keep a short response grace
//     before transports close so the admin response reaches the client;
//   - SIGINT/SIGTERM (and an early UDS Serve return): request the same drain
//     with no added delay.
//
// Both paths funnel through the single idempotent RequestDrain on the runner
// manager. done closes exactly once, only after the registered drain callback
// has completed, and is the sole release for transport shutdown.
type shutdownCoordinator struct {
	drainer     drainRequester
	reloadGrace time.Duration
	// sleep is time.Sleep in production. Tests replace it to observe the
	// reload grace without sleeping.
	sleep func(time.Duration)

	once sync.Once
	done chan struct{}
}

func newShutdownCoordinator(drainer drainRequester, reloadGrace time.Duration) *shutdownCoordinator {
	return &shutdownCoordinator{
		drainer:     drainer,
		reloadGrace: reloadGrace,
		sleep:       time.Sleep,
		done:        make(chan struct{}),
	}
}

// RequestReload is the admin reload path: drain in-flight runs, then hold the
// reload response grace before releasing transport shutdown.
func (c *shutdownCoordinator) RequestReload() (activeRuns int, alreadyScheduled bool) {
	return c.requestDrain(true)
}

// RequestShutdown is the signal path (and early Serve return): drain in-flight
// runs and release transport shutdown immediately once the drain completes.
func (c *shutdownCoordinator) RequestShutdown() (activeRuns int, alreadyScheduled bool) {
	return c.requestDrain(false)
}

func (c *shutdownCoordinator) requestDrain(withGrace bool) (int, bool) {
	activeRuns, alreadyScheduled := c.drainer.RequestDrain(func() {
		if withGrace && c.reloadGrace > 0 {
			c.sleep(c.reloadGrace)
		}
		c.once.Do(func() { close(c.done) })
	})
	return activeRuns, alreadyScheduled
}

// Done is closed after the one registered drain callback has finished.
func (c *shutdownCoordinator) Done() <-chan struct{} { return c.done }

// awaitShutdownDrain blocks until the manager's drain callback fires. A
// signal (or cancelled signal context) requests the same drain first. When a
// reload already scheduled the drain, RequestShutdown is a no-op through
// RequestDrain and the existing callback releases shutdown.
func awaitShutdownDrain(sigCtx context.Context, coordinator *shutdownCoordinator) {
	select {
	case <-sigCtx.Done():
		coordinator.RequestShutdown()
	case <-coordinator.Done():
	}
	<-coordinator.Done()
}

// runShutdown performs the graceful transport shutdown. Transports are only
// closed after the shared drain callback has fired.
func runShutdown(sigCtx context.Context, coordinator *shutdownCoordinator, shutdownTransports func(context.Context)) {
	awaitShutdownDrain(sigCtx, coordinator)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	shutdownTransports(shutdownCtx)
}
