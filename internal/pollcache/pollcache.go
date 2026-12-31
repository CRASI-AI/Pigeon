// Package pollcache is the shared background-refresh cache engine behind
// Pigeon's read-only quota and telemetry aggregators. It owns the slot
// bookkeeping, bounded refresh cycle, generation invalidation and stale
// fallback; domain packages supply only snapshot policy through Rules.
//
// Snapshot never calls a Provider: only the background loop or an explicit
// Refresh does. The package is a stdlib-only leaf so it cannot reach protocol
// types, storage, transport or the engine registry.
package pollcache

import (
	"context"
	"sync"
	"time"
)

// Provider is the single-method source contract. Snapshot may block and must
// honour the context deadline; the cache calls it only from refresh paths.
type Provider[T any] interface {
	Snapshot(ctx context.Context) T
}

// Entry binds one capability slot to one Provider. Unconfigured marks the
// immediate in-package placeholder whose Snapshot is safe to consult while
// seeding; real providers are never called synchronously here.
type Entry[T any] struct {
	Slot         string
	ProviderName string
	Provider     Provider[T]
	Unconfigured bool
}

// Options tunes the background refresh. Zero values select the Rules' safe
// defaults; a Timeout above the Rules maximum is clamped to that maximum.
type Options struct {
	Timeout      time.Duration
	TTL          time.Duration
	RefreshEvery time.Duration
	Now          func() time.Time
}

// Class tells the engine how one freshly sampled snapshot should be cached.
type Class int

const (
	// ClassUnavailable means the sample failed; stale data may still be served.
	ClassUnavailable Class = iota
	// ClassUnconfigured means the provider is an honest unconfigured placeholder.
	ClassUnconfigured
	// ClassHealthy means the sample is usable data.
	ClassHealthy
)

// Rules holds the domain-specific snapshot semantics shared by the quota and
// telemetry aggregators. Every method must be pure: the engine may call it
// while holding its cache lock.
type Rules[T any] interface {
	DefaultTimeout() time.Duration
	MaxTimeout() time.Duration
	DefaultTTL() time.Duration
	DefaultRefreshEvery() time.Duration
	Seed(slot, providerName string) T
	AdoptSeed(seed T, slot, providerName string, now time.Time) T
	PrepareFresh(snap *T, slot, providerName string, now time.Time)
	Finish(snap *T, expires string)
	Classify(snap T) Class
	ShouldServeStale(prev T, hasData bool) bool
	MakeStale(prev, fresh T) T
	MarkUnavailable(snap *T)
	ExpireIfDue(snap *T, now time.Time)
	TimeoutSnapshot(providerName string) T
	Copy(snap T) T
}

// Config reports the effective cache configuration after defaults and clamps.
type Config struct {
	Timeout      time.Duration
	TTL          time.Duration
	RefreshEvery time.Duration
	Now          func() time.Time
}

type boundEntry[T any] struct {
	slot         string
	providerName string
	provider     Provider[T]
	unconfigured bool
	timeout      time.Duration
	ttl          time.Duration
	generation   uint64
}

type cacheEntry[T any] struct {
	snap    T
	hasData bool
}

// Cache owns a mutex-protected cache. Snapshot never calls a Provider; only
// the background loop (or an explicit Refresh) does.
type Cache[T any] struct {
	rules        Rules[T]
	entries      []boundEntry[T]
	timeout      time.Duration
	maxTimeout   time.Duration
	ttl          time.Duration
	refreshEvery time.Duration
	now          func() time.Time

	mu      sync.RWMutex
	cache   map[string]cacheEntry[T]
	started sync.Once
	// generation invalidates refresh results from a superseded entry set.
	generation uint64
	baseCtx    context.Context
}

// New builds a cache with an immediately readable seed per entry. Only an
// entry marked Unconfigured is consulted synchronously for its seed.
func New[T any](entries []Entry[T], opts Options, rules Rules[T]) *Cache[T] {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = rules.DefaultTimeout()
	}
	if timeout > rules.MaxTimeout() {
		timeout = rules.MaxTimeout()
	}
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = rules.DefaultTTL()
	}
	refreshEvery := opts.RefreshEvery
	if refreshEvery <= 0 {
		refreshEvery = rules.DefaultRefreshEvery()
	}
	if refreshEvery > ttl {
		refreshEvery = ttl
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	c := &Cache[T]{
		rules:   rules,
		timeout: timeout, maxTimeout: rules.MaxTimeout(), ttl: ttl, refreshEvery: refreshEvery, now: now,
		cache: make(map[string]cacheEntry[T], len(entries)),
	}
	for _, e := range entries {
		be := c.bind(e, 0)
		c.entries = append(c.entries, be)
		c.cache[be.slot] = c.initialCacheEntry(be, c.now())
	}
	return c
}

func (c *Cache[T]) bind(e Entry[T], generation uint64) boundEntry[T] {
	name := e.ProviderName
	if name == "" {
		name = "provider"
	}
	return boundEntry[T]{
		slot: e.Slot, providerName: name, provider: e.Provider,
		unconfigured: e.Unconfigured,
		timeout:      c.timeout, ttl: c.ttl, generation: generation,
	}
}

// initialCacheEntry is the honest, immediately readable seed for one entry.
// It never waits on a real provider: only an entry marked Unconfigured, whose
// Snapshot is immediate by contract, is consulted.
func (c *Cache[T]) initialCacheEntry(e boundEntry[T], now time.Time) cacheEntry[T] {
	seed := c.rules.Seed(e.slot, e.providerName)
	if e.unconfigured {
		seed = e.provider.Snapshot(context.Background())
		seed = c.rules.AdoptSeed(seed, e.slot, e.providerName, now)
	}
	return cacheEntry[T]{snap: seed}
}

