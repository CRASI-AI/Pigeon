package core

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

// maxWorkspaceFilePreviewBytes bounds the text returned by one workspace file
// preview. The complete file is still streamed to validate UTF-8 and count
// lines, but only this prefix ever leaves the Hub.
const maxWorkspaceFilePreviewBytes = 128 << 10

// ReadWorkspaceFile returns an authenticated, read-only preview of one regular
// text file inside the mission's bound workspace roots (primary_path and
// extra_paths). Every path is cleaned and resolved through EvalSymlinks before
// containment is checked, so traversal segments and symlink escapes cannot
// read outside the allowed roots. Credential-like names are always denied.
func (h *Hub) ReadWorkspaceFile(
	ctx context.Context, missionID, rawPath string, startLine, endLine int,
) (protocol.WorkspaceFilePreview, error) {
	missionID = strings.TrimSpace(missionID)
	if !protocol.IsSafeRef(missionID, 128) {
		return protocol.WorkspaceFilePreview{}, protocol.E(protocol.CodeInvalidArgument, "mission_id is invalid")
	}
	trimmedPath := strings.TrimSpace(rawPath)
	if trimmedPath == "" {
		return protocol.WorkspaceFilePreview{}, protocol.E(protocol.CodeInvalidArgument, "path is required")
	}
	if strings.IndexByte(trimmedPath, 0) >= 0 {
		return protocol.WorkspaceFilePreview{}, protocol.E(protocol.CodeInvalidArgument, "path is invalid")
	}

	var mission store.Mission
	err := h.st.Read(ctx, func(q *store.Queries) error {
		var lookupErr error
		mission, lookupErr = q.GetMission(ctx, missionID)
		return lookupErr
	})
	if errors.Is(err, store.ErrNotFound) {
		return protocol.WorkspaceFilePreview{}, protocol.E(protocol.CodeNotFound, "mission not found")
	}
	if err != nil {
		return protocol.WorkspaceFilePreview{}, protocol.E(protocol.CodeUnavailable, "mission unavailable")
	}
	if strings.TrimSpace(mission.WorkspaceKey) == "" {
		return protocol.WorkspaceFilePreview{}, protocol.E(protocol.CodeNotFound, "该群聊尚未绑定工作区目录")
	}

	binding, err := h.GetWorkspaceBinding(ctx, mission.WorkspaceKey)
	if err != nil {
		var pe *protocol.Error
		if errors.As(err, &pe) && pe.Code == protocol.CodeNotFound {
			return protocol.WorkspaceFilePreview{}, protocol.E(protocol.CodeNotFound, "该群聊尚未绑定工作区目录")
		}
		return protocol.WorkspaceFilePreview{}, err
	}

	primaryClean := filepath.Clean(strings.TrimSpace(binding.PrimaryPath))
	if !filepath.IsAbs(primaryClean) {
		return protocol.WorkspaceFilePreview{}, protocol.E(protocol.CodeUnavailable, "工作区目录当前不可用")
	}
	primaryReal, primaryErr := filepath.EvalSymlinks(primaryClean)
	if primaryErr != nil {
		return protocol.WorkspaceFilePreview{}, protocol.E(protocol.CodeUnavailable, "工作区目录当前不可用")
	}
	primaryReal = filepath.Clean(primaryReal)
	if info, statErr := os.Stat(primaryReal); statErr != nil || !info.IsDir() {
		return protocol.WorkspaceFilePreview{}, protocol.E(protocol.CodeUnavailable, "工作区目录当前不可用")
	}

	roots := make([]string, 0, len(binding.ExtraPaths)+1)
	seenRoots := map[string]struct{}{primaryReal: {}}
	roots = append(roots, primaryReal)
	for _, extra := range binding.ExtraPaths {
		extraClean := filepath.Clean(strings.TrimSpace(extra))
		if !filepath.IsAbs(extraClean) {
			continue
		}
		extraReal, extraErr := filepath.EvalSymlinks(extraClean)
		if extraErr != nil {
			continue
		}
		extraReal = filepath.Clean(extraReal)
		info, statErr := os.Stat(extraReal)
		if statErr != nil || !info.IsDir() {
			continue
		}
		if _, ok := seenRoots[extraReal]; ok {
			continue
		}
		seenRoots[extraReal] = struct{}{}
		roots = append(roots, extraReal)
	}

	var candidate string
	if filepath.IsAbs(trimmedPath) {
		candidate = filepath.Clean(trimmedPath)
	} else {
		candidate = filepath.Clean(filepath.Join(primaryClean, trimmedPath))
	}
	if isSensitiveWorkspacePath(trimmedPath) || isSensitiveWorkspacePath(candidate) {
		return protocol.WorkspaceFilePreview{}, protocol.E(
			protocol.CodeDenied, "出于安全策略，不允许远程查看敏感凭证或密钥文件",
		)
	}

	realTarget, resolveErr := filepath.EvalSymlinks(candidate)
	if resolveErr != nil {
		if errors.Is(resolveErr, os.ErrNotExist) {
			return protocol.WorkspaceFilePreview{}, protocol.E(protocol.CodeNotFound, "文件不存在")
		}
		return protocol.WorkspaceFilePreview{}, protocol.E(protocol.CodeInvalidArgument, "文件路径不可用")
	}
	realTarget = filepath.Clean(realTarget)

	_, relativePath, contained := workspaceContainingRoot(roots, realTarget)
	if !contained {
		return protocol.WorkspaceFilePreview{}, protocol.E(
			protocol.CodeDenied, "只能查看该群聊工作区内的文件",
		)
	}
	if isSensitiveWorkspacePath(relativePath) || isSensitiveWorkspacePath(realTarget) {
		return protocol.WorkspaceFilePreview{}, protocol.E(
			protocol.CodeDenied, "出于安全策略，不允许远程查看敏感凭证或密钥文件",
		)
	}

	info, statErr := os.Stat(realTarget)
	if statErr != nil {
		return protocol.WorkspaceFilePreview{}, protocol.E(protocol.CodeNotFound, "文件不存在")
	}
	if !info.Mode().IsRegular() {
		return protocol.WorkspaceFilePreview{}, protocol.E(protocol.CodeInvalidArgument, "仅支持读取常规文件")
	}

	file, openErr := os.Open(realTarget)
	if openErr != nil {
		return protocol.WorkspaceFilePreview{}, protocol.E(protocol.CodeUnavailable, "文件暂时无法读取")
	}
	defer file.Close()
	openedInfo, openedStatErr := file.Stat()
	if openedStatErr != nil || !openedInfo.Mode().IsRegular() || !os.SameFile(info, openedInfo) {
		return protocol.WorkspaceFilePreview{}, protocol.E(protocol.CodeUnavailable, "文件暂时无法读取")
	}

	content, totalLines, truncated, binary, readErr := readWorkspaceTextPreview(
		file, maxWorkspaceFilePreviewBytes,
	)
	if readErr != nil {
		return protocol.WorkspaceFilePreview{}, protocol.E(protocol.CodeUnavailable, "文件暂时无法读取")
	}
	if binary {
		return protocol.WorkspaceFilePreview{}, protocol.E(
			protocol.CodeInvalidArgument, "暂仅支持预览文本、Markdown 与代码文件",
		)
	}

	kind, language := workspaceFileKindAndLanguage(filepath.Base(realTarget))
	highlightStart, highlightEnd := normalizeWorkspaceHighlight(startLine, endLine, totalLines)
	return protocol.WorkspaceFilePreview{
		V:              protocol.Version,
		MissionID:      missionID,
		WorkspaceKey:   binding.WorkspaceKey,
		DisplayName:    filepath.Base(realTarget),
		RelativePath:   relativePath,
		Kind:           kind,
		Language:       language,
		Content:        content,
		TotalLines:     totalLines,
		HighlightStart: highlightStart,
		HighlightEnd:   highlightEnd,
		Bytes:          openedInfo.Size(),
		Truncated:      truncated,
		ModifiedAt:     openedInfo.ModTime().UTC().Format(time.RFC3339),
	}, nil
}

