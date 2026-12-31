// Gate and operation queries (Q8, Q9).
//
// Split mechanically from the baseline internal/store/queries.go (Wave 7c);
// SQL literals are byte-identical to baseline c0fa749.

package store

import (
	"context"
)

// --- gates -----------------------------------------------------------------

const gateCols = `id, mission_id, run_id, owner_session, turn_id, kind, intent_key, subject_hash, payload_json, state, expires_at, decider_id, decision_json, COALESCE(consumed_op,''), rev, created_at, updated_at`

func scanGate(s scanner) (Gate, error) {
	var g Gate
	err := s.Scan(&g.ID, &g.MissionID, &g.RunID, &g.OwnerSession, &g.TurnID, &g.Kind, &g.IntentKey, &g.SubjectHash, &g.PayloadJSON,
		&g.State, &g.ExpiresAt, &g.DeciderID, &g.DecisionJSON, &g.ConsumedOp, &g.Rev, &g.CreatedAt, &g.UpdatedAt)
	return g, err
}

func (q *Queries) InsertGate(ctx context.Context, g Gate) error {
	var consumed any
	if g.ConsumedOp != "" {
		consumed = g.ConsumedOp
	}
	_, err := q.tx.ExecContext(ctx,
		`INSERT INTO gates(id,mission_id,run_id,owner_session,turn_id,kind,intent_key,subject_hash,payload_json,state,expires_at,decider_id,decision_json,consumed_op,rev,created_at,updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		g.ID, g.MissionID, g.RunID, g.OwnerSession, g.TurnID, g.Kind, g.IntentKey, g.SubjectHash, g.PayloadJSON,
		g.State, g.ExpiresAt, g.DeciderID, g.DecisionJSON, consumed, g.Rev, g.CreatedAt, g.UpdatedAt)
	return err
}

func (q *Queries) GetGate(ctx context.Context, id string) (Gate, error) {
	g, err := scanGate(q.tx.QueryRowContext(ctx, `SELECT `+gateCols+` FROM gates WHERE id = ?`, id))
	if err != nil {
		return Gate{}, wrapNotFound(err)
	}
	return g, nil
}

func (q *Queries) FindOpenGateByIntent(ctx context.Context, intentKey string) (Gate, error) {
	g, err := scanGate(q.tx.QueryRowContext(ctx,
		`SELECT `+gateCols+` FROM gates WHERE intent_key = ? AND state IN ('pending_human','approved') ORDER BY rowid DESC LIMIT 1`, intentKey))
	if err != nil {
		return Gate{}, wrapNotFound(err)
	}
	return g, nil
}

func (q *Queries) FindLatestGateByIntent(ctx context.Context, intentKey string) (Gate, error) {
	g, err := scanGate(q.tx.QueryRowContext(ctx,
		`SELECT `+gateCols+` FROM gates WHERE intent_key = ? ORDER BY rowid DESC LIMIT 1`, intentKey))
	if err != nil {
		return Gate{}, wrapNotFound(err)
	}
	return g, nil
}

func (q *Queries) SaveGate(ctx context.Context, g Gate) error {
	var consumed any
	if g.ConsumedOp != "" {
		consumed = g.ConsumedOp
	}
	_, err := q.tx.ExecContext(ctx,
		`UPDATE gates SET mission_id=?, run_id=?, owner_session=?, turn_id=?, kind=?, intent_key=?, subject_hash=?, payload_json=?, state=?, expires_at=?, decider_id=?, decision_json=?, consumed_op=?, rev=?, updated_at=? WHERE id=?`,
		g.MissionID, g.RunID, g.OwnerSession, g.TurnID, g.Kind, g.IntentKey, g.SubjectHash, g.PayloadJSON, g.State,
		g.ExpiresAt, g.DeciderID, g.DecisionJSON, consumed, g.Rev, g.UpdatedAt, g.ID)
	return err
}

func (q *Queries) ListExpiredPendingGates(ctx context.Context, nowMS int64) ([]Gate, error) {
	return q.listGates(ctx, `SELECT `+gateCols+` FROM gates WHERE state='pending_human' AND expires_at > 0 AND expires_at <= ? ORDER BY created_at`, nowMS)
}

func (q *Queries) ListOpenGates(ctx context.Context) ([]Gate, error) {
	return q.listGates(ctx, `SELECT `+gateCols+` FROM gates WHERE state IN ('pending_human','approved') ORDER BY created_at`)
}

func (q *Queries) ListPendingGatesByMission(ctx context.Context, missionID string) ([]Gate, error) {
	return q.listGates(ctx, `SELECT `+gateCols+` FROM gates WHERE mission_id=? AND state='pending_human' ORDER BY created_at`, missionID)
}

func (q *Queries) ListPendingGatesBySession(ctx context.Context, sessionID string) ([]Gate, error) {
	return q.listGates(ctx, `SELECT `+gateCols+` FROM gates WHERE owner_session=? AND state='pending_human' ORDER BY created_at`, sessionID)
}

func (q *Queries) ListGatesByMission(ctx context.Context, missionID string) ([]Gate, error) {
	return q.listGates(ctx, `SELECT `+gateCols+` FROM gates WHERE mission_id=? ORDER BY created_at`, missionID)
}

func (q *Queries) listGates(ctx context.Context, query string, args ...any) ([]Gate, error) {
	rows, err := q.tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Gate
	for rows.Next() {
		g, err := scanGate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// --- operations ------------------------------------------------------------

const opCols = `id, principal_id, msg_id, request_hash, kind, parent_id, run_id, session_id, turn_id, depth, epoch, payload_json, result_json, state, attempt, native_ref, rev, created_at, updated_at`

func scanOperation(s scanner) (Operation, error) {
	var o Operation
	err := s.Scan(&o.ID, &o.PrincipalID, &o.MsgID, &o.RequestHash, &o.Kind, &o.ParentID, &o.RunID, &o.SessionID, &o.TurnID,
		&o.Depth, &o.Epoch, &o.PayloadJSON, &o.ResultJSON, &o.State, &o.Attempt, &o.NativeRef, &o.Rev, &o.CreatedAt, &o.UpdatedAt)
	return o, err
}

func (q *Queries) InsertOperation(ctx context.Context, o Operation) error {
	_, err := q.tx.ExecContext(ctx,
		`INSERT INTO operations(id,principal_id,msg_id,request_hash,kind,parent_id,run_id,session_id,turn_id,depth,epoch,payload_json,result_json,state,attempt,native_ref,rev,created_at,updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		o.ID, o.PrincipalID, o.MsgID, o.RequestHash, o.Kind, o.ParentID, o.RunID, o.SessionID, o.TurnID, o.Depth, o.Epoch,
		o.PayloadJSON, o.ResultJSON, o.State, o.Attempt, o.NativeRef, o.Rev, o.CreatedAt, o.UpdatedAt)
	return err
}

func (q *Queries) GetOperationByMsg(ctx context.Context, principalID, msgID string) (Operation, error) {
	o, err := scanOperation(q.tx.QueryRowContext(ctx,
		`SELECT `+opCols+` FROM operations WHERE principal_id=? AND msg_id=?`, principalID, msgID))
	if err != nil {
		return Operation{}, wrapNotFound(err)
	}
	return o, nil
}

func (q *Queries) GetOperationByID(ctx context.Context, id string) (Operation, error) {
	o, err := scanOperation(q.tx.QueryRowContext(ctx, `SELECT `+opCols+` FROM operations WHERE id=?`, id))
	if err != nil {
		return Operation{}, wrapNotFound(err)
	}
	return o, nil
}

func (q *Queries) SaveOperation(ctx context.Context, o Operation) error {
	_, err := q.tx.ExecContext(ctx,
		`UPDATE operations SET run_id=?, session_id=?, turn_id=?, epoch=?, payload_json=?, result_json=?, state=?, attempt=?, native_ref=?, rev=?, updated_at=? WHERE id=?`,
		o.RunID, o.SessionID, o.TurnID, o.Epoch, o.PayloadJSON, o.ResultJSON, o.State, o.Attempt, o.NativeRef, o.Rev, o.UpdatedAt, o.ID)
	return err
}

func (q *Queries) ListQueuedHandoffsByRun(ctx context.Context, runID string) ([]Operation, error) {
	return q.listOperations(ctx,
		`SELECT `+opCols+` FROM operations WHERE run_id=? AND kind='handoff' AND state='queued' ORDER BY rowid`, runID)
}

func (q *Queries) ListOperationsByRun(ctx context.Context, runID string) ([]Operation, error) {
	return q.listOperations(ctx, `SELECT `+opCols+` FROM operations WHERE run_id=? ORDER BY rowid`, runID)
}

func (q *Queries) listOperations(ctx context.Context, query string, args ...any) ([]Operation, error) {
	rows, err := q.tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Operation
	for rows.Next() {
		o, err := scanOperation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func (q *Queries) CountTurnOperations(ctx context.Context, runID, turnID string) (int, error) {
	var n int
	err := q.tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM operations WHERE run_id=? AND turn_id=? AND kind IN ('report','ask_human','handoff')`,
		runID, turnID).Scan(&n)
	return n, err
}

// CancelPendingProposals invalidates queued/held handoff proposals at Stop.
// It returns the number of operations changed.
func (q *Queries) CancelPendingProposals(ctx context.Context, nowMS int64) (int64, error) {
	res, err := q.tx.ExecContext(ctx,
		`UPDATE operations SET state='cancelled', rev=rev+1, updated_at=? WHERE state IN ('queued','held')`, nowMS)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
