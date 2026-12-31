package discovery

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"pigeon/internal/protocol"
)

const (
	maxAgyTitleRunes = 48
)

// --- Antigravity summaries discovery --------------------------------------

type agyDiscoveredSession struct {
	ref protocol.WorkspaceSessionRef
	mod time.Time
}

func (s *Scanner) discoverAgy(ctx context.Context, match workspaceMatcher) []protocol.WorkspaceSessionRef {
	type agyDatabase struct {
		path    string
		fromCLI bool
	}
	candidates := []agyDatabase{
		{path: s.defaultPath(s.options.AgySQLitePath, ".gemini", "antigravity", "conversation_summaries.db")},
		{path: s.defaultPath(s.options.AgyCLISQLitePath, ".gemini", "antigravity-cli", "conversation_summaries.db"), fromCLI: true},
	}
	seenPaths := make(map[string]struct{}, len(candidates))
	merged := make(map[string]agyDiscoveredSession)
	for _, candidate := range candidates {
		if ctx.Err() != nil {
			break
		}
		path := strings.TrimSpace(candidate.path)
		if path == "" {
			continue
		}
		path = filepath.Clean(path)
		if _, duplicate := seenPaths[path]; duplicate {
			continue
		}
		seenPaths[path] = struct{}{}
		for _, item := range scanAgySummariesDatabase(ctx, path, match, candidate.fromCLI) {
			existing, ok := merged[item.ref.SessionID]
			if !ok || preferAgyDiscoveredSession(item, existing) {
				merged[item.ref.SessionID] = item
			}
		}
	}
	items := make([]agyDiscoveredSession, 0, len(merged))
	for _, item := range merged {
		items = append(items, item)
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

func preferAgyDiscoveredSession(candidate, existing agyDiscoveredSession) bool {
	if candidate.ref.Resumable != existing.ref.Resumable {
		return candidate.ref.Resumable
	}
	if !candidate.mod.Equal(existing.mod) {
		return candidate.mod.After(existing.mod)
	}
	return false
}

func scanAgySummariesDatabase(ctx context.Context, path string, match workspaceMatcher, fromCLI bool) []agyDiscoveredSession {
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return nil
	}
	db, err := openImmutableSQLite(path)
	if err != nil {
		return nil
	}
	defer db.Close()
	cols, err := tableColumns(ctx, db, "conversation_summaries")
	if err != nil || len(cols) == 0 {
		return nil
	}
	query := `SELECT ` + strings.Join([]string{
		selectColumn(cols, "conversation_id", "''"),
		selectColumn(cols, "title", "''"),
		selectColumn(cols, "preview", "''"),
		selectColumn(cols, "last_modified_time", "NULL"),
		selectColumn(cols, "workspace_uris", "''"),
		selectColumn(cols, "project_id", "''"),
		selectColumn(cols, "app_data_dir", "''"),
		selectColumn(cols, "source", "''"),
		selectColumn(cols, "parent_conversation_id", "''"),
	}, ", ") + ` FROM conversation_summaries`
	if cols["last_modified_time"] {
		query += ` ORDER BY last_modified_time DESC`
	}
	query += fmt.Sprintf(" LIMIT %d", maxSQLiteRows)
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil
	}
	defer rows.Close()
	items := make([]agyDiscoveredSession, 0)
	hint := match.hint("agy")
	for rows.Next() {
		if ctx.Err() != nil {
			break
		}
		var id, title, preview, workspaceURIs, projectID, appDataDir, source, parentID sql.NullString
		var rawTime any
		if err := rows.Scan(&id, &title, &preview, &rawTime, &workspaceURIs, &projectID, &appDataDir, &source, &parentID); err != nil {
			continue
		}
		// Antigravity stores ephemeral subagent conversations (image generation,
		// delegated tasks) in the same table. Only top-level conversations belong
		// in the workspace session list.
		if strings.TrimSpace(parentID.String) != "" {
			continue
		}
		matched := false
		for _, candidate := range parseWorkspaceURIs(workspaceURIs.String) {
			if match.matchesPath(candidate) {
				matched = true
				break
			}
		}
		if !matched && hint != "" && strings.TrimSpace(projectID.String) == hint {
			matched = true
		}
		if !matched {
			continue
		}
		sessionID, ok := validSessionID(id.String)
		if !ok {
			continue
		}
		mod := parseSQLiteTime(rawTime)
		resumable, origin := agySessionOriginForDatabase(appDataDir.String, source.String, fromCLI)
		sessionTitle := safeTitleLimited(title.String, "", maxAgyTitleRunes)
		if sessionTitle == "" {
			sessionTitle = safeTitleLimited(
				stripLeadingTitleNoise(preview.String), "Antigravity 会话", maxAgyTitleRunes,
			)
		}
		items = append(items, agyDiscoveredSession{
			ref: protocol.WorkspaceSessionRef{
				Provider: "agy", SessionID: sessionID, ShortRef: shortSessionRef(sessionID),
				Title: sessionTitle, UpdatedAt: formatTimestamp(mod),
				Source: "agy immutable sqlite", Resumable: resumable, Origin: origin,
			},
			mod: mod,
		})
	}
	return items
}

func agySessionOriginForDatabase(appDataDir, source string, fromCLI bool) (resumable bool, origin string) {
	if fromCLI {
		dir := strings.ToLower(strings.TrimSpace(appDataDir))
		if dir == "" || dir == "antigravity-cli" {
			return true, "cli"
		}
	}
	return agySessionOrigin(appDataDir, source)
}

func agySessionOrigin(appDataDir, source string) (resumable bool, origin string) {
	if strings.EqualFold(strings.TrimSpace(appDataDir), "antigravity-cli") ||
		strings.Contains(strings.ToUpper(source), "CLI") {
		return true, "cli"
	}
	return false, "desktop"
}
