// Lease and workspace-binding queries (Q11, Q12), including the GetWorkspace
// and ListWorkspaces aliases.
//
// Split mechanically from the baseline internal/store/queries.go (Wave 7c);
// SQL literals are byte-identical to baseline c0fa749.

package store

import (
	"context"
)

// --- leases ----------------------------------------------------------------

const leaseCols = `workspace_key, fence, owner_session, turn_id, epoch, expires_at, state, rev`

func scanLease(s scanner) (Lease, error) {
	var l Lease
	err := s.Scan(&l.WorkspaceKey, &l.Fence, &l.OwnerSession, &l.TurnID, &l.Epoch, &l.ExpiresAt, &l.State, &l.Rev)
	return l, err
}

func (q *Queries) GetLease(ctx context.Context, workspaceKey string) (Lease, error) {
	l, err := scanLease(q.tx.QueryRowContext(ctx, `SELECT `+leaseCols+` FROM leases WHERE workspace_key=?`, workspaceKey))
	if err != nil {
		return Lease{}, wrapNotFound(err)
	}
	return l, nil
}

// SaveLease upserts all columns. Callers must increment fence themselves so
// the high-water mark survives release/expiry/invalidation.
func (q *Queries) SaveLease(ctx context.Context, l Lease) error {
	_, err := q.tx.ExecContext(ctx,
		`INSERT INTO leases(workspace_key,fence,owner_session,turn_id,epoch,expires_at,state,rev)
		 VALUES (?,?,?,?,?,?,?,?)
		 ON CONFLICT(workspace_key) DO UPDATE SET fence=excluded.fence, owner_session=excluded.owner_session,
		 turn_id=excluded.turn_id, epoch=excluded.epoch, expires_at=excluded.expires_at, state=excluded.state, rev=excluded.rev`,
		l.WorkspaceKey, l.Fence, l.OwnerSession, l.TurnID, l.Epoch, l.ExpiresAt, l.State, l.Rev)
	return err
}

func (q *Queries) ListExpiredActiveLeases(ctx context.Context, nowMS int64) ([]Lease, error) {
	return q.listLeases(ctx, `SELECT `+leaseCols+` FROM leases WHERE state='active' AND expires_at <= ? ORDER BY workspace_key`, nowMS)
}

func (q *Queries) ListActiveLeases(ctx context.Context) ([]Lease, error) {
	return q.listLeases(ctx, `SELECT `+leaseCols+` FROM leases WHERE state='active' ORDER BY workspace_key`)
}

func (q *Queries) listLeases(ctx context.Context, query string, args ...any) ([]Lease, error) {
	rows, err := q.tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Lease
	for rows.Next() {
		l, err := scanLease(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// --- workspace_bindings ----------------------------------------------------

// WorkspaceBinding mirrors one workspace_bindings row. The two JSON fields
// stay raw at the storage boundary; core owns their validated interpretation.
type WorkspaceBinding struct {
	WorkspaceKey      string
	PrimaryPath       string
	ExtraPathsJSON    string
	ProviderHintsJSON string
	DefaultPermission string
	Rev               int64
	CreatedAt         int64
	UpdatedAt         int64
}

const workspaceBindingCols = `workspace_key, primary_path, extra_paths_json, provider_hints_json, default_permission, rev, created_at, updated_at`

func scanWorkspaceBinding(s scanner) (WorkspaceBinding, error) {
	var b WorkspaceBinding
	err := s.Scan(&b.WorkspaceKey, &b.PrimaryPath, &b.ExtraPathsJSON, &b.ProviderHintsJSON,
		&b.DefaultPermission, &b.Rev, &b.CreatedAt, &b.UpdatedAt)
	return b, err
}

func (q *Queries) InsertWorkspaceBinding(ctx context.Context, b WorkspaceBinding) error {
	_, err := q.tx.ExecContext(ctx,
		`INSERT INTO workspace_bindings(workspace_key,primary_path,extra_paths_json,provider_hints_json,default_permission,rev,created_at,updated_at)
		 VALUES (?,?,?,?,?,?,?,?)`,
		b.WorkspaceKey, b.PrimaryPath, b.ExtraPathsJSON, b.ProviderHintsJSON, b.DefaultPermission,
		b.Rev, b.CreatedAt, b.UpdatedAt)
	return err
}

func (q *Queries) GetWorkspaceBinding(ctx context.Context, key string) (WorkspaceBinding, error) {
	b, err := scanWorkspaceBinding(q.tx.QueryRowContext(ctx,
		`SELECT `+workspaceBindingCols+` FROM workspace_bindings WHERE workspace_key=?`, key))
	if err != nil {
		return WorkspaceBinding{}, wrapNotFound(err)
	}
	return b, nil
}

// GetWorkspace is a short alias kept for callers that name the binding after
// its table. Both accessors return the exact same row.
func (q *Queries) GetWorkspace(ctx context.Context, key string) (WorkspaceBinding, error) {
	return q.GetWorkspaceBinding(ctx, key)
}

func (q *Queries) SaveWorkspaceBinding(ctx context.Context, b WorkspaceBinding) error {
	res, err := q.tx.ExecContext(ctx,
		`UPDATE workspace_bindings SET primary_path=?, extra_paths_json=?, provider_hints_json=?, default_permission=?, rev=?, updated_at=? WHERE workspace_key=?`,
		b.PrimaryPath, b.ExtraPathsJSON, b.ProviderHintsJSON, b.DefaultPermission, b.Rev, b.UpdatedAt, b.WorkspaceKey)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n != 1 {
		return ErrNotFound
	}
	return nil
}

func (q *Queries) DeleteWorkspaceBinding(ctx context.Context, key string) error {
	res, err := q.tx.ExecContext(ctx, `DELETE FROM workspace_bindings WHERE workspace_key=?`, key)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n != 1 {
		return ErrNotFound
	}
	return nil
}

func (q *Queries) ListWorkspaceBindings(ctx context.Context) ([]WorkspaceBinding, error) {
	rows, err := q.tx.QueryContext(ctx,
		`SELECT `+workspaceBindingCols+` FROM workspace_bindings ORDER BY workspace_key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WorkspaceBinding
	for rows.Next() {
		b, err := scanWorkspaceBinding(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// ListWorkspaces is the table-shaped alias for ListWorkspaceBindings.
func (q *Queries) ListWorkspaces(ctx context.Context) ([]WorkspaceBinding, error) {
	return q.ListWorkspaceBindings(ctx)
}
