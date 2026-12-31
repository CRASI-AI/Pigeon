package core

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sort"
	"strings"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

// The workspace scope digest pins the execution-relevant portion of a
// workspace binding: the primary path, the normalized extra paths and the
// provider hints. It is persisted on dispatch intents, approval subjects and
// dispatch jobs so a rebind between approval and execution cannot silently
// redirect work to a different directory.
const (
	workspaceScopeDigestPrefix = "wsscope:v1:"
	// workspaceScopeUnbound is the fixed sentinel used when a proposal is
	// created without any workspace binding. Using a sentinel instead of an
	// empty string prevents a later binding from bypassing the scope check.
	workspaceScopeUnbound = "wsscope:v1:unbound"
)

// workspaceScopeDigest returns the frozen, canonical digest of binding. The
// canonical JSON has exactly three fields: primary_path, extra_paths and
// provider_hints. Paths are trimmed, cleaned, de-duplicated and sorted so the
// digest is insensitive to input order; hint keys and values are trimmed and
// encoding/json emits map keys in sorted order.
func workspaceScopeDigest(binding protocol.WorkspaceBinding) string {
	primaryPath := filepath.Clean(strings.TrimSpace(binding.PrimaryPath))
	seen := make(map[string]struct{}, len(binding.ExtraPaths))
	extraPaths := make([]string, 0, len(binding.ExtraPaths))
	for _, raw := range binding.ExtraPaths {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		cleaned := filepath.Clean(trimmed)
		if _, ok := seen[cleaned]; ok {
			continue
		}
		seen[cleaned] = struct{}{}
		extraPaths = append(extraPaths, cleaned)
	}
	sort.Strings(extraPaths)
	providerHints := make(map[string]string, len(binding.ProviderHints))
	keys := make([]string, 0, len(binding.ProviderHints))
	for key := range binding.ProviderHints {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, rawKey := range keys {
		key := strings.TrimSpace(rawKey)
		value := strings.TrimSpace(binding.ProviderHints[rawKey])
		if key == "" || value == "" {
			continue
		}
		// Keys are unique in a real map; a padded duplicate resolves
		// deterministically to the last sorted raw key.
		providerHints[key] = value
	}
	canonical := map[string]any{
		"primary_path":   primaryPath,
		"extra_paths":    extraPaths,
		"provider_hints": providerHints,
	}
	raw, err := json.Marshal(canonical)
	if err != nil {
		// The payload only contains strings, slices and a string map, so
		// marshaling cannot fail. Keep a deterministic fallback regardless.
		return workspaceScopeDigestPrefix + protocol.SHA256Hex([]byte("{}"))
	}
	if canon, pe := protocol.CanonicalJSON(raw); pe == nil {
		raw = canon
	}
	return workspaceScopeDigestPrefix + protocol.SHA256Hex(raw)
}

// currentWorkspaceScopeDigestTx resolves the digest for the current binding
// row inside the caller's transaction. A missing binding yields the unbound
// sentinel rather than an error so proposals can be pinned while unbound.
func (h *Hub) currentWorkspaceScopeDigestTx(ctx context.Context, q *store.Queries, workspaceKey string) (string, *protocol.Error) {
	row, err := q.GetWorkspaceBinding(ctx, workspaceKey)
	if errors.Is(err, store.ErrNotFound) {
		return workspaceScopeUnbound, nil
	}
	if err != nil {
		return "", protocol.E(protocol.CodeUnavailable, "workspace binding unavailable")
	}
	view, pe := workspaceBindingView(row)
	if pe != nil {
		return "", pe
	}
	return workspaceScopeDigest(view), nil
}

// currentWorkspaceScopeDigest is the read-transaction wrapper used by
// approval paths that are not already inside a write transaction.
func (h *Hub) currentWorkspaceScopeDigest(ctx context.Context, workspaceKey string) (string, *protocol.Error) {
	var (
		out string
		pe  *protocol.Error
	)
	if err := h.st.Read(ctx, func(q *store.Queries) error {
		out, pe = h.currentWorkspaceScopeDigestTx(ctx, q, workspaceKey)
		return nil
	}); err != nil {
		return "", protocol.E(protocol.CodeUnavailable, "workspace binding unavailable")
	}
	if pe != nil {
		return "", pe
	}
	return out, nil
}

// verifyJobWorkspaceScope rejects a dispatch job whose pinned scope digest no
// longer matches the current binding. Legacy jobs without a digest remain
// admissible.
func (h *Hub) verifyJobWorkspaceScope(ctx context.Context, job protocol.DispatchJob) *protocol.Error {
	if job.WorkspaceScopeDigest == "" {
		return nil
	}
	current, pe := h.currentWorkspaceScopeDigest(ctx, job.WorkspaceKey)
	if pe != nil {
		return pe
	}
	if current != job.WorkspaceScopeDigest {
		return protocol.E(protocol.CodeStaleGeneration, "workspace binding changed since this execution was authorized")
	}
	return nil
}

// verifyApprovalScopeDigest rejects an approval when the proposal pins a
// workspace scope that no longer matches the current binding.
func (h *Hub) verifyApprovalScopeDigest(ctx context.Context, gateID string) *protocol.Error {
	var (
		gate  store.Gate
		found bool
	)
	if err := h.st.Read(ctx, func(q *store.Queries) error {
		g, err := q.GetGate(ctx, gateID)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		gate = g
		found = true
		return nil
	}); err != nil {
		return protocol.E(protocol.CodeUnavailable, "gate state unavailable")
	}
	if !found {
		// Let the normal decision path surface NOT_FOUND.
		return nil
	}
	var job protocol.DispatchJob
	if elevatedJob, ok := parseElevatedDispatchPayload(gate); ok {
		job = elevatedJob
	} else if handoff, ok := parseHandoffDispatchPayload(gate); ok {
		job = handoff.Job
	} else {
		return nil
	}
	return h.verifyJobWorkspaceScope(ctx, job)
}
