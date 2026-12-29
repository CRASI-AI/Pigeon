package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"pigeon/internal/protocol"
)

func newWorkspaceFileTestEnv(t *testing.T) (*testEnv, string, string) {
	t.Helper()
	e := newTestEnv(t, nil, nil)
	device, _ := pairTestDevice(t, e, "workspace reader", "macos")
	primary := filepath.Join(e.base, "workspace")
	extra := filepath.Join(e.base, "extra")
	for _, dir := range []string{primary, extra} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	_, err := e.h.HandleDeviceCommand(context.Background(), device.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_workspace_files_bind",
		Action: protocol.CommandUpsertWorkspace, ExpectedRev: 0,
		WorkspaceKey: e.mission.WorkspaceKey, WorkspacePrimaryPath: primary,
		WorkspaceExtraPaths: []string{extra}, WorkspaceDefaultPermission: protocol.WorkspacePermissionReadOnly,
	})
	if err != nil {
		t.Fatalf("bind workspace: %v", err)
	}
	return e, primary, extra
}

func writeWorkspaceFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func requireWorkspaceFileDenied(t *testing.T, err error, message string) {
	t.Helper()
	var pe *protocol.Error
	if !protocolErrorIs(err, &pe) {
		t.Fatalf("error = %v, want protocol error %s", err, message)
	}
	if pe.Code != protocol.CodeDenied {
		t.Fatalf("error code = %s, want DENIED (%v)", pe.Code, err)
	}
	if message != "" && pe.Message != message {
		t.Fatalf("error message = %q, want %q", pe.Message, message)
	}
}

func protocolErrorIs(err error, target **protocol.Error) bool {
	pe, ok := err.(*protocol.Error)
	if ok {
		*target = pe
	}
	return ok
}

func TestReadWorkspaceFileReadsMarkdownAndCode(t *testing.T) {
	e, primary, extra := newWorkspaceFileTestEnv(t)
	ctx := context.Background()
	writeWorkspaceFile(t, filepath.Join(primary, "README.md"), "# 项目\n\n第一行\n第二行\n")
	writeWorkspaceFile(t, filepath.Join(primary, "main.go"), "package main\n\nfunc main() {}\n")
	writeWorkspaceFile(t, filepath.Join(extra, "Sources", "App.swift"), "let value = 1\n")

	md, err := e.h.ReadWorkspaceFile(ctx, e.mission.ID, "README.md", 1, 0)
	if err != nil {
		t.Fatalf("read markdown: %v", err)
	}
	if md.Kind != "markdown" || md.Language != "markdown" {
		t.Fatalf("markdown classification = %s/%s", md.Kind, md.Language)
	}
	if md.DisplayName != "README.md" || md.RelativePath != "README.md" {
		t.Fatalf("markdown identity = %q %q", md.DisplayName, md.RelativePath)
	}
	if md.MissionID != e.mission.ID || md.WorkspaceKey != e.mission.WorkspaceKey {
		t.Fatalf("markdown envelope = %+v", md)
	}
	if md.TotalLines != 4 || md.Bytes != int64(len("# 项目\n\n第一行\n第二行\n")) || md.Truncated {
		t.Fatalf("markdown metadata = %+v", md)
	}
	if md.HighlightStart != 1 || md.HighlightEnd != 1 {
		t.Fatalf("markdown highlight = %d-%d", md.HighlightStart, md.HighlightEnd)
	}
	if md.Content != "# 项目\n\n第一行\n第二行\n" {
		t.Fatalf("markdown content = %q", md.Content)
	}
	if !strings.HasSuffix(md.ModifiedAt, "Z") {
		t.Fatalf("modified_at = %q, want RFC3339 UTC", md.ModifiedAt)
	}

	goPreview, err := e.h.ReadWorkspaceFile(
		ctx, e.mission.ID, filepath.Join(primary, "main.go"), 3, 1,
	)
	if err != nil {
		t.Fatalf("read go absolute: %v", err)
	}
	if goPreview.Kind != "code" || goPreview.Language != "go" ||
		goPreview.RelativePath != "main.go" {
		t.Fatalf("go classification = %+v", goPreview)
	}
	if goPreview.HighlightStart != 3 || goPreview.HighlightEnd != 3 {
		t.Fatalf("go highlight normalization = %d-%d", goPreview.HighlightStart, goPreview.HighlightEnd)
	}

	swiftPreview, err := e.h.ReadWorkspaceFile(
		ctx, e.mission.ID, filepath.Join(extra, "Sources", "App.swift"), 0, 0,
	)
	if err != nil {
		t.Fatalf("read extra swift: %v", err)
	}
	if swiftPreview.Kind != "code" || swiftPreview.Language != "swift" ||
		swiftPreview.RelativePath != "Sources/App.swift" ||
		swiftPreview.HighlightStart != 0 || swiftPreview.HighlightEnd != 0 {
		t.Fatalf("swift preview = %+v", swiftPreview)
	}

	textPreview, err := e.h.ReadWorkspaceFile(ctx, e.mission.ID, "README", 0, 0)
	if err == nil {
		t.Fatalf("missing file unexpectedly read: %+v", textPreview)
	}
	requireProtocolCode(t, err, protocol.CodeNotFound)

	writeWorkspaceFile(t, filepath.Join(primary, "notes.txt"), "plain text\n")
	textPreview, err = e.h.ReadWorkspaceFile(ctx, e.mission.ID, "notes.txt", 0, 10)
	if err != nil {
		t.Fatalf("read text: %v", err)
	}
	if textPreview.Kind != "text" || textPreview.Language != "text" ||
		textPreview.HighlightStart != 1 || textPreview.HighlightEnd != 1 {
		t.Fatalf("text preview = %+v", textPreview)
	}
}

