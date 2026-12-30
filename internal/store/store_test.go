package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(context.Background(), filepath.Join(t.TempDir(), "pigeon.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestOpenRequiresWALForeignKeysFullAndBoundedBusy(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	var journal string
	var fk, syncMode, busy int
	if err := st.db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journal); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&syncMode); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&busy); err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(journal, "wal") || fk != 1 || syncMode != 2 || busy != BusyTimeoutMS {
		t.Fatalf("pragmas = journal:%q fk:%d sync:%d busy:%d; want wal/1/2/%d", journal, fk, syncMode, busy, BusyTimeoutMS)
	}
	rows, err := st.db.QueryContext(ctx, "PRAGMA compile_options")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	foundThreadsafe := false
	for rows.Next() {
		var opt string
		if err := rows.Scan(&opt); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(opt, "THREADSAFE") {
			foundThreadsafe = true
		}
	}
	if !foundThreadsafe {
		t.Fatal("SQLite compile options not readable")
	}
}

func TestEmbeddedSQLiteVersionAndSchemaTables(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	v, err := st.DBVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("embedded SQLite version: %s", v)
	parts := strings.Split(v, ".")
	if len(parts) < 3 {
		t.Fatalf("sqlite_version = %q", v)
	}
	major, _ := strconv.Atoi(parts[0])
	minor, _ := strconv.Atoi(parts[1])
	patch, _ := strconv.Atoi(parts[2])
	if major < 3 || (major == 3 && (minor < 51 || (minor == 51 && patch < 3))) {
		t.Fatalf("embedded SQLite %s lacks the baseline's 3.51.3+ WAL-reset fix floor", v)
	}

	wantTables := []string{
		"missions", "ledger_entries", "runs", "sessions", "messages", "artifacts",
		"gates", "operations", "events", "control_state", "leases", "devices",
	}
	rows, err := st.db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		got[n] = true
	}
	for _, n := range wantTables {
		if !got[n] {
			t.Errorf("missing core table %q", n)
		}
	}

	// The schema must carry the required unique/partial-unique indexes.
	rows2, err := st.db.QueryContext(ctx, `SELECT name, sql FROM sqlite_master WHERE type='index' AND name LIKE 'ux_%'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows2.Close()
	idx := map[string]string{}
	for rows2.Next() {
		var name, ddl sql.NullString
		if err := rows2.Scan(&name, &ddl); err != nil {
			t.Fatal(err)
		}
		idx[name.String] = ddl.String
	}
	for _, name := range []string{"ux_sessions_active_slot", "ux_gates_open_intent", "ux_gates_consumed_op"} {
		ddl, ok := idx[name]
		if !ok {
			t.Errorf("missing unique index %q", name)
		} else if !strings.Contains(strings.ToUpper(ddl), "WHERE") {
			t.Errorf("index %q is not partial: %s", name, ddl)
		}
	}
	// The table-level UNIQUE(principal_id,msg_id) idempotency key is required.
	var uniqueOps int
	if err := st.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pragma_index_list('operations') WHERE "unique"=1`).Scan(&uniqueOps); err != nil || uniqueOps == 0 {
		t.Fatalf("operations lacks a unique idempotency index: count=%d err=%v", uniqueOps, err)
	}
}

func TestSchemaMigrationIsIdempotentAcrossReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pigeon.db")
	ctx := context.Background()
	st, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	var before ControlState
	if err := st.Write(ctx, func(q *Queries) error {
		var e error
		before, e = q.GetControl(ctx)
		return e
	}); err != nil {
		t.Fatal(err)
	}
	if before.Epoch != 1 || before.Stopped || before.StreamID == "" {
		t.Fatalf("unexpected initial control: %+v", before)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st2, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("second Open: %v", err)
	}
	defer st2.Close()
	var v int
	if err := st2.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil || v != currentSchemaVersion {
		t.Fatalf("user_version = %d, err=%v", v, err)
	}
	var after ControlState
	if err := st2.Read(ctx, func(q *Queries) error {
		var e error
		after, e = q.GetControl(ctx)
		return e
	}); err != nil || after != before {
		t.Fatalf("control changed across reopen: %+v -> %+v err=%v", before, after, err)
	}
}

