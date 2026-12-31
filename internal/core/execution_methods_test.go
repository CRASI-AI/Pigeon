package core

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

func seedCurrentEpochOperation(t *testing.T, env *testEnv, opID, runID string) {
	t.Helper()
	var epoch int64
	if err := env.st.Read(context.Background(), func(q *store.Queries) error {
		ctrl, err := q.GetControl(context.Background())
		if err != nil {
			return err
		}
		epoch = ctrl.Epoch
		return nil
	}); err != nil {
		t.Fatalf("read control state: %v", err)
	}
	seedDispatchOperation(t, env, opID, runID, epoch)
}

func newExecutionMethodEnv(t *testing.T) *testEnv {
	t.Helper()
	env := newTestEnv(t, nil, nil)
	dev, _ := pairTestDevice(t, env, "mac", "macos")
	if _, err := env.h.HandleDeviceCommand(context.Background(), dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_exec_methods_ws", Action: protocol.CommandUpsertWorkspace,
		ExpectedRev: 0, WorkspaceKey: env.mission.WorkspaceKey,
		WorkspacePrimaryPath: t.TempDir(),
	}); err != nil {
		t.Fatalf("upsert workspace: %v", err)
	}
	return env
}

func beginExecutionForMethodTest(t *testing.T, env *testEnv, runID, opID, slot string) (protocol.DispatchJob, protocol.ExecutionSession) {
	t.Helper()
	seedCurrentEpochOperation(t, env, opID, runID)
	job := protocol.DispatchJob{
		MissionID: env.mission.ID, RunID: runID, OperationID: opID, Slot: slot,
		ProviderKind: "engine-a", WorkspaceKey: env.mission.WorkspaceKey,
		Permission: "readonly", Prompt: "execution method test",
	}
	session, err := env.h.BeginExecution(context.Background(), job)
	if err != nil {
		t.Fatalf("BeginExecution(%s): %v", opID, err)
	}
	return job, session
}

func (e *testEnv) operationByID(t *testing.T, id string) store.Operation {
	t.Helper()
	var op store.Operation
	if err := e.st.Read(context.Background(), func(q *store.Queries) error {
		var err error
		op, err = q.GetOperationByID(context.Background(), id)
		return err
	}); err != nil {
		e.t.Fatalf("get operation %s: %v", id, err)
	}
	return op
}