// Reconfigure atomically replaces the bound entries with a new role-derived
// set. Cached data survives only for an unchanged (slot, providerName) pair.
// New or rebound slots receive an honest seed immediately, deleted slots are
// dropped, and one refresh cycle is started in the background. Snapshot stays
// a pure, non-blocking cache read throughout.
func (c *Cache[T]) Reconfigure(entries []Entry[T]) {
	c.mu.Lock()
	c.generation++
	generation := c.generation
	old := make(map[string]boundEntry[T], len(c.entries))
	for _, e := range c.entries {
		old[e.slot] = e
	}
	now := c.now()
	nextEntries := make([]boundEntry[T], 0, len(entries))
	nextCache := make(map[string]cacheEntry[T], len(entries))
	for _, e := range entries {
		be := c.bind(e, generation)
		nextEntries = append(nextEntries, be)
		if prior, ok := old[e.Slot]; ok && prior.providerName == be.providerName {
			if cached, ok := c.cache[e.Slot]; ok {
				nextCache[e.Slot] = cached
				continue
			}
		}
		nextCache[e.Slot] = c.initialCacheEntry(be, now)
	}
	c.entries = nextEntries
	c.cache = nextCache
	base := c.baseCtx
	c.mu.Unlock()
	if base == nil {
		base = context.Background()
	}
	go c.refreshAll(base)
}

// Start launches the background refresh loop exactly once. The loop performs
// an immediate non-blocking refresh and then refreshes on the configured
// interval until ctx is cancelled.
func (c *Cache[T]) Start(ctx context.Context) {
	c.started.Do(func() {
		c.mu.Lock()
		c.baseCtx = ctx
		c.mu.Unlock()
		go func() {
			c.refreshAll(ctx)
			ticker := time.NewTicker(c.refreshEvery)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					c.refreshAll(ctx)
				}
			}
		}()
	})
}

// Refresh runs one bounded refresh cycle. It is exported for tests and for
// callers that want to trigger a cycle without waiting for the background loop.
func (c *Cache[T]) Refresh(ctx context.Context) {
	c.refreshAll(ctx)
}

func (c *Cache[T]) refreshAll(ctx context.Context) {
	c.mu.RLock()
	entries := append([]boundEntry[T](nil), c.entries...)
	c.mu.RUnlock()
	var wg sync.WaitGroup
	for i := range entries {
		e := entries[i]
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.refreshOne(ctx, e)
		}()
	}
	wg.Wait()
}

func (c *Cache[T]) refreshOne(ctx context.Context, e boundEntry[T]) {
	timeout := e.timeout
	if timeout <= 0 {
		timeout = c.rules.DefaultTimeout()
	}
	if timeout > c.maxTimeout {
		timeout = c.maxTimeout
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	result := make(chan T, 1)
	go func() {
		result <- e.provider.Snapshot(cctx)
	}()
	now := c.now()
	var fresh T
	select {
	case fresh = <-result:
	case <-cctx.Done():
		fresh = c.rules.TimeoutSnapshot(e.providerName)
	}
	c.apply(e, fresh, now)
}

func (c *Cache[T]) apply(e boundEntry[T], fresh T, now time.Time) {
	c.rules.PrepareFresh(&fresh, e.slot, e.providerName, now)
	expires := now.Add(e.ttl).UTC().Format(time.RFC3339)

	c.mu.Lock()
	defer c.mu.Unlock()
	if e.generation != c.generation {
		return
	}
	current := false
	for _, candidate := range c.entries {
		if candidate.slot == e.slot && candidate.providerName == e.providerName {
			current = true
			break
		}
	}
	if !current {
		return
	}
	prev := c.cache[e.slot]
	switch c.rules.Classify(fresh) {
	case ClassUnconfigured:
		c.rules.Finish(&fresh, expires)
		c.cache[e.slot] = cacheEntry[T]{snap: fresh, hasData: false}
	case ClassHealthy:
		c.rules.Finish(&fresh, expires)
		c.cache[e.slot] = cacheEntry[T]{snap: fresh, hasData: true}
	default:
		if c.rules.ShouldServeStale(prev.snap, prev.hasData) {
			stale := c.rules.MakeStale(prev.snap, fresh)
			c.rules.Finish(&stale, expires)
			c.cache[e.slot] = cacheEntry[T]{snap: stale, hasData: true}
			return
		}
		c.rules.MarkUnavailable(&fresh)
		c.rules.Finish(&fresh, expires)
		c.cache[e.slot] = cacheEntry[T]{snap: fresh, hasData: false}
	}
}

// Snapshot returns a copy of the current cache in slot order. It never blocks
// on a Provider, an external command, or a network call.
func (c *Cache[T]) Snapshot() []T {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]T, 0, len(c.entries))
	now := c.now()
	for _, e := range c.entries {
		ce, ok := c.cache[e.slot]
		if !ok {
			out = append(out, c.rules.Seed(e.slot, e.providerName))
			continue
		}
		s := c.rules.Copy(ce.snap)
		c.rules.ExpireIfDue(&s, now)
		out = append(out, s)
	}
	return out
}

// Entries returns a copy of the currently bound entries in slot order, with
// provider names normalized exactly as the engine stores them.
func (c *Cache[T]) Entries() []Entry[T] {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]Entry[T], 0, len(c.entries))
	for _, e := range c.entries {
		out = append(out, Entry[T]{
			Slot: e.slot, ProviderName: e.providerName, Provider: e.provider,
			Unconfigured: e.unconfigured,
		})
	}
	return out
}

// Config returns the effective timeout, TTL, refresh cadence and clock.
func (c *Cache[T]) Config() Config {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return Config{Timeout: c.timeout, TTL: c.ttl, RefreshEvery: c.refreshEvery, Now: c.now}
}
