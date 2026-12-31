package discovery

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf16"

	"pigeon/internal/protocol"
)

const (
	maxDSHTitleLines = 30
	maxDSHTitleBytes = 32 << 10
)

// --- DSH session directory discovery --------------------------------------

func encodeDSHPath(path string) string {
	value := filepath.ToSlash(filepath.Clean(path))
	value = strings.Trim(value, "/")
	var b strings.Builder
	for _, r := range value {
		switch {
		case r == '/':
			b.WriteByte('-')
		case r > 127:
			for _, unit := range utf16.Encode([]rune{r}) {
				fmt.Fprintf(&b, "~%04X~", unit)
			}
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func dshBucketNames(binding protocol.WorkspaceBinding) map[string]struct{} {
	names := make(map[string]struct{})
	rawInputs := make([]string, 0, 1+len(binding.ExtraPaths))
	rawInputs = append(rawInputs, binding.PrimaryPath)
	rawInputs = append(rawInputs, binding.ExtraPaths...)
	raws := make([]string, 0, 2*len(rawInputs))
	for _, raw := range rawInputs {
		if raw != "" {
			raws = append(raws, raw)
		}
	}
	for i := range raws {
		raws[i] = canonicalPath(raws[i])
	}
	raws = append(raws, binding.PrimaryPath)
	raws = append(raws, binding.ExtraPaths...)
	for _, raw := range raws {
		if raw == "" {
			continue
		}
		encoded := encodeDSHPath(raw)
		if encoded == "" {
			continue
		}
		names["--"+encoded+"--"] = struct{}{}
		names["-"+encoded] = struct{}{}
		slashEncoded := strings.ReplaceAll(filepath.ToSlash(filepath.Clean(raw)), "/", "-")
		names["--"+strings.TrimLeft(slashEncoded, "-")+"--"] = struct{}{}
	}
	return names
}

func (s *Scanner) discoverDSH(ctx context.Context, match workspaceMatcher, binding protocol.WorkspaceBinding) []protocol.WorkspaceSessionRef {
	root := s.defaultPath(s.options.DSHSessionsDir, ".dsh", "sessions")
	if root == "" {
		return nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	buckets := dshBucketNames(binding)
	out := make([]protocol.WorkspaceSessionRef, 0, maxPerProvider)
	type found struct {
		ref  protocol.WorkspaceSessionRef
		mod  time.Time
		path string
	}
	matches := make([]found, 0)
	for _, bucket := range entries {
		if ctx.Err() != nil {
			break
		}
		if !bucket.IsDir() {
			continue
		}
		if _, ok := buckets[bucket.Name()]; !ok {
			continue
		}
		bucketPath := filepath.Join(root, bucket.Name())
		sessionDirs, err := os.ReadDir(bucketPath)
		if err != nil {
			continue
		}
		for _, sessionDir := range sessionDirs {
			if !sessionDir.IsDir() {
				continue
			}
			sessionID, valid := validSessionID(sessionDir.Name())
			if !valid {
				continue
			}
			sessionFile := filepath.Join(bucketPath, sessionDir.Name(), "session.v4.jsonl.zstd")
			info, err := os.Stat(sessionFile)
			if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
				continue
			}
			matches = append(matches, found{
				ref: protocol.WorkspaceSessionRef{
					Provider: "dsh", SessionID: sessionID, ShortRef: shortSessionRef(sessionID),
					Title: "DSF 会话", UpdatedAt: formatTimestamp(info.ModTime()),
					Source: "dsh session.v4 directory", Resumable: true, Origin: "cli",
				},
				mod:  info.ModTime(),
				path: sessionFile,
			})
		}
	}
	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].mod.Equal(matches[j].mod) {
			return matches[i].ref.SessionID > matches[j].ref.SessionID
		}
		return matches[i].mod.After(matches[j].mod)
	})
	for _, item := range matches {
		if len(out) >= maxPerProvider {
			break
		}
		ref := item.ref
		ref.Title = readDSHTitle(ctx, item.path)
		out = append(out, ref)
	}
	_ = match
	return out
}