func TestSetExecutionSessionNativeRefWritesIdempotentConflictsAndRejects(t *testing.T) {
	env := newExecutionMethodEnv(t)
	ctx := context.Background()
	fixed := time.Unix(1700000000, 0).UTC()
	env.h.now = func() time.Time { return fixed }

	_, sess1 := beginExecutionForMethodTest(t, env, env.run.ID, "op_native_one", "executor")
	before := getSession(t, env, sess1.SessionID)
	eventsBefore := len(eventsOfKind(env, "session.updated"))
	if err := env.h.SetExecutionSessionNativeRef(ctx, sess1.SessionID, "native-one"); err != nil {
		t.Fatalf("SetExecutionSessionNativeRef: %v", err)
	}
	updated := getSession(t, env, sess1.SessionID)
	if updated.NativeRef != "native-one" || updated.Rev != before.Rev+1 || updated.UpdatedAt != env.h.nowMS() {
		t.Fatalf("session after native ref = %+v, before=%+v", updated, before)
	}
	events := eventsOfKind(env, "session.updated")
	if len(events) != eventsBefore+1 {
		t.Fatalf("session.updated events = %d, want %d", len(events), eventsBefore+1)
	}
	ev := events[len(events)-1]
	if ev.EntityRef != sess1.SessionID || ev.EntityRev != updated.Rev || ev.MissionID != env.mission.ID {
		t.Fatalf("native ref session.updated event = %+v", ev)
	}
	projection := decodeProjection(t, ev)
	if projection["session_id"] != sess1.SessionID || projection["state"] != "running" {
		t.Fatalf("native ref session.updated projection = %v", projection)
	}

	// Writing the same reference again is a silent idempotent no-op.
	if err := env.h.SetExecutionSessionNativeRef(ctx, sess1.SessionID, "native-one"); err != nil {
		t.Fatalf("idempotent SetExecutionSessionNativeRef: %v", err)
	}
	if again := getSession(t, env, sess1.SessionID); again.Rev != updated.Rev || again.NativeRef != "native-one" {
		t.Fatalf("idempotent call changed session: %+v", again)
	}
	if got := len(eventsOfKind(env, "session.updated")); got != eventsBefore+1 {
		t.Fatalf("idempotent call appended session.updated events: %d, want %d", got, eventsBefore+1)
	}

	// A second generation for the same actor may not reuse the native ref.
	run2, err := env.h.CreateRun(ctx, CreateRunInput{MissionID: env.mission.ID})
	if err != nil {
		t.Fatalf("CreateRun for second generation: %v", err)
	}
	_, sess2 := beginExecutionForMethodTest(t, env, run2.ID, "op_native_two", "executor")
	if sess2.SessionID == sess1.SessionID {
		t.Fatalf("second generation reused session id %s", sess2.SessionID)
	}
	if err := env.h.SetExecutionSessionNativeRef(ctx, sess2.SessionID, "native-two"); err != nil {
		t.Fatalf("SetExecutionSessionNativeRef second generation: %v", err)
	}
	conflictBefore := getSession(t, env, sess1.SessionID)
	conflictEvents := len(eventsOfKind(env, "session.updated"))
	if err := env.h.SetExecutionSessionNativeRef(ctx, sess1.SessionID, "native-two"); leaseCode(err) != protocol.CodeIDConflict {
		t.Fatalf("duplicate native ref err=%v, want ID_CONFLICT", err)
	}
	afterConflict := getSession(t, env, sess1.SessionID)
	if afterConflict.NativeRef != "native-one" || afterConflict.Rev != conflictBefore.Rev {
		t.Fatalf("conflicting native ref mutated session: before=%+v after=%+v", conflictBefore, afterConflict)
	}
	if got := len(eventsOfKind(env, "session.updated")); got != conflictEvents {
		t.Fatalf("conflicting native ref appended session.updated events: %d, want %d", got, conflictEvents)
	}

	for _, tc := range []struct {
		name, sessionID, nativeRef string
	}{
		{"empty session", "", "native-x"},
		{"empty native ref", sess1.SessionID, ""},
		{"padded native ref", sess1.SessionID, " native-x "},
	} {
		if err := env.h.SetExecutionSessionNativeRef(ctx, tc.sessionID, tc.nativeRef); leaseCode(err) != protocol.CodeInvalidArgument {
			t.Fatalf("%s err=%v, want INVALID_ARGUMENT", tc.name, err)
		}
	}
	if err := env.h.SetExecutionSessionNativeRef(ctx, "ses_missing", "native-x"); leaseCode(err) != protocol.CodeNotFound {
		t.Fatalf("missing session err=%v, want NOT_FOUND", err)
	}
}

func TestFinishExecutionClearsActiveTurnSetsStateAndEmitsSessionUpdated(t *testing.T) {
	env := newExecutionMethodEnv(t)
	ctx := context.Background()
	fixed := time.Unix(1700000100, 0).UTC()
	env.h.now = func() time.Time { return fixed }

	_, sess := beginExecutionForMethodTest(t, env, env.run.ID, "op_finish_one", "executor")
	before := getSession(t, env, sess.SessionID)
	if before.ActiveTurnID == "" || before.State != "running" || !before.Active {
		t.Fatalf("session before FinishExecution = %+v", before)
	}
	eventsBefore := len(eventsOfKind(env, "session.updated"))
	if err := env.h.FinishExecution(ctx, protocol.ExecutionFinish{SessionID: sess.SessionID}); err != nil {
		t.Fatalf("FinishExecution: %v", err)
	}
	finished := getSession(t, env, sess.SessionID)
	if finished.ActiveTurnID != "" || finished.State != "idle" || !finished.Active ||
		finished.Rev != before.Rev+1 || finished.UpdatedAt != env.h.nowMS() {
		t.Fatalf("session after default FinishExecution = %+v, before=%+v", finished, before)
	}
	events := eventsOfKind(env, "session.updated")
	if len(events) != eventsBefore+1 {
		t.Fatalf("session.updated events after FinishExecution = %d, want %d", len(events), eventsBefore+1)
	}
	ev := events[len(events)-1]
	if ev.EntityRef != sess.SessionID || ev.EntityRev != finished.Rev || ev.MissionID != env.mission.ID {
		t.Fatalf("FinishExecution session.updated event = %+v", ev)
	}
	projection := decodeProjection(t, ev)
	if projection["session_id"] != sess.SessionID || projection["state"] != "idle" {
		t.Fatalf("FinishExecution session.updated projection = %v", projection)
	}
	if rev, ok := projection["rev"].(float64); !ok || int64(rev) != finished.Rev {
		t.Fatalf("FinishExecution projection rev = %v, want %d", projection["rev"], finished.Rev)
	}

	// An explicit state is persisted while the active turn stays cleared.
	if err := env.h.FinishExecution(ctx, protocol.ExecutionFinish{SessionID: sess.SessionID, State: "ready"}); err != nil {
		t.Fatalf("FinishExecution explicit state: %v", err)
	}
	explicit := getSession(t, env, sess.SessionID)
	if explicit.State != "ready" || explicit.ActiveTurnID != "" || explicit.Rev != finished.Rev+1 {
		t.Fatalf("session after explicit FinishExecution = %+v", explicit)
	}

	// A missing session is an idempotent no-op and emits no event.
	eventsBeforeMissing := len(eventsOfKind(env, "session.updated"))
	if err := env.h.FinishExecution(ctx, protocol.ExecutionFinish{SessionID: "ses_missing"}); err != nil {
		t.Fatalf("FinishExecution missing session: %v", err)
	}
	if got := len(eventsOfKind(env, "session.updated")); got != eventsBeforeMissing {
		t.Fatalf("missing-session FinishExecution appended events: %d, want %d", got, eventsBeforeMissing)
	}
	for _, sessionID := range []string{"", " bad"} {
		if err := env.h.FinishExecution(ctx, protocol.ExecutionFinish{SessionID: sessionID}); leaseCode(err) != protocol.CodeInvalidArgument {
			t.Fatalf("FinishExecution(%q) err=%v, want INVALID_ARGUMENT", sessionID, err)
		}
	}
}

