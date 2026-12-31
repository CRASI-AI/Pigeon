package discovery

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const (
	maxSQLiteRows        = 5000
	readOnlySQLiteSuffix = "mode=ro&immutable=1"
	sqliteDriverName     = "sqlite"
)

// --- Immutable SQLite helpers ---------------------------------------------

func openImmutableSQLite(path string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	dsn := (&url.URL{
		Scheme:   "file",
		Path:     filepath.ToSlash(abs),
		RawQuery: readOnlySQLiteSuffix,
	}).String()
	db, err := sql.Open(sqliteDriverName, dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	return db, nil
}

func tableColumns(ctx context.Context, db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.QueryContext(ctx, "PRAGMA table_info("+table+")")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := make(map[string]bool)
	for rows.Next() {
		var cid, notNull, pk int
		var name, typ string
		var dflt any
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
			return nil, err
		}
		cols[strings.ToLower(name)] = true
	}
	return cols, rows.Err()
}

func selectColumn(cols map[string]bool, name, fallback string) string {
	if cols[name] {
		return name
	}
	return fallback + " AS " + name
}

func parseEpochMilliseconds(raw any) int64 {
	switch v := raw.(type) {
	case int64:
		return v
	case int32:
		return int64(v)
	case float64:
		return int64(v)
	case string:
		var n int64
		if _, err := fmt.Sscan(strings.TrimSpace(v), &n); err == nil {
			return n
		}
	case []byte:
		var n int64
		if _, err := fmt.Sscan(strings.TrimSpace(string(v)), &n); err == nil {
			return n
		}
	}
	return 0
}

func parseSQLiteTime(raw any) time.Time {
	switch v := raw.(type) {
	case time.Time:
		return v
	case int64:
		return epochTime(v)
	case float64:
		return epochTime(int64(v))
	case []byte:
		return parseSQLiteTime(string(v))
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return time.Time{}
		}
		for _, layout := range []string{
			time.RFC3339Nano, "2006-01-02 15:04:05.999999999-07:00",
			"2006-01-02 15:04:05.999999999Z07:00",
			"2006-01-02 15:04:05.999999999", "2006-01-02T15:04:05.999999999",
			"2006-01-02 15:04:05", "2006-01-02",
		} {
			if t, err := time.Parse(layout, s); err == nil {
				return t
			}
		}
		var n int64
		if _, err := fmt.Sscan(s, &n); err == nil {
			return epochTime(n)
		}
	}
	return time.Time{}
}

func epochTime(v int64) time.Time {
	switch {
	case v <= 0:
		return time.Time{}
	case v >= 1e15:
		return time.Unix(0, v).UTC()
	case v >= 1e12:
		return time.UnixMilli(v).UTC()
	default:
		return time.Unix(v, 0).UTC()
	}
}

func fileURIToPath(raw string) (string, bool) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", false
	}
	if strings.HasPrefix(strings.ToLower(value), "file:") {
		u, err := url.Parse(value)
		if err == nil && strings.EqualFold(u.Scheme, "file") {
			path := u.Path
			if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
				path = "//" + u.Host + path
			}
			if path == "" {
				path = u.Opaque
			}
			if decoded, err := url.PathUnescape(path); err == nil {
				path = decoded
			}
			path = strings.TrimPrefix(path, "localhost")
			if path != "" {
				return path, true
			}
		}
	}
	if filepath.IsAbs(value) {
		return value, true
	}
	return "", false
}

func parseWorkspaceURIs(raw string) []string {
	value := strings.TrimSpace(raw)
	if value == "" {
		return nil
	}
	var items []any
	if err := json.Unmarshal([]byte(value), &items); err != nil {
		var single string
		if json.Unmarshal([]byte(value), &single) == nil {
			items = []any{single}
		} else {
			return nil
		}
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		switch item := item.(type) {
		case string:
			if path, ok := fileURIToPath(item); ok {
				out = append(out, path)
			}
		case map[string]any:
			for _, key := range []string{"uri", "url", "path"} {
				if candidate, ok := item[key].(string); ok {
					if path, ok := fileURIToPath(candidate); ok {
						out = append(out, path)
					}
					break
				}
			}
		}
	}
	return out
}
