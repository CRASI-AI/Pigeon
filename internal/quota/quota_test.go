package quota

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pigeon/internal/protocol"
)

const (
	quotaTestHTTPOK           = 200
	quotaTestHTTPUnauthorized = 401
	quotaTestHTTPServerError  = 500
)

type quotaHandlerFunc func(protocol.QuotaResponseWriter, *protocol.QuotaHTTPRequest)

func (f quotaHandlerFunc) ServeHTTP(w protocol.QuotaResponseWriter, r *protocol.QuotaHTTPRequest) {
	f(w, r)
}

const agyFixture = `{"command":{"data":{"groups":[
 {"name":"Gemini Models","buckets":[
   {"id":"gem-weekly","name":"Weekly","window":"weekly","remaining_fraction":0.76,"reset_time":"2026-12-27T00:01:02Z"},
   {"id":"gem-5h","name":"Five hour","window":"5h","remaining_fraction":0.4,"reset_time":"2026-12-25T04:26:34Z"}
 ]},
 {"name":"Claude and GPT models","buckets":[
   {"id":"c-weekly","window":"weekly","remaining_fraction":1},
   {"id":"c-5h","window":"5h","remaining_fraction":1}
 ]}
]}}}`

func envValue(env []string, key string) (string, bool) {
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if ok && k == key {
			return v, true
		}
	}
	return "", false
}

func TestAgyProviderParsesNativeBucketsAndProxyEnv(t *testing.T) {
	var gotName string
	var gotArgs []string
	var gotEnv []string
	runner := func(ctx context.Context, name string, args []string, env []string) ([]byte, error) {
		gotName, gotArgs, gotEnv = name, append([]string(nil), args...), env
		return []byte(agyFixture), nil
	}
	p := NewAgyProvider(AgyOptions{Runner: runner})
	s := p.Snapshot(context.Background())
	if s.Status != protocol.QuotaStatusOK || s.Provider != "agy" || len(s.Windows) != 4 {
		t.Fatalf("agy snapshot = %+v", s)
	}
	if gotName != "agy" || len(gotArgs) != 2 || gotArgs[0] != "usage" || gotArgs[1] != "--json" {
		t.Fatalf("agy invocation = %q %v", gotName, gotArgs)
	}
	if gotEnv != nil {
		t.Fatalf("no-proxy agy should inherit environment (nil env), got %v", gotEnv)
	}
	w := s.Windows[0]
	if w.Name != "weekly" || w.Group != "Gemini Models" || w.ID != "gem-weekly" {
		t.Fatalf("weekly window = %+v", w)
	}
	if w.RemainingPercent != 76 {
		t.Fatalf("weekly remaining = %v, want 76", w.RemainingPercent)
	}
	if w.ResetsAt != "2026-12-27T00:01:02Z" {
		t.Fatalf("weekly reset = %q", w.ResetsAt)
	}
	if s.Windows[1].Name != "5h" || s.Windows[1].RemainingPercent != 40 {
		t.Fatalf("5h window = %+v", s.Windows[1])
	}

	// Explicit proxy is scoped to the child env only: the parent NO_PROXY value
	// must be byte-for-byte unchanged after the snapshot.
	t.Setenv("NO_PROXY", "corp.local")
	before := os.Getenv("NO_PROXY")
	var proxyEnv []string
	p2 := NewAgyProvider(AgyOptions{Proxy: "http://127.0.0.1:7890", Runner: func(ctx context.Context, name string, args []string, env []string) ([]byte, error) {
		proxyEnv = env
		return []byte(agyFixture), nil
	}})
	if got := p2.Snapshot(context.Background()); got.Status != protocol.QuotaStatusOK {
		t.Fatalf("proxied agy snapshot = %+v", got)
	}
	if after := os.Getenv("NO_PROXY"); after != before {
		t.Fatalf("provider mutated parent NO_PROXY: %q -> %q", before, after)
	}
	if v, ok := envValue(proxyEnv, "HTTP_PROXY"); !ok || v != "http://127.0.0.1:7890" {
		t.Fatalf("child HTTP_PROXY = %q ok=%v", v, ok)
	}
	if v, ok := envValue(proxyEnv, "HTTPS_PROXY"); !ok || v != "http://127.0.0.1:7890" {
		t.Fatalf("child HTTPS_PROXY = %q ok=%v", v, ok)
	}
	np, ok := envValue(proxyEnv, "NO_PROXY")
	if !ok || !strings.Contains(np, "corp.local") || !strings.Contains(np, "127.0.0.1") || !strings.Contains(np, "::1") {
		t.Fatalf("child NO_PROXY = %q ok=%v", np, ok)
	}
}

