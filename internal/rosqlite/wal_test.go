package rosqlite

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// writeWALFixtureDB creates a small database with an explicit page size and a
// single session row. It closes the connection, so the result is a complete
// rollback-journal database with every page in the main file.
func writeWALFixtureDB(t *testing.T, path string, pageSize int, title string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open fixture database: %v", err)
	}
	if pageSize > 0 {
		if _, err := db.Exec(fmt.Sprintf("PRAGMA page_size=%d", pageSize)); err != nil {
			db.Close()
			t.Fatalf("set fixture page size: %v", err)
		}
	}
	if _, err := db.Exec(`CREATE TABLE sessions (id TEXT PRIMARY KEY, title TEXT)`); err != nil {
		db.Close()
		t.Fatalf("create fixture table: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO sessions (id, title) VALUES ('ses_1', ?)`, title); err != nil {
		db.Close()
		t.Fatalf("insert fixture row: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close fixture database: %v", err)
	}
}

// openTestWALWriter opens a live writer in WAL mode with automatic
// checkpoints disabled. The writer stays open for the duration of the test so
// committed pages remain only in the WAL.
func openTestWALWriter(t *testing.T, path string, pageSize int) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open WAL writer: %v", err)
	}
	db.SetMaxOpenConns(1)
	if pageSize > 0 {
		if _, err := db.Exec(fmt.Sprintf("PRAGMA page_size=%d", pageSize)); err != nil {
			db.Close()
			t.Fatalf("set writer page size: %v", err)
		}
	}
	var mode string
	if err := db.QueryRow("PRAGMA journal_mode=WAL").Scan(&mode); err != nil {
		db.Close()
		t.Fatalf("enable WAL mode: %v", err)
	}
	if !strings.EqualFold(mode, "wal") {
		db.Close()
		t.Fatalf("journal_mode = %q, want wal", mode)
	}
	if _, err := db.Exec("PRAGMA wal_autocheckpoint=0"); err != nil {
		db.Close()
		t.Fatalf("disable automatic checkpoints: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close WAL writer: %v", err)
		}
	})
	return db
}

