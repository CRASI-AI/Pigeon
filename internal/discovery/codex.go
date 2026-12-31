package discovery

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"

	"pigeon/internal/protocol"
)

const (
	maxFirstLine       = 1 << 20
	maxCodexTitleLines = 40
	maxCodexTitleBytes = 256 << 10
	maxCodexIndexBytes = 4 << 20
)

// --- Codex rollout discovery ----------------------------------------------

func (s *Scanner) discoverCodex(ctx context.Context, match workspaceMatcher) []protocol.WorkspaceSessionRef {
	root := s.defaultPath(s.options.CodexSessionsDir, ".codex", "sessions")
	if root == "" {
		return nil
	}
	candidates := walkCandidates(root, func(name string) bool {
		return strings.HasPrefix(name, "rollout-") && strings.HasSuffix(name, ".jsonl")
	})
	threadNames := readCodexSessionIndex(root)
	out := make([]protocol.WorkspaceSessionRef, 0, maxPerProvider)
	for _, candidate := range candidates {
		if ctx.Err() != nil {
			break
		}
		if len(out) >= maxPerProvider {
			break
		}
		cwd, id, ok := readCodexFirstLine(candidate.path)
		if !ok {
			continue
		}
		sessionID, valid := validSessionID(id)
		if !valid || !match.matchesPath(cwd) {
			continue
		}
		title := safeTitle(strings.TrimSpace(threadNames[sessionID]), "")
		if title == "" {
			title = safeTitle(readCodexTitle(candidate.path), "Codex 会话")
		}
		out = append(out, protocol.WorkspaceSessionRef{
			Provider: "codex", SessionID: sessionID, ShortRef: shortSessionRef(sessionID),
			Title: title, UpdatedAt: formatTimestamp(candidate.mod),
			Source: "codex rollout first line", Resumable: true, Origin: "cli",
		})
	}
	return out
}

func readCodexFirstLine(path string) (cwd, id string, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", false
	}
	defer f.Close()
	reader := bufio.NewReaderSize(io.LimitReader(f, maxFirstLine), 64*1024)
	line, err := reader.ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return "", "", false
	}
	var record map[string]json.RawMessage
	if json.Unmarshal(line, &record) != nil {
		return "", "", false
	}
	var payload map[string]json.RawMessage
	if raw, exists := record["payload"]; exists {
		if json.Unmarshal(raw, &payload) != nil {
			return "", "", false
		}
	}
	if payload == nil {
		payload = record
	}
	if raw, exists := payload["cwd"]; exists {
		_ = json.Unmarshal(raw, &cwd)
	}
	if raw, exists := payload["id"]; exists {
		_ = json.Unmarshal(raw, &id)
	}
	if strings.TrimSpace(id) == "" {
		if raw, exists := payload["session_id"]; exists {
			_ = json.Unmarshal(raw, &id)
		}
	}
	return strings.TrimSpace(cwd), strings.TrimSpace(id), strings.TrimSpace(cwd) != "" && strings.TrimSpace(id) != ""
}

// readCodexSessionIndex loads the user-visible thread names from the bounded
// JSONL index kept next to the Codex sessions directory. Missing, malformed
// or oversized indexes degrade to an empty map; only id and thread_name are
// decoded and no prompt or transcript content is read here.
func readCodexSessionIndex(sessionsRoot string) map[string]string {
	names := make(map[string]string)
	if strings.TrimSpace(sessionsRoot) == "" {
		return names
	}
	candidates := []string{
		filepath.Join(filepath.Dir(sessionsRoot), "session_index.jsonl"),
		filepath.Join(sessionsRoot, "session_index.jsonl"),
	}
	for _, path := range candidates {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			_ = f.Close()
			continue
		}
		reader := bufio.NewReaderSize(io.LimitReader(f, maxCodexIndexBytes), 64*1024)
		found := false
		for {
			line, readErr := reader.ReadBytes('\n')
			if len(line) > 0 {
				var record struct {
					ID         string `json:"id"`
					ThreadName string `json:"thread_name"`
				}
				if json.Unmarshal(line, &record) == nil {
					name := strings.TrimSpace(record.ThreadName)
					if id, ok := validSessionID(record.ID); ok && name != "" {
						names[id] = name
						found = true
					}
				}
			}
			if readErr != nil {
				break
			}
		}
		_ = f.Close()
		if found {
			break
		}
	}
	return names
}

// readCodexTitle scans only the first forty records after the session meta
// line, bounded to 256 KiB, and returns the first real user text. System
// injections (AGENTS instructions and environment tags) are skipped.
func readCodexTitle(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	reader := bufio.NewReaderSize(f, 64*1024)
	if _, err := reader.ReadBytes('\n'); err != nil {
		return ""
	}
	limited := bufio.NewReaderSize(
		io.LimitReader(reader, maxCodexTitleBytes), 64*1024,
	)
	for i := 0; i < maxCodexTitleLines; i++ {
		line, err := limited.ReadBytes('\n')
		if len(line) > 0 {
			if text := codexUserText(line); text != "" {
				return text
			}
		}
		if err != nil {
			break
		}
	}
	return ""
}

func codexUserText(line []byte) string {
	var record struct {
		Type    string `json:"type"`
		Payload struct {
			Type    string `json:"type"`
			Role    string `json:"role"`
			Message string `json:"message"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &record) != nil {
		return ""
	}
	switch {
	case record.Type == "event_msg" && record.Payload.Type == "user_message":
		return strings.TrimSpace(record.Payload.Message)
	case record.Type == "response_item" && record.Payload.Type == "message" &&
		record.Payload.Role == "user":
		parts := make([]string, 0, len(record.Payload.Content))
		for _, content := range record.Payload.Content {
			if text := strings.TrimSpace(content.Text); text != "" {
				parts = append(parts, text)
			}
		}
		text := strings.TrimSpace(strings.Join(parts, " "))
		if text == "" || strings.HasPrefix(text, "<") ||
			strings.HasPrefix(text, "# AGENTS") {
			return ""
		}
		return text
	}
	return ""
}