// workspaceContainingRoot returns the most specific allowed root that contains
// target and the slash-normalized relative path below that root.
func workspaceContainingRoot(roots []string, target string) (string, string, bool) {
	bestRoot := ""
	bestRelative := ""
	for _, root := range roots {
		rel, err := filepath.Rel(root, target)
		if err != nil || filepath.IsAbs(rel) || rel == "." ||
			rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		if len(root) > len(bestRoot) {
			bestRoot = root
			bestRelative = filepath.ToSlash(rel)
		}
	}
	if bestRoot == "" {
		return "", "", false
	}
	return bestRoot, bestRelative, true
}

// isSensitiveWorkspacePath rejects credential, key and private configuration
// file names. It operates on both the requested path and the resolved path so
// a safe-looking symlink cannot alias a sensitive file.
func isSensitiveWorkspacePath(path string) bool {
	slash := filepath.ToSlash(path)
	parts := strings.Split(slash, "/")
	for i, part := range parts {
		lower := strings.ToLower(strings.TrimSpace(part))
		if lower == "" || lower == "." || lower == ".." {
			continue
		}
		if lower == ".git" && i+1 < len(parts) && strings.ToLower(parts[i+1]) == "config" {
			return true
		}
		if lower == ".ssh" || lower == ".aws" || lower == ".gnupg" {
			return true
		}
		if lower == ".env" || strings.HasPrefix(lower, ".env.") {
			return true
		}
		if strings.HasPrefix(lower, ".credentials") || strings.Contains(lower, "secret") {
			return true
		}
		if lower == ".git-credentials" || lower == ".netrc" ||
			lower == ".npmrc" || lower == ".pypirc" || lower == "auth.json" {
			return true
		}
		for _, idPrefix := range []string{"id_rsa", "id_ed25519", "id_dsa", "id_ecdsa"} {
			if lower == idPrefix || strings.HasPrefix(lower, idPrefix+".") {
				return true
			}
		}
		switch filepath.Ext(lower) {
		case ".p8", ".pem", ".key", ".p12", ".pfx", ".jks", ".keystore", ".mobileprovision":
			return true
		}
	}
	return false
}