func TestReportExecutionFailedPersistsOutcomeSessionAndOperationState(t *testing.T) {
	ctx := context.Background()

	t.Run("failure outcome clears turn and marks operation failed", func(t *testing.T) {
		env := newExecutionMethodEnv(t)
		job, sess := beginExecutionForMethodTest(t, env, env.run.ID, "op_failed_one", "executor")
		before := getSession(t, env, sess.SessionID)
		pushes := make(chan protocol.EventView, 4)
		env.h.SetPushEventHook(func(ev protocol.EventView) { pushes <- ev })

		if err := env.h.ReportExecutionFailed(ctx, protocol.RunFailedReport{
			MissionID: job.MissionID, RunID: job.RunID, OperationID: job.OperationID,
			SessionID: sess.SessionID, AuthorID: "executor", Code: "BOOM", Message: "构建失败",
		}); err != nil {
			t.Fatalf("ReportExecutionFailed: %v", err)
		}

		after := getSession(t, env, sess.SessionID)
		if after.ActiveTurnID != "" || after.State != "idle" || !after.Active || after.Rev != before.Rev+1 {
			t.Fatalf("session after failure report = %+v, before=%+v", after, before)
		}

		op := env.operationByID(t, job.OperationID)
		if op.State != "failed" {
			t.Fatalf("operation state after failure report = %q, want failed", op.State)
		}
		var result map[string]any
		if err := json.Unmarshal([]byte(op.ResultJSON), &result); err != nil {
			t.Fatalf("decode failed operation result: %v", err)
		}
		if result["state"] != "failed" || result["code"] != "BOOM" || result["run_id"] != job.RunID {
			t.Fatalf("failed operation result = %v", result)
		}

		var doneMessages []store.Message
		for _, message := range env.messages() {
			if message.Kind == "report.done" {
				doneMessages = append(doneMessages, message)
			}
		}
		if len(doneMessages) != 1 {
			t.Fatalf("report.done messages = %+v, want exactly 1", doneMessages)
		}
		done := doneMessages[0]
		var body struct {
			Kind        string   `json:"kind"`
			Outcome     string   `json:"outcome"`
			ArtifactIDs []string `json:"artifact_ids"`
		}
		if err := json.Unmarshal([]byte(done.BodyJSON), &body); err != nil {
			t.Fatalf("decode report.done body: %v", err)
		}
		if body.Kind != "done" || body.Outcome != "执行失败 [BOOM]：构建失败" || body.ArtifactIDs == nil || len(body.ArtifactIDs) != 0 {
			t.Fatalf("failure report.done body = %s", done.BodyJSON)
		}
		if done.RunID != job.RunID || done.SessionID != sess.SessionID || done.AuthorID != "executor" {
			t.Fatalf("failure report.done message = %+v", done)
		}

		foundEvent := false
		for _, ev := range eventsOfKind(env, "message.appended") {
			if ev.EntityRef != done.ID {
				continue
			}
			foundEvent = true
			projection := decodeProjection(t, ev)
			if projection["message_id"] != done.ID || projection["kind"] != "report.done" {
				t.Fatalf("failure message.appended projection = %v", projection)
			}
		}
		if !foundEvent {
			t.Fatalf("missing message.appended event for failure report.done %s", done.ID)
		}

		select {
		case ev := <-pushes:
			if ev.Kind != "report.done" || ev.MissionID != job.MissionID ||
				ev.EntityRef != done.ID || ev.EntityRev != 1 || ev.OpID == "" {
				t.Fatalf("failure push event = %+v", ev)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("failure report push event was not delivered")
		}
	})

	t.Run("default code and message", func(t *testing.T) {
		env := newExecutionMethodEnv(t)
		job, sess := beginExecutionForMethodTest(t, env, env.run.ID, "op_failed_default", "executor")
		if err := env.h.ReportExecutionFailed(ctx, protocol.RunFailedReport{
			MissionID: job.MissionID, RunID: job.RunID, OperationID: job.OperationID,
			SessionID: sess.SessionID, AuthorID: "executor",
		}); err != nil {
			t.Fatalf("ReportExecutionFailed defaults: %v", err)
		}
		var outcome string
		for _, message := range env.messages() {
			if message.Kind != "report.done" {
				continue
			}
			var body struct {
				Outcome string `json:"outcome"`
			}
			if err := json.Unmarshal([]byte(message.BodyJSON), &body); err != nil {
				t.Fatalf("decode report.done body: %v", err)
			}
			outcome = body.Outcome
		}
		if outcome != "执行失败 [RUN_FAILED]：执行器未提供具体失败原因" {
			t.Fatalf("default failure outcome = %q", outcome)
		}
		op := env.operationByID(t, job.OperationID)
		if op.State != "failed" {
			t.Fatalf("operation state = %q, want failed", op.State)
		}
		var result map[string]any
		if err := json.Unmarshal([]byte(op.ResultJSON), &result); err != nil {
			t.Fatalf("decode failed operation result: %v", err)
		}
		if result["code"] != "RUN_FAILED" || result["state"] != "failed" {
			t.Fatalf("default failed operation result = %v", result)
		}
	})

	t.Run("invalid arguments are rejected", func(t *testing.T) {
		env := newExecutionMethodEnv(t)
		for _, report := range []protocol.RunFailedReport{
			{MissionID: "", RunID: "run_x"},
			{MissionID: " ", RunID: "run_x"},
			{MissionID: env.mission.ID, RunID: ""},
			{MissionID: env.mission.ID, RunID: " run_x"},
		} {
			if err := env.h.ReportExecutionFailed(ctx, report); leaseCode(err) != protocol.CodeInvalidArgument {
				t.Fatalf("ReportExecutionFailed(%+v) err=%v, want INVALID_ARGUMENT", report, err)
			}
		}
		for _, message := range env.messages() {
			if message.Kind == "report.done" {
				t.Fatalf("invalid failure report appended report.done: %+v", message)
			}
		}
	})

	t.Run("stopped hub rejects failure report", func(t *testing.T) {
		env := newExecutionMethodEnv(t)
		job, sess := beginExecutionForMethodTest(t, env, env.run.ID, "op_failed_stopped", "executor")
		if _, err := env.h.Stop(ctx, "stop before failure report"); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		if err := env.h.ReportExecutionFailed(ctx, protocol.RunFailedReport{
			MissionID: job.MissionID, RunID: job.RunID, OperationID: job.OperationID,
			SessionID: sess.SessionID, AuthorID: "executor", Code: "BOOM", Message: "stopped",
		}); leaseCode(err) != protocol.CodeStopped {
			t.Fatalf("ReportExecutionFailed while stopped err=%v, want STOPPED", err)
		}
		for _, message := range env.messages() {
			if message.Kind == "report.done" {
				t.Fatalf("stopped hub appended report.done: %+v", message)
			}
		}
	})

	t.Run("archived mission rejects failure report", func(t *testing.T) {
		env := newExecutionMethodEnv(t)
		job, sess := beginExecutionForMethodTest(t, env, env.run.ID, "op_failed_archived", "executor")
		dev, _ := pairTestDevice(t, env, "mac", "macos")
		mission := env.storedMission()
		if _, err := env.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
			V: protocol.Version, MsgID: "cmd_failed_archive", Action: protocol.CommandArchiveMission,
			MissionID: env.mission.ID, ExpectedRev: mission.Rev,
		}); err != nil {
			t.Fatalf("archive mission: %v", err)
		}
		if err := env.h.ReportExecutionFailed(ctx, protocol.RunFailedReport{
			MissionID: job.MissionID, RunID: job.RunID, OperationID: job.OperationID,
			SessionID: sess.SessionID, AuthorID: "executor", Code: "BOOM", Message: "archived",
		}); leaseCode(err) != protocol.CodeDenied {
			t.Fatalf("ReportExecutionFailed on archived mission err=%v, want DENIED", err)
		}
		for _, message := range env.messages() {
			if message.Kind == "report.done" {
				t.Fatalf("archived mission appended report.done: %+v", message)
			}
		}
	})
}
