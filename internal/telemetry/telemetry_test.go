package telemetry

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"pigeon/internal/protocol"
)

func floatPtr(v float64) *float64 { return &v }

func TestEvaluateTelemetryHealthTiers(t *testing.T) {
	cases := []struct {
		name       string
		status     string
		compaction int
		percent    *float64
		tier       string
	}{
		{"unavailable", protocol.TelemetryStatusUnavailable, 5, floatPtr(99), protocol.HealthTierUnknown},
		{"unconfigured", protocol.TelemetryStatusUnconfigured, 0, nil, protocol.HealthTierUnknown},
		{"healthy", protocol.TelemetryStatusOK, 0, nil, protocol.HealthTierHealthy},
		{"stale healthy", protocol.TelemetryStatusStale, 0, floatPtr(59.9), protocol.HealthTierHealthy},
		{"one compaction", protocol.TelemetryStatusOK, 1, nil, protocol.HealthTierAttention},
		{"sixty percent", protocol.TelemetryStatusOK, 0, floatPtr(60), protocol.HealthTierAttention},
		{"two compactions", protocol.TelemetryStatusOK, 2, nil, protocol.HealthTierRecommended},
		{"eighty percent", protocol.TelemetryStatusStale, 0, floatPtr(80), protocol.HealthTierRecommended},
	}
	for _, tc := range cases {
		tier, reason := protocol.EvaluateTelemetryHealth(tc.status, tc.compaction, tc.percent)
		if tier != tc.tier {
			t.Errorf("%s: tier=%q want %q", tc.name, tier, tc.tier)
		}
		if tc.tier == protocol.HealthTierUnknown {
			if reason != "" {
				t.Errorf("%s: unknown tier must have empty reason, got %q", tc.name, reason)
			}
		} else if reason == "" {
			t.Errorf("%s: tier %q has an empty reason", tc.name, tc.tier)
		}
	}
}

type scriptedTelemetryProvider struct {
	calls atomic.Int32
	block atomic.Bool
	snap  atomic.Value
}

func newScriptedTelemetryProvider(s protocol.SessionTelemetry) *scriptedTelemetryProvider {
	p := &scriptedTelemetryProvider{}
	p.snap.Store(s)
	return p
}

func (p *scriptedTelemetryProvider) Snapshot(ctx context.Context) protocol.SessionTelemetry {
	p.calls.Add(1)
	if p.block.Load() {
		<-ctx.Done()
		return protocol.SessionTelemetry{Status: protocol.TelemetryStatusUnavailable, Note: "blocked"}
	}
	return p.snap.Load().(protocol.SessionTelemetry)
}

func telemetryBySlot(list []protocol.SessionTelemetry, slot string) (protocol.SessionTelemetry, bool) {
	for _, item := range list {
		if item.Slot == slot {
			return item, true
		}
	}
	return protocol.SessionTelemetry{}, false
}

