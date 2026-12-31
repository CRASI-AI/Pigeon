// Mission, ledger entry, run, and mission-lifecycle queries (Q2, Q3, Q4, Q13).
//
// Split mechanically from the baseline internal/store/queries.go (Wave 7c);
// SQL literals are byte-identical to baseline c0fa749.

package store

import (
	"context"
	"fmt"
)

// --- missions --------------------------------------------------------------

const missionCols = `id, title, workspace_key, template_ref, ledger_rev, state, rev, created_at, updated_at`

func scanMission(s scanner) (Mission, error) {
	var m Mission
	err := s.Scan(&m.ID, &m.Title, &m.WorkspaceKey, &m.TemplateRef, &m.LedgerRev, &m.State, &m.Rev, &m.CreatedAt, &m.UpdatedAt)
	return m, err
}

func (q *Queries) InsertMission(ctx context.Context, m Mission) error {
	_, err := q.tx.ExecContext(ctx,
		`INSERT INTO missions(id,title,workspace_key,template_ref,ledger_rev,state,rev,created_at,updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?)`,
		m.ID, m.Title, m.WorkspaceKey, m.TemplateRef, m.LedgerRev, m.State, m.Rev, m.CreatedAt, m.UpdatedAt)
	return err
}

func (q *Queries) GetMission(ctx context.Context, id string) (Mission, error) {
	m, err := scanMission(q.tx.QueryRowContext(ctx, `SELECT `+missionCols+` FROM missions WHERE id = ?`, id))
	if err != nil {
		return Mission{}, wrapNotFound(err)
	}
	return m, nil
}

func (q *Queries) SaveMission(ctx context.Context, m Mission) error {
	_, err := q.tx.ExecContext(ctx,
		`UPDATE missions SET title=?, workspace_key=?, template_ref=?, ledger_rev=?, state=?, rev=?, updated_at=? WHERE id=?`,
		m.Title, m.WorkspaceKey, m.TemplateRef, m.LedgerRev, m.State, m.Rev, m.UpdatedAt, m.ID)
	return err
}

func (q *Queries) ListMissions(ctx context.Context) ([]Mission, error) {
	rows, err := q.tx.QueryContext(ctx, `SELECT `+missionCols+` FROM missions ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Mission
	for rows.Next() {
		m, err := scanMission(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// --- ledger_entries --------------------------------------------------------

const ledgerCols = `mission_id, n, kind, item_key, body_json, source_ref, authority, COALESCE(supersedes_n,0), actor_id, created_at`

func scanLedger(s scanner) (LedgerEntry, error) {
	var e LedgerEntry
	err := s.Scan(&e.MissionID, &e.N, &e.Kind, &e.ItemKey, &e.BodyJSON, &e.SourceRef, &e.Authority, &e.SupersedesN, &e.ActorID, &e.CreatedAt)
	return e, err
}

func (q *Queries) InsertLedgerEntry(ctx context.Context, e LedgerEntry) error {
	var sup any
	if e.SupersedesN > 0 {
		sup = e.SupersedesN
	}
	_, err := q.tx.ExecContext(ctx,
		`INSERT INTO ledger_entries(mission_id,n,kind,item_key,body_json,source_ref,authority,supersedes_n,actor_id,created_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?)`,
		e.MissionID, e.N, e.Kind, e.ItemKey, e.BodyJSON, e.SourceRef, e.Authority, sup, e.ActorID, e.CreatedAt)
	return err
}

func (q *Queries) GetLedgerEntry(ctx context.Context, missionID string, n int64) (LedgerEntry, error) {
	e, err := scanLedger(q.tx.QueryRowContext(ctx,
		`SELECT `+ledgerCols+` FROM ledger_entries WHERE mission_id = ? AND n = ?`, missionID, n))
	if err != nil {
		return LedgerEntry{}, wrapNotFound(err)
	}
	return e, nil
}

func (q *Queries) ListLedgerEntries(ctx context.Context, missionID string) ([]LedgerEntry, error) {
	rows, err := q.tx.QueryContext(ctx,
		`SELECT `+ledgerCols+` FROM ledger_entries WHERE mission_id = ? ORDER BY n`, missionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LedgerEntry
	for rows.Next() {
		e, err := scanLedger(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// HasEvidenceAfter reports whether new evidence was appended after the given
// ledger sequence number.
func (q *Queries) HasEvidenceAfter(ctx context.Context, missionID string, afterN int64) (bool, error) {
	var n int
	err := q.tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM ledger_entries WHERE mission_id=? AND n > ? AND kind='evidence'`,
		missionID, afterN).Scan(&n)
	return n > 0, err
}

// --- runs ------------------------------------------------------------------

const runCols = `id, mission_id, policy_ref, scope_ref, baseline_ref, epoch, limits_json, turns, handoffs, attempts, active_ms, state, rev, created_at`

func scanRun(s scanner) (Run, error) {
	var r Run
	err := s.Scan(&r.ID, &r.MissionID, &r.PolicyRef, &r.ScopeRef, &r.BaselineRef, &r.Epoch, &r.LimitsJSON,
		&r.Turns, &r.Handoffs, &r.Attempts, &r.ActiveMS, &r.State, &r.Rev, &r.CreatedAt)
	return r, err
}

