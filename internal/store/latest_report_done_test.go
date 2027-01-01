package store

import (
	"context"
	"errors"
	"testing"
)

func TestGetLatestReportDoneMessageUsesInsertionOrderKindAndSessionScope(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	now := WallClock()
	if err := st.Write(ctx, func(q *Queries) error {
		missions := []Mission{
			{
				ID: "mis_latest", Title: "latest", WorkspaceKey: "w", TemplateRef: "core/0.1",
				State: "active", Rev: 1, CreatedAt: now, UpdatedAt: now,
			},
			{
				ID: "mis_other", Title: "other", WorkspaceKey: "w", TemplateRef: "core/0.1",
				State: "active", Rev: 1, CreatedAt: now, UpdatedAt: now,
			},
		}
		for _, mission := range missions {
			if err := q.InsertMission(ctx, mission); err != nil {
				return err
			}
		}
		messages := []Message{
			{
				ID: "msg_z_old", MissionID: "mis_latest", SessionID: "ses_a", AuthorID: "executor",
				Kind: "report.done", BodyJSON: `{"outcome":"old"}`, OpID: "op_old", CreatedAt: 100,
			},
			{
				ID: "msg_other_session", MissionID: "mis_latest", SessionID: "ses_b", AuthorID: "executor",
				Kind: "report.done", BodyJSON: `{"outcome":"other"}`, OpID: "op_other", CreatedAt: 200,
			},
			{
				ID: "msg_progress", MissionID: "mis_latest", SessionID: "ses_a", AuthorID: "executor",
				Kind: "report.progress", BodyJSON: `{"text":"progress"}`, OpID: "op_progress", CreatedAt: 300,
			},
			{
				ID: "msg_other_mission", MissionID: "mis_other", SessionID: "ses_a", AuthorID: "executor",
				Kind: "report.done", BodyJSON: `{"outcome":"other mission"}`, OpID: "op_other_mission", CreatedAt: 500,
			},
			{
				// Same timestamp as msg_z_old and a lexicographically smaller id:
				// insertion order must still select this newest report.done.
				ID: "msg_a_new", MissionID: "mis_latest", SessionID: "ses_a", AuthorID: "executor",
				Kind: "report.done", BodyJSON: `{"outcome":"new"}`, OpID: "op_new", CreatedAt: 100,
			},
		}
		for _, message := range messages {
			if err := q.InsertMessage(ctx, message); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("seed latest message fixture: %v", err)
	}

	if err := st.Read(ctx, func(q *Queries) error {
		got, err := q.GetLatestReportDoneMessage(ctx, "mis_latest", "ses_a")
		if err != nil {
			return err
		}
		if got.ID != "msg_a_new" || got.Kind != "report.done" || got.SessionID != "ses_a" {
			t.Fatalf("latest report.done = %+v, want msg_a_new in ses_a", got)
		}
		if _, err := q.GetLatestReportDoneMessage(ctx, "mis_latest", "ses_missing"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("missing session query err = %v, want ErrNotFound", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("query latest report.done: %v", err)
	}
}
