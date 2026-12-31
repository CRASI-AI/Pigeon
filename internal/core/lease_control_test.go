package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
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

func seedDispatchOperation(t *testing.T, env *testEnv, opID, runID string, epoch int64) {
	t.Helper()
	now := env.h.nowMS()
	err := env.st.Write(context.Background(), func(q *store.Queries) error {
		return q.InsertOperation(context.Background(), store.Operation{
			ID: opID, PrincipalID: "test:seed", MsgID: "seed:" + opID,
			RequestHash: "seed-request-hash", Kind: "dispatch", RunID: runID,
			Epoch: epoch, PayloadJSON: "{}", ResultJSON: "{}",
			State: "queued", Rev: 1, CreatedAt: now, UpdatedAt: now,
		})
	})
	if err != nil {
		t.Fatalf("seed dispatch operation %s: %v", opID, err)
	}
}

func (e *testEnv) storedMission() store.Mission {
	e.t.Helper()
	var m store.Mission
	if err := e.st.Read(context.Background(), func(q *store.Queries) error {
		var err error
		m, err = q.GetMission(context.Background(), e.mission.ID)
		return err
	}); err != nil {
		e.t.Fatalf("get stored mission: %v", err)
	}
	return m
}

func (e *testEnv) sessionsByMission() []store.Session {
	e.t.Helper()
	var out []store.Session
	if err := e.st.Read(context.Background(), func(q *store.Queries) error {
		var err error
		out, err = q.ListSessionsByMission(context.Background(), e.mission.ID)
		return err
	}); err != nil {
		e.t.Fatalf("list sessions: %v", err)
	}
	return out
}

func (e *testEnv) events() []store.Event {
	e.t.Helper()
	var out []store.Event
	if err := e.st.Read(context.Background(), func(q *store.Queries) error {
		var err error
		out, err = q.ListEvents(context.Background(), 0, 1000)
		return err
	}); err != nil {
		e.t.Fatalf("list events: %v", err)
	}
	return out
}

func eventsOfKind(env *testEnv, kind string) []store.Event {
	env.t.Helper()
	var out []store.Event
	for _, ev := range env.events() {
		if ev.Kind == kind {
			out = append(out, ev)
		}
	}
	return out
}

func decodeProjection(t *testing.T, ev store.Event) map[string]any {
	t.Helper()
	var projection map[string]any
	if err := json.Unmarshal([]byte(ev.ProjectionJSON), &projection); err != nil {
		t.Fatalf("decode %s projection: %v", ev.Kind, err)
	}
	return projection
}

func assertMissionRev(t *testing.T, label string, projection map[string]any, want int64) {
	t.Helper()
	raw, ok := projection["mission_rev"]
	if !ok {
		t.Fatalf("%s projection is missing mission_rev: %v", label, projection)
	}
	got, ok := raw.(float64)
	if !ok || int64(got) != want {
		t.Fatalf("%s mission_rev = %v, want %d (projection=%v)", label, raw, want, projection)
	}
}

func setupDispatchJob(t *testing.T, env *testEnv, msgID, slot, permission string) protocol.DispatchJob {
	t.Helper()
	ctx := context.Background()
	dev, _ := pairTestDevice(t, env, "mac", "macos")
	if _, err := env.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: msgID + "_ws", Action: protocol.CommandUpsertWorkspace,
		ExpectedRev: 0, WorkspaceKey: env.mission.WorkspaceKey,
		WorkspacePrimaryPath: t.TempDir(),
	}); err != nil {
		t.Fatalf("upsert workspace: %v", err)
	}
	jobs := make(chan protocol.DispatchJob, 2)
	env.h.SetDispatchHook(func(job protocol.DispatchJob) { jobs <- job })
	mission := env.storedMission()
	if _, err := env.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: msgID + "_dispatch", Action: protocol.CommandDispatch,
		ExpectedRev: mission.Rev, MissionID: env.mission.ID, Slot: slot,
		ProviderKind: "engine-a", Text: "epoch task", PermissionTier: permission,
	}); err != nil {
		t.Fatalf("dispatch command: %v", err)
	}
	select {
	case job := <-jobs:
		return job
	case <-time.After(2 * time.Second):
		t.Fatal("dispatch hook did not fire")
		return protocol.DispatchJob{}
	}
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
	seedDispatchOperation(t, env, job1.OperationID, job1.RunID, env.attach.Epoch)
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
	seedDispatchOperation(t, env, job2.OperationID, job2.RunID, env.attach.Epoch)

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
	seedDispatchOperation(t, env, job.OperationID, job.RunID, env.attach.Epoch)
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

