package pollcache

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	statusOK           = "ok"
	statusUnconfigured = "unconfigured"
	statusUnavailable  = "unavailable"
	statusStale        = "stale"
)

type testSnap struct {
	Slot, Provider, Status, Note, SampledAt, ExpiresAt string
	Value                                              int
	Tags                                               []string
}

type testRules struct {
	defaultTimeout      time.Duration
	maxTimeout          time.Duration
	defaultTTL          time.Duration
	defaultRefreshEvery time.Duration
}

func newTestRules() testRules {
	return testRules{
		defaultTimeout: 10 * time.Second, maxTimeout: 15 * time.Second,
		defaultTTL: 60 * time.Second, defaultRefreshEvery: 30 * time.Second,
	}
}

func (r testRules) DefaultTimeout() time.Duration      { return r.defaultTimeout }
func (r testRules) MaxTimeout() time.Duration          { return r.maxTimeout }
func (r testRules) DefaultTTL() time.Duration          { return r.defaultTTL }
func (r testRules) DefaultRefreshEvery() time.Duration { return r.defaultRefreshEvery }

func (r testRules) Seed(slot, providerName string) testSnap {
	return testSnap{
		Slot: slot, Provider: providerName, Status: statusUnavailable,
		Note: "warming up", Tags: []string{},
	}
}

func (r testRules) AdoptSeed(seed testSnap, slot, providerName string, now time.Time) testSnap {
	if seed.Provider == "" {
		seed.Provider = providerName
	}
	seed.Slot = slot
	if seed.SampledAt == "" {
		seed.SampledAt = now.UTC().Format(time.RFC3339)
	}
	return seed
}

func (r testRules) PrepareFresh(snap *testSnap, slot, providerName string, now time.Time) {
	if snap.Slot == "" {
		snap.Slot = slot
	}
	if snap.Provider == "" {
		snap.Provider = providerName
	}
	if snap.SampledAt == "" {
		snap.SampledAt = now.UTC().Format(time.RFC3339)
	}
}

func (r testRules) Finish(snap *testSnap, expires string) {
	snap.ExpiresAt = expires
}

func (r testRules) Classify(snap testSnap) Class {
	switch snap.Status {
	case statusUnconfigured:
		return ClassUnconfigured
	case statusOK:
		return ClassHealthy
	default:
		return ClassUnavailable
	}
}

func (r testRules) ShouldServeStale(prev testSnap, hasData bool) bool {
	return hasData
}

func (r testRules) MakeStale(prev, fresh testSnap) testSnap {
	stale := prev
	stale.Status = statusStale
	stale.Note = fresh.Note
	if stale.Note == "" {
		stale.Note = "refresh failed; serving cached snapshot"
	}
	stale.Provider = fresh.Provider
	return stale
}

func (r testRules) MarkUnavailable(snap *testSnap) {
	if snap.Note == "" {
		snap.Note = "source unavailable"
	}
}

func (r testRules) ExpireIfDue(snap *testSnap, now time.Time) {
	if snap.Status == statusOK && snap.ExpiresAt != "" {
		if exp, err := time.Parse(time.RFC3339, snap.ExpiresAt); err == nil && now.After(exp) {
			snap.Status = statusStale
			snap.Note = "cache entry expired"
		}
	}
}

func (r testRules) TimeoutSnapshot(providerName string) testSnap {
	return testSnap{Provider: providerName, Status: statusUnavailable, Note: "snapshot timed out"}
}

func (r testRules) Copy(snap testSnap) testSnap {
	copied := snap
	copied.Tags = append([]string(nil), snap.Tags...)
	if copied.Tags == nil {
		copied.Tags = []string{}
	}
	return copied
}

type funcProvider struct {
	calls atomic.Int64
	fn    func(context.Context) testSnap
}

