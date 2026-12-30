package discovery

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pigeon/internal/protocol"
)

func TestDiscoverAgyScansDesktopAndCLIDatabasesAndDeduplicates(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	other := filepath.Join(base, "other")
	for _, dir := range []string{workspace, other} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	desktopDB := filepath.Join(base, "desktop", "conversation_summaries.db")
	cliDB := filepath.Join(base, "cli", "conversation_summaries.db")
	for _, path := range []string{desktopDB, cliDB} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	uris := func(path string) string {
		raw, _ := json.Marshal([]string{(&url.URL{Scheme: "file", Path: path}).String()})
		return strings.ReplaceAll(string(raw), "'", "''")
	}
	timestamp := func(offset time.Duration) string {
		return now.Add(offset).Format("2006-01-02 15:04:05+00:00")
	}
	const schema = `CREATE TABLE conversation_summaries (
		conversation_id TEXT, title TEXT, preview TEXT, last_modified_time TEXT,
		workspace_uris TEXT, project_id TEXT, app_data_dir TEXT, source TEXT,
		parent_conversation_id TEXT
	)`
	sharedID := "11111111-aaaa-4111-8111-111111111111"
	desktopOnlyID := "22222222-bbbb-4222-8222-222222222222"
	cliOnlyID := "33333333-cccc-4333-8333-333333333333"
	childID := "44444444-dddd-4444-8444-444444444444"
	otherID := "55555555-eeee-4555-8555-555555555555"

	createDiscoveryDB(t, desktopDB, schema,
		fmt.Sprintf(`INSERT INTO conversation_summaries VALUES ('%s','桌面共享版本','','%s','%s','','antigravity','',NULL)`,
			sharedID, timestamp(5*time.Minute), uris(workspace)),
		fmt.Sprintf(`INSERT INTO conversation_summaries VALUES ('%s','仅桌面','','%s','%s','','antigravity','',NULL)`,
			desktopOnlyID, timestamp(3*time.Minute), uris(workspace)),
		fmt.Sprintf(`INSERT INTO conversation_summaries VALUES ('%s','桌面子代理','','%s','%s','','antigravity','','%s')`,
			childID, timestamp(9*time.Minute), uris(workspace), sharedID),
		fmt.Sprintf(`INSERT INTO conversation_summaries VALUES ('%s','其他工作区','','%s','%s','','antigravity','',NULL)`,
			otherID, timestamp(8*time.Minute), uris(other)),
	)
	createDiscoveryDB(t, cliDB, schema,
		fmt.Sprintf(`INSERT INTO conversation_summaries VALUES ('%s','CLI 共享版本','','%s','%s','','','' ,NULL)`,
			sharedID, timestamp(6*time.Minute), uris(workspace)),
		fmt.Sprintf(`INSERT INTO conversation_summaries VALUES ('%s','仅 CLI','','%s','%s','','','' ,NULL)`,
			cliOnlyID, timestamp(2*time.Minute), uris(workspace)),
		fmt.Sprintf(`INSERT INTO conversation_summaries VALUES ('%s','CLI 子代理','','%s','%s','','','', '%s')`,
			childID, timestamp(10*time.Minute), uris(workspace), sharedID),
	)
	scanner := NewScanner(Options{
		CodexSessionsDir: filepath.Join(base, "missing-codex"),
		DSHSessionsDir:   filepath.Join(base, "missing-dsh"),
		MCodeSQLitePath:  filepath.Join(base, "missing-mcode.sqlite"),
		AgySQLitePath:    desktopDB,
		AgyCLISQLitePath: cliDB,
		HomeDir:          filepath.Join(base, "home"),
	})
	list, err := scanner.Discover(context.Background(), protocol.WorkspaceBinding{
		WorkspaceKey: "repo:wave5o-agy", PrimaryPath: workspace,
	})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(list.Sessions) != 3 {
		t.Fatalf("agy sessions = %+v, want three merged sessions", list.Sessions)
	}
	byID := map[string]protocol.WorkspaceSessionRef{}
	for _, ref := range list.Sessions {
		if _, duplicate := byID[ref.SessionID]; duplicate {
			t.Fatalf("duplicate session id after merge: %+v", list.Sessions)
		}
		byID[ref.SessionID] = ref
	}
	shared, ok := byID[sharedID]
	if !ok || !shared.Resumable || shared.Origin != "cli" || shared.Title != "CLI 共享版本" {
		t.Fatalf("shared session = %+v, want newer resumable CLI record", shared)
	}
	desktopOnly, ok := byID[desktopOnlyID]
	if !ok || desktopOnly.Resumable || desktopOnly.Origin != "desktop" {
		t.Fatalf("desktop-only session = %+v", desktopOnly)
	}
	cliOnly, ok := byID[cliOnlyID]
	if !ok || !cliOnly.Resumable || cliOnly.Origin != "cli" {
		t.Fatalf("CLI-only session = %+v", cliOnly)
	}
	for _, absent := range []string{childID, otherID} {
		if _, exists := byID[absent]; exists {
			t.Fatalf("filtered session %s leaked into results: %+v", absent, list.Sessions)
		}
	}
	wantOrder := []string{sharedID, desktopOnlyID, cliOnlyID}
	for i, want := range wantOrder {
		if list.Sessions[i].SessionID != want {
			t.Fatalf("session order at %d = %+v, want %s first", i, list.Sessions, want)
		}
	}
}