// --- Wave 7a-1 A1(a): persisted dispatch operation epoch validation ---------

func TestBeginExecutionValidatesPersistedDispatchOperationEpoch(t *testing.T) {
	ctx := context.Background()

	t.Run("stale operation after stop and rearm is rejected", func(t *testing.T) {
		env := newTestEnv(t, nil, nil)
		job := setupDispatchJob(t, env, "cmd_epoch_stale", "executor", "readonly")
		stop, err := env.h.Stop(ctx, "epoch swap")
		if err != nil {
			t.Fatalf("Stop: %v", err)
		}
		if _, err := env.h.Rearm(ctx, stop.Epoch); err != nil {
			t.Fatalf("Rearm: %v", err)
		}
		before := len(env.sessionsByMission())
		if _, err := env.h.BeginExecution(ctx, job); leaseCode(err) != protocol.CodeStaleEpoch {
			t.Fatalf("BeginExecution with old-epoch operation err=%v, want STALE_EPOCH", err)
		}
		if after := len(env.sessionsByMission()); after != before {
			t.Fatalf("rejected stale execution created sessions: before=%d after=%d", before, after)
		}
		// A fresh authorization on the same run (as an elevated retry does) is
		// still allowed once it carries the current epoch.
		fresh := job
		fresh.OperationID = "op_epoch_fresh"
		fresh.Prompt = "fresh authorization"
		seedDispatchOperation(t, env, fresh.OperationID, fresh.RunID, stop.Epoch)
		session, err := env.h.BeginExecution(ctx, fresh)
		if err != nil || session.SessionID == "" {
			t.Fatalf("BeginExecution with fresh-epoch operation on existing run = %+v err=%v", session, err)
		}
	})

	t.Run("missing operation is rejected without minting a session", func(t *testing.T) {
		env := newTestEnv(t, nil, nil)
		job := setupDispatchJob(t, env, "cmd_epoch_missing", "executor", "readonly")
		job.OperationID = "op_epoch_missing"
		before := len(env.sessionsByMission())
		if _, err := env.h.BeginExecution(ctx, job); leaseCode(err) != protocol.CodeStaleEpoch {
			t.Fatalf("BeginExecution with missing operation err=%v, want STALE_EPOCH", err)
		}
		if after := len(env.sessionsByMission()); after != before {
			t.Fatalf("missing-operation rejection created sessions: before=%d after=%d", before, after)
		}
	})

	t.Run("empty operation id is rejected", func(t *testing.T) {
		env := newTestEnv(t, nil, nil)
		job := setupDispatchJob(t, env, "cmd_epoch_empty", "executor", "readonly")
		job.OperationID = ""
		if _, err := env.h.BeginExecution(ctx, job); leaseCode(err) != protocol.CodeInvalidArgument {
			t.Fatalf("BeginExecution without operation id err=%v, want INVALID_ARGUMENT", err)
		}
	})

	t.Run("stopped hub still rejects before operation validation", func(t *testing.T) {
		env := newTestEnv(t, nil, nil)
		job := setupDispatchJob(t, env, "cmd_epoch_stopped", "executor", "readonly")
		if _, err := env.h.Stop(ctx, "stopped before begin"); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		if _, err := env.h.BeginExecution(ctx, job); leaseCode(err) != protocol.CodeStopped {
			t.Fatalf("BeginExecution while stopped err=%v, want STOPPED", err)
		}
	})
}

// --- Wave 7a-1 A1(b): Stop cancellation independent of push hooks ----------

