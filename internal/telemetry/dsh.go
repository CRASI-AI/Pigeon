package telemetry

import (
	"context"
	"encoding/json"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"pigeon/internal/protocol"
)

// DSHOptions configures the read-only DeepSeek Harness session scanner.
// Compressed sessions are streamed through `zstd -dc`; no temporary file is
// ever created. When Dir is empty the default ~/.dsh/sessions root is used.
type DSHOptions struct {
	Dir                  string
	MaxFiles             int
	MaxDecompressedBytes int64
	Command              string
	LookPath             func(string) (string, error)
}

// DSHProvider reads assistant usage and explicit compaction records from the
// newest session.v4.jsonl.zstd. It also serves provider_kind "dsf".
type DSHProvider struct {
	dir      string
	maxFiles int
	maxBytes int64
	command  string
	lookPath func(string) (string, error)
}

func NewDSHProvider(opts DSHOptions) *DSHProvider {
	dir := strings.TrimSpace(opts.Dir)
	if dir == "" {
		dir = defaultHomePath(".dsh", "sessions")
	}
	maxFiles := opts.MaxFiles
	if maxFiles <= 0 {
		maxFiles = defaultMaxCandidates
	}
	maxBytes := opts.MaxDecompressedBytes
	if maxBytes <= 0 {
		maxBytes = defaultDSHDecompressLimit
	}
	command := strings.TrimSpace(opts.Command)
	if command == "" {
		command = "zstd"
	}
	lookPath := opts.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	return &DSHProvider{
		dir: dir, maxFiles: maxFiles, maxBytes: maxBytes,
		command: command, lookPath: lookPath,
	}
}

func (p *DSHProvider) Snapshot(ctx context.Context) protocol.SessionTelemetry {
	if ctx.Err() != nil {
		return protocol.SessionTelemetry{
			Provider: "dsh", Status: protocol.TelemetryStatusUnavailable,
			HealthTier: protocol.HealthTierUnknown, Source: "dsh session.v4.jsonl.zstd",
			SampledAt: nowRFC3339(), Note: "dsh session scan timed out",
		}
	}
	if p.dir == "" {
		return protocol.SessionTelemetry{
			Provider: "dsh", Status: protocol.TelemetryStatusUnavailable,
			HealthTier: protocol.HealthTierUnknown, Source: "dsh session.v4.jsonl.zstd",
			SampledAt: nowRFC3339(), Note: "dsh sessions directory is unavailable",
		}
	}
	if _, err := p.lookPath("zstd"); err != nil {
		return protocol.SessionTelemetry{
			Provider: "dsh", Status: protocol.TelemetryStatusUnavailable,
			HealthTier: protocol.HealthTierUnknown, Source: "dsh session.v4.jsonl.zstd",
			SampledAt: nowRFC3339(), Note: "zstd is not available for dsh telemetry",
		}
	}
	candidates := limitCandidates(
		walkCandidates(p.dir, func(name string) bool { return name == "session.v4.jsonl.zstd" }),
		p.maxFiles,
	)
	return p.snapshotFromCandidates(ctx, candidates, "no readable dsh session log was found")
}

// SnapshotForSession evaluates only session files whose directory name carries
// the requested session id (or uniquely matching short reference).
func (p *DSHProvider) SnapshotForSession(ctx context.Context, sessionID string) protocol.SessionTelemetry {
	base := protocol.SessionTelemetry{
		Provider: "dsh", Status: protocol.TelemetryStatusUnavailable,
		HealthTier: protocol.HealthTierUnknown, Source: "dsh session.v4.jsonl.zstd",
		SampledAt: nowRFC3339(),
	}
	if _, err := p.lookPath("zstd"); err != nil {
		base.Note = "zstd is not available for dsh telemetry"
		return base
	}
	candidates := walkCandidates(p.dir, func(name string) bool {
		return name == "session.v4.jsonl.zstd"
	})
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
		"no readable dsh session log matched this session")
}

