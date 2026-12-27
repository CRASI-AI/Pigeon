package store

import (
	"context"
	"database/sql"
	"fmt"
)

// Queries is the DAO bound to one short SQLite transaction.
type Queries struct {
	tx *sql.Tx
}

type scanner interface {
	Scan(dest ...any) error
}

// --- control_state ---------------------------------------------------------

func (q *Queries) GetControl(ctx context.Context) (ControlState, error) {
	var c ControlState
	var stopped int
	err := q.tx.QueryRowContext(ctx,
		`SELECT stream_id, epoch, stopped, rev FROM control_state WHERE singleton = 1`).
		Scan(&c.StreamID, &c.Epoch, &stopped, &c.Rev)
	if err != nil {
		return c, wrapNotFound(err)
	}
	c.Stopped = stopped != 0
	return c, nil
}

func (q *Queries) SaveControl(ctx context.Context, c ControlState) error {
	stopped := 0
	if c.Stopped {
		stopped = 1
	}
	res, err := q.tx.ExecContext(ctx,
		`UPDATE control_state SET stream_id = ?, epoch = ?, stopped = ?, rev = ? WHERE singleton = 1`,
		c.StreamID, c.Epoch, stopped, c.Rev)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n != 1 {
		return fmt.Errorf("control_state update affected %d rows", n)
	}
	return nil
}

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

// --- sessions --------------------------------------------------------------

const sessionCols = `id, mission_id, slot, generation, active, actor_id, binding_ref, native_ref, state, run_id, active_turn_id, rev, updated_at`

func scanSession(s scanner) (Session, error) {
	var x Session
	var active int
	err := s.Scan(&x.ID, &x.MissionID, &x.Slot, &x.Generation, &active, &x.ActorID, &x.BindingRef, &x.NativeRef, &x.State, &x.RunID, &x.ActiveTurnID, &x.Rev, &x.UpdatedAt)
	x.Active = active != 0
	return x, err
}

func (q *Queries) InsertSession(ctx context.Context, s Session) error {
	active := 0
	if s.Active {
		active = 1
	}
	_, err := q.tx.ExecContext(ctx,
		`INSERT INTO sessions(id,mission_id,slot,generation,active,actor_id,binding_ref,native_ref,state,run_id,active_turn_id,rev,updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		s.ID, s.MissionID, s.Slot, s.Generation, active, s.ActorID, s.BindingRef, s.NativeRef, s.State, s.RunID, s.ActiveTurnID, s.Rev, s.UpdatedAt)
	return err
}

func (q *Queries) GetSession(ctx context.Context, id string) (Session, error) {
	s, err := scanSession(q.tx.QueryRowContext(ctx, `SELECT `+sessionCols+` FROM sessions WHERE id = ?`, id))
	if err != nil {
		return Session{}, wrapNotFound(err)
	}
	return s, nil
}

func (q *Queries) NextSessionGeneration(ctx context.Context, missionID, slot string) (int64, error) {
	var n int64
	err := q.tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(generation),0)+1 FROM sessions WHERE mission_id=? AND slot=?`, missionID, slot).Scan(&n)
	return n, err
}

func (q *Queries) DeactivateSlotSessions(ctx context.Context, missionID, slot string, nowMS int64) error {
	_, err := q.tx.ExecContext(ctx,
		`UPDATE sessions SET active=0, rev=rev+1, updated_at=? WHERE mission_id=? AND slot=? AND active=1`, nowMS, missionID, slot)
	return err
}

func (q *Queries) SaveSession(ctx context.Context, s Session) error {
	active := 0
	if s.Active {
		active = 1
	}
	_, err := q.tx.ExecContext(ctx,
		`UPDATE sessions SET active=?, actor_id=?, binding_ref=?, native_ref=?, state=?, run_id=?, active_turn_id=?, rev=?, updated_at=? WHERE id=?`,
		active, s.ActorID, s.BindingRef, s.NativeRef, s.State, s.RunID, s.ActiveTurnID, s.Rev, s.UpdatedAt, s.ID)
	return err
}

// GetSessionByActorNative resolves the single historical session row that owns
// a native reference for an execution actor. The partial unique index permits
// any number of rows with an empty native_ref, but at most one non-empty row.
func (q *Queries) GetSessionByActorNative(ctx context.Context, actorID, nativeRef string) (Session, error) {
	if nativeRef == "" {
		return Session{}, ErrNotFound
	}
	s, err := scanSession(q.tx.QueryRowContext(ctx,
		`SELECT `+sessionCols+` FROM sessions WHERE actor_id=? AND native_ref=?`, actorID, nativeRef))
	if err != nil {
		return Session{}, wrapNotFound(err)
	}
	return s, nil
}

// --- messages --------------------------------------------------------------

const messageCols = `id, mission_id, run_id, session_id, turn_id, author_id, kind, body_json, entity_ref, reply_to, op_id, created_at`

