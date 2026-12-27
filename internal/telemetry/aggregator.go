package telemetry

import (
	"context"
	"sync"
	"time"

	"pigeon/internal/protocol"
)

const (
	defaultRefreshTimeout = 10 * time.Second
	maxRefreshTimeout     = 15 * time.Second
	defaultEntryTTL       = 60 * time.Second
	defaultRefreshEvery   = 30 * time.Second
)

// Entry binds one capability slot to one local telemetry Provider.
type Entry struct {
	Slot         string
	ProviderName string
	Provider     Provider
}

// AggregatorOptions tunes the background refresh. Zero values select safe
// defaults; a Timeout above fifteen seconds is clamped to fifteen seconds.
type AggregatorOptions struct {
	Timeout      time.Duration
	TTL          time.Duration
	RefreshEvery time.Duration
	Now          func() time.Time
}

type aggregatorEntry struct {
	slot         string
	providerName string
	provider     Provider
	timeout      time.Duration
	ttl          time.Duration
	generation   uint64
}

type cacheEntry struct {
	snap    protocol.SessionTelemetry
	hasData bool
}

// Aggregator owns a mutex-protected cache. Snapshot never calls a Provider:
// only the background loop (or an explicit Refresh) reads the disk or starts
// a child process.
type Aggregator struct {
	entries      []aggregatorEntry
	timeout      time.Duration
	ttl          time.Duration
	refreshEvery time.Duration
	now          func() time.Time

	mu         sync.RWMutex
	cache      map[string]cacheEntry
	started    sync.Once
	generation uint64
	baseCtx    context.Context
}

func NewAggregator(entries []Entry, opts AggregatorOptions) *Aggregator {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultRefreshTimeout
	}
	if timeout > maxRefreshTimeout {
		timeout = maxRefreshTimeout
	}
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = defaultEntryTTL
	}
	refreshEvery := opts.RefreshEvery
	if refreshEvery <= 0 {
		refreshEvery = defaultRefreshEvery
	}
	if refreshEvery > ttl {
		refreshEvery = ttl
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	a := &Aggregator{
		timeout: timeout, ttl: ttl, refreshEvery: refreshEvery, now: now,
		cache: make(map[string]cacheEntry, len(entries)),
	}
	for _, e := range entries {
		name := e.ProviderName
		if name == "" {
			name = "provider"
		}
		ae := aggregatorEntry{slot: e.Slot, providerName: name, provider: e.Provider, timeout: timeout, ttl: ttl}
		a.entries = append(a.entries, ae)
		a.cache[ae.slot] = initialCacheEntry(ae, now())
	}
	return a
}

// initialCacheEntry gives an immediately readable, honest seed. Only the
// in-package unconfigured placeholder, whose Snapshot is immediate by
// contract, may be consulted here.
func initialCacheEntry(ae aggregatorEntry, now time.Time) cacheEntry {
	seed := protocol.SessionTelemetry{
		Slot: ae.slot, Provider: ae.providerName,
		Status:     protocol.TelemetryStatusUnavailable,
		HealthTier: protocol.HealthTierUnknown,
		Source:     "cache", Note: "telemetry cache warming up",
	}
	if u, ok := ae.provider.(interface{ unconfigured() bool }); ok && u.unconfigured() {
		seed = ae.provider.Snapshot(context.Background())
		if seed.Provider == "" {
			seed.Provider = ae.providerName
		}
		seed.Slot = ae.slot
		if seed.SampledAt == "" {
			seed.SampledAt = now.UTC().Format(time.RFC3339)
		}
		applyHealth(&seed)
	}
	return cacheEntry{snap: seed}
}

// Reconfigure atomically replaces the bound entries with a new role-derived
// set. Cached data survives only for an unchanged (slot, providerName) pair.
// New or rebound slots receive an honest seed immediately, deleted slots are
// dropped, and one refresh cycle starts in the background. Snapshot stays a
// pure, non-blocking cache read throughout.
func (a *Aggregator) Reconfigure(entries []Entry) {
	a.mu.Lock()
	a.generation++
	generation := a.generation
	old := make(map[string]aggregatorEntry, len(a.entries))
	for _, e := range a.entries {
		old[e.slot] = e
	}
	now := a.now()
	nextEntries := make([]aggregatorEntry, 0, len(entries))
	nextCache := make(map[string]cacheEntry, len(entries))
	for _, e := range entries {
		name := e.ProviderName
		if name == "" {
			name = "provider"
		}
		ae := aggregatorEntry{
			slot: e.Slot, providerName: name, provider: e.Provider,
			timeout: a.timeout, ttl: a.ttl, generation: generation,
		}
		nextEntries = append(nextEntries, ae)
		if prior, ok := old[e.Slot]; ok && prior.providerName == name {
			if cached, ok := a.cache[e.Slot]; ok {
				nextCache[e.Slot] = cached
				continue
			}
		}
		nextCache[e.Slot] = initialCacheEntry(ae, now)
	}
	a.entries = nextEntries
	a.cache = nextCache
	base := a.baseCtx
	a.mu.Unlock()
	if base == nil {
		base = context.Background()
	}
	go a.refreshAll(base)
}

