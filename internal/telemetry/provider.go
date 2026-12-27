// Package telemetry contains read-only, best-effort local usage readers for
// the four Harness families. It never writes files, mutates the environment,
// reads credentials or exposes chat content. The Aggregator keeps HTTP
// requests on a pure in-memory cache; only its background refresh path may
// touch the filesystem or stream a compressed session log.
package telemetry

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"pigeon/internal/protocol"
)

const (
	defaultMaxScanBytes       int64 = 32 << 20
	defaultDSHDecompressLimit int64 = 64 << 20
	defaultMaxCandidates            = 8
)

// Provider is the only interface a telemetry source implements. Snapshot is
// called from the Aggregator's background refresh only; the HTTP request path
// reads the cached result instead.
type Provider interface {
	Snapshot(ctx context.Context) protocol.SessionTelemetry
}

// sessionSnapshotter is an optional helper implemented by concrete readers.
// Provider stays intentionally single-method so the background Aggregator and
// the existing zero-argument global contract are unchanged.
type sessionSnapshotter interface {
	SnapshotForSession(ctx context.Context, sessionID string) protocol.SessionTelemetry
}

func canonicalTelemetryProvider(name string) string {
	value := strings.ToLower(strings.TrimSpace(name))
	switch value {
	case "dsf":
		return "dsh"
	case "m4":
		return "mcode"
	case "antigravity":
		return "agy"
	default:
		return value
	}
}

func candidateMatchesSession(text, sessionID string) bool {
	id := strings.ToLower(strings.TrimSpace(sessionID))
	if id == "" {
		return false
	}
	haystack := strings.ToLower(text)
	if strings.Contains(haystack, id) {
		return true
	}
	short := strings.ToLower(shortUUIDRef(sessionID))
	return len(short) >= 6 && strings.Contains(haystack, short)
}

// SnapshotForSession attempts a read-only sample for one known native session
// reference. It uses the same bounded timeout as a background refresh and
// never mutates the cache used by Snapshot(). The boolean reports whether a
// matching telemetry provider entry was actually called.
func (a *Aggregator) SnapshotForSession(ctx context.Context, providerName, sessionID string) (protocol.SessionTelemetry, bool) {
	want := canonicalTelemetryProvider(providerName)
	if want == "" || strings.TrimSpace(sessionID) == "" {
		return protocol.SessionTelemetry{}, false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	a.mu.RLock()
	entries := append([]aggregatorEntry(nil), a.entries...)
	timeout := a.timeout
	now := a.now()
	a.mu.RUnlock()
	for _, entry := range entries {
		if canonicalTelemetryProvider(entry.providerName) != want {
			continue
		}
		source, ok := entry.provider.(sessionSnapshotter)
		if !ok {
			continue
		}
		if timeout <= 0 {
			timeout = defaultRefreshTimeout
		}
		if timeout > maxRefreshTimeout {
			timeout = maxRefreshTimeout
		}
		cctx, cancel := context.WithTimeout(ctx, timeout)
		resultCh := make(chan protocol.SessionTelemetry, 1)
		go func() {
			resultCh <- source.SnapshotForSession(cctx, sessionID)
		}()
		var fresh protocol.SessionTelemetry
		select {
		case fresh = <-resultCh:
		case <-cctx.Done():
			fresh = protocol.SessionTelemetry{
				Provider: entry.providerName, Status: protocol.TelemetryStatusUnavailable,
				HealthTier: protocol.HealthTierUnknown, Source: entry.providerName,
				Note: "session telemetry timed out",
			}
		}
		cancel()
		if fresh.Slot == "" {
			fresh.Slot = entry.slot
		}
		if fresh.Provider == "" {
			fresh.Provider = entry.providerName
		}
		if fresh.Source == "" {
			fresh.Source = entry.providerName
		}
		if fresh.SampledAt == "" {
			fresh.SampledAt = now.UTC().Format(time.RFC3339)
		}
		applyHealth(&fresh)
		return fresh, true
	}
	return protocol.SessionTelemetry{}, false
}

// EmptyProvider is an honest placeholder for role engines without a local
// telemetry reader. It never invents context usage or compaction counts.
type EmptyProvider struct {
	ProviderName string
	Note         string
}

func (p EmptyProvider) Snapshot(context.Context) protocol.SessionTelemetry {
	name := strings.TrimSpace(p.ProviderName)
	if name == "" {
		name = "unknown"
	}
	note := strings.TrimSpace(p.Note)
	if note == "" {
		note = "local telemetry for this engine is not integrated"
	}
	return protocol.SessionTelemetry{
		Provider:   name,
		Status:     protocol.TelemetryStatusUnconfigured,
		HealthTier: protocol.HealthTierUnknown,
		Source:     name,
		SampledAt:  time.Now().UTC().Format(time.RFC3339),
		Note:       note,
	}
}

// unconfigured lets the aggregator seed this placeholder without calling a
// real source synchronously.
func (EmptyProvider) unconfigured() bool { return true }

type candidateFile struct {
	path string
	mod  time.Time
	size int64
}

func sortCandidates(files []candidateFile) {
	sort.SliceStable(files, func(i, j int) bool {
		if files[i].mod.Equal(files[j].mod) {
			return files[i].path > files[j].path
		}
		return files[i].mod.After(files[j].mod)
	})
}

func limitCandidates(files []candidateFile, max int) []candidateFile {
	if max <= 0 {
		max = defaultMaxCandidates
	}
	if len(files) > max {
		return files[:max]
	}
	return files
}

// walkCandidates collects regular, non-empty files below root whose base
// name is accepted by match. It only stats directory entries; file contents
// are opened later by the individual providers.
func walkCandidates(root string, match func(name string) bool) []candidateFile {
	if strings.TrimSpace(root) == "" {
		return nil
	}
	var out []candidateFile
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if !match(d.Name()) {
			return nil
		}
		info, infoErr := d.Info()
		if infoErr != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return nil
		}
		out = append(out, candidateFile{path: path, mod: info.ModTime(), size: info.Size()})
		return nil
	})
	sortCandidates(out)
	return out
}

