// Package discovery performs read-only, bounded local session discovery for
// bound workspaces. It never writes Harness configuration, never opens an
// external SQLite database writable, and never returns transcript content or
// host paths in protocol responses.
package discovery

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	_ "modernc.org/sqlite"

	"pigeon/internal/engine"
	"pigeon/internal/protocol"
)

const (
	discoveryTimeout    = 5 * time.Second
	maxPerProvider      = 10
	maxTitleRunes       = 80
	maxAgyTitleRunes    = 48
	maxSessionIDLen     = 256
	maxFirstLine        = 1 << 20
	maxSQLiteRows       = 5000
	maxCodexTitleLines  = 40
	maxCodexTitleBytes  = 256 << 10
	maxCodexIndexBytes  = 4 << 20
	maxDSHTitleLines    = 30
	maxDSHTitleBytes    = 32 << 10
	maxProjectJSONBytes = 4 << 20

	readOnlySQLiteSuffix = "mode=ro&immutable=1"
	sqliteDriverName     = "sqlite"
)

// Options overrides the default local Harness session locations. Tests supply
// private temporary directories so no real local path enters a fixture.
type Options struct {
	CodexSessionsDir string
	CodexStatePath   string
	DSHSessionsDir   string
	MCodeSQLitePath  string
	AgySQLitePath    string
	AgyCLISQLitePath string
	AgyProjectsDir   string
	HomeDir          string
	Now              func() time.Time
}

// Scanner is safe for concurrent Discover calls; it holds only immutable
// configuration and never caches mutable session content.
type Scanner struct {
	options Options
	now     func() time.Time
}

func NewScanner(opts Options) *Scanner {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &Scanner{options: opts, now: now}
}

