package discovery

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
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