func TestStopHookFiresForEveryStopAndNotFromPushEvent(t *testing.T) {
	ctx := context.Background()

	t.Run("direct control.stopped push event never triggers stop hook", func(t *testing.T) {
		env := newTestEnv(t, nil, nil)
		var calls atomic.Int64
		env.h.SetStopHook(func(int64) { calls.Add(1) })
		env.h.firePushEvent(protocol.EventView{Kind: "control.stopped", EntityRef: "control:global"})
		if got := calls.Load(); got != 0 {
			t.Fatalf("firePushEvent(control.stopped) triggered StopHook: calls = %d, want 0", got)
		}
	})

	t.Run("first stop without push hook still notifies", func(t *testing.T) {
		env := newTestEnv(t, nil, nil)
		var calls atomic.Int64
		env.h.SetStopHook(func(int64) { calls.Add(1) })

		first, err := env.h.Stop(ctx, "first stop")
		if err != nil {
			t.Fatalf("first Stop: %v", err)
		}
		if got := calls.Load(); got != 1 {
			t.Fatalf("StopHook calls after first Stop = %d, want 1", got)
		}
		if !first.Stopped {
			t.Fatalf("first Stop view = %+v, want stopped", first)
		}
	})

	t.Run("repeated stop still notifies", func(t *testing.T) {
		env := newTestEnv(t, nil, nil)
		var calls atomic.Int64
		env.h.SetStopHook(func(int64) { calls.Add(1) })

		first, err := env.h.Stop(ctx, "first stop")
		if err != nil {
			t.Fatalf("first Stop: %v", err)
		}
		if got := calls.Load(); got != 1 {
			t.Fatalf("StopHook calls after first Stop = %d, want 1", got)
		}
		again, err := env.h.Stop(ctx, "repeat stop")
		if err != nil {
			t.Fatalf("repeated Stop: %v", err)
		}
		if again.Stopped != first.Stopped || again.Epoch != first.Epoch || again.Rev != first.Rev {
			t.Fatalf("repeated Stop changed state: first=%+v again=%+v", first, again)
		}
		if got := calls.Load(); got != 2 {
			t.Fatalf("StopHook calls after repeated Stop = %d, want 2", got)
		}
	})

	t.Run("with push hook notified exactly once", func(t *testing.T) {
		env := newTestEnv(t, nil, nil)
		pushes := make(chan protocol.EventView, 2)
		env.h.SetPushEventHook(func(ev protocol.EventView) { pushes <- ev })
		var calls atomic.Int64
		env.h.SetStopHook(func(int64) { calls.Add(1) })

		if _, err := env.h.Stop(ctx, "stop with push"); err != nil {
			t.Fatalf("Stop with push hook: %v", err)
		}
		if got := calls.Load(); got != 1 {
			t.Fatalf("StopHook calls with push hook installed = %d, want 1", got)
		}
		select {
		case ev := <-pushes:
			if ev.Kind != "control.stopped" || ev.EntityRef != "control:global" {
				t.Fatalf("stop push event = %+v", ev)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("stop push event was not delivered")
		}
		if got := calls.Load(); got != 1 {
			t.Fatalf("stop push delivery triggered StopHook again: calls = %d, want 1", got)
		}
	})
}

// --- Wave 7a-1 contract 3: mission_rev on dispatch event projections --------

func TestDispatchEventProjectionsCarryMissionRevision(t *testing.T) {
	ctx := context.Background()

	t.Run("command dispatch", func(t *testing.T) {
		env := newTestEnv(t, nil, nil)
		before := env.storedMission()
		job := setupDispatchJob(t, env, "cmd_rev_normal", "executor", "readonly")
		after := env.storedMission()
		if after.Rev != before.Rev+1 {
			t.Fatalf("mission rev after dispatch = %d, want %d", after.Rev, before.Rev+1)
		}
		events := eventsOfKind(env, "dispatch.recorded")
		if len(events) != 1 {
			t.Fatalf("dispatch.recorded events = %d, want 1", len(events))
		}
		ev := events[0]
		if ev.OpID != job.OperationID || ev.EntityRef != job.RunID {
			t.Fatalf("dispatch.recorded identity = %+v, want op=%s run=%s", ev, job.OperationID, job.RunID)
		}
		projection := decodeProjection(t, ev)
		assertMissionRev(t, "dispatch.recorded", projection, after.Rev)
		for _, field := range []string{"run_id", "operation_id", "slot", "objective_ref", "state", "permission_tier", "provider_kind", "gate_id"} {
			if _, ok := projection[field]; !ok {
				t.Fatalf("dispatch.recorded projection missing existing field %q: %v", field, projection)
			}
		}
	})

	t.Run("elevated dispatch", func(t *testing.T) {
		env := newTestEnv(t, nil, nil)
		dev, _ := pairTestDevice(t, env, "mac", "macos")
		if _, err := env.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
			V: protocol.Version, MsgID: "cmd_rev_elevated_ws", Action: protocol.CommandUpsertWorkspace,
			ExpectedRev: 0, WorkspaceKey: env.mission.WorkspaceKey,
			WorkspacePrimaryPath: t.TempDir(),
		}); err != nil {
			t.Fatalf("upsert workspace: %v", err)
		}
		before := env.storedMission()
		if _, err := env.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
			V: protocol.Version, MsgID: "cmd_rev_elevated", Action: protocol.CommandDispatch,
			ExpectedRev: before.Rev, MissionID: env.mission.ID, Slot: "executor",
			ProviderKind: "engine-a", Text: "elevated revision task", PermissionTier: "elevated_once",
		}); err != nil {
			t.Fatalf("elevated dispatch: %v", err)
		}
		after := env.storedMission()
		if after.Rev != before.Rev+1 {
			t.Fatalf("mission rev after elevated dispatch = %d, want %d", after.Rev, before.Rev+1)
		}
		dispatchEvents := eventsOfKind(env, "dispatch.recorded")
		if len(dispatchEvents) != 1 {
			t.Fatalf("dispatch.recorded events = %d, want 1", len(dispatchEvents))
		}
		assertMissionRev(t, "elevated dispatch.recorded", decodeProjection(t, dispatchEvents[0]), after.Rev)
		gateEvents := eventsOfKind(env, "gate.created")
		if len(gateEvents) != 1 {
			t.Fatalf("gate.created events = %d, want 1", len(gateEvents))
		}
		gateProjection := decodeProjection(t, gateEvents[0])
		assertMissionRev(t, "elevated gate.created", gateProjection, after.Rev)
		for _, field := range []string{"gate_id", "kind", "state", "rev", "blocked", "subject", "expires_at", "question", "reason", "proposal_ref", "reply_text", "selected_option"} {
			if _, ok := gateProjection[field]; !ok {
				t.Fatalf("elevated gate.created projection missing gate field %q: %v", field, gateProjection)
			}
		}
		// The gate.card message body stays untouched by the event projection.
		foundCard := false
		for _, message := range env.messages() {
			if message.Kind != "gate.card" {
				continue
			}
			foundCard = true
			var body map[string]any
			if err := json.Unmarshal([]byte(message.BodyJSON), &body); err != nil {
				t.Fatalf("decode gate.card: %v", err)
			}
			if _, ok := body["mission_rev"]; ok {
				t.Fatalf("gate.card body gained mission_rev: %v", body)
			}
		}
		if !foundCard {
			t.Fatal("elevated gate.card message was not inserted")
		}
	})

	t.Run("handoff consumption", func(t *testing.T) {
		env := newTestEnv(t, nil, nil)
		seedHandoffRoles(t, env)
		dev, _ := pairTestDevice(t, env, "mac", "macos")
		jobs := make(chan protocol.DispatchJob, 2)
		env.h.SetDispatchHook(func(job protocol.DispatchJob) { jobs <- job })
		before := env.storedMission()
		proposal := protocol.HandoffDispatchProposal{
			MissionID: env.mission.ID, RunID: env.run.ID,
			SourceSessionID: env.attach.SessionID, SourceSlot: "orchestrator",
			TargetSlot: "executor", SessionMode: "new", PermissionTier: "readonly",
			Prompt: "handoff revision test", Title: "handoff rev",
		}
		gate, _ := proposeHandoffGate(t, env, proposal)
		if mid := env.storedMission(); mid.Rev != before.Rev {
			t.Fatalf("handoff proposal changed mission rev: %d -> %d", before.Rev, mid.Rev)
		}
		if _, err := env.h.HandleDeviceCommand(ctx, dev.ID, handoffDecideCommand(gate, "cmd_rev_handoff", "approve")); err != nil {
			t.Fatalf("approve handoff: %v", err)
		}
		var job protocol.DispatchJob
		select {
		case job = <-jobs:
		case <-time.After(2 * time.Second):
			t.Fatal("approved handoff dispatch was not fired")
		}
		after := env.storedMission()
		if after.Rev != before.Rev+1 {
			t.Fatalf("mission rev after handoff consumption = %d, want %d", after.Rev, before.Rev+1)
		}

		var dispatchEv, consumedEv *store.Event
		for _, ev := range env.events() {
			if ev.Kind == "dispatch.recorded" && ev.OpID == job.OperationID {
				copied := ev
				dispatchEv = &copied
			}
			if ev.Kind == "gate.consumed" && ev.EntityRef == gate.ID {
				copied := ev
				consumedEv = &copied
			}
		}
		if dispatchEv == nil {
			t.Fatal("handoff dispatch.recorded event was not found")
		}
		if consumedEv == nil {
			t.Fatal("handoff gate.consumed event was not found")
		}
		dispatchProjection := decodeProjection(t, *dispatchEv)
		assertMissionRev(t, "handoff dispatch.recorded", dispatchProjection, after.Rev)
		for _, field := range []string{"run_id", "operation_id", "slot", "objective_ref", "state", "permission_tier", "provider_kind", "gate_id"} {
			if _, ok := dispatchProjection[field]; !ok {
				t.Fatalf("handoff dispatch.recorded projection missing existing field %q: %v", field, dispatchProjection)
			}
		}
		consumedProjection := decodeProjection(t, *consumedEv)
		assertMissionRev(t, "handoff gate.consumed", consumedProjection, after.Rev)
		var gotView GateView
		if err := json.Unmarshal([]byte(consumedEv.ProjectionJSON), &gotView); err != nil {
			t.Fatalf("decode handoff gate.consumed projection: %v", err)
		}
		if want := gateView(env.gate(gate.ID)); !reflect.DeepEqual(gotView, want) {
			t.Fatalf("handoff gate.consumed projection = %+v, want gate view %+v", gotView, want)
		}
		if gotView.State != "consumed" || gotView.GateID != gate.ID {
			t.Fatalf("handoff gate.consumed view = %+v", gotView)
		}
	})
}

