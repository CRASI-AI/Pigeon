package observer

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"pigeon/internal/core"
	"pigeon/internal/protocol"
)

const (
	defaultSessionHistoryLimit   = 40
	maxSessionHistoryLimit       = 100
	maxSessionHistoryContentByte = 16 << 10
	maxHistoryScanBytes          = 64 << 20
)

type historyCandidate struct {
	id        string
	role      string
	content   string
	createdAt string
}

type historyWindow struct {
	items []historyCandidate
	total int
	title string
	note  string
}

// historyAccumulator keeps only the newest limit items while counting every
// valid message. addChronological is for append-only files; addNewest is for
// stores queried newest-first.
type historyAccumulator struct {
	limit       int
	total       int
	items       []historyCandidate
	newestFirst bool
}

func newHistoryAccumulator(limit int) *historyAccumulator {
	return &historyAccumulator{limit: limit, items: make([]historyCandidate, 0, limit)}
}

func newReverseHistoryAccumulator(limit int) *historyAccumulator {
	return &historyAccumulator{
		limit: limit, items: make([]historyCandidate, 0, limit), newestFirst: true,
	}
}

func (a *historyAccumulator) addChronological(item historyCandidate) {
	a.total++
	a.items = append(a.items, item)
	if len(a.items) > a.limit {
		a.items = a.items[len(a.items)-a.limit:]
	}
}

func (a *historyAccumulator) addNewest(item historyCandidate) {
	a.total++
	if len(a.items) < a.limit {
		a.items = append(a.items, item)
	}
}

func (a *historyAccumulator) window() historyWindow {
	out := append([]historyCandidate(nil), a.items...)
	if a.newestFirst && len(out) > 1 {
		for left, right := 0, len(out)-1; left < right; left, right = left+1, right-1 {
			out[left], out[right] = out[right], out[left]
		}
	}
	return historyWindow{items: out, total: a.total}
}

// SessionHistory reads a mounted role's local native session store strictly
// read-only and returns its most recent user/assistant messages in
// chronological order. External writes, provider mutations and token reads are
// never performed here.
func (o *Observer) SessionHistory(ctx context.Context, missionID, slot string, limit int) (protocol.SessionHistoryList, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	missionID = strings.TrimSpace(missionID)
	slot = strings.TrimSpace(slot)
	if !protocol.IsSafeRef(missionID, 128) {
		return protocol.SessionHistoryList{}, protocol.E(protocol.CodeInvalidArgument, "mission_id is invalid")
	}
	if !protocol.ValidSlot(slot) {
		return protocol.SessionHistoryList{}, protocol.E(protocol.CodeInvalidArgument, "slot is invalid")
	}
	if limit == 0 {
		limit = defaultSessionHistoryLimit
	}
	if limit < 1 {
		limit = 1
	}
	if limit > maxSessionHistoryLimit {
		limit = maxSessionHistoryLimit
	}
	out := protocol.SessionHistoryList{
		V: protocol.Version, MissionID: missionID, Slot: slot,
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Items:       []protocol.SessionHistoryItem{},
	}
	if o == nil || o.hub == nil {
		out.Note = "会话历史读取暂不可用"
		return out, nil
	}
	bindings, err := o.hub.ListObservedSessionBindings(ctx)
	if err != nil {
		return out, err
	}
	var binding *core.ObservedSessionBinding
	for index := range bindings {
		candidate := bindings[index]
		if candidate.MissionID == missionID && candidate.Slot == slot {
			binding = &candidate
			break
		}
	}
	if binding == nil {
		out.Note = "该角色尚未绑定原生会话，暂无可查看的多轮记录"
		return out, nil
	}
	out.NativeRef = strings.TrimSpace(binding.NativeRef)
	kind := normalizeProviderKind(binding.ProviderKind)
	if kind == "" {
		out.Provider = strings.TrimSpace(binding.ProviderKind)
		out.Note = "该角色尚未绑定可读取多轮记录的引擎"
		return out, nil
	}
	out.Provider = kind
	window := o.resolver.history(ctx, kind, binding.NativeRef, limit)
	out.Title = window.title
	out.Note = window.note
	out.TotalItems = window.total
	out.HasMore = window.total > limit
	out.Items = buildSessionHistoryItems(window.items, window.total-len(window.items))
	return out, nil
}