func waitForTelemetry(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestAggregatorDefaultsTimeoutAndSnapshotsDoNotBlock(t *testing.T) {
	if defaultRefreshEvery != 30*time.Second || defaultEntryTTL != 60*time.Second {
		t.Fatalf("refresh cadence = %v TTL = %v, want 30s and 60s", defaultRefreshEvery, defaultEntryTTL)
	}
	if defaultRefreshTimeout != 10*time.Second || maxRefreshTimeout != 15*time.Second {
		t.Fatalf("timeout default/max = %v/%v, want 10s/15s", defaultRefreshTimeout, maxRefreshTimeout)
	}
	p := newScriptedTelemetryProvider(protocol.SessionTelemetry{Status: protocol.TelemetryStatusOK})
	agg := NewAggregator([]Entry{{Slot: "executor", ProviderName: "dsf", Provider: p}}, AggregatorOptions{})
	engineConfig := agg.engine.Config()
	engineEntries := agg.engine.Entries()
	if engineConfig.Timeout != 10*time.Second || len(engineEntries) != 1 || engineEntries[0].ProviderName != "dsf" {
		t.Fatalf("aggregator timeout = %v, entries = %+v; want 10s and one dsf entry", engineConfig.Timeout, engineEntries)
	}
	capped := NewAggregator([]Entry{{Slot: "executor", ProviderName: "dsf", Provider: p}}, AggregatorOptions{Timeout: time.Minute})
	if got := capped.engine.Config().Timeout; got != 15*time.Second {
		t.Fatalf("timeout above the cap = %v, want 15s", got)
	}

	start := time.Now()
	before := agg.Snapshot()
	if time.Since(start) > 30*time.Millisecond {
		t.Fatal("warming Snapshot blocked")
	}
	if len(before) != 1 || before[0].Status != protocol.TelemetryStatusUnavailable ||
		before[0].HealthTier != protocol.HealthTierUnknown || before[0].Slot != "executor" {
		t.Fatalf("warming snapshot = %+v", before)
	}
}

func TestAggregatorTimesOutAndServesStaleWithoutLosingData(t *testing.T) {
	p := newScriptedTelemetryProvider(protocol.SessionTelemetry{
		Status: protocol.TelemetryStatusOK, InputTokens: 1234, OutputTokens: 56,
		ContextUsedTokens: 24, ContextWindow: 100, ContextUsedPercent: floatPtr(24),
		CompactionCount: 1, ActiveSessionsScanned: 1, Source: "fixture",
	})
	agg := NewAggregator([]Entry{{Slot: "executor", ProviderName: "dsh", Provider: p}}, AggregatorOptions{
		Timeout: 40 * time.Millisecond, TTL: time.Minute, RefreshEvery: time.Hour,
	})
	agg.Refresh(context.Background())
	good := agg.Snapshot()
	if len(good) != 1 || good[0].Status != protocol.TelemetryStatusOK || good[0].InputTokens != 1234 ||
		good[0].HealthTier != protocol.HealthTierAttention {
		t.Fatalf("good snapshot = %+v", good)
	}
	if good[0].SampledAt == "" || good[0].ExpiresAt == "" {
		t.Fatalf("good snapshot is missing sampled/expiry timestamps: %+v", good[0])
	}

	p.block.Store(true)
	start := time.Now()
	agg.Refresh(context.Background())
	if elapsed := time.Since(start); elapsed < 30*time.Millisecond || elapsed > 2*time.Second {
		t.Fatalf("refresh timeout took %v", elapsed)
	}
	stale := agg.Snapshot()
	if len(stale) != 1 || stale[0].Status != protocol.TelemetryStatusStale || stale[0].InputTokens != 1234 ||
		stale[0].CompactionCount != 1 || stale[0].ContextUsedPercent == nil ||
		*stale[0].ContextUsedPercent != 24 {
		t.Fatalf("stale snapshot lost data or status: %+v", stale)
	}
	if stale[0].Note == "" {
		t.Fatal("stale snapshot should explain the degraded refresh")
	}
	if stale[0].HealthTier != protocol.HealthTierAttention {
		t.Fatalf("stale health tier = %q", stale[0].HealthTier)
	}

	// Snapshot must never call the provider.
	calls := p.calls.Load()
	for i := 0; i < 5; i++ {
		_ = agg.Snapshot()
	}
	if p.calls.Load() != calls {
		t.Fatal("Snapshot invoked a Provider")
	}
}

func TestAggregatorExpiresOKEntriesToStale(t *testing.T) {
	now := time.Date(2026, 12, 27, 8, 0, 0, 0, time.UTC)
	p := newScriptedTelemetryProvider(protocol.SessionTelemetry{
		Status: protocol.TelemetryStatusOK, InputTokens: 7, Source: "fixture",
	})
	agg := NewAggregator([]Entry{{Slot: "reviewer", ProviderName: "codex", Provider: p}}, AggregatorOptions{
		Timeout: time.Second, TTL: time.Minute, RefreshEvery: time.Hour,
		Now: func() time.Time { return now },
	})
	agg.Refresh(context.Background())
	if got := agg.Snapshot(); len(got) != 1 || got[0].Status != protocol.TelemetryStatusOK {
		t.Fatalf("initial snapshot = %+v", got)
	}
	now = now.Add(2 * time.Minute)
	got := agg.Snapshot()
	if len(got) != 1 || got[0].Status != protocol.TelemetryStatusStale || got[0].InputTokens != 7 {
		t.Fatalf("expired snapshot = %+v", got)
	}
	if got[0].HealthTier == protocol.HealthTierUnknown {
		t.Fatalf("stale entry should remain classifiable: %+v", got[0])
	}
}

func TestAggregatorEmptyProviderIsUnconfiguredAndImmediate(t *testing.T) {
	agg := NewAggregator([]Entry{
		{Slot: "executor", ProviderName: "dsf", Provider: EmptyProvider{ProviderName: "dsf"}},
		{Slot: "mapper", ProviderName: "m4", Provider: EmptyProvider{ProviderName: "m4"}},
	}, AggregatorOptions{})
	start := time.Now()
	got := agg.Snapshot()
	if time.Since(start) > 30*time.Millisecond {
		t.Fatal("unconfigured snapshot blocked")
	}
	if len(got) != 2 {
		t.Fatalf("snapshot len = %d", len(got))
	}
	for _, item := range got {
		if item.Status != protocol.TelemetryStatusUnconfigured || item.HealthTier != protocol.HealthTierUnknown ||
			item.ContextUsedPercent != nil || item.CompactionCount != 0 {
			t.Fatalf("unconfigured snapshot = %+v", item)
		}
	}
	agg.Refresh(context.Background())
	for _, item := range agg.Snapshot() {
		if item.Status != protocol.TelemetryStatusUnconfigured {
			t.Fatalf("refresh changed unconfigured status: %+v", item)
		}
	}
}

func TestAggregatorReconfigurePreservesCacheRebindsAndDeletes(t *testing.T) {
	alpha := newScriptedTelemetryProvider(protocol.SessionTelemetry{
		Status: protocol.TelemetryStatusOK, InputTokens: 55, Source: "fixture",
	})
	old := newScriptedTelemetryProvider(protocol.SessionTelemetry{Status: protocol.TelemetryStatusOK, InputTokens: 12})
	gone := newScriptedTelemetryProvider(protocol.SessionTelemetry{Status: protocol.TelemetryStatusOK, InputTokens: 11})
	agg := NewAggregator([]Entry{
		{Slot: "alpha", ProviderName: "provider-a", Provider: alpha},
		{Slot: "old", ProviderName: "provider-x", Provider: old},
		{Slot: "gone", ProviderName: "provider-x", Provider: gone},
	}, AggregatorOptions{Timeout: 200 * time.Millisecond, TTL: time.Minute, RefreshEvery: time.Hour})
	agg.Refresh(context.Background())
	before := agg.Snapshot()
	beforeAlpha, ok := telemetryBySlot(before, "alpha")
	if !ok || beforeAlpha.Status != protocol.TelemetryStatusOK || beforeAlpha.InputTokens != 55 {
		t.Fatalf("initial alpha snapshot = %+v", beforeAlpha)
	}

	alpha.block.Store(true)
	blocked := newScriptedTelemetryProvider(protocol.SessionTelemetry{Status: protocol.TelemetryStatusOK})
	blocked.block.Store(true)
	blockedNew := newScriptedTelemetryProvider(protocol.SessionTelemetry{Status: protocol.TelemetryStatusOK})
	blockedNew.block.Store(true)
	agg.Reconfigure([]Entry{
		{Slot: "alpha", ProviderName: "provider-a", Provider: alpha},
		{Slot: "old", ProviderName: "provider-b", Provider: blocked},
		{Slot: "beta", ProviderName: "provider-c", Provider: blockedNew},
	})
	start := time.Now()
	after := agg.Snapshot()
	if time.Since(start) > 100*time.Millisecond {
		t.Fatal("Snapshot after Reconfigure blocked")
	}
	if len(after) != 3 {
		t.Fatalf("reconfigured snapshot = %+v", after)
	}
	if _, found := telemetryBySlot(after, "gone"); found {
		t.Fatalf("removed slot is still present: %+v", after)
	}
	afterAlpha, _ := telemetryBySlot(after, "alpha")
	if afterAlpha.Status != protocol.TelemetryStatusOK || afterAlpha.InputTokens != 55 ||
		afterAlpha.SampledAt != beforeAlpha.SampledAt {
		t.Fatalf("unchanged cache was replaced: %+v", afterAlpha)
	}
	afterOld, _ := telemetryBySlot(after, "old")
	if afterOld.Status != protocol.TelemetryStatusUnavailable || afterOld.Provider != "provider-b" {
		t.Fatalf("changed providerName did not get honest seed: %+v", afterOld)
	}
	afterBeta, _ := telemetryBySlot(after, "beta")
	if afterBeta.Provider != "provider-c" || afterBeta.HealthTier != protocol.HealthTierUnknown {
		t.Fatalf("new slot did not get honest seed: %+v", afterBeta)
	}
	waitForTelemetry(t, 2*time.Second, "reconfigure background refresh", func() bool {
		return blocked.calls.Load() >= 1 && blockedNew.calls.Load() >= 1
	})
}

func writeFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(content); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestAgyProviderParsesCheckpointTokensAndHalfLine(t *testing.T) {
	root := t.TempDir()
	uuid := "11111111-2222-3333-4444-555555555555"
	path := filepath.Join(root, uuid, ".system_generated", "logs", "transcript.jsonl")
	writeFixture(t, path, strings.Join([]string{
		`{"type":"USER_INPUT","created_at":"2026-12-26T10:00:00Z","content":"synthetic"}`,
		`{"type":"PLANNER_RESPONSE","created_at":"2026-12-26T10:00:01Z","input_tokens":100,"output_tokens":20,"cache_read_tokens":30,"future_field":{"x":1}}`,
		`{"type":"CHECKPOINT","created_at":"2026-12-26T10:05:00Z","input_tokens":50,"output_tokens":5,"cache_read_tokens":10}`,
		`{"type":"PLANNER_RESPONSE","created_at":"2026-12-26T10:06:00Z","usage":{"input_tokens":7,"output_tokens":3,"cacheReadTokens":2}}`,
		`{"type":"PLANNER_RESPONSE","input_tokens":99,`,
	}, "\n")+"\n")

	snap := NewAgyProvider(AgyOptions{Dir: root}).Snapshot(context.Background())
	if snap.Status != protocol.TelemetryStatusOK || snap.Provider != "agy" {
		t.Fatalf("agy snapshot = %+v", snap)
	}
	if snap.CompactionCount != 1 || snap.LastCompactedAt != "2026-12-26T10:05:00Z" {
		t.Fatalf("compaction fields = %+v", snap)
	}
	if snap.InputTokens != 157 || snap.OutputTokens != 28 || snap.CacheReadTokens != 42 || snap.TotalTokens != 227 {
		t.Fatalf("token totals = in %d out %d cache %d total %d",
			snap.InputTokens, snap.OutputTokens, snap.CacheReadTokens, snap.TotalTokens)
	}
	if snap.ContextUsedTokens != 9 || snap.ContextWindow != 0 || snap.ContextUsedPercent != nil {
		t.Fatalf("agy must not fabricate a context window: %+v", snap)
	}
	if snap.HealthTier != protocol.HealthTierAttention || snap.HealthReason == "" {
		t.Fatalf("health = %q %q", snap.HealthTier, snap.HealthReason)
	}
	if snap.ActiveSessionsScanned != 1 || snap.NativeRef != uuid[:8] {
		t.Fatalf("scan metadata: %+v", snap)
	}
	if strings.Contains(snap.NativeRef, "/") || strings.Contains(snap.Note, root) {
		t.Fatalf("telemetry leaked a path: %+v", snap)
	}
}

func TestAgyProviderPrefersTranscriptAndFallsBackToNewestJSONL(t *testing.T) {
	root := t.TempDir()
	a := "aaaaaaaa-1111-2222-3333-444444444444"
	b := "bbbbbbbb-1111-2222-3333-444444444444"
	transcript := filepath.Join(root, a, ".system_generated", "logs", "transcript.jsonl")
	fallback := filepath.Join(root, b, ".system_generated", "logs", "other.jsonl")
	writeFixture(t, transcript, `{"type":"PLANNER_RESPONSE","created_at":"2026-12-26T10:00:00Z","input_tokens":1}`+"\n")
	writeFixture(t, fallback, `{"type":"PLANNER_RESPONSE","created_at":"2026-12-26T10:00:01Z","input_tokens":2}`+"\n")
	older := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	newer := older.Add(time.Hour)
	if err := os.Chtimes(transcript, older, older); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(fallback, newer, newer); err != nil {
		t.Fatal(err)
	}
	snap := NewAgyProvider(AgyOptions{Dir: root}).Snapshot(context.Background())
	if snap.Status != protocol.TelemetryStatusOK || snap.NativeRef != b[:8] || snap.InputTokens != 2 {
		t.Fatalf("newest .jsonl fallback snapshot = %+v", snap)
	}
	if err := os.Chtimes(transcript, newer.Add(time.Hour), newer.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	snap = NewAgyProvider(AgyOptions{Dir: root}).Snapshot(context.Background())
	if snap.Status != protocol.TelemetryStatusOK || snap.NativeRef != a[:8] || snap.InputTokens != 1 {
		t.Fatalf("newest transcript snapshot = %+v", snap)
	}
}

func TestCodexProviderParsesTokenCountUsageRecordAndCompacted(t *testing.T) {
	root := t.TempDir()
	name := "rollout-2026-12-27T08-10-26-01a2b4d5-982e-7d12-8a70-31f8173ce188.jsonl"
	path := filepath.Join(root, "2026", "12", "27", name)
	writeFixture(t, path, strings.Join([]string{
		`{"timestamp":"2026-12-27T08:11:00Z","type":"session_meta","payload":{"id":"fixture"}}`,
		`{"timestamp":"2026-12-27T08:11:10.940Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"cached_input_tokens":400,"cache_write_input_tokens":0,"output_tokens":100,"reasoning_output_tokens":20,"total_tokens":1100},"last_token_usage":{"input_tokens":300,"cached_input_tokens":250,"cache_write_input_tokens":0,"output_tokens":20,"reasoning_output_tokens":5,"total_tokens":320},"model_context_window":100000}}}`,
		`{"timestamp":"2026-12-27T08:20:00Z","type":"compacted","payload":{"window_number":2}}`,
		`{"timestamp":"2026-12-27T08:21:00Z","type":"token_usage_record","payload":{"thread_token_usage":{"input_tokens":4000,"cached_input_tokens":2000,"cache_write_input_tokens":0,"output_tokens":400,"reasoning_output_tokens":30,"total_tokens":4400},"usage":{"input_tokens":500,"cached_input_tokens":400,"cache_write_input_tokens":0,"output_tokens":50,"reasoning_output_tokens":5,"total_tokens":550}}}`,
		`{"timestamp":"2026-12-27T08:22:00Z","type":"event_msg","payload":{"type":"token_count","info":{}}}`,
	}, "\n")+"\n")

	snap := NewCodexProvider(CodexOptions{Dir: root}).Snapshot(context.Background())
	if snap.Status != protocol.TelemetryStatusOK || snap.Provider != "codex" {
		t.Fatalf("codex snapshot = %+v", snap)
	}
	if snap.CompactionCount != 1 || snap.LastCompactedAt != "2026-12-27T08:20:00Z" {
		t.Fatalf("codex compaction fields = %+v", snap)
	}
	if snap.InputTokens != 4000 || snap.OutputTokens != 400 || snap.CacheReadTokens != 2000 ||
		snap.TotalTokens != 4400 || snap.ContextUsedTokens != 500 || snap.ContextWindow != 100000 {
		t.Fatalf("codex token fields = %+v", snap)
	}
	if snap.ContextUsedPercent == nil || *snap.ContextUsedPercent != 0.5 {
		t.Fatalf("codex context percent = %v", snap.ContextUsedPercent)
	}
	if snap.HealthTier != protocol.HealthTierAttention || snap.NativeRef != "01a2b4d5" {
		t.Fatalf("codex health/native ref = %+v", snap)
	}
	if snap.ActiveSessionsScanned != 1 {
		t.Fatalf("codex active scanned = %d", snap.ActiveSessionsScanned)
	}
}

func TestCodexProviderHealthyWithoutCompaction(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "rollout-2026-12-27T08-10-26-aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee.jsonl")
	writeFixture(t, path, `{"type":"event_msg","timestamp":"2026-12-27T08:11:10Z","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":100,"cached_input_tokens":20,"output_tokens":10,"total_tokens":110},"last_token_usage":{"input_tokens":30,"cached_input_tokens":20,"output_tokens":2,"total_tokens":32},"model_context_window":1000}}}`+"\n")
	snap := NewCodexProvider(CodexOptions{Dir: root}).Snapshot(context.Background())
	if snap.Status != protocol.TelemetryStatusOK || snap.CompactionCount != 0 ||
		snap.HealthTier != protocol.HealthTierHealthy {
		t.Fatalf("healthy codex snapshot = %+v", snap)
	}
	if snap.ContextUsedPercent == nil || *snap.ContextUsedPercent != 3 {
		t.Fatalf("healthy codex percent = %v", snap.ContextUsedPercent)
	}
}

func writeFakeZstd(t *testing.T, dir, fixturePath string) (string, func(string) (string, error)) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake zstd script relies on a POSIX shell")
	}
	script := filepath.Join(dir, "fake-zstd")
	writeFixture(t, script, fmt.Sprintf("#!/bin/sh\nexec cat \"%s\"\n", fixturePath))
	if err := os.Chmod(script, 0o700); err != nil {
		t.Fatal(err)
	}
	return script, func(string) (string, error) { return script, nil }
}