func (s *Scanner) homeDir() string {
	if value := strings.TrimSpace(s.options.HomeDir); value != "" {
		return filepath.Clean(value)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Clean(home)
}

// isTCCProtectedPath reports whether raw is lexically inside one of macOS's
// TCC-protected user folders (Documents, Desktop, Downloads). It deliberately
// performs no filesystem calls so callers can prune these paths before any
// os.Stat, os.ReadDir or filepath.EvalSymlinks can trigger a privacy prompt.
func (s *Scanner) isTCCProtectedPath(raw string) bool {
	value := strings.TrimSpace(raw)
	if value == "" || !filepath.IsAbs(value) {
		return false
	}
	home := s.homeDir()
	if home == "" {
		return false
	}
	clean := filepath.Clean(value)
	if !pathIsWithin(home, clean) {
		return false
	}
	rel, err := filepath.Rel(home, clean)
	if err != nil || rel == "." || rel == ".." || filepath.IsAbs(rel) ||
		strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	first := strings.Split(rel, string(filepath.Separator))[0]
	switch strings.ToLower(first) {
	case "documents", "desktop", "downloads":
		return true
	default:
		return false
	}
}

func (s *Scanner) defaultPath(override string, parts ...string) string {
	return orDefault(override, func() string {
		home := s.homeDir()
		if home == "" {
			return ""
		}
		return filepath.Join(append([]string{home}, parts...)...)
	})
}

func orDefault(value string, fallback func() string) string {
	if strings.TrimSpace(value) != "" {
		return value
	}
	return fallback()
}

// Discover scans the four supported local session stores in parallel. Missing
// directories, damaged lines and unreadable SQLite files degrade to an empty
// contribution from that provider; the remaining providers still return data.
func (s *Scanner) Discover(ctx context.Context, binding protocol.WorkspaceBinding) (protocol.WorkspaceSessionList, error) {
	out := protocol.WorkspaceSessionList{
		V: protocol.Version, WorkspaceKey: binding.WorkspaceKey,
		GeneratedAt: s.now().UTC().Format(time.RFC3339),
		Sessions:    make([]protocol.WorkspaceSessionRef, 0),
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if !protocol.ValidWorkspaceKey(binding.WorkspaceKey) {
		return out, protocol.E(protocol.CodeInvalidArgument, "workspace_key is invalid")
	}
	if strings.TrimSpace(binding.PrimaryPath) == "" || !filepath.IsAbs(binding.PrimaryPath) {
		return out, protocol.E(protocol.CodeInvalidArgument, "workspace primary_path must be absolute")
	}
	scanCtx, cancel := context.WithTimeout(ctx, discoveryTimeout)
	defer cancel()
	match := newWorkspaceMatcher(binding)

	type providerResult struct {
		refs []protocol.WorkspaceSessionRef
	}
	providers := []func(context.Context, workspaceMatcher) []protocol.WorkspaceSessionRef{
		s.discoverCodex,
		func(c context.Context, m workspaceMatcher) []protocol.WorkspaceSessionRef {
			return s.discoverDSH(c, m, binding)
		},
		s.discoverMCode,
		s.discoverAgy,
	}
	results := make(chan providerResult, len(providers))
	var wg sync.WaitGroup
	for _, provider := range providers {
		fn := provider
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- providerResult{refs: fn(scanCtx, match)}
		}()
	}
	finished := make(chan struct{})
	go func() {
		wg.Wait()
		close(finished)
	}()
	select {
	case <-finished:
	case <-scanCtx.Done():
	}
	for collected := 0; collected < len(providers); {
		select {
		case result := <-results:
			out.Sessions = append(out.Sessions, result.refs...)
			collected++
		default:
			// The total discovery deadline elapsed. Return the partial list
			// now; buffered provider goroutines finish independently.
			collected = len(providers)
		}
	}
	sort.SliceStable(out.Sessions, func(i, j int) bool {
		left, right := parseTimestamp(out.Sessions[i].UpdatedAt), parseTimestamp(out.Sessions[j].UpdatedAt)
		if !left.Equal(right) {
			return left.After(right)
		}
		if out.Sessions[i].Provider != out.Sessions[j].Provider {
			return out.Sessions[i].Provider < out.Sessions[j].Provider
		}
		return out.Sessions[i].SessionID < out.Sessions[j].SessionID
	})
	return out, nil
}

// --- Existing project/workspace discovery ---------------------------------

const (
	projectNameRankBase    = 0
	projectNameRankMCode   = 1
	projectNameRankAgy     = 2
	projectNameRankCodex   = 3
	agyDefaultProjectID    = "default-cli-project"
	maxDiscoveredKeyLength = 64
)

type projectHit struct {
	path       string
	name       string
	nameRank   int
	providers  []string
	sessions   int
	lastActive time.Time
	hints      map[string]string
}

type agyProjectRecord struct {
	name  string
	paths []string
}

// tccPolicy skips default discovery of TCC-protected home folders while
// keeping paths the user explicitly saved in workspace bindings discoverable.
// explicitRoots is normalized lexically only, before any filesystem access.
type tccPolicy struct {
	scanner       *Scanner
	explicitRoots map[string]struct{}
}

func newTCCPolicy(s *Scanner, bindings []protocol.WorkspaceBinding) *tccPolicy {
	roots := make(map[string]struct{})
	for _, binding := range bindings {
		rawPaths := make([]string, 0, 1+len(binding.ExtraPaths))
		rawPaths = append(rawPaths, binding.PrimaryPath)
		rawPaths = append(rawPaths, binding.ExtraPaths...)
		for _, raw := range rawPaths {
			value := strings.TrimSpace(raw)
			if value == "" {
				continue
			}
			roots[filepath.Clean(value)] = struct{}{}
		}
	}
	return &tccPolicy{scanner: s, explicitRoots: roots}
}

func (p *tccPolicy) isExplicitlyBound(raw string) bool {
	value := strings.TrimSpace(raw)
	if value == "" {
		return false
	}
	clean := filepath.Clean(value)
	if _, ok := p.explicitRoots[clean]; ok {
		return true
	}
	for root := range p.explicitRoots {
		if pathIsWithin(root, clean) {
			return true
		}
	}
	return false
}

// skipPath prunes a candidate project path inside a protected folder unless
// the user explicitly bound that path (or one of its parents).
func (p *tccPolicy) skipPath(raw string) bool {
	return p.scanner.isTCCProtectedPath(raw) && !p.isExplicitlyBound(raw)
}

// skipTraversal also allows descending through a protected folder when an
// explicit binding lives below it, so DSH bucket resolution can still reach
// the bound workspace without reading unrelated protected directories.
func (p *tccPolicy) skipTraversal(raw string) bool {
	if !p.scanner.isTCCProtectedPath(raw) || p.isExplicitlyBound(raw) {
		return false
	}
	clean := filepath.Clean(strings.TrimSpace(raw))
	for root := range p.explicitRoots {
		if pathIsWithin(clean, root) {
			return false
		}
	}
	return true
}

// DiscoverProjects scans the four local Harness stores read-only and returns
// one merged, canonicalized project per existing directory. Missing stores
// degrade to an empty contribution from that provider.
func (s *Scanner) DiscoverProjects(ctx context.Context, bindings []protocol.WorkspaceBinding) ([]protocol.DiscoveredProject, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	scanCtx, cancel := context.WithTimeout(ctx, discoveryTimeout)
	defer cancel()

	policy := newTCCPolicy(s, bindings)
	hits := make([]projectHit, 0, 32)
	agyHits, agyProjects := s.collectAgyProjects(scanCtx, policy)
	hits = append(hits, agyHits...)
	hits = append(hits, s.collectAgySummaries(scanCtx, agyProjects, policy)...)
	hits = append(hits, s.collectCodexProjects(scanCtx, policy)...)
	hits = append(hits, s.collectDSHProjects(scanCtx, policy)...)
	hits = append(hits, s.collectMCodeProjects(scanCtx, policy)...)
	return s.mergeDiscoveredProjects(hits, bindings, policy), nil
}

func (s *Scanner) collectAgyProjects(ctx context.Context, policy *tccPolicy) ([]projectHit, map[string]agyProjectRecord) {
	root := s.defaultPath(s.options.AgyProjectsDir, ".gemini", "config", "projects")
	records := make(map[string]agyProjectRecord)
	if root == "" {
		return nil, records
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, records
	}
	type resource struct {
		FolderURI string `json:"folderUri"`
		GitFolder *struct {
			FolderURI string `json:"folderUri"`
		} `json:"gitFolder"`
	}
	type projectFile struct {
		ID               string `json:"id"`
		Name             string `json:"name"`
		ProjectResources struct {
			Resources []resource `json:"resources"`
		} `json:"projectResources"`
	}
	hits := make([]projectHit, 0, len(entries))
	for _, entry := range entries {
		if ctx.Err() != nil {
			break
		}
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".json") {
			continue
		}
		file, err := os.Open(filepath.Join(root, entry.Name()))
		if err != nil {
			continue
		}
		info, statErr := file.Stat()
		if statErr != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxProjectJSONBytes {
			_ = file.Close()
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(file, maxProjectJSONBytes))
		_ = file.Close()
		if readErr != nil {
			continue
		}
		var parsed projectFile
		if json.Unmarshal(body, &parsed) != nil {
			continue
		}
		id := strings.TrimSpace(parsed.ID)
		name := strings.TrimSpace(parsed.Name)
		paths := make([]string, 0, len(parsed.ProjectResources.Resources))
		seenPaths := make(map[string]struct{})
		for _, item := range parsed.ProjectResources.Resources {
			raw := strings.TrimSpace(item.FolderURI)
			if raw == "" && item.GitFolder != nil {
				raw = strings.TrimSpace(item.GitFolder.FolderURI)
			}
			rawPath, ok := fileURIToPath(raw)
			if !ok {
				continue
			}
			if policy.skipPath(rawPath) {
				continue
			}
			path := canonicalPath(rawPath)
			if path == "" || policy.skipPath(path) {
				continue
			}
			if _, seen := seenPaths[path]; seen {
				continue
			}
			seenPaths[path] = struct{}{}
			paths = append(paths, path)
			hints := map[string]string{}
			if id != "" && id != agyDefaultProjectID {
				hints["agy"] = id
			}
			hits = append(hits, projectHit{
				path: path, name: name, nameRank: projectNameRankAgy,
				providers: []string{"agy"}, hints: hints,
			})
		}
		if id != "" && (name != "" || len(paths) > 0) {
			records[id] = agyProjectRecord{name: name, paths: paths}
		}
	}
	return hits, records
}

