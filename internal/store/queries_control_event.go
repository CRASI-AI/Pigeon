// Control-state and event-log queries (Q1, Q10).
//
// Split mechanically from the baseline internal/store/queries.go (Wave 7c);
// SQL literals are byte-identical to baseline c0fa749.

package store

import (
	"context"
	"fmt"
)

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