func TestAgyTimeoutMalformedAndEmptyAreHonestUnavailable(t *testing.T) {
	blocking := func(ctx context.Context, name string, args []string, env []string) ([]byte, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	s := NewAgyProvider(AgyOptions{Runner: blocking}).Snapshot(ctx)
	if s.Status != protocol.QuotaStatusUnavailable || !strings.Contains(s.Note, "timed out") || len(s.Windows) != 0 {
		t.Fatalf("timeout snapshot = %+v", s)
	}
	bad := NewAgyProvider(AgyOptions{Runner: func(context.Context, string, []string, []string) ([]byte, error) {
		return []byte("not json"), nil
	}}).Snapshot(context.Background())
	if bad.Status != protocol.QuotaStatusUnavailable || bad.Note == "" {
		t.Fatalf("malformed snapshot = %+v", bad)
	}
	empty := NewAgyProvider(AgyOptions{Runner: func(context.Context, string, []string, []string) ([]byte, error) {
		return []byte(`{"command":{"data":{"groups":[]}}}`), nil
	}}).Snapshot(context.Background())
	if empty.Status != protocol.QuotaStatusUnavailable || empty.Note == "" {
		t.Fatalf("empty snapshot = %+v", empty)
	}
}

func codexLine(payload map[string]any) []byte {
	b, _ := json.Marshal(map[string]any{"timestamp": "2026-12-25T00:00:00Z", "type": "event_msg", "payload": payload})
	return b
}

func TestCodexProviderReadsLatestRateLimitsAndToleratesPartialTail(t *testing.T) {
	dir := t.TempDir()
	nested := filepath.Join(dir, "2026", "12", "25")
	if err := os.MkdirAll(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	older := codexLine(map[string]any{
		"type": "token_count",
		"rate_limits": map[string]any{
			"limit_id": "codex", "plan_type": "test-plan",
			"primary": map[string]any{"used_percent": 50.0, "window_minutes": 10080, "resets_at": 1800000000},
		},
	})
	newer := codexLine(map[string]any{
		"type": "token_count",
		"info": map[string]any{"model_context_window": 1000},
		"rate_limits": map[string]any{
			"limit_id": "codex", "plan_type": "test-plan",
			"primary":   map[string]any{"used_percent": 37.5, "window_minutes": 10080, "resets_at": 1800000100},
			"secondary": map[string]any{"used_percent": 12.5, "window_minutes": 300, "resets_at": 1800000200},
		},
	})
	trailingHalfLine := []byte(`{"timestamp":"2026-12-25T00:00:03Z","type":"event_msg","payload":{"type":"token_count","rate_limits":{"primary":{"used_percent":99`)
	body := append(append(append(append([]byte{}, older...), '\n'), newer...), '\n')
	body = append(body, trailingHalfLine...)
	path := filepath.Join(nested, "rollout-2026-12-25-test.jsonl")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewCodexProvider(CodexOptions{Dir: dir}).Snapshot(context.Background())
	if s.Status != protocol.QuotaStatusOK || len(s.Windows) != 2 {
		t.Fatalf("codex snapshot = %+v", s)
	}
	weekly, five := s.Windows[0], s.Windows[1]
	if weekly.Name != "weekly" || weekly.RemainingPercent != 62.5 {
		t.Fatalf("weekly window = %+v", weekly)
	}
	if weekly.ResetsAt != time.Unix(1800000100, 0).UTC().Format(time.RFC3339) {
		t.Fatalf("weekly reset = %q", weekly.ResetsAt)
	}
	if weekly.Group != "test-plan" || weekly.ID != "codex" {
		t.Fatalf("weekly metadata = %+v", weekly)
	}
	if five.Name != "5h" || five.RemainingPercent != 87.5 {
		t.Fatalf("5h window = %+v", five)
	}
}

func TestCodexProviderMissingOrNoRateLimitsIsUnavailable(t *testing.T) {
	missing := NewCodexProvider(CodexOptions{Dir: filepath.Join(t.TempDir(), "absent")}).Snapshot(context.Background())
	if missing.Status != protocol.QuotaStatusUnavailable || missing.Note == "" {
		t.Fatalf("missing dir snapshot = %+v", missing)
	}
	dir := t.TempDir()
	noLimits := codexLine(map[string]any{"type": "token_count", "info": map[string]any{"model_context_window": 1000}})
	if err := os.WriteFile(filepath.Join(dir, "rollout-1.jsonl"), append(noLimits, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewCodexProvider(CodexOptions{Dir: dir}).Snapshot(context.Background())
	if s.Status != protocol.QuotaStatusUnavailable || s.Note == "" {
		t.Fatalf("no-limits snapshot = %+v", s)
	}
	if s := NewCodexProvider(CodexOptions{}).Snapshot(context.Background()); s.Status != protocol.QuotaStatusUnavailable {
		t.Fatalf("empty dir config snapshot = %+v", s)
	}
}

type scriptedProvider struct {
	mu      sync.Mutex
	mode    string
	windows []protocol.QuotaWindow
	calls   atomic.Int64
}

func (p *scriptedProvider) setMode(mode string) {
	p.mu.Lock()
	p.mode = mode
	p.mu.Unlock()
}

func (p *scriptedProvider) Snapshot(ctx context.Context) protocol.QuotaSnapshot {
	p.calls.Add(1)
	p.mu.Lock()
	mode := p.mode
	windows := append([]protocol.QuotaWindow(nil), p.windows...)
	p.mu.Unlock()
	if mode == "block" {
		<-ctx.Done()
		return protocol.QuotaSnapshot{Provider: "scripted", Status: protocol.QuotaStatusUnavailable, Windows: []protocol.QuotaWindow{}, Note: "timed out"}
	}
	return protocol.QuotaSnapshot{
		Provider: "scripted", Status: protocol.QuotaStatusOK, Windows: windows,
		Source: "fixture", SampledAt: time.Now().UTC().Format(time.RFC3339),
	}
}

func TestAggregatorIsNonBlockingTimesOutAndServesStale(t *testing.T) {
	p := &scriptedProvider{windows: []protocol.QuotaWindow{{Name: "weekly", RemainingPercent: 55}}}
	agg := NewAggregator([]Entry{{Slot: "reviewer", ProviderName: "scripted", Provider: p}}, AggregatorOptions{
		Timeout: 40 * time.Millisecond, TTL: time.Minute, RefreshEvery: time.Hour,
	})
	// Before the first refresh Snapshot is immediate and honest.
	start := time.Now()
	before := agg.Snapshot()
	if time.Since(start) > 30*time.Millisecond || len(before) != 1 || before[0].Status != protocol.QuotaStatusUnavailable {
		t.Fatalf("warming snapshot = %+v after %v", before, time.Since(start))
	}
	agg.Refresh(context.Background())
	good := agg.Snapshot()
	if len(good) != 1 || good[0].Status != protocol.QuotaStatusOK || len(good[0].Windows) != 1 {
		t.Fatalf("good snapshot = %+v", good)
	}
	// A blocked provider must time out at ~40ms while Snapshot stays instant.
	p.setMode("block")
	start = time.Now()
	agg.Refresh(context.Background())
	if d := time.Since(start); d < 30*time.Millisecond || d > 2*time.Second {
		t.Fatalf("refresh timeout took %v", d)
	}
	stale := agg.Snapshot()
	if len(stale) != 1 || stale[0].Status != protocol.QuotaStatusStale || len(stale[0].Windows) != 1 || stale[0].Windows[0].RemainingPercent != 55 {
		t.Fatalf("stale snapshot = %+v", stale)
	}
	if stale[0].Note == "" {
		t.Fatal("stale snapshot should explain the degraded refresh")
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
	for _, s := range got {
		if s.Status != protocol.QuotaStatusUnconfigured || len(s.Windows) != 0 || s.Balance != nil {
			t.Fatalf("unconfigured snapshot = %+v", s)
		}
	}
	agg.Refresh(context.Background())
	for _, s := range agg.Snapshot() {
		if s.Status != protocol.QuotaStatusUnconfigured {
			t.Fatalf("refresh changed unconfigured status: %+v", s)
		}
	}
}

func TestAggregatorDefaultRefreshTimeoutCoversSlowProvider(t *testing.T) {
	if defaultRefreshTimeout != 15*time.Second {
		t.Fatalf("defaultRefreshTimeout = %v, want 15s", defaultRefreshTimeout)
	}
	if defaultRefreshEvery != 30*time.Second || defaultEntryTTL != 60*time.Second {
		t.Fatalf("refresh cadence = %v, entry TTL = %v; want 30s and 60s", defaultRefreshEvery, defaultEntryTTL)
	}
	agg := NewAggregator([]Entry{{Slot: "fixture", ProviderName: "fixture", Provider: &scriptedProvider{}}}, AggregatorOptions{})
	if agg.timeout != 15*time.Second || len(agg.entries) != 1 || agg.entries[0].timeout != 15*time.Second {
		t.Fatalf("aggregator timeout = %v, entry timeouts = %+v; want 15s", agg.timeout, agg.entries)
	}
	capped := NewAggregator([]Entry{{Slot: "fixture", ProviderName: "fixture", Provider: &scriptedProvider{}}}, AggregatorOptions{Timeout: time.Minute})
	if capped.timeout != 15*time.Second {
		t.Fatalf("aggregator timeout above the cap = %v, want 15s", capped.timeout)
	}
}

func TestAgyProviderParsesStatusResponseTSV(t *testing.T) {
	response := strings.Join([]string{
		"Fixture Group\tWeekly limit used\t25%\t2026-12-27T00:01:02Z",
		"Fixture Group\tFive hour limit remaining\t40.126 %",
		"Fixture Group\t5h allowance used\t37.5%\t1800000000",
		"Fixture Group\tBonus bucket\t150%",
		"Fixture Group\tWeekly used\t250%",
		"Fixture Group\t5h remaining\t-8%",
		"not a TSV line",
		"Fixture Group\tWeekly remaining\tnot-a-percent",
		"Fixture Group\tWeekly remaining\t12%\t2026-12-27T00:01:02Z\textra",
	}, "\n") + "\n"
	payload, err := json.Marshal(map[string]string{"status": "SUCCESS", "response": response})
	if err != nil {
		t.Fatal(err)
	}
	p := NewAgyProvider(AgyOptions{Runner: func(context.Context, string, []string, []string) ([]byte, error) {
		return payload, nil
	}})
	s := p.Snapshot(context.Background())
	if s.Status != protocol.QuotaStatusOK || s.Provider != "agy" || len(s.Windows) != 6 {
		t.Fatalf("agy response snapshot = %+v", s)
	}
	want := []protocol.QuotaWindow{
		{Name: "weekly", Group: "Fixture Group", RemainingPercent: 75, ResetsAt: "2026-12-27T00:01:02Z"},
		{Name: "5h", Group: "Fixture Group", RemainingPercent: 40.13},
		{Name: "5h", Group: "Fixture Group", RemainingPercent: 62.5, ResetsAt: "2027-01-15T08:00:00Z"},
		{Name: "Bonus bucket", Group: "Fixture Group", RemainingPercent: 100},
		{Name: "weekly", Group: "Fixture Group", RemainingPercent: 0},
		{Name: "5h", Group: "Fixture Group", RemainingPercent: 0},
	}
	for i := range want {
		if s.Windows[i] != want[i] {
			t.Errorf("window %d = %+v, want %+v", i, s.Windows[i], want[i])
		}
	}

	// The status comparison is case-insensitive.
	lower, err := json.Marshal(map[string]string{"status": "success", "response": response})
	if err != nil {
		t.Fatal(err)
	}
	lowerSnapshot := NewAgyProvider(AgyOptions{Runner: func(context.Context, string, []string, []string) ([]byte, error) {
		return lower, nil
	}}).Snapshot(context.Background())
	if lowerSnapshot.Status != protocol.QuotaStatusOK || len(lowerSnapshot.Windows) != len(want) {
		t.Fatalf("lowercase-success snapshot = %+v", lowerSnapshot)
	}
}

func TestAgyProviderStructuredGroupsSuppressResponseFallback(t *testing.T) {
	response := strings.Join([]string{
		"Fixture Response Group\tWeekly used\t10%\t2026-12-27T00:01:02Z",
		"Fixture Response Group\tFive hour used\t20%\t2026-12-27T00:01:02Z",
		"Fixture Response Group\tWeekly used\t30%",
		"Fixture Response Group\tFive hour used\t40%",
	}, "\n") + "\n"
	payload, err := json.Marshal(map[string]any{
		"status":   "SUCCESS",
		"response": response,
		"command": map[string]any{"data": map[string]any{"groups": []any{
			map[string]any{"name": "Fixture Structured Group", "buckets": []any{
				map[string]any{"id": "fixture-structured-1", "window": "weekly", "remaining_fraction": 0.91},
				map[string]any{"id": "fixture-structured-2", "window": "5h", "remaining_fraction": 0.72},
				map[string]any{"id": "fixture-structured-3", "window": "weekly", "remaining_fraction": 0.53},
				map[string]any{"id": "fixture-structured-4", "window": "5h", "remaining_fraction": 0.34},
			}},
		}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	s := NewAgyProvider(AgyOptions{Runner: func(context.Context, string, []string, []string) ([]byte, error) {
		return payload, nil
	}}).Snapshot(context.Background())
	if s.Status != protocol.QuotaStatusOK || len(s.Windows) != 4 {
		t.Fatalf("combined structured+response snapshot has %d windows, status %q: %+v", len(s.Windows), s.Status, s)
	}
	wantIDs := []string{"fixture-structured-1", "fixture-structured-2", "fixture-structured-3", "fixture-structured-4"}
	for i, w := range s.Windows {
		if w.Group != "Fixture Structured Group" || w.ID != wantIDs[i] {
			t.Fatalf("window %d = %+v, want structured bucket %q", i, w, wantIDs[i])
		}
	}
}

func TestAgyProviderNonSuccessStatusIsUnavailable(t *testing.T) {
	response := "Synthetic marker\tWeekly used\t42%\t2026-12-27T00:01:02Z"
	for _, status := range []string{"FAILED", "error"} {
		payload, err := json.Marshal(map[string]string{"status": status, "response": response})
		if err != nil {
			t.Fatal(err)
		}
		s := NewAgyProvider(AgyOptions{Runner: func(context.Context, string, []string, []string) ([]byte, error) {
			return payload, nil
		}}).Snapshot(context.Background())
		if s.Status != protocol.QuotaStatusUnavailable || len(s.Windows) != 0 || s.Note == "" {
			t.Fatalf("status %q snapshot = %+v", status, s)
		}
		for _, leaked := range []string{"Synthetic marker", "42%", status} {
			if strings.Contains(s.Note, leaked) {
				t.Fatalf("status %q note leaked raw output %q: %q", status, leaked, s.Note)
			}
		}
	}

	// A failed envelope with structured groups keeps the existing group
	// parsing path rather than throwing those windows away.
	payload, err := json.Marshal(map[string]any{
		"status":   "FAILED",
		"response": response,
		"command": map[string]any{"data": map[string]any{"groups": []any{
			map[string]any{"name": "Fixture Group", "buckets": []any{
				map[string]any{"id": "fixture-weekly", "window": "weekly", "remaining_fraction": 0.5},
			}},
		}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	structured := NewAgyProvider(AgyOptions{Runner: func(context.Context, string, []string, []string) ([]byte, error) {
		return payload, nil
	}}).Snapshot(context.Background())
	if structured.Status != protocol.QuotaStatusOK || len(structured.Windows) != 1 {
		t.Fatalf("failed-status structured snapshot = %+v", structured)
	}
	if structured.Windows[0].ID != "fixture-weekly" {
		t.Fatalf("failed-status structured window = %+v", structured.Windows[0])
	}
}

func quotaBySlot(snapshots []protocol.QuotaSnapshot, slot string) (protocol.QuotaSnapshot, bool) {
	for _, snapshot := range snapshots {
		if snapshot.Slot == slot {
			return snapshot, true
		}
	}
	return protocol.QuotaSnapshot{}, false
}

func waitForQuotaCondition(t *testing.T, timeout time.Duration, what string, cond func() bool) {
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

func TestAggregatorReconfigurePreservesCacheRebindsAndDeletes(t *testing.T) {
	ctx := context.Background()
	alphaProvider := &scriptedProvider{windows: []protocol.QuotaWindow{{Name: "weekly", RemainingPercent: 55}}}
	oldProvider := &scriptedProvider{windows: []protocol.QuotaWindow{{Name: "weekly", RemainingPercent: 20}}}
	goneProvider := &scriptedProvider{windows: []protocol.QuotaWindow{{Name: "weekly", RemainingPercent: 11}}}

	agg := NewAggregator([]Entry{
		{Slot: "alpha", ProviderName: "provider-a", Provider: alphaProvider},
		{Slot: "old", ProviderName: "provider-x", Provider: oldProvider},
		{Slot: "gone", ProviderName: "provider-x", Provider: goneProvider},
	}, AggregatorOptions{Timeout: 200 * time.Millisecond, TTL: time.Minute, RefreshEvery: time.Hour})
	agg.Refresh(ctx)
	before := agg.Snapshot()
	if len(before) != 3 {
		t.Fatalf("initial snapshot = %+v", before)
	}
	beforeAlpha, ok := quotaBySlot(before, "alpha")
	if !ok || beforeAlpha.Status != protocol.QuotaStatusOK || beforeAlpha.Windows[0].RemainingPercent != 55 {
		t.Fatalf("initial alpha snapshot = %+v", beforeAlpha)
	}

	// Hold alpha's next refresh open so the retained cache is observable
	// without racing the background cycle.
	alphaProvider.setMode("block")
	blocked := &scriptedProvider{mode: "block"}
	blockedNew := &scriptedProvider{mode: "block"}

	agg.Reconfigure([]Entry{
		{Slot: "alpha", ProviderName: "provider-a", Provider: alphaProvider},
		{Slot: "old", ProviderName: "provider-b", Provider: blocked},
		{Slot: "beta", ProviderName: "provider-c", Provider: blockedNew},
	})
	start := time.Now()
	after := agg.Snapshot()
	elapsed := time.Since(start)
	if elapsed > 100*time.Millisecond {
		t.Fatalf("Snapshot after Reconfigure blocked for %v", elapsed)
	}
	if len(after) != 3 {
		t.Fatalf("reconfigured snapshot = %+v, want three entries", after)
	}
	if _, found := quotaBySlot(after, "gone"); found {
		t.Fatalf("removed slot is still present: %+v", after)
	}
	afterAlpha, _ := quotaBySlot(after, "alpha")
	if afterAlpha.Status != protocol.QuotaStatusOK || afterAlpha.Windows[0].RemainingPercent != 55 {
		t.Fatalf("unchanged (slot, provider) lost cached alpha: %+v", afterAlpha)
	}
	if afterAlpha.SampledAt != beforeAlpha.SampledAt {
		t.Fatalf("unchanged alpha cache was replaced: %+v -> %+v", beforeAlpha, afterAlpha)
	}
	afterOld, _ := quotaBySlot(after, "old")
	if afterOld.Provider != "provider-b" || afterOld.Status != protocol.QuotaStatusUnavailable ||
		len(afterOld.Windows) != 0 {
		t.Fatalf("changed providerName did not get an honest seed: %+v", afterOld)
	}
	afterBeta, _ := quotaBySlot(after, "beta")
	if afterBeta.Provider != "provider-c" || afterBeta.Status != protocol.QuotaStatusUnavailable ||
		len(afterBeta.Windows) != 0 {
		t.Fatalf("new slot did not get an honest seed: %+v", afterBeta)
	}

	// Reconfigure starts one background refresh cycle without blocking the
	// caller. Both new providers must actually be consulted.
	waitForQuotaCondition(t, 2*time.Second, "reconfigure background refresh", func() bool {
		return blocked.calls.Load() >= 1 && blockedNew.calls.Load() >= 1
	})
}

func TestAggregatorReconfigureRefreshesNewEntriesAndKeepsSnapshotNonBlocking(t *testing.T) {
	agg := NewAggregator(nil, AggregatorOptions{
		Timeout: 100 * time.Millisecond, TTL: time.Minute, RefreshEvery: time.Hour,
	})
	provider := &scriptedProvider{windows: []protocol.QuotaWindow{{Name: "weekly", RemainingPercent: 42}}}
	agg.Reconfigure([]Entry{{Slot: "beta", ProviderName: "provider-b", Provider: provider}})
	waitForQuotaCondition(t, 2*time.Second, "new role quota refresh", func() bool {
		snapshot, ok := quotaBySlot(agg.Snapshot(), "beta")
		return ok && snapshot.Status == protocol.QuotaStatusOK && len(snapshot.Windows) == 1
	})
	refreshed, _ := quotaBySlot(agg.Snapshot(), "beta")
	if refreshed.Windows[0].RemainingPercent != 42 {
		t.Fatalf("reconfigured beta snapshot = %+v", refreshed)
	}

	// Binding an unconfigured placeholder is immediate and honest, while a
	// role without an engine binding simply has no entry to show.
	agg.Reconfigure([]Entry{
		{Slot: "empty", ProviderName: "none-yet", Provider: EmptyProvider{ProviderName: "none-yet"}},
	})
	immediate := agg.Snapshot()
	empty, ok := quotaBySlot(immediate, "empty")
	if !ok || empty.Status != protocol.QuotaStatusUnconfigured || len(empty.Windows) != 0 {
		t.Fatalf("unconfigured seed after Reconfigure = %+v", empty)
	}
	if _, found := quotaBySlot(immediate, "beta"); found {
		t.Fatalf("removed beta still present after Reconfigure: %+v", immediate)
	}

	agg.Reconfigure(nil)
	if got := agg.Snapshot(); len(got) != 0 {
		t.Fatalf("empty role table should have no quota cards: %+v", got)
	}
}

func quotaWriteFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeDeepSeekCredentialsFixture(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "credentials.yaml")
	quotaWriteFixture(t, path, content)
	return path
}

func writeMiniMaxAuthFixture(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "auth.json")
	quotaWriteFixture(t, path, content)
	return path
}

func miniMaxAuthFixture(t *testing.T, records map[string]any) string {
	t.Helper()
	encoded, err := json.Marshal(map[string]any{"records": records})
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func miniMaxSuccessPayload() map[string]any {
	return map[string]any{
		"model_remains": []map[string]any{{
			"end_time":                           1800000000000,
			"weekly_end_time":                    1800000600000,
			"current_interval_remaining_percent": 73.5,
			"current_weekly_remaining_percent":   41.0,
			"current_interval_total_count":       0,
			"current_interval_usage_count":       0,
			"current_weekly_total_count":         0,
			"current_weekly_usage_count":         0,
			"model_name":                         "general",
		}},
		"base_resp": map[string]any{"status_code": 0, "status_msg": "success"},
	}
}

type quotaRoundTripFunc func(*protocol.QuotaHTTPRequest) (*protocol.QuotaHTTPResponse, error)

func (f quotaRoundTripFunc) RoundTrip(
	request *protocol.QuotaHTTPRequest,
) (*protocol.QuotaHTTPResponse, error) {
	return f(request)
}

func TestDeepSeekProviderUsesBearerAndPrefersCNYBalance(t *testing.T) {
	key := "fixture-deepseek-key"
	cnyAmount := "42.50"
	usdAmount := "7.25"
	credentials := "version: 1\nrefs:\n  OTHER: fixture-other\n  DEEPSEEK_API_KEY: \"" + key + "\"\n"
	path := writeDeepSeekCredentialsFixture(t, credentials)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var gotAuth, gotAccept, gotPath string
	srv := httptest.NewServer(quotaHandlerFunc(func(w protocol.QuotaResponseWriter, r *protocol.QuotaHTTPRequest) {
		mu.Lock()
		gotAuth, gotAccept, gotPath = r.Header.Get("Authorization"), r.Header.Get("Accept"), r.URL.Path
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"is_available": true,
			"balance_infos": []map[string]any{
				{"currency": "USD", "total_balance": usdAmount},
				{"currency": "CNY", "total_balance": cnyAmount},
			},
		})
	}))
	defer srv.Close()
	s := NewDeepSeekProvider(DeepSeekOptions{
		CredentialsFile: path,
		Endpoint:        srv.URL + "/user/balance",
		HTTPClient:      srv.Client(),
	}).Snapshot(context.Background())
	if s.Status != protocol.QuotaStatusOK || s.Balance == nil || s.Currency != "CNY" ||
		s.Source != "deepseek-api" || s.Provider != "deepseek" ||
		len(s.Windows) != 0 || s.SampledAt == "" || s.Note != "" {
		t.Fatalf("unexpected deepseek snapshot status=%q note=%q windows=%d", s.Status, s.Note, len(s.Windows))
	}
	wantAmount := 42.5
	if *s.Balance != wantAmount {
		t.Fatal("deepseek snapshot did not keep the expected fixture amount")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatal("deepseek credentials fixture changed")
	}
	mu.Lock()
	auth, accept, pathSeen := gotAuth, gotAccept, gotPath
	mu.Unlock()
	if auth != "Bearer "+key {
		t.Fatal("deepseek request did not carry the fixture key")
	}
	if accept != "application/json" || pathSeen != "/user/balance" {
		t.Fatalf("deepseek request headers/path = %q %q", accept, pathSeen)
	}
}

func TestDeepSeekProviderCredentialVariantsAndFirstCurrencyFallback(t *testing.T) {
	key := "fixture-deepseek-key"
	numericTotal := 19.0
	var mu sync.Mutex
	var auth string
	var requests atomic.Int64
	srv := httptest.NewServer(quotaHandlerFunc(func(w protocol.QuotaResponseWriter, r *protocol.QuotaHTTPRequest) {
		requests.Add(1)
		mu.Lock()
		auth = r.Header.Get("Authorization")
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"is_available": true,
			"balance_infos": []map[string]any{{
				"currency":      "USD",
				"total_balance": numericTotal,
			}},
		})
	}))
	defer srv.Close()
	cases := []struct {
		name             string
		body             string
		wantUnconfigured bool
	}{
		{"unquoted", "refs:\n  DEEPSEEK_API_KEY: " + key + "\n", false},
		{"single quoted with spaces", "refs:\n  DEEPSEEK_API_KEY :  ' " + key + " '  # trailing\n", false},
		{"quoted key and value", "refs:\n  \"DEEPSEEK_API_KEY\": \"" + key + "\"\n", false},
		{"double quoted with spaces", "refs:\n  DEEPSEEK_API_KEY:\t\" " + key + " \"\n", false},
		{"other section only", "records:\n  DEEPSEEK_API_KEY: " + key + "\n", true},
		{"missing key", "refs:\n  OTHER: " + key + "\n", true},
		{"empty value", "refs:\n  DEEPSEEK_API_KEY:\n", true},
		{"null value", "refs:\n  DEEPSEEK_API_KEY: null\n", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeDeepSeekCredentialsFixture(t, tc.body)
			before := requests.Load()
			s := NewDeepSeekProvider(DeepSeekOptions{
				CredentialsFile: path,
				Endpoint:        srv.URL,
				HTTPClient:      srv.Client(),
			}).Snapshot(context.Background())
			if tc.wantUnconfigured {
				if s.Status != protocol.QuotaStatusUnconfigured || s.Balance != nil ||
					s.Currency != "" || len(s.Windows) != 0 || s.Note == "" {
					t.Fatalf("unexpected unconfigured snapshot status=%q note=%q", s.Status, s.Note)
				}
				if requests.Load() != before {
					t.Fatal("unconfigured credentials triggered a request")
				}
				return
			}
			if s.Status != protocol.QuotaStatusOK || s.Balance == nil ||
				*s.Balance != numericTotal || s.Currency != "USD" {
				t.Fatalf("unexpected fallback snapshot status=%q currency=%q note=%q",
					s.Status, s.Currency, s.Note)
			}
			mu.Lock()
			got := auth
			mu.Unlock()
			if got != "Bearer "+key {
				t.Fatal("deepseek credential variant was not sent as the bearer key")
			}
			if requests.Load() != before+1 {
				t.Fatal("configured credential did not trigger exactly one request")
			}
		})
	}
}

func TestDeepSeekProviderMissingOrUnreadableCredentialsIsHonest(t *testing.T) {
	missingPath := filepath.Join(t.TempDir(), "absent.yaml")
	s := NewDeepSeekProvider(DeepSeekOptions{CredentialsFile: missingPath}).Snapshot(context.Background())
	if s.Status != protocol.QuotaStatusUnconfigured || len(s.Windows) != 0 ||
		s.Balance != nil || s.Currency != "" || s.Note == "" {
		t.Fatalf("missing credentials status=%q note=%q", s.Status, s.Note)
	}
	directoryPath := t.TempDir()
	s = NewDeepSeekProvider(DeepSeekOptions{CredentialsFile: directoryPath}).Snapshot(context.Background())
	if s.Status != protocol.QuotaStatusUnavailable || s.Note == "" {
		t.Fatalf("unreadable credentials status=%q note=%q", s.Status, s.Note)
	}
}

func TestDeepSeekProviderHTTPAndDecodeFailuresAreSanitized(t *testing.T) {
	key := "fixture-deepseek-key"
	path := writeDeepSeekCredentialsFixture(t, "refs:\n  DEEPSEEK_API_KEY: \""+key+"\"\n")
	leak := "upstream-secret-body"
	cases := []struct {
		name       string
		status     int
		body       string
		wantInNote string
	}{
		{"unauthorized", quotaTestHTTPUnauthorized, leak, "HTTP 401"},
		{"server error", quotaTestHTTPServerError, leak, "HTTP 500"},
		{"invalid json", quotaTestHTTPOK, "{not-json", "not valid JSON"},
		{"empty balances", quotaTestHTTPOK, `{"is_available":true,"balance_infos":[]}`, "balance information"},
		{"invalid amount", quotaTestHTTPOK, `{"is_available":true,"balance_infos":[{"currency":"CNY","total_balance":"not-a-number"}]}`, "balance information"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(quotaHandlerFunc(func(w protocol.QuotaResponseWriter, r *protocol.QuotaHTTPRequest) {
				if tc.status != quotaTestHTTPOK {
					w.WriteHeader(tc.status)
				}
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			s := NewDeepSeekProvider(DeepSeekOptions{
				CredentialsFile: path,
				Endpoint:        srv.URL,
				HTTPClient:      srv.Client(),
			}).Snapshot(context.Background())
			if s.Status != protocol.QuotaStatusUnavailable || s.Balance != nil ||
				len(s.Windows) != 0 || !strings.Contains(s.Note, tc.wantInNote) {
				t.Fatalf("failure status=%q note=%q", s.Status, s.Note)
			}
			if strings.Contains(s.Note, key) || strings.Contains(s.Note, leak) {
				t.Fatalf("failure note leaked sensitive fixture data: %q", s.Note)
			}
		})
	}
}

func TestDeepSeekProviderNetworkFailureAndTimeoutAreSanitized(t *testing.T) {
	key := "fixture-deepseek-key"
	path := writeDeepSeekCredentialsFixture(t, "refs:\n  DEEPSEEK_API_KEY: \""+key+"\"\n")
	closed := httptest.NewServer(quotaHandlerFunc(func(protocol.QuotaResponseWriter, *protocol.QuotaHTTPRequest) {}))
	endpoint := closed.URL
	client := closed.Client()
	closed.Close()
	s := NewDeepSeekProvider(DeepSeekOptions{
		CredentialsFile: path,
		Endpoint:        endpoint,
		HTTPClient:      client,
	}).Snapshot(context.Background())
	if s.Status != protocol.QuotaStatusUnavailable || s.Note == "" ||
		strings.Contains(s.Note, key) {
		t.Fatalf("network failure status=%q note=%q", s.Status, s.Note)
	}

	release := make(chan struct{})
	srv := httptest.NewServer(quotaHandlerFunc(func(w protocol.QuotaResponseWriter, r *protocol.QuotaHTTPRequest) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer func() {
		close(release)
		srv.Close()
	}()
	start := time.Now()
	s = NewDeepSeekProvider(DeepSeekOptions{
		CredentialsFile: path,
		Endpoint:        srv.URL,
		Timeout:         30 * time.Millisecond,
		HTTPClient:      srv.Client(),
	}).Snapshot(context.Background())
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("deepseek timeout took %v", elapsed)
	}
	if s.Status != protocol.QuotaStatusUnavailable || !strings.Contains(s.Note, "timed out") ||
		strings.Contains(s.Note, key) {
		t.Fatalf("timeout status=%q note=%q", s.Status, s.Note)
	}
}

func TestQuotaSnapshotCurrencyJSONFieldIsOptional(t *testing.T) {
	amount := 3.0
	withCurrency := protocol.QuotaSnapshot{
		Slot: "executor", Provider: "deepseek", Status: protocol.QuotaStatusOK,
		Windows: []protocol.QuotaWindow{}, Balance: &amount, Currency: "CNY",
		Source: "deepseek-api",
	}
	encoded, err := json.Marshal(withCurrency)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"currency":"CNY"`) {
		t.Fatalf("currency was omitted from snapshot JSON: %s", encoded)
	}
	withoutCurrency := protocol.QuotaSnapshot{
		Slot: "executor", Provider: "deepseek", Status: protocol.QuotaStatusUnconfigured,
		Windows: []protocol.QuotaWindow{}, Source: "deepseek-api",
	}
	encoded, err = json.Marshal(withoutCurrency)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), `"currency"`) {
		t.Fatalf("empty currency should stay omitted: %s", encoded)
	}
}

func TestMiniMaxProviderUsesNewestTokenAndGeneralWindows(t *testing.T) {
	olderToken := "fixture-minimax-older-token"
	newerToken := "fixture-minimax-newer-token"
	authContent := miniMaxAuthFixture(t, map[string]any{
		"older": map[string]any{
			"accessToken": olderToken, "expiresAtMs": 1000, "generation": 9,
		},
		"newer": map[string]any{
			"accessToken": newerToken, "expiresAtMs": 2000, "generation": 1,
		},
		"blank": map[string]any{
			"accessToken": "   ", "expiresAtMs": 9999, "generation": 99,
		},
	})
	path := writeMiniMaxAuthFixture(t, authContent)
	intervalEnd := int64(1800000000000)
	weeklyEnd := int64(1800000600000)
	intervalPercent := 73.5
	weeklyPercent := 41.0
	var mu sync.Mutex
	var gotAuth, gotAccept string
	srv := httptest.NewServer(quotaHandlerFunc(func(w protocol.QuotaResponseWriter, r *protocol.QuotaHTTPRequest) {
		mu.Lock()
		gotAuth, gotAccept = r.Header.Get("Authorization"), r.Header.Get("Accept")
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model_remains": []map[string]any{
				{
					"model_name":                         "other",
					"current_interval_remaining_percent": 1.0,
					"current_weekly_remaining_percent":   2.0,
				},
				{
					"model_name":                         "general",
					"end_time":                           intervalEnd,
					"weekly_end_time":                    weeklyEnd,
					"current_interval_remaining_percent": intervalPercent,
					"current_weekly_remaining_percent":   weeklyPercent,
					"current_interval_total_count":       0,
					"current_interval_usage_count":       0,
					"current_weekly_total_count":         0,
					"current_weekly_usage_count":         0,
				},
			},
			"base_resp": map[string]any{"status_code": 0, "status_msg": "success"},
		})
	}))
	defer srv.Close()
	s := NewMiniMaxProvider(MiniMaxOptions{
		AuthFile:   path,
		Endpoint:   srv.URL,
		HTTPClient: srv.Client(),
	}).Snapshot(context.Background())
	if s.Status != protocol.QuotaStatusOK || s.Provider != "minimax" ||
		s.Source != "minimax-api" || len(s.Windows) != 2 ||
		s.Balance != nil || s.Currency != "" || s.SampledAt == "" {
		t.Fatalf("unexpected minimax snapshot status=%q note=%q windows=%d",
			s.Status, s.Note, len(s.Windows))
	}
	wantIntervalReset := time.UnixMilli(intervalEnd).UTC().Format(time.RFC3339)
	wantWeeklyReset := time.UnixMilli(weeklyEnd).UTC().Format(time.RFC3339)
	first, second := s.Windows[0], s.Windows[1]
	if first.Name != "5h" || first.RemainingPercent != intervalPercent ||
		first.ResetsAt != wantIntervalReset {
		t.Fatalf("unexpected minimax interval window: %+v", first)
	}
	if second.Name != "weekly" || second.RemainingPercent != weeklyPercent ||
		second.ResetsAt != wantWeeklyReset {
		t.Fatalf("unexpected minimax weekly window: %+v", second)
	}
	mu.Lock()
	authHeader, accept := gotAuth, gotAccept
	mu.Unlock()
	if authHeader != "Bearer "+newerToken {
		t.Fatal("minimax request did not carry the newest fixture token")
	}
	if accept != "application/json" {
		t.Fatalf("minimax Accept = %q", accept)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != authContent {
		t.Fatal("minimax auth fixture changed")
	}
}

func TestMiniMaxProviderTokenSelectionUsesExpiryThenGeneration(t *testing.T) {
	tokenA := "fixture-minimax-token-a"
	tokenB := "fixture-minimax-token-b"
	tokenC := "fixture-minimax-token-c"
	cases := []struct {
		name    string
		records map[string]any
		want    string
	}{
		{
			"expiry wins over generation",
			map[string]any{
				"a": map[string]any{"accessToken": tokenA, "expiresAtMs": 1000, "generation": 90},
				"b": map[string]any{"accessToken": tokenB, "expiresAtMs": 2000, "generation": 1},
			},
			tokenB,
		},
		{
			"generation breaks equal expiry",
			map[string]any{
				"a": map[string]any{"accessToken": tokenA, "expiresAtMs": 3000, "generation": 4},
				"c": map[string]any{"accessToken": tokenC, "expiresAtMs": 3000, "generation": 8},
			},
			tokenC,
		},
		{
			"generation fallback without expiry",
			map[string]any{
				"a": map[string]any{"accessToken": tokenA, "generation": 3},
				"c": map[string]any{"accessToken": tokenC, "generation": 11},
			},
			tokenC,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeMiniMaxAuthFixture(t, miniMaxAuthFixture(t, tc.records))
			var mu sync.Mutex
			var authHeader string
			srv := httptest.NewServer(quotaHandlerFunc(func(w protocol.QuotaResponseWriter, r *protocol.QuotaHTTPRequest) {
				mu.Lock()
				authHeader = r.Header.Get("Authorization")
				mu.Unlock()
				_ = json.NewEncoder(w).Encode(miniMaxSuccessPayload())
			}))
			defer srv.Close()
			s := NewMiniMaxProvider(MiniMaxOptions{
				AuthFile: path, Endpoint: srv.URL, HTTPClient: srv.Client(),
			}).Snapshot(context.Background())
			if s.Status != protocol.QuotaStatusOK || len(s.Windows) != 2 {
				t.Fatalf("token selection snapshot status=%q note=%q", s.Status, s.Note)
			}
			mu.Lock()
			got := authHeader
			mu.Unlock()
			if got != "Bearer "+tc.want {
				t.Fatal("minimax request did not carry the expected fixture token")
			}
		})
	}
}

func TestMiniMaxProviderFallsBackToCountsClampsAndOmitsUnknownWindows(t *testing.T) {
	token := "fixture-minimax-token"
	path := writeMiniMaxAuthFixture(t, miniMaxAuthFixture(t, map[string]any{
		"one": map[string]any{"accessToken": token, "expiresAtMs": 2000, "generation": 1},
	}))
	cases := []struct {
		name       string
		entry      map[string]any
		wantStatus string
		wantNames  []string
		wantPcts   []float64
	}{
		{
			name: "count fallback",
			entry: map[string]any{
				"model_name":                   "general",
				"current_interval_total_count": 200,
				"current_interval_usage_count": 50,
				"current_weekly_total_count":   100,
				"current_weekly_usage_count":   80,
				"end_time":                     0,
				"weekly_end_time":              0,
			},
			wantStatus: protocol.QuotaStatusOK,
			wantNames:  []string{"5h", "weekly"},
			wantPcts:   []float64{75, 20},
		},
		{
			name: "percent clamp",
			entry: map[string]any{
				"model_name":                         "general",
				"current_interval_remaining_percent": 150.0,
				"current_weekly_remaining_percent":   -12.5,
			},
			wantStatus: protocol.QuotaStatusOK,
			wantNames:  []string{"5h", "weekly"},
			wantPcts:   []float64{100, 0},
		},
		{
			name: "zero percent is preserved",
			entry: map[string]any{
				"model_name":                         "general",
				"current_interval_remaining_percent": 0.0,
				"current_interval_total_count":       100,
				"current_interval_usage_count":       0,
				"current_weekly_remaining_percent":   nil,
				"current_weekly_total_count":         100,
				"current_weekly_usage_count":         0,
			},
			wantStatus: protocol.QuotaStatusOK,
			wantNames:  []string{"5h", "weekly"},
			wantPcts:   []float64{0, 100},
		},
		{
			name: "first entry fallback",
			entry: map[string]any{
				"model_name":                         "other",
				"current_interval_remaining_percent": 55.0,
			},
			wantStatus: protocol.QuotaStatusOK,
			wantNames:  []string{"5h"},
			wantPcts:   []float64{55},
		},
		{
			name: "no remaining information",
			entry: map[string]any{
				"model_name":                   "general",
				"current_interval_total_count": 0,
				"current_weekly_total_count":   0,
			},
			wantStatus: protocol.QuotaStatusUnavailable,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload := map[string]any{
				"model_remains": []map[string]any{tc.entry},
				"base_resp":     map[string]any{"status_code": 0, "status_msg": "success"},
			}
			srv := httptest.NewServer(quotaHandlerFunc(func(w protocol.QuotaResponseWriter, r *protocol.QuotaHTTPRequest) {
				_ = json.NewEncoder(w).Encode(payload)
			}))
			defer srv.Close()
			s := NewMiniMaxProvider(MiniMaxOptions{
				AuthFile: path, Endpoint: srv.URL, HTTPClient: srv.Client(),
			}).Snapshot(context.Background())
			if s.Status != tc.wantStatus {
				t.Fatalf("window fallback status=%q note=%q", s.Status, s.Note)
			}
			if len(s.Windows) != len(tc.wantNames) {
				t.Fatalf("window fallback count=%d want=%d note=%q",
					len(s.Windows), len(tc.wantNames), s.Note)
			}
			for i, name := range tc.wantNames {
				if s.Windows[i].Name != name || s.Windows[i].RemainingPercent != tc.wantPcts[i] {
					t.Fatalf("window fallback entry=%d name=%q pct=%v",
						i, s.Windows[i].Name, s.Windows[i].RemainingPercent)
				}
			}
			if tc.name == "count fallback" {
				for _, window := range s.Windows {
					if window.ResetsAt != "" {
						t.Fatalf("zero reset time should stay empty: %+v", window)
					}
				}
			}
		})
	}
}

func TestMiniMaxProviderRejectsNonZeroBaseResponseAndMissingStatus(t *testing.T) {
	token := "fixture-minimax-token"
	path := writeMiniMaxAuthFixture(t, miniMaxAuthFixture(t, map[string]any{
		"one": map[string]any{"accessToken": token, "expiresAtMs": 2000, "generation": 1},
	}))
	cases := []struct {
		name       string
		payload    map[string]any
		wantInNote string
	}{
		{
			"login expired",
			map[string]any{
				"base_resp": map[string]any{
					"status_code": 1004, "status_msg": token + " upstream-secret",
				},
			},
			"login expired",
		},
		{
			"numeric error",
			map[string]any{
				"base_resp": map[string]any{
					"status_code": 1001, "status_msg": "upstream-secret",
				},
			},
			"error status 1001",
		},
		{"missing base response", map[string]any{"model_remains": []any{}}, "status code"},
		{
			"missing status code",
			map[string]any{"base_resp": map[string]any{"status_msg": "success"}},
			"status code",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(quotaHandlerFunc(func(w protocol.QuotaResponseWriter, r *protocol.QuotaHTTPRequest) {
				_ = json.NewEncoder(w).Encode(tc.payload)
			}))
			defer srv.Close()
			s := NewMiniMaxProvider(MiniMaxOptions{
				AuthFile: path, Endpoint: srv.URL, HTTPClient: srv.Client(),
			}).Snapshot(context.Background())
			if s.Status != protocol.QuotaStatusUnavailable || len(s.Windows) != 0 ||
				!strings.Contains(s.Note, tc.wantInNote) {
				t.Fatalf("base response failure status=%q note=%q", s.Status, s.Note)
			}
			if strings.Contains(s.Note, token) || strings.Contains(s.Note, "upstream-secret") {
				t.Fatalf("base response failure note leaked sensitive fixture data: %q", s.Note)
			}
		})
	}
}

func TestMiniMaxProviderMissingOrTokenlessAuthIsUnconfigured(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "auth.json")
	s := NewMiniMaxProvider(MiniMaxOptions{AuthFile: missing}).Snapshot(context.Background())
	if s.Status != protocol.QuotaStatusUnconfigured || len(s.Windows) != 0 ||
		s.Balance != nil || s.Note == "" {
		t.Fatalf("missing auth status=%q note=%q", s.Status, s.Note)
	}
	tokenless := writeMiniMaxAuthFixture(t, miniMaxAuthFixture(t, map[string]any{
		"one": map[string]any{"accessToken": "   ", "expiresAtMs": 2000},
		"two": map[string]any{"generation": 3},
	}))
	s = NewMiniMaxProvider(MiniMaxOptions{AuthFile: tokenless}).Snapshot(context.Background())
	if s.Status != protocol.QuotaStatusUnconfigured || len(s.Windows) != 0 || s.Note == "" {
		t.Fatalf("tokenless auth status=%q note=%q", s.Status, s.Note)
	}
	malformed := writeMiniMaxAuthFixture(t, `{"records":`)
	s = NewMiniMaxProvider(MiniMaxOptions{AuthFile: malformed}).Snapshot(context.Background())
	if s.Status != protocol.QuotaStatusUnavailable ||
		!strings.Contains(s.Note, "not valid JSON") {
		t.Fatalf("malformed auth status=%q note=%q", s.Status, s.Note)
	}
}

func TestMiniMaxProviderHTTPAndDecodeFailuresAreSanitized(t *testing.T) {
	token := "fixture-minimax-token"
	path := writeMiniMaxAuthFixture(t, miniMaxAuthFixture(t, map[string]any{
		"one": map[string]any{"accessToken": token, "expiresAtMs": 2000},
	}))
	cases := []struct {
		name       string
		status     int
		body       string
		wantInNote string
	}{
		{"unauthorized", quotaTestHTTPUnauthorized, token + " upstream-secret", "HTTP 401"},
		{"invalid json", quotaTestHTTPOK, "{not-json", "not valid JSON"},
		{
			"empty models",
			quotaTestHTTPOK,
			`{"base_resp":{"status_code":0,"status_msg":"success"},"model_remains":[]}`,
			"no quota windows",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(quotaHandlerFunc(func(w protocol.QuotaResponseWriter, r *protocol.QuotaHTTPRequest) {
				if tc.status != quotaTestHTTPOK {
					w.WriteHeader(tc.status)
				}
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			s := NewMiniMaxProvider(MiniMaxOptions{
				AuthFile: path, Endpoint: srv.URL, HTTPClient: srv.Client(),
			}).Snapshot(context.Background())
			if s.Status != protocol.QuotaStatusUnavailable || len(s.Windows) != 0 ||
				!strings.Contains(s.Note, tc.wantInNote) {
				t.Fatalf("http failure status=%q note=%q", s.Status, s.Note)
			}
			if strings.Contains(s.Note, token) || strings.Contains(s.Note, "upstream-secret") {
				t.Fatalf("http failure note leaked sensitive fixture data: %q", s.Note)
			}
		})
	}
}

func TestMiniMaxProviderDefaultsChooseRegionAuthAndEndpoint(t *testing.T) {
	cnToken := "fixture-minimax-cn-token"
	globalToken := "fixture-minimax-global-token"
	cases := []struct {
		name        string
		writeCN     bool
		writeGlobal bool
		wantToken   string
		wantHost    string
	}{
		{"cn preferred when both exist", true, true, cnToken, "api.minimaxi.com"},
		{"global fallback when cn absent", false, true, globalToken, "api.minimax.io"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			cnPath := filepath.Join(home, ".minimax", "auth", "prod", "cn", "mcode-public", "auth.json")
			globalPath := filepath.Join(home, ".minimax", "auth", "prod", "global", "mcode-public", "auth.json")
			if tc.writeCN {
				quotaWriteFixture(t, cnPath, miniMaxAuthFixture(t, map[string]any{
					"cn": map[string]any{"accessToken": cnToken, "expiresAtMs": 2000},
				}))
			}
			if tc.writeGlobal {
				quotaWriteFixture(t, globalPath, miniMaxAuthFixture(t, map[string]any{
					"global": map[string]any{"accessToken": globalToken, "expiresAtMs": 2000},
				}))
			}
			var mu sync.Mutex
			var gotHost, gotAuth, gotPath string
			srv := httptest.NewServer(quotaHandlerFunc(func(w protocol.QuotaResponseWriter, r *protocol.QuotaHTTPRequest) {
				mu.Lock()
				gotAuth = r.Header.Get("Authorization")
				mu.Unlock()
				_ = json.NewEncoder(w).Encode(miniMaxSuccessPayload())
			}))
			defer srv.Close()
			targetHost := strings.TrimPrefix(srv.URL, "http://")
			client := protocol.NewQuotaHTTPClient()
			client.Transport = quotaRoundTripFunc(func(req *protocol.QuotaHTTPRequest) (*protocol.QuotaHTTPResponse, error) {
				mu.Lock()
				gotHost, gotPath = req.URL.Host, req.URL.Path
				mu.Unlock()
				clone := req.Clone(req.Context())
				clone.URL.Scheme = "http"
				clone.URL.Host = targetHost
				return protocol.QuotaDefaultTransport().RoundTrip(clone)
			})
			s := NewMiniMaxProvider(MiniMaxOptions{HTTPClient: client}).Snapshot(context.Background())
			if s.Status != protocol.QuotaStatusOK || len(s.Windows) != 2 {
				t.Fatalf("default auth snapshot status=%q note=%q", s.Status, s.Note)
			}
			mu.Lock()
			host, authHeader, path := gotHost, gotAuth, gotPath
			mu.Unlock()
			if host != tc.wantHost {
				t.Fatalf("default minimax endpoint host=%q want=%q", host, tc.wantHost)
			}
			if path != "/v1/api/openplatform/coding_plan/remains" {
				t.Fatalf("default minimax endpoint path=%q", path)
			}
			if authHeader != "Bearer "+tc.wantToken {
				t.Fatal("minimax request did not carry the regional fixture token")
			}
		})
	}
}