// --- Wave 7a-1 A3: strict expected-fence renewal ----------------------------

func (e *testEnv) leaseRow(t *testing.T, workspaceKey string) (store.Lease, error) {
	t.Helper()
	var l store.Lease
	err := e.st.Read(context.Background(), func(q *store.Queries) error {
		var err error
		l, err = q.GetLease(context.Background(), workspaceKey)
		return err
	})
	return l, err
}

func eventsForEntity(env *testEnv, kind, entityRef string) []store.Event {
	env.t.Helper()
	var out []store.Event
	for _, ev := range env.events() {
		if ev.Kind == kind && ev.EntityRef == entityRef {
			out = append(out, ev)
		}
	}
	return out
}

func TestRenewLeaseExtendsMatchingLiveLeaseAndRejectsForeignCallers(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	ctx := context.Background()
	base := time.Unix(1700000000, 0).UTC()
	clock := base
	env.h.now = func() time.Time { return clock }
	workspace := "repo:renew"
	other, err := env.h.AttachObserve(ctx, AttachObserveInput{
		MissionID: env.mission.ID, RunID: env.run.ID, Slot: "reviewer", ActorID: "actor-renew-other",
	})
	if err != nil {
		t.Fatalf("attach second owner: %v", err)
	}
	first, err := env.h.AcquireLease(ctx, workspace, env.attach.SessionID, env.attach.TurnID, time.Minute)
	if err != nil || first.Fence != 1 {
		t.Fatalf("initial lease = %+v err=%v", first, err)
	}

	renewedAt := base.Add(20 * time.Second)
	clock = renewedAt
	renewed, err := env.h.RenewLease(ctx, workspace, env.attach.SessionID, env.attach.TurnID, first.Fence, 2*time.Minute)
	if err != nil {
		t.Fatalf("RenewLease matching live lease: %v", err)
	}
	wantExpiry := renewedAt.Add(2 * time.Minute).UnixMilli()
	if renewed.WorkspaceKey != workspace || renewed.Fence != first.Fence || renewed.State != "active" ||
		renewed.Rev != first.Rev+1 || renewed.OwnerSession != env.attach.SessionID ||
		renewed.TurnID != env.attach.TurnID || renewed.Epoch != first.Epoch ||
		renewed.ExpiresAt != nowRFC(wantExpiry) {
		t.Fatalf("renewed lease = %+v, first = %+v", renewed, first)
	}
	row, err := env.leaseRow(t, workspace)
	if err != nil {
		t.Fatalf("read renewed lease row: %v", err)
	}
	if row.Fence != first.Fence || row.Rev != renewed.Rev || row.State != "active" ||
		row.OwnerSession != env.attach.SessionID || row.TurnID != env.attach.TurnID ||
		row.ExpiresAt != wantExpiry || row.Epoch != first.Epoch {
		t.Fatalf("renewed lease row = %+v, first = %+v", row, first)
	}
	leaseEvents := eventsForEntity(env, "lease.acquired", workspace)
	if len(leaseEvents) != 2 {
		t.Fatalf("lease.acquired events = %d, want initial grant + renewal", len(leaseEvents))
	}
	renewEvent := leaseEvents[len(leaseEvents)-1]
	if renewEvent.MissionID != env.mission.ID || renewEvent.EntityRev != renewed.Rev {
		t.Fatalf("renewal lease.acquired event = %+v", renewEvent)
	}
	renewProjection := decodeProjection(t, renewEvent)
	if renewProjection["fence"] != float64(first.Fence) || renewProjection["state"] != "active" ||
		renewProjection["rev"] != float64(renewed.Rev) ||
		renewProjection["expires_at"] != nowRFC(wantExpiry) {
		t.Fatalf("renewal lease.acquired projection = %v", renewProjection)
	}

	// A zero ttl uses the hub's configured default lease TTL.
	clock = renewedAt.Add(10 * time.Second)
	defaultTTL, err := env.h.RenewLease(ctx, workspace, env.attach.SessionID, env.attach.TurnID, renewed.Fence, 0)
	if err != nil {
		t.Fatalf("RenewLease with default ttl: %v", err)
	}
	if defaultTTL.Fence != first.Fence ||
		defaultTTL.ExpiresAt != nowRFC(clock.Add(defaultLeaseTTL).UnixMilli()) ||
		defaultTTL.Rev != renewed.Rev+1 {
		t.Fatalf("default-ttl lease = %+v", defaultTTL)
	}

	eventsBeforeFailures := len(eventsForEntity(env, "lease.acquired", workspace))
	before, err := env.leaseRow(t, workspace)
	if err != nil {
		t.Fatalf("read lease before failures: %v", err)
	}
	assertUnchanged := func(t *testing.T, label string, err error, wantCode string) {
		t.Helper()
		if leaseCode(err) != wantCode {
			t.Fatalf("%s err=%v, want %s", label, err, wantCode)
		}
		after, readErr := env.leaseRow(t, workspace)
		if readErr != nil {
			t.Fatalf("%s lease row unavailable: %v", label, readErr)
		}
		if after != before {
			t.Fatalf("%s mutated lease row: before=%+v after=%+v", label, before, after)
		}
		if got := len(eventsForEntity(env, "lease.acquired", workspace)); got != eventsBeforeFailures {
			t.Fatalf("%s appended lease events: %d, want %d", label, got, eventsBeforeFailures)
		}
	}

	_, err = env.h.RenewLease(ctx, workspace, env.attach.SessionID, env.attach.TurnID, defaultTTL.Fence+1, time.Minute)
	assertUnchanged(t, "wrong fence", err, protocol.CodeLeaseStale)
	_, err = env.h.RenewLease(ctx, workspace, other.SessionID, other.TurnID, defaultTTL.Fence, time.Minute)
	assertUnchanged(t, "wrong owner", err, protocol.CodeLeaseStale)
	_, err = env.h.RenewLease(ctx, workspace, env.attach.SessionID, other.TurnID, defaultTTL.Fence, time.Minute)
	assertUnchanged(t, "wrong turn", err, protocol.CodeLeaseStale)
	_, err = env.h.RenewLease(ctx, workspace, other.SessionID, env.attach.TurnID, defaultTTL.Fence, time.Minute)
	assertUnchanged(t, "crossed owner and turn", err, protocol.CodeLeaseStale)

	// Invalid arguments are rejected before touching any row.
	for _, tc := range []struct {
		name, workspaceKey, sessionID, turnID string
		ttl                                   time.Duration
	}{
		{"empty workspace", "", env.attach.SessionID, env.attach.TurnID, time.Minute},
		{"empty session", workspace, "", env.attach.TurnID, time.Minute},
		{"empty turn", workspace, env.attach.SessionID, "", time.Minute},
		{"padded workspace", workspace + " ", env.attach.SessionID, env.attach.TurnID, time.Minute},
		{"ttl too small", workspace, env.attach.SessionID, env.attach.TurnID, -time.Millisecond},
		{"ttl too large", workspace, env.attach.SessionID, env.attach.TurnID, 6 * time.Minute},
	} {
		if _, err := env.h.RenewLease(ctx, tc.workspaceKey, tc.sessionID, tc.turnID, defaultTTL.Fence, tc.ttl); leaseCode(err) != protocol.CodeInvalidArgument {
			t.Fatalf("%s err=%v, want INVALID_ARGUMENT", tc.name, err)
		}
	}

	// A missing lease is never minted by renewal.
	missingKey := "repo:renew-missing"
	if _, err := env.h.RenewLease(ctx, missingKey, env.attach.SessionID, env.attach.TurnID, 1, time.Minute); leaseCode(err) != protocol.CodeLeaseStale {
		t.Fatalf("missing lease renew err=%v, want LEASE_STALE", err)
	}
	if _, err := env.leaseRow(t, missingKey); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("renewal minted a missing lease: err=%v", err)
	}
	if got := len(eventsForEntity(env, "lease.acquired", missingKey)); got != 0 {
		t.Fatalf("missing lease renewal appended %d events, want 0", got)
	}
	// The live lease is still intact after all rejected attempts.
	if after, err := env.leaseRow(t, workspace); err != nil || after != before {
		t.Fatalf("live lease changed after rejected renewals: before=%+v after=%+v err=%v", before, after, err)
	}
}

