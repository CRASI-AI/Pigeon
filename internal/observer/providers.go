package observer

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"pigeon/internal/engine"
	"pigeon/internal/rosqlite"
)

const (
	maxAgyScanBytes     = 16 << 20
	maxAgyFullScanBytes = 64 << 20
	maxCodexScanBytes   = 16 << 20
	maxCodexFirstLine   = 1 << 20
	maxAgyFileBytes     = 256 << 20
)

// ObservedSnapshot is the provider-neutral result of reading one external
// session store. Found means the provider could read the session (not merely
// that a reply exists); Watermark identifies the completed reply turn.
type ObservedSnapshot struct {
	Running        bool
	ReplyCompleted bool
	Watermark      string
	FinalReply     string
	Found          bool
}

// ProviderPaths overrides the default read-only session store locations.
// Empty fields fall back to the standard per-user locations.
type ProviderPaths struct {
	AgyDatabasePaths []string
	AgyBrainDirs     []string
	CodexSessionsDir string
	DSHSessionsDir   string
	MCodeSQLitePath  string
	ZstdPath         string
}

type resolvedPaths struct {
	agyDatabases []string
	agyBrains    []string
	codexRoot    string
	dshRoot      string
	mcodeDB      string
	zstdPath     string
}

type agyTranscriptCache struct {
	mtime    int64
	size     int64
	water    string
	reply    string
	hasReply bool
}

type snapshotCache struct {
	mtime    int64
	size     int64
	snapshot ObservedSnapshot
}

type agySummaryRef struct {
	dbPath    string
	nativeRef string
}

type agySummaryCache struct {
	mtime    int64
	size     int64
	walMtime int64
	walSize  int64
	found    bool
	running  bool
}

type providerResolver struct {
	mu    sync.Mutex
	paths resolvedPaths

	zstdChecked bool
	zstdBin     string

	agyTranscripts map[string]agyTranscriptCache
	agySummaries   map[agySummaryRef]agySummaryCache
	codexPaths     map[string]string
	codexSnapshots map[string]snapshotCache
	dshPaths       map[string]string
	dshSnapshots   map[string]snapshotCache
}

func defaultProviderPaths() ProviderPaths {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ProviderPaths{}
	}
	return ProviderPaths{
		AgyDatabasePaths: []string{
			filepath.Join(home, ".gemini", "antigravity", "conversation_summaries.db"),
			filepath.Join(home, ".gemini", "antigravity-cli", "conversation_summaries.db"),
		},
		AgyBrainDirs: []string{
			filepath.Join(home, ".gemini", "antigravity", "brain"),
			filepath.Join(home, ".gemini", "antigravity-cli", "brain"),
		},
		CodexSessionsDir: filepath.Join(home, ".codex", "sessions"),
		DSHSessionsDir:   filepath.Join(home, ".dsh", "sessions"),
		MCodeSQLitePath:  filepath.Join(home, ".minimax", "v2", "sqlite", "runtime-state.sqlite"),
	}
}

func normalizeProviderPaths(input ProviderPaths) resolvedPaths {
	def := defaultProviderPaths()
	out := resolvedPaths{
		agyDatabases: input.AgyDatabasePaths,
		agyBrains:    input.AgyBrainDirs,
		codexRoot:    input.CodexSessionsDir,
		dshRoot:      input.DSHSessionsDir,
		mcodeDB:      input.MCodeSQLitePath,
		zstdPath:     input.ZstdPath,
	}
	if len(out.agyDatabases) == 0 {
		out.agyDatabases = def.AgyDatabasePaths
	}
	if len(out.agyBrains) == 0 {
		out.agyBrains = def.AgyBrainDirs
	}
	if strings.TrimSpace(out.codexRoot) == "" {
		out.codexRoot = def.CodexSessionsDir
	}
	if strings.TrimSpace(out.dshRoot) == "" {
		out.dshRoot = def.DSHSessionsDir
	}
	if strings.TrimSpace(out.mcodeDB) == "" {
		out.mcodeDB = def.MCodeSQLitePath
	}
	return out
}

