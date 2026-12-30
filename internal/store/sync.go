package store

import (
	"context"
	"database/sql"
	"errors"
)

// SnapshotData is the complete Wave 2 snapshot queried inside exactly one
// read transaction. The caller owns format conversion.
type SnapshotData struct {
	Control   ControlState
	Missions  []Mission
	Sessions  []Session
	Gates     []Gate
	Roles     []RoleProfile
	HighWater int64
}

// Snapshot loads every piece of control-plane state from one SQLite read
// transaction so stream_id, high_water, missions, sessions and gates agree.
func (q *Queries) Snapshot(ctx context.Context) (SnapshotData, error) {
	var out SnapshotData
	ctrl, err := q.GetControl(ctx)
	if err != nil {
		return out, err
	}
	out.Control = ctrl
	if out.Missions, err = q.ListMissions(ctx); err != nil {
		return SnapshotData{}, err
	}
	if out.Sessions, err = q.ListActiveSessions(ctx); err != nil {
		return SnapshotData{}, err
	}
	if out.Gates, err = q.ListOpenGates(ctx); err != nil {
		return SnapshotData{}, err
	}
	if out.Roles, err = q.ListRoles(ctx); err != nil {
		return SnapshotData{}, err
	}
	if out.HighWater, err = q.HighWater(ctx); err != nil {
		return SnapshotData{}, err
	}
	return out, nil
}

