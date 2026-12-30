// Package store owns Pigeon's local SQLite schema, migrations, and short
// transaction DAO. Domain decisions live in internal/core.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const (
	// BusyTimeoutMS is the bounded wait for a competing SQLite writer.
	BusyTimeoutMS = 5000
	// DriverName is the pure-Go modernc SQLite driver.
	DriverName = "sqlite"
)

var ErrNotFound = errors.New("store: not found")

// Store wraps one SQLite database. MaxOpenConns is intentionally one: all
// short write transactions are serialized in-process, while SQLite WAL and
// busy_timeout still protect against another process inspecting the file.
type Store struct {
	db   *sql.DB
	path string
}

func wrapNotFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// Open creates/opens the SQLite file with per-connection WAL settings from the
// DSN, then runs the forward-only schema migration.
func Open(ctx context.Context, path string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("store: empty database path")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("store: resolve database path: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o700); err != nil {
		return nil, fmt.Errorf("store: create database directory: %w", err)
	}
	if st, err := os.Lstat(abs); err == nil {
		if !st.Mode().IsRegular() {
			return nil, errors.New("store: database path is not a regular file")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("store: inspect database path: %w", err)
	}
	f, err := os.OpenFile(abs, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("store: create database file: %w", err)
	}
	_ = f.Close()
	if err := os.Chmod(abs, 0o600); err != nil {
		return nil, fmt.Errorf("store: set database permissions: %w", err)
	}

	u := url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}
	q := u.Query()
	q.Add("_txlock", "immediate")
	q.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", BusyTimeoutMS))
	q.Add("_pragma", "foreign_keys(ON)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "synchronous(FULL)")
	u.RawQuery = q.Encode()

	db, err := sql.Open(DriverName, u.String())
	if err != nil {
		return nil, fmt.Errorf("store: open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	s := &Store{db: db, path: abs}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: ping sqlite: %w", err)
	}
	if err := s.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := s.verifyPragmas(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) migrate(ctx context.Context) error {
	var version int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("store: read schema version: %w", err)
	}
	if version > currentSchemaVersion {
		return fmt.Errorf("store: database schema version %d is newer than supported version %d", version, currentSchemaVersion)
	}
	if version == currentSchemaVersion {
		// Make the singleton row self-healing without changing the schema.
		_, err := s.db.ExecContext(ctx,
			`INSERT OR IGNORE INTO control_state(singleton, stream_id, epoch, stopped, rev)
			 VALUES (1, 'hub_' || lower(hex(randomblob(16))), 1, 0, 1)`)
		if err != nil {
			return fmt.Errorf("store: ensure control state: %w", err)
		}
		return nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin migration: %w", err)
	}
	defer tx.Rollback()
	if version < 1 {
		for _, stmt := range splitStatements(schemaV1) {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("store: apply schema v1: %w", err)
			}
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO control_state(singleton, stream_id, epoch, stopped, rev)
			 VALUES (1, 'hub_' || lower(hex(randomblob(16))), 1, 0, 1)`); err != nil {
			return fmt.Errorf("store: seed control state: %w", err)
		}
	}
	if version < 2 {
		for _, stmt := range splitStatements(schemaV2) {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("store: apply schema v2: %w", err)
			}
		}
	}
	if version < 3 {
		for _, stmt := range splitStatements(schemaV3) {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("store: apply schema v3: %w", err)
			}
		}
	}
	if version < 4 {
		for _, stmt := range splitStatements(schemaV4) {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("store: apply schema v4: %w", err)
			}
		}
	}
	if version < 5 {
		if err := applySchemaV5(ctx, tx); err != nil {
			return fmt.Errorf("store: apply schema v5: %w", err)
		}
	}
	if version < 6 {
		if err := applySchemaV6(ctx, tx); err != nil {
			return fmt.Errorf("store: apply schema v6: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, "PRAGMA user_version = "+strconv.Itoa(currentSchemaVersion)); err != nil {
		return fmt.Errorf("store: set schema version: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit migration: %w", err)
	}
	return nil
}

// applySchemaV5 adds only missing columns. Real v4 databases lack all three;
// if a database was created by a newer schema and then had its user_version
// reset by a migration fixture, the already-present columns are skipped so
// the forward-only migration stays replay-safe.
func applySchemaV5(ctx context.Context, tx *sql.Tx) error {
	columns := []string{"default_model", "default_reasoning_effort", "default_permission"}
	statements := splitStatements(schemaV5)
	if len(statements) != len(columns) {
		return fmt.Errorf("schema v5 has %d statements, want %d", len(statements), len(columns))
	}
	for i, stmt := range statements {
		exists, err := sqliteTableHasColumn(ctx, tx, "role_profiles", columns[i])
		if err != nil {
			return err
		}
		if exists {
			continue
		}
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

// applySchemaV6 adds only the missing session-mode column. Replaying the
// forward-only migration against a database that already has the column is a
// no-op.
func applySchemaV6(ctx context.Context, tx *sql.Tx) error {
	exists, err := sqliteTableHasColumn(ctx, tx, "role_profiles", "default_session_mode")
	if err != nil {
		return err
	}
	if exists {
		return nil
	}
	statements := splitStatements(schemaV6)
	if len(statements) != 1 {
		return fmt.Errorf("schema v6 has %d statements, want 1", len(statements))
	}
	_, err = tx.ExecContext(ctx, statements[0])
	return err
}

func sqliteTableHasColumn(ctx context.Context, tx *sql.Tx, table, column string) (bool, error) {
	rows, err := tx.QueryContext(ctx, "PRAGMA table_info("+table+")")
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, columnType string
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

func splitStatements(script string) []string {
	parts := strings.Split(script, ";")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func (s *Store) verifyPragmas(ctx context.Context) error {
	var journal string
	if err := s.db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journal); err != nil {
		return fmt.Errorf("store: verify journal_mode: %w", err)
	}
	if !strings.EqualFold(journal, "wal") {
		return fmt.Errorf("store: journal_mode is %q, want wal", journal)
	}
	var fk int
	if err := s.db.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil {
		return fmt.Errorf("store: verify foreign_keys: %w", err)
	}
	if fk != 1 {
		return fmt.Errorf("store: foreign_keys is %d, want 1", fk)
	}
	var syncMode int
	if err := s.db.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&syncMode); err != nil {
		return fmt.Errorf("store: verify synchronous: %w", err)
	}
	if syncMode != 2 {
		return fmt.Errorf("store: synchronous is %d, want 2 (FULL)", syncMode)
	}
	var busy int
	if err := s.db.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&busy); err != nil {
		return fmt.Errorf("store: verify busy_timeout: %w", err)
	}
	if busy != BusyTimeoutMS {
		return fmt.Errorf("store: busy_timeout is %d, want %d", busy, BusyTimeoutMS)
	}
	return nil
}

func (s *Store) Path() string { return s.path }

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// DBVersion reports the embedded SQLite version compiled into modernc.org/sqlite.
func (s *Store) DBVersion(ctx context.Context) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, "SELECT sqlite_version()").Scan(&v)
	return v, err
}

// Write runs fn in one short, immediate SQLite transaction. Any error rolls
// back every change; callers must not perform file I/O or waits in fn.
func (s *Store) Write(ctx context.Context, fn func(q *Queries) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin write: %w", err)
	}
	defer tx.Rollback()
	if err := fn(&Queries{tx: tx}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit: %w", err)
	}
	return nil
}

// Read runs fn in a read transaction (one connection, short-lived snapshot).
func (s *Store) Read(ctx context.Context, fn func(q *Queries) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin read: %w", err)
	}
	defer tx.Rollback()
	if err := fn(&Queries{tx: tx}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit read: %w", err)
	}
	return nil
}

// RecoveryReport describes one startup recovery scan.
type RecoveryReport struct {
	ExpiredGates  int
	ExpiredLeases int
}

// Recover performs the SQLite half of the startup crash scan: unanswered gates
// past their expiry and active leases past their expiry are closed durably and
// recorded as events. Orphan temp-object cleanup is done by internal/core.
func (s *Store) Recover(ctx context.Context, nowMS int64) (RecoveryReport, error) {
	rep := RecoveryReport{}
	err := s.Write(ctx, func(q *Queries) error {
		gates, err := q.ListExpiredPendingGates(ctx, nowMS)
		if err != nil {
			return err
		}
		for _, g := range gates {
			g.State = "expired"
			g.Rev++
			g.UpdatedAt = nowMS
			if err := q.SaveGate(ctx, g); err != nil {
				return err
			}
			if err := q.AppendEvent(ctx, &Event{
				MissionID: g.MissionID, Kind: "gate.expired", EntityRef: g.ID,
				EntityRev: g.Rev, ProjectionJSON: fmt.Sprintf(`{"state":"expired","rev":%d}`, g.Rev), At: nowMS,
			}); err != nil {
				return err
			}
			rep.ExpiredGates++
		}
		leases, err := q.ListExpiredActiveLeases(ctx, nowMS)
		if err != nil {
			return err
		}
		for _, l := range leases {
			l.State = "expired"
			l.Rev++
			if err := q.SaveLease(ctx, l); err != nil {
				return err
			}
			if err := q.AppendEvent(ctx, &Event{
				Kind: "lease.expired", EntityRef: l.WorkspaceKey, EntityRev: l.Rev,
				ProjectionJSON: fmt.Sprintf(`{"state":"expired","fence":%d}`, l.Fence), At: nowMS,
			}); err != nil {
				return err
			}
			rep.ExpiredLeases++
		}
		return nil
	})
	return rep, err
}

// WallClock returns UTC Unix milliseconds for DAO callers.
func WallClock() int64 { return time.Now().UTC().UnixMilli() }
