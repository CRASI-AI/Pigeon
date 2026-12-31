package quota

import (
	"context"
	"time"

	"pigeon/internal/pollcache"
	"pigeon/internal/protocol"
)

const (
	defaultRefreshTimeout = 15 * time.Second
	defaultEntryTTL       = 60 * time.Second
	defaultRefreshEvery   = 30 * time.Second
)

// Entry binds one capability slot to one native Provider.
type Entry struct {
	Slot         string
	ProviderName string
	Provider     Provider
}

// AggregatorOptions tunes the short background refresh. Zero values select
// safe defaults; a Timeout above fifteen seconds is clamped to fifteen seconds.
type AggregatorOptions struct {
	Timeout      time.Duration
	TTL          time.Duration
	RefreshEvery time.Duration
	Now          func() time.Time
}

// Aggregator owns a mutex-protected cache. Snapshot never calls a Provider;
// only the background loop (or an explicit Refresh) does.
type Aggregator struct {
	engine *pollcache.Cache[protocol.QuotaSnapshot]
}

// NewAggregator builds the quota cache. All engine bookkeeping lives in
// pollcache; quotaRules only supplies snapshot policy.
func NewAggregator(entries []Entry, opts AggregatorOptions) *Aggregator {
	return &Aggregator{engine: pollcache.New(quotaEngineEntries(entries), pollcache.Options{
		Timeout: opts.Timeout, TTL: opts.TTL, RefreshEvery: opts.RefreshEvery, Now: opts.Now,
	}, quotaRules{})}
}

// Reconfigure atomically replaces the bound entries with a new role-derived
// set. Cached data survives only for an unchanged (slot, providerName) pair.
// New or rebound slots receive an honest seed immediately, deleted slots are
// dropped, and one refresh cycle is started in the background. Snapshot stays
// a pure, non-blocking cache read throughout.
func (a *Aggregator) Reconfigure(entries []Entry) {
	a.engine.Reconfigure(quotaEngineEntries(entries))
}

// Start launches the background refresh loop exactly once. The loop performs
// an immediate non-blocking refresh and then refreshes on the configured
// interval until ctx is cancelled.
func (a *Aggregator) Start(ctx context.Context) {
	a.engine.Start(ctx)
}

// Refresh runs one bounded refresh cycle. It is exported for tests and for
// callers that want to trigger a cycle without touching the HTTP path.
func (a *Aggregator) Refresh(ctx context.Context) {
	a.engine.Refresh(ctx)
}

// Snapshot returns a copy of the current cache in slot order. It never blocks
// on a Provider, an external command, or a network call.
func (a *Aggregator) Snapshot() []protocol.QuotaSnapshot {
	return a.engine.Snapshot()
}

// quotaEngineEntries adapts the public Entry to the shared engine entry. Only
// the in-package unconfigured placeholder reports unconfigured.
func quotaEngineEntries(entries []Entry) []pollcache.Entry[protocol.QuotaSnapshot] {
	out := make([]pollcache.Entry[protocol.QuotaSnapshot], 0, len(entries))
	for _, e := range entries {
		out = append(out, pollcache.Entry[protocol.QuotaSnapshot]{
			Slot: e.Slot, ProviderName: e.ProviderName, Provider: e.Provider,
			Unconfigured: providerUnconfigured(e.Provider),
		})
	}
	return out
}

func providerUnconfigured(p Provider) bool {
	u, ok := p.(interface{ unconfigured() bool })
	return ok && u.unconfigured()
}

// quotaRules is the quota policy half of the shared pollcache engine. Every
// seed, stale-fallback and timeout string here is part of the observable
// snapshot contract and must stay byte-identical.
type quotaRules struct{}

func (quotaRules) DefaultTimeout() time.Duration      { return defaultRefreshTimeout }
func (quotaRules) MaxTimeout() time.Duration          { return defaultRefreshTimeout }
func (quotaRules) DefaultTTL() time.Duration          { return defaultEntryTTL }
func (quotaRules) DefaultRefreshEvery() time.Duration { return defaultRefreshEvery }