// ListActiveSessions returns only currently active session generations.
func (q *Queries) ListActiveSessions(ctx context.Context) ([]Session, error) {
	rows, err := q.tx.QueryContext(ctx,
		`SELECT `+sessionCols+` FROM sessions WHERE active=1 ORDER BY mission_id, slot, generation`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		s, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// ListRunningActiveSessions returns active session generations left in the
// running state by a previous process. Startup reconciliation resets them.
func (q *Queries) ListRunningActiveSessions(ctx context.Context) ([]Session, error) {
	rows, err := q.tx.QueryContext(ctx,
		`SELECT `+sessionCols+` FROM sessions WHERE active=1 AND state='running'
		 ORDER BY mission_id, slot, generation`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		s, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// EventsAfterPage returns one cursor page plus the high-water mark observed in
// the same read transaction. hasMore is true when at least limit+1 rows exist.
func (q *Queries) EventsAfterPage(ctx context.Context, after int64, limit int) (events []Event, highWater int64, hasMore bool, err error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	rows, err := q.tx.QueryContext(ctx,
		`SELECT seq, mission_id, kind, entity_ref, entity_rev, op_id, projection_json, at
		 FROM events WHERE seq > ? ORDER BY seq LIMIT ?`, after, limit+1)
	if err != nil {
		return nil, 0, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.Seq, &e.MissionID, &e.Kind, &e.EntityRef, &e.EntityRev, &e.OpID, &e.ProjectionJSON, &e.At); err != nil {
			return nil, 0, false, err
		}
		events = append(events, e)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, false, err
	}
	if len(events) > limit {
		hasMore = true
		events = events[:limit]
	}
	if highWater, err = q.HighWater(ctx); err != nil {
		return nil, 0, false, err
	}
	return events, highWater, hasMore, nil
}

// EventSeqForEntityRev finds the newest event of a kind for one exact entity
// revision. It returns 0 (and no error) when no such event exists.
func (q *Queries) EventSeqForEntityRev(ctx context.Context, kind, entityRef string, rev int64) (int64, error) {
	var seq int64
	err := q.tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(seq),0) FROM events WHERE kind=? AND entity_ref=? AND entity_rev=?`,
		kind, entityRef, rev).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return seq, err
}

// ListMessagesByMissionLimit is the bounded chat-history DAO used by the sync
// API. It returns the newest limit messages in chronological order.
func (q *Queries) ListMessagesByMissionLimit(ctx context.Context, missionID string, limit int) ([]Message, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := q.tx.QueryContext(ctx,
		`SELECT `+messageCols+` FROM (
		   SELECT `+messageCols+` FROM messages WHERE mission_id=? ORDER BY created_at DESC, id DESC LIMIT ?
		 ) ORDER BY created_at, id`, missionID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ListMessagesByMissionChronological returns every message of a mission in
// insertion-aware chronological order for startup reconciliation.
func (q *Queries) ListMessagesByMissionChronological(ctx context.Context, missionID string) ([]Message, error) {
	rows, err := q.tx.QueryContext(ctx,
		`SELECT `+messageCols+` FROM messages WHERE mission_id=? ORDER BY created_at, rowid`, missionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// --- devices ---------------------------------------------------------------

const deviceCols = `id, name, platform, token_hash, apns_token, revoked_at, last_seen_at`

func scanDevice(s scanner) (Device, error) {
	var d Device
	err := s.Scan(&d.ID, &d.Name, &d.Platform, &d.TokenHash, &d.APNSToken, &d.RevokedAt, &d.LastSeenAt)
	return d, err
}

func (q *Queries) InsertDevice(ctx context.Context, d Device) error {
	_, err := q.tx.ExecContext(ctx,
		`INSERT INTO devices(id,name,platform,token_hash,apns_token,revoked_at,last_seen_at)
		 VALUES (?,?,?,?,?,?,?)`,
		d.ID, d.Name, d.Platform, d.TokenHash, d.APNSToken, d.RevokedAt, d.LastSeenAt)
	return err
}

func (q *Queries) GetDevice(ctx context.Context, id string) (Device, error) {
	d, err := scanDevice(q.tx.QueryRowContext(ctx, `SELECT `+deviceCols+` FROM devices WHERE id=?`, id))
	if err != nil {
		return Device{}, wrapNotFound(err)
	}
	return d, nil
}

func (q *Queries) GetDeviceByTokenHash(ctx context.Context, tokenHash string) (Device, error) {
	d, err := scanDevice(q.tx.QueryRowContext(ctx, `SELECT `+deviceCols+` FROM devices WHERE token_hash=?`, tokenHash))
	if err != nil {
		return Device{}, wrapNotFound(err)
	}
	return d, nil
}

func (q *Queries) ListDevices(ctx context.Context) ([]Device, error) {
	rows, err := q.tx.QueryContext(ctx, `SELECT `+deviceCols+` FROM devices ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Device
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// RevokeDevice is idempotent: an already revoked device keeps its original
// revoked_at. The boolean reports whether this call performed the transition.
func (q *Queries) RevokeDevice(ctx context.Context, id string, nowMS int64) (bool, error) {
	res, err := q.tx.ExecContext(ctx,
		`UPDATE devices SET revoked_at=? WHERE id=? AND revoked_at=0`, nowMS, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		if _, e := q.GetDevice(ctx, id); e != nil {
			return false, e
		}
	}
	return n > 0, nil
}

// DeleteRevokedDevice permanently removes one already-revoked device row. It
// never deletes an active device and reports whether a row was removed.
func (q *Queries) DeleteRevokedDevice(ctx context.Context, id string) (bool, error) {
	res, err := q.tx.ExecContext(ctx,
		`DELETE FROM devices WHERE id=? AND revoked_at > 0`, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// PruneRevokedDevices permanently removes every revoked device row while
// leaving all active devices and unrelated history untouched.
func (q *Queries) PruneRevokedDevices(ctx context.Context) (int64, error) {
	res, err := q.tx.ExecContext(ctx, `DELETE FROM devices WHERE revoked_at > 0`)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func (q *Queries) UpdateDeviceAPNS(ctx context.Context, id, apnsToken string) error {
	res, err := q.tx.ExecContext(ctx, `UPDATE devices SET apns_token=? WHERE id=?`, apnsToken, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (q *Queries) TouchDevice(ctx context.Context, id string, nowMS int64) error {
	res, err := q.tx.ExecContext(ctx, `UPDATE devices SET last_seen_at=? WHERE id=?`, nowMS, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// --- pairings --------------------------------------------------------------

func (q *Queries) InsertPairing(ctx context.Context, codeHash string, expiresAt int64, name, platform string, nowMS int64) error {
	_, err := q.tx.ExecContext(ctx,
		`INSERT INTO pairings(code_hash, expires_at, name, platform, used_at, created_at) VALUES (?,?,?,?,0,?)`,
		codeHash, expiresAt, name, platform, nowMS)
	return err
}

// ConsumePairing atomically marks an unused, unexpired pairing code as used.
// It returns the stored defaults (name, platform) on success.
func (q *Queries) ConsumePairing(ctx context.Context, codeHash string, nowMS int64) (name, platform string, ok bool, err error) {
	var expires int64
	var used int64
	err = q.tx.QueryRowContext(ctx,
		`SELECT expires_at, used_at, name, platform FROM pairings WHERE code_hash=?`, codeHash).
		Scan(&expires, &used, &name, &platform)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	if used != 0 || expires <= nowMS {
		return "", "", false, nil
	}
	res, err := q.tx.ExecContext(ctx,
		`UPDATE pairings SET used_at=? WHERE code_hash=? AND used_at=0 AND expires_at>?`, nowMS, codeHash, nowMS)
	if err != nil {
		return "", "", false, err
	}
	n, _ := res.RowsAffected()
	if n != 1 {
		return "", "", false, nil
	}
	return name, platform, true, nil
}

func (q *Queries) DeleteExpiredPairings(ctx context.Context, nowMS int64) error {
	_, err := q.tx.ExecContext(ctx, `DELETE FROM pairings WHERE expires_at <= ? OR used_at > 0`, nowMS)
	return err
}
