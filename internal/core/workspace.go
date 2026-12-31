// Workspace bindings (B2) and neutral lease protocol wrappers (B9).
//
// Pure structural move from internal/core/gates.go (Wave 7c): behavior, SQL,
// error codes, and lock usage are unchanged.
//
// commandUpsertWorkspace and commandDeleteWorkspace are reached only through
// the commands.go:99 h.cmdMu critical section.
//
// Concurrency and transaction contract:
//   - commands.go:99 h.cmdMu serializes the workspace/dispatch/approval command
//     paths; command handlers in this file assume the caller already holds it
//     and never re-acquire it.
//   - Every *Tx helper requires the caller's single h.st.Write transaction; it
//     never starts, commits, or retries a transaction on its own.
//   - No lock or transaction boundary changed during this split.

package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

// --- Workspace bindings ----------------------------------------------------

func workspaceBindingView(b store.WorkspaceBinding) (protocol.WorkspaceBinding, *protocol.Error) {
	extra := make([]string, 0)
	if strings.TrimSpace(b.ExtraPathsJSON) != "" {
		if err := json.Unmarshal([]byte(b.ExtraPathsJSON), &extra); err != nil {
			return protocol.WorkspaceBinding{}, protocol.E(protocol.CodeInternal, "workspace binding extra_paths are unreadable")
		}
	}
	if extra == nil {
		extra = make([]string, 0)
	}
	hints := make(map[string]string)
	if strings.TrimSpace(b.ProviderHintsJSON) != "" {
		if err := json.Unmarshal([]byte(b.ProviderHintsJSON), &hints); err != nil {
			return protocol.WorkspaceBinding{}, protocol.E(protocol.CodeInternal, "workspace binding provider_hints are unreadable")
		}
	}
	if hints == nil {
		hints = make(map[string]string)
	}
	perm := strings.TrimSpace(b.DefaultPermission)
	if !protocol.ValidWorkspacePermission(perm) {
		perm = defaultWorkspacePerm
	}
	return protocol.WorkspaceBinding{
		WorkspaceKey: b.WorkspaceKey, PrimaryPath: b.PrimaryPath, ExtraPaths: extra,
		ProviderHints: hints, DefaultPermission: perm, Rev: b.Rev,
		CreatedAt: nowRFC(b.CreatedAt), UpdatedAt: nowRFC(b.UpdatedAt),
	}, nil
}

func existingDirectory(path, label string) (string, *protocol.Error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" || !filepath.IsAbs(trimmed) {
		return "", protocol.E(protocol.CodeInvalidArgument, label+" must be a non-empty absolute path")
	}
	clean := filepath.Clean(trimmed)
	info, err := os.Stat(clean)
	if err != nil || !info.IsDir() {
		return "", protocol.E(protocol.CodeInvalidArgument, label+" must be an existing directory")
	}
	return clean, nil
}

func normalizeWorkspaceInput(primary string, extras []string, hints map[string]string, permission string) (
	string, []string, map[string]string, string, *protocol.Error) {
	primaryPath, pe := existingDirectory(primary, "primary_path")
	if pe != nil {
		return "", nil, nil, "", pe
	}
	if len(extras) > maxWorkspaceExtraPaths {
		return "", nil, nil, "", protocol.E(protocol.CodeInvalidArgument, "too many extra_paths")
	}
	seen := map[string]struct{}{primaryPath: {}}
	cleanExtras := make([]string, 0, len(extras))
	for _, raw := range extras {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		path, err := existingDirectory(raw, "extra_paths")
		if err != nil {
			return "", nil, nil, "", err
		}
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		cleanExtras = append(cleanExtras, path)
	}
	if len(hints) > maxWorkspaceHints {
		return "", nil, nil, "", protocol.E(protocol.CodeInvalidArgument, "too many provider_hints")
	}
	cleanHints := make(map[string]string, len(hints))
	for key, raw := range hints {
		k := strings.TrimSpace(key)
		v := strings.TrimSpace(raw)
		if k == "" || v == "" {
			continue
		}
		if !protocol.IsSafeRef(k, 64) || !protocol.IsSafeRef(v, 256) {
			return "", nil, nil, "", protocol.E(protocol.CodeInvalidArgument, "provider_hints keys and values must be short safe references")
		}
		cleanHints[k] = v
	}
	perm := strings.TrimSpace(permission)
	if perm == "" {
		perm = defaultWorkspacePerm
	}
	if !protocol.ValidWorkspacePermission(perm) {
		return "", nil, nil, "", protocol.E(protocol.CodeInvalidArgument, "workspace default_permission must be readonly or workspace")
	}
	return primaryPath, cleanExtras, cleanHints, perm, nil
}