func TestDSHProviderParsesUsageContextAndCompaction(t *testing.T) {
	root := t.TempDir()
	uuid := "22222222-3333-4444-5555-666666666666"
	sessionDir := filepath.Join(root, "session-"+uuid)
	fixture := filepath.Join(t.TempDir(), "session.jsonl")
	t0 := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC).UnixMilli()
	writeFixture(t, fixture, strings.Join([]string{
		fmt.Sprintf(`{"seq":1,"time":%d,"type":"request/context","data":{"contextWindow":100000,"model":"fixture"}}`, t0),
		fmt.Sprintf(`{"seq":2,"time":%d,"type":"assistant/message","data":{"usage":{"inputTokens":1000,"outputTokens":100,"cacheReadTokens":9000,"cacheWriteTokens":0,"totalTokens":10100},"message":{"content":"ignored"}}}`, t0+1),
		fmt.Sprintf(`{"seq":3,"time":%d,"type":"assistant/message","data":{"usage":{"inputTokens":2000,"outputTokens":50,"cacheReadTokens":8000,"cacheWriteTokens":1000,"totalTokens":11050}}}`, t0+2),
		`{"seq":4,"time":`, // half-written trailing line starts below in a real append; place a full line after it
		fmt.Sprintf(`{"seq":5,"time":%d,"type":"compaction/start","data":{"compactionId":"c1"}}`, t0+1000),
		fmt.Sprintf(`{"seq":6,"time":%d,"type":"compaction/start","data":{"compactionId":"c1"}}`, t0+1500),
		fmt.Sprintf(`{"seq":7,"time":%d,"type":"compaction/end","data":{"compactionId":"c1"}}`, t0+2000),
		fmt.Sprintf(`{"seq":8,"time":%d,"type":"compaction/start","data":{"compactionId":"c2"}}`, t0+3000),
		fmt.Sprintf(`{"seq":9,"time":%d,"type":"compaction/prune","data":{"shadowedSeqs":[1]}}`, t0+3100),
		`{"seq":10,"time":`, // truncated tail
	}, "\n")+"\n")
	writeFixture(t, filepath.Join(sessionDir, "session.v4.jsonl.zstd"), "fake-zstd-placeholder")
	if err := os.Chtimes(filepath.Join(sessionDir, "session.v4.jsonl.zstd"), time.Now().Add(time.Hour), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(sessionDir, "session.v4.jsonl.zstd.lock"), "lock")
	script, look := writeFakeZstd(t, t.TempDir(), fixture)
	p := NewDSHProvider(DSHOptions{Dir: root, Command: script, LookPath: look})
	snap := p.Snapshot(context.Background())
	if snap.Status != protocol.TelemetryStatusOK || snap.Provider != "dsh" {
		t.Fatalf("dsh snapshot = %+v", snap)
	}
	if snap.InputTokens != 3000 || snap.OutputTokens != 150 || snap.CacheReadTokens != 17000 ||
		snap.TotalTokens != 21150 || snap.ContextUsedTokens != 11000 || snap.ContextWindow != 100000 {
		t.Fatalf("dsh token fields = %+v", snap)
	}
	if snap.ContextUsedPercent == nil || *snap.ContextUsedPercent != 11 {
		t.Fatalf("dsh context percent = %v", snap.ContextUsedPercent)
	}
	if snap.CompactionCount != 2 {
		t.Fatalf("dsh compaction count = %d, want 2 (c1 completed, c2 start-only fallback)", snap.CompactionCount)
	}
	if snap.LastCompactedAt != time.UnixMilli(t0+3000).UTC().Format(time.RFC3339) {
		t.Fatalf("dsh last compaction = %q", snap.LastCompactedAt)
	}
	if snap.HealthTier != protocol.HealthTierRecommended {
		t.Fatalf("dsh health = %q (%q)", snap.HealthTier, snap.HealthReason)
	}
	if snap.NativeRef != uuid[:8] {
		t.Fatalf("dsh native ref = %q", snap.NativeRef)
	}
}