// Start launches the background refresh loop exactly once. It performs an
// immediate non-blocking refresh and then refreshes on the configured
// interval until ctx is cancelled.
func (a *Aggregator) Start(ctx context.Context) {
	a.started.Do(func() {
		a.mu.Lock()
		a.baseCtx = ctx
		a.mu.Unlock()
		go func() {
			a.refreshAll(ctx)
			ticker := time.NewTicker(a.refreshEvery)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					a.refreshAll(ctx)
				}
			}
		}()
	})
}

// Refresh runs one bounded refresh cycle. It is exported for tests and for
// callers that want to trigger a cycle without touching the HTTP path.
func (a *Aggregator) Refresh(ctx context.Context) {
	a.refreshAll(ctx)
}

func (a *Aggregator) refreshAll(ctx context.Context) {
	a.mu.RLock()
	entries := append([]aggregatorEntry(nil), a.entries...)
	a.mu.RUnlock()
	var wg sync.WaitGroup
	for i := range entries {
		e := entries[i]
		wg.Add(1)
		go func() {
			defer wg.Done()
			a.refreshOne(ctx, e)
		}()
	}
	wg.Wait()
}

func (a *Aggregator) refreshOne(ctx context.Context, e aggregatorEntry) {
	timeout := e.timeout
	if timeout <= 0 {
		timeout = defaultRefreshTimeout
	}
	if timeout > maxRefreshTimeout {
		timeout = maxRefreshTimeout
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	result := make(chan protocol.SessionTelemetry, 1)
	go func() {
		result <- e.provider.Snapshot(cctx)
	}()
	now := a.now()
	var fresh protocol.SessionTelemetry
	select {
	case fresh = <-result:
	case <-cctx.Done():
		fresh = protocol.SessionTelemetry{
			Provider: e.providerName, Status: protocol.TelemetryStatusUnavailable,
			HealthTier: protocol.HealthTierUnknown, Source: e.providerName,
			Note: "telemetry snapshot timed out",
		}
	}
	a.apply(e, fresh, now)
}

func (a *Aggregator) apply(e aggregatorEntry, fresh protocol.SessionTelemetry, now time.Time) {
	if fresh.Slot == "" {
		fresh.Slot = e.slot
	}
	if fresh.Provider == "" {
		fresh.Provider = e.providerName
	}
	if fresh.Source == "" {
		fresh.Source = e.providerName
	}
	if fresh.SampledAt == "" {
		fresh.SampledAt = now.UTC().Format(time.RFC3339)
	}
	expires := now.Add(e.ttl).UTC().Format(time.RFC3339)

	a.mu.Lock()
	defer a.mu.Unlock()
	if e.generation != a.generation {
		return
	}
	current := false
	for _, candidate := range a.entries {
		if candidate.slot == e.slot && candidate.providerName == e.providerName {
			current = true
			break
		}
	}
	if !current {
		return
	}
	prev := a.cache[e.slot]
	switch fresh.Status {
	case protocol.TelemetryStatusUnconfigured:
		fresh.ExpiresAt = expires
		applyHealth(&fresh)
		a.cache[e.slot] = cacheEntry{snap: fresh, hasData: false}
	case protocol.TelemetryStatusOK, protocol.TelemetryStatusStale:
		fresh.ExpiresAt = expires
		applyHealth(&fresh)
		a.cache[e.slot] = cacheEntry{snap: fresh, hasData: true}
	default:
		if prev.hasData {
			stale := prev.snap
			stale.Status = protocol.TelemetryStatusStale
			stale.Note = fresh.Note
			if stale.Note == "" {
				stale.Note = "telemetry refresh failed; serving cached snapshot"
			}
			stale.Provider = fresh.Provider
			stale.Source = fresh.Source
			stale.ExpiresAt = expires
			applyHealth(&stale)
			a.cache[e.slot] = cacheEntry{snap: stale, hasData: true}
			return
		}
		if fresh.Note == "" {
			fresh.Note = "telemetry source unavailable"
		}
		fresh.ExpiresAt = expires
		applyHealth(&fresh)
		a.cache[e.slot] = cacheEntry{snap: fresh, hasData: false}
	}
}

// Snapshot returns a copy of the current cache in slot order. It never blocks
// on a Provider, an external command, or a network call.
func (a *Aggregator) Snapshot() []protocol.SessionTelemetry {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]protocol.SessionTelemetry, 0, len(a.entries))
	now := a.now()
	for _, e := range a.entries {
		ce, ok := a.cache[e.slot]
		if !ok {
			out = append(out, protocol.SessionTelemetry{
				Slot: e.slot, Provider: e.providerName,
				Status:     protocol.TelemetryStatusUnavailable,
				HealthTier: protocol.HealthTierUnknown,
				Source:     "cache", Note: "telemetry cache warming up",
			})
			continue
		}
		s := ce.snap
		if s.ContextUsedPercent != nil {
			value := *s.ContextUsedPercent
			s.ContextUsedPercent = &value
		}
		if s.Status == protocol.TelemetryStatusOK && s.ExpiresAt != "" {
			if exp, err := time.Parse(time.RFC3339, s.ExpiresAt); err == nil && now.After(exp) {
				s.Status = protocol.TelemetryStatusStale
				s.Note = "telemetry cache entry expired; background refresh is pending"
				applyHealth(&s)
			}
		}
		out = append(out, s)
	}
	return out
}