// Seed is the honest, immediately readable seed for one entry; it never waits
// on a real provider.
func (quotaRules) Seed(slot, providerName string) protocol.QuotaSnapshot {
	return protocol.QuotaSnapshot{
		Slot: slot, Provider: providerName, Status: protocol.QuotaStatusUnavailable,
		Windows: []protocol.QuotaWindow{}, Source: "cache", Note: "quota cache warming up",
	}
}

// AdoptSeed normalizes the snapshot of an unconfigured placeholder.
func (quotaRules) AdoptSeed(seed protocol.QuotaSnapshot, slot, providerName string, now time.Time) protocol.QuotaSnapshot {
	if seed.Provider == "" {
		seed.Provider = providerName
	}
	if seed.Windows == nil {
		seed.Windows = []protocol.QuotaWindow{}
	}
	seed.Slot = slot
	seed.SampledAt = now.UTC().Format(time.RFC3339)
	return seed
}

func (quotaRules) PrepareFresh(snap *protocol.QuotaSnapshot, slot, providerName string, now time.Time) {
	if snap.Slot == "" {
		snap.Slot = slot
	}
	if snap.Provider == "" {
		snap.Provider = providerName
	}
	if snap.Windows == nil {
		snap.Windows = []protocol.QuotaWindow{}
	}
	if snap.Source == "" {
		snap.Source = providerName
	}
	if snap.SampledAt == "" {
		snap.SampledAt = now.UTC().Format(time.RFC3339)
	}
}

func (quotaRules) Finish(snap *protocol.QuotaSnapshot, expires string) {
	snap.ExpiresAt = expires
}

func (quotaRules) Classify(snap protocol.QuotaSnapshot) pollcache.Class {
	switch snap.Status {
	case protocol.QuotaStatusUnconfigured:
		return pollcache.ClassUnconfigured
	case protocol.QuotaStatusOK:
		return pollcache.ClassHealthy
	default:
		return pollcache.ClassUnavailable
	}
}

func (quotaRules) ShouldServeStale(prev protocol.QuotaSnapshot, hasData bool) bool {
	return hasData && len(prev.Windows) > 0
}

func (quotaRules) MakeStale(prev, fresh protocol.QuotaSnapshot) protocol.QuotaSnapshot {
	stale := prev
	stale.Status = protocol.QuotaStatusStale
	stale.Note = fresh.Note
	if stale.Note == "" {
		stale.Note = "quota refresh failed; serving cached snapshot"
	}
	stale.Provider = fresh.Provider
	stale.Source = fresh.Source
	return stale
}

func (quotaRules) MarkUnavailable(snap *protocol.QuotaSnapshot) {
	if snap.Note == "" {
		snap.Note = "quota source unavailable"
	}
}

func (quotaRules) ExpireIfDue(snap *protocol.QuotaSnapshot, now time.Time) {
	if snap.Status == protocol.QuotaStatusOK && snap.ExpiresAt != "" {
		if exp, err := time.Parse(time.RFC3339, snap.ExpiresAt); err == nil && now.After(exp) {
			snap.Status = protocol.QuotaStatusStale
			snap.Note = "quota cache entry expired; background refresh is pending"
		}
	}
}

func (quotaRules) TimeoutSnapshot(providerName string) protocol.QuotaSnapshot {
	return protocol.QuotaSnapshot{
		Provider: providerName, Status: protocol.QuotaStatusUnavailable,
		Windows: []protocol.QuotaWindow{}, Source: providerName,
		Note: "quota snapshot timed out",
	}
}

func (quotaRules) Copy(snap protocol.QuotaSnapshot) protocol.QuotaSnapshot {
	copied := snap
	copied.Windows = append([]protocol.QuotaWindow(nil), snap.Windows...)
	if copied.Windows == nil {
		copied.Windows = []protocol.QuotaWindow{}
	}
	return copied
}
