package telemetry

import (
	"context"
	"time"

	"pigeon/internal/pollcache"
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

// Aggregator owns a mutex-protected cache. Snapshot never calls a Provider:
// only the background loop (or an explicit Refresh) reads the disk or starts
// a child process.
type Aggregator struct {
	engine *pollcache.Cache[protocol.SessionTelemetry]
}

// NewAggregator builds the telemetry cache. All engine bookkeeping lives in
// pollcache; telemetryRules only supplies snapshot policy.
func NewAggregator(entries []Entry, opts AggregatorOptions) *Aggregator {
	return &Aggregator{engine: pollcache.New(telemetryEngineEntries(entries), pollcache.Options{
		Timeout: opts.Timeout, TTL: opts.TTL, RefreshEvery: opts.RefreshEvery, Now: opts.Now,
	}, telemetryRules{})}
}

// Reconfigure atomically replaces the bound entries with a new role-derived
// set. Cached data survives only for an unchanged (slot, providerName) pair.
// New or rebound slots receive an honest seed immediately, deleted slots are
// dropped, and one refresh cycle starts in the background. Snapshot stays a
// pure, non-blocking cache read throughout.
func (a *Aggregator) Reconfigure(entries []Entry) {
	a.engine.Reconfigure(telemetryEngineEntries(entries))
}

// Start launches the background refresh loop exactly once. It performs an
// immediate non-blocking refresh and then refreshes on the configured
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
func (a *Aggregator) Snapshot() []protocol.SessionTelemetry {
	return a.engine.Snapshot()
}

// telemetryEngineEntries adapts the public Entry to the shared engine entry.
// Only the in-package unconfigured placeholder reports unconfigured.
func telemetryEngineEntries(entries []Entry) []pollcache.Entry[protocol.SessionTelemetry] {
	out := make([]pollcache.Entry[protocol.SessionTelemetry], 0, len(entries))
	for _, e := range entries {
		out = append(out, pollcache.Entry[protocol.SessionTelemetry]{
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

// telemetryRules is the telemetry policy half of the shared pollcache engine.
// Every seed, health, stale-fallback and timeout string here is part of the
// observable snapshot contract and must stay byte-identical.
type telemetryRules struct{}

func (telemetryRules) DefaultTimeout() time.Duration      { return defaultRefreshTimeout }
func (telemetryRules) MaxTimeout() time.Duration          { return maxRefreshTimeout }
func (telemetryRules) DefaultTTL() time.Duration          { return defaultEntryTTL }
func (telemetryRules) DefaultRefreshEvery() time.Duration { return defaultRefreshEvery }

// Seed is the honest, immediately readable seed for one entry; it never waits
// on a real provider.
func (telemetryRules) Seed(slot, providerName string) protocol.SessionTelemetry {
	return protocol.SessionTelemetry{
		Slot: slot, Provider: providerName,
		Status:     protocol.TelemetryStatusUnavailable,
		HealthTier: protocol.HealthTierUnknown,
		Source:     "cache", Note: "telemetry cache warming up",
	}
}

// AdoptSeed normalizes the snapshot of an unconfigured placeholder.
func (telemetryRules) AdoptSeed(seed protocol.SessionTelemetry, slot, providerName string, now time.Time) protocol.SessionTelemetry {
	if seed.Provider == "" {
		seed.Provider = providerName
	}
	seed.Slot = slot
	if seed.SampledAt == "" {
		seed.SampledAt = now.UTC().Format(time.RFC3339)
	}
	applyHealth(&seed)
	return seed
}

func (telemetryRules) PrepareFresh(snap *protocol.SessionTelemetry, slot, providerName string, now time.Time) {
	if snap.Slot == "" {
		snap.Slot = slot
	}
	if snap.Provider == "" {
		snap.Provider = providerName
	}
	if snap.Source == "" {
		snap.Source = providerName
	}
	if snap.SampledAt == "" {
		snap.SampledAt = now.UTC().Format(time.RFC3339)
	}
}

func (telemetryRules) Finish(snap *protocol.SessionTelemetry, expires string) {
	snap.ExpiresAt = expires
	applyHealth(snap)
}

func (telemetryRules) Classify(snap protocol.SessionTelemetry) pollcache.Class {
	switch snap.Status {
	case protocol.TelemetryStatusUnconfigured:
		return pollcache.ClassUnconfigured
	case protocol.TelemetryStatusOK, protocol.TelemetryStatusStale:
		return pollcache.ClassHealthy
	default:
		return pollcache.ClassUnavailable
	}
}

func (telemetryRules) ShouldServeStale(prev protocol.SessionTelemetry, hasData bool) bool {
	return hasData
}

func (telemetryRules) MakeStale(prev, fresh protocol.SessionTelemetry) protocol.SessionTelemetry {
	stale := prev
	stale.Status = protocol.TelemetryStatusStale
	stale.Note = fresh.Note
	if stale.Note == "" {
		stale.Note = "telemetry refresh failed; serving cached snapshot"
	}
	stale.Provider = fresh.Provider
	stale.Source = fresh.Source
	return stale
}

func (telemetryRules) MarkUnavailable(snap *protocol.SessionTelemetry) {
	if snap.Note == "" {
		snap.Note = "telemetry source unavailable"
	}
}

func (telemetryRules) ExpireIfDue(snap *protocol.SessionTelemetry, now time.Time) {
	if snap.Status == protocol.TelemetryStatusOK && snap.ExpiresAt != "" {
		if exp, err := time.Parse(time.RFC3339, snap.ExpiresAt); err == nil && now.After(exp) {
			snap.Status = protocol.TelemetryStatusStale
			snap.Note = "telemetry cache entry expired; background refresh is pending"
			applyHealth(snap)
		}
	}
}

func (telemetryRules) TimeoutSnapshot(providerName string) protocol.SessionTelemetry {
	return protocol.SessionTelemetry{
		Provider: providerName, Status: protocol.TelemetryStatusUnavailable,
		HealthTier: protocol.HealthTierUnknown, Source: providerName,
		Note: "telemetry snapshot timed out",
	}
}

func (telemetryRules) Copy(snap protocol.SessionTelemetry) protocol.SessionTelemetry {
	copied := snap
	if copied.ContextUsedPercent != nil {
		value := *copied.ContextUsedPercent
		copied.ContextUsedPercent = &value
	}
	return copied
}
