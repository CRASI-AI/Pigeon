package telemetry

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"pigeon/internal/protocol"
)

// CodexOptions configures the read-only Codex rollout scanner. When Dir is
// empty the default ~/.codex/sessions root is used.
type CodexOptions struct {
	Dir          string
	MaxFiles     int
	MaxScanBytes int64
}

// CodexProvider reads token usage and explicit top-level `compacted` entries
// from the newest valid rollout JSONL. It opens files read-only.
type CodexProvider struct {
	dir      string
	maxFiles int
	maxBytes int64
}

func NewCodexProvider(opts CodexOptions) *CodexProvider {
	dir := strings.TrimSpace(opts.Dir)
	if dir == "" {
		dir = defaultHomePath(".codex", "sessions")
	}
	maxFiles := opts.MaxFiles
	if maxFiles <= 0 {
		maxFiles = defaultMaxCandidates
	}
	maxBytes := opts.MaxScanBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxScanBytes
	}
	return &CodexProvider{dir: dir, maxFiles: maxFiles, maxBytes: maxBytes}
}

func (p *CodexProvider) Snapshot(ctx context.Context) protocol.SessionTelemetry {
	if ctx.Err() != nil {
		return protocol.SessionTelemetry{
			Provider: "codex", Status: protocol.TelemetryStatusUnavailable,
			HealthTier: protocol.HealthTierUnknown, Source: "codex rollout token_count scan",
			SampledAt: nowRFC3339(), Note: "codex rollout scan timed out",
		}
	}
	candidates := limitCandidates(
		walkCandidates(p.dir, func(name string) bool {
			return strings.HasPrefix(name, "rollout-") && strings.HasSuffix(name, ".jsonl")
		}),
		p.maxFiles,
	)
	return p.snapshotFromCandidates(ctx, candidates, "no readable codex rollout was found")
}

// SnapshotForSession evaluates only rollout files whose name carries the
// requested session id (or a uniquely matching short reference). This is an
// optional read-only helper for workspace-scoped telemetry; Snapshot(ctx)
// stays unchanged.
func (p *CodexProvider) SnapshotForSession(ctx context.Context, sessionID string) protocol.SessionTelemetry {
	candidates := walkCandidates(p.dir, func(name string) bool {
		return strings.HasPrefix(name, "rollout-") && strings.HasSuffix(name, ".jsonl") &&
			candidateMatchesSession(name, sessionID)
	})
	candidates = filterSessionCandidates(candidates, sessionID, func(candidate candidateFile) string {
		return filepath.Base(candidate.path)
	})
	return p.snapshotFromCandidates(ctx, limitCandidates(candidates, p.maxFiles),
		"no readable codex rollout matched this session")
}

func (p *CodexProvider) snapshotFromCandidates(ctx context.Context, candidates []candidateFile, missingNote string) protocol.SessionTelemetry {
	base := protocol.SessionTelemetry{
		Provider: "codex", Status: protocol.TelemetryStatusUnavailable,
		HealthTier: protocol.HealthTierUnknown, Source: "codex rollout token_count scan",
		SampledAt: nowRFC3339(),
	}
	if ctx.Err() != nil {
		base.Note = "codex rollout scan timed out"
		return base
	}
	if p.dir == "" {
		base.Note = "codex sessions directory is unavailable"
		return base
	}
	scanned := 0
	for _, candidate := range candidates {
		scanned++
		if ctx.Err() != nil {
			base.Note = "codex rollout scan timed out"
			return base
		}
		f, err := os.Open(candidate.path)
		if err != nil {
			continue
		}
		state := &codexState{}
		scanJSONLines(ctx, f, p.maxBytes, func(line []byte) {
			state.addLine(line)
		})
		_ = f.Close()
		if ctx.Err() != nil {
			base.Note = "codex rollout scan timed out"
			return base
		}
		if state.records == 0 {
			continue
		}
		out := base
		out.Status = protocol.TelemetryStatusOK
		out.ActiveSessionsScanned = scanned
		out.NativeRef = shortUUIDRef(filepath.Base(candidate.path))
		out.InputTokens = state.total.Input
		out.OutputTokens = state.total.Output
		out.CacheReadTokens = state.total.CacheRead
		out.TotalTokens = state.total.effectiveTotal()
		out.ContextUsedTokens = state.last.Input
		out.ContextWindow = state.contextWindow
		out.ContextUsedPercent = nil
		if state.contextWindow > 0 && state.hasLast {
			out.ContextUsedPercent = percentOf(state.last.Input, state.contextWindow)
		}
		out.CompactionCount = state.compactions
		out.LastCompactedAt = state.lastCompacted
		applyHealth(&out)
		return out
	}
	base.Note = missingNote
	return base
}

type codexLine struct {
	Type      string          `json:"type"`
	Timestamp json.RawMessage `json:"timestamp"`
	Payload   json.RawMessage `json:"payload"`
}

type codexState struct {
	records       int
	compactions   int
	lastCompacted string
	total         usageCounts
	last          usageCounts
	hasLast       bool
	contextWindow int64
}

func (s *codexState) addLine(line []byte) {
	var record codexLine
	if err := json.Unmarshal(line, &record); err != nil {
		return
	}
	if record.Type == "" && len(record.Payload) == 0 {
		return
	}
	s.records++
	switch record.Type {
	case "compacted":
		s.compactions++
		if at := jsonTimeString(record.Timestamp); at != "" {
			s.lastCompacted = at
		}
	case "event_msg":
		var payload map[string]json.RawMessage
		if json.Unmarshal(record.Payload, &payload) != nil {
			return
		}
		if strings.EqualFold(rawString(payload["type"]), "token_count") {
			if infoRaw, ok := lookupRaw(payload, "info"); ok {
				var info map[string]json.RawMessage
				if json.Unmarshal(infoRaw, &info) == nil {
					s.consumeInfo(info)
				}
			}
			// Tolerate a flattened variant without the info object.
			s.consumeInfo(payload)
		}
	case "token_usage_record":
		var payload map[string]json.RawMessage
		if json.Unmarshal(record.Payload, &payload) != nil {
			return
		}
		if window, ok := lookupInt(payload, "modelcontextwindow"); ok && window > 0 {
			s.contextWindow = window
		}
		totalRaw, hasTotal := lookupRaw(payload, "thread_token_usage", "total_token_usage")
		if hasTotal {
			if u, ok := parseUsageCounts(totalRaw); ok {
				s.total = u
			}
		}
		lastRaw, hasLast := lookupRaw(payload, "usage", "last_token_usage")
		if hasLast {
			if u, ok := parseUsageCounts(lastRaw); ok {
				s.last = u
				s.hasLast = true
			}
		}
	case "session_meta", "turn_context", "response_item":
		// Recognised, but not a token or compaction source.
	}
}

func (s *codexState) consumeInfo(info map[string]json.RawMessage) {
	if window, ok := lookupInt(info, "model_context_window", "modelcontextwindow"); ok && window > 0 {
		s.contextWindow = window
	}
	if raw, ok := lookupRaw(info, "total_token_usage"); ok {
		if u, ok := parseUsageCounts(raw); ok {
			s.total = u
		}
	}
	if raw, ok := lookupRaw(info, "last_token_usage"); ok {
		if u, ok := parseUsageCounts(raw); ok {
			s.last = u
			s.hasLast = true
		}
	}
}