func buildSessionHistoryItems(candidates []historyCandidate, startIndex int) []protocol.SessionHistoryItem {
	out := make([]protocol.SessionHistoryItem, 0, len(candidates))
	seen := make(map[string]int, len(candidates))
	for index, candidate := range candidates {
		content, truncated := truncateHistoryContent(candidate.content)
		id := strings.TrimSpace(candidate.id)
		if id == "" {
			id = fmt.Sprintf("%s-item-%d", candidate.role, startIndex+index)
		}
		if count, exists := seen[id]; exists {
			seen[id] = count + 1
			id = fmt.Sprintf("%s-%d", id, count+1)
		} else {
			seen[id] = 1
		}
		out = append(out, protocol.SessionHistoryItem{
			ID: id, Role: candidate.role, Content: content,
			CreatedAt: strings.TrimSpace(candidate.createdAt),
			Truncated: truncated, TurnIndex: startIndex + index,
		})
	}
	return out
}

func truncateHistoryContent(content string) (string, bool) {
	if len(content) <= maxSessionHistoryContentByte {
		return content, false
	}
	raw := []byte(content)
	cutoff := maxSessionHistoryContentByte
	for cutoff > 0 && !utf8.Valid(raw[:cutoff]) {
		cutoff--
	}
	return string(raw[:cutoff]), true
}

func normalizeHistoryTimestamp(raw string) string {
	value := strings.TrimSpace(raw)
	if value == "" {
		return ""
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return ""
	}
	return parsed.UTC().Format(time.RFC3339)
}

func historyEpochMillis(value int64) string {
	if value <= 0 {
		return ""
	}
	return time.UnixMilli(value).UTC().Format(time.RFC3339)
}

type historySource struct {
	path string
	zstd string
}

func (r *providerResolver) resolveHistorySource(ctx context.Context, kind, nativeRef string) (historySource, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch kind {
	case "agy":
		if path, ok := r.findAgyHistoryTranscript(ctx, nativeRef); ok {
			return historySource{path: path}, true
		}
	case "codex":
		if path, err := r.findCodexPath(ctx, nativeRef); err == nil && path != "" {
			return historySource{path: path}, true
		}
	case "dsh":
		if path, ok := r.findDSHPath(nativeRef); ok {
			return historySource{path: path, zstd: r.zstdBinary()}, true
		}
	case "mcode":
		if path := strings.TrimSpace(r.paths.mcodeDB); path != "" {
			return historySource{path: path}, true
		}
	}
	return historySource{}, false
}

func (r *providerResolver) findAgyHistoryTranscript(ctx context.Context, nativeRef string) (string, bool) {
	preferred := ""
	for index, dbPath := range r.paths.agyDatabases {
		info, err := os.Stat(dbPath)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		db, err := openObservedSQLite(dbPath)
		if err != nil {
			continue
		}
		var marker int
		queryErr := db.QueryRowContext(ctx,
			`SELECT 1 FROM conversation_summaries WHERE conversation_id = ? LIMIT 1`,
			nativeRef).Scan(&marker)
		_ = db.Close()
		if queryErr == nil {
			if index < len(r.paths.agyBrains) {
				preferred = r.paths.agyBrains[index]
			}
			break
		}
	}
	dirs := make([]string, 0, len(r.paths.agyBrains)+1)
	if preferred != "" {
		dirs = append(dirs, preferred)
	}
	for _, dir := range r.paths.agyBrains {
		if dir == "" || dir == preferred {
			continue
		}
		dirs = append(dirs, dir)
	}
	for _, dir := range dirs {
		path := filepath.Join(dir, nativeRef, ".system_generated", "logs", "transcript.jsonl")
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() && info.Size() <= maxAgyFileBytes {
			return path, true
		}
	}
	return "", false
}

