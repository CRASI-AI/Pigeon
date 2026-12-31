// Package rosqlite is the single read-only SQLite opener shared by Pigeon's
// observer and discovery code. It deliberately exposes exactly one symbol:
// callers cannot request a writable connection, supply their own DSN, or pick
// another driver. The DSN pins both read-only mode and SQLite's immutable flag
// so observing an external store never mutates it.
package rosqlite

import (
	"database/sql"
	"net/url"
	"path/filepath"

	_ "modernc.org/sqlite"
)

// OpenImmutable opens path as an immutable, read-only SQLite database.
func OpenImmutable(path string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	dsn := (&url.URL{
		Scheme: "file", Path: filepath.ToSlash(abs), RawQuery: "mode=ro&immutable=1",
	}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	return db, nil
}
