package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

func leaseCode(err error) string {
	var pe *protocol.Error
	if errors.As(err, &pe) {
		return pe.Code
	}
	return ""
}

func TestLeaseFenceMonotonicOwnershipExpiryAndRelease(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	ctx := context.Background()
	at2, err := env.h.AttachObserve(ctx, AttachObserveInput{
		MissionID: env.mission.ID, RunID: env.run.ID, Slot: "reviewer", ActorID: "actor-review",
	})
	if err != nil {
		t.Fatalf("second slot attach: %v", err)
	}
	w := "repo:test"
	l1, err := env.h.AcquireLease(ctx, w, env.attach.SessionID, env.attach.TurnID, time.Minute)
	if err != nil || l1.Fence != 1 {
		t.Fatalf("first grant: %+v err=%v", l1, err)
	}
	same, err := env.h.AcquireLease(ctx, w, env.attach.SessionID, env.attach.TurnID, time.Minute)
	if err != nil || same.Fence != l1.Fence || same.Rev <= l1.Rev {
		t.Fatalf("same-owner renewal should keep fence: %+v err=%v", same, err)
	}
	if _, err := env.h.AcquireLease(ctx, w, at2.SessionID, at2.TurnID, time.Minute); leaseCode(err) != protocol.CodeLeaseBusy {
		t.Fatalf("contending writer err=%v, want LEASE_BUSY", err)
	}
	if err := env.h.CheckLease(ctx, w, env.attach.SessionID, env.attach.TurnID, l1.Fence); err != nil {
		t.Fatalf("live lease check: %v", err)
	}
	if err := env.h.ReleaseLease(ctx, w, at2.SessionID, at2.TurnID, l1.Fence); leaseCode(err) != protocol.CodeLeaseStale {
		t.Fatalf("wrong-owner release err=%v", err)
	}
	if err := env.h.ReleaseLease(ctx, w, env.attach.SessionID, env.attach.TurnID, l1.Fence); err != nil {
		t.Fatalf("release first: %v", err)
	}
	if err := env.h.CheckLease(ctx, w, env.attach.SessionID, env.attach.TurnID, l1.Fence); leaseCode(err) != protocol.CodeLeaseStale {
		t.Fatalf("check after release err=%v", err)
	}
	l2, err := env.h.AcquireLease(ctx, w, at2.SessionID, at2.TurnID, 20*time.Millisecond)
	if err != nil || l2.Fence != l1.Fence+1 {
		t.Fatalf("second grant fence=%d want %d err=%v", l2.Fence, l1.Fence+1, err)
	}
	if err := env.h.CheckLease(ctx, w, env.attach.SessionID, env.attach.TurnID, l1.Fence); leaseCode(err) != protocol.CodeLeaseStale {
		t.Fatalf("old fence check err=%v", err)
	}
	if err := env.h.ReleaseLease(ctx, w, at2.SessionID, at2.TurnID, l2.Fence); err != nil {
		t.Fatalf("release second: %v", err)
	}
	l3, err := env.h.AcquireLease(ctx, w, env.attach.SessionID, env.attach.TurnID, 20*time.Millisecond)
	if err != nil || l3.Fence != l2.Fence+1 {
		t.Fatalf("third grant: %+v err=%v", l3, err)
	}
	// Expiry alone denies the old writer; a later new owner receives the next fence.
	time.Sleep(60 * time.Millisecond)
	if err := env.h.CheckLease(ctx, w, env.attach.SessionID, env.attach.TurnID, l3.Fence); leaseCode(err) != protocol.CodeLeaseExpired {
		t.Fatalf("expired lease check err=%v", err)
	}
	l4, err := env.h.AcquireLease(ctx, w, at2.SessionID, at2.TurnID, time.Minute)
	if err != nil || l4.Fence != l3.Fence+1 {
		t.Fatalf("post-expiry grant fence=%d want %d err=%v", l4.Fence, l3.Fence+1, err)
	}
}