func scanMessage(s scanner) (Message, error) {
	var m Message
	err := s.Scan(&m.ID, &m.MissionID, &m.RunID, &m.SessionID, &m.TurnID, &m.AuthorID, &m.Kind, &m.BodyJSON, &m.EntityRef, &m.ReplyTo, &m.OpID, &m.CreatedAt)
	return m, err
}

func (q *Queries) InsertMessage(ctx context.Context, m Message) error {
	_, err := q.tx.ExecContext(ctx,
		`INSERT INTO messages(id,mission_id,run_id,session_id,turn_id,author_id,kind,body_json,entity_ref,reply_to,op_id,created_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		m.ID, m.MissionID, m.RunID, m.SessionID, m.TurnID, m.AuthorID, m.Kind, m.BodyJSON, m.EntityRef, m.ReplyTo, m.OpID, m.CreatedAt)
	return err
}

func (q *Queries) GetMessage(ctx context.Context, id string) (Message, error) {
	m, err := scanMessage(q.tx.QueryRowContext(ctx, `SELECT `+messageCols+` FROM messages WHERE id = ?`, id))
	if err != nil {
		return Message{}, wrapNotFound(err)
	}
	return m, nil
}

func (q *Queries) ListMessagesByMission(ctx context.Context, missionID string) ([]Message, error) {
	rows, err := q.tx.QueryContext(ctx, `SELECT `+messageCols+` FROM messages WHERE mission_id=? ORDER BY created_at, id`, missionID)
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

// --- artifacts -------------------------------------------------------------

const artifactCols = `id, mission_id, digest, bytes, media_type, object_key, source_path, baseline_ref, created_at`

func scanArtifact(s scanner) (Artifact, error) {
	var a Artifact
	err := s.Scan(&a.ID, &a.MissionID, &a.Digest, &a.Bytes, &a.MediaType, &a.ObjectKey, &a.SourcePath, &a.BaselineRef, &a.CreatedAt)
	return a, err
}

func (q *Queries) InsertArtifact(ctx context.Context, a Artifact) error {
	_, err := q.tx.ExecContext(ctx,
		`INSERT INTO artifacts(id,mission_id,digest,bytes,media_type,object_key,source_path,baseline_ref,created_at)
		 VALUES (?,?,?,?,?,?,?,?,?)`,
		a.ID, a.MissionID, a.Digest, a.Bytes, a.MediaType, a.ObjectKey, a.SourcePath, a.BaselineRef, a.CreatedAt)
	return err
}

func (q *Queries) GetArtifact(ctx context.Context, id string) (Artifact, error) {
	a, err := scanArtifact(q.tx.QueryRowContext(ctx, `SELECT `+artifactCols+` FROM artifacts WHERE id = ?`, id))
	if err != nil {
		return Artifact{}, wrapNotFound(err)
	}
	return a, nil
}

func (q *Queries) FindArtifactByDigest(ctx context.Context, missionID, digest string) (Artifact, error) {
	a, err := scanArtifact(q.tx.QueryRowContext(ctx,
		`SELECT `+artifactCols+` FROM artifacts WHERE mission_id=? AND digest=?`, missionID, digest))
	if err != nil {
		return Artifact{}, wrapNotFound(err)
	}
	return a, nil
}

func (q *Queries) ListArtifactsByMission(ctx context.Context, missionID string) ([]Artifact, error) {
	rows, err := q.tx.QueryContext(ctx, `SELECT `+artifactCols+` FROM artifacts WHERE mission_id=? ORDER BY created_at, id`, missionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Artifact
	for rows.Next() {
		a, err := scanArtifact(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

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
		`UPDATE operations SET payload_json=?, result_json=?, state=?, attempt=?, native_ref=?, rev=?, updated_at=? WHERE id=?`,
		o.PayloadJSON, o.ResultJSON, o.State, o.Attempt, o.NativeRef, o.Rev, o.UpdatedAt, o.ID)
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

// --- events ----------------------------------------------------------------

func (q *Queries) AppendEvent(ctx context.Context, e *Event) error {
	res, err := q.tx.ExecContext(ctx,
		`INSERT INTO events(mission_id, kind, entity_ref, entity_rev, op_id, projection_json, at) VALUES (?,?,?,?,?,?,?)`,
		e.MissionID, e.Kind, e.EntityRef, e.EntityRev, e.OpID, e.ProjectionJSON, e.At)
	if err != nil {
		return err
	}
	seq, err := res.LastInsertId()
	if err != nil {
		return err
	}
	e.Seq = seq
	return nil
}

func (q *Queries) ListEvents(ctx context.Context, after int64, limit int) ([]Event, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	rows, err := q.tx.QueryContext(ctx,
		`SELECT seq, mission_id, kind, entity_ref, entity_rev, op_id, projection_json, at FROM events WHERE seq > ? ORDER BY seq LIMIT ?`,
		after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.Seq, &e.MissionID, &e.Kind, &e.EntityRef, &e.EntityRev, &e.OpID, &e.ProjectionJSON, &e.At); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (q *Queries) HighWater(ctx context.Context) (int64, error) {
	var n int64
	err := q.tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq),0) FROM events`).Scan(&n)
	return n, err
}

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