func TestDiscoverAgyDegradesWhenOneDatabaseIsMissingOrBroken(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	uris, _ := json.Marshal([]string{(&url.URL{Scheme: "file", Path: workspace}).String()})
	now := time.Date(2026, 12, 30, 13, 0, 0, 0, time.UTC)
	const schema = `CREATE TABLE conversation_summaries (
		conversation_id TEXT, title TEXT, preview TEXT, last_modified_time TEXT,
		workspace_uris TEXT, project_id TEXT, app_data_dir TEXT, source TEXT
	)`
	insertRow := func(id, title, appDataDir, source string) string {
		quoted := strings.ReplaceAll(string(uris), "'", "''")
		return fmt.Sprintf(`INSERT INTO conversation_summaries VALUES ('%s','%s','','%s','%s','','%s','%s')`,
			id, title, now.Format("2006-01-02 15:04:05+00:00"), quoted, appDataDir, source)
	}
	desktopDB := filepath.Join(base, "desktop", "conversation_summaries.db")
	cliDB := filepath.Join(base, "cli", "conversation_summaries.db")
	for _, path := range []string{desktopDB, cliDB} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	desktopID := "aaaaaaaa-1111-4111-8111-111111111111"
	cliID := "bbbbbbbb-2222-4222-8222-222222222222"
	createDiscoveryDB(t, desktopDB, schema, insertRow(desktopID, "桌面单库", "antigravity", ""))
	createDiscoveryDB(t, cliDB, schema, insertRow(cliID, "CLI 单库", "", ""))
	brokenDB := filepath.Join(base, "broken", "conversation_summaries.db")
	if err := os.MkdirAll(filepath.Dir(brokenDB), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(brokenDB, []byte("not sqlite"), 0o600); err != nil {
		t.Fatal(err)
	}
	missingDB := filepath.Join(base, "missing", "conversation_summaries.db")

	cases := []struct {
		name          string
		desktop       string
		cli           string
		wantID        string
		wantOrigin    string
		wantResumable bool
		wantCount     int
	}{
		{"desktop missing", missingDB, cliDB, cliID, "cli", true, 1},
		{"cli missing", desktopDB, missingDB, desktopID, "desktop", false, 1},
		{"desktop broken", brokenDB, cliDB, cliID, "cli", true, 1},
		{"same path deduplicated", desktopDB, desktopDB, desktopID, "desktop", false, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scanner := NewScanner(Options{
				CodexSessionsDir: filepath.Join(base, "missing-codex"),
				DSHSessionsDir:   filepath.Join(base, "missing-dsh"),
				MCodeSQLitePath:  filepath.Join(base, "missing-mcode.sqlite"),
				AgySQLitePath:    tc.desktop,
				AgyCLISQLitePath: tc.cli,
				HomeDir:          filepath.Join(base, "home"),
			})
			list, err := scanner.Discover(context.Background(), protocol.WorkspaceBinding{
				WorkspaceKey: "repo:wave5o-degrade", PrimaryPath: workspace,
			})
			if err != nil {
				t.Fatalf("Discover: %v", err)
			}
			if len(list.Sessions) != tc.wantCount {
				t.Fatalf("sessions = %+v, want %d", list.Sessions, tc.wantCount)
			}
			ref := list.Sessions[0]
			if ref.SessionID != tc.wantID || ref.Origin != tc.wantOrigin ||
				ref.Resumable != tc.wantResumable {
				t.Fatalf("session = %+v, want id=%s origin=%s resumable=%v",
					ref, tc.wantID, tc.wantOrigin, tc.wantResumable)
			}
		})
	}
}

func TestDiscoverAgyCLIDatabaseCascadeSourceRemainsResumable(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	cliDB := filepath.Join(base, "cli", "conversation_summaries.db")
	if err := os.MkdirAll(filepath.Dir(cliDB), 0o700); err != nil {
		t.Fatal(err)
	}
	uris, _ := json.Marshal([]string{(&url.URL{Scheme: "file", Path: workspace}).String()})
	now := time.Date(2026, 12, 30, 14, 0, 0, 0, time.UTC)
	const schema = `CREATE TABLE conversation_summaries (
		conversation_id TEXT, title TEXT, preview TEXT, last_modified_time TEXT,
		workspace_uris TEXT, project_id TEXT, app_data_dir TEXT, source TEXT,
		parent_conversation_id TEXT
	)`
	id := "66666666-ffff-4666-8666-666666666666"
	createDiscoveryDB(t, cliDB, schema,
		fmt.Sprintf(`INSERT INTO conversation_summaries VALUES ('%s','Cascade 会话','','%s','%s','','','CORTEX_TRAJECTORY_SOURCE_CASCADE_CLIENT',NULL)`,
			id, now.Format("2006-01-02 15:04:05+00:00"), strings.ReplaceAll(string(uris), "'", "''")),
	)
	scanner := NewScanner(Options{
		CodexSessionsDir: filepath.Join(base, "missing-codex"),
		DSHSessionsDir:   filepath.Join(base, "missing-dsh"),
		MCodeSQLitePath:  filepath.Join(base, "missing-mcode.sqlite"),
		AgySQLitePath:    filepath.Join(base, "missing-desktop", "conversation_summaries.db"),
		AgyCLISQLitePath: cliDB,
		HomeDir:          filepath.Join(base, "home"),
	})
	list, err := scanner.Discover(context.Background(), protocol.WorkspaceBinding{
		WorkspaceKey: "repo:wave5o-cascade", PrimaryPath: workspace,
	})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(list.Sessions) != 1 {
		t.Fatalf("sessions = %+v, want one CLI cascade session", list.Sessions)
	}
	ref := list.Sessions[0]
	if ref.SessionID != id || !ref.Resumable || ref.Origin != "cli" {
		t.Fatalf("session = %+v, want resumable cli origin", ref)
	}
}