// GetWorkspaceBinding returns the neutral, authenticated control-plane view of
// one local project binding.
func (h *Hub) GetWorkspaceBinding(ctx context.Context, key string) (protocol.WorkspaceBinding, error) {
	if !protocol.ValidWorkspaceKey(key) {
		return protocol.WorkspaceBinding{}, protocol.E(protocol.CodeInvalidArgument, "workspace_key is invalid")
	}
	var row store.WorkspaceBinding
	err := h.st.Read(ctx, func(q *store.Queries) error {
		var e error
		row, e = q.GetWorkspaceBinding(ctx, key)
		return e
	})
	if errors.Is(err, store.ErrNotFound) {
		return protocol.WorkspaceBinding{}, protocol.E(protocol.CodeNotFound, "workspace binding not found")
	}
	if err != nil {
		return protocol.WorkspaceBinding{}, protocol.E(protocol.CodeUnavailable, "workspace binding unavailable")
	}
	view, pe := workspaceBindingView(row)
	if pe != nil {
		return protocol.WorkspaceBinding{}, pe
	}
	return view, nil
}

// ListWorkspaceBindings returns every binding in lexical key order.
func (h *Hub) ListWorkspaceBindings(ctx context.Context) ([]protocol.WorkspaceBinding, error) {
	var rows []store.WorkspaceBinding
	err := h.st.Read(ctx, func(q *store.Queries) error {
		var e error
		rows, e = q.ListWorkspaceBindings(ctx)
		return e
	})
	if err != nil {
		return nil, protocol.E(protocol.CodeUnavailable, "workspace bindings unavailable")
	}
	out := make([]protocol.WorkspaceBinding, 0, len(rows))
	for _, row := range rows {
		view, pe := workspaceBindingView(row)
		if pe != nil {
			return nil, pe
		}
		out = append(out, view)
	}
	return out, nil
}

func (h *Hub) commandUpsertWorkspace(ctx context.Context, deviceID string, cmd protocol.DeviceCommand) (protocol.CommandResponse, error) {
	if !protocol.ValidWorkspaceKey(cmd.WorkspaceKey) {
		return protocol.CommandResponse{}, protocol.E(protocol.CodeInvalidArgument, "workspace_key is invalid")
	}
	primary, extras, hints, permission, pe := normalizeWorkspaceInput(
		cmd.WorkspacePrimaryPath, cmd.WorkspaceExtraPaths, cmd.WorkspaceProviderHints,
		cmd.WorkspaceDefaultPermission,
	)
	if pe != nil {
		return protocol.CommandResponse{}, pe
	}
	hash, pe := commandRequestHash(cmd)
	if pe != nil {
		return protocol.CommandResponse{}, pe
	}
	principal := "device:" + deviceID
	var out protocol.CommandResponse
	err := h.st.Write(ctx, func(q *store.Queries) error {
		ctrl, err := q.GetControl(ctx)
		if err != nil {
			return protocol.E(protocol.CodeUnavailable, "control state unavailable")
		}
		if ctrl.Stopped {
			return protocol.E(protocol.CodeStopped, "hub is stopped")
		}
		if r, ok, pe := h.commandReplayTx(ctx, q, principal, cmd, hash); pe != nil {
			return pe
		} else if ok {
			out = r
			return nil
		}
		current, err := q.GetWorkspaceBinding(ctx, cmd.WorkspaceKey)
		exists := err == nil
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		now := h.nowMS()
		row := store.WorkspaceBinding{
			WorkspaceKey: cmd.WorkspaceKey, PrimaryPath: primary,
			DefaultPermission: permission, CreatedAt: now, UpdatedAt: now,
		}
		extraJSON, _ := json.Marshal(extras)
		hintsJSON, _ := json.Marshal(hints)
		row.ExtraPathsJSON = string(extraJSON)
		row.ProviderHintsJSON = string(hintsJSON)
		if exists {
			if cmd.ExpectedRev != current.Rev {
				return protocol.E(protocol.CodeStaleRev, "workspace revision is stale")
			}
			row.Rev = current.Rev + 1
			row.CreatedAt = current.CreatedAt
			if err := q.SaveWorkspaceBinding(ctx, row); err != nil {
				return err
			}
		} else {
			if cmd.ExpectedRev != 0 {
				return protocol.E(protocol.CodeStaleRev, "creating a workspace binding requires expected_rev 0")
			}
			row.Rev = 1
			if err := q.InsertWorkspaceBinding(ctx, row); err != nil {
				return err
			}
		}
		view, pe := workspaceBindingView(row)
		if pe != nil {
			return pe
		}
		evt := &store.Event{
			Kind: "workspace.upserted", EntityRef: row.WorkspaceKey, EntityRev: row.Rev,
			ProjectionJSON: string(marshalRaw(view)), At: now,
		}
		if err := q.AppendEvent(ctx, evt); err != nil {
			return err
		}
		resp := commandOK(cmd, view, evt.Seq, false)
		if err := h.insertCommandOpTx(ctx, q, principal, cmd, hash, ctrl.Epoch, resp, now); err != nil {
			return err
		}
		out = resp
		return nil
	})
	if err != nil {
		return protocol.CommandResponse{}, err
	}
	h.notify.Broadcast()
	return out, nil
}

