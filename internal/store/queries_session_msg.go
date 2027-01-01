// Session, message, and artifact queries (Q5, Q6, Q7); keeps sessionCols,
// scanSession, messageCols and scanMessage package-visible.
//
// Split mechanically from the baseline internal/store/queries.go (Wave 7c);
// SQL literals are byte-identical to baseline c0fa749.

package store

import (
	"context"
)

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

// GetLatestReportDoneMessage returns the newest report.done message for one
// mission session. Row insertion order breaks same-millisecond ties, so the
// observer's local-dispatch fingerprint check always compares only the newest
// completed turn.
func (q *Queries) GetLatestReportDoneMessage(ctx context.Context, missionID, sessionID string) (Message, error) {
	m, err := scanMessage(q.tx.QueryRowContext(ctx,
		`SELECT `+messageCols+` FROM messages
		 WHERE mission_id=? AND session_id=? AND kind='report.done'
		 ORDER BY created_at DESC, rowid DESC LIMIT 1`, missionID, sessionID))
	if err != nil {
		return Message{}, wrapNotFound(err)
	}
	return m, nil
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