func TestBeginExecutionRejectsLiveLeaseWithoutDeactivatingOwner(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	ctx := context.Background()
	dev, _ := pairTestDevice(t, env, "mac", "macos")
	primary := t.TempDir()
	if _, err := env.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_begin_exec_ws", Action: protocol.CommandUpsertWorkspace,
		ExpectedRev: 0, WorkspaceKey: env.mission.WorkspaceKey,
		WorkspacePrimaryPath: primary,
	}); err != nil {
		t.Fatalf("upsert workspace: %v", err)
	}
	job1 := protocol.DispatchJob{
		MissionID: env.mission.ID, RunID: env.run.ID, OperationID: "op_write_one",
		Slot: "executor", WorkspaceKey: env.mission.WorkspaceKey,
		Permission: "workspace", Prompt: "write one",
	}
	session1, err := env.h.BeginExecution(ctx, job1)
	if err != nil {
		t.Fatalf("first BeginExecution: %v", err)
	}
	lease1, err := env.h.AcquireWorkspaceLease(ctx, job1.WorkspaceKey,
		session1.SessionID, session1.TurnID, time.Minute.Milliseconds())
	if err != nil {
		t.Fatalf("first lease: %v", err)
	}
	before := getSession(t, env, session1.SessionID)
	if !before.Active || before.State != "running" {
		t.Fatalf("session before contention = %+v", before)
	}
	run2, err := env.h.CreateRun(ctx, CreateRunInput{MissionID: env.mission.ID})
	if err != nil {
		t.Fatalf("create second run: %v", err)
	}
	job2 := job1
	job2.RunID, job2.OperationID, job2.Prompt = run2.ID, "op_write_two", "write two"

	if _, err := env.h.BeginExecution(ctx, job2); leaseCode(err) != protocol.CodeLeaseBusy {
		t.Fatalf("contending BeginExecution err=%v, want LEASE_BUSY", err)
	}
	after := getSession(t, env, session1.SessionID)
	if !after.Active || after.ActiveTurnID != before.ActiveTurnID ||
		after.State != before.State || after.RunID != before.RunID ||
		after.Rev != before.Rev {
		t.Fatalf("live session changed after rejected BeginExecution: before=%+v after=%+v", before, after)
	}
	if renewed, err := env.h.AcquireWorkspaceLease(ctx, job1.WorkspaceKey,
		session1.SessionID, session1.TurnID, time.Minute.Milliseconds()); err != nil ||
		renewed.Fence != lease1.Fence {
		t.Fatalf("lease renewal after rejected BeginExecution = %+v err=%v", renewed, err)
	}
	if err := env.h.CheckLease(ctx, job1.WorkspaceKey, session1.SessionID,
		session1.TurnID, lease1.Fence); err != nil {
		t.Fatalf("live lease check after rejected BeginExecution: %v", err)
	}
	var sessions []store.Session
	if err := env.st.Read(ctx, func(q *store.Queries) error {
		var e error
		sessions, e = q.ListSessionsByMission(ctx, env.mission.ID)
		return e
	}); err != nil {
		t.Fatal(err)
	}
	activeSessions := 0
	for _, session := range sessions {
		if session.Active {
			activeSessions++
			if session.ID != session1.SessionID {
				t.Fatalf("unexpected active session after rejected BeginExecution: %+v", sessions)
			}
		}
	}
	if activeSessions != 1 {
		t.Fatalf("sessions after rejected BeginExecution = %+v", sessions)
	}

	if err := env.h.ReleaseWorkspaceLease(ctx, job1.WorkspaceKey,
		session1.SessionID, session1.TurnID, lease1.Fence); err != nil {
		t.Fatalf("release lease: %v", err)
	}
	session2, err := env.h.BeginExecution(ctx, job2)
	if err != nil {
		t.Fatalf("BeginExecution after lease release: %v", err)
	}
	if session2.SessionID == session1.SessionID || !getSession(t, env, session2.SessionID).Active {
		t.Fatalf("new generation was not created after release: %+v", session2)
	}
	if old := getSession(t, env, session1.SessionID); old.Active {
		t.Fatalf("old session stayed active after a legitimate new generation: %+v", old)
	}
}