func newProviderResolver(paths ProviderPaths) *providerResolver {
	return &providerResolver{
		paths:          normalizeProviderPaths(paths),
		agyTranscripts: make(map[string]agyTranscriptCache),
		agySummaries:   make(map[agySummaryRef]agySummaryCache),
		codexPaths:     make(map[string]string),
		codexSnapshots: make(map[string]snapshotCache),
		dshPaths:       make(map[string]string),
		dshSnapshots:   make(map[string]snapshotCache),
	}
}

func normalizeProviderKind(kind string) string {
	spec, ok := engine.Lookup(kind)
	if !ok {
		return ""
	}
	return spec.ID
}

func validObservedRef(nativeRef string) bool {
	if nativeRef == "" || len(nativeRef) > 256 || strings.TrimSpace(nativeRef) != nativeRef {
		return false
	}
	if strings.ContainsAny(nativeRef, `/\`) || nativeRef == "." || nativeRef == ".." {
		return false
	}
	for _, r := range nativeRef {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func (r *providerResolver) snapshot(ctx context.Context, providerKind, nativeRef string) ObservedSnapshot {
	if ctx == nil {
		ctx = context.Background()
	}
	if !validObservedRef(nativeRef) {
		return ObservedSnapshot{}
	}
	kind := normalizeProviderKind(providerKind)
	if kind == "" {
		return ObservedSnapshot{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	switch kind {
	case "agy":
		return r.agySnapshot(ctx, nativeRef)
	case "codex":
		return r.codexSnapshot(ctx, nativeRef)
	case "dsh":
		return r.dshSnapshot(ctx, nativeRef)
	case "mcode":
		return r.mcodeSnapshot(ctx, nativeRef)
	default:
		return ObservedSnapshot{}
	}
}

// --- shared file helpers ---------------------------------------------------

func fileStamp(info os.FileInfo) (int64, int64) {
	return info.ModTime().UnixNano(), info.Size()
}

// sqliteWALStamp returns the stamp of a SQLite database's WAL sidecar. A
// missing or non-regular WAL is represented as (0, 0) so main-file-only
// databases share the same cache key shape as WAL-backed ones.
func sqliteWALStamp(dbPath string) (int64, int64) {
	info, err := os.Stat(dbPath + "-wal")
	if err != nil || !info.Mode().IsRegular() {
		return 0, 0
	}
	return fileStamp(info)
}

// scanLinesReverse walks complete lines from the end of a file without
// loading the whole file. It reads at most maxBytes and stops when fn returns
// false.
func scanLinesReverse(ctx context.Context, path string, maxBytes int64, fn func(line []byte, offset int64) bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	size := info.Size()
	if size <= 0 {
		return nil
	}
	const chunkSize int64 = 256 << 10
	pos := size
	readBytes := int64(0)
	var carry []byte
	for pos > 0 {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		n := chunkSize
		if pos < n {
			n = pos
		}
		if readBytes+n > maxBytes {
			n = maxBytes - readBytes
		}
		if n <= 0 {
			break
		}
		pos -= n
		buf := make([]byte, n)
		if _, err := f.ReadAt(buf, pos); err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		combined := make([]byte, 0, len(buf)+len(carry))
		combined = append(combined, buf...)
		combined = append(combined, carry...)
		end := len(combined)
		for end > 0 {
			idx := bytes.LastIndexByte(combined[:end], '\n')
			if idx < 0 {
				break
			}
			lineStart := idx + 1
			line := bytes.TrimSuffix(combined[lineStart:end], []byte("\r"))
			if len(line) > 0 && !fn(line, pos+int64(lineStart)) {
				return nil
			}
			end = idx
		}
		carry = append(carry[:0], combined[:end]...)
		readBytes += n
	}
	if pos == 0 && len(carry) > 0 {
		line := bytes.TrimSuffix(carry, []byte("\r"))
		if len(line) > 0 {
			fn(line, 0)
		}
	}
	return nil
}

func lineNumberAtOffset(path string, offset int64) int {
	if offset <= 0 {
		return 1
	}
	f, err := os.Open(path)
	if err != nil {
		return 1
	}
	defer f.Close()
	buf := make([]byte, 256<<10)
	var remaining = offset
	var newlines int
	var pos int64
	for remaining > 0 {
		n := int64(len(buf))
		if remaining < n {
			n = remaining
		}
		read, err := f.ReadAt(buf[:n], pos)
		if read > 0 {
			newlines += bytes.Count(buf[:read], []byte{'\n'})
			pos += int64(read)
			remaining -= int64(read)
		}
		if err != nil {
			break
		}
	}
	return newlines + 1
}

func openObservedSQLite(path string) (*sql.DB, error) {
	return rosqlite.OpenImmutable(path)
}

// --- Antigravity -----------------------------------------------------------

type agyTranscriptRecord struct {
	StepIndex       int               `json:"step_index"`
	Source          string            `json:"source"`
	Type            string            `json:"type"`
	Status          string            `json:"status"`
	Content         string            `json:"content"`
	CreatedAt       string            `json:"created_at"`
	TruncatedFields []string          `json:"truncated_fields"`
	ToolCalls       []json.RawMessage `json:"tool_calls"`
}

func (r *providerResolver) agySnapshot(ctx context.Context, nativeRef string) ObservedSnapshot {
	if len(r.paths.agyDatabases) == 0 {
		return ObservedSnapshot{}
	}
	var (
		found    bool
		running  bool
		brainDir string
		dbIndex  = -1
	)
	for i, dbPath := range r.paths.agyDatabases {
		info, err := os.Stat(dbPath)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		mtime, size := fileStamp(info)
		walMtime, walSize := sqliteWALStamp(dbPath)
		cacheKey := agySummaryRef{dbPath: dbPath, nativeRef: nativeRef}
		var (
			rowFound   bool
			rowRunning bool
		)
		if cached, ok := r.agySummaries[cacheKey]; ok &&
			cached.mtime == mtime && cached.size == size &&
			cached.walMtime == walMtime && cached.walSize == walSize {
			rowFound = cached.found
			rowRunning = cached.running
		} else {
			db, err := openObservedSQLite(dbPath)
			if err != nil {
				continue
			}
			var (
				status     string
				notIdle    int64
				stepCount  int64
				lastChange any
			)
			err = db.QueryRowContext(ctx,
				`SELECT status, not_fully_idle, step_count, last_modified_time
				   FROM conversation_summaries WHERE conversation_id = ? LIMIT 1`,
				nativeRef).Scan(&status, &notIdle, &stepCount, &lastChange)
			_ = db.Close()
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				continue
			}
			_ = stepCount
			_ = lastChange
			rowFound = err == nil
			rowRunning = rowFound &&
				(strings.TrimSpace(status) == "CASCADE_RUN_STATUS_RUNNING" || notIdle != 0)
			r.agySummaries[cacheKey] = agySummaryCache{
				mtime: mtime, size: size, walMtime: walMtime, walSize: walSize,
				found: rowFound, running: rowRunning,
			}
		}
		if !rowFound {
			continue
		}
		found = true
		running = rowRunning
		dbIndex = i
		if i < len(r.paths.agyBrains) {
			brainDir = r.paths.agyBrains[i]
		}
		break
	}
	if !found {
		return ObservedSnapshot{}
	}
	out := ObservedSnapshot{Found: true, Running: running}
	candidates := make([]string, 0, len(r.paths.agyBrains))
	if brainDir != "" {
		candidates = append(candidates, brainDir)
	} else if dbIndex >= 0 && dbIndex < len(r.paths.agyBrains) {
		candidates = append(candidates, r.paths.agyBrains[dbIndex])
	}
	for _, dir := range r.paths.agyBrains {
		if dir == "" || (len(candidates) > 0 && dir == candidates[0]) {
			continue
		}
		candidates = append(candidates, dir)
	}
	for _, dir := range candidates {
		transcript := filepath.Join(dir, nativeRef, ".system_generated", "logs", "transcript.jsonl")
		info, err := os.Stat(transcript)
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxAgyFileBytes {
			continue
		}
		water, reply, ok := r.agyTranscript(ctx, transcript, info)
		if ok {
			out.Watermark = water
			out.FinalReply = reply
			out.ReplyCompleted = true
			return out
		}
	}
	return out
}

func (r *providerResolver) agyTranscript(ctx context.Context, path string, info os.FileInfo) (string, string, bool) {
	mtime, size := fileStamp(info)
	if cached, ok := r.agyTranscripts[path]; ok && cached.mtime == mtime && cached.size == size {
		return cached.water, cached.reply, cached.hasReply
	}
	var (
		selected agyTranscriptRecord
		has      bool
	)
	err := scanLinesReverse(ctx, path, maxAgyScanBytes, func(line []byte, _ int64) bool {
		var rec agyTranscriptRecord
		if json.Unmarshal(bytes.TrimSpace(line), &rec) != nil {
			return true
		}
		if rec.Source == "MODEL" && rec.Type == "PLANNER_RESPONSE" &&
			rec.Status == "DONE" && strings.TrimSpace(rec.Content) != "" &&
			len(rec.ToolCalls) == 0 {
			selected = rec
			has = true
			return false
		}
		return true
	})
	if err != nil {
		return "", "", false
	}
	if !has {
		r.agyTranscripts[path] = agyTranscriptCache{mtime: mtime, size: size}
		return "", "", false
	}
	content := selected.Content
	if containsString(selected.TruncatedFields, "content") {
		fullPath := filepath.Join(filepath.Dir(path), "transcript_full.jsonl")
		if full, ok := agyFullTranscript(ctx, fullPath, selected); ok {
			content = full
		}
	}
	water := ""
	if selected.StepIndex > 0 {
		water = "agy:" + intString(selected.StepIndex)
	} else if strings.TrimSpace(selected.CreatedAt) != "" {
		water = "agy:" + strings.TrimSpace(selected.CreatedAt)
	}
	r.agyTranscripts[path] = agyTranscriptCache{
		mtime: mtime, size: size, water: water, reply: content, hasReply: true,
	}
	return water, content, true
}

func agyFullTranscript(ctx context.Context, path string, selected agyTranscriptRecord) (string, bool) {
	if _, err := os.Stat(path); err != nil {
		return "", false
	}
	var (
		found   bool
		content string
	)
	_ = scanLinesReverse(ctx, path, maxAgyFullScanBytes, func(line []byte, _ int64) bool {
		var rec agyTranscriptRecord
		if json.Unmarshal(bytes.TrimSpace(line), &rec) != nil {
			return true
		}
		if rec.Source != "MODEL" || rec.Type != "PLANNER_RESPONSE" ||
			strings.TrimSpace(rec.Content) == "" {
			return true
		}
		if selected.StepIndex > 0 && rec.StepIndex == selected.StepIndex {
			found = true
			content = rec.Content
			return false
		}
		if selected.StepIndex <= 0 && selected.CreatedAt != "" && rec.CreatedAt == selected.CreatedAt {
			found = true
			content = rec.Content
			return false
		}
		return true
	})
	return content, found
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// --- Codex -----------------------------------------------------------------

type codexRecord struct {
	Type    string `json:"type"`
	Payload struct {
		Type    string `json:"type"`
		Role    string `json:"role"`
		Phase   string `json:"phase"`
		ID      string `json:"id"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"payload"`
}

type codexReply struct {
	id     string
	offset int64
	text   string
}

func isCodexLifecycle(kind string) bool {
	switch kind {
	case "task_started", "user_message", "task_complete", "turn_aborted":
		return true
	default:
		return false
	}
}

func codexAssistantText(record codexRecord) string {
	parts := make([]string, 0, len(record.Payload.Content))
	for _, item := range record.Payload.Content {
		if item.Type != "output_text" && item.Type != "text" {
			continue
		}
		if strings.TrimSpace(item.Text) != "" {
			parts = append(parts, item.Text)
		}
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

func (r *providerResolver) codexSnapshot(ctx context.Context, nativeRef string) ObservedSnapshot {
	if strings.TrimSpace(r.paths.codexRoot) == "" {
		return ObservedSnapshot{}
	}
	path, err := r.findCodexPath(ctx, nativeRef)
	if err != nil || path == "" {
		return ObservedSnapshot{}
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		delete(r.codexPaths, nativeRef)
		return ObservedSnapshot{}
	}
	mtime, size := fileStamp(info)
	if cached, ok := r.codexSnapshots[path]; ok && cached.mtime == mtime && cached.size == size {
		return cached.snapshot
	}
	snap, err := parseCodexSnapshot(ctx, path)
	if err != nil {
		return ObservedSnapshot{}
	}
	r.codexSnapshots[path] = snapshotCache{mtime: mtime, size: size, snapshot: snap}
	return snap
}

func (r *providerResolver) findCodexPath(ctx context.Context, nativeRef string) (string, error) {
	if cached, ok := r.codexPaths[nativeRef]; ok {
		if info, err := os.Stat(cached); err == nil && info.Mode().IsRegular() {
			return cached, nil
		}
		delete(r.codexPaths, nativeRef)
	}
	root := r.paths.codexRoot
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return "", nil
	}
	suffix := "-" + nativeRef + ".jsonl"
	var (
		fastMatch  string
		candidates []string
	)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if !strings.HasPrefix(name, "rollout-") || !strings.HasSuffix(name, ".jsonl") {
			return nil
		}
		if strings.HasSuffix(name, suffix) {
			fastMatch = path
			return fs.SkipAll
		}
		candidates = append(candidates, path)
		return nil
	})
	if err != nil && !errors.Is(err, fs.SkipAll) {
		return "", err
	}
	if fastMatch != "" {
		r.codexPaths[nativeRef] = fastMatch
		return fastMatch, nil
	}
	for _, candidate := range candidates {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return "", err
			}
		}
		id, ok := readCodexIdentity(candidate)
		if ok && id == nativeRef {
			r.codexPaths[nativeRef] = candidate
			return candidate, nil
		}
	}
	return "", nil
}

func readCodexIdentity(path string) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	reader := bufio.NewReaderSize(io.LimitReader(f, maxCodexFirstLine), 64<<10)
	line, err := reader.ReadBytes('\n')
	if len(line) == 0 && err != nil {
		return "", false
	}
	var record struct {
		Type    string `json:"type"`
		Payload struct {
			ID        string `json:"id"`
			SessionID string `json:"session_id"`
		} `json:"payload"`
	}
	if json.Unmarshal(bytes.TrimSpace(line), &record) != nil || record.Type != "session_meta" {
		return "", false
	}
	if record.Payload.ID != "" {
		return record.Payload.ID, true
	}
	if record.Payload.SessionID != "" {
		return record.Payload.SessionID, true
	}
	return "", false
}

func parseCodexSnapshot(ctx context.Context, path string) (ObservedSnapshot, error) {
	var (
		latestLifecycle string
		lifecycleKnown  bool
		finalReply      codexReply
		fallbackReply   codexReply
		foundFinal      bool
	)
	err := scanLinesReverse(ctx, path, maxCodexScanBytes, func(line []byte, offset int64) bool {
		var record codexRecord
		if json.Unmarshal(bytes.TrimSpace(line), &record) != nil {
			return true
		}
		switch record.Type {
		case "event_msg":
			kind := record.Payload.Type
			if !isCodexLifecycle(kind) {
				return true
			}
			if !lifecycleKnown {
				lifecycleKnown = true
				latestLifecycle = kind
				if kind != "task_complete" {
					return false
				}
				return true
			}
			if latestLifecycle == "task_complete" {
				return false
			}
		case "response_item":
			if !lifecycleKnown || latestLifecycle != "task_complete" {
				return true
			}
			if record.Payload.Type != "message" || record.Payload.Role != "assistant" {
				return true
			}
			text := codexAssistantText(record)
			if text == "" {
				return true
			}
			reply := codexReply{id: record.Payload.ID, offset: offset, text: text}
			if record.Payload.Phase == "final_answer" {
				finalReply = reply
				foundFinal = true
				return false
			}
			if fallbackReply.text == "" {
				fallbackReply = reply
			}
		}
		return true
	})
	if err != nil {
		return ObservedSnapshot{}, err
	}
	out := ObservedSnapshot{Found: true}
	out.Running = latestLifecycle == "task_started" || latestLifecycle == "user_message"
	if latestLifecycle == "task_complete" {
		reply := fallbackReply
		if foundFinal {
			reply = finalReply
		}
		if reply.text != "" {
			out.FinalReply = reply.text
			if strings.TrimSpace(reply.id) != "" {
				out.Watermark = "codex:" + strings.TrimSpace(reply.id)
			} else {
				out.Watermark = "codex:" + intString(lineNumberAtOffset(path, reply.offset))
			}
		}
	}
	return out, nil
}

// --- DSH -------------------------------------------------------------------

type dshRecord struct {
	Type string `json:"type"`
	Seq  int64  `json:"seq"`
	Data struct {
		Message struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"message"`
	} `json:"data"`
}