func TestDSHProviderMissingZstdIsUnavailable(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, filepath.Join(root, "session-x", "session.v4.jsonl.zstd"), "not-really-zstd")
	p := NewDSHProvider(DSHOptions{
		Dir: root,
		LookPath: func(string) (string, error) {
			return "", fmt.Errorf("missing")
		},
	})
	snap := p.Snapshot(context.Background())
	if snap.Status != protocol.TelemetryStatusUnavailable || snap.HealthTier != protocol.HealthTierUnknown {
		t.Fatalf("missing zstd snapshot = %+v", snap)
	}
	if !strings.Contains(snap.Note, "zstd") {
		t.Fatalf("missing zstd note = %q", snap.Note)
	}
}

func TestDSHProviderCancellationAndByteLimit(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, filepath.Join(root, "session-x", "session.v4.jsonl.zstd"), "ignored")
	fixture := filepath.Join(t.TempDir(), "session.jsonl")
	writeFixture(t, fixture, strings.Repeat(`{"type":"assistant/message","data":{}}`+"\n", 100))
	script, look := writeFakeZstd(t, t.TempDir(), fixture)
	p := NewDSHProvider(DSHOptions{
		Dir: root, Command: script, LookPath: look, MaxDecompressedBytes: 8,
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	snap := p.Snapshot(ctx)
	if snap.Status != protocol.TelemetryStatusUnavailable {
		t.Fatalf("cancelled dsh snapshot = %+v", snap)
	}
	snap = p.Snapshot(context.Background())
	if snap.Status != protocol.TelemetryStatusUnavailable {
		t.Fatalf("byte-limited partial line should not become a fabricated session: %+v", snap)
	}
}

func TestMCodeProviderParsesUsageCompactionAndWindow(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "2026", "12", "27", "00-17-18-894-session_fixture", "messages.jsonl")
	t1 := time.Date(2026, 12, 27, 8, 30, 0, 0, time.UTC).UnixMilli()
	writeFixture(t, path, strings.Join([]string{
		fmt.Sprintf(`{"message":{"role":"assistant","timestamp":%d,"usage":{"input":1000,"output":100,"cacheRead":4000,"cacheWrite":500,"totalTokens":5600,"cost":{"input":0}}},"message_id":"m1"}`, t1),
		fmt.Sprintf(`{"message":{"role":"compactionSummary","summary":"ignored","timestamp":%d,"tokensBefore":50000,"tokensBeforeSource":"provider_anchor"},"message_id":"m2"}`, t1+1000),
		fmt.Sprintf(`{"message":{"role":"assistant","timestamp":%d,"usage":{"input":2000,"output":200,"cacheRead":6000,"cacheWrite":0,"totalTokens":8200}},"message_id":"m3"}`, t1+2000),
		`{"message":{"role":"user","content":"ignored"}}`,
		`{"message":{"role":"assistant","usage":`,
	}, "\n")+"\n")
	config := filepath.Join(t.TempDir(), "config.yaml")
	writeFixture(t, config, "model: fixture\n  defaultModelContextWindow: 200000 # fixture window\nother: 1\n")
	snap := NewMCodeProvider(MCodeOptions{Dir: root, ConfigFile: config}).Snapshot(context.Background())
	if snap.Status != protocol.TelemetryStatusOK || snap.Provider != "mcode" {
		t.Fatalf("mcode snapshot = %+v", snap)
	}
	if snap.InputTokens != 3000 || snap.OutputTokens != 300 || snap.CacheReadTokens != 10000 ||
		snap.TotalTokens != 13800 || snap.ContextUsedTokens != 8000 || snap.ContextWindow != 200000 {
		t.Fatalf("mcode token fields = %+v", snap)
	}
	if snap.ContextUsedPercent == nil || *snap.ContextUsedPercent != 4 {
		t.Fatalf("mcode context percent = %v", snap.ContextUsedPercent)
	}
	if snap.CompactionCount != 1 || snap.LastCompactedAt != time.UnixMilli(t1+1000).UTC().Format(time.RFC3339) {
		t.Fatalf("mcode compaction = %+v", snap)
	}
	if snap.HealthTier != protocol.HealthTierAttention {
		t.Fatalf("mcode health = %q (%q)", snap.HealthTier, snap.HealthReason)
	}
}