func TestRenewLeaseRejectsExpiredStoppedAndStaleEpochLeases(t *testing.T) {
	ctx := context.Background()

	t.Run("expired by clock never mints a fence", func(t *testing.T) {
		env := newTestEnv(t, nil, nil)
		base := time.Unix(1700001000, 0).UTC()
		clock := base
		env.h.now = func() time.Time { return clock }
		workspace := "repo:expire"
		other, err := env.h.AttachObserve(ctx, AttachObserveInput{
			MissionID: env.mission.ID, RunID: env.run.ID, Slot: "reviewer", ActorID: "actor-expire-other",
		})
		if err != nil {
			t.Fatalf("attach second owner: %v", err)
		}
		first, err := env.h.AcquireLease(ctx, workspace, env.attach.SessionID, env.attach.TurnID, time.Minute)
		if err != nil {
			t.Fatalf("initial lease: %v", err)
		}
		clock = base.Add(time.Minute + time.Second)
		before, err := env.leaseRow(t, workspace)
		if err != nil {
			t.Fatalf("read expired lease row: %v", err)
		}
		eventsBefore := len(eventsForEntity(env, "lease.acquired", workspace))
		if _, err := env.h.RenewLease(ctx, workspace, env.attach.SessionID, env.attach.TurnID, first.Fence, time.Minute); leaseCode(err) != protocol.CodeLeaseExpired {
			t.Fatalf("renew after expiry err=%v, want LEASE_EXPIRED", err)
		}
		if after, err := env.leaseRow(t, workspace); err != nil || after != before {
			t.Fatalf("expired renewal mutated lease row: before=%+v after=%+v err=%v", before, after, err)
		}
		if got := len(eventsForEntity(env, "lease.acquired", workspace)); got != eventsBefore {
			t.Fatalf("expired renewal appended events: %d, want %d", got, eventsBefore)
		}
		// Only a later Acquire mints the next fence.
		second, err := env.h.AcquireLease(ctx, workspace, other.SessionID, other.TurnID, time.Minute)
		if err != nil || second.Fence != first.Fence+1 {
			t.Fatalf("post-expiry acquire = %+v err=%v, want fence %d", second, err, first.Fence+1)
		}
	})

	t.Run("persisted expired state is rejected before expires_at", func(t *testing.T) {
		env := newTestEnv(t, nil, nil)
		base := time.Unix(1700002000, 0).UTC()
		env.h.now = func() time.Time { return base }
		workspace := "repo:state-expired"
		first, err := env.h.AcquireLease(ctx, workspace, env.attach.SessionID, env.attach.TurnID, time.Minute)
		if err != nil {
			t.Fatalf("initial lease: %v", err)
		}
		if err := env.st.Write(ctx, func(q *store.Queries) error {
			l, err := q.GetLease(ctx, workspace)
			if err != nil {
				return err
			}
			l.State = "expired"
			return q.SaveLease(ctx, l)
		}); err != nil {
			t.Fatalf("mark lease expired: %v", err)
		}
		before, _ := env.leaseRow(t, workspace)
		if _, err := env.h.RenewLease(ctx, workspace, env.attach.SessionID, env.attach.TurnID, first.Fence, time.Minute); leaseCode(err) != protocol.CodeLeaseExpired {
			t.Fatalf("renew persisted expired lease err=%v, want LEASE_EXPIRED", err)
		}
		if after, err := env.leaseRow(t, workspace); err != nil || after != before {
			t.Fatalf("persisted-expired renewal mutated row: before=%+v after=%+v err=%v", before, after, err)
		}
	})

	t.Run("stopped hub rejects renewal", func(t *testing.T) {
		env := newTestEnv(t, nil, nil)
		workspace := "repo:stopped"
		first, err := env.h.AcquireLease(ctx, workspace, env.attach.SessionID, env.attach.TurnID, time.Minute)
		if err != nil {
			t.Fatalf("initial lease: %v", err)
		}
		if _, err := env.h.Stop(ctx, "stop renewal"); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		before, _ := env.leaseRow(t, workspace)
		eventsBefore := len(eventsForEntity(env, "lease.acquired", workspace))
		if _, err := env.h.RenewLease(ctx, workspace, env.attach.SessionID, env.attach.TurnID, first.Fence, time.Minute); leaseCode(err) != protocol.CodeStopped {
			t.Fatalf("renew while stopped err=%v, want STOPPED", err)
		}
		if after, err := env.leaseRow(t, workspace); err != nil || after != before {
			t.Fatalf("stopped renewal mutated row: before=%+v after=%+v err=%v", before, after, err)
		}
		if got := len(eventsForEntity(env, "lease.acquired", workspace)); got != eventsBefore {
			t.Fatalf("stopped renewal appended events: %d, want %d", got, eventsBefore)
		}
	})

	t.Run("invalidated after rearm is stale", func(t *testing.T) {
		env := newTestEnv(t, nil, nil)
		workspace := "repo:rearm-stale"
		first, err := env.h.AcquireLease(ctx, workspace, env.attach.SessionID, env.attach.TurnID, time.Minute)
		if err != nil {
			t.Fatalf("initial lease: %v", err)
		}
		stop, err := env.h.Stop(ctx, "stop then rearm")
		if err != nil {
			t.Fatalf("Stop: %v", err)
		}
		if _, err := env.h.Rearm(ctx, stop.Epoch); err != nil {
			t.Fatalf("Rearm: %v", err)
		}
		before, _ := env.leaseRow(t, workspace)
		if before.State != "invalidated" {
			t.Fatalf("lease after rearm state = %q, want invalidated", before.State)
		}
		if _, err := env.h.RenewLease(ctx, workspace, env.attach.SessionID, env.attach.TurnID, first.Fence, time.Minute); leaseCode(err) != protocol.CodeLeaseStale {
			t.Fatalf("renew invalidated lease err=%v, want LEASE_STALE", err)
		}
		if after, err := env.leaseRow(t, workspace); err != nil || after != before {
			t.Fatalf("invalidated renewal mutated row: before=%+v after=%+v err=%v", before, after, err)
		}
	})

	t.Run("epoch mismatch on an active row is stale", func(t *testing.T) {
		env := newTestEnv(t, nil, nil)
		workspace := "repo:epoch-stale"
		first, err := env.h.AcquireLease(ctx, workspace, env.attach.SessionID, env.attach.TurnID, time.Minute)
		if err != nil {
			t.Fatalf("initial lease: %v", err)
		}
		stop, err := env.h.Stop(ctx, "bump epoch")
		if err != nil {
			t.Fatalf("Stop: %v", err)
		}
		if _, err := env.h.Rearm(ctx, stop.Epoch); err != nil {
			t.Fatalf("Rearm: %v", err)
		}
		// Simulate an active lease row whose epoch predates the current control epoch.
		if err := env.st.Write(ctx, func(q *store.Queries) error {
			l, err := q.GetLease(ctx, workspace)
			if err != nil {
				return err
			}
			l.State = "active"
			l.Epoch = first.Epoch
			l.ExpiresAt = env.h.nowMS() + time.Minute.Milliseconds()
			return q.SaveLease(ctx, l)
		}); err != nil {
			t.Fatalf("resurrect stale-epoch lease: %v", err)
		}
		before, _ := env.leaseRow(t, workspace)
		if _, err := env.h.RenewLease(ctx, workspace, env.attach.SessionID, env.attach.TurnID, first.Fence, time.Minute); leaseCode(err) != protocol.CodeLeaseStale {
			t.Fatalf("renew stale-epoch lease err=%v, want LEASE_STALE", err)
		}
		if after, err := env.leaseRow(t, workspace); err != nil || after != before {
			t.Fatalf("stale-epoch renewal mutated row: before=%+v after=%+v err=%v", before, after, err)
		}
	})
}