func (r *providerResolver) dshSnapshot(ctx context.Context, nativeRef string) ObservedSnapshot {
	if strings.TrimSpace(r.paths.dshRoot) == "" {
		return ObservedSnapshot{}
	}
	path, ok := r.findDSHPath(nativeRef)
	if !ok {
		return ObservedSnapshot{}
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		delete(r.dshPaths, nativeRef)
		return ObservedSnapshot{}
	}
	mtime, size := fileStamp(info)
	if cached, ok := r.dshSnapshots[path]; ok && cached.mtime == mtime && cached.size == size {
		return cached.snapshot
	}
	snap, err := r.parseDSHSnapshot(ctx, path)
	if err != nil {
		return ObservedSnapshot{}
	}
	r.dshSnapshots[path] = snapshotCache{mtime: mtime, size: size, snapshot: snap}
	return snap
}

func (r *providerResolver) findDSHPath(nativeRef string) (string, bool) {
	if cached, ok := r.dshPaths[nativeRef]; ok {
		if info, err := os.Stat(cached); err == nil && info.Mode().IsRegular() {
			return cached, true
		}
		delete(r.dshPaths, nativeRef)
	}
	entries, err := os.ReadDir(r.paths.dshRoot)
	if err != nil {
		return "", false
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		candidate := filepath.Join(r.paths.dshRoot, entry.Name(), nativeRef, "session.v4.jsonl.zstd")
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			r.dshPaths[nativeRef] = candidate
			return candidate, true
		}
	}
	return "", false
}