func TestMCodeProviderTokensBeforeFallbackAndNoWindow(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "2026", "12", "27", "session-x", "messages.jsonl")
	t1 := time.Date(2026, 12, 27, 8, 30, 0, 0, time.UTC).UnixMilli()
	writeFixture(t, path, fmt.Sprintf(
		`{"message":{"role":"compactionSummary","timestamp":%d,"tokensBefore":150000}}`+"\n", t1,
	))
	config := filepath.Join(t.TempDir(), "config.yaml")
	writeFixture(t, config, "defaultModelContextWindow: 200000\n")
	snap := NewMCodeProvider(MCodeOptions{Dir: root, ConfigFile: config}).Snapshot(context.Background())
	if snap.Status != protocol.TelemetryStatusOK || snap.ContextUsedTokens != 150000 ||
		snap.ContextUsedPercent == nil || *snap.ContextUsedPercent != 75 ||
		snap.CompactionCount != 1 || snap.HealthTier != protocol.HealthTierAttention {
		t.Fatalf("mcode tokensBefore fallback snapshot = %+v", snap)
	}
	noWindow := NewMCodeProvider(MCodeOptions{Dir: root, ConfigFile: filepath.Join(t.TempDir(), "missing.yaml")}).Snapshot(context.Background())
	if noWindow.ContextWindow != 0 || noWindow.ContextUsedPercent != nil {
		t.Fatalf("mcode must not fabricate a window: %+v", noWindow)
	}
}

func TestMCodeContextWindowLineParsing(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		content string
		want    int64
	}{
		{"defaultModelContextWindow: 400000\n", 400000},
		{"# defaultModelContextWindow: 7\ndefaultModelContextWindow: \"123456\" # note\n", 123456},
		{"defaultModelContextWindow: 1_024\n", 1024},
		{"defaultModelContextWindow: not-a-number\n", 0},
		{"other: 1\n", 0},
	}
	for i, tc := range cases {
		path := filepath.Join(dir, fmt.Sprintf("c%d.yaml", i))
		writeFixture(t, path, tc.content)
		if got := readMcodeContextWindow(path); got != tc.want {
			t.Errorf("case %d: got %d want %d", i, got, tc.want)
		}
	}
}

func TestProviderStringsNeverExposeFilePaths(t *testing.T) {
	root := t.TempDir()
	uuid := "33333333-4444-5555-6666-777777777777"
	path := filepath.Join(root, uuid, ".system_generated", "logs", "transcript.jsonl")
	writeFixture(t, path, `{"type":"CHECKPOINT","created_at":"2026-12-26T10:05:00Z"}`+"\n")
	snap := NewAgyProvider(AgyOptions{Dir: root}).Snapshot(context.Background())
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), root) || strings.Contains(snap.NativeRef, string(os.PathSeparator)) {
		t.Fatalf("snapshot leaked a path: %s", raw)
	}
}