// workspaceFileKindAndLanguage maps a file name to the neutral preview kind
// and language label consumed by the clients. Unknown text stays plain text.
func workspaceFileKindAndLanguage(name string) (string, string) {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch lower {
	case "makefile", "gnumakefile":
		return "code", "makefile"
	case "dockerfile", "containerfile":
		return "code", "dockerfile"
	}
	if strings.HasSuffix(lower, ".dockerfile") {
		return "code", "dockerfile"
	}
	ext := strings.ToLower(filepath.Ext(lower))
	switch ext {
	case ".md", ".markdown", ".mdx":
		return "markdown", "markdown"
	case ".go":
		return "code", "go"
	case ".swift":
		return "code", "swift"
	case ".py", ".pyi", ".pyw":
		return "code", "python"
	case ".ts", ".tsx", ".mts", ".cts":
		return "code", "typescript"
	case ".js", ".jsx", ".mjs", ".cjs":
		return "code", "javascript"
	case ".json", ".jsonc", ".json5":
		return "code", "json"
	case ".yaml", ".yml":
		return "code", "yaml"
	case ".toml":
		return "code", "toml"
	case ".sh", ".bash", ".zsh", ".fish", ".ksh":
		return "code", "shell"
	case ".sql":
		return "code", "sql"
	case ".html", ".htm", ".xhtml", ".vue", ".svelte":
		return "code", "html"
	case ".css", ".scss", ".sass", ".less":
		return "code", "css"
	case ".xml", ".plist", ".xsd", ".svg":
		return "code", "xml"
	case ".c", ".h":
		return "code", "c"
	case ".cpp", ".cc", ".cxx", ".hpp", ".hh", ".hxx":
		return "code", "cpp"
	case ".rs":
		return "code", "rust"
	case ".java":
		return "code", "java"
	case ".kt", ".kts":
		return "code", "kotlin"
	case ".rb", ".rake", ".gemspec":
		return "code", "ruby"
	case ".php":
		return "code", "php"
	case ".cs":
		return "code", "csharp"
	case ".scala", ".sc":
		return "code", "scala"
	case ".lua":
		return "code", "lua"
	case ".dart":
		return "code", "dart"
	case ".r":
		return "code", "r"
	case ".proto":
		return "code", "protobuf"
	case ".graphql", ".gql":
		return "code", "graphql"
	case ".ini", ".cfg", ".conf", ".properties", ".editorconfig":
		return "code", "ini"
	case ".diff", ".patch":
		return "code", "diff"
	case ".mk", ".make":
		return "code", "makefile"
	case ".gradle":
		return "code", "gradle"
	case ".groovy":
		return "code", "groovy"
	case ".bat", ".cmd":
		return "code", "batch"
	case ".ps1":
		return "code", "powershell"
	default:
		return "text", "text"
	}
}

// normalizeWorkspaceHighlight produces a 1-based, ordered, in-range highlight
// interval. A zero pair means the link carried no line anchor.
func normalizeWorkspaceHighlight(startLine, endLine, totalLines int) (int, int) {
	if startLine <= 0 && endLine <= 0 {
		return 0, 0
	}
	if startLine <= 0 {
		startLine = 1
	}
	if endLine <= 0 || endLine < startLine {
		endLine = startLine
	}
	if totalLines <= 0 {
		return 0, 0
	}
	if startLine > totalLines {
		startLine = totalLines
	}
	if endLine > totalLines {
		endLine = totalLines
	}
	if endLine < startLine {
		endLine = startLine
	}
	return startLine, endLine
}

// readWorkspaceTextPreview streams a file from the beginning, rejects NUL
// bytes and invalid UTF-8 anywhere in the file, counts every line, and keeps
// at most maxBytes of valid UTF-8 content. The prefix is cut only on a rune
// boundary so the returned content is always valid UTF-8.
func readWorkspaceTextPreview(
	reader io.Reader, maxBytes int,
) (string, int, bool, bool, error) {
	if maxBytes <= 0 {
		maxBytes = maxWorkspaceFilePreviewBytes
	}
	buffered := bufio.NewReaderSize(reader, 64<<10)
	var content bytes.Buffer
	truncated := false
	totalLines := 0
	sawAny := false
	lastWasNewline := false
	for {
		r, size, err := buffered.ReadRune()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", 0, false, false, err
		}
		if r == utf8.RuneError && size == 1 {
			return "", 0, false, true, nil
		}
		if r == 0 {
			return "", 0, false, true, nil
		}
		sawAny = true
		if r == '\n' {
			totalLines++
			lastWasNewline = true
		} else {
			lastWasNewline = false
		}
		if content.Len()+size <= maxBytes {
			_, _ = content.WriteRune(r)
		} else {
			truncated = true
		}
	}
	if sawAny && !lastWasNewline {
		totalLines++
	}
	return content.String(), totalLines, truncated, false, nil
}