func (s *Scanner) collectAgySummaries(ctx context.Context, projects map[string]agyProjectRecord, policy *tccPolicy) []projectHit {
	paths := []string{
		s.defaultPath(s.options.AgySQLitePath, ".gemini", "antigravity", "conversation_summaries.db"),
		s.defaultPath(s.options.AgyCLISQLitePath, ".gemini", "antigravity-cli", "conversation_summaries.db"),
	}
	seen := make(map[string]struct{}, len(paths))
	hits := make([]projectHit, 0)
	for _, path := range paths {
		if path == "" || ctx.Err() != nil {
			continue
		}
		if _, duplicate := seen[path]; duplicate {
			continue
		}
		seen[path] = struct{}{}
		hits = append(hits, s.scanAgySummaries(ctx, path, projects, policy)...)
	}
	return hits
}

func (s *Scanner) scanAgySummaries(ctx context.Context, path string, projects map[string]agyProjectRecord, policy *tccPolicy) []projectHit {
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
		selectColumn(cols, "workspace_uris", "''"),
		selectColumn(cols, "project_id", "''"),
		selectColumn(cols, "last_modified_time", "NULL"),
	}, ", ") + ` FROM conversation_summaries`
	if cols["parent_conversation_id"] {
		query += ` WHERE COALESCE(parent_conversation_id,'')=''`
	}
	if cols["last_modified_time"] {
		query += ` ORDER BY last_modified_time DESC`
	}
	query += fmt.Sprintf(" LIMIT %d", maxSQLiteRows)
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil
	}
	defer rows.Close()
	hits := make([]projectHit, 0)
	for rows.Next() {
		if ctx.Err() != nil {
			break
		}
		var workspaceURIs, projectID sql.NullString
		var rawTime any
		if err := rows.Scan(&workspaceURIs, &projectID, &rawTime); err != nil {
			continue
		}
		id := strings.TrimSpace(projectID.String)
		candidates := parseWorkspaceURIs(workspaceURIs.String)
		if len(candidates) == 0 && id != "" {
			if record, ok := projects[id]; ok && len(record.paths) > 0 {
				candidates = []string{record.paths[0]}
			}
		}
		if len(candidates) == 0 {
			continue
		}
		mod := parseSQLiteTime(rawTime)
		record, hasRecord := projects[id]
		name := ""
		if hasRecord && id != agyDefaultProjectID {
			name = strings.TrimSpace(record.name)
		}
		hints := map[string]string{}
		if id != "" && id != agyDefaultProjectID {
			hints["agy"] = id
		}
		for _, candidate := range candidates {
			if policy.skipPath(candidate) {
				continue
			}
			hits = append(hits, projectHit{
				path: candidate, name: name, nameRank: projectNameRankAgy,
				providers: []string{"agy"}, sessions: 1, lastActive: mod, hints: hints,
			})
		}
	}
	return hits
}

type codexProjectAccumulator struct {
	path       string
	name       string
	sessions   int
	lastActive time.Time
}

func (s *Scanner) collectCodexProjects(ctx context.Context, policy *tccPolicy) []projectHit {
	path := s.defaultPath(s.options.CodexStatePath, ".codex", "state_5.sqlite")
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

	byPath := make(map[string]*codexProjectAccumulator)
	touch := func(raw string) *codexProjectAccumulator {
		if policy.skipPath(raw) {
			return nil
		}
		canonical := canonicalPath(raw)
		if canonical == "" || policy.skipPath(canonical) {
			return nil
		}
		item := byPath[canonical]
		if item == nil {
			item = &codexProjectAccumulator{path: canonical}
			byPath[canonical] = item
		}
		return item
	}

	projectCols, _ := tableColumns(ctx, db, "projects")
	rootCols, _ := tableColumns(ctx, db, "project_roots")
	if len(projectCols) > 0 && len(rootCols) > 0 &&
		projectCols["id"] && projectCols["name"] && rootCols["project_id"] && rootCols["path"] {
		updatedExpr := "0"
		if projectCols["updated_at_ms"] {
			updatedExpr = "p.updated_at_ms"
		} else if projectCols["updated_at"] {
			updatedExpr = "p.updated_at"
		}
		query := fmt.Sprintf(
			`SELECT p.name, r.path, %s FROM projects p JOIN project_roots r ON r.project_id = p.id ORDER BY p.updated_at_ms DESC LIMIT %d`,
			updatedExpr, maxSQLiteRows,
		)
		if !projectCols["updated_at_ms"] {
			query = fmt.Sprintf(
				`SELECT p.name, r.path, %s FROM projects p JOIN project_roots r ON r.project_id = p.id LIMIT %d`,
				updatedExpr, maxSQLiteRows,
			)
		}
		if rows, err := db.QueryContext(ctx, query); err == nil {
			for rows.Next() {
				if ctx.Err() != nil {
					break
				}
				var name, root sql.NullString
				var rawUpdated any
				if err := rows.Scan(&name, &root, &rawUpdated); err != nil {
					continue
				}
				item := touch(root.String)
				if item == nil {
					continue
				}
				if cleaned := strings.TrimSpace(name.String); cleaned != "" {
					item.name = cleaned
				}
				if updated := parseSQLiteTime(rawUpdated); updated.After(item.lastActive) {
					item.lastActive = updated
				}
			}
			_ = rows.Close()
		}
	}

	threadCols, _ := tableColumns(ctx, db, "threads")
	if len(threadCols) > 0 && threadCols["cwd"] {
		updatedExpr := "0"
		if threadCols["updated_at"] {
			updatedExpr = "MAX(updated_at)"
		} else if threadCols["updated_at_ms"] {
			updatedExpr = "MAX(updated_at_ms)"
		}
		query := fmt.Sprintf(
			`SELECT cwd, COUNT(*), %s FROM threads WHERE TRIM(COALESCE(cwd,'')) <> '' GROUP BY cwd LIMIT %d`,
			updatedExpr, maxSQLiteRows,
		)
		if rows, err := db.QueryContext(ctx, query); err == nil {
			for rows.Next() {
				if ctx.Err() != nil {
					break
				}
				var cwd sql.NullString
				var count sql.NullInt64
				var rawUpdated any
				if err := rows.Scan(&cwd, &count, &rawUpdated); err != nil {
					continue
				}
				item := touch(cwd.String)
				if item == nil {
					continue
				}
				if count.Valid {
					item.sessions += int(count.Int64)
				}
				if updated := parseSQLiteTime(rawUpdated); updated.After(item.lastActive) {
					item.lastActive = updated
				}
			}
			_ = rows.Close()
		}
	}

	hits := make([]projectHit, 0, len(byPath))
	for _, item := range byPath {
		hits = append(hits, projectHit{
			path: item.path, name: item.name, nameRank: projectNameRankCodex,
			providers: []string{"codex"}, sessions: item.sessions, lastActive: item.lastActive,
		})
	}
	return hits
}

