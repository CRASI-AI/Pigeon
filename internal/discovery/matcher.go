package discovery

import (
	"path/filepath"
	"sort"
	"strings"

	"pigeon/internal/engine"
	"pigeon/internal/protocol"
)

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