func TestKillSwitchPersistsInvalidatesAndRearm(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	ctx := context.Background()

	_, artifactID := env.reportArtifact("kill.txt", []byte("kill-switch artifact"))
	hr := env.call(protocol.ToolHandoff, handoffBody(artifactID))
	if hr.Status != protocol.StatusQueued {
		t.Fatalf("handoff before kill: %+v", hr)
	}
	a1 := env.call(protocol.ToolAskHuman, map[string]any{
		"kind": "plan", "question": "approve plan one?", "proposal_ref": "plan-one",
		"options": []string{"yes", "no"}, "wait_ms": 0,
	})
	g1ID, _, _ := gateResult(t, a1)
	g1 := env.gate(g1ID)
	if _, err := env.h.Decide(ctx, DecideInput{GateID: g1.ID, ExpectedRev: g1.Rev, Subject: g1.SubjectHash, Decision: "approve"}); err != nil {
		t.Fatalf("approve gate one: %v", err)
	}
	lease1, err := env.h.AcquireLease(ctx, "repo:test", env.attach.SessionID, env.attach.TurnID, time.Minute)
	if err != nil {
		t.Fatalf("lease before kill: %v", err)
	}
	a2 := env.call(protocol.ToolAskHuman, map[string]any{
		"kind": "question", "question": "leave this pending?", "options": []string{"yes"}, "wait_ms": 0,
	})
	g2ID, _, _ := gateResult(t, a2)

	oldEpoch := env.attach.Epoch
	stop, err := env.h.Stop(ctx, "unit-test kill")
	if err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if !stop.Stopped || stop.Epoch != oldEpoch+1 {
		t.Fatalf("Stop view=%+v, old epoch=%d", stop, oldEpoch)
	}
	stopAgain, err := env.h.Stop(ctx, "repeat")
	if err != nil || !stopAgain.Stopped || stopAgain.Epoch != stop.Epoch || stopAgain.Rev != stop.Rev {
		t.Fatalf("repeated Stop must be idempotent: %+v err=%v", stopAgain, err)
	}
	// Both the approved-but-unconsumed gate and the pending gate are invalidated.
	for _, id := range []string{g1ID, g2ID} {
		g := env.gate(id)
		if g.State != "invalidated" {
			t.Fatalf("gate %s after kill = %q, want invalidated", id, g.State)
		}
	}
	var leaseAfter store.Lease
	if err := env.st.Read(ctx, func(q *store.Queries) error {
		var e error
		leaseAfter, e = q.GetLease(ctx, "repo:test")
		return e
	}); err != nil {
		t.Fatal(err)
	}
	if leaseAfter.State != "invalidated" {
		t.Fatalf("lease after kill state=%q", leaseAfter.State)
	}
	cancelled := false
	for _, op := range env.operations() {
		if op.Kind == protocol.ToolHandoff && op.State == "cancelled" {
			cancelled = true
		}
	}
	if !cancelled {
		t.Fatal("queued handoff operation was not cancelled by Stop")
	}
	// Old tokens are immediately denied with STOPPED.
	denied := env.call(protocol.ToolReport, map[string]any{"kind": "progress", "phase": "x", "text": "after stop"})
	requireCode(t, denied, protocol.CodeStopped)
	if _, err := env.h.Rearm(ctx, oldEpoch); leaseCode(err) != protocol.CodeStaleEpoch {
		t.Fatalf("rearm with old epoch err=%v", err)
	}
	if c, _ := env.h.ControlState(ctx); !c.Stopped {
		t.Fatal("failed rearm cleared stopped state")
	}
	rearm, err := env.h.Rearm(ctx, stop.Epoch)
	if err != nil || rearm.Stopped || rearm.Epoch != stop.Epoch {
		t.Fatalf("rearm: %+v err=%v", rearm, err)
	}
	// The old token remains revoked after rearm; a fresh generation is required.
	requireCode(t, env.call(protocol.ToolReport, map[string]any{"kind": "progress", "phase": "x", "text": "old token after rearm"}), protocol.CodeStaleEpoch)

	at2, err := env.h.AttachObserve(ctx, AttachObserveInput{
		MissionID: env.mission.ID, RunID: env.run.ID, Slot: "executor", ActorID: "actor-test",
	})
	if err != nil {
		t.Fatalf("attach after rearm: %v", err)
	}
	// Old gates are not revived for the new session generation.
	oldGate := env.callOn(at2, protocol.ToolGateWait, map[string]any{"gate_id": g1ID, "wait_ms": 0})
	requireCode(t, oldGate, protocol.CodeNotFound)
	l2, err := env.h.AcquireLease(ctx, "repo:test", at2.SessionID, at2.TurnID, time.Minute)
	if err != nil || l2.Fence != lease1.Fence+1 {
		t.Fatalf("lease fence after rearm=%d want %d err=%v", l2.Fence, lease1.Fence+1, err)
	}
	if err := env.h.CheckLease(ctx, "repo:test", env.attach.SessionID, env.attach.TurnID, lease1.Fence); leaseCode(err) != protocol.CodeLeaseStale {
		t.Fatalf("old fence after rearm err=%v", err)
	}
	if err := env.h.CheckLease(ctx, "repo:test", at2.SessionID, at2.TurnID, l2.Fence); err != nil {
		t.Fatalf("new lease after rearm: %v", err)
	}

	// A second kill persists stopped=true. Close and reopen the DB/Hub; there
	// must be no automatic recovery or token restoration.
	stop2, err := env.h.Stop(ctx, "persist stopped")
	if err != nil {
		t.Fatalf("second Stop: %v", err)
	}
	attach2Token := at2.Token
	if err := env.st.Close(); err != nil {
		t.Fatal(err)
	}
	st2, err := store.Open(ctx, env.dbPath)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer st2.Close()
	h2, err := NewHub(st2, Options{StagingDir: env.staging, ObjectsDir: env.objects})
	if err != nil {
		t.Fatalf("reopen hub: %v", err)
	}
	c2, err := h2.ControlState(ctx)
	if err != nil || !c2.Stopped || c2.Epoch != stop2.Epoch {
		t.Fatalf("after restart control=%+v err=%v; want stopped epoch=%d", c2, err, stop2.Epoch)
	}
	if _, err := h2.AttachObserve(ctx, AttachObserveInput{
		MissionID: env.mission.ID, RunID: env.run.ID, Slot: "reviewer", ActorID: "new-after-restart",
	}); leaseCode(err) != protocol.CodeStopped {
		t.Fatalf("attach while restarted-stopped err=%v", err)
	}
	if _, err := h2.Rearm(ctx, stop2.Epoch-1); leaseCode(err) != protocol.CodeStaleEpoch {
		t.Fatalf("restart wrong-epoch rearm err=%v", err)
	}
	if _, err := h2.Rearm(ctx, stop2.Epoch); err != nil {
		t.Fatalf("restart rearm: %v", err)
	}
	// The in-memory token registry did not survive restart.
	oldCall := h2.Call(ctx, attach2Token, protocol.ToolReport, env.argsFor(at2, "m_after_restart_old", at2.TurnID, at2.ObserveOpID, map[string]any{"kind": "progress", "phase": "x", "text": "old"}))
	requireCode(t, oldCall, protocol.CodeUnauthenticated)
	at3, err := h2.AttachObserve(ctx, AttachObserveInput{
		MissionID: env.mission.ID, RunID: env.run.ID, Slot: "reviewer", ActorID: "new-after-restart",
	})
	if err != nil {
		t.Fatalf("attach after restart rearm: %v", err)
	}
	rr := h2.Call(ctx, at3.Token, protocol.ToolReport, env.argsFor(at3, "m_after_restart_new", at3.TurnID, at3.ObserveOpID, map[string]any{"kind": "progress", "phase": "x", "text": "works"}))
	if rr.Status != protocol.StatusOK {
		t.Fatalf("fresh token after restart failed: %+v", rr)
	}

	// Capability tokens were never persisted, logged, or written to WAL.
	files, _ := filepath.Glob(env.dbPath + "*")
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, token := range []string{env.attach.Token, attach2Token, at3.Token} {
			if bytes.Contains(data, []byte(token)) {
				t.Fatalf("plaintext capability token found in SQLite file %s", filepath.Base(f))
			}
		}
	}
}

