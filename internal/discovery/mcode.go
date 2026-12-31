package discovery

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"pigeon/internal/protocol"
)

// --- MiniMax runtime-state discovery --------------------------------------

func (s *Scanner) discoverMCode(ctx context.Context, match workspaceMatcher) []protocol.WorkspaceSessionRef {
	path := s.defaultPath(s.options.MCodeSQLitePath, ".minimax", "v2", "sqlite", "runtime-state.sqlite")
	if path == "" {
		return nil
	}
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return nil
	}
	db, err := openImmutableSQLite(path)
	if err != nil {
		return nil
	}
	defer db.Close()
	cols, err := tableColumns(ctx, db, "local_runtime_sessions")
	if err != nil || len(cols) == 0 {
		return nil
	}
	query := `SELECT ` + strings.Join([]string{
		selectColumn(cols, "session_id", "''"),
		selectColumn(cols, "title", "''"),
		selectColumn(cols, "workspace_dir", "''"),
		selectColumn(cols, "project_workspace_dir", "''"),
		selectColumn(cols, "updated_at_ms", "0"),
		selectColumn(cols, "created_at_ms", "0"),
		selectColumn(cols, "archived", "0"),
		selectColumn(cols, "project_id", "''"),
	}, ", ") + ` FROM local_runtime_sessions`
	if cols["archived"] {
		query += ` WHERE COALESCE(archived,0)=0`
	}
	if cols["updated_at_ms"] {
		query += ` ORDER BY updated_at_ms DESC`
	}
	query += fmt.Sprintf(" LIMIT %d", maxSQLiteRows)
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil
	}
	defer rows.Close()
	type item struct {
		ref protocol.WorkspaceSessionRef
		mod time.Time
	}
	items := make([]item, 0)
	hint := match.hint("mcode")
	for rows.Next() {
		if ctx.Err() != nil {
			break
		}
		var sessionID, title, workspaceDir, projectWorkspaceDir, projectID sql.NullString
		var updatedMS, createdMS, archived sql.NullInt64
		if err := rows.Scan(&sessionID, &title, &workspaceDir, &projectWorkspaceDir, &updatedMS, &createdMS, &archived, &projectID); err != nil {
			continue
		}
		if archived.Valid && archived.Int64 != 0 {
			continue
		}
		matched := match.matchesPath(workspaceDir.String) || match.matchesPath(projectWorkspaceDir.String)
		if !matched && hint != "" && strings.TrimSpace(projectID.String) == hint {
			matched = true
		}
		if !matched {
			continue
		}
		id, ok := validSessionID(sessionID.String)
		if !ok {
			continue
		}
		modMS := updatedMS.Int64
		if modMS == 0 {
			modMS = createdMS.Int64
		}
		mod := epochTime(modMS)
		items = append(items, item{
			ref: protocol.WorkspaceSessionRef{
				Provider: "mcode", SessionID: id, ShortRef: shortSessionRef(id),
				Title: safeTitle(title.String, "MiniMax 会话"), UpdatedAt: formatTimestamp(mod),
				Source: "mcode immutable sqlite", Resumable: true, Origin: "cli",
			},
			mod: mod,
		})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].mod.Equal(items[j].mod) {
			return items[i].ref.SessionID > items[j].ref.SessionID
		}
		return items[i].mod.After(items[j].mod)
	})
	out := make([]protocol.WorkspaceSessionRef, 0, maxPerProvider)
	for _, item := range items {
		if len(out) >= maxPerProvider {
			break
		}
		out = append(out, item.ref)
	}
	return out
}