func TestOpenImmutableReadsUncheckpointedWAL(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "wal.sqlite")
	writer := openTestWALWriter(t, path, 4096)
	if _, err := writer.Exec(`CREATE TABLE sessions (id TEXT PRIMARY KEY, title TEXT)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := writer.Exec(`INSERT INTO sessions (id, title) VALUES ('ses_1', ?)`, "first WAL value"); err != nil {
		t.Fatalf("insert initial row: %v", err)
	}

	reader, err := OpenImmutable(path)
	if err != nil {
		t.Fatalf("OpenImmutable: %v", err)
	}
	t.Cleanup(func() { reader.Close() })
	var title string
	if err := reader.QueryRow(`SELECT title FROM sessions WHERE id = 'ses_1'`).Scan(&title); err != nil {
		t.Fatalf("read first committed WAL row: %v", err)
	}
	if title != "first WAL value" {
		t.Fatalf("title = %q, want %q", title, "first WAL value")
	}

	// Commit another transaction while the writer is still open, then open a
	// fresh reader. The writer is deliberately not closed anywhere in between.
	if _, err := writer.Exec(`UPDATE sessions SET title = ? WHERE id = 'ses_1'`, "second WAL value"); err != nil {
		t.Fatalf("update row in open writer: %v", err)
	}
	fresh, err := OpenImmutable(path)
	if err != nil {
		t.Fatalf("OpenImmutable after update: %v", err)
	}
	t.Cleanup(func() { fresh.Close() })
	title = ""
	if err := fresh.QueryRow(`SELECT title FROM sessions WHERE id = 'ses_1'`).Scan(&title); err != nil {
		t.Fatalf("read updated WAL row: %v", err)
	}
	if title != "second WAL value" {
		t.Fatalf("updated title = %q, want %q", title, "second WAL value")
	}

	// The overlay VFS is read-only just like the plain immutable opener.
	for _, stmt := range []string{
		`INSERT INTO sessions (id, title) VALUES ('ses_2', 'must fail')`,
		`UPDATE sessions SET title = 'must fail' WHERE id = 'ses_1'`,
		`DELETE FROM sessions WHERE id = 'ses_1'`,
		`CREATE TABLE extra (id TEXT)`,
	} {
		if _, err := fresh.Exec(stmt); err == nil {
			t.Fatalf("write %q unexpectedly succeeded through the WAL overlay", stmt)
		}
	}
}

func TestOpenImmutableSeesWALPageGrowthAndLatestCommit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "growth.sqlite")
	writer := openTestWALWriter(t, path, 4096)
	if _, err := writer.Exec(`CREATE TABLE kv (k INTEGER PRIMARY KEY, v TEXT)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := writer.Exec(`INSERT INTO kv (k, v) VALUES (1, ?)`, "initial"); err != nil {
		t.Fatalf("insert initial row: %v", err)
	}

	initial, err := OpenImmutable(path)
	if err != nil {
		t.Fatalf("OpenImmutable initial: %v", err)
	}
	var value string
	if err := initial.QueryRow(`SELECT v FROM kv WHERE k = 1`).Scan(&value); err != nil {
		t.Fatalf("read initial WAL row: %v", err)
	}
	if value != "initial" {
		t.Fatalf("initial value = %q, want %q", value, "initial")
	}
	if err := initial.Close(); err != nil {
		t.Fatalf("close initial reader: %v", err)
	}

	mainInfo, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat main database before growth: %v", err)
	}

	// Several separate commits overwrite the same page. The last commit must
	// win, and none of these writes may touch the main database file.
	for i := 0; i < 6; i++ {
		if _, err := writer.Exec(`UPDATE kv SET v = ? WHERE k = 1`, fmt.Sprintf("version-%d", i)); err != nil {
			t.Fatalf("update iteration %d: %v", i, err)
		}
	}
	bulk := strings.Repeat("x", 240)
	tx, err := writer.Begin()
	if err != nil {
		t.Fatalf("begin bulk transaction: %v", err)
	}
	stmt, err := tx.Prepare(`INSERT INTO kv (k, v) VALUES (?, ?)`)
	if err != nil {
		tx.Rollback()
		t.Fatalf("prepare bulk insert: %v", err)
	}
	for i := 2; i <= 700; i++ {
		if _, err := stmt.Exec(i, fmt.Sprintf("%03d-%s", i, bulk)); err != nil {
			stmt.Close()
			tx.Rollback()
			t.Fatalf("insert row %d: %v", i, err)
		}
	}
	if err := stmt.Close(); err != nil {
		tx.Rollback()
		t.Fatalf("close bulk statement: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit bulk insert: %v", err)
	}

	mainAfter, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat main database after growth: %v", err)
	}
	if mainAfter.Size() != mainInfo.Size() {
		t.Fatalf("main database size changed from %d to %d while committed pages stayed in the WAL", mainInfo.Size(), mainAfter.Size())
	}
	walInfo, err := os.Stat(path + "-wal")
	if err != nil {
		t.Fatalf("stat WAL: %v", err)
	}
	if walInfo.Size() == 0 {
		t.Fatal("WAL is empty while the writer is open with automatic checkpoints disabled")
	}

	reader, err := OpenImmutable(path)
	if err != nil {
		t.Fatalf("OpenImmutable after growth: %v", err)
	}
	t.Cleanup(func() { reader.Close() })
	var count int
	if err := reader.QueryRow(`SELECT count(*) FROM kv`).Scan(&count); err != nil {
		t.Fatalf("count rows through WAL overlay: %v", err)
	}
	if count != 700 {
		t.Fatalf("row count = %d, want 700", count)
	}
	value = ""
	if err := reader.QueryRow(`SELECT v FROM kv WHERE k = 1`).Scan(&value); err != nil {
		t.Fatalf("read latest overwrite: %v", err)
	}
	if value != "version-5" {
		t.Fatalf("latest value = %q, want %q", value, "version-5")
	}
	var last string
	if err := reader.QueryRow(`SELECT v FROM kv WHERE k = 700`).Scan(&last); err != nil {
		t.Fatalf("read row from grown WAL pages: %v", err)
	}
	if !strings.HasPrefix(last, "700-") {
		t.Fatalf("last row value = %q, want 700- prefix", last)
	}

	mainFinal, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat main database after overlay read: %v", err)
	}
	if mainFinal.Size() != mainInfo.Size() {
		t.Fatalf("overlay read changed main database size from %d to %d", mainInfo.Size(), mainFinal.Size())
	}
}

type testFileState struct {
	Name    string
	Mode    os.FileMode
	Size    int64
	ModTime int64
	Hash    [32]byte
}

func snapshotTree(t *testing.T, dir string) []testFileState {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read directory %s: %v", dir, err)
	}
	states := make([]testFileState, 0, len(entries))
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatalf("stat %s: %v", path, err)
		}
		state := testFileState{
			Name: entry.Name(), Mode: info.Mode(), Size: info.Size(), ModTime: info.ModTime().UnixNano(),
		}
		if info.Mode().IsRegular() {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s for snapshot: %v", path, err)
			}
			state.Size = int64(len(raw))
			state.Hash = sha256.Sum256(raw)
		}
		states = append(states, state)
	}
	return states
}