func defaultHomePath(parts ...string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	all := append([]string{home}, parts...)
	return filepath.Join(all...)
}

func nowRFC3339() string { return time.Now().UTC().Format(time.RFC3339) }

// applyHealth keeps the tier/reason pair mechanically consistent with the
// current status, compaction count and context occupancy.
func applyHealth(s *protocol.SessionTelemetry) {
	tier, reason := protocol.EvaluateTelemetryHealth(s.Status, s.CompactionCount, s.ContextUsedPercent)
	s.HealthTier = tier
	s.HealthReason = reason
}

func percentOf(used, window int64) *float64 {
	if window <= 0 {
		return nil
	}
	value := float64(used) / float64(window) * 100
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return nil
	}
	if value < 0 {
		value = 0
	}
	value = math.Round(value*100) / 100
	return &value
}

// scanJSONLines feeds each non-empty line to fn, bounded by limit bytes.
// A half-written trailing line is simply passed to fn, whose JSON decoder
// ignores it. It returns false when the context was cancelled.
func scanJSONLines(ctx context.Context, r io.Reader, limit int64, fn func(line []byte)) bool {
	if limit <= 0 {
		limit = defaultMaxScanBytes
	}
	br := bufio.NewReaderSize(io.LimitReader(r, limit), 64*1024)
	for {
		if ctx.Err() != nil {
			return false
		}
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			line = bytes.TrimSpace(line)
			if len(line) > 0 {
				fn(line)
			}
		}
		if err != nil {
			return ctx.Err() == nil
		}
	}
}

func rawString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	return ""
}

func jsonInt64(raw json.RawMessage) (int64, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	text := strings.TrimSpace(string(raw))
	if text == "" || text == "null" {
		return 0, false
	}
	if text[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return 0, false
		}
		n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
		return n, err == nil
	}
	if n, err := strconv.ParseInt(text, 10, 64); err == nil {
		return n, true
	}
	var f float64
	if err := json.Unmarshal(raw, &f); err == nil {
		return int64(f), true
	}
	return 0, false
}