func (p *funcProvider) Snapshot(ctx context.Context) testSnap {
	p.calls.Add(1)
	return p.fn(ctx)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestConfigNormalizesDefaultsAndClamps(t *testing.T) {
	rules := newTestRules()
	p := &funcProvider{fn: func(context.Context) testSnap { return testSnap{} }}
	c := New([]Entry[testSnap]{{Slot: "s", Provider: p}}, Options{}, rules)
	cfg := c.Config()
	if cfg.Timeout != 10*time.Second || cfg.TTL != 60*time.Second ||
		cfg.RefreshEvery != 30*time.Second || cfg.Now == nil {
		t.Fatalf("default config = %+v, want 10s/60s/30s and a clock", cfg)
	}
	entries := c.Entries()
	if len(entries) != 1 || entries[0].Slot != "s" || entries[0].ProviderName != "provider" ||
		entries[0].Provider != p || entries[0].Unconfigured {
		t.Fatalf("entries = %+v, want one normalized provider entry", entries)
	}

	capped := New([]Entry[testSnap]{{Slot: "s", Provider: p}}, Options{
		Timeout: time.Minute, TTL: 5 * time.Second, RefreshEvery: 30 * time.Second,
	}, rules)
	if got := capped.Config(); got.Timeout != 15*time.Second || got.TTL != 5*time.Second || got.RefreshEvery != 5*time.Second {
		t.Fatalf("clamped config = %+v, want 15s/5s/5s", got)
	}
}

func TestSnapshotServesSeedWithoutCallingProvider(t *testing.T) {
	p := &funcProvider{fn: func(context.Context) testSnap {
		return testSnap{Status: statusOK, Value: 9}
	}}
	c := New([]Entry[testSnap]{{Slot: "ready", ProviderName: "r", Provider: p}}, Options{}, newTestRules())
	if got := p.calls.Load(); got != 0 {
		t.Fatalf("New called a real provider %d times", got)
	}
	snaps := c.Snapshot()
	if len(snaps) != 1 || snaps[0].Status != statusUnavailable || snaps[0].Note != "warming up" ||
		snaps[0].Slot != "ready" || snaps[0].Provider != "r" {
		t.Fatalf("warming snapshot = %+v, want the honest seed", snaps)
	}
	if got := p.calls.Load(); got != 0 {
		t.Fatalf("Snapshot called a provider %d times", got)
	}
}

func TestUnconfiguredPlaceholderSeedsSynchronously(t *testing.T) {
	p := &funcProvider{fn: func(context.Context) testSnap {
		return testSnap{Status: statusUnconfigured, Note: "not configured"}
	}}
	c := New([]Entry[testSnap]{{Slot: "empty", Provider: p, Unconfigured: true}}, Options{}, newTestRules())
	if got := p.calls.Load(); got != 1 {
		t.Fatalf("unconfigured seed calls = %d, want exactly 1", got)
	}
	got := c.Snapshot()[0]
	if got.Status != statusUnconfigured || got.Note != "not configured" ||
		got.Slot != "empty" || got.Provider != "provider" || got.SampledAt == "" {
		t.Fatalf("unconfigured seed = %+v, want adopted placeholder", got)
	}
}

func TestRefreshHealthyStaleExpiryAndCopyIsolation(t *testing.T) {
	rules := newTestRules()
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	var clockMu sync.Mutex
	now := base
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	var fail atomic.Bool
	var failNote atomic.Value
	failNote.Store("")
	p := &funcProvider{fn: func(context.Context) testSnap {
		if fail.Load() {
			return testSnap{Status: statusUnavailable, Note: failNote.Load().(string)}
		}
		return testSnap{Status: statusOK, Value: 42, Tags: []string{"a"}}
	}}
	c := New([]Entry[testSnap]{{Slot: "s", ProviderName: "p", Provider: p}}, Options{Now: clock}, rules)
	c.Refresh(context.Background())
	if got := p.calls.Load(); got != 1 {
		t.Fatalf("refresh calls = %d, want 1", got)
	}
	got := c.Snapshot()[0]
	if got.Status != statusOK || got.Value != 42 ||
		got.SampledAt != base.UTC().Format(time.RFC3339) ||
		got.ExpiresAt != base.Add(60*time.Second).UTC().Format(time.RFC3339) {
		t.Fatalf("healthy snapshot = %+v", got)
	}

	mutated := c.Snapshot()
	mutated[0].Value = 99
	mutated[0].Tags[0] = "mutated"
	again := c.Snapshot()[0]
	if again.Value != 42 || again.Tags[0] != "a" {
		t.Fatalf("Snapshot leaked cache state: %+v", again)
	}

	fail.Store(true)
	c.Refresh(context.Background())
	stale := c.Snapshot()[0]
	if stale.Status != statusStale || stale.Value != 42 ||
		stale.Note != "refresh failed; serving cached snapshot" {
		t.Fatalf("stale snapshot = %+v", stale)
	}

	failNote.Store("provider down")
	c.Refresh(context.Background())
	if staleNote := c.Snapshot()[0].Note; staleNote != "provider down" {
		t.Fatalf("stale note = %q, want provider note", staleNote)
	}

	failNote.Store("")
	fail.Store(false)
	c.Refresh(context.Background())
	if ok := c.Snapshot()[0]; ok.Status != statusOK || ok.ExpiresAt != base.Add(60*time.Second).UTC().Format(time.RFC3339) {
		t.Fatalf("healthy refresh after failure = %+v", ok)
	}
	advance(61 * time.Second)
	expired := c.Snapshot()[0]
	if expired.Status != statusStale || expired.Note != "cache entry expired" || expired.Value != 42 {
		t.Fatalf("expired snapshot = %+v", expired)
	}
}

func TestRefreshTimesOutAndUsesTimeoutSnapshot(t *testing.T) {
	rules := testRules{
		defaultTimeout: 30 * time.Millisecond, maxTimeout: 40 * time.Millisecond,
		defaultTTL: time.Minute, defaultRefreshEvery: 30 * time.Second,
	}
	p := &funcProvider{fn: func(ctx context.Context) testSnap {
		<-ctx.Done()
		return testSnap{Status: statusOK, Value: 1}
	}}
	c := New([]Entry[testSnap]{{Slot: "slow", ProviderName: "slow", Provider: p}}, Options{}, rules)
	start := time.Now()
	c.Refresh(context.Background())
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("refresh was not bounded: %v", elapsed)
	}
	got := c.Snapshot()[0]
	if got.Status != statusUnavailable || got.Note != "snapshot timed out" || got.Provider != "slow" {
		t.Fatalf("timeout snapshot = %+v", got)
	}
	capped := New([]Entry[testSnap]{{Slot: "slow", ProviderName: "slow", Provider: p}}, Options{Timeout: time.Hour}, rules)
	if got := capped.Config().Timeout; got != 40*time.Millisecond {
		t.Fatalf("timeout cap = %v, want 40ms", got)
	}
}