func (r *providerResolver) history(ctx context.Context, kind, nativeRef string, limit int) historyWindow {
	source, ok := r.resolveHistorySource(ctx, kind, nativeRef)
	if !ok {
		switch kind {
		case "mcode":
			return historyWindow{note: "未找到该角色的本地会话数据库"}
		default:
			return historyWindow{note: "未找到该角色的本地会话记录"}
		}
	}
	switch kind {
	case "agy":
		return parseAgyHistory(ctx, source.path, limit)
	case "codex":
		return parseCodexHistory(ctx, source.path, limit)
	case "dsh":
		if strings.TrimSpace(source.zstd) == "" {
			return historyWindow{note: "本地解压组件不可用，暂无法读取会话记录"}
		}
		return parseDSHHistory(ctx, source.path, source.zstd, limit)
	case "mcode":
		return parseMCodeHistory(ctx, source.path, nativeRef, limit)
	default:
		return historyWindow{note: "暂不支持读取该引擎的会话记录"}
	}
}

// --- shared line reader ----------------------------------------------------

func scanHistoryLines(ctx context.Context, path string, maxBytes int64, fn func(line []byte, ordinal int) bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	reader := bufio.NewReaderSize(io.LimitReader(f, maxBytes), 256<<10)
	ordinal := 0
	for {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				ordinal++
				if !fn(trimmed, ordinal) {
					return nil
				}
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			return readErr
		}
	}
}

// --- Antigravity -----------------------------------------------------------

var (
	agyUserRequestBlockRE   = regexp.MustCompile(`(?s)<USER_REQUEST>(.*?)</USER_REQUEST>`)
	agyAdditionalMetaRE     = regexp.MustCompile(`(?s)<ADDITIONAL_METADATA>.*?</ADDITIONAL_METADATA>`)
	agySettingsChangeRE     = regexp.MustCompile(`(?s)<USER_SETTINGS_CHANGE>.*?</USER_SETTINGS_CHANGE>`)
	agyUserRequestTagRE     = regexp.MustCompile(`</?USER_REQUEST>`)
	agyUserSettingsTagRE    = regexp.MustCompile(`</?USER_SETTINGS_CHANGE>`)
	agyAdditionalMetaTagRE  = regexp.MustCompile(`</?ADDITIONAL_METADATA>`)
	agyTruncatedMarkerTagRE = regexp.MustCompile(`<truncated[^>]*>`)
)

func cleanAgyUserContent(content string) string {
	parts := make([]string, 0, 2)
	if matches := agyUserRequestBlockRE.FindAllStringSubmatch(content, -1); len(matches) > 0 {
		for _, match := range matches {
			if len(match) > 1 {
				parts = append(parts, match[1])
			}
		}
	} else {
		parts = append(parts, content)
	}
	cleaned := strings.Join(parts, "\n\n")
	cleaned = agyAdditionalMetaRE.ReplaceAllString(cleaned, "")
	cleaned = agySettingsChangeRE.ReplaceAllString(cleaned, "")
	cleaned = agyUserRequestTagRE.ReplaceAllString(cleaned, "")
	cleaned = agyAdditionalMetaTagRE.ReplaceAllString(cleaned, "")
	cleaned = agyUserSettingsTagRE.ReplaceAllString(cleaned, "")
	cleaned = agyTruncatedMarkerTagRE.ReplaceAllString(cleaned, "")
	return strings.TrimSpace(cleaned)
}

