package store

import (
	"context"
	"testing"
)

// TestSaveOperationPersistsExecutionBoundaryAndPreservesOtherColumns guards
// the Wave 7f-1 contract: BeginExecution persists the turn and session on the
// dispatch operation through SaveOperation, and saving a loaded operation must
// never clear unrelated columns.
func TestSaveOperationPersistsExecutionBoundaryAndPreservesOtherColumns(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	if err := st.Write(ctx, func(q *Queries) error {
		if err := q.InsertOperation(ctx, Operation{
			ID: "op_save_boundary", PrincipalID: "device:dev_a", MsgID: "dispatch:m1",
			RequestHash: "hash-1", Kind: "dispatch", ParentID: "op_parent", RunID: "run_one",
			SessionID: "", TurnID: "", Depth: 2, Epoch: 1, PayloadJSON: `{"slot":"executor"}`,
			ResultJSON: `{"state":"queued"}`, State: "queued", Attempt: 3, NativeRef: "native-1",
			Rev: 1, CreatedAt: 100, UpdatedAt: 100,
		}); err != nil {
			return err
		}
		return q.InsertOperation(ctx, Operation{
			ID: "op_save_other", PrincipalID: "device:dev_b", MsgID: "dispatch:m2",
			RequestHash: "hash-2", Kind: "dispatch", RunID: "run_two", Epoch: 1,
			PayloadJSON: "{}", ResultJSON: "{}", State: "queued", Rev: 1, CreatedAt: 100, UpdatedAt: 100,
		})
	}); err != nil {
		t.Fatalf("insert operations: %v", err)
	}

	var loaded Operation
	if err := st.Read(ctx, func(q *Queries) error {
		var err error
		loaded, err = q.GetOperationByID(ctx, "op_save_boundary")
		return err
	}); err != nil {
		t.Fatalf("load operation: %v", err)
	}

	// Simulate BeginExecution persisting the execution boundary on the loaded
	// operation while keeping every other field as loaded.
	loaded.RunID = "run_two"
	loaded.SessionID = "ses_a7f1"
	loaded.TurnID = "trn_a7f1"
	loaded.Epoch = 2
	loaded.PayloadJSON = `{"slot":"executor","workspace_scope_digest":"wsscope:v1:abc"}`
	loaded.ResultJSON = `{"state":"running","session_id":"ses_a7f1","turn_id":"trn_a7f1"}`
	loaded.State = "running"
	loaded.Rev = 2
	loaded.UpdatedAt = 200
	if err := st.Write(ctx, func(q *Queries) error { return q.SaveOperation(ctx, loaded) }); err != nil {
		t.Fatalf("SaveOperation: %v", err)
	}

	var saved Operation
	if err := st.Read(ctx, func(q *Queries) error {
		var err error
		saved, err = q.GetOperationByID(ctx, "op_save_boundary")
		return err
	}); err != nil {
		t.Fatalf("reload operation: %v", err)
	}
	if saved.RunID != "run_two" || saved.SessionID != "ses_a7f1" || saved.TurnID != "trn_a7f1" || saved.Epoch != 2 {
		t.Fatalf("execution boundary columns were not persisted: %+v", saved)
	}
	if saved.PayloadJSON != loaded.PayloadJSON || saved.ResultJSON != loaded.ResultJSON ||
		saved.State != "running" || saved.Rev != 2 || saved.UpdatedAt != 200 {
		t.Fatalf("saved mutable columns = %+v, want %+v", saved, loaded)
	}
	if saved.PrincipalID != "device:dev_a" || saved.MsgID != "dispatch:m1" ||
		saved.RequestHash != "hash-1" || saved.Kind != "dispatch" || saved.ParentID != "op_parent" ||
		saved.Depth != 2 || saved.Attempt != 3 || saved.NativeRef != "native-1" ||
		saved.CreatedAt != 100 {
		t.Fatalf("SaveOperation cleared unrelated columns: %+v", saved)
	}

	var other Operation
	if err := st.Read(ctx, func(q *Queries) error {
		var err error
		other, err = q.GetOperationByID(ctx, "op_save_other")
		return err
	}); err != nil {
		t.Fatalf("reload other operation: %v", err)
	}
	if other.State != "queued" || other.SessionID != "" || other.TurnID != "" ||
		other.RunID != "run_two" || other.Epoch != 1 || other.Rev != 1 {
		t.Fatalf("saving one operation mutated another: %+v", other)
	}
}