func (s *Scanner) collectDSHProjects(ctx context.Context, policy *tccPolicy) []projectHit {
	root := s.defaultPath(s.options.DSHSessionsDir, ".dsh", "sessions")
	if root == "" {
		return nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	hits := make([]projectHit, 0, len(entries))
	for _, bucket := range entries {
		if ctx.Err() != nil {
			break
		}
		if !bucket.IsDir() {
			continue
		}
		path, ok := decodeDSHBucketPath(bucket.Name(), policy.skipTraversal)
		if !ok || policy.skipPath(path) {
			continue
		}
		info, err := os.Stat(path)
		if err != nil || !info.IsDir() {
			continue
		}
		bucketPath := filepath.Join(root, bucket.Name())
		sessionDirs, err := os.ReadDir(bucketPath)
		if err != nil {
			continue
		}
		count := 0
		var latest time.Time
		for _, sessionDir := range sessionDirs {
			if !sessionDir.IsDir() {
				continue
			}
			sessionFile := filepath.Join(bucketPath, sessionDir.Name(), "session.v4.jsonl.zstd")
			stat, err := os.Stat(sessionFile)
			if err != nil || !stat.Mode().IsRegular() || stat.Size() == 0 {
				continue
			}
			count++
			if stat.ModTime().After(latest) {
				latest = stat.ModTime()
			}
		}
		hits = append(hits, projectHit{
			path: path, name: filepath.Base(path), nameRank: projectNameRankBase,
			providers: []string{"dsh"}, sessions: count, lastActive: latest,
		})
	}
	return hits
}

func decodeDSHBucketPath(bucketName string, skip func(string) bool) (string, bool) {
	encoded := strings.TrimSpace(bucketName)
	switch {
	case strings.HasPrefix(encoded, "--") && strings.HasSuffix(encoded, "--"):
		encoded = strings.TrimSuffix(strings.TrimPrefix(encoded, "--"), "--")
	case strings.HasPrefix(encoded, "-"):
		encoded = strings.TrimPrefix(encoded, "-")
	default:
		return "", false
	}
	if encoded == "" || strings.ContainsAny(encoded, `/\`) {
		return "", false
	}
	resolved, ok := resolveEncodedDSHPath("/", encoded, 0, skip)
	if !ok || resolved == "/" {
		return "", false
	}
	return resolved, true
}

func resolveEncodedDSHPath(dir, encoded string, depth int, skip func(string) bool) (string, bool) {
	if depth > 64 {
		return "", false
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", false
	}
	for _, entry := range entries {
		candidate := filepath.Join(dir, entry.Name())
		if skip != nil && skip(candidate) {
			continue
		}
		isDir := entry.IsDir()
		if !isDir && entry.Type()&os.ModeSymlink != 0 {
			if info, err := os.Stat(candidate); err == nil && info.IsDir() {
				isDir = true
			}
		}
		if !isDir {
			continue
		}
		candidateEncoded := encodeDSHPath(candidate)
		if candidateEncoded == encoded {
			return candidate, true
		}
		if strings.HasPrefix(encoded, candidateEncoded+"-") {
			if found, ok := resolveEncodedDSHPath(candidate, encoded, depth+1, skip); ok {
				return found, true
			}
		}
	}
	return "", false
}

func (s *Scanner) collectMCodeProjects(ctx context.Context, policy *tccPolicy) []projectHit {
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
	cols, err := tableColumns(ctx, db, "local_runtime_projects")
	if err != nil || len(cols) == 0 {
		return nil
	}
	query := `SELECT ` + strings.Join([]string{
		selectColumn(cols, "display_name", "''"),
		selectColumn(cols, "workspace_dir", "''"),
		selectColumn(cols, "session_count", "0"),
		selectColumn(cols, "latest_activity_at_ms", "0"),
	}, ", ") + ` FROM local_runtime_projects WHERE `
	where := []string{"1=1"}
	if cols["project_kind"] {
		where = append(where, "project_kind='workspace'")
	}
	if cols["hidden"] {
		where = append(where, "COALESCE(hidden,0)=0")
	}
	if cols["workspace_dir"] {
		where = append(where, "TRIM(COALESCE(workspace_dir,'')) <> ''")
	}
	query += strings.Join(where, " AND ") + fmt.Sprintf(" LIMIT %d", maxSQLiteRows)
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil
	}
	defer rows.Close()
	hits := make([]projectHit, 0)
	for rows.Next() {
		if ctx.Err() != nil {
			break
		}
		var displayName, workspaceDir sql.NullString
		var sessionCount, latestMS sql.NullInt64
		if err := rows.Scan(&displayName, &workspaceDir, &sessionCount, &latestMS); err != nil {
			continue
		}
		if policy.skipPath(workspaceDir.String) {
			continue
		}
		hits = append(hits, projectHit{
			path: workspaceDir.String, name: strings.TrimSpace(displayName.String),
			nameRank: projectNameRankMCode, providers: []string{"mcode"},
			sessions: int(sessionCount.Int64), lastActive: epochTime(latestMS.Int64),
		})
	}
	return hits
}

func (s *Scanner) mergeDiscoveredProjects(hits []projectHit, bindings []protocol.WorkspaceBinding, policy *tccPolicy) []protocol.DiscoveredProject {
	home := canonicalPath(s.homeDir())
	bound := make(map[string]string)
	for _, binding := range bindings {
		rawPaths := make([]string, 0, 1+len(binding.ExtraPaths))
		rawPaths = append(rawPaths, binding.PrimaryPath)
		rawPaths = append(rawPaths, binding.ExtraPaths...)
		for _, raw := range rawPaths {
			canonical := canonicalPath(raw)
			if canonical == "" || binding.WorkspaceKey == "" {
				continue
			}
			if existing, ok := bound[canonical]; !ok || binding.WorkspaceKey < existing {
				bound[canonical] = binding.WorkspaceKey
			}
		}
	}

	type accumulator struct {
		path       string
		name       string
		nameRank   int
		providers  map[string]struct{}
		sessions   int
		lastActive time.Time
		hints      map[string]string
	}
	byPath := make(map[string]*accumulator)
	for _, hit := range hits {
		if policy.skipPath(hit.path) {
			continue
		}
		canonical := canonicalPath(hit.path)
		if canonical == "" || policy.skipPath(canonical) {
			continue
		}
		info, err := os.Stat(canonical)
		if err != nil || !info.IsDir() {
			continue
		}
		if home != "" && canonical == home {
			continue
		}
		if s.isTemporaryPath(canonical, hit.path) {
			continue
		}
		item := byPath[canonical]
		if item == nil {
			item = &accumulator{
				path: canonical, name: filepath.Base(canonical),
				providers: make(map[string]struct{}), hints: make(map[string]string),
			}
			byPath[canonical] = item
		}
		if hit.name != "" && (hit.nameRank > item.nameRank ||
			(hit.nameRank == item.nameRank && hit.name < item.name)) {
			item.nameRank = hit.nameRank
			item.name = hit.name
		}
		for _, provider := range hit.providers {
			if provider != "" {
				item.providers[provider] = struct{}{}
			}
		}
		item.sessions += hit.sessions
		if hit.lastActive.After(item.lastActive) {
			item.lastActive = hit.lastActive
		}
		for key, value := range hit.hints {
			if strings.TrimSpace(value) == "" {
				continue
			}
			if item.hints[key] == "" {
				item.hints[key] = strings.TrimSpace(value)
			}
		}
	}

	out := make([]protocol.DiscoveredProject, 0, len(byPath))
	for _, item := range byPath {
		providers := make([]string, 0, len(item.providers))
		for provider := range item.providers {
			providers = append(providers, provider)
		}
		sort.Strings(providers)
		var hints map[string]string
		if len(item.hints) > 0 {
			hints = make(map[string]string, len(item.hints))
			for key, value := range item.hints {
				hints[key] = value
			}
		}
		project := protocol.DiscoveredProject{
			DisplayName:           item.name,
			SuggestedWorkspaceKey: suggestWorkspaceKey(item.name, item.path),
			PrimaryPath:           item.path,
			Providers:             providers,
			SessionCount:          item.sessions,
			LastActiveAt:          formatTimestamp(item.lastActive),
			ProviderHints:         hints,
		}
		if key, ok := bound[item.path]; ok {
			project.AlreadyBound = true
			project.BoundWorkspaceKey = key
		}
		out = append(out, project)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if len(out[i].Providers) != len(out[j].Providers) {
			return len(out[i].Providers) > len(out[j].Providers)
		}
		left, right := parseTimestamp(out[i].LastActiveAt), parseTimestamp(out[j].LastActiveAt)
		if !left.Equal(right) {
			return left.After(right)
		}
		if out[i].DisplayName != out[j].DisplayName {
			return out[i].DisplayName < out[j].DisplayName
		}
		return out[i].PrimaryPath < out[j].PrimaryPath
	})
	return out
}

func (s *Scanner) isTemporaryPath(candidates ...string) bool {
	home := canonicalPath(s.homeDir())
	prefixes := []string{"/tmp", "/private/tmp", "/var/folders", "/private/var/folders"}
	for _, raw := range candidates {
		value := canonicalPath(raw)
		if value == "" {
			value = filepath.Clean(raw)
		}
		if value == "" || value == "." {
			continue
		}
		if home != "" && pathIsWithin(home, value) {
			continue
		}
		for _, prefix := range prefixes {
			if value == prefix || strings.HasPrefix(value, prefix+string(filepath.Separator)) {
				return true
			}
		}
	}
	return false
}

func pathIsWithin(root, path string) bool {
	if root == "" || path == "" {
		return false
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func suggestWorkspaceKey(displayName, path string) string {
	for _, candidate := range []string{displayName, filepath.Base(path)} {
		if key := sanitizeWorkspaceKey(candidate); key != "" {
			return key
		}
	}
	sum := sha256.Sum256([]byte(filepath.Clean(path)))
	return "project-" + hex.EncodeToString(sum[:4])
}

func sanitizeWorkspaceKey(raw string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '.' || r == '_' || r == ':' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	value := b.String()
	for strings.Contains(value, "--") {
		value = strings.ReplaceAll(value, "--", "-")
	}
	value = strings.Trim(value, "-._:")
	if len(value) > maxDiscoveredKeyLength {
		value = strings.TrimRight(value[:maxDiscoveredKeyLength], "-._:")
	}
	for value != "" {
		first := value[0]
		if (first >= 'a' && first <= 'z') || (first >= 'A' && first <= 'Z') ||
			(first >= '0' && first <= '9') {
			break
		}
		value = value[1:]
	}
	return value
}

// --- Workspace matching ----------------------------------------------------

type workspaceMatcher struct {
	roots []string
	hints map[string]string
}

func newWorkspaceMatcher(binding protocol.WorkspaceBinding) workspaceMatcher {
	raw := make([]string, 0, 1+len(binding.ExtraPaths))
	raw = append(raw, binding.PrimaryPath)
	raw = append(raw, binding.ExtraPaths...)
	roots := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, candidate := range raw {
		canonical := canonicalPath(candidate)
		if canonical == "" {
			continue
		}
		if _, ok := seen[canonical]; ok {
			continue
		}
		seen[canonical] = struct{}{}
		roots = append(roots, canonical)
	}
	hints := make(map[string]string, len(binding.ProviderHints))
	keys := make([]string, 0, len(binding.ProviderHints))
	for k := range binding.ProviderHints {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := binding.ProviderHints[k]
		key := strings.ToLower(strings.TrimSpace(k))
		canonical := engine.Normalize(key)
		if canonical == "" {
			continue
		}
		value := strings.TrimSpace(v)
		existing, exists := hints[canonical]
		if key == canonical {
			// A canonical hint key always wins unless it is empty and an alias
			// already supplied a value.
			if existing == "" || value != "" {
				hints[canonical] = value
			}
			continue
		}
		// Alias keys collapse onto the canonical ID. Deterministic key order
		// makes conflicting aliases reproducible; a non-empty value wins over
		// an empty one.
		if !exists || (existing == "" && value != "") {
			hints[canonical] = value
		}
	}
	return workspaceMatcher{roots: roots, hints: hints}
}

func (m workspaceMatcher) hint(keys ...string) string {
	for _, key := range keys {
		if value := strings.TrimSpace(m.hints[engine.Normalize(key)]); value != "" {
			return value
		}
	}
	return ""
}

func canonicalPath(raw string) string {
	value := strings.TrimSpace(raw)
	if value == "" || !filepath.IsAbs(value) {
		return ""
	}
	clean := filepath.Clean(value)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && resolved != "" {
		clean = filepath.Clean(resolved)
	}
	return clean
}

func (m workspaceMatcher) matchesPath(raw string) bool {
	candidate := canonicalPath(raw)
	if candidate == "" {
		return false
	}
	for _, root := range m.roots {
		rel, err := filepath.Rel(root, candidate)
		if err != nil || filepath.IsAbs(rel) {
			continue
		}
		if rel == "." {
			return true
		}
		if rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// --- Shared redaction and formatting --------------------------------------

func validSessionID(raw string) (string, bool) {
	value := strings.TrimSpace(raw)
	if value == "" || len(value) > maxSessionIDLen {
		return "", false
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f || r == '/' || r == '\\' {
			return "", false
		}
	}
	if !utf8.ValidString(value) {
		return "", false
	}
	return value, true
}

func isUUID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for i, r := range value {
		switch i {
		case 8, 13, 18, 23:
			if r != '-' {
				return false
			}
		default:
			if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
				return false
			}
		}
	}
	return true
}

func shortSessionRef(sessionID string) string {
	value := strings.TrimSpace(sessionID)
	value = strings.TrimPrefix(value, "session-")
	parts := strings.Split(value, "-")
	for i := len(parts) - 5; i >= 0; i-- {
		candidate := strings.Join(parts[i:i+5], "-")
		if isUUID(candidate) {
			return strings.ToLower(candidate[:8])
		}
	}
	clean := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return r
		}
		return -1
	}, value)
	if clean == "" {
		return "session"
	}
	if len(clean) > 12 {
		clean = clean[len(clean)-12:]
	}
	return strings.ToLower(clean)
}

func safeTitle(raw, fallback string) string {
	return safeTitleLimited(raw, fallback, maxTitleRunes)
}

func safeTitleLimited(raw, fallback string, limit int) string {
	value := strings.TrimSpace(strings.Join(strings.Fields(raw), " "))
	if value == "" {
		return fallback
	}
	tokens := strings.Fields(value)
	kept := make([]string, 0, len(tokens))
	for _, token := range tokens {
		lower := strings.ToLower(token)
		if strings.ContainsAny(token, `/\`) || strings.HasPrefix(lower, "file:") ||
			strings.HasPrefix(lower, "~") || strings.Contains(lower, "://") ||
			strings.Contains(token, "@") {
			continue
		}
		kept = append(kept, token)
	}
	value = strings.TrimSpace(strings.Join(kept, " "))
	if value == "" {
		return fallback
	}
	if limit > 0 && utf8.RuneCountInString(value) > limit {
		runes := []rune(value)
		value = string(runes[:limit-1]) + "…"
	}
	return value
}

// stripLeadingTitleNoise removes the small set of machine prefixes that the
// local session stores prepend to a real user request before it is redacted.
func stripLeadingTitleNoise(raw string) string {
	value := strings.TrimSpace(raw)
	for {
		switch {
		case strings.HasPrefix(value, "<USER_REQUEST>"):
			value = strings.TrimSpace(strings.TrimPrefix(value, "<USER_REQUEST>"))
			value = strings.TrimSpace(strings.TrimSuffix(value, "</USER_REQUEST>"))
		case strings.HasPrefix(value, "# "):
			value = strings.TrimSpace(strings.TrimPrefix(value, "# "))
		case strings.HasPrefix(value, "/plan "):
			value = strings.TrimSpace(strings.TrimPrefix(value, "/plan "))
		default:
			return value
		}
	}
}

func formatTimestamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func parseTimestamp(raw string) time.Time {
	value := strings.TrimSpace(raw)
	if value == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return t
	}
	return time.Time{}
}

type candidateFile struct {
	path string
	mod  time.Time
	size int64
}

func walkCandidates(root string, match func(name string) bool) []candidateFile {
	if strings.TrimSpace(root) == "" {
		return nil
	}
	var out []candidateFile
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() || !match(d.Name()) {
			return nil
		}
		info, infoErr := d.Info()
		if infoErr != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return nil
		}
		out = append(out, candidateFile{path: path, mod: info.ModTime(), size: info.Size()})
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].mod.Equal(out[j].mod) {
			return out[i].path > out[j].path
		}
		return out[i].mod.After(out[j].mod)
	})
	return out
}

// --- Codex rollout discovery ----------------------------------------------

func (s *Scanner) discoverCodex(ctx context.Context, match workspaceMatcher) []protocol.WorkspaceSessionRef {
	root := s.defaultPath(s.options.CodexSessionsDir, ".codex", "sessions")
	if root == "" {
		return nil
	}
	candidates := walkCandidates(root, func(name string) bool {
		return strings.HasPrefix(name, "rollout-") && strings.HasSuffix(name, ".jsonl")
	})
	threadNames := readCodexSessionIndex(root)
	out := make([]protocol.WorkspaceSessionRef, 0, maxPerProvider)
	for _, candidate := range candidates {
		if ctx.Err() != nil {
			break
		}
		if len(out) >= maxPerProvider {
			break
		}
		cwd, id, ok := readCodexFirstLine(candidate.path)
		if !ok {
			continue
		}
		sessionID, valid := validSessionID(id)
		if !valid || !match.matchesPath(cwd) {
			continue
		}
		title := safeTitle(strings.TrimSpace(threadNames[sessionID]), "")
		if title == "" {
			title = safeTitle(readCodexTitle(candidate.path), "Codex 会话")
		}
		out = append(out, protocol.WorkspaceSessionRef{
			Provider: "codex", SessionID: sessionID, ShortRef: shortSessionRef(sessionID),
			Title: title, UpdatedAt: formatTimestamp(candidate.mod),
			Source: "codex rollout first line", Resumable: true, Origin: "cli",
		})
	}
	return out
}

func readCodexFirstLine(path string) (cwd, id string, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", false
	}
	defer f.Close()
	reader := bufio.NewReaderSize(io.LimitReader(f, maxFirstLine), 64*1024)
	line, err := reader.ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return "", "", false
	}
	var record map[string]json.RawMessage
	if json.Unmarshal(line, &record) != nil {
		return "", "", false
	}
	var payload map[string]json.RawMessage
	if raw, exists := record["payload"]; exists {
		if json.Unmarshal(raw, &payload) != nil {
			return "", "", false
		}
	}
	if payload == nil {
		payload = record
	}
	if raw, exists := payload["cwd"]; exists {
		_ = json.Unmarshal(raw, &cwd)
	}
	if raw, exists := payload["id"]; exists {
		_ = json.Unmarshal(raw, &id)
	}
	if strings.TrimSpace(id) == "" {
		if raw, exists := payload["session_id"]; exists {
			_ = json.Unmarshal(raw, &id)
		}
	}
	return strings.TrimSpace(cwd), strings.TrimSpace(id), strings.TrimSpace(cwd) != "" && strings.TrimSpace(id) != ""
}

// readCodexSessionIndex loads the user-visible thread names from the bounded
// JSONL index kept next to the Codex sessions directory. Missing, malformed
// or oversized indexes degrade to an empty map; only id and thread_name are
// decoded and no prompt or transcript content is read here.
func readCodexSessionIndex(sessionsRoot string) map[string]string {
	names := make(map[string]string)
	if strings.TrimSpace(sessionsRoot) == "" {
		return names
	}
	candidates := []string{
		filepath.Join(filepath.Dir(sessionsRoot), "session_index.jsonl"),
		filepath.Join(sessionsRoot, "session_index.jsonl"),
	}
	for _, path := range candidates {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			_ = f.Close()
			continue
		}
		reader := bufio.NewReaderSize(io.LimitReader(f, maxCodexIndexBytes), 64*1024)
		found := false
		for {
			line, readErr := reader.ReadBytes('\n')
			if len(line) > 0 {
				var record struct {
					ID         string `json:"id"`
					ThreadName string `json:"thread_name"`
				}
				if json.Unmarshal(line, &record) == nil {
					name := strings.TrimSpace(record.ThreadName)
					if id, ok := validSessionID(record.ID); ok && name != "" {
						names[id] = name
						found = true
					}
				}
			}
			if readErr != nil {
				break
			}
		}
		_ = f.Close()
		if found {
			break
		}
	}
	return names
}

// readCodexTitle scans only the first forty records after the session meta
// line, bounded to 256 KiB, and returns the first real user text. System
// injections (AGENTS instructions and environment tags) are skipped.
func readCodexTitle(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	reader := bufio.NewReaderSize(f, 64*1024)
	if _, err := reader.ReadBytes('\n'); err != nil {
		return ""
	}
	limited := bufio.NewReaderSize(
		io.LimitReader(reader, maxCodexTitleBytes), 64*1024,
	)
	for i := 0; i < maxCodexTitleLines; i++ {
		line, err := limited.ReadBytes('\n')
		if len(line) > 0 {
			if text := codexUserText(line); text != "" {
				return text
			}
		}
		if err != nil {
			break
		}
	}
	return ""
}

func codexUserText(line []byte) string {
	var record struct {
		Type    string `json:"type"`
		Payload struct {
			Type    string `json:"type"`
			Role    string `json:"role"`
			Message string `json:"message"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &record) != nil {
		return ""
	}
	switch {
	case record.Type == "event_msg" && record.Payload.Type == "user_message":
		return strings.TrimSpace(record.Payload.Message)
	case record.Type == "response_item" && record.Payload.Type == "message" &&
		record.Payload.Role == "user":
		parts := make([]string, 0, len(record.Payload.Content))
		for _, content := range record.Payload.Content {
			if text := strings.TrimSpace(content.Text); text != "" {
				parts = append(parts, text)
			}
		}
		text := strings.TrimSpace(strings.Join(parts, " "))
		if text == "" || strings.HasPrefix(text, "<") ||
			strings.HasPrefix(text, "# AGENTS") {
			return ""
		}
		return text
	}
	return ""
}

// --- DSH session directory discovery --------------------------------------

func encodeDSHPath(path string) string {
	value := filepath.ToSlash(filepath.Clean(path))
	value = strings.Trim(value, "/")
	var b strings.Builder
	for _, r := range value {
		switch {
		case r == '/':
			b.WriteByte('-')
		case r > 127:
			for _, unit := range utf16.Encode([]rune{r}) {
				fmt.Fprintf(&b, "~%04X~", unit)
			}
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func dshBucketNames(binding protocol.WorkspaceBinding) map[string]struct{} {
	names := make(map[string]struct{})
	rawInputs := make([]string, 0, 1+len(binding.ExtraPaths))
	rawInputs = append(rawInputs, binding.PrimaryPath)
	rawInputs = append(rawInputs, binding.ExtraPaths...)
	raws := make([]string, 0, 2*len(rawInputs))
	for _, raw := range rawInputs {
		if raw != "" {
			raws = append(raws, raw)
		}
	}
	for i := range raws {
		raws[i] = canonicalPath(raws[i])
	}
	raws = append(raws, binding.PrimaryPath)
	raws = append(raws, binding.ExtraPaths...)
	for _, raw := range raws {
		if raw == "" {
			continue
		}
		encoded := encodeDSHPath(raw)
		if encoded == "" {
			continue
		}
		names["--"+encoded+"--"] = struct{}{}
		names["-"+encoded] = struct{}{}
		slashEncoded := strings.ReplaceAll(filepath.ToSlash(filepath.Clean(raw)), "/", "-")
		names["--"+strings.TrimLeft(slashEncoded, "-")+"--"] = struct{}{}
	}
	return names
}

func (s *Scanner) discoverDSH(ctx context.Context, match workspaceMatcher, binding protocol.WorkspaceBinding) []protocol.WorkspaceSessionRef {
	root := s.defaultPath(s.options.DSHSessionsDir, ".dsh", "sessions")
	if root == "" {
		return nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	buckets := dshBucketNames(binding)
	out := make([]protocol.WorkspaceSessionRef, 0, maxPerProvider)
	type found struct {
		ref  protocol.WorkspaceSessionRef
		mod  time.Time
		path string
	}
	matches := make([]found, 0)
	for _, bucket := range entries {
		if ctx.Err() != nil {
			break
		}
		if !bucket.IsDir() {
			continue
		}
		if _, ok := buckets[bucket.Name()]; !ok {
			continue
		}
		bucketPath := filepath.Join(root, bucket.Name())
		sessionDirs, err := os.ReadDir(bucketPath)
		if err != nil {
			continue
		}
		for _, sessionDir := range sessionDirs {
			if !sessionDir.IsDir() {
				continue
			}
			sessionID, valid := validSessionID(sessionDir.Name())
			if !valid {
				continue
			}
			sessionFile := filepath.Join(bucketPath, sessionDir.Name(), "session.v4.jsonl.zstd")
			info, err := os.Stat(sessionFile)
			if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
				continue
			}
			matches = append(matches, found{
				ref: protocol.WorkspaceSessionRef{
					Provider: "dsh", SessionID: sessionID, ShortRef: shortSessionRef(sessionID),
					Title: "DSF 会话", UpdatedAt: formatTimestamp(info.ModTime()),
					Source: "dsh session.v4 directory", Resumable: true, Origin: "cli",
				},
				mod:  info.ModTime(),
				path: sessionFile,
			})
		}
	}
	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].mod.Equal(matches[j].mod) {
			return matches[i].ref.SessionID > matches[j].ref.SessionID
		}
		return matches[i].mod.After(matches[j].mod)
	})
	for _, item := range matches {
		if len(out) >= maxPerProvider {
			break
		}
		ref := item.ref
		ref.Title = readDSHTitle(ctx, item.path)
		out = append(out, ref)
	}
	_ = match
	return out
}

// lookPathZstd mirrors exec.LookPath without importing os/exec, which the
// immutable discovery leaf deliberately forbids. It only scans PATH for an
// executable regular file.
func lookPathZstd() (string, bool) {
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			dir = "."
		}
		candidate := filepath.Join(dir, "zstd")
		info, err := os.Stat(candidate)
		if err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
			continue
		}
		return candidate, true
	}
	return "", false
}

