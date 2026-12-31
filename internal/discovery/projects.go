package discovery

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"pigeon/internal/protocol"
)

const (
	maxProjectJSONBytes = 4 << 20
)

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
