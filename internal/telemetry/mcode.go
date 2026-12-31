package telemetry

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"pigeon/internal/protocol"
)

// MCodeOptions configures the read-only MiniMax Code messages scanner.
// When Dir or ConfigFile is empty the documented default under the user's
// home directory is used. It also serves provider_kind "m4".
type MCodeOptions struct {
	Dir          string
	ConfigFile   string
	MaxFiles     int
	MaxScanBytes int64
}

// MCodeProvider reads message.usage, message.tokensBefore and
// message.role == "compactionSummary" from the newest valid messages.jsonl.
type MCodeProvider struct {
	dir        string
	configFile string
	maxFiles   int
	maxBytes   int64
}

func NewMCodeProvider(opts MCodeOptions) *MCodeProvider {
	dir := strings.TrimSpace(opts.Dir)
	if dir == "" {
		dir = defaultHomePath(".minimax", "v2", "sessions")
	}
	config := strings.TrimSpace(opts.ConfigFile)
	if config == "" {
		config = defaultHomePath(".minimax", "config.yaml")
	}
	maxFiles := opts.MaxFiles
	if maxFiles <= 0 {
		maxFiles = defaultMaxCandidates
	}
	maxBytes := opts.MaxScanBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxScanBytes
	}
	return &MCodeProvider{dir: dir, configFile: config, maxFiles: maxFiles, maxBytes: maxBytes}
}

func (p *MCodeProvider) Snapshot(ctx context.Context) protocol.SessionTelemetry {
	if ctx.Err() != nil {
		return protocol.SessionTelemetry{
			Provider: "mcode", Status: protocol.TelemetryStatusUnavailable,
			HealthTier: protocol.HealthTierUnknown, Source: "mcode messages usage scan",
			SampledAt: nowRFC3339(), Note: "mcode messages scan timed out",
		}
	}
	if p.dir == "" {
		return protocol.SessionTelemetry{
			Provider: "mcode", Status: protocol.TelemetryStatusUnavailable,
			HealthTier: protocol.HealthTierUnknown, Source: "mcode messages usage scan",
			SampledAt: nowRFC3339(), Note: "mcode sessions directory is unavailable",
		}
	}
	candidates := limitCandidates(
		walkCandidates(p.dir, func(name string) bool { return name == "messages.jsonl" }),
		p.maxFiles,
	)
	return p.snapshotFromCandidates(ctx, candidates, "no readable mcode messages log was found")
}

// SnapshotForSession evaluates only messages.jsonl files whose parent session
// directory carries the requested native reference (or a uniquely matching
// short reference).
func (p *MCodeProvider) SnapshotForSession(ctx context.Context, sessionID string) protocol.SessionTelemetry {
	candidates := walkCandidates(p.dir, func(name string) bool { return name == "messages.jsonl" })
	filtered := make([]candidateFile, 0, len(candidates))
	for _, candidate := range candidates {
		if candidateMatchesSession(filepath.Base(filepath.Dir(candidate.path)), sessionID) {
			filtered = append(filtered, candidate)
		}
	}
	filtered = filterSessionCandidates(filtered, sessionID, func(candidate candidateFile) string {
		return filepath.Base(filepath.Dir(candidate.path))
	})
	return p.snapshotFromCandidates(ctx, limitCandidates(filtered, p.maxFiles),
		"no readable mcode messages log matched this session")
}