func parseAgyHistory(ctx context.Context, path string, limit int) historyWindow {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return historyWindow{note: "未找到该角色的本地会话记录"}
	}
	acc := newHistoryAccumulator(limit)
	err = scanHistoryLines(ctx, path, maxHistoryScanBytes, func(line []byte, ordinal int) bool {
		var record agyTranscriptRecord
		if json.Unmarshal(line, &record) != nil {
			return true
		}
		switch record.Type {
		case "USER_INPUT":
			if record.Source != "" && record.Source != "USER_EXPLICIT" {
				return true
			}
			if record.Status != "" && record.Status != "DONE" {
				return true
			}
			content := cleanAgyUserContent(record.Content)
			if content == "" {
				return true
			}
			acc.addChronological(historyCandidate{
				id:   fmt.Sprintf("agy:%d:user:%d", record.StepIndex, ordinal),
				role: "user", content: content,
				createdAt: normalizeHistoryTimestamp(record.CreatedAt),
			})
		case "PLANNER_RESPONSE":
			if record.Source != "MODEL" || record.Status != "DONE" {
				return true
			}
			content := record.Content
			if containsString(record.TruncatedFields, "content") {
				fullPath := filepath.Join(filepath.Dir(path), "transcript_full.jsonl")
				if full, ok := agyFullTranscript(ctx, fullPath, record); ok {
					content = full
				}
			}
			if strings.TrimSpace(content) == "" {
				return true
			}
			acc.addChronological(historyCandidate{
				id:   fmt.Sprintf("agy:%d:assistant:%d", record.StepIndex, ordinal),
				role: "assistant", content: content,
				createdAt: normalizeHistoryTimestamp(record.CreatedAt),
			})
		}
		return true
	})
	if err != nil {
		return historyWindow{note: "读取本地会话记录失败，请稍后重试"}
	}
	window := acc.window()
	return window
}

// --- Codex -----------------------------------------------------------------