func TestReadWorkspaceFileRejectsTraversalSymlinkAndSensitiveFiles(t *testing.T) {
	e, primary, _ := newWorkspaceFileTestEnv(t)
	ctx := context.Background()
	outside := filepath.Join(e.base, "outside")
	writeWorkspaceFile(t, filepath.Join(outside, "leak.txt"), "outside content\n")
	writeWorkspaceFile(t, filepath.Join(primary, ".env"), "SECRET=1\n")
	writeWorkspaceFile(t, filepath.Join(primary, "auth.p8"), "private key\n")
	writeWorkspaceFile(t, filepath.Join(primary, ".credentials.yaml"), "token: x\n")
	writeWorkspaceFile(t, filepath.Join(primary, "safe.txt"), "inside content\n")
	if err := os.Symlink(filepath.Join(outside, "leak.txt"), filepath.Join(primary, "escape.txt")); err != nil {
		t.Fatalf("symlink escape: %v", err)
	}

	_, err := e.h.ReadWorkspaceFile(ctx, e.mission.ID, "../outside/leak.txt", 0, 0)
	requireWorkspaceFileDenied(t, err, "只能查看该群聊工作区内的文件")

	_, err = e.h.ReadWorkspaceFile(ctx, e.mission.ID, "escape.txt", 0, 0)
	requireWorkspaceFileDenied(t, err, "只能查看该群聊工作区内的文件")

	for _, name := range []string{".env", "auth.p8", ".credentials.yaml"} {
		_, err = e.h.ReadWorkspaceFile(ctx, e.mission.ID, name, 0, 0)
		requireWorkspaceFileDenied(
			t, err, "出于安全策略，不允许远程查看敏感凭证或密钥文件",
		)
	}

	// A safe-looking symlink to an in-workspace sensitive name is also denied.
	if err := os.Symlink(filepath.Join(primary, ".env"), filepath.Join(primary, "innocent.txt")); err != nil {
		t.Fatalf("symlink sensitive: %v", err)
	}
	_, err = e.h.ReadWorkspaceFile(ctx, e.mission.ID, "innocent.txt", 0, 0)
	requireWorkspaceFileDenied(
		t, err, "出于安全策略，不允许远程查看敏感凭证或密钥文件",
	)

	// A symlink that stays inside an allowed root remains readable.
	if err := os.Symlink(filepath.Join(primary, "safe.txt"), filepath.Join(primary, "alias.txt")); err != nil {
		t.Fatalf("safe symlink: %v", err)
	}
	preview, err := e.h.ReadWorkspaceFile(ctx, e.mission.ID, "alias.txt", 0, 0)
	if err != nil || preview.Content != "inside content\n" {
		t.Fatalf("safe symlink preview = %+v err=%v", preview, err)
	}
}

