package main

import "sync"

// roleRefreshCoalescer serializes and coalesces role-derived projection
// rebuilds (quota and telemetry). Hub role mutations can arrive in bursts from
// concurrent requests, and each roles-changed hook runs in its own goroutine.
// A single worker drains the trigger state, so rebuilds never overlap and a
// slow earlier callback can never overwrite a newer role snapshot.
//
// Trigger is non-blocking and records at most one pending pass. Triggers that
// arrive while a rebuild is running coalesce into exactly one follow-up
// rebuild. That follow-up reads the latest durable role table when it starts,
// so the final applied configuration always reflects the newest mutation.
//
// Close refuses new triggers, lets work accepted before Close finish (the
// in-flight rebuild plus at most one coalesced follow-up), and returns only
// after the worker has exited. It is safe to call Close more than once.
type roleRefreshCoalescer struct {
	mu      sync.Mutex
	cond    *sync.Cond
	rebuild func()

	pending bool
	closed  bool
	closing chan struct{}
	wg      sync.WaitGroup
}

func newRoleRefreshCoalescer(rebuild func()) *roleRefreshCoalescer {
	if rebuild == nil {
		rebuild = func() {}
	}
	c := &roleRefreshCoalescer{
		rebuild: rebuild,
		closing: make(chan struct{}),
	}
	c.cond = sync.NewCond(&c.mu)
	c.wg.Add(1)
	go c.run()
	return c
}

func (c *roleRefreshCoalescer) run() {
	defer c.wg.Done()
	for {
		c.mu.Lock()
		for !c.pending && !c.closed {
			c.cond.Wait()
		}
		if !c.pending {
			// Close was called and every accepted trigger has been drained.
			c.mu.Unlock()
			return
		}
		c.pending = false
		c.mu.Unlock()
		c.rebuildSafely()
	}
}

// rebuildSafely preserves the panic isolation the Hub's roles-changed hook
// provided before rebuilds moved onto this worker. A panicking ListRoles or
// Reconfigure must not take down the daemon or stop later role changes from
// being applied.
func (c *roleRefreshCoalescer) rebuildSafely() {
	defer func() { _ = recover() }()
	c.rebuild()
}

// Trigger asks for one rebuild. It never waits for a rebuild to run. A trigger
// that arrives while a rebuild is in flight coalesces into the single pending
// follow-up pass. It returns false once Close has begun.
func (c *roleRefreshCoalescer) Trigger() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return false
	}
	c.pending = true
	c.cond.Signal()
	return true
}

// Closed is closed as soon as Close begins refusing new triggers. Shutdown
// hooks can use it to observe that the coalescer no longer accepts work.
func (c *roleRefreshCoalescer) Closed() <-chan struct{} {
	return c.closing
}

// Close refuses new triggers and waits for the worker to drain the in-flight
// rebuild and any coalesced follow-up accepted before Close. It is idempotent.
func (c *roleRefreshCoalescer) Close() {
	c.mu.Lock()
	if !c.closed {
		c.closed = true
		close(c.closing)
		c.cond.Broadcast()
	}
	c.mu.Unlock()
	c.wg.Wait()
}
