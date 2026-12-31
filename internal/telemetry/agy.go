package telemetry

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"pigeon/internal/protocol"
)

// AgyOptions configures the read-only Antigravity brain transcript scanner.
// When Dir is empty both default brain roots are consulted.
type AgyOptions struct {
	Dir          string
	MaxFiles     int
	MaxScanBytes int64
}

// AgyProvider reads CHECKPOINT entries and per-response token usage from the
// newest Antigravity transcript. It never writes to the brain directory.
type AgyProvider struct {
	dirs     []string
	maxFiles int
	maxBytes int64
}

func NewAgyProvider(opts AgyOptions) *AgyProvider {
	var dirs []string
	if strings.TrimSpace(opts.Dir) != "" {
		dirs = []string{opts.Dir}
	} else {
		for _, rel := range [][]string{
			{".gemini", "antigravity", "brain"},
			{".gemini", "antigravity-cli", "brain"},
		} {
			if dir := defaultHomePath(rel...); dir != "" {
				dirs = append(dirs, dir)
			}
		}
	}
	maxFiles := opts.MaxFiles
	if maxFiles <= 0 {
		maxFiles = defaultMaxCandidates
	}
	maxBytes := opts.MaxScanBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxScanBytes
	}
	return &AgyProvider{dirs: dirs, maxFiles: maxFiles, maxBytes: maxBytes}
}

func (p *AgyProvider) Snapshot(ctx context.Context) protocol.SessionTelemetry {
	if ctx.Err() != nil {
		return protocol.SessionTelemetry{
			Provider: "agy", Status: protocol.TelemetryStatusUnavailable,
			HealthTier: protocol.HealthTierUnknown, Source: "agy transcript scan",
			SampledAt: nowRFC3339(), Note: "agy transcript scan timed out",
		}
	}
	if len(p.dirs) == 0 {
		return protocol.SessionTelemetry{
			Provider: "agy", Status: protocol.TelemetryStatusUnavailable,
			HealthTier: protocol.HealthTierUnknown, Source: "agy transcript scan",
			SampledAt: nowRFC3339(), Note: "agy brain directory is unavailable",
		}
	}
	candidates := limitCandidates(agyCandidates(p.dirs), p.maxFiles)
	return p.snapshotFromCandidates(ctx, candidates, "no readable agy session transcript was found")
}

// SnapshotForSession evaluates only the brain directory whose session id (or
// uniquely matching short reference) matches. It never writes to the brain
// directory.
func (p *AgyProvider) SnapshotForSession(ctx context.Context, sessionID string) protocol.SessionTelemetry {
	all := agyCandidatesForSession(p.dirs, sessionID)
	return p.snapshotFromCandidates(ctx, limitCandidates(all, p.maxFiles),
		"no readable agy session transcript matched this session")
}

func agyCandidatesForSession(dirs []string, sessionID string) []candidateFile {
	var out []candidateFile
	for _, root := range dirs {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() || !candidateMatchesSession(entry.Name(), sessionID) {
				continue
			}
			logs := filepath.Join(root, entry.Name(), ".system_generated", "logs")
			preferred := filepath.Join(logs, "transcript.jsonl")
			if info, err := os.Stat(preferred); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
				out = append(out, candidateFile{path: preferred, mod: info.ModTime(), size: info.Size()})
				continue
			}
			files, err := os.ReadDir(logs)
			if err != nil {
				continue
			}
			var newest *candidateFile
			for _, file := range files {
				if file.IsDir() || !strings.HasSuffix(file.Name(), ".jsonl") {
					continue
				}
				info, err := file.Info()
				if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
					continue
				}
				candidate := candidateFile{
					path: filepath.Join(logs, file.Name()), mod: info.ModTime(), size: info.Size(),
				}
				if newest == nil || candidate.mod.After(newest.mod) {
					copyCandidate := candidate
					newest = &copyCandidate
				}
			}
			if newest != nil {
				out = append(out, *newest)
			}
		}
	}
	sortCandidates(out)
	return filterSessionCandidates(out, sessionID, func(candidate candidateFile) string {
		return filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(candidate.path))))
	})
}