func TestReadWorkspaceFileRejectsBinaryAndTruncatesLargeText(t *testing.T) {
	e, primary, _ := newWorkspaceFileTestEnv(t)
	ctx := context.Background()
	if err := os.WriteFile(filepath.Join(primary, "nul.bin"), []byte("text\x00rest"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(primary, "bad.txt"), []byte{0xff, 0xfe, 0xfd}, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"nul.bin", "bad.txt"} {
		_, err := e.h.ReadWorkspaceFile(ctx, e.mission.ID, name, 0, 0)
		requireProtocolCode(t, err, protocol.CodeInvalidArgument)
		var pe *protocol.Error
		if protocolErrorIs(err, &pe) &&
			pe.Message != "暂仅支持预览文本、Markdown 与代码文件" {
			t.Fatalf("binary message = %q", pe.Message)
		}
	}

	var builder strings.Builder
	for i := 0; i < 30000; i++ {
		builder.WriteString("中文注释与长行\n")
	}
	large := builder.String()
	if len(large) <= maxWorkspaceFilePreviewBytes {
		t.Fatalf("test fixture too small: %d", len(large))
	}
	writeWorkspaceFile(t, filepath.Join(primary, "large.go"), large)
	preview, err := e.h.ReadWorkspaceFile(ctx, e.mission.ID, "large.go", 0, 0)
	if err != nil {
		t.Fatalf("read large file: %v", err)
	}
	if !preview.Truncated || preview.Bytes != int64(len(large)) {
		t.Fatalf("large file metadata = truncated=%v bytes=%d", preview.Truncated, preview.Bytes)
	}
	if len(preview.Content) > maxWorkspaceFilePreviewBytes ||
		!utf8.ValidString(preview.Content) {
		t.Fatalf("large preview content invalid: len=%d valid=%v",
			len(preview.Content), utf8.ValidString(preview.Content))
	}
	if preview.TotalLines != 30000 {
		t.Fatalf("large file total_lines = %d, want 30000", preview.TotalLines)
	}
	if !strings.HasPrefix(large, preview.Content) {
		t.Fatal("truncated preview is not a prefix of the source")
	}
}

func TestReadWorkspaceFileRequiresBoundWorkspace(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	_, err := e.h.ReadWorkspaceFile(context.Background(), e.mission.ID, "README.md", 0, 0)
	requireProtocolCode(t, err, protocol.CodeNotFound)
	var pe *protocol.Error
	if protocolErrorIs(err, &pe) && pe.Message != "该群聊尚未绑定工作区目录" {
		t.Fatalf("unbound message = %q", pe.Message)
	}
	_, err = e.h.ReadWorkspaceFile(context.Background(), e.mission.ID, "  ", 0, 0)
	requireProtocolCode(t, err, protocol.CodeInvalidArgument)
}

func TestWorkspaceFileClassificationCoversSpecialNames(t *testing.T) {
	cases := []struct {
		name string
		kind string
		lang string
	}{
		{"Makefile", "code", "makefile"},
		{"Dockerfile", "code", "dockerfile"},
		{"README.md", "markdown", "markdown"},
		{"docs/guide.mdx", "markdown", "markdown"},
		{"script.sh", "code", "shell"},
		{"config.yaml", "code", "yaml"},
		{"data.toml", "code", "toml"},
		{"query.sql", "code", "sql"},
		{"App.swift", "code", "swift"},
		{"LICENSE", "text", "text"},
	}
	for _, tc := range cases {
		kind, lang := workspaceFileKindAndLanguage(tc.name)
		if kind != tc.kind || lang != tc.lang {
			t.Errorf("%s => %s/%s, want %s/%s", tc.name, kind, lang, tc.kind, tc.lang)
		}
	}
}