func TestRecoverExpiresGatesLeasesAndCleansTempObjects(t *testing.T) {
	env := newTestEnv(t, func(o *Options) { o.GateTTL = 25 * time.Millisecond }, nil)
	ctx := context.Background()
	r := env.call(protocol.ToolAskHuman, map[string]any{
		"kind": "question", "question": "expire me", "options": []string{"yes"}, "wait_ms": 0,
	})
	if r.Status != protocol.StatusPending {
		t.Fatalf("ask: %+v", r)
	}
	gateID, _, _ := gateResult(t, r)
	if _, err := env.h.AcquireLease(ctx, "repo:test", env.attach.SessionID, env.attach.TurnID, 25*time.Millisecond); err != nil {
		t.Fatalf("lease: %v", err)
	}
	orphan := filepath.Join(env.objects, ".tmp-orphan-from-crash")
	if err := os.WriteFile(orphan, []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(70 * time.Millisecond)
	rep, err := env.h.Recover(ctx)
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if rep.ExpiredGates < 1 || rep.ExpiredLeases < 1 || rep.TempObjectsRemoved < 1 {
		t.Fatalf("recovery report = %+v, want gate+lease+temp", rep)
	}
	if _, err := os.Stat(orphan); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("orphan temp object still exists: %v", err)
	}
	g := env.gate(gateID)
	if g.State != "expired" {
		t.Fatalf("gate after recovery state=%q", g.State)
	}
	if _, err := env.h.Decide(ctx, DecideInput{
		GateID: gateID, ExpectedRev: g.Rev, Subject: g.SubjectHash, Decision: "approve",
	}); leaseCode(err) != protocol.CodeGateExpired {
		t.Fatalf("decide on recovered expired gate err=%v", err)
	}
	if err := env.h.CheckLease(ctx, "repo:test", env.attach.SessionID, env.attach.TurnID, 1); leaseCode(err) != protocol.CodeLeaseExpired {
		t.Fatalf("check recovered expired lease err=%v", err)
	}
}