// readDSHTitle decompresses at most the first 32 KiB / 30 lines of one DSH
// session and reaps the zstd child immediately after the first user text is
// found. A missing zstd binary degrades to the static, redacted fallback.
func readDSHTitle(ctx context.Context, path string) string {
	zstdPath, ok := lookPathZstd()
	if !ok {
		return "DSF 会话"
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return "DSF 会话"
	}
	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		return "DSF 会话"
	}
	proc, err := os.StartProcess(zstdPath, []string{zstdPath, "-dc", path}, &os.ProcAttr{
		Files: []*os.File{nil, writeEnd, nil},
	})
	_ = writeEnd.Close()
	if err != nil {
		_ = readEnd.Close()
		return "DSF 会话"
	}
	contextDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = proc.Kill()
		case <-contextDone:
		}
	}()
	title := extractDSHTitle(io.LimitReader(readEnd, maxDSHTitleBytes))
	close(contextDone)
	if proc != nil {
		_ = proc.Kill()
	}
	_, _ = proc.Wait()
	_ = readEnd.Close()
	if title == "" {
		return "DSF 会话"
	}
	return safeTitle(title, "DSF 会话")
}

func extractDSHTitle(reader io.Reader) string {
	buffered := bufio.NewReaderSize(reader, 32*1024)
	for i := 0; i < maxDSHTitleLines; i++ {
		line, err := buffered.ReadBytes('\n')
		if len(line) > 0 {
			if text := dshUserText(line); text != "" {
				if cleaned := stripLeadingTitleNoise(text); cleaned != "" {
					return cleaned
				}
			}
		}
		if err != nil {
			break
		}
	}
	return ""
}