func (q *Queries) InsertRun(ctx context.Context, r Run) error {
	_, err := q.tx.ExecContext(ctx,
		`INSERT INTO runs(id,mission_id,policy_ref,scope_ref,baseline_ref,epoch,limits_json,turns,handoffs,attempts,active_ms,state,rev,created_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		r.ID, r.MissionID, r.PolicyRef, r.ScopeRef, r.BaselineRef, r.Epoch, r.LimitsJSON, r.Turns, r.Handoffs,
		r.Attempts, r.ActiveMS, r.State, r.Rev, r.CreatedAt)
	return err
}

func (q *Queries) GetRun(ctx context.Context, id string) (Run, error) {
	r, err := scanRun(q.tx.QueryRowContext(ctx, `SELECT `+runCols+` FROM runs WHERE id = ?`, id))
	if err != nil {
		return Run{}, wrapNotFound(err)
	}
	return r, nil
}

func (q *Queries) SaveRun(ctx context.Context, r Run) error {
	_, err := q.tx.ExecContext(ctx,
		`UPDATE runs SET policy_ref=?, scope_ref=?, baseline_ref=?, epoch=?, limits_json=?, turns=?, handoffs=?, attempts=?, active_ms=?, state=?, rev=? WHERE id=?`,
		r.PolicyRef, r.ScopeRef, r.BaselineRef, r.Epoch, r.LimitsJSON, r.Turns, r.Handoffs, r.Attempts, r.ActiveMS, r.State, r.Rev, r.ID)
	return err
}

func (q *Queries) ListRunsByMission(ctx context.Context, missionID string) ([]Run, error) {
	rows, err := q.tx.QueryContext(ctx, `SELECT `+runCols+` FROM runs WHERE mission_id=? ORDER BY created_at, id`, missionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// --- mission lifecycle -----------------------------------------------------

// ListSessionsByMission returns every session generation owned by a mission.
func (q *Queries) ListSessionsByMission(ctx context.Context, missionID string) ([]Session, error) {
	rows, err := q.tx.QueryContext(ctx,
		`SELECT `+sessionCols+` FROM sessions WHERE mission_id=? ORDER BY slot, generation`, missionID)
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

// EndMissionSessions ends every active session generation for a mission. The
// caller owns the surrounding transaction so the transition is atomic with
// the mission state change and any approval invalidation.
func (q *Queries) EndMissionSessions(ctx context.Context, missionID string, nowMS int64) (int64, error) {
	res, err := q.tx.ExecContext(ctx,
		`UPDATE sessions SET active=0, state='ended', rev=rev+1, updated_at=?
		 WHERE mission_id=? AND active=1`, nowMS, missionID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// InvalidatePendingGatesByMission invalidates every pending_human gate of a
// mission and returns the updated rows so the caller can append one
// gate.changed event per gate in the same transaction.
func (q *Queries) InvalidatePendingGatesByMission(ctx context.Context, missionID string, nowMS int64) ([]Gate, error) {
	gates, err := q.ListPendingGatesByMission(ctx, missionID)
	if err != nil {
		return nil, err
	}
	for i := range gates {
		g := gates[i]
		g.State = "invalidated"
		g.Rev++
		g.UpdatedAt = nowMS
		if err := q.SaveGate(ctx, g); err != nil {
			return nil, err
		}
		gates[i] = g
	}
	return gates, nil
}

// ReleaseMissionLeases releases every active write lease whose owner_session
// belongs to a session of the mission. Fence values are never reset, so a
// released lease cannot be revived by a stale owner.
func (q *Queries) ReleaseMissionLeases(ctx context.Context, missionID string) (int64, error) {
	res, err := q.tx.ExecContext(ctx,
		`UPDATE leases SET state='released', rev=rev+1
		 WHERE state='active'
		   AND owner_session IN (SELECT id FROM sessions WHERE mission_id=?)`, missionID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ListExclusiveArtifactObjectKeysByMission returns the distinct object keys
// referenced by this mission's artifacts and by no other mission. A shared
// content-addressed object must survive until its last referencing mission
// is deleted.
func (q *Queries) ListExclusiveArtifactObjectKeysByMission(ctx context.Context, missionID string) ([]string, error) {
	rows, err := q.tx.QueryContext(ctx,
		`SELECT DISTINCT a.object_key FROM artifacts a
		 WHERE a.mission_id=?
		   AND NOT EXISTS (
		     SELECT 1 FROM artifacts b
		     WHERE b.object_key = a.object_key AND b.mission_id <> ?
		   )
		 ORDER BY a.object_key`, missionID, missionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		out = append(out, key)
	}
	return out, rows.Err()
}

// DeleteMissionCascade removes every mission-owned row in the strict
// child-to-parent order required while PRAGMA foreign_keys = ON: gates,
// messages, artifacts, sessions, runs, ledger_entries, missions. Global
// events and device-operation receipts intentionally survive: the event log
// is append-only, and the receipt row is what makes msg_id replay safe.
func (q *Queries) DeleteMissionCascade(ctx context.Context, missionID string) error {
	steps := []struct {
		table string
		where string
	}{
		{"gates", "mission_id=?"},
		{"messages", "mission_id=?"},
		{"artifacts", "mission_id=?"},
		{"sessions", "mission_id=?"},
		{"runs", "mission_id=?"},
		{"ledger_entries", "mission_id=?"},
		{"missions", "id=?"},
	}
	for _, step := range steps {
		if _, err := q.tx.ExecContext(ctx,
			`DELETE FROM `+step.table+` WHERE `+step.where, missionID); err != nil {
			return fmt.Errorf("delete mission %s from %s: %w", missionID, step.table, err)
		}
	}
	return nil
}
