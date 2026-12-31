package rosqlite

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func writeFixture(t *testing.T, path string) []byte {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE sessions (id TEXT PRIMARY KEY, title TEXT);
INSERT INTO sessions (id, title) VALUES ('ses_1', 'fixture title');`); err != nil {
		db.Close()
		t.Fatalf("build fixture: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close fixture: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return raw
}

func TestOpenImmutableReadsExistingDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fixture.sqlite")
	writeFixture(t, path)

	db, err := OpenImmutable(path)
	if err != nil {
		t.Fatalf("OpenImmutable: %v", err)
	}
	defer db.Close()
	if got := db.Stats().MaxOpenConnections; got != 1 {
		t.Fatalf("MaxOpenConnections = %d, want 1", got)
	}
	var title string
	if err := db.QueryRow(`SELECT title FROM sessions WHERE id = 'ses_1'`).Scan(&title); err != nil {
		t.Fatalf("read immutable database: %v", err)
	}
	if title != "fixture title" {
		t.Fatalf("title = %q, want %q", title, "fixture title")
	}
}

func TestOpenImmutableRejectsWritesAndLeavesFileUnchanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fixture.sqlite")
	before := writeFixture(t, path)

	db, err := OpenImmutable(path)
	if err != nil {
		t.Fatalf("OpenImmutable: %v", err)
	}
	defer db.Close()

	for _, stmt := range []string{
		`INSERT INTO sessions (id, title) VALUES ('ses_2', 'should not land')`,
		`UPDATE sessions SET title = 'mutated' WHERE id = 'ses_1'`,
		`DELETE FROM sessions WHERE id = 'ses_1'`,
		`CREATE TABLE extra (id TEXT)`,
	} {
		if _, err := db.Exec(stmt); err == nil {
			t.Fatalf("write %q unexpectedly succeeded through OpenImmutable", stmt)
		}
	}

	var title string
	if err := db.QueryRow(`SELECT title FROM sessions WHERE id = 'ses_1'`).Scan(&title); err != nil {
		t.Fatalf("read after rejected writes: %v", err)
	}
	if title != "fixture title" {
		t.Fatalf("title after rejected writes = %q, want %q", title, "fixture title")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read database file after open: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("immutable open modified the database file")
	}
}