// dshUserText accepts only records whose source kind is a real user message.
// DSH also emits approval changes, skill catalogs and runtime context as
// user-role inbox inserts; those must never become a session title.
func dshUserText(line []byte) string {
	var record struct {
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(line, &record) != nil {
		return ""
	}
	switch record.Type {
	case "agent/inbox/spliced":
		var data struct {
			Inserted []struct {
				Role    string          `json:"role"`
				Source  json.RawMessage `json:"source"`
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"inserted"`
		}
		if json.Unmarshal(record.Data, &data) != nil {
			return ""
		}
		for _, item := range data.Inserted {
			if item.Role != "" && item.Role != "user" {
				continue
			}
			if !dshSourceIsUser(item.Source) {
				continue
			}
			if text := joinTextContent(item.Content); text != "" {
				return text
			}
		}
	case "user/message":
		var data struct {
			Role    string          `json:"role"`
			Source  json.RawMessage `json:"source"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			Text string `json:"text"`
		}
		if json.Unmarshal(record.Data, &data) != nil {
			return ""
		}
		if data.Role != "" && data.Role != "user" {
			return ""
		}
		if !dshSourceIsUser(data.Source) {
			return ""
		}
		if text := joinTextContent(data.Content); text != "" {
			return text
		}
		return strings.TrimSpace(data.Text)
	}
	return ""
}

func joinTextContent(content []struct {
	Type string `json:"type"`
	Text string `json:"text"`
}) string {
	parts := make([]string, 0, len(content))
	for _, item := range content {
		if text := strings.TrimSpace(item.Text); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}

func dshSourceIsUser(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	var source struct {
		Kind string `json:"kind"`
	}
	if json.Unmarshal(raw, &source) == nil {
		return source.Kind == "" || source.Kind == "user"
	}
	var kind string
	if json.Unmarshal(raw, &kind) == nil {
		return kind == "" || kind == "user"
	}
	return true
}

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