func (h *Hub) commandDeleteWorkspace(ctx context.Context, deviceID string, cmd protocol.DeviceCommand) (protocol.CommandResponse, error) {
	if !protocol.ValidWorkspaceKey(cmd.WorkspaceKey) {
		return protocol.CommandResponse{}, protocol.E(protocol.CodeInvalidArgument, "workspace_key is invalid")
	}
	hash, pe := commandRequestHash(cmd)
	if pe != nil {
		return protocol.CommandResponse{}, pe
	}
	principal := "device:" + deviceID
	var out protocol.CommandResponse
	err := h.st.Write(ctx, func(q *store.Queries) error {
		ctrl, err := q.GetControl(ctx)
		if err != nil {
			return protocol.E(protocol.CodeUnavailable, "control state unavailable")
		}
		if ctrl.Stopped {
			return protocol.E(protocol.CodeStopped, "hub is stopped")
		}
		if r, ok, pe := h.commandReplayTx(ctx, q, principal, cmd, hash); pe != nil {
			return pe
		} else if ok {
			out = r
			return nil
		}
		current, err := q.GetWorkspaceBinding(ctx, cmd.WorkspaceKey)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.E(protocol.CodeNotFound, "workspace binding not found")
		}
		if err != nil {
			return err
		}
		if cmd.ExpectedRev != current.Rev {
			return protocol.E(protocol.CodeStaleRev, "workspace revision is stale")
		}
		if err := q.DeleteWorkspaceBinding(ctx, cmd.WorkspaceKey); err != nil {
			return err
		}
		now := h.nowMS()
		rev := current.Rev + 1
		result := map[string]any{"workspace_key": cmd.WorkspaceKey, "rev": rev, "deleted": true}
		evt := &store.Event{
			Kind: "workspace.deleted", EntityRef: cmd.WorkspaceKey, EntityRev: rev,
			ProjectionJSON: string(marshalRaw(result)), At: now,
		}
		if err := q.AppendEvent(ctx, evt); err != nil {
			return err
		}
		resp := commandOK(cmd, result, evt.Seq, false)
		if err := h.insertCommandOpTx(ctx, q, principal, cmd, hash, ctrl.Epoch, resp, now); err != nil {
			return err
		}
		out = resp
		return nil
	})
	if err != nil {
		return protocol.CommandResponse{}, err
	}
	h.notify.Broadcast()
	return out, nil
}

// --- Lease protocol wrappers (B9) ------------------------------------------

// AcquireWorkspaceLease grants the single writer lease through the existing
// Hub fence state machine and returns its neutral protocol projection.
func (h *Hub) AcquireWorkspaceLease(ctx context.Context, workspaceKey, sessionID, turnID string, ttlMS int64) (protocol.WorkspaceLease, error) {
	lease, err := h.AcquireLease(ctx, workspaceKey, sessionID, turnID, time.Duration(ttlMS)*time.Millisecond)
	if err != nil {
		return protocol.WorkspaceLease{}, err
	}
	return protocol.WorkspaceLease{
		WorkspaceKey: lease.WorkspaceKey, Fence: lease.Fence, OwnerSession: lease.OwnerSession,
		TurnID: lease.TurnID, ExpiresAt: lease.ExpiresAt, State: lease.State, Rev: lease.Rev,
	}, nil
}

// RenewWorkspaceLease extends the caller's matching live fence through the
// strict renewal state machine and returns its neutral protocol projection.
func (h *Hub) RenewWorkspaceLease(ctx context.Context, workspaceKey, sessionID, turnID string, expectedFence int64, ttlMS int64) (protocol.WorkspaceLease, error) {
	lease, err := h.RenewLease(ctx, workspaceKey, sessionID, turnID, expectedFence, time.Duration(ttlMS)*time.Millisecond)
	if err != nil {
		return protocol.WorkspaceLease{}, err
	}
	return protocol.WorkspaceLease{
		WorkspaceKey: lease.WorkspaceKey, Fence: lease.Fence, OwnerSession: lease.OwnerSession,
		TurnID: lease.TurnID, ExpiresAt: lease.ExpiresAt, State: lease.State, Rev: lease.Rev,
	}, nil
}

// ReleaseWorkspaceLease releases a previously acquired fence.
func (h *Hub) ReleaseWorkspaceLease(ctx context.Context, workspaceKey, sessionID, turnID string, fence int64) error {
	return h.ReleaseLease(ctx, workspaceKey, sessionID, turnID, fence)
}