// TestRealLocalTelemetryReadOnlySmoke is opt-in because it reads the live
// local harness directories. It only logs status and numeric fields, never
// prompts, bodies or filesystem paths. It never touches ~/.pigeon.
func TestRealLocalTelemetryReadOnlySmoke(t *testing.T) {
	if os.Getenv("PIGEON_REAL_TELEMETRY_SMOKE") == "" {
		t.Skip("set PIGEON_REAL_TELEMETRY_SMOKE=1 to read the live local session directories")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	providers := []struct {
		name string
		p    Provider
	}{
		{"agy", NewAgyProvider(AgyOptions{})},
		{"codex", NewCodexProvider(CodexOptions{})},
		{"dsh", NewDSHProvider(DSHOptions{})},
		{"mcode", NewMCodeProvider(MCodeOptions{})},
	}
	for _, tc := range providers {
		snap := tc.p.Snapshot(ctx)
		pct := "nil"
		if snap.ContextUsedPercent != nil {
			pct = fmt.Sprintf("%.2f", *snap.ContextUsedPercent)
		}
		t.Logf("%s status=%s total_tokens=%d input_tokens=%d output_tokens=%d cache_read_tokens=%d context_used_tokens=%d context_window=%d context_used_percent=%s compaction_count=%d last_compacted_at=%q health_tier=%s active_sessions_scanned=%d native_ref=%q sampled_at=%q",
			tc.name, snap.Status, snap.TotalTokens, snap.InputTokens, snap.OutputTokens,
			snap.CacheReadTokens, snap.ContextUsedTokens, snap.ContextWindow, pct,
			snap.CompactionCount, snap.LastCompactedAt, snap.HealthTier,
			snap.ActiveSessionsScanned, snap.NativeRef, snap.SampledAt)
		if snap.Status != protocol.TelemetryStatusOK {
			t.Fatalf("%s real telemetry status = %q note=%q", tc.name, snap.Status, snap.Note)
		}
		if strings.Contains(snap.NativeRef, "/") || strings.Contains(snap.Note, "/") {
			t.Fatalf("%s real telemetry leaked a path", tc.name)
		}
	}
}

type scopedTelemetryFixture struct {
	calls int
}

func (p *scopedTelemetryFixture) Snapshot(context.Context) protocol.SessionTelemetry {
	return protocol.SessionTelemetry{
		Provider: "dsh", Status: protocol.TelemetryStatusOK,
		InputTokens: 11, TotalTokens: 11, Source: "global-fixture",
	}
}

func (p *scopedTelemetryFixture) SnapshotForSession(_ context.Context, sessionID string) protocol.SessionTelemetry {
	p.calls++
	percent := 77.0
	return protocol.SessionTelemetry{
		Provider: "dsh", Status: protocol.TelemetryStatusOK, NativeRef: sessionID,
		InputTokens: 777, TotalTokens: 777, Source: "scoped-fixture",
		ContextUsedTokens: 77, ContextWindow: 100, ContextUsedPercent: &percent,
	}
}

func TestAggregatorSnapshotForSessionAliasAndGlobalIsolation(t *testing.T) {
	provider := &scopedTelemetryFixture{}
	agg := NewAggregator([]Entry{{Slot: "executor", ProviderName: "dsh", Provider: provider}}, AggregatorOptions{
		Timeout: time.Second, TTL: time.Minute, RefreshEvery: time.Hour,
	})
	snap, ok := agg.SnapshotForSession(context.Background(), "dsf", "session-1234")
	if !ok {
		t.Fatal("SnapshotForSession did not find the dsh entry through the dsf alias")
	}
	if snap.Slot != "executor" || snap.Provider != "dsh" || snap.InputTokens != 777 ||
		snap.NativeRef != "session-1234" || snap.HealthTier != protocol.HealthTierAttention {
		t.Fatalf("scoped snapshot = %+v", snap)
	}
	if provider.calls != 1 {
		t.Fatalf("scoped provider calls = %d, want 1", provider.calls)
	}
	global := agg.Snapshot()
	if len(global) != 1 || global[0].InputTokens == 777 || global[0].NativeRef == "session-1234" {
		t.Fatalf("global cache was mutated by scoped read: %+v", global)
	}
	if _, ok := agg.SnapshotForSession(context.Background(), "unknown", "session-1234"); ok {
		t.Fatal("unknown provider unexpectedly reported a scoped snapshot")
	}
}

func TestCodexProviderScopedSnapshotSelectsKnownSession(t *testing.T) {
	root := t.TempDir()
	olderID := "aaaaaaaa-1111-4222-8333-444444444444"
	newerID := "bbbbbbbb-1111-4222-8333-444444444444"
	body := func(input int) string {
		return fmt.Sprintf(`{"type":"event_msg","timestamp":"2026-12-27T08:11:10Z","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":%d,"output_tokens":10,"total_tokens":%d},"last_token_usage":{"input_tokens":%d,"output_tokens":2,"total_tokens":%d},"model_context_window":1000}}}`+"\n",
			input, input+10, input, input+2)
	}
	older := filepath.Join(root, "2026", "12", "27", "rollout-2026-12-27T08-00-00-"+olderID+".jsonl")
	newer := filepath.Join(root, "2026", "12", "27", "rollout-2026-12-27T08-01-00-"+newerID+".jsonl")
	writeFixture(t, older, body(100))
	writeFixture(t, newer, body(200))
	oldTime := time.Date(2026, 12, 27, 8, 0, 0, 0, time.UTC)
	newTime := oldTime.Add(time.Hour)
	if err := os.Chtimes(older, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(newer, newTime, newTime); err != nil {
		t.Fatal(err)
	}
	provider := NewCodexProvider(CodexOptions{Dir: root})
	global := provider.Snapshot(context.Background())
	if global.Status != protocol.TelemetryStatusOK || global.InputTokens != 200 {
		t.Fatalf("global codex snapshot = %+v", global)
	}
	scoped := provider.SnapshotForSession(context.Background(), olderID)
	if scoped.Status != protocol.TelemetryStatusOK || scoped.InputTokens != 100 ||
		scoped.NativeRef != olderID[:8] {
		t.Fatalf("scoped codex snapshot = %+v", scoped)
	}
	missing := provider.SnapshotForSession(context.Background(), "cccccccc-1111-4222-8333-444444444444")
	if missing.Status != protocol.TelemetryStatusUnavailable {
		t.Fatalf("missing scoped codex snapshot = %+v", missing)
	}
}

const (
	scopedSharedPrefix = "aaaaaaaa"
	scopedOlderUUID    = "aaaaaaaa-1111-4222-8333-444444444444"
	scopedNewerUUID    = "aaaaaaaa-9999-4222-8333-444444444444"
)

func writeAgedFixture(t *testing.T, path, content string, mod time.Time) {
	t.Helper()
	writeFixture(t, path, content)
	if err := os.Chtimes(path, mod, mod); err != nil {
		t.Fatal(err)
	}
}

func assertScopedSnapshot(t *testing.T, label string, snap protocol.SessionTelemetry, wantStatus string, wantInput int64) {
	t.Helper()
	if snap.Status != wantStatus {
		t.Fatalf("%s: status = %q note=%q, want %q (snapshot=%+v)", label, snap.Status, snap.Note, wantStatus, snap)
	}
	if wantStatus == protocol.TelemetryStatusOK && snap.InputTokens != wantInput {
		t.Fatalf("%s: input tokens = %d, want %d (snapshot=%+v)", label, snap.InputTokens, wantInput, snap)
	}
}

type scopedSnapshotCase struct {
	name      string
	query     string
	want      string
	wantInput int64
}

func sharedPrefixScopedCases() []scopedSnapshotCase {
	return []scopedSnapshotCase{
		{"full older uuid exact", scopedOlderUUID, protocol.TelemetryStatusOK, 100},
		{"full older uuid uppercase", strings.ToUpper(scopedOlderUUID), protocol.TelemetryStatusOK, 100},
		{"full newer uuid exact", scopedNewerUUID, protocol.TelemetryStatusOK, 200},
		{"shared short ref is ambiguous", scopedSharedPrefix, protocol.TelemetryStatusUnavailable, 0},
		{"shared short ref uppercase is ambiguous", strings.ToUpper(scopedSharedPrefix), protocol.TelemetryStatusUnavailable, 0},
		{"unique short ref older", "aaaaaaaa-111", protocol.TelemetryStatusOK, 100},
		{"unique short ref newer", "aaaaaaaa-999", protocol.TelemetryStatusOK, 200},
		{"unknown full uuid", "bbbbbbbb-1111-4222-8333-444444444444", protocol.TelemetryStatusUnavailable, 0},
	}
}

func TestCodexProviderScopedSnapshotExactUUIDAndUniqueShortRef(t *testing.T) {
	root := t.TempDir()
	olderPath := filepath.Join(root, "2026", "12", "27", "rollout-2026-12-27T08-00-00-"+scopedOlderUUID+".jsonl")
	newerPath := filepath.Join(root, "2026", "12", "27", "rollout-2026-12-27T08-01-00-"+scopedNewerUUID+".jsonl")
	oldTime := time.Date(2026, 12, 27, 8, 0, 0, 0, time.UTC)
	writeAgedFixture(t, olderPath, scopedCodexBody(100), oldTime)
	writeAgedFixture(t, newerPath, scopedCodexBody(200), oldTime.Add(time.Hour))
	p := NewCodexProvider(CodexOptions{Dir: root})
	ctx := context.Background()
	for _, tc := range sharedPrefixScopedCases() {
		t.Run(tc.name, func(t *testing.T) {
			assertScopedSnapshot(t, tc.name, p.SnapshotForSession(ctx, tc.query), tc.want, tc.wantInput)
		})
	}
}

func scopedCodexBody(input int) string {
	return fmt.Sprintf(`{"type":"event_msg","timestamp":"2026-12-27T08:11:10Z","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":%d,"output_tokens":10,"total_tokens":%d},"last_token_usage":{"input_tokens":%d,"output_tokens":2,"total_tokens":%d},"model_context_window":1000}}}`+"\n",
		input, input+10, input, input+2)
}

func TestAgyProviderScopedSnapshotExactUUIDAndUniqueShortRef(t *testing.T) {
	root := t.TempDir()
	oldTime := time.Date(2026, 12, 27, 8, 0, 0, 0, time.UTC)
	transcript := func(id string) string {
		return filepath.Join(root, id, ".system_generated", "logs", "transcript.jsonl")
	}
	writeAgedFixture(t, transcript(scopedOlderUUID),
		`{"type":"PLANNER_RESPONSE","created_at":"2026-12-26T10:00:00Z","input_tokens":100}`+"\n", oldTime)
	writeAgedFixture(t, transcript(scopedNewerUUID),
		`{"type":"PLANNER_RESPONSE","created_at":"2026-12-26T10:00:01Z","input_tokens":200}`+"\n", oldTime.Add(time.Hour))
	p := NewAgyProvider(AgyOptions{Dir: root})
	ctx := context.Background()
	for _, tc := range sharedPrefixScopedCases() {
		t.Run(tc.name, func(t *testing.T) {
			assertScopedSnapshot(t, tc.name, p.SnapshotForSession(ctx, tc.query), tc.want, tc.wantInput)
		})
	}
}

func TestDSHProviderScopedSnapshotExactUUIDAndUniqueShortRef(t *testing.T) {
	root := t.TempDir()
	oldTime := time.Date(2026, 12, 27, 8, 0, 0, 0, time.UTC)
	script := filepath.Join(t.TempDir(), "fake-zstd")
	writeFixture(t, script, "#!/bin/sh\nshift\nexec cat \"$@\"\n")
	if err := os.Chmod(script, 0o700); err != nil {
		t.Fatal(err)
	}
	dshBody := func(input int) string {
		return fmt.Sprintf(`{"seq":1,"time":%d,"type":"assistant/message","data":{"usage":{"inputTokens":%d,"outputTokens":10,"cacheReadTokens":0,"cacheWriteTokens":0,"totalTokens":%d}}}`+"\n",
			oldTime.UnixMilli(), input, input+10)
	}
	olderPath := filepath.Join(root, "session-"+scopedOlderUUID, "session.v4.jsonl.zstd")
	newerPath := filepath.Join(root, "session-"+scopedNewerUUID, "session.v4.jsonl.zstd")
	writeAgedFixture(t, olderPath, dshBody(100), oldTime)
	writeAgedFixture(t, newerPath, dshBody(200), oldTime.Add(time.Hour))
	p := NewDSHProvider(DSHOptions{
		Dir: root, Command: script,
		LookPath: func(string) (string, error) { return script, nil },
	})
	ctx := context.Background()
	cases := sharedPrefixScopedCases()
	cases = append(cases,
		scopedSnapshotCase{"full native ref older", "session-" + scopedOlderUUID, protocol.TelemetryStatusOK, 100},
		scopedSnapshotCase{"full native ref newer", "session-" + scopedNewerUUID, protocol.TelemetryStatusOK, 200},
	)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertScopedSnapshot(t, tc.name, p.SnapshotForSession(ctx, tc.query), tc.want, tc.wantInput)
		})
	}
}