func (p *MCodeProvider) snapshotFromCandidates(ctx context.Context, candidates []candidateFile, missingNote string) protocol.SessionTelemetry {
	base := protocol.SessionTelemetry{
		Provider: "mcode", Status: protocol.TelemetryStatusUnavailable,
		HealthTier: protocol.HealthTierUnknown, Source: "mcode messages usage scan",
		SampledAt: nowRFC3339(),
	}
	if ctx.Err() != nil {
		base.Note = "mcode messages scan timed out"
		return base
	}
	if p.dir == "" {
		base.Note = "mcode sessions directory is unavailable"
		return base
	}
	scanned := 0
	for _, candidate := range candidates {
		scanned++
		if ctx.Err() != nil {
			base.Note = "mcode messages scan timed out"
			return base
		}
		f, err := os.Open(candidate.path)
		if err != nil {
			continue
		}
		state := &mcodeState{}
		scanJSONLines(ctx, f, p.maxBytes, func(line []byte) {
			state.addLine(line)
		})
		_ = f.Close()
		if ctx.Err() != nil {
			base.Note = "mcode messages scan timed out"
			return base
		}
		if state.records == 0 {
			continue
		}
		out := base
		out.Status = protocol.TelemetryStatusOK
		out.ActiveSessionsScanned = scanned
		out.NativeRef = shortUUIDRef(filepath.Base(filepath.Dir(candidate.path)))
		out.InputTokens = state.input
		out.OutputTokens = state.output
		out.CacheReadTokens = state.cacheRead
		out.TotalTokens = state.total
		out.ContextUsedTokens = state.contextUsed
		out.ContextWindow = readMcodeContextWindow(p.configFile)
		out.ContextUsedPercent = nil
		if out.ContextWindow > 0 && state.hasContext {
			out.ContextUsedPercent = percentOf(state.contextUsed, out.ContextWindow)
		}
		out.CompactionCount = state.compactions
		out.LastCompactedAt = state.lastCompacted
		applyHealth(&out)
		return out
	}
	base.Note = missingNote
	return base
}

type mcodeState struct {
	records       int
	compactions   int
	lastCompacted string
	input         int64
	output        int64
	cacheRead     int64
	total         int64
	contextUsed   int64
	hasContext    bool
}

func (s *mcodeState) addLine(line []byte) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(line, &top); err != nil || len(top) == 0 {
		return
	}
	message := top
	if raw, ok := lookupRaw(top, "message"); ok {
		var nested map[string]json.RawMessage
		if json.Unmarshal(raw, &nested) == nil && len(nested) > 0 {
			message = nested
		}
	}
	role := ""
	if raw, ok := lookupRaw(message, "role"); ok {
		role = strings.TrimSpace(rawString(raw))
	}
	if role == "" {
		if _, hasUsage := lookupRaw(message, "usage"); !hasUsage {
			return
		}
	}
	s.records++
	if role == "compactionSummary" {
		s.compactions++
		if at := firstTimeValue(message, "timestamp", "time", "created_at"); at != "" {
			s.lastCompacted = at
		} else if at := firstTimeValue(top, "timestamp", "time"); at != "" {
			s.lastCompacted = at
		}
	}
	if raw, ok := lookupRaw(message, "usage"); ok {
		if usage, ok := parseUsageCounts(raw); ok {
			s.input += usage.Input
			s.output += usage.Output
			s.cacheRead += usage.CacheRead
			s.total += usage.effectiveTotal()
			if used := usage.Input + usage.CacheRead + usage.CacheWrite; used > 0 {
				s.contextUsed = used
				s.hasContext = true
			}
		}
	}
	if role == "compactionSummary" {
		if tokensBefore, ok := lookupInt(message, "tokensbefore"); ok && tokensBefore > 0 {
			s.contextUsed = tokensBefore
			s.hasContext = true
		}
	}
}

// readMcodeContextWindow line-parses the documented defaultModelContextWindow
// key. No YAML library is introduced. A missing or malformed value means the
// window is unknown (0), never a fabricated default.
func readMcodeContextWindow(path string) int64 {
	if strings.TrimSpace(path) == "" {
		return 0
	}
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		key, value, found := strings.Cut(line, ":")
		if !found || strings.TrimSpace(key) != "defaultModelContextWindow" {
			continue
		}
		value = strings.TrimSpace(value)
		if comment := strings.Index(value, "#"); comment >= 0 {
			value = strings.TrimSpace(value[:comment])
		}
		value = strings.Trim(value, `"'`)
		value = strings.ReplaceAll(value, "_", "")
		value = strings.ReplaceAll(value, ",", "")
		if window, ok := parseDecimalWindow(value); ok && window > 0 {
			return window
		}
	}
	return 0
}

func parseDecimalWindow(value string) (int64, bool) {
	if value == "" {
		return 0, false
	}
	var window int64
	for _, r := range value {
		if r < '0' || r > '9' {
			return 0, false
		}
		window = window*10 + int64(r-'0')
		if window > 1<<50 {
			return 0, false
		}
	}
	return window, true
}