func TestReconfigurePreservesMatchingSlotsAndDropsOthers(t *testing.T) {
	rules := newTestRules()
	release := make(chan struct{})
	p1 := &funcProvider{fn: func(context.Context) testSnap { return testSnap{Status: statusOK, Value: 1} }}
	c := New([]Entry[testSnap]{
		{Slot: "keep", ProviderName: "one", Provider: p1},
		{Slot: "drop", ProviderName: "one", Provider: p1},
	}, Options{}, rules)
	c.Refresh(context.Background())

	p2 := &funcProvider{fn: func(ctx context.Context) testSnap {
		<-release
		return testSnap{Status: statusOK, Value: 2}
	}}
	c.Reconfigure([]Entry[testSnap]{
		{Slot: "keep", ProviderName: "one", Provider: p2},
		{Slot: "fresh", ProviderName: "two", Provider: p2},
	})
	snaps := c.Snapshot()
	if len(snaps) != 2 {
		t.Fatalf("reconfigured snapshot len = %d, want 2 (dropped slot removed)", len(snaps))
	}
	if snaps[0].Slot != "keep" || snaps[0].Status != statusOK || snaps[0].Value != 1 {
		t.Fatalf("unchanged slot did not keep cached data: %+v", snaps[0])
	}
	if snaps[1].Slot != "fresh" || snaps[1].Status != statusUnavailable ||
		snaps[1].Note != "warming up" || snaps[1].Provider != "two" {
		t.Fatalf("new slot did not receive an immediate seed: %+v", snaps[1])
	}
	close(release)
	waitFor(t, "reconfigured refresh", func() bool {
		got := c.Snapshot()
		return len(got) == 2 && got[0].Value == 2 && got[1].Status == statusOK
	})
	entries := c.Entries()
	if len(entries) != 2 || entries[0].ProviderName != "one" || entries[1].ProviderName != "two" {
		t.Fatalf("entries after reconfigure = %+v", entries)
	}

	// Changing the provider name for the same slot must not preserve the cache.
	renamedRelease := make(chan struct{})
	p3 := &funcProvider{fn: func(ctx context.Context) testSnap {
		<-renamedRelease
		return testSnap{Status: statusOK, Value: 3}
	}}
	c.Reconfigure([]Entry[testSnap]{{Slot: "keep", ProviderName: "renamed", Provider: p3}})
	rebound := c.Snapshot()
	if len(rebound) != 1 || rebound[0].Slot != "keep" || rebound[0].Status != statusUnavailable ||
		rebound[0].Note != "warming up" || rebound[0].Provider != "renamed" {
		t.Fatalf("rebound provider name kept stale cache: %+v", rebound)
	}
	close(renamedRelease)
	waitFor(t, "renamed provider refresh", func() bool {
		got := c.Snapshot()
		return len(got) == 1 && got[0].Value == 3
	})
}