func (p *DSHProvider) snapshotFromCandidates(ctx context.Context, candidates []candidateFile, missingNote string) protocol.SessionTelemetry {
	base := protocol.SessionTelemetry{
		Provider: "dsh", Status: protocol.TelemetryStatusUnavailable,
		HealthTier: protocol.HealthTierUnknown, Source: "dsh session.v4.jsonl.zstd",
		SampledAt: nowRFC3339(),
	}
	if ctx.Err() != nil {
		base.Note = "dsh session scan timed out"
		return base
	}
	if p.dir == "" {
		base.Note = "dsh sessions directory is unavailable"
		return base
	}
	scanned := 0
	for _, candidate := range candidates {
		scanned++
		if ctx.Err() != nil {
			base.Note = "dsh session scan timed out"
			return base
		}
		state := &dshState{}
		p.scanSession(ctx, candidate.path, state)
		if ctx.Err() != nil {
			base.Note = "dsh session scan timed out"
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
		out.ContextWindow = state.contextWindow
		out.ContextUsedPercent = nil
		if state.contextWindow > 0 && state.hasContext {
			out.ContextUsedPercent = percentOf(state.contextUsed, state.contextWindow)
		}
		out.CompactionCount = state.completedCompactions()
		out.LastCompactedAt = state.lastCompactedAt()
		applyHealth(&out)
		return out
	}
	base.Note = missingNote
	return base
}

func (p *DSHProvider) scanSession(ctx context.Context, path string, state *dshState) {
	var cmd *exec.Cmd
	if p.command == "zstd" {
		cmd = exec.CommandContext(ctx, "zstd", "-dc", path)
	} else {
		cmd = exec.CommandContext(ctx, p.command, "-dc", path)
	}
	cmd.WaitDelay = 2 * time.Second
	cmd.Stderr = io.Discard
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return
	}
	if err := cmd.Start(); err != nil {
		return
	}
	scanJSONLines(ctx, stdout, p.maxBytes, state.addLine)
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	_ = stdout.Close()
	_ = cmd.Wait()
}

type dshState struct {
	records       int
	input         int64
	output        int64
	cacheRead     int64
	total         int64
	contextUsed   int64
	contextWindow int64
	hasContext    bool

	starts     map[string]struct{}
	ends       map[string]struct{}
	startsNoID int
	endsNoID   int
	lastStart  string
	lastEnd    string
}

func (s *dshState) addLine(line []byte) {
	var record struct {
		Type string          `json:"type"`
		Time json.RawMessage `json:"time"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(line, &record); err != nil {
		return
	}
	if record.Type == "" && len(record.Data) == 0 {
		return
	}
	s.records++
	var data map[string]json.RawMessage
	if len(record.Data) > 0 {
		_ = json.Unmarshal(record.Data, &data)
	}
	switch record.Type {
	case "assistant/message":
		if raw, ok := lookupRaw(data, "usage"); ok {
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
	case "request/context":
		if window, ok := lookupInt(data, "contextwindow", "modelcontextwindow"); ok && window > 0 {
			s.contextWindow = window
		}
	case "compaction/start":
		id := dshCompactionID(data)
		if id == "" {
			s.startsNoID++
		} else {
			if s.starts == nil {
				s.starts = make(map[string]struct{})
			}
			s.starts[id] = struct{}{}
		}
		if at := jsonTimeString(record.Time); at != "" {
			s.lastStart = at
		}
	case "compaction/end":
		id := dshCompactionID(data)
		if id == "" {
			s.endsNoID++
		} else {
			if s.ends == nil {
				s.ends = make(map[string]struct{})
			}
			s.ends[id] = struct{}{}
		}
		if at := jsonTimeString(record.Time); at != "" {
			s.lastEnd = at
		}
	}
	if record.Type != "request/context" {
		// Some versions also carry the window next to usage.
		if window, ok := lookupInt(data, "contextwindow"); ok && window > 0 {
			s.contextWindow = window
		}
	}
}

func dshCompactionID(data map[string]json.RawMessage) string {
	raw, ok := lookupRaw(data, "compactionid", "compaction_id")
	if !ok {
		return ""
	}
	return strings.TrimSpace(rawString(raw))
}

// completedCompactions counts each compaction id once: an end with a matching
// start is one event, a start-only entry is counted once as a fallback, and
// repeated start/end records with the same id are never double counted.
func (s *dshState) completedCompactions() int {
	count := len(s.ends) + s.endsNoID
	for id := range s.starts {
		if _, ended := s.ends[id]; !ended {
			count++
		}
	}
	if s.startsNoID > s.endsNoID {
		count += s.startsNoID - s.endsNoID
	}
	return count
}

func (s *dshState) lastCompactedAt() string {
	if s.lastEnd >= s.lastStart {
		return s.lastEnd
	}
	return s.lastStart
}
