package store

import (
	"context"
	"path/filepath"
	"testing"
)

// TestSchemaV2MigratesForwardFromV1 proves the Wave 2 pairings table is an
// additive user_version bump: a populated v1 database reopens, keeps its
// data, and gains pairings without editing the historical schemaV1 DDL.
func TestSchemaV2MigratesForwardFromV1(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "pigeond.db")
	st, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	m := Mission{ID: "mis_migration_test", Title: "migration", WorkspaceKey: "repo:migrate", TemplateRef: "core/0.1", State: "active", Rev: 1, CreatedAt: 1, UpdatedAt: 1}
	if err := st.Write(ctx, func(q *Queries) error { return q.InsertMission(ctx, m) }); err != nil {
		t.Fatal(err)
	}
	// Simulate a real Wave 1 database: v2 table absent, user_version = 1.
	if _, err := st.db.ExecContext(ctx, "DROP TABLE pairings"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.ExecContext(ctx, "PRAGMA user_version = 1"); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	st2, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("reopen v1 database: %v", err)
	}
	defer st2.Close()
	var version int
	if err := st2.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version != currentSchemaVersion {
		t.Fatalf("user_version = %d err=%v, want %d", version, err, currentSchemaVersion)
	}
	if err := st2.Read(ctx, func(q *Queries) error {
		got, err := q.GetMission(ctx, m.ID)
		if err != nil {
			return err
		}
		if got.Title != m.Title {
			t.Fatalf("mission changed across migration: %+v", got)
		}
		return nil
	}); err != nil {
		t.Fatalf("read mission after migration: %v", err)
	}
	if err := st2.Write(ctx, func(q *Queries) error {
		if err := q.InsertPairing(ctx, "hash", 100, "", "", 1); err != nil {
			return err
		}
		if _, _, ok, err := q.ConsumePairing(ctx, "hash", 1); err != nil || !ok {
			t.Fatalf("pairings table unusable after migration: ok=%v err=%v", ok, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
