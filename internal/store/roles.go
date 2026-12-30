package store

import (
	"context"
	"database/sql"
	"errors"
)

// RoleProfile is the durable definition of one customizable seat. It is
// independent from sessions and messages: deleting a profile never removes the
// historical records that mention its slot.
type RoleProfile struct {
	Slot                   string
	DisplayName            string
	Description            string
	ColorToken             string
	ProviderKind           string
	DefaultModel           string
	DefaultReasoningEffort string
	DefaultPermission      string
	DefaultSessionMode     string
	SortOrder              int
	Enabled                bool
	Rev                    int64
	CreatedAt              int64
	UpdatedAt              int64
}

const roleProfileCols = `slot, display_name, description, color_token, provider_kind,
	default_model, default_reasoning_effort, default_permission, default_session_mode,
	sort_order, enabled, rev, created_at, updated_at`

func scanRoleProfile(s scanner) (RoleProfile, error) {
	var r RoleProfile
	var enabled int
	err := s.Scan(
		&r.Slot, &r.DisplayName, &r.Description, &r.ColorToken, &r.ProviderKind,
		&r.DefaultModel, &r.DefaultReasoningEffort, &r.DefaultPermission, &r.DefaultSessionMode,
		&r.SortOrder, &enabled, &r.Rev, &r.CreatedAt, &r.UpdatedAt,
	)
	r.Enabled = enabled != 0
	return r, err
}

// ListRoles returns every profile in display order. The empty result is a
// non-nil slice so callers can serialize it consistently as a JSON array.
func (q *Queries) ListRoles(ctx context.Context) ([]RoleProfile, error) {
	rows, err := q.tx.QueryContext(ctx,
		`SELECT `+roleProfileCols+` FROM role_profiles ORDER BY sort_order, slot`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]RoleProfile, 0)
	for rows.Next() {
		r, err := scanRoleProfile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (q *Queries) GetRole(ctx context.Context, slot string) (RoleProfile, error) {
	r, err := scanRoleProfile(q.tx.QueryRowContext(ctx,
		`SELECT `+roleProfileCols+` FROM role_profiles WHERE slot=?`, slot))
	if err != nil {
		return RoleProfile{}, wrapNotFound(err)
	}
	return r, nil
}

func roleEnabledInt(enabled bool) int {
	if enabled {
		return 1
	}
	return 0
}

func (q *Queries) InsertRole(ctx context.Context, r RoleProfile) error {
	_, err := q.tx.ExecContext(ctx,
		`INSERT INTO role_profiles(slot, display_name, description, color_token, provider_kind,
		   default_model, default_reasoning_effort, default_permission, default_session_mode,
		   sort_order, enabled, rev, created_at, updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		r.Slot, r.DisplayName, r.Description, r.ColorToken, r.ProviderKind,
		r.DefaultModel, r.DefaultReasoningEffort, r.DefaultPermission, r.DefaultSessionMode,
		r.SortOrder, roleEnabledInt(r.Enabled), r.Rev, r.CreatedAt, r.UpdatedAt)
	return err
}

func (q *Queries) UpdateRole(ctx context.Context, r RoleProfile) error {
	res, err := q.tx.ExecContext(ctx,
		`UPDATE role_profiles SET display_name=?, description=?, color_token=?, provider_kind=?,
		   default_model=?, default_reasoning_effort=?, default_permission=?, default_session_mode=?,
		   sort_order=?, enabled=?, rev=?, updated_at=? WHERE slot=?`,
		r.DisplayName, r.Description, r.ColorToken, r.ProviderKind,
		r.DefaultModel, r.DefaultReasoningEffort, r.DefaultPermission, r.DefaultSessionMode,
		r.SortOrder, roleEnabledInt(r.Enabled), r.Rev, r.UpdatedAt, r.Slot)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (q *Queries) DeleteRole(ctx context.Context, slot string) error {
	res, err := q.tx.ExecContext(ctx, `DELETE FROM role_profiles WHERE slot=?`, slot)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (q *Queries) CountRoles(ctx context.Context) (int, error) {
	var n int
	if err := q.tx.QueryRowContext(ctx, `SELECT count(*) FROM role_profiles`).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

// HasRoleHistory reports whether the event log has ever recorded a role
// creation or deletion. It lets startup seeding distinguish a pristine
// database from one where the operator intentionally deleted every role.
func (q *Queries) HasRoleHistory(ctx context.Context) (bool, error) {
	var exists int
	err := q.tx.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM events WHERE kind IN ('role.upserted', 'role.deleted'))`).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return exists != 0, err
}