// lookPathZstd mirrors exec.LookPath without importing os/exec, which the
// immutable discovery leaf deliberately forbids. It only scans PATH for an
// executable regular file.
func lookPathZstd() (string, bool) {
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			dir = "."
		}
		candidate := filepath.Join(dir, "zstd")
		info, err := os.Stat(candidate)
		if err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
			continue
		}
		return candidate, true
	}
	return "", false
}

// readDSHTitle decompresses at most the first 32 KiB / 30 lines of one DSH
// session and reaps the zstd child immediately after the first user text is
// found. A missing zstd binary degrades to the static, redacted fallback.
func readDSHTitle(ctx context.Context, path string) string {
	zstdPath, ok := lookPathZstd()
	if !ok {
		return "DSF 会话"
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return "DSF 会话"
	}
	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		return "DSF 会话"
	}
	proc, err := os.StartProcess(zstdPath, []string{zstdPath, "-dc", path}, &os.ProcAttr{
		Files: []*os.File{nil, writeEnd, nil},
	})
	_ = writeEnd.Close()
	if err != nil {
		_ = readEnd.Close()
		return "DSF 会话"
	}
	contextDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = proc.Kill()
		case <-contextDone:
		}
	}()
	title := extractDSHTitle(io.LimitReader(readEnd, maxDSHTitleBytes))
	close(contextDone)
	if proc != nil {
		_ = proc.Kill()
	}
	_, _ = proc.Wait()
	_ = readEnd.Close()
	if title == "" {
		return "DSF 会话"
	}
	return safeTitle(title, "DSF 会话")
}

func extractDSHTitle(reader io.Reader) string {
	buffered := bufio.NewReaderSize(reader, 32*1024)
	for i := 0; i < maxDSHTitleLines; i++ {
		line, err := buffered.ReadBytes('\n')
		if len(line) > 0 {
			if text := dshUserText(line); text != "" {
				if cleaned := stripLeadingTitleNoise(text); cleaned != "" {
					return cleaned
				}
			}
		}
		if err != nil {
			break
		}
	}
	return ""
}

// dshUserText accepts only records whose source kind is a real user message.
// DSH also emits approval changes, skill catalogs and runtime context as
// user-role inbox inserts; those must never become a session title.
func dshUserText(line []byte) string {
	var record struct {
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(line, &record) != nil {
		return ""
	}
	switch record.Type {
	case "agent/inbox/spliced":
		var data struct {
			Inserted []struct {
				Role    string          `json:"role"`
				Source  json.RawMessage `json:"source"`
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"inserted"`
		}
		if json.Unmarshal(record.Data, &data) != nil {
			return ""
		}
		for _, item := range data.Inserted {
			if item.Role != "" && item.Role != "user" {
				continue
			}
			if !dshSourceIsUser(item.Source) {
				continue
			}
			if text := joinTextContent(item.Content); text != "" {
				return text
			}
		}
	case "user/message":
		var data struct {
			Role    string          `json:"role"`
			Source  json.RawMessage `json:"source"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			Text string `json:"text"`
		}
		if json.Unmarshal(record.Data, &data) != nil {
			return ""
		}
		if data.Role != "" && data.Role != "user" {
			return ""
		}
		if !dshSourceIsUser(data.Source) {
			return ""
		}
		if text := joinTextContent(data.Content); text != "" {
			return text
		}
		return strings.TrimSpace(data.Text)
	}
	return ""
}

func joinTextContent(content []struct {
	Type string `json:"type"`
	Text string `json:"text"`
}) string {
	parts := make([]string, 0, len(content))
	for _, item := range content {
		if text := strings.TrimSpace(item.Text); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}

func dshSourceIsUser(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	var source struct {
		Kind string `json:"kind"`
	}
	if json.Unmarshal(raw, &source) == nil {
		return source.Kind == "" || source.Kind == "user"
	}
	var kind string
	if json.Unmarshal(raw, &kind) == nil {
		return kind == "" || kind == "user"
	}
	return true
}