func (r *providerResolver) zstdBinary() string {
	if r.zstdChecked {
		return r.zstdBin
	}
	r.zstdChecked = true
	if path := strings.TrimSpace(r.paths.zstdPath); path != "" {
		r.zstdBin = path
		return r.zstdBin
	}
	if path, err := exec.LookPath("zstd"); err == nil {
		r.zstdBin = path
		return r.zstdBin
	}
	for _, candidate := range []string{
		"/opt/homebrew/bin/zstd", "/usr/local/bin/zstd", "/usr/bin/zstd",
	} {
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() &&
			info.Mode()&0o111 != 0 {
			r.zstdBin = candidate
			return r.zstdBin
		}
	}
	return ""
}

func (r *providerResolver) parseDSHSnapshot(ctx context.Context, path string) (ObservedSnapshot, error) {
	zstd := r.zstdBinary()
	if zstd == "" {
		return ObservedSnapshot{}, errors.New("zstd is unavailable")
	}
	cmd := exec.CommandContext(ctx, zstd, "-dc", path)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return ObservedSnapshot{}, err
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return ObservedSnapshot{}, err
	}
	reader := bufio.NewReaderSize(stdout, 256<<10)
	type assistantReply struct {
		seq  int64
		text string
	}
	var (
		lastState      string
		lastAssistant  assistantReply
		completedReply assistantReply
	)
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := bytes.TrimSpace(line)
			if bytes.Contains(trimmed, []byte(`"turn/start"`)) ||
				bytes.Contains(trimmed, []byte(`"step/start"`)) ||
				bytes.Contains(trimmed, []byte(`"turn/end"`)) ||
				bytes.Contains(trimmed, []byte(`"assistant/message"`)) {
				var record dshRecord
				if json.Unmarshal(trimmed, &record) == nil {
					switch record.Type {
					case "turn/start", "step/start":
						lastState = "running"
					case "turn/end":
						lastState = "idle"
						completedReply = lastAssistant
					case "assistant/message":
						parts := make([]string, 0)
						for _, item := range record.Data.Message.Content {
							if item.Type == "text" && strings.TrimSpace(item.Text) != "" {
								parts = append(parts, item.Text)
							}
						}
						text := strings.TrimSpace(strings.Join(parts, "\n"))
						if text != "" {
							lastAssistant = assistantReply{seq: record.Seq, text: text}
						}
					}
				}
			}
		}
		if readErr != nil {
			break
		}
	}
	if err := cmd.Wait(); err != nil {
		return ObservedSnapshot{}, err
	}
	out := ObservedSnapshot{Found: true, Running: lastState == "running"}
	if lastState == "idle" && completedReply.text != "" {
		out.FinalReply = completedReply.text
		out.Watermark = "dsh:" + int64String(completedReply.seq)
	}
	return out, nil
}