func TestRecoverResetsRunningSessionsAndClosesDanglingProgress(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	ctx := context.Background()
	dev, _ := pairTestDevice(t, env, "mac", "macos")
	if _, err := env.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_recover_workspace", Action: protocol.CommandUpsertWorkspace,
		ExpectedRev: 0, WorkspaceKey: env.mission.WorkspaceKey,
		WorkspacePrimaryPath: t.TempDir(),
	}); err != nil {
		t.Fatalf("upsert workspace: %v", err)
	}
	job := protocol.DispatchJob{
		MissionID: env.mission.ID, RunID: env.run.ID, OperationID: "op_recover_running",
		Slot: "executor", ProviderKind: "engine-a", WorkspaceKey: env.mission.WorkspaceKey,
		Permission: "readonly", Prompt: "recover interrupted execution",
	}
	execSession, err := env.h.BeginExecution(ctx, job)
	if err != nil {
		t.Fatalf("BeginExecution: %v", err)
	}
	running := getSession(t, env, execSession.SessionID)
	if !running.Active || running.State != "running" || running.ActiveTurnID == "" {
		t.Fatalf("running session before recovery = %+v", running)
	}
	if err := env.h.ReportExecutionProgress(ctx, protocol.RunProgressReport{
		MissionID: env.mission.ID, RunID: env.run.ID, SessionID: execSession.SessionID,
		AuthorID: "executor", Text: "执行中",
	}); err != nil {
		t.Fatalf("execution progress: %v", err)
	}
	if _, err := env.h.AdminReport(ctx, AdminReportInput{
		MissionID: env.mission.ID, Slot: "reviewer", Status: "progress", Summary: "评审中",
	}); err != nil {
		t.Fatalf("admin progress: %v", err)
	}
	if _, err := env.h.AdminReport(ctx, AdminReportInput{
		MissionID: env.mission.ID, Slot: "mapper", Status: "progress", Summary: "测绘中",
	}); err != nil {
		t.Fatalf("normal progress: %v", err)
	}
	if _, err := env.h.AdminReport(ctx, AdminReportInput{
		MissionID: env.mission.ID, Slot: "mapper", Status: "done", Summary: "测绘完成",
	}); err != nil {
		t.Fatalf("normal done: %v", err)
	}
	archived, err := env.h.CreateMission(ctx, CreateMissionInput{
		Title: "归档恢复测试", WorkspaceKey: env.mission.WorkspaceKey,
	})
	if err != nil {
		t.Fatalf("create archived mission: %v", err)
	}
	if _, err := env.h.AdminReport(ctx, AdminReportInput{
		MissionID: archived.ID, Slot: "executor", Status: "progress", Summary: "归档中的进度",
	}); err != nil {
		t.Fatalf("archived progress: %v", err)
	}
	if _, err := env.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_recover_archive", Action: protocol.CommandArchiveMission,
		MissionID: archived.ID, ExpectedRev: archived.Rev,
	}); err != nil {
		t.Fatalf("archive mission: %v", err)
	}

	rep, err := env.h.Recover(ctx)
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if rep.ReconciledSessions != 1 || rep.ClosedProgressReports != 2 {
		t.Fatalf("recovery counts = %+v, want 1 reconciled session and 2 closed progress reports", rep)
	}
	recovered := getSession(t, env, execSession.SessionID)
	if !recovered.Active || recovered.State != "idle" || recovered.ActiveTurnID != "" ||
		recovered.Rev != running.Rev+1 {
		t.Fatalf("recovered session = %+v, before = %+v", recovered, running)
	}

	var events []store.Event
	if err := env.st.Read(ctx, func(q *store.Queries) error {
		var err error
		events, err = q.ListEvents(ctx, 0, 1000)
		return err
	}); err != nil {
		t.Fatalf("list events: %v", err)
	}
	foundSessionEvent := false
	for _, ev := range events {
		if ev.Kind == "session.updated" && ev.EntityRef == recovered.ID && ev.EntityRev == recovered.Rev {
			foundSessionEvent = true
			var projection map[string]any
			if err := json.Unmarshal([]byte(ev.ProjectionJSON), &projection); err != nil {
				t.Fatalf("decode session event: %v", err)
			}
			if projection["state"] != "idle" || projection["session_id"] != recovered.ID {
				t.Fatalf("session event projection = %v", projection)
			}
		}
	}
	if !foundSessionEvent {
		t.Fatalf("missing session.updated event for reconciled session %s", recovered.ID)
	}

	messages := env.messages()
	doneByAuthor := map[string][]store.Message{}
	for _, message := range messages {
		if message.Kind == "report.done" {
			doneByAuthor[message.AuthorID] = append(doneByAuthor[message.AuthorID], message)
		}
	}
	for _, author := range []string{"executor", "reviewer"} {
		if len(doneByAuthor[author]) != 1 {
			t.Fatalf("%s done messages = %+v, want exactly one synthesized report.done", author, doneByAuthor[author])
		}
		done := doneByAuthor[author][0]
		var body protocol.ReportDone
		if err := json.Unmarshal([]byte(done.BodyJSON), &body); err != nil {
			t.Fatalf("decode %s done body: %v", author, err)
		}
		if body.Kind != "done" || body.Outcome != recoveryInterruptedOutcome ||
			body.ArtifactIDs == nil || len(body.ArtifactIDs) != 0 ||
			!bytes.Contains([]byte(done.BodyJSON), []byte(`"artifact_ids":[]`)) {
			t.Fatalf("%s synthesized done body = %s", author, done.BodyJSON)
		}
		if author == "executor" &&
			(done.SessionID != execSession.SessionID || done.RunID != env.run.ID) {
			t.Fatalf("executor synthesized done = %+v", done)
		}
		if author == "reviewer" && done.SessionID != "" {
			t.Fatalf("reviewer synthesized done = %+v", done)
		}
		foundEvent := false
		for _, ev := range events {
			if ev.Kind != "message.appended" || ev.EntityRef != done.ID {
				continue
			}
			foundEvent = true
			var projection map[string]any
			if err := json.Unmarshal([]byte(ev.ProjectionJSON), &projection); err != nil {
				t.Fatalf("decode message event: %v", err)
			}
			if projection["message_id"] != done.ID || projection["kind"] != "report.done" {
				t.Fatalf("message event projection = %v", projection)
			}
		}
		if !foundEvent {
			t.Fatalf("missing message.appended event for synthesized done %s", done.ID)
		}
	}
	if len(doneByAuthor["mapper"]) != 1 {
		t.Fatalf("mapper done messages = %+v", doneByAuthor["mapper"])
	}
	var mapperBody protocol.ReportDone
	if err := json.Unmarshal([]byte(doneByAuthor["mapper"][0].BodyJSON), &mapperBody); err != nil {
		t.Fatal(err)
	}
	if mapperBody.Outcome != "测绘完成" {
		t.Fatalf("normal mapper history was rewritten: %+v", mapperBody)
	}

	var archivedMessages []store.Message
	if err := env.st.Read(ctx, func(q *store.Queries) error {
		var err error
		archivedMessages, err = q.ListMessagesByMission(ctx, archived.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, message := range archivedMessages {
		if message.Kind == "report.done" {
			t.Fatalf("archived mission received synthesized done: %+v", message)
		}
	}

	beforeIdempotent := len(env.messages())
	rep2, err := env.h.Recover(ctx)
	if err != nil {
		t.Fatalf("second Recover: %v", err)
	}
	if rep2.ReconciledSessions != 0 || rep2.ClosedProgressReports != 0 {
		t.Fatalf("second recovery counts = %+v, want zero", rep2)
	}
	if got := len(env.messages()); got != beforeIdempotent {
		t.Fatalf("second Recover appended messages: before=%d after=%d", beforeIdempotent, got)
	}
}