func TestReconfigureInvalidatesInFlightRefresh(t *testing.T) {
	started := make(chan struct{})
	releaseOld := make(chan struct{})
	oldProvider := &funcProvider{fn: func(ctx context.Context) testSnap {
		close(started)
		<-releaseOld
		return testSnap{Status: statusOK, Value: 1, Provider: "stale-old"}
	}}
	newProvider := &funcProvider{fn: func(context.Context) testSnap {
		return testSnap{Status: statusOK, Value: 2}
	}}
	c := New([]Entry[testSnap]{{Slot: "s", ProviderName: "old", Provider: oldProvider}}, Options{}, newTestRules())
	refreshDone := make(chan struct{})
	go func() {
		defer close(refreshDone)
		c.Refresh(context.Background())
	}()
	<-started
	c.Reconfigure([]Entry[testSnap]{{Slot: "s", ProviderName: "new", Provider: newProvider}})
	waitFor(t, "new provider refresh", func() bool {
		got := c.Snapshot()
		return len(got) == 1 && got[0].Value == 2
	})
	close(releaseOld)
	<-refreshDone
	got := c.Snapshot()[0]
	if got.Value != 2 || got.Provider != "new" || got.Status != statusOK {
		t.Fatalf("superseded refresh overwrote the cache: %+v", got)
	}
}

func TestStartRefreshesImmediatelyExactlyOnce(t *testing.T) {
	rules := testRules{
		defaultTimeout: time.Second, maxTimeout: time.Second,
		defaultTTL: time.Hour, defaultRefreshEvery: time.Hour,
	}
	p := &funcProvider{fn: func(context.Context) testSnap {
		return testSnap{Status: statusOK, Value: 7}
	}}
	c := New([]Entry[testSnap]{{Slot: "s", ProviderName: "p", Provider: p}}, Options{}, rules)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.Start(ctx)
	waitFor(t, "immediate refresh", func() bool { return p.calls.Load() == 1 })
	c.Start(ctx)
	time.Sleep(30 * time.Millisecond)
	if got := p.calls.Load(); got != 1 {
		t.Fatalf("Start refreshed %d times, want exactly one immediate refresh", got)
	}
	got := c.Snapshot()[0]
	if got.Status != statusOK || got.Value != 7 {
		t.Fatalf("started snapshot = %+v", got)
	}
}