func TestMCodeProviderScopedSnapshotExactUUIDAndUniqueShortRef(t *testing.T) {
	root := t.TempDir()
	oldTime := time.Date(2026, 12, 27, 8, 0, 0, 0, time.UTC)
	config := filepath.Join(t.TempDir(), "config.yaml")
	writeFixture(t, config, "defaultModelContextWindow: 400000\n")
	body := func(input int) string {
		return fmt.Sprintf(`{"message":{"role":"assistant","timestamp":%d,"usage":{"input":%d,"output":10,"totalTokens":%d}}}`+"\n",
			oldTime.UnixMilli(), input, input+10)
	}
	olderPath := filepath.Join(root, "2026", "12", "27", "session-"+scopedOlderUUID, "messages.jsonl")
	newerPath := filepath.Join(root, "2026", "12", "27", "session-"+scopedNewerUUID, "messages.jsonl")
	writeAgedFixture(t, olderPath, body(100), oldTime)
	writeAgedFixture(t, newerPath, body(200), oldTime.Add(time.Hour))
	p := NewMCodeProvider(MCodeOptions{Dir: root, ConfigFile: config})
	ctx := context.Background()
	cases := sharedPrefixScopedCases()
	cases = append(cases,
		scopedSnapshotCase{"full parent ref older", "session-" + scopedOlderUUID, protocol.TelemetryStatusOK, 100},
		scopedSnapshotCase{"full parent ref newer", "session-" + scopedNewerUUID, protocol.TelemetryStatusOK, 200},
	)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertScopedSnapshot(t, tc.name, p.SnapshotForSession(ctx, tc.query), tc.want, tc.wantInput)
		})
	}
}