func TestOpenImmutableLeavesWALDatabaseFilesUntouched(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "watched.sqlite")
	writer := openTestWALWriter(t, path, 4096)
	if _, err := writer.Exec(`CREATE TABLE sessions (id TEXT PRIMARY KEY, title TEXT)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := writer.Exec(`INSERT INTO sessions (id, title) VALUES ('ses_1', ?)`, "watched value"); err != nil {
		t.Fatalf("insert row: %v", err)
	}
	if _, err := os.Stat(path + "-wal"); err != nil {
		t.Fatalf("expected WAL beside the database: %v", err)
	}

	before := snapshotTree(t, dir)
	reader, err := OpenImmutable(path)
	if err != nil {
		t.Fatalf("OpenImmutable: %v", err)
	}
	var title string
	if err := reader.QueryRow(`SELECT title FROM sessions WHERE id = 'ses_1'`).Scan(&title); err != nil {
		t.Fatalf("read WAL overlay: %v", err)
	}
	if title != "watched value" {
		t.Fatalf("title = %q, want %q", title, "watched value")
	}
	afterQuery := snapshotTree(t, dir)
	if !reflect.DeepEqual(before, afterQuery) {
		t.Fatalf("files changed after open/query:\nbefore: %+v\nafter:  %+v", before, afterQuery)
	}
	if err := reader.Close(); err != nil {
		t.Fatalf("close reader: %v", err)
	}
	afterClose := snapshotTree(t, dir)
	if !reflect.DeepEqual(before, afterClose) {
		t.Fatalf("files changed after close:\nbefore: %+v\nafter:  %+v", before, afterClose)
	}
}

func TestOpenImmutableReadsReadOnlyWALCopy(t *testing.T) {
	sourceDir := t.TempDir()
	sourcePath := filepath.Join(sourceDir, "source.sqlite")
	writer := openTestWALWriter(t, sourcePath, 4096)
	if _, err := writer.Exec(`CREATE TABLE sessions (id TEXT PRIMARY KEY, title TEXT)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := writer.Exec(`INSERT INTO sessions (id, title) VALUES ('ses_1', ?)`, "read-only WAL value"); err != nil {
		t.Fatalf("insert row: %v", err)
	}
	mainBytes, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatalf("read source main database: %v", err)
	}
	walBytes, err := os.ReadFile(sourcePath + "-wal")
	if err != nil {
		t.Fatalf("read source WAL: %v", err)
	}
	if len(walBytes) == 0 {
		t.Fatal("source WAL is empty")
	}

	roDir := t.TempDir()
	roPath := filepath.Join(roDir, "readonly.sqlite")
	if err := os.WriteFile(roPath, mainBytes, 0o600); err != nil {
		t.Fatalf("write main copy: %v", err)
	}
	if err := os.WriteFile(roPath+"-wal", walBytes, 0o600); err != nil {
		t.Fatalf("write WAL copy: %v", err)
	}
	if err := os.Chmod(roPath, 0o400); err != nil {
		t.Fatalf("make main copy read-only: %v", err)
	}
	if err := os.Chmod(roPath+"-wal", 0o400); err != nil {
		t.Fatalf("make WAL copy read-only: %v", err)
	}
	if err := os.Chmod(roDir, 0o500); err != nil {
		t.Fatalf("make copy directory read-only: %v", err)
	}
	t.Cleanup(func() {
		os.Chmod(roDir, 0o700)
		os.Chmod(roPath, 0o600)
		os.Chmod(roPath+"-wal", 0o600)
	})
	info, err := os.Stat(roDir)
	if err != nil {
		t.Fatalf("stat read-only directory: %v", err)
	}
	if info.Mode().Perm() != 0o500 {
		t.Fatalf("read-only directory mode = %o, want 500", info.Mode().Perm())
	}

	before := snapshotTree(t, roDir)
	if len(before) != 2 || before[0].Name != "readonly.sqlite" || before[1].Name != "readonly.sqlite-wal" {
		t.Fatalf("unexpected read-only directory contents before open: %+v", before)
	}
	reader, err := OpenImmutable(roPath)
	if err != nil {
		t.Fatalf("OpenImmutable read-only copy: %v", err)
	}
	var title string
	if err := reader.QueryRow(`SELECT title FROM sessions WHERE id = 'ses_1'`).Scan(&title); err != nil {
		t.Fatalf("read WAL overlay in read-only directory: %v", err)
	}
	if title != "read-only WAL value" {
		t.Fatalf("title = %q, want %q", title, "read-only WAL value")
	}
	afterQuery := snapshotTree(t, roDir)
	if !reflect.DeepEqual(before, afterQuery) {
		t.Fatalf("read-only files changed after open/query:\nbefore: %+v\nafter:  %+v", before, afterQuery)
	}
	if err := reader.Close(); err != nil {
		t.Fatalf("close read-only reader: %v", err)
	}
	afterClose := snapshotTree(t, roDir)
	if !reflect.DeepEqual(before, afterClose) {
		t.Fatalf("read-only files changed after close:\nbefore: %+v\nafter:  %+v", before, afterClose)
	}
}
