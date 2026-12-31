package discovery

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	_ "modernc.org/sqlite"

	"pigeon/internal/protocol"
)

func writeDiscoveryFile(t *testing.T, path, body string, mod time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mod, mod); err != nil {
		t.Fatal(err)
	}
}

func createDiscoveryDB(t *testing.T, path string, statements ...string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range statements {
		if _, err := db.Exec(stmt); err != nil {
			_ = db.Close()
			t.Fatalf("exec %q: %v", stmt, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func discoveryJSONLine(t *testing.T, value any) string {
	t.Helper()
	body, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(body) + "\n"
}

func writeZstdDiscoveryFile(t *testing.T, path, body string, mod time.Time) {
	t.Helper()
	zstdPath, err := exec.LookPath("zstd")
	if err != nil {
		t.Skip("zstd is not installed")
	}
	cmd := exec.Command(zstdPath, "-q", "-c")
	cmd.Stdin = bytes.NewBufferString(body)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("compress zstd fixture: %v", err)
	}
	writeDiscoveryFile(t, path, string(out), mod)
}

func TestDiscoverMatchesFourProvidersReadOnlyAndRedactsTitles(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	extra := filepath.Join(base, "extra")
	other := filepath.Join(base, "other")
	for _, dir := range []string{workspace, extra, other} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	baseTime := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	codexRoot := filepath.Join(base, "codex")
	dshRoot := filepath.Join(base, "dsh")
	mcodeDB := filepath.Join(base, "mcode", "runtime-state.sqlite")
	agyDB := filepath.Join(base, "agy", "conversation_summaries.db")
	if err := os.MkdirAll(filepath.Dir(mcodeDB), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(agyDB), 0o700); err != nil {
		t.Fatal(err)
	}

	codexID := "11111111-1111-4111-8111-111111111111"
	codexOtherID := "22222222-2222-4222-8222-222222222222"
	codexLine := func(id, cwd string) string {
		payload, _ := json.Marshal(map[string]any{"id": id, "cwd": cwd})
		record, _ := json.Marshal(map[string]any{"type": "session_meta", "payload": json.RawMessage(payload)})
		return string(record) + "\n"
	}
	writeDiscoveryFile(t, filepath.Join(codexRoot, "2026", "12", "27", "rollout-"+codexID+".jsonl"),
		codexLine(codexID, workspace), baseTime.Add(10*time.Minute))
	writeDiscoveryFile(t, filepath.Join(codexRoot, "2026", "12", "27", "rollout-"+codexOtherID+".jsonl"),
		codexLine(codexOtherID, other), baseTime.Add(20*time.Minute))
	writeDiscoveryFile(t, filepath.Join(codexRoot, "2026", "12", "27", "rollout-broken.jsonl"),
		"{not json\n", baseTime.Add(30*time.Minute))

	dshID1 := "33333333-3333-4333-8333-333333333333"
	dshID2 := "session-44444444-4444-4444-8444-444444444444"
	bucket := "--" + encodeDSHPath(workspace) + "--"
	writeDiscoveryFile(t, filepath.Join(dshRoot, bucket, dshID1, "session.v4.jsonl.zstd"),
		"fixture", baseTime.Add(12*time.Minute))
	writeDiscoveryFile(t, filepath.Join(dshRoot, bucket, dshID2, "session.v4.jsonl.zstd"),
		"fixture", baseTime.Add(8*time.Minute))
	writeDiscoveryFile(t, filepath.Join(dshRoot, "--not-this-workspace--", dshID1, "session.v4.jsonl.zstd"),
		"fixture", baseTime.Add(40*time.Minute))
	writeDiscoveryFile(t, filepath.Join(dshRoot, bucket, "broken-session"),
		"not a directory layout", baseTime.Add(50*time.Minute))

	mcodeID1 := "55555555-5555-4555-8555-555555555555"
	mcodeID2 := "66666666-6666-4666-8666-666666666666"
	mcodeID3 := "77777777-7777-4777-8777-777777777777"
	mcodeIDArchived := "88888888-8888-4888-8888-888888888888"
	createDiscoveryDB(t, mcodeDB,
		`CREATE TABLE local_runtime_sessions (
		 session_id TEXT, title TEXT, workspace_dir TEXT, project_workspace_dir TEXT,
		 updated_at_ms INTEGER, archived INTEGER, project_id TEXT
		)`,
		fmt.Sprintf(`INSERT INTO local_runtime_sessions VALUES ('%s','工作区会话','%s','',%d,0,'')`,
			mcodeID1, workspace, baseTime.Add(15*time.Minute).UnixMilli()),
		fmt.Sprintf(`INSERT INTO local_runtime_sessions VALUES ('%s','附加目录会话','%s','',%d,0,'')`,
			mcodeID2, extra, baseTime.Add(14*time.Minute).UnixMilli()),
		fmt.Sprintf(`INSERT INTO local_runtime_sessions VALUES ('%s','锚点会话','%s','',%d,0,'project-alpha')`,
			mcodeID3, other, baseTime.Add(16*time.Minute).UnixMilli()),
		fmt.Sprintf(`INSERT INTO local_runtime_sessions VALUES ('%s','已归档','%s','',%d,1,'')`,
			mcodeIDArchived, workspace, baseTime.Add(90*time.Minute).UnixMilli()),
		fmt.Sprintf(`INSERT INTO local_runtime_sessions VALUES ('bad/path', '%s/private/file.go', '%s', '', %d, 0, '')`,
			workspace, workspace, baseTime.Add(17*time.Minute).UnixMilli()),
	)

	agyID1 := "99999999-9999-4999-8999-999999999999"
	agyID2 := "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	agyID3 := "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	uri := func(path string) string {
		return (&url.URL{Scheme: "file", Path: path}).String()
	}
	uris1, _ := json.Marshal([]string{uri(workspace)})
	uris2, _ := json.Marshal([]string{uri(extra)})
	uris3, _ := json.Marshal([]string{uri(other)})
	createDiscoveryDB(t, agyDB,
		`CREATE TABLE conversation_summaries (
		 conversation_id TEXT, title TEXT, last_modified_time TEXT,
		 workspace_uris TEXT, project_id TEXT, app_data_dir TEXT, source TEXT
		)`,
		fmt.Sprintf(`INSERT INTO conversation_summaries VALUES ('%s','Antigravity 会话一','%s','%s','','antigravity-cli','CORTEX_TRAJECTORY_SOURCE_CLI')`,
			agyID1, baseTime.Add(18*time.Minute).Format("2006-01-02 15:04:05+00:00"), strings.ReplaceAll(string(uris1), "'", "''")),
		fmt.Sprintf(`INSERT INTO conversation_summaries VALUES ('%s','Antigravity 会话二','%s','%s','','antigravity','')`,
			agyID2, baseTime.Add(11*time.Minute).Format("2006-01-02 15:04:05+00:00"), strings.ReplaceAll(string(uris2), "'", "''")),
		fmt.Sprintf(`INSERT INTO conversation_summaries VALUES ('%s','项目锚点','%s','%s','project-agy','antigravity','')`,
			agyID3, baseTime.Add(19*time.Minute).Format("2006-01-02 15:04:05+00:00"), strings.ReplaceAll(string(uris3), "'", "''")),
	)

	scanner := NewScanner(Options{
		CodexSessionsDir: codexRoot,
		DSHSessionsDir:   dshRoot,
		MCodeSQLitePath:  mcodeDB,
		AgySQLitePath:    agyDB,
		Now:              func() time.Time { return baseTime.Add(time.Hour) },
	})
	binding := protocol.WorkspaceBinding{
		WorkspaceKey: "repo:test", PrimaryPath: workspace, ExtraPaths: []string{extra},
		ProviderHints:     map[string]string{"mcode": "project-alpha", "agy": "project-agy"},
		DefaultPermission: protocol.WorkspacePermissionReadOnly,
	}
	beforeMCode := directoryNames(t, filepath.Dir(mcodeDB))
	beforeAgy := directoryNames(t, filepath.Dir(agyDB))
	list, err := scanner.Discover(context.Background(), binding)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if list.V != protocol.Version || list.WorkspaceKey != "repo:test" || list.GeneratedAt != baseTime.Add(time.Hour).Format(time.RFC3339) {
		t.Fatalf("envelope = %+v", list)
	}
	byProvider := map[string][]protocol.WorkspaceSessionRef{}
	for _, ref := range list.Sessions {
		byProvider[ref.Provider] = append(byProvider[ref.Provider], ref)
		if strings.Contains(ref.Title, workspace) || strings.Contains(ref.Title, extra) || strings.Contains(ref.ShortRef, "/") {
			t.Fatalf("session ref leaked a path: %+v", ref)
		}
		if ref.UpdatedAt == "" || ref.Source == "" || ref.ShortRef == "" || ref.Title == "" {
			t.Fatalf("session ref is incomplete: %+v", ref)
		}
		if utf8.RuneCountInString(ref.Title) > maxTitleRunes {
			t.Fatalf("title exceeds redaction limit: %q", ref.Title)
		}
		if ref.Provider != "agy" && (!ref.Resumable || ref.Origin != "cli") {
			t.Fatalf("CLI provider ref is not explicitly resumable: %+v", ref)
		}
	}
	if len(byProvider["codex"]) != 1 || byProvider["codex"][0].SessionID != codexID {
		t.Fatalf("codex refs = %+v", byProvider["codex"])
	}
	if len(byProvider["dsh"]) != 2 {
		t.Fatalf("dsh refs = %+v", byProvider["dsh"])
	}
	if byProvider["dsh"][0].SessionID != dshID1 || !strings.HasPrefix(byProvider["dsh"][1].SessionID, "session-") {
		t.Fatalf("dsh order/session ids = %+v", byProvider["dsh"])
	}
	if len(byProvider["mcode"]) != 3 {
		t.Fatalf("mcode refs = %+v", byProvider["mcode"])
	}
	if len(byProvider["agy"]) != 3 {
		t.Fatalf("agy refs = %+v", byProvider["agy"])
	}
	agyByID := map[string]protocol.WorkspaceSessionRef{}
	for _, ref := range byProvider["agy"] {
		agyByID[ref.SessionID] = ref
	}
	if ref := agyByID[agyID1]; !ref.Resumable || ref.Origin != "cli" {
		t.Fatalf("agy CLI ref = %+v", ref)
	}
	for _, id := range []string{agyID2, agyID3} {
		if ref := agyByID[id]; ref.Resumable || ref.Origin != "desktop" {
			t.Fatalf("agy desktop ref %s = %+v", id, ref)
		}
	}
	if len(list.Sessions) != 9 {
		t.Fatalf("total sessions = %d, want 9", len(list.Sessions))
	}
	for i := 1; i < len(list.Sessions); i++ {
		prev, next := parseTimestamp(list.Sessions[i-1].UpdatedAt), parseTimestamp(list.Sessions[i].UpdatedAt)
		if prev.Before(next) {
			t.Fatalf("sessions are not newest-first at index %d: %+v", i, list.Sessions)
		}
	}
	if after := directoryNames(t, filepath.Dir(mcodeDB)); strings.Join(beforeMCode, ",") != strings.Join(after, ",") {
		t.Fatalf("immutable mcode read changed directory entries: %v -> %v", beforeMCode, after)
	}
	if after := directoryNames(t, filepath.Dir(agyDB)); strings.Join(beforeAgy, ",") != strings.Join(after, ",") {
		t.Fatalf("immutable agy read changed directory entries: %v -> %v", beforeAgy, after)
	}
}

func TestDiscoverAgyReturnsBothOriginsNewestFirst(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(base, "agy", "conversation_summaries.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatal(err)
	}
	uri, _ := json.Marshal([]string{(&url.URL{Scheme: "file", Path: workspace}).String()})
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	ids := []string{
		"11111111-aaaa-4111-8111-111111111111",
		"22222222-bbbb-4222-8222-222222222222",
		"33333333-cccc-4333-8333-333333333333",
		"44444444-dddd-4444-8444-444444444444",
	}
	createDiscoveryDB(t, dbPath,
		`CREATE TABLE conversation_summaries (
		 conversation_id TEXT, title TEXT, last_modified_time TEXT,
		 workspace_uris TEXT, project_id TEXT, app_data_dir TEXT, source TEXT
		)`,
		fmt.Sprintf(`INSERT INTO conversation_summaries VALUES ('%s','桌面最新','%s','%s','','antigravity','')`,
			ids[0], now.Add(4*time.Minute).Format("2006-01-02 15:04:05+00:00"), strings.ReplaceAll(string(uri), "'", "''")),
		fmt.Sprintf(`INSERT INTO conversation_summaries VALUES ('%s','CLI 目录','%s','%s','','antigravity-cli','')`,
			ids[1], now.Add(3*time.Minute).Format("2006-01-02 15:04:05+00:00"), strings.ReplaceAll(string(uri), "'", "''")),
		fmt.Sprintf(`INSERT INTO conversation_summaries VALUES ('%s','CLI 来源','%s','%s','','antigravity','CORTEX_TRAJECTORY_SOURCE_CLI')`,
			ids[2], now.Add(2*time.Minute).Format("2006-01-02 15:04:05+00:00"), strings.ReplaceAll(string(uri), "'", "''")),
		fmt.Sprintf(`INSERT INTO conversation_summaries VALUES ('%s','桌面最早','%s','%s','','antigravity','')`,
			ids[3], now.Add(1*time.Minute).Format("2006-01-02 15:04:05+00:00"), strings.ReplaceAll(string(uri), "'", "''")),
	)
	scanner := NewScanner(Options{
		CodexSessionsDir: filepath.Join(base, "missing-codex"),
		DSHSessionsDir:   filepath.Join(base, "missing-dsh"),
		MCodeSQLitePath:  filepath.Join(base, "missing-mcode.sqlite"),
		AgySQLitePath:    dbPath,
	})
	list, err := scanner.Discover(context.Background(), protocol.WorkspaceBinding{
		WorkspaceKey: "repo:agy-origin", PrimaryPath: workspace,
	})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(list.Sessions) != 4 {
		t.Fatalf("agy sessions = %+v", list.Sessions)
	}
	wantResumable := []bool{false, true, true, false}
	wantOrigin := []string{"desktop", "cli", "cli", "desktop"}
	for i, ref := range list.Sessions {
		if ref.SessionID != ids[i] || ref.Resumable != wantResumable[i] || ref.Origin != wantOrigin[i] {
			t.Fatalf("agy session %d = %+v, want id=%s resumable=%v origin=%s",
				i, ref, ids[i], wantResumable[i], wantOrigin[i])
		}
	}
}

func directoryNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		out = append(out, entry.Name())
	}
	return out
}

func TestDiscoverCapsEachProviderAtTenAndToleratesBrokenStores(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	codexRoot := filepath.Join(base, "codex")
	baseTime := time.Date(2026, 12, 27, 11, 0, 0, 0, time.UTC)
	for i := 0; i < 12; i++ {
		id := fmt.Sprintf("10000000-0000-4000-8000-%012d", i)
		payload, _ := json.Marshal(map[string]any{"id": id, "cwd": workspace})
		record, _ := json.Marshal(map[string]any{"type": "session_meta", "payload": json.RawMessage(payload)})
		writeDiscoveryFile(t,
			filepath.Join(codexRoot, "2026", "12", "27", "rollout-"+id+".jsonl"),
			string(record)+"\n", baseTime.Add(time.Duration(i)*time.Minute))
	}
	writeDiscoveryFile(t, filepath.Join(codexRoot, "2026", "12", "27", "rollout-broken.jsonl"),
		"garbage\n", baseTime.Add(90*time.Minute))
	brokenAgy := filepath.Join(base, "broken-agy.db")
	if err := os.WriteFile(brokenAgy, []byte("not sqlite"), 0o600); err != nil {
		t.Fatal(err)
	}
	scanner := NewScanner(Options{
		CodexSessionsDir: codexRoot,
		DSHSessionsDir:   filepath.Join(base, "missing-dsh"),
		MCodeSQLitePath:  filepath.Join(base, "missing-mcode.db"),
		AgySQLitePath:    brokenAgy,
	})
	list, err := scanner.Discover(context.Background(), protocol.WorkspaceBinding{
		WorkspaceKey: "repo:limit", PrimaryPath: workspace,
	})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(list.Sessions) != 10 {
		t.Fatalf("codex sessions = %d, want cap 10", len(list.Sessions))
	}
	seen := map[string]bool{}
	for _, ref := range list.Sessions {
		if ref.Provider != "codex" || seen[ref.SessionID] {
			t.Fatalf("unexpected or duplicate ref: %+v", ref)
		}
		seen[ref.SessionID] = true
	}
	if !seen["10000000-0000-4000-8000-000000000011"] || seen["10000000-0000-4000-8000-000000000000"] {
		t.Fatalf("cap did not keep the newest ten: %+v", list.Sessions)
	}
}

func TestDSHBucketEncodingAndTitleRedaction(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Example-Project")
	expectedEncoded := strings.TrimPrefix(strings.ReplaceAll(filepath.ToSlash(path), "/", "-"), "-")
	if got, want := encodeDSHPath(path), expectedEncoded; got != want {
		t.Fatalf("encodeDSHPath = %q, want %q", got, want)
	}
	if got, want := "--"+encodeDSHPath(path)+"--", "--"+expectedEncoded+"--"; got != want {
		t.Fatalf("bucket = %q", got)
	}
	long := strings.Repeat("长", 100)
	title := safeTitle(long, "fallback")
	if utf8.RuneCountInString(title) != maxTitleRunes || !strings.HasSuffix(title, "…") {
		t.Fatalf("long title = %q (%d runes)", title, utf8.RuneCountInString(title))
	}
	if got := safeTitle(filepath.Join(t.TempDir(), "secret.swift"), "安全标题"); got != "安全标题" {
		t.Fatalf("path title was not redacted: %q", got)
	}
	if got := safeTitle("正常标题 · 会话续接", "fallback"); got != "正常标题 · 会话续接" {
		t.Fatalf("normal title changed: %q", got)
	}
}

func TestDiscoverAgyPrefersTitleAndFallsBackToSanitizedPreview(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(base, "agy", "conversation_summaries.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatal(err)
	}
	uris, _ := json.Marshal([]string{(&url.URL{Scheme: "file", Path: workspace}).String()})
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	ids := []string{
		"11111111-1111-4111-8111-111111111111",
		"22222222-2222-4222-8222-222222222222",
		"33333333-3333-4333-8333-333333333333",
		"44444444-4444-4444-8444-444444444444",
		"55555555-5555-4555-8555-555555555555",
		"66666666-6666-4666-8666-666666666666",
	}
	longPreview := "/plan " + strings.Repeat("很长", 40)
	insert := func(id, title, preview string, minute int) {
		t.Helper()
		preview = strings.ReplaceAll(preview, "'", "''")
		title = strings.ReplaceAll(title, "'", "''")
		stmt := fmt.Sprintf(`INSERT INTO conversation_summaries
			(conversation_id, title, preview, last_modified_time, workspace_uris,
			 project_id, app_data_dir, source)
			VALUES ('%s','%s','%s','%s','%s','','antigravity','')`,
			id, title, preview, now.Add(time.Duration(minute)*time.Minute).Format("2006-01-02 15:04:05+00:00"),
			strings.ReplaceAll(string(uris), "'", "''"))
		createDiscoveryDB(t, dbPath,
			`CREATE TABLE IF NOT EXISTS conversation_summaries (
			 conversation_id TEXT, title TEXT, preview TEXT, last_modified_time TEXT,
			 workspace_uris TEXT, project_id TEXT, app_data_dir TEXT, source TEXT
			)`, stmt)
	}
	createDiscoveryDB(t, dbPath,
		`CREATE TABLE conversation_summaries (
		 conversation_id TEXT, title TEXT, preview TEXT, last_modified_time TEXT,
		 workspace_uris TEXT, project_id TEXT, app_data_dir TEXT, source TEXT
		)`)
	insert(ids[0], "真实标题优先", "不会采用的预览", 6)
	insert(ids[1], "", "/plan 请只回复这一句话：只读测试通过。", 5)
	insert(ids[2], "", "  # 清理 Markdown 前缀  ", 4)
	insert(ids[3], "", "<USER_REQUEST>回退请求</USER_REQUEST>", 3)
	insert(ids[4], "", "", 2)
	insert(ids[5], "", longPreview, 1)

	scanner := NewScanner(Options{
		CodexSessionsDir: filepath.Join(base, "missing-codex"),
		DSHSessionsDir:   filepath.Join(base, "missing-dsh"),
		MCodeSQLitePath:  filepath.Join(base, "missing-mcode.sqlite"),
		AgySQLitePath:    dbPath,
	})
	list, err := scanner.Discover(context.Background(), protocol.WorkspaceBinding{
		WorkspaceKey: "repo:agy-title", PrimaryPath: workspace,
	})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	byID := map[string]protocol.WorkspaceSessionRef{}
	for _, ref := range list.Sessions {
		byID[ref.SessionID] = ref
	}
	if got := byID[ids[0]].Title; got != "真实标题优先" {
		t.Fatalf("title-first result = %q", got)
	}
	if got := byID[ids[1]].Title; got != "请只回复这一句话：只读测试通过。" {
		t.Fatalf("preview /plan fallback = %q", got)
	}
	if got := byID[ids[2]].Title; got != "清理 Markdown 前缀" {
		t.Fatalf("preview markdown fallback = %q", got)
	}
	if got := byID[ids[3]].Title; got != "回退请求" {
		t.Fatalf("preview tag fallback = %q", got)
	}
	if got := byID[ids[4]].Title; got != "Antigravity 会话" {
		t.Fatalf("empty fallback = %q", got)
	}
	if got := byID[ids[5]].Title; utf8.RuneCountInString(got) != maxAgyTitleRunes ||
		!strings.HasSuffix(got, "…") {
		t.Fatalf("long preview title = %q (%d runes)", got, utf8.RuneCountInString(got))
	}
}

func TestDiscoverAgySkipsSubagentSessions(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(base, "agy", "conversation_summaries.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatal(err)
	}
	uris, _ := json.Marshal([]string{(&url.URL{Scheme: "file", Path: workspace}).String()})
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	rootID := "11111111-1111-4111-8111-111111111111"
	childID := "22222222-2222-4222-8222-222222222222"
	createDiscoveryDB(t, dbPath,
		`CREATE TABLE conversation_summaries (
		 conversation_id TEXT, title TEXT, preview TEXT, last_modified_time TEXT,
		 workspace_uris TEXT, project_id TEXT, app_data_dir TEXT, source TEXT,
		 parent_conversation_id TEXT
		)`,
		fmt.Sprintf(`INSERT INTO conversation_summaries VALUES ('%s','主会话','','%s','%s','','antigravity','',NULL)`,
			rootID, now.Format("2006-01-02 15:04:05+00:00"),
			strings.ReplaceAll(string(uris), "'", "''")),
		fmt.Sprintf(`INSERT INTO conversation_summaries VALUES ('%s','临时生图子代理','','%s','%s','','antigravity','','%s')`,
			childID, now.Add(time.Minute).Format("2006-01-02 15:04:05+00:00"),
			strings.ReplaceAll(string(uris), "'", "''"), rootID),
	)
	scanner := NewScanner(Options{
		CodexSessionsDir: filepath.Join(base, "missing-codex"),
		DSHSessionsDir:   filepath.Join(base, "missing-dsh"),
		MCodeSQLitePath:  filepath.Join(base, "missing-mcode.sqlite"),
		AgySQLitePath:    dbPath,
	})
	list, err := scanner.Discover(context.Background(), protocol.WorkspaceBinding{
		WorkspaceKey: "repo:agy-subagent", PrimaryPath: workspace,
	})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(list.Sessions) != 1 {
		t.Fatalf("agy sessions = %+v, want only the top-level conversation", list.Sessions)
	}
	if ref := list.Sessions[0]; ref.SessionID != rootID || ref.Title != "主会话" {
		t.Fatalf("agy top-level session = %+v, want id=%s title=主会话", ref, rootID)
	}
	for _, ref := range list.Sessions {
		if ref.SessionID == childID {
			t.Fatalf("subagent session %s leaked into workspace sessions", childID)
		}
	}
}

func TestDiscoverCodexExtractsRealTitlesAndFallsBackWithinBounds(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	codexRoot := filepath.Join(base, "codex")
	baseTime := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	ids := []string{
		"11111111-1111-4111-8111-111111111111",
		"22222222-2222-4222-8222-222222222222",
		"33333333-3333-4333-8333-333333333333",
		"44444444-4444-4444-8444-444444444444",
		"55555555-5555-4555-8555-555555555555",
	}
	meta := func(id string) string {
		return discoveryJSONLine(t, map[string]any{
			"type":    "session_meta",
			"payload": map[string]any{"id": id, "cwd": workspace},
		})
	}
	userItem := func(text string) string {
		return discoveryJSONLine(t, map[string]any{
			"type": "response_item",
			"payload": map[string]any{
				"type": "message", "role": "user",
				"content": []map[string]any{{"type": "input_text", "text": text}},
			},
		})
	}
	event := func(text string) string {
		return discoveryJSONLine(t, map[string]any{
			"type":    "event_msg",
			"payload": map[string]any{"type": "user_message", "message": text},
		})
	}
	systemFiller := discoveryJSONLine(t, map[string]any{
		"type": "response_item",
		"payload": map[string]any{
			"type": "message", "role": "developer",
			"content": []map[string]any{{"type": "input_text", "text": "system noise"}},
		},
	})
	writeDiscoveryFile(t,
		filepath.Join(codexRoot, "2026", "12", "28", "rollout-"+ids[0]+".jsonl"),
		meta(ids[0])+
			userItem("# AGENTS.md instructions for "+workspace)+
			userItem("<environment_context>cwd</environment_context>")+
			event("请修复登录问题并更新测试"),
		baseTime.Add(4*time.Minute))
	writeDiscoveryFile(t,
		filepath.Join(codexRoot, "2026", "12", "28", "rollout-"+ids[1]+".jsonl"),
		meta(ids[1])+
			userItem("# AGENTS.md instructions")+
			userItem("分析这次构建失败的原因")+
			event("第二条消息不应成为标题"),
		baseTime.Add(3*time.Minute))
	late := meta(ids[2])
	for i := 0; i < maxCodexTitleLines; i++ {
		late += systemFiller
	}
	late += userItem("第四十一行才出现的真实消息")
	writeDiscoveryFile(t,
		filepath.Join(codexRoot, "2026", "12", "28", "rollout-"+ids[2]+".jsonl"),
		late, baseTime.Add(2*time.Minute))
	writeDiscoveryFile(t,
		filepath.Join(codexRoot, "2026", "12", "28", "rollout-"+ids[3]+".jsonl"),
		meta(ids[3])+userItem("<environment_context>only</environment_context>"),
		baseTime.Add(time.Minute))
	writeDiscoveryFile(t,
		filepath.Join(codexRoot, "2026", "12", "28", "rollout-"+ids[4]+".jsonl"),
		meta(ids[4])+discoveryJSONLine(t, map[string]any{
			"type":    "response_item",
			"payload": map[string]any{"type": "compaction", "encrypted_content": "bounded"},
		}),
		baseTime)
	writeDiscoveryFile(t, filepath.Join(base, "session_index.jsonl"),
		discoveryJSONLine(t, map[string]any{
			"id": ids[0], "thread_name": "索引真实标题",
			"updated_at": "2026-12-28T12:05:00Z",
		})+
			discoveryJSONLine(t, map[string]any{
				"id": ids[4], "thread_name": "Guardian review",
				"updated_at": "2026-12-28T12:00:00Z",
			}),
		baseTime)

	scanner := NewScanner(Options{
		CodexSessionsDir: codexRoot,
		DSHSessionsDir:   filepath.Join(base, "missing-dsh"),
		MCodeSQLitePath:  filepath.Join(base, "missing-mcode.sqlite"),
		AgySQLitePath:    filepath.Join(base, "missing-agy.sqlite"),
	})
	list, err := scanner.Discover(context.Background(), protocol.WorkspaceBinding{
		WorkspaceKey: "repo:codex-title", PrimaryPath: workspace,
	})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	byID := map[string]protocol.WorkspaceSessionRef{}
	for _, ref := range list.Sessions {
		byID[ref.SessionID] = ref
	}
	want := map[string]string{
		ids[0]: "索引真实标题",
		ids[1]: "分析这次构建失败的原因",
		ids[2]: "Codex 会话",
		ids[3]: "Codex 会话",
		ids[4]: "Guardian review",
	}
	for id, title := range want {
		if got := byID[id].Title; got != title {
			t.Fatalf("codex title for %s = %q, want %q", id, got, title)
		}
	}
}

func TestDiscoverDSHTitlesFromZstdSkipSystemEntriesAndRespectLineBound(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	dshRoot := filepath.Join(base, "dsh")
	bucket := "--" + encodeDSHPath(workspace) + "--"
	baseTime := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	ids := []string{
		"11111111-1111-4111-8111-111111111111",
		"22222222-2222-4222-8222-222222222222",
		"33333333-3333-4333-8333-333333333333",
	}
	record := func(value map[string]any) string {
		return discoveryJSONLine(t, value)
	}
	spliced := func(kind, role, text string) string {
		return record(map[string]any{
			"type": "agent/inbox/spliced",
			"data": map[string]any{
				"inserted": []map[string]any{{
					"role": role, "source": map[string]any{"kind": kind},
					"content": []map[string]any{{"type": "text", "text": text}},
				}},
			},
		})
	}
	userMessage := func(kind, text string) string {
		return record(map[string]any{
			"type": "user/message",
			"data": map[string]any{
				"role": "user", "source": map[string]any{"kind": kind},
				"content": []map[string]any{{"type": "text", "text": text}},
			},
		})
	}
	approvalText := `The user changed the approval policy from "ask" to "never ask"`
	first := record(map[string]any{"type": "session"}) +
		spliced("user-approval", "user", approvalText) +
		userMessage("agent-instructions", "<system-reminder>injected</system-reminder>") +
		userMessage("time-context", "Time sampled while preparing turn 1") +
		spliced("user", "user", "# 真实标题：修复群聊顶栏")
	writeZstdDiscoveryFile(t,
		filepath.Join(dshRoot, bucket, ids[0], "session.v4.jsonl.zstd"),
		first, baseTime.Add(3*time.Minute))
	second := record(map[string]any{"type": "session"}) +
		spliced("user-approval", "user", approvalText)
	writeZstdDiscoveryFile(t,
		filepath.Join(dshRoot, bucket, ids[1], "session.v4.jsonl.zstd"),
		second, baseTime.Add(2*time.Minute))
	late := record(map[string]any{"type": "session"})
	for i := 0; i < maxDSHTitleLines-1; i++ {
		late += record(map[string]any{"type": "step/start", "seq": i})
	}
	late += spliced("user", "user", "第三十一行才出现的真实消息")
	writeZstdDiscoveryFile(t,
		filepath.Join(dshRoot, bucket, ids[2], "session.v4.jsonl.zstd"),
		late, baseTime.Add(time.Minute))

	scanner := NewScanner(Options{
		CodexSessionsDir: filepath.Join(base, "missing-codex"),
		DSHSessionsDir:   dshRoot,
		MCodeSQLitePath:  filepath.Join(base, "missing-mcode.sqlite"),
		AgySQLitePath:    filepath.Join(base, "missing-agy.sqlite"),
	})
	list, err := scanner.Discover(context.Background(), protocol.WorkspaceBinding{
		WorkspaceKey: "repo:dsh-title", PrimaryPath: workspace,
	})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	byID := map[string]protocol.WorkspaceSessionRef{}
	for _, ref := range list.Sessions {
		byID[ref.SessionID] = ref
	}
	if got := byID[ids[0]].Title; got != "真实标题：修复群聊顶栏" {
		t.Fatalf("dsh real title = %q", got)
	}
	if got := byID[ids[1]].Title; got != "DSF 会话" {
		t.Fatalf("dsh approval-only fallback = %q", got)
	}
	if got := byID[ids[2]].Title; got != "DSF 会话" {
		t.Fatalf("dsh line-bound fallback = %q", got)
	}
}

func TestExtractDSHTitleHonorsByteBoundAndMissingZstdFallsBack(t *testing.T) {
	hugeMessage := discoveryJSONLine(t, map[string]any{
		"type": "user/message",
		"data": map[string]any{
			"role": "user", "source": map[string]any{"kind": "user"},
			"content": []map[string]any{{"type": "text", "text": strings.Repeat("长", maxDSHTitleBytes)}},
		},
	})
	if got := extractDSHTitle(io.LimitReader(strings.NewReader(hugeMessage), maxDSHTitleBytes)); got != "" {
		t.Fatalf("oversized single line was not bounded: %q", got)
	}

	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	dshRoot := filepath.Join(base, "dsh")
	bucket := "--" + encodeDSHPath(workspace) + "--"
	id := "11111111-1111-4111-8111-111111111111"
	writeDiscoveryFile(t,
		filepath.Join(dshRoot, bucket, id, "session.v4.jsonl.zstd"),
		"not-needed-when-zstd-is-missing", time.Now())
	t.Setenv("PATH", t.TempDir())
	scanner := NewScanner(Options{
		CodexSessionsDir: filepath.Join(base, "missing-codex"),
		DSHSessionsDir:   dshRoot,
		MCodeSQLitePath:  filepath.Join(base, "missing-mcode.sqlite"),
		AgySQLitePath:    filepath.Join(base, "missing-agy.sqlite"),
	})
	list, err := scanner.Discover(context.Background(), protocol.WorkspaceBinding{
		WorkspaceKey: "repo:dsh-no-zstd", PrimaryPath: workspace,
	})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(list.Sessions) != 1 || list.Sessions[0].Title != "DSF 会话" {
		t.Fatalf("missing zstd fallback sessions = %+v", list.Sessions)
	}
}

func findDiscoveredProject(projects []protocol.DiscoveredProject, path string) (protocol.DiscoveredProject, bool) {
	for _, project := range projects {
		if project.PrimaryPath == path {
			return project, true
		}
	}
	return protocol.DiscoveredProject{}, false
}

func TestDiscoverProjectsMergesFourProvidersDeduplicatesFiltersAndMarksBound(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	projectsDir := filepath.Join(home, "Projects")
	workspace := filepath.Join(projectsDir, "alpha")
	alias := filepath.Join(projectsDir, "alpha-link")
	beta := filepath.Join(projectsDir, "beta")
	gamma := filepath.Join(projectsDir, "gamma")
	cliOnly := filepath.Join(projectsDir, "cli-only")
	deep := filepath.Join(projectsDir, "deep-project")
	missing := filepath.Join(projectsDir, "missing")
	for _, dir := range []string{workspace, beta, gamma, cliOnly, deep, projectsDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(workspace, alias); err != nil {
		t.Fatal(err)
	}
	tempProject := filepath.Join(base, "temp-project")
	if err := os.MkdirAll(tempProject, 0o700); err != nil {
		t.Fatal(err)
	}
	canonicalWorkspace := canonicalPath(workspace)
	canonicalBeta := canonicalPath(beta)
	canonicalGamma := canonicalPath(gamma)
	canonicalCLIOnly := canonicalPath(cliOnly)
	canonicalDeep := canonicalPath(deep)
	baseTime := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	fileURI := func(path string) string {
		return (&url.URL{Scheme: "file", Path: path}).String()
	}
	jsonURIs := func(path string) string {
		body, _ := json.Marshal([]string{fileURI(path)})
		return strings.ReplaceAll(string(body), "'", "''")
	}

	agyProjectsDir := filepath.Join(home, ".gemini", "config", "projects")
	if err := os.MkdirAll(agyProjectsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeDiscoveryFile(t, filepath.Join(agyProjectsDir, "alpha.json"), fmt.Sprintf(`{
		"id":"proj-alpha","name":"Alpha Agy",
		"projectResources":{"resources":[{"folderUri":%q}]}
	}`, fileURI(workspace)), baseTime)
	writeDiscoveryFile(t, filepath.Join(agyProjectsDir, "beta.json"), fmt.Sprintf(`{
		"id":"proj-beta","name":"Beta Native",
		"projectResources":{"resources":[{"gitFolder":{"folderUri":%q}}]}
	}`, fileURI(beta)), baseTime)
	writeDiscoveryFile(t, filepath.Join(agyProjectsDir, "default.json"), `{
		"id":"default-cli-project","name":"CLI Project","projectResources":{"resources":[]}
	}`, baseTime)

	agyDesktopDB := filepath.Join(base, "agy-desktop", "conversation_summaries.db")
	if err := os.MkdirAll(filepath.Dir(agyDesktopDB), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(filepath.Join(base, "agy-cli", "conversation_summaries.db")), 0o700); err != nil {
		t.Fatal(err)
	}
	createDiscoveryDB(t, agyDesktopDB,
		`CREATE TABLE conversation_summaries (
		 conversation_id TEXT, last_modified_time TEXT, workspace_uris TEXT,
		 project_id TEXT, parent_conversation_id TEXT
		)`,
		fmt.Sprintf(`INSERT INTO conversation_summaries VALUES ('a1','%s','%s','proj-alpha','')`,
			baseTime.Add(20*time.Minute).Format(time.RFC3339), jsonURIs(workspace)),
		fmt.Sprintf(`INSERT INTO conversation_summaries VALUES ('a2','%s','%s','proj-alpha','')`,
			baseTime.Add(25*time.Minute).Format(time.RFC3339), jsonURIs(alias)),
		fmt.Sprintf(`INSERT INTO conversation_summaries VALUES ('a-parent','%s','%s','proj-alpha','parent-1')`,
			baseTime.Add(95*time.Minute).Format(time.RFC3339), jsonURIs(workspace)),
		fmt.Sprintf(`INSERT INTO conversation_summaries VALUES ('b1','%s','%s','proj-beta','')`,
			baseTime.Add(40*time.Minute).Format(time.RFC3339), jsonURIs(beta)),
	)
	agyCLIDB := filepath.Join(base, "agy-cli", "conversation_summaries.db")
	createDiscoveryDB(t, agyCLIDB,
		`CREATE TABLE conversation_summaries (
		 conversation_id TEXT, last_modified_time TEXT, workspace_uris TEXT,
		 project_id TEXT, parent_conversation_id TEXT
		)`,
		fmt.Sprintf(`INSERT INTO conversation_summaries VALUES ('c1','%s','%s','default-cli-project','')`,
			baseTime.Add(35*time.Minute).Format(time.RFC3339), jsonURIs(cliOnly)),
		fmt.Sprintf(`INSERT INTO conversation_summaries VALUES ('c2','%s','%s','default-cli-project','parent-2')`,
			baseTime.Add(96*time.Minute).Format(time.RFC3339), jsonURIs(cliOnly)),
		fmt.Sprintf(`INSERT INTO conversation_summaries VALUES ('c-fallback','%s','','proj-alpha','')`,
			baseTime.Add(26*time.Minute).Format(time.RFC3339)),
	)

	codexDB := filepath.Join(base, "codex", "state_5.sqlite")
	if err := os.MkdirAll(filepath.Dir(codexDB), 0o700); err != nil {
		t.Fatal(err)
	}
	codexStatements := []string{
		`CREATE TABLE projects (id TEXT PRIMARY KEY, name TEXT, updated_at_ms INTEGER)`,
		`CREATE TABLE project_roots (project_id TEXT, path TEXT)`,
		`CREATE TABLE threads (cwd TEXT, updated_at INTEGER)`,
		fmt.Sprintf(`INSERT INTO projects VALUES ('p-alpha','Alpha Codex',%d)`, baseTime.Add(32*time.Minute).UnixMilli()),
		fmt.Sprintf(`INSERT INTO projects VALUES ('p-beta','Beta Codex',%d)`, baseTime.Add(44*time.Minute).UnixMilli()),
		fmt.Sprintf(`INSERT INTO projects VALUES ('p-missing','Missing Codex',%d)`, baseTime.Add(98*time.Minute).UnixMilli()),
		fmt.Sprintf(`INSERT INTO project_roots VALUES ('p-alpha','%s')`, workspace),
		fmt.Sprintf(`INSERT INTO project_roots VALUES ('p-beta','%s')`, beta),
		fmt.Sprintf(`INSERT INTO project_roots VALUES ('p-missing','%s')`, missing),
	}
	for i := 0; i < 2; i++ {
		codexStatements = append(codexStatements, fmt.Sprintf(
			`INSERT INTO threads VALUES ('%s',%d)`, workspace, baseTime.Add(30*time.Minute).Unix()))
	}
	for i := 0; i < 3; i++ {
		codexStatements = append(codexStatements, fmt.Sprintf(
			`INSERT INTO threads VALUES ('%s',%d)`, alias, baseTime.Add(35*time.Minute).Unix()))
	}
	codexStatements = append(codexStatements,
		fmt.Sprintf(`INSERT INTO threads VALUES ('%s',%d)`, beta, baseTime.Add(45*time.Minute).Unix()),
		fmt.Sprintf(`INSERT INTO threads VALUES ('%s',%d)`, tempProject, baseTime.Add(99*time.Minute).Unix()),
		fmt.Sprintf(`INSERT INTO threads VALUES ('%s',%d)`, missing, baseTime.Add(97*time.Minute).Unix()),
		fmt.Sprintf(`INSERT INTO threads VALUES ('%s',%d)`, home, baseTime.Add(98*time.Minute).Unix()),
	)
	createDiscoveryDB(t, codexDB, codexStatements...)

	dshRoot := filepath.Join(base, "dsh")
	writeDSHSession := func(path string, id string, mod time.Time) {
		writeDiscoveryFile(t, filepath.Join(dshRoot, "--"+encodeDSHPath(path)+"--", id, "session.v4.jsonl.zstd"),
			"fixture", mod)
	}
	writeDSHSession(workspace, "11111111-1111-4111-8111-111111111111", baseTime.Add(18*time.Minute))
	writeDSHSession(workspace, "22222222-2222-4222-8222-222222222222", baseTime.Add(24*time.Minute))
	writeDSHSession(deep, "33333333-3333-4333-8333-333333333333", baseTime.Add(5*time.Minute))
	writeDSHSession(missing, "44444444-4444-4444-8444-444444444444", baseTime.Add(99*time.Minute))

	mcodeDB := filepath.Join(base, "mcode", "runtime-state.sqlite")
	if err := os.MkdirAll(filepath.Dir(mcodeDB), 0o700); err != nil {
		t.Fatal(err)
	}
	mcodeStatement := func(kind, dir, display string, hidden int, count int, at time.Time) string {
		return fmt.Sprintf(
			`INSERT INTO local_runtime_projects (project_kind, workspace_dir, hidden, display_name, session_count, latest_activity_at_ms) VALUES ('%s','%s',%d,'%s',%d,%d)`,
			kind, dir, hidden, display, count, at.UnixMilli(),
		)
	}
	createDiscoveryDB(t, mcodeDB,
		`CREATE TABLE local_runtime_projects (
		 project_kind TEXT, workspace_dir TEXT, hidden INTEGER,
		 display_name TEXT, session_count INTEGER, latest_activity_at_ms INTEGER
		)`,
		mcodeStatement("workspace", workspace, "Alpha Mini", 0, 4, baseTime.Add(60*time.Minute)),
		mcodeStatement("workspace", alias, "Alpha Alias", 0, 3, baseTime.Add(80*time.Minute)),
		mcodeStatement("workspace", beta, "Beta Mini", 0, 1, baseTime.Add(70*time.Minute)),
		mcodeStatement("workspace", gamma, "Gamma Native", 0, 7, baseTime.Add(90*time.Minute)),
		mcodeStatement("workspace", deep, "Deep Hidden", 1, 9, baseTime.Add(99*time.Minute)),
		mcodeStatement("workspace", tempProject, "Temp Project", 0, 9, baseTime.Add(99*time.Minute)),
		mcodeStatement("workspace", home, "Home Root", 0, 9, baseTime.Add(99*time.Minute)),
	)
	beforeMCode := directoryNames(t, filepath.Dir(mcodeDB))
	beforeCodex := directoryNames(t, filepath.Dir(codexDB))

	scanner := NewScanner(Options{
		HomeDir:          home,
		AgyProjectsDir:   agyProjectsDir,
		AgySQLitePath:    agyDesktopDB,
		AgyCLISQLitePath: agyCLIDB,
		CodexStatePath:   codexDB,
		DSHSessionsDir:   dshRoot,
		MCodeSQLitePath:  mcodeDB,
		CodexSessionsDir: filepath.Join(base, "no-codex-sessions"),
		Now:              func() time.Time { return baseTime.Add(2 * time.Hour) },
	})
	projects, err := scanner.DiscoverProjects(context.Background(), []protocol.WorkspaceBinding{
		{
			WorkspaceKey: "repo:alpha", PrimaryPath: alias,
			ExtraPaths: []string{beta},
		},
	})
	if err != nil {
		t.Fatalf("DiscoverProjects: %v", err)
	}
	if len(projects) != 5 {
		t.Fatalf("projects = %+v, want 5", projects)
	}
	wantOrder := []string{canonicalWorkspace, canonicalBeta, canonicalGamma, canonicalCLIOnly, canonicalDeep}
	for index, path := range wantOrder {
		if projects[index].PrimaryPath != path {
			t.Fatalf("projects[%d] path = %q, want %q; list=%+v", index, projects[index].PrimaryPath, path, projects)
		}
	}
	for _, project := range projects {
		if strings.TrimSpace(project.DisplayName) == "" || strings.TrimSpace(project.SuggestedWorkspaceKey) == "" {
			t.Fatalf("project is missing a display name or suggested key: %+v", project)
		}
		if !protocol.ValidWorkspaceKey(project.SuggestedWorkspaceKey) {
			t.Fatalf("suggested workspace key is invalid: %+v", project)
		}
		if strings.Contains(project.DisplayName, home) || strings.Contains(project.SuggestedWorkspaceKey, home) {
			t.Fatalf("project leaked the home path: %+v", project)
		}
	}
	alpha, ok := findDiscoveredProject(projects, canonicalWorkspace)
	if !ok {
		t.Fatalf("alpha project missing from %+v", projects)
	}
	if alpha.DisplayName != "Alpha Codex" || alpha.SuggestedWorkspaceKey != "Alpha-Codex" ||
		alpha.SessionCount != 17 || alpha.LastActiveAt != baseTime.Add(80*time.Minute).Format(time.RFC3339) {
		t.Fatalf("alpha aggregate = %+v", alpha)
	}
	if strings.Join(alpha.Providers, ",") != "agy,codex,dsh,mcode" {
		t.Fatalf("alpha providers = %v", alpha.Providers)
	}
	if alpha.ProviderHints["agy"] != "proj-alpha" || len(alpha.ProviderHints) != 1 {
		t.Fatalf("alpha provider hints = %v", alpha.ProviderHints)
	}
	if !alpha.AlreadyBound || alpha.BoundWorkspaceKey != "repo:alpha" {
		t.Fatalf("alpha binding = %+v", alpha)
	}
	betaProject, ok := findDiscoveredProject(projects, canonicalBeta)
	if !ok {
		t.Fatalf("beta project missing")
	}
	if betaProject.DisplayName != "Beta Codex" || betaProject.SessionCount != 3 ||
		strings.Join(betaProject.Providers, ",") != "agy,codex,mcode" ||
		betaProject.ProviderHints["agy"] != "proj-beta" ||
		!betaProject.AlreadyBound || betaProject.BoundWorkspaceKey != "repo:alpha" {
		t.Fatalf("beta aggregate = %+v", betaProject)
	}
	gammaProject, ok := findDiscoveredProject(projects, canonicalGamma)
	if !ok || gammaProject.DisplayName != "Gamma Native" ||
		gammaProject.SuggestedWorkspaceKey != "Gamma-Native" ||
		strings.Join(gammaProject.Providers, ",") != "mcode" ||
		gammaProject.SessionCount != 7 || gammaProject.AlreadyBound ||
		len(gammaProject.ProviderHints) != 0 {
		t.Fatalf("gamma aggregate = %+v ok=%v", gammaProject, ok)
	}
	cliProject, ok := findDiscoveredProject(projects, canonicalCLIOnly)
	if !ok || cliProject.DisplayName != "cli-only" ||
		strings.Join(cliProject.Providers, ",") != "agy" || cliProject.SessionCount != 1 ||
		len(cliProject.ProviderHints) != 0 {
		t.Fatalf("cli-only aggregate = %+v ok=%v", cliProject, ok)
	}
	deepProject, ok := findDiscoveredProject(projects, canonicalDeep)
	if !ok || deepProject.DisplayName != "deep-project" ||
		strings.Join(deepProject.Providers, ",") != "dsh" ||
		deepProject.SessionCount != 1 || deepProject.AlreadyBound {
		t.Fatalf("deep-project aggregate = %+v ok=%v", deepProject, ok)
	}
	canonicalTemp := canonicalPath(tempProject)
	canonicalHome := canonicalPath(home)
	canonicalMissing := canonicalPath(missing)
	for _, project := range projects {
		switch project.PrimaryPath {
		case canonicalTemp, canonicalHome, canonicalMissing:
			t.Fatalf("filtered path leaked into projects: %+v", project)
		}
	}
	if fallback := suggestWorkspaceKey("时节", "/opt/example/时节"); !protocol.ValidWorkspaceKey(fallback) {
		t.Fatalf("non-ASCII display name fallback key is invalid: %q", fallback)
	}
	if after := directoryNames(t, filepath.Dir(mcodeDB)); strings.Join(beforeMCode, ",") != strings.Join(after, ",") {
		t.Fatalf("immutable project read changed mcode directory entries: %v -> %v", beforeMCode, after)
	}
	if after := directoryNames(t, filepath.Dir(codexDB)); strings.Join(beforeCodex, ",") != strings.Join(after, ",") {
		t.Fatalf("immutable project read changed codex directory entries: %v -> %v", beforeCodex, after)
	}
}

func TestDiscoverProjectsMissingStoresDegradeToEmpty(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	scanner := NewScanner(Options{HomeDir: home})
	projects, err := scanner.DiscoverProjects(context.Background(), nil)
	if err != nil {
		t.Fatalf("DiscoverProjects: %v", err)
	}
	if len(projects) != 0 {
		t.Fatalf("missing stores returned %+v", projects)
	}
}

func TestIsTCCProtectedPathIsLexicalAndCaseInsensitive(t *testing.T) {
	scanner := NewScanner(Options{HomeDir: "/opt/pigeon-test-home"})
	for _, raw := range []string{
		"/opt/pigeon-test-home/Documents",
		"/opt/pigeon-test-home/documents/child",
		"/opt/pigeon-test-home/Desktop/child",
		"/opt/pigeon-test-home/Downloads/child",
		"/opt/pigeon-test-home/DoCuMeNtS/secret-proj",
	} {
		if !scanner.isTCCProtectedPath(raw) {
			t.Errorf("isTCCProtectedPath(%q) = false, want true", raw)
		}
	}
	for _, raw := range []string{
		"",
		"/opt/pigeon-test-home",
		"/opt/pigeon-test-home/Workspaces/real-proj",
		"/opt/pigeon-test-home/Documents2/real-proj",
		"/opt/pigeon-test-home/Desktop-archive/real-proj",
		"/opt/other/Documents/real-proj",
		"Documents/real-proj",
		"/opt/pigeon-test-home/Documents/../Workspaces/real-proj",
	} {
		if scanner.isTCCProtectedPath(raw) {
			t.Errorf("isTCCProtectedPath(%q) = true, want false", raw)
		}
	}
}

func TestDiscoverProjectsSkipsTCCProtectedDirectoriesUnlessExplicitlyBound(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	home = canonicalPath(home)
	realProject := filepath.Join(home, "Workspaces", "real-proj")
	documents := filepath.Join(home, "Documents")
	desktop := filepath.Join(home, "Desktop")
	downloads := filepath.Join(home, "Downloads")
	secretProject := filepath.Join(documents, "secret-proj")
	deskProject := filepath.Join(desktop, "desk-proj")
	dlProject := filepath.Join(downloads, "dl-proj")
	for _, dir := range []string{realProject, secretProject, deskProject, dlProject} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	realProject = canonicalPath(realProject)
	secretProject = canonicalPath(secretProject)
	deskProject = canonicalPath(deskProject)
	dlProject = canonicalPath(dlProject)
	projects := []string{realProject, secretProject, deskProject, dlProject}
	projectNames := []string{"real-proj", "secret-proj", "desk-proj", "dl-proj"}
	baseTime := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	fileURI := func(path string) string {
		return (&url.URL{Scheme: "file", Path: path}).String()
	}

	agyProjectsDir := filepath.Join(home, ".gemini", "config", "projects")
	if err := os.MkdirAll(agyProjectsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	agyDB := filepath.Join(base, "agy", "conversation_summaries.db")
	if err := os.MkdirAll(filepath.Dir(agyDB), 0o700); err != nil {
		t.Fatal(err)
	}
	agyStatements := []string{
		`CREATE TABLE conversation_summaries (
		 conversation_id TEXT, last_modified_time TEXT, workspace_uris TEXT,
		 project_id TEXT, parent_conversation_id TEXT
		)`,
	}
	for i, path := range projects {
		projectID := fmt.Sprintf("proj-%d", i)
		writeDiscoveryFile(t,
			filepath.Join(agyProjectsDir, projectID+".json"),
			fmt.Sprintf(`{"id":%q,"name":%q,"projectResources":{"resources":[{"folderUri":%q}]}}`,
				projectID, projectNames[i], fileURI(path)),
			baseTime)
		uris, err := json.Marshal([]string{fileURI(path)})
		if err != nil {
			t.Fatal(err)
		}
		agyStatements = append(agyStatements, fmt.Sprintf(
			`INSERT INTO conversation_summaries VALUES ('agy-%d','%s','%s','%s','')`,
			i, baseTime.Add(time.Duration(i+1)*time.Minute).Format(time.RFC3339),
			strings.ReplaceAll(string(uris), "'", "''"), projectID))
	}
	createDiscoveryDB(t, agyDB, agyStatements...)

	codexDB := filepath.Join(base, "codex", "state_5.sqlite")
	if err := os.MkdirAll(filepath.Dir(codexDB), 0o700); err != nil {
		t.Fatal(err)
	}
	codexStatements := []string{
		`CREATE TABLE projects (id TEXT PRIMARY KEY, name TEXT, updated_at_ms INTEGER)`,
		`CREATE TABLE project_roots (project_id TEXT, path TEXT)`,
		`CREATE TABLE threads (cwd TEXT, updated_at INTEGER)`,
	}
	for i, path := range projects {
		codexStatements = append(codexStatements,
			fmt.Sprintf(`INSERT INTO projects VALUES ('codex-%d','Codex %s',%d)`,
				i, projectNames[i], baseTime.Add(time.Duration(i)*time.Minute).UnixMilli()),
			fmt.Sprintf(`INSERT INTO project_roots VALUES ('codex-%d','%s')`, i, path),
			fmt.Sprintf(`INSERT INTO threads VALUES ('%s',%d)`,
				path, baseTime.Add(time.Duration(i)*time.Minute).Unix()),
		)
	}
	createDiscoveryDB(t, codexDB, codexStatements...)

	dshRoot := filepath.Join(base, "dsh")
	for i, path := range projects {
		sessionID := fmt.Sprintf("10000000-0000-4000-8000-%012d", i)
		writeDiscoveryFile(t,
			filepath.Join(dshRoot, "--"+encodeDSHPath(path)+"--", sessionID, "session.v4.jsonl.zstd"),
			"fixture", baseTime.Add(time.Duration(i)*time.Minute))
	}

	mcodeDB := filepath.Join(base, "mcode", "runtime-state.sqlite")
	if err := os.MkdirAll(filepath.Dir(mcodeDB), 0o700); err != nil {
		t.Fatal(err)
	}
	mcodeStatements := []string{
		`CREATE TABLE local_runtime_projects (
		 project_kind TEXT, workspace_dir TEXT, hidden INTEGER,
		 display_name TEXT, session_count INTEGER, latest_activity_at_ms INTEGER
		)`,
	}
	for i, path := range projects {
		mcodeStatements = append(mcodeStatements, fmt.Sprintf(
			`INSERT INTO local_runtime_projects VALUES ('workspace','%s',0,'%s',%d,%d)`,
			path, projectNames[i], i+1, baseTime.Add(time.Duration(i)*time.Minute).UnixMilli()))
	}
	createDiscoveryDB(t, mcodeDB, mcodeStatements...)

	scanner := NewScanner(Options{
		HomeDir:          home,
		AgyProjectsDir:   agyProjectsDir,
		AgySQLitePath:    agyDB,
		AgyCLISQLitePath: filepath.Join(base, "missing-agy-cli.db"),
		CodexStatePath:   codexDB,
		CodexSessionsDir: filepath.Join(base, "missing-codex-sessions"),
		DSHSessionsDir:   dshRoot,
		MCodeSQLitePath:  mcodeDB,
		Now:              func() time.Time { return baseTime.Add(time.Hour) },
	})
	assertPaths := func(got []protocol.DiscoveredProject, want ...string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("projects = %+v, want paths %v", got, want)
		}
		seen := make(map[string]protocol.DiscoveredProject, len(got))
		for _, project := range got {
			seen[project.PrimaryPath] = project
		}
		for _, path := range want {
			if _, ok := seen[path]; !ok {
				t.Fatalf("project %q missing from %+v", path, got)
			}
		}
	}

	got, err := scanner.DiscoverProjects(context.Background(), nil)
	if err != nil {
		t.Fatalf("DiscoverProjects: %v", err)
	}
	assertPaths(got, realProject)
	realFound, ok := findDiscoveredProject(got, realProject)
	if !ok || strings.Join(realFound.Providers, ",") != "agy,codex,dsh,mcode" {
		t.Fatalf("real project = %+v ok=%v", realFound, ok)
	}

	if err := os.Chmod(documents, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(documents, 0o700) })
	got, err = scanner.DiscoverProjects(context.Background(), nil)
	if err != nil {
		t.Fatalf("DiscoverProjects with unreadable Documents: %v", err)
	}
	assertPaths(got, realProject)
	if err := os.Chmod(documents, 0o700); err != nil {
		t.Fatal(err)
	}

	got, err = scanner.DiscoverProjects(context.Background(), []protocol.WorkspaceBinding{{
		WorkspaceKey: "repo:secret", PrimaryPath: secretProject,
	}})
	if err != nil {
		t.Fatalf("DiscoverProjects with explicit binding: %v", err)
	}
	assertPaths(got, realProject, secretProject)
	secretFound, ok := findDiscoveredProject(got, secretProject)
	if !ok || !secretFound.AlreadyBound || secretFound.BoundWorkspaceKey != "repo:secret" ||
		strings.Join(secretFound.Providers, ",") != "agy,codex,dsh,mcode" {
		t.Fatalf("explicitly bound secret project = %+v ok=%v", secretFound, ok)
	}
}

func TestDiscoverResolvesHintsByCanonicalIDAndAllAliases(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	other := filepath.Join(base, "other")
	for _, dir := range []string{workspace, other} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	baseTime := time.Date(2026, 12, 30, 15, 0, 0, 0, time.UTC)
	mcodeDB := filepath.Join(base, "mcode", "runtime-state.sqlite")
	agyDB := filepath.Join(base, "agy", "conversation_summaries.db")
	for _, path := range []string{mcodeDB, agyDB} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	mcodeID := "11111111-2222-4333-8444-555555555555"
	agyID := "66666666-7777-4888-8999-aaaaaaaaaaaa"
	createDiscoveryDB(t, mcodeDB,
		`CREATE TABLE local_runtime_sessions (
		 session_id TEXT, title TEXT, workspace_dir TEXT, project_workspace_dir TEXT,
		 updated_at_ms INTEGER, archived INTEGER, project_id TEXT
		)`,
		fmt.Sprintf(`INSERT INTO local_runtime_sessions VALUES ('%s','锚点会话','%s','',%d,0,'project-alpha')`,
			mcodeID, other, baseTime.Add(5*time.Minute).UnixMilli()),
	)
	uris, _ := json.Marshal([]string{(&url.URL{Scheme: "file", Path: other}).String()})
	createDiscoveryDB(t, agyDB,
		`CREATE TABLE conversation_summaries (
		 conversation_id TEXT, title TEXT, preview TEXT, last_modified_time TEXT,
		 workspace_uris TEXT, project_id TEXT, app_data_dir TEXT, source TEXT,
		 parent_conversation_id TEXT
		)`,
		fmt.Sprintf(`INSERT INTO conversation_summaries VALUES ('%s','Antigravity 锚点','','%s','%s','project-agy','antigravity','',NULL)`,
			agyID, baseTime.Add(6*time.Minute).Format("2006-01-02 15:04:05+00:00"), strings.ReplaceAll(string(uris), "'", "''")),
	)

	cases := []struct {
		name      string
		hints     map[string]string
		wantMCode int
		wantAgy   int
	}{
		{"mcode alias m4", map[string]string{"m4": "project-alpha"}, 1, 0},
		{"mcode alias minimax", map[string]string{"minimax": "project-alpha"}, 1, 0},
		{"mcode alias minimax-code", map[string]string{"minimax-code": "project-alpha"}, 1, 0},
		{"mcode alias case and whitespace", map[string]string{" MiniMax-Code ": " project-alpha "}, 1, 0},
		{"mcode canonical", map[string]string{"mcode": "project-alpha"}, 1, 0},
		{"agy alias antigravity", map[string]string{"antigravity": "project-agy"}, 0, 1},
		{"agy alias case and whitespace", map[string]string{" ANTIGRAVITY ": " project-agy "}, 0, 1},
		{"agy canonical", map[string]string{"agy": "project-agy"}, 0, 1},
		{"canonical key wins over alias", map[string]string{"m4": "project-alpha", "mcode": "project-other"}, 0, 0},
		{"alias value fills empty canonical", map[string]string{"m4": "project-alpha", "mcode": ""}, 1, 0},
		{"conflicting aliases deterministic", map[string]string{"m4": "project-alpha", "minimax": "project-other"}, 1, 0},
		{"unknown hint keys ignored", map[string]string{"custom": "project-alpha", "other": "project-agy"}, 0, 0},
		{"wrong hint values ignored", map[string]string{"m4": "project-other", "antigravity": "project-other"}, 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scanner := NewScanner(Options{
				CodexSessionsDir: filepath.Join(base, "missing-codex"),
				DSHSessionsDir:   filepath.Join(base, "missing-dsh"),
				MCodeSQLitePath:  mcodeDB,
				AgySQLitePath:    agyDB,
				AgyCLISQLitePath: filepath.Join(base, "missing-agy-cli.db"),
				HomeDir:          filepath.Join(base, "home"),
			})
			list, err := scanner.Discover(context.Background(), protocol.WorkspaceBinding{
				WorkspaceKey: "repo:hint-aliases", PrimaryPath: workspace,
				ProviderHints:     tc.hints,
				DefaultPermission: protocol.WorkspacePermissionReadOnly,
			})
			if err != nil {
				t.Fatalf("Discover: %v", err)
			}
			gotMCode, gotAgy := 0, 0
			for _, ref := range list.Sessions {
				switch ref.Provider {
				case "mcode":
					if ref.SessionID != mcodeID {
						t.Fatalf("unexpected mcode session: %+v", ref)
					}
					gotMCode++
				case "agy":
					if ref.SessionID != agyID {
						t.Fatalf("unexpected agy session: %+v", ref)
					}
					gotAgy++
				}
			}
			if gotMCode != tc.wantMCode || gotAgy != tc.wantAgy {
				t.Fatalf("matched sessions = mcode:%d agy:%d, want mcode:%d agy:%d (hints=%v, all=%+v)",
					gotMCode, gotAgy, tc.wantMCode, tc.wantAgy, tc.hints, list.Sessions)
			}
		})
	}
}