// --- MiniMax ---------------------------------------------------------------

func (r *providerResolver) mcodeSnapshot(ctx context.Context, nativeRef string) ObservedSnapshot {
	path := strings.TrimSpace(r.paths.mcodeDB)
	if path == "" {
		return ObservedSnapshot{}
	}
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return ObservedSnapshot{}
	}
	db, err := openObservedSQLite(path)
	if err != nil {
		return ObservedSnapshot{}
	}
	defer db.Close()
	var status sql.NullString
	if err := db.QueryRowContext(ctx,
		`SELECT status FROM local_runtime_sessions WHERE session_id = ? LIMIT 1`,
		nativeRef).Scan(&status); err != nil {
		return ObservedSnapshot{}
	}
	out := ObservedSnapshot{Found: true}
	trimmedStatus := strings.ToLower(strings.TrimSpace(status.String))
	out.Running = trimmedStatus != "" && trimmedStatus != "idle"
	// The session status row can lag behind the message rows: MiniMax keeps
	// its runtime database in WAL mode, and an immutable read only sees the
	// main file, where the "idle" status update may still be uncheckpointed.
	// Always inspect the message rows so a finalized reply is reported even
	// while the visible status still says started/running.
	rows, err := db.QueryContext(ctx,
		`SELECT msg_id, data_json FROM local_runtime_message_rows
		  WHERE session_id = ? AND role = 'assistant'
		  ORDER BY created_at_ms DESC LIMIT 10`, nativeRef)
	if err != nil {
		return out
	}
	defer rows.Close()
	type candidate struct {
		id      string
		content string
	}
	var fallback *candidate
	var chosen *candidate
	chosenCompleted := false
	for rows.Next() {
		var msgID sql.NullString
		var data string
		if err := rows.Scan(&msgID, &data); err != nil {
			continue
		}
		var payload struct {
			MsgID        string          `json:"msg_id"`
			MsgContent   string          `json:"msg_content"`
			FinishReason json.RawMessage `json:"finish_reason"`
		}
		if json.Unmarshal([]byte(data), &payload) != nil {
			continue
		}
		if strings.TrimSpace(payload.MsgContent) == "" {
			continue
		}
		id := strings.TrimSpace(payload.MsgID)
		if id == "" {
			id = strings.TrimSpace(msgID.String)
		}
		item := candidate{id: id, content: payload.MsgContent}
		if isToolFinishReason(payload.FinishReason) {
			if fallback == nil {
				copy := item
				fallback = &copy
			}
			continue
		}
		chosen = &item
		chosenCompleted = true
		break
	}
	if chosen == nil {
		chosen = fallback
	}
	if chosen != nil {
		out.FinalReply = chosen.content
		out.Watermark = "mcode:" + chosen.id
		// Only a real final reply row is a completed turn. A tool-call
		// intermediate fallback is exposed so callers without a better row
		// still have content, but it must never be treated as publishable
		// while the session is running.
		out.ReplyCompleted = chosenCompleted
	}
	return out
}

func isToolFinishReason(raw json.RawMessage) bool {
	if len(raw) == 0 || string(raw) == "null" {
		return false
	}
	var text string
	if json.Unmarshal(raw, &text) != nil {
		return false
	}
	lower := strings.ToLower(strings.TrimSpace(text))
	return strings.Contains(lower, "tool")
}

func intString(v int) string {
	return strconv.Itoa(v)
}

func int64String(v int64) string {
	return strconv.FormatInt(v, 10)
}
