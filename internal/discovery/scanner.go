// Package discovery performs read-only, bounded local session discovery for
// bound workspaces. It never writes Harness configuration, never opens an
// external SQLite database writable, and never returns transcript content or
// host paths in protocol responses.
package discovery

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"pigeon/internal/protocol"
)

const (
	discoveryTimeout = 5 * time.Second
	maxPerProvider   = 10
	maxTitleRunes    = 80
	maxSessionIDLen  = 256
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