func (p *AgyProvider) snapshotFromCandidates(ctx context.Context, candidates []candidateFile, missingNote string) protocol.SessionTelemetry {
	base := protocol.SessionTelemetry{
		Provider: "agy", Status: protocol.TelemetryStatusUnavailable,
		HealthTier: protocol.HealthTierUnknown, Source: "agy transcript scan",
		SampledAt: nowRFC3339(),
	}
	if ctx.Err() != nil {
		base.Note = "agy transcript scan timed out"
		return base
	}
	if len(p.dirs) == 0 {
		base.Note = "agy brain directory is unavailable"
		return base
	}
	scanned := 0
	for _, candidate := range candidates {
		scanned++
		if ctx.Err() != nil {
			base.Note = "agy transcript scan timed out"
			return base
		}
		f, err := os.Open(candidate.path)
		if err != nil {
			continue
		}
		state := &agyState{}
		scanJSONLines(ctx, f, p.maxBytes, func(line []byte) {
			state.addLine(line)
		})
		_ = f.Close()
		if ctx.Err() != nil {
			base.Note = "agy transcript scan timed out"
			return base
		}
		if state.records == 0 {
			continue
		}
		out := base
		out.Status = protocol.TelemetryStatusOK
		out.ActiveSessionsScanned = scanned
		out.NativeRef = agyNativeRef(candidate.path)
		out.InputTokens = state.input
		out.OutputTokens = state.output
		out.CacheReadTokens = state.cacheRead
		out.TotalTokens = state.total
		out.ContextUsedTokens = state.contextUsed
		out.ContextWindow = state.contextWindow
		out.ContextUsedPercent = nil
		if state.contextWindow > 0 && state.hasContext {
			out.ContextUsedPercent = percentOf(state.contextUsed, state.contextWindow)
		}
		out.CompactionCount = state.compactions
		out.LastCompactedAt = state.lastCompacted
		applyHealth(&out)
		return out
	}
	base.Note = missingNote
	return base
}

func agyCandidates(dirs []string) []candidateFile {
	var out []candidateFile
	for _, root := range dirs {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			logs := filepath.Join(root, entry.Name(), ".system_generated", "logs")
			preferred := filepath.Join(logs, "transcript.jsonl")
			if info, err := os.Stat(preferred); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
				out = append(out, candidateFile{path: preferred, mod: info.ModTime(), size: info.Size()})
				continue
			}
			files, err := os.ReadDir(logs)
			if err != nil {
				continue
			}
			var newest *candidateFile
			for _, file := range files {
				if file.IsDir() || !strings.HasSuffix(file.Name(), ".jsonl") {
					continue
				}
				info, err := file.Info()
				if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
					continue
				}
				candidate := candidateFile{
					path: filepath.Join(logs, file.Name()), mod: info.ModTime(), size: info.Size(),
				}
				if newest == nil || candidate.mod.After(newest.mod) {
					copyCandidate := candidate
					newest = &copyCandidate
				}
			}
			if newest != nil {
				out = append(out, *newest)
			}
		}
	}
	sortCandidates(out)
	return out
}

func agyNativeRef(path string) string {
	sessionDir := filepath.Dir(filepath.Dir(filepath.Dir(path)))
	if ref := shortUUIDRef(filepath.Base(sessionDir)); ref != "" && !strings.ContainsAny(ref, `/\`) {
		return ref
	}
	return shortUUIDRef(filepath.Base(filepath.Dir(path)))
}

type agyState struct {
	records       int
	compactions   int
	lastCompacted string
	input         int64
	output        int64
	cacheRead     int64
	total         int64
	contextWindow int64
	contextUsed   int64
	hasContext    bool
}

func (s *agyState) addLine(line []byte) {
	var record map[string]json.RawMessage
	if err := json.Unmarshal(line, &record); err != nil || len(record) == 0 {
		return
	}
	s.records++
	kind := ""
	if raw, ok := lookupRaw(record, "type"); ok {
		kind = strings.TrimSpace(rawString(raw))
	}
	if strings.EqualFold(kind, "CHECKPOINT") {
		s.compactions++
		if at := firstTimeValue(record, "created_at", "createdAt", "timestamp", "time"); at != "" {
			s.lastCompacted = at
		}
	}
	if window, ok := lookupInt(record, "contextwindow", "modelcontextwindow"); ok && window > 0 {
		s.contextWindow = window
	}
	usage := usageCounts{}
	usageFound := false
	for _, nested := range []string{"usage", "token_usage", "tokenusage", "tokens"} {
		raw, ok := lookupRaw(record, nested)
		if !ok {
			continue
		}
		if candidate, ok := parseUsageCounts(raw); ok {
			usage = candidate
			usageFound = true
			break
		}
	}
	if !usageFound {
		usage = directAgyUsage(record)
		usageFound = usage.Has
	}
	if usageFound {
		s.input += usage.Input
		s.output += usage.Output
		s.cacheRead += usage.CacheRead
		s.total += usage.effectiveTotal()
		contextTokens := usage.Input + usage.CacheRead + usage.CacheWrite
		if contextTokens > 0 {
			s.contextUsed = contextTokens
			s.hasContext = true
		}
	}
}

func directAgyUsage(m map[string]json.RawMessage) usageCounts {
	var u usageCounts
	if v, ok := lookupInt(m, "inputtokens", "prompttokens"); ok {
		u.Input, u.Has = v, true
	}
	if v, ok := lookupInt(m, "outputtokens", "completiontokens"); ok {
		u.Output, u.Has = v, true
	}
	if v, ok := lookupInt(m, "cachereadtokens", "cachedinputtokens", "cachereadinputtokens"); ok {
		u.CacheRead, u.Has = v, true
	}
	if v, ok := lookupInt(m, "cachewritetokens", "cachecreationinputtokens"); ok {
		u.CacheWrite, u.Has = v, true
	}
	if v, ok := lookupInt(m, "totaltokens"); ok {
		u.Total, u.Has = v, true
	}
	return u
}