func TestPartialUniqueIndexesAndForeignKeys(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	now := WallClock()
	err := st.Write(ctx, func(q *Queries) error {
		if err := q.InsertMission(ctx, Mission{
			ID: "mis_1", Title: "t", WorkspaceKey: "w", TemplateRef: "core/0.1", State: "active",
			Rev: 1, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return err
		}
		// First active session is fine; a second active generation in the same
		// slot must violate the partial unique index.
		s1 := Session{ID: "ses_1", MissionID: "mis_1", Slot: "executor", Generation: 1, Active: true, ActorID: "a", BindingRef: "b", State: "active", Rev: 1, UpdatedAt: now}
		if err := q.InsertSession(ctx, s1); err != nil {
			return err
		}
		s2 := Session{ID: "ses_2", MissionID: "mis_1", Slot: "executor", Generation: 2, Active: true, ActorID: "a", BindingRef: "b", State: "active", Rev: 1, UpdatedAt: now}
		if err := q.InsertSession(ctx, s2); err == nil {
			t.Fatal("second active session in same slot should have failed partial unique constraint")
		}
		s1.Active = false
		s1.Rev++
		if err := q.SaveSession(ctx, s1); err != nil {
			return err
		}
		return q.InsertSession(ctx, s2)
	})
	if err != nil {
		t.Fatalf("session partial unique setup: %v", err)
	}

	err = st.Write(ctx, func(q *Queries) error {
		if _, err := q.GetMission(ctx, "missing"); !errors.Is(err, ErrNotFound) {
			return err
		}
		// A operation inserted with a missing-mission foreign key should fail.
		_, e := q.tx.ExecContext(ctx, `INSERT INTO sessions(id,mission_id,slot,generation,active,actor_id,binding_ref,state,updated_at) VALUES('bad','missing','s',1,1,'a','b','active',1)`)
		if e == nil {
			t.Fatal("foreign key check did not reject orphan session")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSchemaV4WorkspaceBindingsMigrationAndCRUD(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pigeon.db")
	ctx := context.Background()
	st, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	now := WallClock()
	if err := st.Write(ctx, func(q *Queries) error {
		return q.InsertMission(ctx, Mission{
			ID: "mis_v4", Title: "migration fixture", WorkspaceKey: "repo:v4",
			TemplateRef: "core/0.1", State: "active", Rev: 1, CreatedAt: now, UpdatedAt: now,
		})
	}); err != nil {
		t.Fatal(err)
	}
	// Simulate an existing v3 database with live data, then reopen to apply the
	// additive v4 migration exactly once.
	if _, err := st.db.ExecContext(ctx, `DROP TABLE workspace_bindings`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.ExecContext(ctx, `PRAGMA user_version = 3`); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st2, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("reopen for v4 migration: %v", err)
	}
	defer st2.Close()
	var version int
	if err := st2.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil || version != currentSchemaVersion {
		t.Fatalf("user_version = %d err=%v, want %d", version, err, currentSchemaVersion)
	}
	var ddl string
	if err := st2.db.QueryRowContext(ctx,
		`SELECT sql FROM sqlite_master WHERE type='table' AND name='workspace_bindings'`).Scan(&ddl); err != nil {
		t.Fatal(err)
	}
	for _, needle := range []string{
		"workspace_key", "primary_path", "extra_paths_json", "provider_hints_json",
		"default_permission", "CHECK (default_permission IN ('readonly', 'workspace'))",
	} {
		if !strings.Contains(ddl, needle) {
			t.Errorf("workspace_bindings DDL missing %q: %s", needle, ddl)
		}
	}
	if err := st2.Read(ctx, func(q *Queries) error {
		mission, err := q.GetMission(ctx, "mis_v4")
		if err != nil || mission.Title != "migration fixture" {
			t.Fatalf("existing mission changed across migration: %+v err=%v", mission, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	row := WorkspaceBinding{
		WorkspaceKey: "repo:v4", PrimaryPath: filepath.Join(t.TempDir(), "workspace-fixture"),
		ExtraPathsJSON: `["placeholder"]`, ProviderHintsJSON: `{"hint":"value"}`,
		DefaultPermission: "readonly", Rev: 1, CreatedAt: now, UpdatedAt: now,
	}
	if err := st2.Write(ctx, func(q *Queries) error {
		if err := q.InsertWorkspaceBinding(ctx, row); err != nil {
			return err
		}
		got, err := q.GetWorkspaceBinding(ctx, row.WorkspaceKey)
		if err != nil || got.PrimaryPath != row.PrimaryPath || got.ExtraPathsJSON != row.ExtraPathsJSON ||
			got.ProviderHintsJSON != row.ProviderHintsJSON || got.Rev != 1 {
			t.Fatalf("get workspace binding = %+v err=%v", got, err)
		}
		alias, err := q.GetWorkspace(ctx, row.WorkspaceKey)
		if err != nil || alias != got {
			t.Fatalf("workspace alias = %+v err=%v", alias, err)
		}
		list, err := q.ListWorkspaceBindings(ctx)
		if err != nil || len(list) != 1 {
			t.Fatalf("list workspace bindings = %+v err=%v", list, err)
		}
		row.DefaultPermission = "workspace"
		row.Rev = 2
		row.UpdatedAt = now + 1
		if err := q.SaveWorkspaceBinding(ctx, row); err != nil {
			return err
		}
		updated, err := q.GetWorkspaceBinding(ctx, row.WorkspaceKey)
		if err != nil || updated.Rev != 2 || updated.DefaultPermission != "workspace" {
			t.Fatalf("updated workspace binding = %+v err=%v", updated, err)
		}
		bad := row
		bad.WorkspaceKey = "repo:bad-permission"
		bad.DefaultPermission = "elevated_once"
		if err := q.InsertWorkspaceBinding(ctx, bad); err == nil {
			t.Fatal("workspace_bindings accepted an invalid default_permission")
		}
		if err := q.DeleteWorkspaceBinding(ctx, row.WorkspaceKey); err != nil {
			return err
		}
		if _, err := q.GetWorkspaceBinding(ctx, row.WorkspaceKey); !errors.Is(err, ErrNotFound) {
			t.Fatalf("deleted workspace lookup err=%v, want ErrNotFound", err)
		}
		if err := q.DeleteWorkspaceBinding(ctx, row.WorkspaceKey); !errors.Is(err, ErrNotFound) {
			t.Fatalf("second delete err=%v, want ErrNotFound", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSchemaV5RoleDefaultsMigrationPreservesV4Data(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pigeon.db")
	ctx := context.Background()
	st, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	now := WallClock()
	if err := st.Write(ctx, func(q *Queries) error {
		return q.InsertRole(ctx, RoleProfile{
			Slot: "alpha", DisplayName: "审计员", Description: "检查质量",
			ColorToken: "pink", ProviderKind: "provider-a",
			DefaultModel: "legacy-model", DefaultReasoningEffort: "high",
			DefaultPermission: "workspace", SortOrder: 2, Enabled: true,
			Rev: 3, CreatedAt: now, UpdatedAt: now,
		})
	}); err != nil {
		t.Fatal(err)
	}
	// Rebuild role_profiles with the historical v3/v4 column set while
	// preserving the live row, then reopen to apply the additive v5 migration.
	for _, stmt := range []string{
		`DROP INDEX IF EXISTS ix_role_profiles_order`,
		`ALTER TABLE role_profiles RENAME TO role_profiles_v5_backup`,
		`CREATE TABLE role_profiles (
			slot TEXT PRIMARY KEY,
			display_name TEXT NOT NULL CHECK (length(display_name) > 0),
			description TEXT NOT NULL DEFAULT '',
			color_token TEXT NOT NULL DEFAULT 'blue',
			provider_kind TEXT NOT NULL DEFAULT '',
			sort_order INTEGER NOT NULL DEFAULT 0,
			enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
			rev INTEGER NOT NULL DEFAULT 1 CHECK (rev >= 1),
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`INSERT INTO role_profiles(slot, display_name, description, color_token, provider_kind,
			sort_order, enabled, rev, created_at, updated_at)
		 SELECT slot, display_name, description, color_token, provider_kind,
			sort_order, enabled, rev, created_at, updated_at FROM role_profiles_v5_backup`,
		`DROP TABLE role_profiles_v5_backup`,
		`CREATE INDEX ix_role_profiles_order ON role_profiles(sort_order, slot)`,
		`PRAGMA user_version = 4`,
	} {
		if _, err := st.db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("prepare v4 fixture: %v", err)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	st2, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("reopen for v5 migration: %v", err)
	}
	defer st2.Close()
	var version int
	if err := st2.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil || version != currentSchemaVersion {
		t.Fatalf("user_version = %d err=%v, want %d", version, err, currentSchemaVersion)
	}
	for _, column := range []string{"default_model", "default_reasoning_effort", "default_permission"} {
		rows, err := st2.db.QueryContext(ctx, `PRAGMA table_info(role_profiles)`)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for rows.Next() {
			var cid, notNull, primaryKey int
			var name, columnType string
			var defaultValue sql.NullString
			if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			if name == column {
				found = true
			}
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		if !found {
			t.Fatalf("role_profiles missing migrated column %q", column)
		}
	}
	if err := st2.Write(ctx, func(q *Queries) error {
		got, err := q.GetRole(ctx, "alpha")
		if err != nil {
			return err
		}
		if got.DisplayName != "审计员" || got.Description != "检查质量" ||
			got.ProviderKind != "provider-a" || got.Rev != 3 ||
			got.DefaultModel != "" || got.DefaultReasoningEffort != "" || got.DefaultPermission != "" {
			t.Fatalf("v4 role row changed unexpectedly across v5 migration: %+v", got)
		}
		got.DefaultModel = "new-model"
		got.DefaultReasoningEffort = "high"
		got.DefaultPermission = "workspace"
		got.Rev = 4
		got.UpdatedAt = now + 1
		if err := q.UpdateRole(ctx, got); err != nil {
			return err
		}
		updated, err := q.GetRole(ctx, "alpha")
		if err != nil {
			return err
		}
		if updated.DefaultModel != "new-model" || updated.DefaultReasoningEffort != "high" ||
			updated.DefaultPermission != "workspace" || updated.Rev != 4 {
			t.Fatalf("default execution columns did not round-trip: %+v", updated)
		}
		listed, err := q.ListRoles(ctx)
		if err != nil {
			return err
		}
		if len(listed) != 1 || listed[0] != updated {
			t.Fatalf("ListRoles = %+v, want %+v", listed, updated)
		}
		bad := updated
		bad.DefaultPermission = "admin"
		if err := q.UpdateRole(ctx, bad); err == nil {
			t.Fatal("role_profiles accepted an invalid default_permission")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSchemaV6RoleSessionModeMigrationReplayAndConstraints(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pigeon.db")
	ctx := context.Background()
	st, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	now := WallClock()
	if err := st.Write(ctx, func(q *Queries) error {
		return q.InsertRole(ctx, RoleProfile{
			Slot: "alpha", DisplayName: "审计员", Description: "检查质量",
			ColorToken: "pink", ProviderKind: "provider-a",
			DefaultModel: "legacy-model", DefaultReasoningEffort: "high",
			DefaultPermission: "workspace", DefaultSessionMode: "resume",
			SortOrder: 2, Enabled: true, Rev: 3, CreatedAt: now, UpdatedAt: now,
		})
	}); err != nil {
		t.Fatal(err)
	}
	// Rebuild role_profiles with the historical v5 column set (no
	// default_session_mode) while preserving the live row, then reopen as
	// user_version 5 to apply the additive v6 migration.
	for _, stmt := range []string{
		`DROP INDEX IF EXISTS ix_role_profiles_order`,
		`ALTER TABLE role_profiles RENAME TO role_profiles_v6_backup`,
		`CREATE TABLE role_profiles (
			slot TEXT PRIMARY KEY,
			display_name TEXT NOT NULL CHECK (length(display_name) > 0),
			description TEXT NOT NULL DEFAULT '',
			color_token TEXT NOT NULL DEFAULT 'blue',
			provider_kind TEXT NOT NULL DEFAULT '',
			default_model TEXT NOT NULL DEFAULT '',
			default_reasoning_effort TEXT NOT NULL DEFAULT '',
			default_permission TEXT NOT NULL DEFAULT ''
				CHECK (default_permission IN ('', 'readonly', 'workspace', 'elevated_once')),
			sort_order INTEGER NOT NULL DEFAULT 0,
			enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
			rev INTEGER NOT NULL DEFAULT 1 CHECK (rev >= 1),
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`INSERT INTO role_profiles(slot, display_name, description, color_token, provider_kind,
			default_model, default_reasoning_effort, default_permission,
			sort_order, enabled, rev, created_at, updated_at)
		 SELECT slot, display_name, description, color_token, provider_kind,
			default_model, default_reasoning_effort, default_permission,
			sort_order, enabled, rev, created_at, updated_at FROM role_profiles_v6_backup`,
		`DROP TABLE role_profiles_v6_backup`,
		`CREATE INDEX ix_role_profiles_order ON role_profiles(sort_order, slot)`,
		`PRAGMA user_version = 5`,
	} {
		if _, err := st.db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("prepare v5 fixture: %v", err)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	st2, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("reopen for v6 migration: %v", err)
	}
	var version int
	if err := st2.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil || version != 6 {
		t.Fatalf("user_version = %d err=%v, want 6", version, err)
	}
	rows, err := st2.db.QueryContext(ctx, `PRAGMA table_info(role_profiles)`)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, columnType string
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		if name == "default_session_mode" {
			found = true
		}
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Fatal("role_profiles missing migrated column default_session_mode")
	}
	if err := st2.Write(ctx, func(q *Queries) error {
		got, err := q.GetRole(ctx, "alpha")
		if err != nil {
			return err
		}
		if got.DefaultSessionMode != "" || got.DefaultModel != "legacy-model" ||
			got.DefaultPermission != "workspace" || got.Rev != 3 {
			t.Fatalf("v5 role row changed unexpectedly across v6 migration: %+v", got)
		}
		got.DefaultSessionMode = "resume"
		got.Rev = 4
		got.UpdatedAt = now + 1
		if err := q.UpdateRole(ctx, got); err != nil {
			return err
		}
		updated, err := q.GetRole(ctx, "alpha")
		if err != nil {
			return err
		}
		if updated.DefaultSessionMode != "resume" || updated.Rev != 4 {
			t.Fatalf("default_session_mode did not round-trip: %+v", updated)
		}
		updated.DefaultSessionMode = "new"
		if err := q.UpdateRole(ctx, updated); err != nil {
			return err
		}
		updated, err = q.GetRole(ctx, "alpha")
		if err != nil {
			return err
		}
		if updated.DefaultSessionMode != "new" {
			t.Fatalf("default_session_mode new did not round-trip: %+v", updated)
		}
		updated.DefaultSessionMode = ""
		if err := q.UpdateRole(ctx, updated); err != nil {
			return err
		}
		cleared, err := q.GetRole(ctx, "alpha")
		if err != nil {
			return err
		}
		if cleared.DefaultSessionMode != "" {
			t.Fatalf("default_session_mode clear did not round-trip: %+v", cleared)
		}
		bad := cleared
		bad.DefaultSessionMode = "always"
		if err := q.UpdateRole(ctx, bad); err == nil {
			t.Fatal("role_profiles accepted an invalid default_session_mode")
		}
		badInsert := bad
		badInsert.Slot = "beta"
		if err := q.InsertRole(ctx, badInsert); err == nil {
			t.Fatal("role_profiles insert accepted an invalid default_session_mode")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Replaying the v6 migration against a database that already has the
	// column must be a no-op rather than a duplicate-column error.
	if _, err := st2.db.ExecContext(ctx, `PRAGMA user_version = 5`); err != nil {
		t.Fatalf("reset user_version for replay: %v", err)
	}
	if err := st2.Close(); err != nil {
		t.Fatal(err)
	}
	st3, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("reopen for v6 replay: %v", err)
	}
	defer st3.Close()
	if err := st3.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil || version != 6 {
		t.Fatalf("replayed user_version = %d err=%v, want 6", version, err)
	}
	if err := st3.Write(ctx, func(q *Queries) error {
		got, err := q.GetRole(ctx, "alpha")
		if err != nil {
			return err
		}
		if got.DefaultSessionMode != "" || got.Rev != 4 {
			t.Fatalf("replayed v6 row = %+v", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