func normalizedJSONKey(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

func lookupInt(m map[string]json.RawMessage, names ...string) (int64, bool) {
	for _, name := range names {
		for k, raw := range m {
			if normalizedJSONKey(k) == name {
				if v, ok := jsonInt64(raw); ok {
					return v, true
				}
			}
		}
	}
	return 0, false
}

func lookupRaw(m map[string]json.RawMessage, names ...string) (json.RawMessage, bool) {
	for _, name := range names {
		normalized := normalizedJSONKey(name)
		for k, raw := range m {
			if normalizedJSONKey(k) == normalized {
				return raw, true
			}
		}
	}
	return nil, false
}

type usageCounts struct {
	Input      int64
	Output     int64
	CacheRead  int64
	CacheWrite int64
	Total      int64
	Has        bool
}

func (u usageCounts) effectiveTotal() int64 {
	if u.Total > 0 {
		return u.Total
	}
	return u.Input + u.Output + u.CacheRead + u.CacheWrite
}

// parseUsageCounts accepts the snake_case and camelCase spellings used by the
// harnesses. Unknown fields are ignored.
func parseUsageCounts(raw json.RawMessage) (usageCounts, bool) {
	if len(raw) == 0 {
		return usageCounts{}, false
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil || len(m) == 0 {
		return usageCounts{}, false
	}
	var u usageCounts
	var found bool
	if v, ok := lookupInt(m, "inputtokens", "prompttokens", "input"); ok {
		u.Input, found = v, true
	}
	if v, ok := lookupInt(m, "outputtokens", "completiontokens", "output"); ok {
		u.Output, found = v, true
	}
	if v, ok := lookupInt(m, "cachereadtokens", "cachedinputtokens", "cacheread", "cachereadinputtokens"); ok {
		u.CacheRead, found = v, true
	}
	if v, ok := lookupInt(m, "cachewritetokens", "cachewrite", "cachecreationinputtokens", "cachewriteinputtokens"); ok {
		u.CacheWrite, found = v, true
	}
	if v, ok := lookupInt(m, "totaltokens", "totaltoken", "total"); ok {
		u.Total, found = v, true
	}
	u.Has = found
	return u, found
}

func epochValueToRFC3339(v int64) string {
	if v <= 0 {
		return ""
	}
	switch {
	case v >= 1e15:
		return time.Unix(0, v).UTC().Format(time.RFC3339)
	case v >= 1e12:
		return time.UnixMilli(v).UTC().Format(time.RFC3339)
	default:
		return time.Unix(v, 0).UTC().Format(time.RFC3339)
	}
}

func jsonTimeString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	if s := rawString(raw); s != "" {
		s = strings.TrimSpace(s)
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return epochValueToRFC3339(n)
		}
		return ""
	}
	if n, ok := jsonInt64(raw); ok {
		return epochValueToRFC3339(n)
	}
	return ""
}

func firstTimeValue(m map[string]json.RawMessage, keys ...string) string {
	for _, key := range keys {
		for k, raw := range m {
			if normalizedJSONKey(k) == normalizedJSONKey(key) {
				if value := jsonTimeString(raw); value != "" {
					return value
				}
			}
		}
	}
	return ""
}

func shortUUIDRef(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	value = strings.TrimSuffix(value, ".jsonl")
	value = strings.TrimSuffix(value, ".zstd")
	// Prefer the last UUID-shaped run in a filename or directory name.
	parts := strings.Split(value, "-")
	for i := len(parts) - 1; i >= 4; i-- {
		candidate := strings.Join(parts[i-4:i+1], "-")
		if isUUID(candidate) {
			return candidate[:8]
		}
	}
	// Fallback: a short, path-free suffix is enough to correlate snapshots.
	clean := strings.Trim(value, "-_ .")
	if len(clean) > 12 {
		clean = clean[len(clean)-12:]
	}
	return clean
}

func isUUID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for i, r := range value {
		switch i {
		case 8, 13, 18, 23:
			if r != '-' {
				return false
			}
		default:
			if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
				return false
			}
		}
	}
	return true
}