type codexHistoryRecord struct {
	Timestamp string `json:"timestamp"`
	Type      string `json:"type"`
	Payload   struct {
		Type    string `json:"type"`
		Role    string `json:"role"`
		Phase   string `json:"phase"`
		ID      string `json:"id"`
		Message string `json:"message"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"payload"`
}

type codexHistoryTurn struct {
	user           *historyCandidate
	userFromEvent  bool
	assistants     []historyCandidate
	finalAssistant *historyCandidate
}

func codexHistoryContentText(record codexHistoryRecord, allowUserInput bool) string {
	parts := make([]string, 0, len(record.Payload.Content))
	for _, item := range record.Payload.Content {
		if item.Type != "output_text" && item.Type != "text" &&
			!(allowUserInput && item.Type == "input_text") {
			continue
		}
		if strings.TrimSpace(item.Text) != "" {
			parts = append(parts, item.Text)
		}
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

func parseCodexHistory(ctx context.Context, path string, limit int) historyWindow {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return historyWindow{note: "未找到该角色的本地会话记录"}
	}
	var (
		turns   []*codexHistoryTurn
		current = &codexHistoryTurn{}
		flush   = func() {
			if current.user != nil || current.finalAssistant != nil || len(current.assistants) > 0 {
				turns = append(turns, current)
			}
			current = &codexHistoryTurn{}
		}
	)
	err = scanHistoryLines(ctx, path, maxHistoryScanBytes, func(line []byte, ordinal int) bool {
		var record codexHistoryRecord
		if json.Unmarshal(line, &record) != nil {
			return true
		}
		switch record.Type {
		case "event_msg":
			if record.Payload.Type != "user_message" {
				return true
			}
			text := strings.TrimSpace(record.Payload.Message)
			if text == "" {
				text = codexHistoryContentText(record, true)
			}
			if text == "" {
				return true
			}
			candidate := historyCandidate{
				id: record.Payload.ID, role: "user", content: text,
				createdAt: normalizeHistoryTimestamp(record.Timestamp),
			}
			if candidate.id == "" {
				candidate.id = fmt.Sprintf("codex:user-event:%d", ordinal)
			}
			if current.user == nil {
				current.user = &candidate
				current.userFromEvent = true
			} else if current.finalAssistant != nil || len(current.assistants) > 0 {
				flush()
				current.user = &candidate
				current.userFromEvent = true
			} else if !current.userFromEvent {
				if strings.TrimSpace(current.user.content) != text {
					current.user = &candidate
					current.userFromEvent = true
				}
			} else if strings.TrimSpace(current.user.content) != text {
				flush()
				current.user = &candidate
				current.userFromEvent = true
			}
		case "response_item":
			if record.Payload.Type != "message" {
				return true
			}
			switch record.Payload.Role {
			case "user":
				text := codexHistoryContentText(record, true)
				if text == "" {
					text = strings.TrimSpace(record.Payload.Message)
				}
				if text == "" {
					return true
				}
				candidate := historyCandidate{
					id: record.Payload.ID, role: "user", content: text,
					createdAt: normalizeHistoryTimestamp(record.Timestamp),
				}
				if candidate.id == "" {
					candidate.id = fmt.Sprintf("codex:user:%d", ordinal)
				}
				if current.user == nil {
					current.user = &candidate
					current.userFromEvent = false
				} else if current.finalAssistant != nil || len(current.assistants) > 0 {
					flush()
					current.user = &candidate
					current.userFromEvent = false
				} else if current.userFromEvent {
					// An event_msg user_message already represents this turn; keep
					// it unless the fallback differs materially.
					if strings.TrimSpace(current.user.content) != text &&
						!strings.Contains(text, strings.TrimSpace(current.user.content)) {
						return true
					}
				} else if strings.TrimSpace(current.user.content) != text {
					// Two distinct response_item user messages with no assistant
					// reply in between are still separate human turns.
					flush()
					current.user = &candidate
					current.userFromEvent = false
				}
			case "assistant":
				text := codexHistoryContentText(record, false)
				if text == "" {
					return true
				}
				candidate := historyCandidate{
					id: record.Payload.ID, role: "assistant", content: text,
					createdAt: normalizeHistoryTimestamp(record.Timestamp),
				}
				if candidate.id == "" {
					candidate.id = fmt.Sprintf("codex:assistant:%d", ordinal)
				}
				if record.Payload.Phase == "final_answer" {
					copy := candidate
					current.finalAssistant = &copy
				} else {
					current.assistants = append(current.assistants, candidate)
				}
			}
		}
		return true
	})
	if err != nil {
		return historyWindow{note: "读取本地会话记录失败，请稍后重试"}
	}
	flush()
	acc := newHistoryAccumulator(limit)
	for _, turn := range turns {
		if turn.user != nil {
			acc.addChronological(*turn.user)
		}
		if turn.finalAssistant != nil {
			acc.addChronological(*turn.finalAssistant)
		} else if len(turn.assistants) > 0 {
			acc.addChronological(turn.assistants[len(turn.assistants)-1])
		}
	}
	return acc.window()
}

// --- DSH -------------------------------------------------------------------

type dshHistoryRecord struct {
	Type string `json:"type"`
	Seq  int64  `json:"seq"`
	Time int64  `json:"time"`
	Data struct {
		Message struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"message"`
		Content json.RawMessage `json:"content"`
		Source  struct {
			Kind string `json:"kind"`
		} `json:"source"`
		Role  string `json:"role"`
		ID    string `json:"id"`
		Title string `json:"title"`
	} `json:"data"`
}

func dshTextBlocks(raw json.RawMessage) string {
	if len(raw) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return ""
	}
	var direct string
	if json.Unmarshal(raw, &direct) == nil {
		return strings.TrimSpace(direct)
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	parts := make([]string, 0, len(blocks))
	for _, block := range blocks {
		if block.Type == "text" && strings.TrimSpace(block.Text) != "" {
			parts = append(parts, block.Text)
		}
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

func parseDSHHistory(ctx context.Context, path, zstd string, limit int) historyWindow {
	cmd := exec.CommandContext(ctx, zstd, "-dc", path)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return historyWindow{note: "读取本地会话记录失败，请稍后重试"}
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return historyWindow{note: "读取本地会话记录失败，请稍后重试"}
	}
	reader := bufio.NewReaderSize(stdout, 256<<10)
	acc := newHistoryAccumulator(limit)
	title := ""
	ordinal := 0
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				ordinal++
				var record dshHistoryRecord
				if json.Unmarshal(trimmed, &record) == nil {
					switch record.Type {
					case "session/title":
						if value := strings.TrimSpace(record.Data.Title); value != "" {
							title = value
						}
					case "user/message":
						kind := strings.TrimSpace(record.Data.Source.Kind)
						if kind != "" && kind != "user" {
							break
						}
						if kind == "" && record.Data.Role != "" && record.Data.Role != "user" {
							break
						}
						content := dshTextBlocks(record.Data.Content)
						if content == "" {
							break
						}
						id := strings.TrimSpace(record.Data.ID)
						if id == "" {
							id = fmt.Sprintf("dsh:%d:user:%d", record.Seq, ordinal)
						}
						acc.addChronological(historyCandidate{
							id: id, role: "user", content: content,
							createdAt: historyEpochMillis(record.Time),
						})
					case "assistant/message":
						if record.Data.Message.Role != "" &&
							record.Data.Message.Role != "assistant" {
							break
						}
						content := dshTextBlocks(record.Data.Message.Content)
						if content == "" {
							break
						}
						acc.addChronological(historyCandidate{
							id:   fmt.Sprintf("dsh:%d:assistant:%d", record.Seq, ordinal),
							role: "assistant", content: content,
							createdAt: historyEpochMillis(record.Time),
						})
					}
				}
			}
		}
		if readErr != nil {
			break
		}
	}
	if waitErr := cmd.Wait(); waitErr != nil {
		return historyWindow{note: "读取本地会话记录失败，请稍后重试"}
	}
	window := acc.window()
	window.title = title
	return window
}

// --- MiniMax ---------------------------------------------------------------

func parseMCodeHistory(ctx context.Context, path, nativeRef string, limit int) historyWindow {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return historyWindow{note: "未找到该角色的本地会话数据库"}
	}
	db, err := openObservedSQLite(path)
	if err != nil {
		return historyWindow{note: "读取本地会话记录失败，请稍后重试"}
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx,
		`SELECT msg_id, role, created_at_ms, data_json
		   FROM local_runtime_message_rows
		  WHERE session_id = ? AND role IN ('user','assistant')
		  ORDER BY created_at_ms DESC`, nativeRef)
	if err != nil {
		return historyWindow{note: "读取本地会话记录失败，请稍后重试"}
	}
	defer rows.Close()
	acc := newReverseHistoryAccumulator(limit)
	ordinal := 0
	for rows.Next() {
		var msgID sql.NullString
		var role string
		var createdAtMS int64
		var dataJSON string
		if err := rows.Scan(&msgID, &role, &createdAtMS, &dataJSON); err != nil {
			continue
		}
		ordinal++
		if role != "user" && role != "assistant" {
			continue
		}
		var payload struct {
			MsgID      string `json:"msg_id"`
			Role       string `json:"role"`
			MsgContent string `json:"msg_content"`
		}
		if json.Unmarshal([]byte(dataJSON), &payload) != nil {
			continue
		}
		content := payload.MsgContent
		if strings.TrimSpace(content) == "" {
			continue
		}
		id := strings.TrimSpace(payload.MsgID)
		if id == "" {
			id = strings.TrimSpace(msgID.String)
		}
		if id == "" {
			id = fmt.Sprintf("mcode:%s:%d", role, ordinal)
		}
		acc.addNewest(historyCandidate{
			id: id, role: role, content: content,
			createdAt: historyEpochMillis(createdAtMS),
		})
	}
	if err := rows.Err(); err != nil {
		return historyWindow{note: "读取本地会话记录失败，请稍后重试"}
	}
	window := acc.window()
	return window
}