func TestFilterSessionCandidatesExactUUIDAndUniqueShortRef(t *testing.T) {
	oldTime := time.Date(2026, 12, 27, 8, 0, 0, 0, time.UTC)
	newTime := oldTime.Add(time.Hour)
	older := candidateFile{path: "/fixtures/rollout-2026-12-27T08-00-00-" + scopedOlderUUID + ".jsonl", mod: oldTime}
	newer := candidateFile{path: "/fixtures/rollout-2026-12-27T08-01-00-" + scopedNewerUUID + ".jsonl", mod: newTime}
	nativeOne := candidateFile{path: "/fixtures/session-custom-1", mod: newTime}
	nativeTen := candidateFile{path: "/fixtures/session-custom-10", mod: oldTime}
	candidates := []candidateFile{older, newer, nativeOne, nativeTen}
	baseText := func(c candidateFile) string { return filepath.Base(c.path) }

	assertPaths := func(t *testing.T, got []candidateFile, want ...candidateFile) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("filtered %d candidates, want %d: %+v", len(got), len(want), got)
		}
		for i := range want {
			if got[i].path != want[i].path {
				t.Fatalf("filtered[%d] = %q, want %q", i, got[i].path, want[i].path)
			}
		}
	}

	assertPaths(t, filterSessionCandidates(candidates, scopedOlderUUID, baseText), older)
	assertPaths(t, filterSessionCandidates(candidates, strings.ToUpper(scopedOlderUUID), baseText), older)
	assertPaths(t, filterSessionCandidates(candidates, scopedNewerUUID, baseText), newer)
	if got := filterSessionCandidates(candidates, scopedSharedPrefix, baseText); len(got) != 0 {
		t.Fatalf("ambiguous short ref matched %+v", got)
	}
	assertPaths(t, filterSessionCandidates(candidates, "aaaaaaaa-111", baseText), older)
	assertPaths(t, filterSessionCandidates(candidates, "aaaaaaaa-999", baseText), newer)
	// Non-UUID exact refs prefer the exact normalized name over a longer name
	// that merely contains it as a substring.
	assertPaths(t, filterSessionCandidates(candidates, "session-custom-1", baseText), nativeOne)
	if got := filterSessionCandidates(candidates, "session-custom", baseText); len(got) != 0 {
		t.Fatalf("ambiguous non-UUID short ref matched %+v", got)
	}

	// The same session reached through multiple naming styles/files is kept and
	// preserves the provider's existing order.
	duplicateRoots := []candidateFile{
		{path: "/root-a/" + scopedOlderUUID + "/transcript.jsonl", mod: newTime},
		{path: "/root-b/session-" + scopedOlderUUID + "/session.v4.jsonl.zstd", mod: oldTime},
	}
	parentText := func(c candidateFile) string { return filepath.Base(filepath.Dir(c.path)) }
	assertPaths(t, filterSessionCandidates(duplicateRoots, scopedOlderUUID, parentText), duplicateRoots...)
	assertPaths(t, filterSessionCandidates(duplicateRoots, scopedSharedPrefix, parentText), duplicateRoots...)

	// Single-candidate matching keeps full-UUID matching strict while allowing
	// ordinary exact/prefix native refs.
	if candidateMatchesSession(newer.path, scopedOlderUUID) {
		t.Fatal("full UUID query matched a different candidate UUID")
	}
	if !candidateMatchesSession(older.path, scopedOlderUUID) {
		t.Fatal("full UUID query did not match the exact candidate UUID")
	}
	if !candidateMatchesSession("rollout-2026-12-27T08-00-00-"+scopedOlderUUID+".jsonl", "aaaaaaaa-111") {
		t.Fatal("unique short prefix did not match its candidate")
	}
	if !candidateMatchesSession("session-custom-1", "session-custom-1") {
		t.Fatal("exact non-UUID native ref did not match")
	}
}

func TestSessionRefNormalizationHandlesUppercaseSuffixes(t *testing.T) {
	upper := strings.ToUpper(scopedOlderUUID)
	cases := []struct {
		name  string
		value string
		want  string
	}{
		{"codex uppercase jsonl suffix", "rollout-2026-12-27T08-00-00-" + upper + ".JSONL", scopedOlderUUID},
		{"dsh uppercase zstd suffix", "session-" + upper + ".ZSTD", scopedOlderUUID},
		{"mixed case with whitespace", "  Rollout-2026-12-27T08-00-00-" + upper + ".JsonL  ", scopedOlderUUID},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := extractSessionUUID(tc.value); got != tc.want {
				t.Fatalf("extractSessionUUID(%q) = %q, want %q", tc.value, got, tc.want)
			}
			if got := shortUUIDRef(tc.value); got != tc.want[:8] {
				t.Fatalf("shortUUIDRef(%q) = %q, want %q", tc.value, got, tc.want[:8])
			}
		})
	}
	if !candidateMatchesSession("rollout-2026-12-27T08-00-00-"+upper+".JSONL", scopedOlderUUID) {
		t.Fatal("full UUID reference did not match an uppercase-suffixed candidate")
	}
	candidates := []candidateFile{
		{path: "/fixtures/rollout-2026-12-27T08-00-00-" + upper + ".JSONL"},
		{path: "/fixtures/rollout-2026-12-27T08-01-00-" + strings.ToUpper(scopedNewerUUID) + ".JSONL"},
	}
	got := filterSessionCandidates(candidates, scopedOlderUUID, func(candidate candidateFile) string {
		return filepath.Base(candidate.path)
	})
	if len(got) != 1 || got[0].path != candidates[0].path {
		t.Fatalf("uppercase-suffixed candidate filter = %+v, want only %q", got, candidates[0].path)
	}
}

func TestCanonicalTelemetryProviderUnifiesAllEngineAliases(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"agy", "agy"},
		{"antigravity", "agy"},
		{" ANTIGRAVITY ", "agy"},
		{"codex", "codex"},
		{" Codex ", "codex"},
		{"dsh", "dsh"},
		{"dsf", "dsh"},
		{"deepseek", "dsh"},
		{"deepseek-flash", "dsh"},
		{" DeepSeek-Flash ", "dsh"},
		{"mcode", "mcode"},
		{"m4", "mcode"},
		{"minimax", "mcode"},
		{"minimax-code", "mcode"},
		{" MiniMax-Code ", "mcode"},
		{"unknown-engine", "unknown-engine"},
		{"  Unknown-Engine  ", "unknown-engine"},
		{"", ""},
		{"   ", ""},
	}
	for _, tc := range cases {
		if got := canonicalTelemetryProvider(tc.raw); got != tc.want {
			t.Errorf("canonicalTelemetryProvider(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestAggregatorSnapshotForSessionUnifiesEngineAliases(t *testing.T) {
	agyProvider := &scopedTelemetryFixture{}
	dshProvider := &scopedTelemetryFixture{}
	mcodeProvider := &scopedTelemetryFixture{}
	agg := NewAggregator([]Entry{
		{Slot: "orchestrator", ProviderName: "agy", Provider: agyProvider},
		{Slot: "executor", ProviderName: "dsh", Provider: dshProvider},
		{Slot: "mapper", ProviderName: "mcode", Provider: mcodeProvider},
	}, AggregatorOptions{Timeout: time.Second, TTL: time.Minute, RefreshEvery: time.Hour})
	cases := []struct {
		provider string
		wantSlot string
		wantProv *scopedTelemetryFixture
	}{
		{"antigravity", "orchestrator", agyProvider},
		{"dsf", "executor", dshProvider},
		{"deepseek", "executor", dshProvider},
		{"deepseek-flash", "executor", dshProvider},
		{"m4", "mapper", mcodeProvider},
		{"minimax", "mapper", mcodeProvider},
		{"minimax-code", "mapper", mcodeProvider},
	}
	for _, tc := range cases {
		before := tc.wantProv.calls
		snap, ok := agg.SnapshotForSession(context.Background(), tc.provider, "session-alias")
		if !ok {
			t.Errorf("SnapshotForSession(%q) did not resolve to a canonical entry", tc.provider)
			continue
		}
		if snap.Slot != tc.wantSlot {
			t.Errorf("SnapshotForSession(%q) slot = %q, want %q", tc.provider, snap.Slot, tc.wantSlot)
		}
		if tc.wantProv.calls != before+1 {
			t.Errorf("SnapshotForSession(%q) calls = %d, want %d", tc.provider, tc.wantProv.calls, before+1)
		}
	}
	if agyProvider.calls != 1 || dshProvider.calls != 3 || mcodeProvider.calls != 3 {
		t.Fatalf("scoped provider calls = agy:%d dsh:%d mcode:%d, want 1/3/3",
			agyProvider.calls, dshProvider.calls, mcodeProvider.calls)
	}
}
