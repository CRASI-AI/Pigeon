package quota

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pigeon/internal/protocol"
)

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
