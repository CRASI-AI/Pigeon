package core

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

// --- Wave 7f-1 Teammate A helpers ------------------------------------------

func a7f1UpsertWorkspace(t *testing.T, env *testEnv, devID, msgID string, expectedRev int64, key, primary string, extras []string, hints map[string]string) {
	t.Helper()
	if _, err := env.h.HandleDeviceCommand(context.Background(), devID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: msgID, Action: protocol.CommandUpsertWorkspace,
		ExpectedRev: expectedRev, WorkspaceKey: key,
		WorkspacePrimaryPath: primary, WorkspaceExtraPaths: extras,
		WorkspaceProviderHints:     hints,
		WorkspaceDefaultPermission: protocol.WorkspacePermissionWorkspace,
	}); err != nil {
		t.Fatalf("upsert workspace %s: %v", msgID, err)
	}
}

func a7f1DigestOfBinding(t *testing.T, env *testEnv, key string) string {
	t.Helper()
	binding, err := env.h.GetWorkspaceBinding(context.Background(), key)
	if err != nil {
		t.Fatalf("GetWorkspaceBinding(%s): %v", key, err)
	}
	return workspaceScopeDigest(binding)
}

func a7f1ReportDoneCount(env *testEnv) int {
	n := 0
	for _, message := range env.messages() {
		if message.Kind == "report.done" {
			n++
		}
	}
	return n
}

func a7f1RunCount(t *testing.T, env *testEnv) int {
	t.Helper()
	var runs []store.Run
	if err := env.st.Read(context.Background(), func(q *store.Queries) error {
		var err error
		runs, err = q.ListRunsByMission(context.Background(), env.mission.ID)
		return err
	}); err != nil {
		t.Fatalf("list runs: %v", err)
	}
	return len(runs)
}

func a7f1CommandDispatchCount(env *testEnv) int {
	n := 0
	for _, message := range env.messages() {
		if message.Kind == "command.dispatch" {
			n++
		}
	}
	return n
}

func a7f1AssertFinalStateUnchanged(t *testing.T, env *testEnv, sessionID, opID string, sessBefore store.Session, opBefore store.Operation, msgBefore int) {
	t.Helper()
	if got := getSession(t, env, sessionID); got != sessBefore {
		t.Fatalf("rejected final report mutated session: before=%+v after=%+v", sessBefore, got)
	}
	if opID != "" {
		if got := env.operationByID(t, opID); got != opBefore {
			t.Fatalf("rejected final report mutated operation %s: before=%+v after=%+v", opID, opBefore, got)
		}
	}
	if got := a7f1ReportDoneCount(env); got != msgBefore {
		t.Fatalf("rejected final report appended report.done: before=%d after=%d", msgBefore, got)
	}
}

func a7f1ObjectCount(t *testing.T, env *testEnv) int {
	t.Helper()
	entries, err := os.ReadDir(env.objects)
	if err != nil {
		t.Fatalf("read objects dir: %v", err)
	}
	return len(entries)
}

func a7f1HookRecorder() (func(int64), func() []int64) {
	var mu sync.Mutex
	var calls []int64
	return func(maxEpoch int64) {
			mu.Lock()
			calls = append(calls, maxEpoch)
			mu.Unlock()
		}, func() []int64 {
			mu.Lock()
			defer mu.Unlock()
			return append([]int64(nil), calls...)
		}
}

// --- P0-02 fail-closed ------------------------------------------------------

func TestWave7f1StopWriteFailureLatchesFailClosedAndFiresGlobalStopHook(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	dev, _ := pairTestDevice(t, env, "mac", "macos")
	ctx := context.Background()
	hook, calls := a7f1HookRecorder()
	env.h.SetStopHook(hook)
	if err := env.st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	if _, err := env.h.Stop(ctx, "db unavailable"); err == nil {
		t.Fatal("Stop succeeded with a closed store")
	} else if leaseCode(err) != protocol.CodeInternal {
		t.Fatalf("Stop error code = %q, want %q", leaseCode(err), protocol.CodeInternal)
	}
	if !env.h.failClosed.Load() {
		t.Fatal("failed Stop did not latch failClosed")
	}
	if got := calls(); len(got) != 1 || got[0] != -1 {
		t.Fatalf("StopHook calls after failed Stop = %v, want [-1]", got)
	}
	// After the failed Stop even device dispatch is refused with STOPPED
	// before touching the closed store.
	if _, err := env.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_a7f1_closed_dispatch", Action: protocol.CommandDispatch,
		ExpectedRev: 0, MissionID: env.mission.ID, Slot: "executor",
		ProviderKind: "engine-a", Text: "blocked after failed stop", PermissionTier: "readonly",
	}); leaseCode(err) != protocol.CodeStopped {
		t.Fatalf("dispatch after failed Stop err=%v, want STOPPED", err)
	}
}

func TestWave7f1StopHookReceivesInvalidatedEpoch(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	ctx := context.Background()
	hook, calls := a7f1HookRecorder()
	env.h.SetStopHook(hook)
	before, err := env.h.ControlState(ctx)
	if err != nil {
		t.Fatalf("ControlState: %v", err)
	}
	first, err := env.h.Stop(ctx, "first stop")
	if err != nil {
		t.Fatalf("first Stop: %v", err)
	}
	if first.Epoch != before.Epoch+1 {
		t.Fatalf("first Stop epoch = %d, want %d", first.Epoch, before.Epoch+1)
	}
	second, err := env.h.Stop(ctx, "repeat stop")
	if err != nil {
		t.Fatalf("repeated Stop: %v", err)
	}
	if second.Epoch != first.Epoch || second.Rev != first.Rev {
		t.Fatalf("repeated Stop changed state: first=%+v second=%+v", first, second)
	}
	want := []int64{before.Epoch, before.Epoch}
	got := calls()
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("StopHook epochs = %v, want %v", got, want)
	}
}

func TestWave7f1FailClosedBlocksExecutionEntrypoints(t *testing.T) {
	env := newExecutionMethodEnv(t)
	ctx := context.Background()
	dev, _ := pairTestDevice(t, env, "mac", "macos")

	mission := env.storedMission()
	if _, err := env.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_a7f1_fc_elevated", Action: protocol.CommandDispatch,
		ExpectedRev: mission.Rev, MissionID: env.mission.ID, Slot: "executor",
		ProviderKind: "engine-a", Text: "needs approval", PermissionTier: "elevated_once",
	}); err != nil {
		t.Fatalf("dispatch elevated before latch: %v", err)
	}
	gates := env.gates()
	if len(gates) != 1 {
		t.Fatalf("elevated gates before latch = %+v, want 1", gates)
	}
	gate := gates[0]

	seedCurrentEpochOperation(t, env, "op_a7f1_fc_begin", env.run.ID)
	job := protocol.DispatchJob{
		MissionID: env.mission.ID, RunID: env.run.ID, OperationID: "op_a7f1_fc_begin",
		Slot: "executor", ProviderKind: "engine-a", WorkspaceKey: env.mission.WorkspaceKey,
		Permission: "readonly", Prompt: "fail-closed execution",
	}
	runsBefore := a7f1RunCount(t, env)
	msgsBefore := len(env.messages())
	sessionsBefore := len(env.sessionsByMission())
	objectsBefore := a7f1ObjectCount(t, env)

	env.h.failClosed.Store(true)

	mission = env.storedMission()
	if _, err := env.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_a7f1_fc_dispatch", Action: protocol.CommandDispatch,
		ExpectedRev: mission.Rev, MissionID: env.mission.ID, Slot: "executor",
		ProviderKind: "engine-a", Text: "blocked dispatch", PermissionTier: "readonly",
	}); leaseCode(err) != protocol.CodeStopped {
		t.Fatalf("dispatch while fail-closed err=%v, want STOPPED", err)
	}
	if _, err := env.h.BeginExecution(ctx, job); leaseCode(err) != protocol.CodeStopped {
		t.Fatalf("BeginExecution while fail-closed err=%v, want STOPPED", err)
	}
	if _, err := env.h.AcquireLease(ctx, env.mission.WorkspaceKey, env.attach.SessionID, env.attach.TurnID, time.Minute); leaseCode(err) != protocol.CodeStopped {
		t.Fatalf("AcquireLease while fail-closed err=%v, want STOPPED", err)
	}
	if _, err := env.h.RenewLease(ctx, env.mission.WorkspaceKey, env.attach.SessionID, env.attach.TurnID, 1, time.Minute); leaseCode(err) != protocol.CodeStopped {
		t.Fatalf("RenewLease while fail-closed err=%v, want STOPPED", err)
	}
	if err := env.h.CheckLease(ctx, env.mission.WorkspaceKey, env.attach.SessionID, env.attach.TurnID, 1); leaseCode(err) != protocol.CodeStopped {
		t.Fatalf("CheckLease while fail-closed err=%v, want STOPPED", err)
	}
	if err := env.h.FinishExecution(ctx, protocol.ExecutionFinish{SessionID: env.attach.SessionID}); leaseCode(err) != protocol.CodeStopped {
		t.Fatalf("FinishExecution while fail-closed err=%v, want STOPPED", err)
	}
	if err := env.h.ReportExecutionDone(ctx, protocol.RunDoneReport{
		MissionID: env.mission.ID, RunID: env.run.ID, Summary: "blocked done",
	}); leaseCode(err) != protocol.CodeStopped {
		t.Fatalf("ReportExecutionDone while fail-closed err=%v, want STOPPED", err)
	}
	if err := env.h.ReportExecutionFailed(ctx, protocol.RunFailedReport{
		MissionID: env.mission.ID, RunID: env.run.ID,
	}); leaseCode(err) != protocol.CodeStopped {
		t.Fatalf("ReportExecutionFailed while fail-closed err=%v, want STOPPED", err)
	}
	if err := env.h.ReportExecutionProgress(ctx, protocol.RunProgressReport{
		MissionID: env.mission.ID, RunID: env.run.ID, Text: "blocked progress",
	}); leaseCode(err) != protocol.CodeStopped {
		t.Fatalf("ReportExecutionProgress while fail-closed err=%v, want STOPPED", err)
	}
	if _, err := env.h.StoreExecutionArtifact(ctx, protocol.RunArtifactInput{
		MissionID: env.mission.ID, RunID: env.run.ID, MediaType: "text/plain",
		Data: []byte("blocked artifact"),
	}); leaseCode(err) != protocol.CodeStopped {
		t.Fatalf("StoreExecutionArtifact while fail-closed err=%v, want STOPPED", err)
	}
	if _, err := env.h.HandleDeviceCommand(ctx, dev.ID, handoffDecideCommand(gate, "cmd_a7f1_fc_decide", "approve")); leaseCode(err) != protocol.CodeStopped {
		t.Fatalf("decide while fail-closed err=%v, want STOPPED", err)
	}

	if got := env.gate(gate.ID); got.State != "pending_human" || got.ConsumedOp != "" {
		t.Fatalf("fail-closed decide changed gate: %+v", got)
	}
	if _, err := env.leaseRow(t, env.mission.WorkspaceKey); err == nil {
		t.Fatal("fail-closed AcquireLease persisted a lease")
	}
	if got := a7f1RunCount(t, env); got != runsBefore {
		t.Fatalf("fail-closed entrypoints created runs: before=%d after=%d", runsBefore, got)
	}
	if got := len(env.messages()); got != msgsBefore {
		t.Fatalf("fail-closed entrypoints appended messages: before=%d after=%d", msgsBefore, got)
	}
	if got := len(env.sessionsByMission()); got != sessionsBefore {
		t.Fatalf("fail-closed entrypoints created sessions: before=%d after=%d", sessionsBefore, got)
	}
	if got := a7f1ObjectCount(t, env); got != objectsBefore {
		t.Fatalf("fail-closed artifact store wrote objects: before=%d after=%d", objectsBefore, got)
	}
}

func TestWave7f1CommandRearmClearsFailClosedOnlyOnNonReplay(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	ctx := context.Background()
	dev, _ := pairTestDevice(t, env, "mac", "macos")
	stop, err := env.h.Stop(ctx, "stop before rearm")
	if err != nil {
		t.Fatalf("Stop: %v", err)
	}
	rearm := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_a7f1_rearm_replay", Action: protocol.CommandRearm,
		ExpectedRev: stop.Rev, ExpectedEpoch: stop.Epoch,
	}
	first, err := env.h.HandleDeviceCommand(ctx, dev.ID, rearm)
	if err != nil || first.Replay {
		t.Fatalf("first rearm = %+v err=%v", first, err)
	}

	env.h.failClosed.Store(true)
	replay, err := env.h.HandleDeviceCommand(ctx, dev.ID, rearm)
	if err != nil || !replay.Replay {
		t.Fatalf("rearm replay = %+v err=%v", replay, err)
	}
	if !env.h.failClosed.Load() {
		t.Fatal("idempotent rearm replay cleared failClosed")
	}

	ctrl, err := env.h.ControlState(ctx)
	if err != nil {
		t.Fatalf("ControlState: %v", err)
	}
	fresh := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_a7f1_rearm_fresh", Action: protocol.CommandRearm,
		ExpectedRev: ctrl.Rev, ExpectedEpoch: ctrl.Epoch,
	}
	resp, err := env.h.HandleDeviceCommand(ctx, dev.ID, fresh)
	if err != nil || resp.Replay {
		t.Fatalf("fresh rearm = %+v err=%v", resp, err)
	}
	if env.h.failClosed.Load() {
		t.Fatal("valid non-replay rearm did not clear failClosed")
	}
}

func TestWave7f1HubRearmClearsFailClosedOnlyAfterCommit(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	ctx := context.Background()
	stop, err := env.h.Stop(ctx, "stop before hub rearm")
	if err != nil {
		t.Fatalf("Stop: %v", err)
	}
	env.h.failClosed.Store(true)
	if _, err := env.h.Rearm(ctx, stop.Epoch-1); leaseCode(err) != protocol.CodeStaleEpoch {
		t.Fatalf("stale Rearm err=%v, want STALE_EPOCH", err)
	}
	if !env.h.failClosed.Load() {
		t.Fatal("failed Rearm cleared failClosed")
	}
	if _, err := env.h.Rearm(ctx, stop.Epoch); err != nil {
		t.Fatalf("Rearm: %v", err)
	}
	if env.h.failClosed.Load() {
		t.Fatal("successful Rearm did not clear failClosed")
	}
}

// --- P1-04 Stop msg_id idempotency -----------------------------------------

func TestWave7f1StopCommandMsgIDIsIdempotentAcrossRearm(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	ctx := context.Background()
	dev, _ := pairTestDevice(t, env, "mac", "macos")
	hook, calls := a7f1HookRecorder()
	env.h.SetStopHook(hook)
	var pushCount atomic.Int64
	pushes := make(chan protocol.EventView, 8)
	env.h.SetPushEventHook(func(ev protocol.EventView) {
		pushCount.Add(1)
		pushes <- ev
	})
	before, err := env.h.ControlState(ctx)
	if err != nil {
		t.Fatalf("ControlState: %v", err)
	}

	first, err := env.h.StopCommand(ctx, dev.ID, "stop_msg_1", "idempotent stop")
	if err != nil {
		t.Fatalf("first StopCommand: %v", err)
	}
	if !first.Stopped || first.Epoch != before.Epoch+1 || first.Rev <= before.Rev || first.EventSeq == 0 {
		t.Fatalf("first StopCommand view = %+v, before=%+v", first, before)
	}
	if got := calls(); len(got) != 1 || got[0] != before.Epoch {
		t.Fatalf("StopHook calls = %v, want [%d]", got, before.Epoch)
	}

	var op store.Operation
	if err := env.st.Read(ctx, func(q *store.Queries) error {
		var e error
		op, e = q.GetOperationByMsg(ctx, "device:"+dev.ID, "stop_msg_1")
		return e
	}); err != nil {
		t.Fatalf("read stop operation: %v", err)
	}
	if op.Kind != "stop" || op.State != "completed" || op.MsgID != "stop_msg_1" ||
		op.PrincipalID != "device:"+dev.ID || op.Epoch != first.Epoch || op.RequestHash == "" {
		t.Fatalf("persisted stop operation = %+v", op)
	}
	var cached ControlView
	if err := json.Unmarshal([]byte(op.ResultJSON), &cached); err != nil {
		t.Fatalf("decode stop receipt: %v", err)
	}
	if cached != first {
		t.Fatalf("persisted stop receipt = %+v, want %+v", cached, first)
	}

	select {
	case ev := <-pushes:
		if ev.Kind != "control.stopped" || ev.EntityRef != "control:global" {
			t.Fatalf("stop push event = %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first StopCommand did not fire control.stopped push")
	}
	if got := pushCount.Load(); got != 1 {
		t.Fatalf("push count after first stop = %d, want 1", got)
	}

	rearm := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_a7f1_rearm_after_stop", Action: protocol.CommandRearm,
		ExpectedRev: first.Rev, ExpectedEpoch: first.Epoch,
	}
	if resp, err := env.h.HandleDeviceCommand(ctx, dev.ID, rearm); err != nil || resp.Replay {
		t.Fatalf("rearm = %+v err=%v", resp, err)
	}
	rearmed, err := env.h.ControlState(ctx)
	if err != nil {
		t.Fatalf("ControlState after rearm: %v", err)
	}
	if rearmed.Stopped || rearmed.Epoch != first.Epoch || rearmed.Rev != first.Rev+1 {
		t.Fatalf("control after rearm = %+v", rearmed)
	}

	replayed, err := env.h.StopCommand(ctx, dev.ID, "stop_msg_1", "idempotent stop")
	if err != nil {
		t.Fatalf("replayed StopCommand: %v", err)
	}
	if replayed != first {
		t.Fatalf("replayed StopCommand view = %+v, want %+v", replayed, first)
	}
	after, err := env.h.ControlState(ctx)
	if err != nil {
		t.Fatalf("ControlState after replay: %v", err)
	}
	if after.Stopped || after.Epoch != rearmed.Epoch || after.Rev != rearmed.Rev {
		t.Fatalf("replayed Stop changed control state: after=%+v rearmed=%+v", after, rearmed)
	}
	if got := calls(); len(got) != 2 || got[0] != before.Epoch || got[1] != first.Epoch-1 {
		t.Fatalf("StopHook calls after replay = %v", got)
	}
	if got := pushCount.Load(); got != 1 {
		t.Fatalf("replayed Stop fired duplicate push: count=%d, want 1", got)
	}
	if got := len(eventsOfKind(env, "control.stopped")); got != 1 {
		t.Fatalf("control.stopped events = %d, want 1", got)
	}

	if _, err := env.h.StopCommand(ctx, dev.ID, "stop_msg_1", "different reason"); leaseCode(err) != protocol.CodeIDConflict {
		t.Fatalf("conflicting stop reason err=%v, want ID_CONFLICT", err)
	}
	afterConflict, err := env.h.ControlState(ctx)
	if err != nil {
		t.Fatalf("ControlState after conflict: %v", err)
	}
	if afterConflict != after {
		t.Fatalf("conflicting stop changed control state: before=%+v after=%+v", after, afterConflict)
	}

	// A msg_id already used by another action in the same device namespace is
	// also a conflict for Stop.
	mission := env.storedMission()
	if _, err := env.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "stop_msg_used_by_post", Action: protocol.CommandPost,
		MissionID: env.mission.ID, Text: "hello", ExpectedRev: mission.Rev,
	}); err != nil {
		t.Fatalf("post: %v", err)
	}
	if _, err := env.h.StopCommand(ctx, dev.ID, "stop_msg_used_by_post", "idempotent stop"); leaseCode(err) != protocol.CodeIDConflict {
		t.Fatalf("stop reusing post msg_id err=%v, want ID_CONFLICT", err)
	}
	afterKindConflict, err := env.h.ControlState(ctx)
	if err != nil {
		t.Fatalf("ControlState after kind conflict: %v", err)
	}
	if afterKindConflict != after {
		t.Fatalf("kind-conflicting stop changed control state: before=%+v after=%+v", after, afterKindConflict)
	}
}

func TestWave7f1StopCommandConflictsAndEmptyMsgIDFallback(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	ctx := context.Background()
	dev, _ := pairTestDevice(t, env, "mac", "macos")
	before, err := env.h.ControlState(ctx)
	if err != nil {
		t.Fatalf("ControlState: %v", err)
	}

	mission := env.storedMission()
	if _, err := env.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_a7f1_stop_shared_msg", Action: protocol.CommandPost,
		MissionID: env.mission.ID, Text: "hello", ExpectedRev: mission.Rev,
	}); err != nil {
		t.Fatalf("post: %v", err)
	}
	if _, err := env.h.StopCommand(ctx, dev.ID, "cmd_a7f1_stop_shared_msg", "conflict"); leaseCode(err) != protocol.CodeIDConflict {
		t.Fatalf("stop reusing post msg_id err=%v, want ID_CONFLICT", err)
	}
	afterConflict, err := env.h.ControlState(ctx)
	if err != nil {
		t.Fatalf("ControlState after conflict: %v", err)
	}
	if afterConflict != before {
		t.Fatalf("conflicting stop changed control: before=%+v after=%+v", before, afterConflict)
	}

	for _, msgID := range []string{" ", " bad", "bad "} {
		if _, err := env.h.StopCommand(ctx, dev.ID, msgID, "invalid"); leaseCode(err) != protocol.CodeInvalidArgument {
			t.Fatalf("invalid msg_id %q err=%v, want INVALID_ARGUMENT", msgID, err)
		}
	}
	if afterInvalid, err := env.h.ControlState(ctx); err != nil || afterInvalid != before {
		t.Fatalf("invalid StopCommand mutated control: before=%+v after=%+v err=%v", before, afterInvalid, err)
	}

	hook, calls := a7f1HookRecorder()
	env.h.SetStopHook(hook)
	fallback, err := env.h.StopCommand(ctx, dev.ID, "", "empty msg id fallback")
	if err != nil {
		t.Fatalf("StopCommand without msg_id: %v", err)
	}
	if !fallback.Stopped || fallback.Epoch != before.Epoch+1 || fallback.EventSeq == 0 {
		t.Fatalf("empty msg_id fallback = %+v, before=%+v", fallback, before)
	}
	if got := calls(); len(got) != 1 || got[0] != before.Epoch {
		t.Fatalf("fallback StopHook calls = %v, want [%d]", got, before.Epoch)
	}
}

func TestWave7f1StopCommandWriteFailureLatchesAndNotifies(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	dev, _ := pairTestDevice(t, env, "mac", "macos")
	hook, calls := a7f1HookRecorder()
	env.h.SetStopHook(hook)
	if err := env.st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	if _, err := env.h.StopCommand(context.Background(), dev.ID, "stop_msg_fail", "db unavailable"); err == nil {
		t.Fatal("StopCommand succeeded with a closed store")
	} else if leaseCode(err) != protocol.CodeInternal {
		t.Fatalf("StopCommand error code = %q, want %q", leaseCode(err), protocol.CodeInternal)
	}
	if !env.h.failClosed.Load() {
		t.Fatal("failed StopCommand did not latch failClosed")
	}
	if got := calls(); len(got) != 1 || got[0] != -1 {
		t.Fatalf("StopHook calls after failed StopCommand = %v, want [-1]", got)
	}
}

// --- P0-03 RenewLease ownership --------------------------------------------

func TestWave7f1RenewLeaseRequiresLiveSessionTurnAndRun(t *testing.T) {
	ctx := context.Background()
	base := time.Unix(1700003000, 0).UTC()
	workspace := "repo:a7f1-renew"
	setup := func(t *testing.T) (*testEnv, string) {
		t.Helper()
		env := newTestEnv(t, nil, nil)
		env.h.now = func() time.Time { return base }
		lease, err := env.h.AcquireLease(ctx, workspace, env.attach.SessionID, env.attach.TurnID, time.Minute)
		if err != nil {
			t.Fatalf("AcquireLease: %v", err)
		}
		if lease.Fence != 1 || lease.OwnerSession != env.attach.SessionID || lease.TurnID != env.attach.TurnID {
			t.Fatalf("initial lease = %+v", lease)
		}
		return env, workspace
	}
	cases := []struct {
		name   string
		code   string
		mutate func(t *testing.T, env *testEnv) error
	}{
		{
			name: "inactive session",
			code: protocol.CodeStaleGeneration,
			mutate: func(t *testing.T, env *testEnv) error {
				sess := getSession(t, env, env.attach.SessionID)
				sess.Active = false
				return env.st.Write(ctx, func(q *store.Queries) error { return q.SaveSession(ctx, sess) })
			},
		},
		{
			name: "cleared active turn",
			code: protocol.CodeSessionBusy,
			mutate: func(t *testing.T, env *testEnv) error {
				sess := getSession(t, env, env.attach.SessionID)
				sess.ActiveTurnID = ""
				return env.st.Write(ctx, func(q *store.Queries) error { return q.SaveSession(ctx, sess) })
			},
		},
		{
			name: "changed active turn",
			code: protocol.CodeSessionBusy,
			mutate: func(t *testing.T, env *testEnv) error {
				sess := getSession(t, env, env.attach.SessionID)
				sess.ActiveTurnID = "trn_someone_else"
				return env.st.Write(ctx, func(q *store.Queries) error { return q.SaveSession(ctx, sess) })
			},
		},
		{
			name: "inactive run",
			code: protocol.CodeRunInactive,
			mutate: func(t *testing.T, env *testEnv) error {
				var run store.Run
				if err := env.st.Read(ctx, func(q *store.Queries) error {
					var e error
					run, e = q.GetRun(ctx, env.run.ID)
					return e
				}); err != nil {
					return err
				}
				run.State = "needs_human"
				return env.st.Write(ctx, func(q *store.Queries) error { return q.SaveRun(ctx, run) })
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env, workspaceKey := setup(t)
			if err := tc.mutate(t, env); err != nil {
				t.Fatalf("mutate: %v", err)
			}
			env.h.now = func() time.Time { return base.Add(20 * time.Second) }
			before, err := env.leaseRow(t, workspaceKey)
			if err != nil {
				t.Fatalf("read lease before: %v", err)
			}
			eventsBefore := len(eventsForEntity(env, "lease.acquired", workspaceKey))
			if _, err := env.h.RenewLease(ctx, workspaceKey, env.attach.SessionID, env.attach.TurnID, 1, 2*time.Minute); leaseCode(err) != tc.code {
				t.Fatalf("RenewLease with %s err=%v, want %s", tc.name, err, tc.code)
			}
			after, err := env.leaseRow(t, workspaceKey)
			if err != nil {
				t.Fatalf("read lease after: %v", err)
			}
			if after != before {
				t.Fatalf("rejected renewal mutated lease row: before=%+v after=%+v", before, after)
			}
			if got := len(eventsForEntity(env, "lease.acquired", workspaceKey)); got != eventsBefore {
				t.Fatalf("rejected renewal appended lease.acquired events: %d, want %d", got, eventsBefore)
			}
		})
	}

	t.Run("matching live session still renews", func(t *testing.T) {
		env, workspaceKey := setup(t)
		env.h.now = func() time.Time { return base.Add(20 * time.Second) }
		before, err := env.leaseRow(t, workspaceKey)
		if err != nil {
			t.Fatalf("read lease before: %v", err)
		}
		renewed, err := env.h.RenewLease(ctx, workspaceKey, env.attach.SessionID, env.attach.TurnID, 1, 2*time.Minute)
		if err != nil {
			t.Fatalf("RenewLease matching live session: %v", err)
		}
		if renewed.Fence != before.Fence || renewed.Rev != before.Rev+1 ||
			renewed.ExpiresAt != nowRFC(base.Add(20*time.Second+2*time.Minute).UnixMilli()) {
			t.Fatalf("renewed lease = %+v, before=%+v", renewed, before)
		}
	})
}

// --- P0-04 workspace scope digest -------------------------------------------

func TestWave7f1WorkspaceScopeDigestCanonicalization(t *testing.T) {
	canonical := protocol.WorkspaceBinding{
		WorkspaceKey: "repo:alpha", PrimaryPath: " /tmp/proj/../proj ",
		ExtraPaths:        []string{"/tmp/b", " /tmp/a ", "", "/tmp/b/"},
		ProviderHints:     map[string]string{" model ": " high ", "sandbox": " on "},
		DefaultPermission: "readonly", Rev: 1,
	}
	equivalent := protocol.WorkspaceBinding{
		WorkspaceKey: "repo:beta", PrimaryPath: "/tmp/proj",
		ExtraPaths:        []string{"/tmp/a", "/tmp/b"},
		ProviderHints:     map[string]string{"sandbox": "on", "model": "high"},
		DefaultPermission: "workspace", Rev: 9,
	}
	digest := workspaceScopeDigest(canonical)
	if got := workspaceScopeDigest(equivalent); got != digest {
		t.Fatalf("normalized equivalent digest = %q, want %q", got, digest)
	}
	if !strings.HasPrefix(digest, "wsscope:v1:") || len(digest) != len("wsscope:v1:")+64 {
		t.Fatalf("digest format = %q", digest)
	}
	for _, r := range digest[len("wsscope:v1:"):] {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			t.Fatalf("digest hex contains invalid rune %q: %q", r, digest)
		}
	}
	if workspaceScopeUnbound != "wsscope:v1:unbound" {
		t.Fatalf("unbound sentinel = %q", workspaceScopeUnbound)
	}
	variants := map[string]protocol.WorkspaceBinding{}
	v := equivalent
	v.PrimaryPath = "/tmp/other"
	variants["changed primary"] = v
	v = equivalent
	v.ExtraPaths = []string{"/tmp/a", "/tmp/b", "/tmp/c"}
	variants["added extra"] = v
	v = equivalent
	v.ProviderHints = map[string]string{"sandbox": "on", "model": "low"}
	variants["changed hint"] = v
	for name, variant := range variants {
		if got := workspaceScopeDigest(variant); got == digest {
			t.Fatalf("%s kept the same digest", name)
		}
	}
}

func TestWave7f1HandoffSubjectIncludesWorkspaceScopeDigest(t *testing.T) {
	proposal := protocol.HandoffDispatchProposal{
		MissionID: "mis_a7f1", RunID: "run_a7f1", SourceSessionID: "ses_source",
		SourceSlot: "orchestrator", TargetSlot: "executor", SessionMode: "resume",
		PermissionTier: "workspace", Prompt: "实施施工单",
	}
	const digestA = "wsscope:v1:aaaa"
	const digestB = "wsscope:v1:bbbb"
	gotA, pe := handoffSubject(proposal, "engine-a", digestA, 3, 1700000000000)
	if pe != nil {
		t.Fatalf("handoffSubject digestA: %v", pe)
	}
	gotB, pe := handoffSubject(proposal, "engine-a", digestB, 3, 1700000000000)
	if pe != nil {
		t.Fatalf("handoffSubject digestB: %v", pe)
	}
	gotA2, _ := handoffSubject(proposal, "engine-a", digestA, 3, 1700000000000)
	if gotA != gotA2 {
		t.Fatalf("handoffSubject is not deterministic: %q vs %q", gotA, gotA2)
	}
	if gotA == gotB {
		t.Fatal("handoffSubject ignores workspace_scope_digest")
	}
	fields := map[string]any{
		"mission_id": proposal.MissionID, "run_id": proposal.RunID,
		"target_slot": proposal.TargetSlot, "target_provider": "engine-a",
		"session_mode": proposal.SessionMode, "permission_tier": proposal.PermissionTier,
		"prompt_digest":     protocol.SHA256Hex([]byte(proposal.Prompt)),
		"native_session_id": proposal.NativeSessionID,
		"source_slot":       proposal.SourceSlot, "source_session_id": proposal.SourceSessionID,
		"epoch": int64(3), "expires_at": int64(1700000000000),
	}
	want, pe := canonicalSHA(withDigest(fields, digestA))
	if pe != nil {
		t.Fatalf("canonicalSHA: %v", pe)
	}
	if gotA != want {
		t.Fatalf("handoffSubject = %q, want %q", gotA, want)
	}
	without, _ := canonicalSHA(fields)
	if without == gotA {
		t.Fatal("handoffSubject matches a digest that omits workspace_scope_digest")
	}

	role := store.RoleProfile{Slot: "executor", ProviderKind: "engine-a"}
	mission := store.Mission{ID: proposal.MissionID, WorkspaceKey: "repo:alpha"}
	payload := handoffPayloadFor(proposal, role, mission, "gate_a7f1", digestA, 1700000000000)
	if payload.Job.WorkspaceScopeDigest != digestA {
		t.Fatalf("handoff job digest = %q, want %q", payload.Job.WorkspaceScopeDigest, digestA)
	}
	if payload.Job.GateID != "gate_a7f1" || payload.Job.MissionID != mission.ID ||
		payload.Job.WorkspaceKey != mission.WorkspaceKey {
		t.Fatalf("handoff job identity changed: %+v", payload.Job)
	}
}

func withDigest(fields map[string]any, digest string) map[string]any {
	out := make(map[string]any, len(fields)+1)
	for k, v := range fields {
		out[k] = v
	}
	out["workspace_scope_digest"] = digest
	return out
}

func TestWave7f1DispatchCommandPinsWorkspaceScopeDigestAndEpoch(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	ctx := context.Background()
	dev, _ := pairTestDevice(t, env, "mac", "macos")
	primary := t.TempDir()
	a7f1UpsertWorkspace(t, env, dev.ID, "cmd_a7f1_dp_ws", 0, env.mission.WorkspaceKey, primary, nil, nil)
	digest := a7f1DigestOfBinding(t, env, env.mission.WorkspaceKey)
	ctrl, err := env.h.ControlState(ctx)
	if err != nil {
		t.Fatalf("ControlState: %v", err)
	}
	jobs := make(chan protocol.DispatchJob, 4)
	env.h.SetDispatchHook(func(job protocol.DispatchJob) { jobs <- job })
	nextJob := func(t *testing.T) protocol.DispatchJob {
		t.Helper()
		select {
		case job := <-jobs:
			return job
		case <-time.After(2 * time.Second):
			t.Fatal("dispatch hook did not fire")
			return protocol.DispatchJob{}
		}
	}

	for _, permission := range []string{"readonly", "workspace"} {
		t.Run(permission, func(t *testing.T) {
			mission := env.storedMission()
			if _, err := env.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
				V: protocol.Version, MsgID: "cmd_a7f1_dp_" + permission, Action: protocol.CommandDispatch,
				ExpectedRev: mission.Rev, MissionID: env.mission.ID, Slot: "executor",
				ProviderKind: "engine-a", Text: "scope " + permission, PermissionTier: permission,
			}); err != nil {
				t.Fatalf("dispatch %s: %v", permission, err)
			}
			job := nextJob(t)
			if job.WorkspaceScopeDigest != digest || job.Epoch != ctrl.Epoch {
				t.Fatalf("%s job scope = digest:%q epoch:%d, want %q/%d", permission,
					job.WorkspaceScopeDigest, job.Epoch, digest, ctrl.Epoch)
			}
			op := env.operationByID(t, job.OperationID)
			if op.Epoch != ctrl.Epoch {
				t.Fatalf("%s operation epoch = %d, want %d", permission, op.Epoch, ctrl.Epoch)
			}
			var payload map[string]any
			if err := json.Unmarshal([]byte(op.PayloadJSON), &payload); err != nil {
				t.Fatalf("decode dispatch payload: %v", err)
			}
			if payload["workspace_scope_digest"] != digest {
				t.Fatalf("%s dispatch operating missing digest: %v", permission, payload)
			}
		})
	}

	const prompt = "write with one-shot elevation"
	mission := env.storedMission()
	if _, err := env.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_a7f1_dp_elevated", Action: protocol.CommandDispatch,
		ExpectedRev: mission.Rev, MissionID: env.mission.ID, Slot: "executor",
		ProviderKind: "engine-a", Text: prompt, PermissionTier: "elevated_once",
	}); err != nil {
		t.Fatalf("dispatch elevated: %v", err)
	}
	var gate store.Gate
	for _, g := range env.gates() {
		if g.Kind == "risk" {
			gate = g
		}
	}
	if gate.ID == "" {
		t.Fatal("elevated_once gate not created")
	}
	var payload elevatedDispatchPayload
	if err := json.Unmarshal([]byte(gate.PayloadJSON), &payload); err != nil {
		t.Fatalf("decode elevated payload: %v", err)
	}
	if payload.Job.WorkspaceScopeDigest != digest || payload.Job.Epoch != ctrl.Epoch {
		t.Fatalf("elevated job scope = digest:%q epoch:%d, want %q/%d",
			payload.Job.WorkspaceScopeDigest, payload.Job.Epoch, digest, ctrl.Epoch)
	}
	op := env.operationByID(t, payload.Job.OperationID)
	if op.Epoch != ctrl.Epoch {
		t.Fatalf("elevated operation epoch = %d, want %d", op.Epoch, ctrl.Epoch)
	}
	var opPayload map[string]any
	if err := json.Unmarshal([]byte(op.PayloadJSON), &opPayload); err != nil {
		t.Fatalf("decode elevated operation payload: %v", err)
	}
	if opPayload["workspace_scope_digest"] != digest {
		t.Fatalf("elevated dispatch operation missing digest: %v", opPayload)
	}
	subjectFields := map[string]any{
		"mission_id": env.mission.ID, "run_id": payload.Job.RunID, "slot": "executor",
		"permission_tier": "elevated_once", "prompt_digest": protocol.SHA256Hex([]byte(prompt)),
		"native_ref": "", "epoch": ctrl.Epoch, "expires_at": gate.ExpiresAt,
		"model": "", "reasoning_effort": "", "attachment_ids": []string(nil),
	}
	wantSubject, pe := canonicalSHA(withDigest(subjectFields, digest))
	if pe != nil {
		t.Fatalf("canonicalSHA: %v", pe)
	}
	if gate.SubjectHash != wantSubject {
		t.Fatalf("elevated subject = %q, want %q", gate.SubjectHash, wantSubject)
	}
	otherSubject, _ := canonicalSHA(withDigest(subjectFields, workspaceScopeUnbound))
	if gate.SubjectHash == otherSubject {
		t.Fatal("elevated subject is not bound to the workspace scope digest")
	}

	if _, err := env.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_a7f1_dp_elevated_decide", Action: protocol.CommandDecide,
		GateID: gate.ID, ExpectedRev: gate.Rev, Subject: gate.SubjectHash, Decision: "approve",
	}); err != nil {
		t.Fatalf("approve elevated gate: %v", err)
	}
	job := nextJob(t)
	if job.GateID != gate.ID || job.WorkspaceScopeDigest != digest || job.Epoch != ctrl.Epoch {
		t.Fatalf("approved elevated job = %+v", job)
	}
}

func TestWave7f1HandoffAndRetryProposalsPinScopeDigestAndEpoch(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	ctx := context.Background()
	seedHandoffRoles(t, env)
	dev, _ := pairTestDevice(t, env, "mac", "macos")
	primary := t.TempDir()
	a7f1UpsertWorkspace(t, env, dev.ID, "cmd_a7f1_hp_ws", 0, env.mission.WorkspaceKey, primary, nil, nil)
	digest := a7f1DigestOfBinding(t, env, env.mission.WorkspaceKey)
	ctrl, err := env.h.ControlState(ctx)
	if err != nil {
		t.Fatalf("ControlState: %v", err)
	}
	jobs := make(chan protocol.DispatchJob, 4)
	env.h.SetDispatchHook(func(job protocol.DispatchJob) { jobs <- job })
	nextJob := func(t *testing.T) protocol.DispatchJob {
		t.Helper()
		select {
		case job := <-jobs:
			return job
		case <-time.After(2 * time.Second):
			t.Fatal("dispatch hook did not fire")
			return protocol.DispatchJob{}
		}
	}

	proposal := protocol.HandoffDispatchProposal{
		MissionID: env.mission.ID, RunID: env.run.ID, SourceSessionID: env.attach.SessionID,
		SourceSlot: "orchestrator", TargetSlot: "executor", SessionMode: "new",
		PermissionTier: "readonly", Prompt: "handoff prompt",
	}
	gate, payload := proposeHandoffGate(t, env, proposal)
	if payload.Job.WorkspaceScopeDigest != digest || payload.Job.Epoch != ctrl.Epoch {
		t.Fatalf("handoff job scope = digest:%q epoch:%d, want %q/%d",
			payload.Job.WorkspaceScopeDigest, payload.Job.Epoch, digest, ctrl.Epoch)
	}
	wantSubject, pe := handoffSubject(proposal, "engine-a", digest, ctrl.Epoch, gate.ExpiresAt)
	if pe != nil {
		t.Fatalf("handoffSubject: %v", pe)
	}
	if gate.SubjectHash != wantSubject {
		t.Fatalf("handoff gate subject = %q, want %q", gate.SubjectHash, wantSubject)
	}
	if _, err := env.h.HandleDeviceCommand(ctx, dev.ID, handoffDecideCommand(gate, "cmd_a7f1_hp_handoff_decide", "approve")); err != nil {
		t.Fatalf("approve handoff gate: %v", err)
	}
	handoffJob := nextJob(t)
	if handoffJob.GateID != gate.ID || handoffJob.WorkspaceScopeDigest != digest || handoffJob.Epoch != ctrl.Epoch {
		t.Fatalf("approved handoff job = %+v", handoffJob)
	}
	sess, err := env.h.BeginExecution(ctx, handoffJob)
	if err != nil {
		t.Fatalf("BeginExecution on unchanged binding: %v", err)
	}
	if sess.Epoch != ctrl.Epoch {
		t.Fatalf("handoff execution session epoch = %d, want %d", sess.Epoch, ctrl.Epoch)
	}

	req := protocol.ElevatedRetryProposal{
		MissionID: env.mission.ID, RunID: env.run.ID, OperationID: "op_a7f1_source_retry",
		Slot: "executor", ProviderKind: "engine-a", WorkspaceKey: env.mission.WorkspaceKey,
		Prompt: "retry prompt", NativeSessionID: "native-a7f1",
		ObjectiveRef: "objective:a7f1", Model: "model-a", ReasoningEffort: "high",
	}
	retryGateID, err := env.h.ProposeElevatedRetryGate(ctx, req)
	if err != nil {
		t.Fatalf("ProposeElevatedRetryGate: %v", err)
	}
	retryGate := env.gate(retryGateID)
	var retryPayload elevatedDispatchPayload
	if err := json.Unmarshal([]byte(retryGate.PayloadJSON), &retryPayload); err != nil {
		t.Fatalf("decode retry payload: %v", err)
	}
	if retryPayload.Job.WorkspaceScopeDigest != digest || retryPayload.Job.Epoch != ctrl.Epoch {
		t.Fatalf("retry job scope = digest:%q epoch:%d, want %q/%d",
			retryPayload.Job.WorkspaceScopeDigest, retryPayload.Job.Epoch, digest, ctrl.Epoch)
	}
	retryPrompt := elevatedRetryPrompt(req.Prompt, req.NativeSessionID)
	retrySubjectFields := map[string]any{
		"mission_id": env.mission.ID, "run_id": env.run.ID, "slot": "executor",
		"provider_kind": "engine-a", "permission_tier": "elevated_once",
		"prompt_digest":     protocol.SHA256Hex([]byte(retryPrompt)),
		"native_session_id": req.NativeSessionID, "objective_ref": req.ObjectiveRef,
		"model": "model-a", "reasoning_effort": "high",
		"attachment_ids":      []string(nil),
		"source_operation_id": req.OperationID,
		"epoch":               ctrl.Epoch,
		"expires_at":          retryGate.ExpiresAt,
	}
	wantRetrySubject, pe := canonicalSHA(withDigest(retrySubjectFields, digest))
	if pe != nil {
		t.Fatalf("canonicalSHA retry: %v", pe)
	}
	if retryGate.SubjectHash != wantRetrySubject {
		t.Fatalf("retry gate subject = %q, want %q", retryGate.SubjectHash, wantRetrySubject)
	}
	otherRetrySubject, _ := canonicalSHA(withDigest(retrySubjectFields, workspaceScopeUnbound))
	if retryGate.SubjectHash == otherRetrySubject {
		t.Fatal("retry subject is not bound to the workspace scope digest")
	}
	if _, err := env.h.HandleDeviceCommand(ctx, dev.ID, handoffDecideCommand(retryGate, "cmd_a7f1_hp_retry_decide", "approve")); err != nil {
		t.Fatalf("approve retry gate: %v", err)
	}
	retryJob := nextJob(t)
	if retryJob.GateID != retryGateID || retryJob.WorkspaceScopeDigest != digest || retryJob.Epoch != ctrl.Epoch {
		t.Fatalf("approved retry job = %+v", retryJob)
	}
}

func TestWave7f1RebindRejectsApprovalAndPreventsDispatch(t *testing.T) {
	ctx := context.Background()

	t.Run("handoff approval after rebind stays pending and never dispatches", func(t *testing.T) {
		env := newTestEnv(t, nil, nil)
		seedHandoffRoles(t, env)
		dev, _ := pairTestDevice(t, env, "mac", "macos")
		dirA, dirB := t.TempDir(), t.TempDir()
		a7f1UpsertWorkspace(t, env, dev.ID, "cmd_a7f1_rb_handoff_a", 0, env.mission.WorkspaceKey, dirA, nil, nil)
		digestA := a7f1DigestOfBinding(t, env, env.mission.WorkspaceKey)
		jobs := make(chan protocol.DispatchJob, 4)
		env.h.SetDispatchHook(func(job protocol.DispatchJob) { jobs <- job })
		proposal := protocol.HandoffDispatchProposal{
			MissionID: env.mission.ID, RunID: env.run.ID, SourceSessionID: env.attach.SessionID,
			SourceSlot: "orchestrator", TargetSlot: "executor", SessionMode: "new",
			PermissionTier: "readonly", Prompt: "handoff after rebind",
		}
		gate, payload := proposeHandoffGate(t, env, proposal)
		if payload.Job.WorkspaceScopeDigest != digestA {
			t.Fatalf("handoff job digest = %q, want %q", payload.Job.WorkspaceScopeDigest, digestA)
		}
		a7f1UpsertWorkspace(t, env, dev.ID, "cmd_a7f1_rb_handoff_b", 1, env.mission.WorkspaceKey, dirB, nil, nil)
		if got := a7f1DigestOfBinding(t, env, env.mission.WorkspaceKey); got == digestA {
			t.Fatal("rebinding did not change the scope digest")
		}
		runsBefore := a7f1RunCount(t, env)
		msgsBefore := len(env.messages())
		dispatchesBefore := a7f1CommandDispatchCount(env)

		_, err := env.h.HandleDeviceCommand(ctx, dev.ID, handoffDecideCommand(gate, "cmd_a7f1_rb_handoff_decide", "approve"))
		if leaseCode(err) != protocol.CodeStaleGeneration {
			t.Fatalf("approve handoff after rebind err=%v, want STALE_GENERATION", err)
		}
		stored := env.gate(gate.ID)
		if stored.State != "pending_human" || stored.ConsumedOp != "" {
			t.Fatalf("rejected approval mutated gate: %+v", stored)
		}
		if got := a7f1RunCount(t, env); got != runsBefore {
			t.Fatalf("rejected approval created runs: before=%d after=%d", runsBefore, got)
		}
		if got := len(env.messages()); got != msgsBefore {
			t.Fatalf("rejected approval appended messages: before=%d after=%d", msgsBefore, got)
		}
		if got := a7f1CommandDispatchCount(env); got != dispatchesBefore {
			t.Fatalf("rejected approval recorded a dispatch message: before=%d after=%d", dispatchesBefore, got)
		}
		select {
		case job := <-jobs:
			t.Fatalf("rejected approval dispatched a job: %+v", job)
		default:
		}
	})

	t.Run("direct consume after rebind rejects without consuming", func(t *testing.T) {
		env := newTestEnv(t, nil, nil)
		seedHandoffRoles(t, env)
		dev, _ := pairTestDevice(t, env, "mac", "macos")
		dirA, dirB := t.TempDir(), t.TempDir()
		a7f1UpsertWorkspace(t, env, dev.ID, "cmd_a7f1_rb_consume_a", 0, env.mission.WorkspaceKey, dirA, nil, nil)
		digestA := a7f1DigestOfBinding(t, env, env.mission.WorkspaceKey)
		proposal := protocol.HandoffDispatchProposal{
			MissionID: env.mission.ID, RunID: env.run.ID, SourceSessionID: env.attach.SessionID,
			SourceSlot: "orchestrator", TargetSlot: "executor", SessionMode: "new",
			PermissionTier: "readonly", Prompt: "handoff direct consume",
		}
		gate, payload := proposeHandoffGate(t, env, proposal)
		if payload.Job.WorkspaceScopeDigest != digestA {
			t.Fatalf("handoff job digest = %q, want %q", payload.Job.WorkspaceScopeDigest, digestA)
		}
		approved, err := env.h.decideAs(ctx, DecideInput{
			GateID: gate.ID, ExpectedRev: gate.Rev, Subject: gate.SubjectHash,
			Decision: "approve", DeciderID: "device:" + dev.ID,
		}, "device:"+dev.ID)
		if err != nil {
			t.Fatalf("decideAs approve: %v", err)
		}
		if approved.State != "approved" {
			t.Fatalf("approved gate state = %q", approved.State)
		}
		a7f1UpsertWorkspace(t, env, dev.ID, "cmd_a7f1_rb_consume_b", 1, env.mission.WorkspaceKey, dirB, nil, nil)
		runsBefore := a7f1RunCount(t, env)
		msgsBefore := len(env.messages())

		gv, job, pe := env.h.consumeHandoffDispatch(ctx, env.gate(gate.ID))
		if pe == nil || pe.Code != protocol.CodeStaleGeneration {
			t.Fatalf("consumeHandoffDispatch after rebind = (%+v, %+v, %v), want STALE_GENERATION", gv, job, pe)
		}
		stored := env.gate(gate.ID)
		if stored.State != "approved" || stored.ConsumedOp != "" {
			t.Fatalf("rejected consume mutated gate: %+v", stored)
		}
		if got := a7f1RunCount(t, env); got != runsBefore {
			t.Fatalf("rejected consume created runs: before=%d after=%d", runsBefore, got)
		}
		if got := len(env.messages()); got != msgsBefore {
			t.Fatalf("rejected consume appended messages: before=%d after=%d", msgsBefore, got)
		}
		if got := a7f1CommandDispatchCount(env); got != 0 {
			t.Fatalf("rejected consume recorded command.dispatch count=%d, want 0", got)
		}
	})

	t.Run("elevated_once approval after rebind is rejected and not dispatched", func(t *testing.T) {
		env := newTestEnv(t, nil, nil)
		dev, _ := pairTestDevice(t, env, "mac", "macos")
		dirA, dirB := t.TempDir(), t.TempDir()
		a7f1UpsertWorkspace(t, env, dev.ID, "cmd_a7f1_rb_elev_a", 0, env.mission.WorkspaceKey, dirA, nil, nil)
		digestA := a7f1DigestOfBinding(t, env, env.mission.WorkspaceKey)
		jobs := make(chan protocol.DispatchJob, 4)
		env.h.SetDispatchHook(func(job protocol.DispatchJob) { jobs <- job })
		mission := env.storedMission()
		if _, err := env.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
			V: protocol.Version, MsgID: "cmd_a7f1_rb_elev_dispatch", Action: protocol.CommandDispatch,
			ExpectedRev: mission.Rev, MissionID: env.mission.ID, Slot: "executor",
			ProviderKind: "engine-a", Text: "elevated after rebind", PermissionTier: "elevated_once",
		}); err != nil {
			t.Fatalf("dispatch elevated: %v", err)
		}
		var gate store.Gate
		for _, g := range env.gates() {
			if g.Kind == "risk" {
				gate = g
			}
		}
		if gate.ID == "" {
			t.Fatal("elevated gate not created")
		}
		var payload elevatedDispatchPayload
		if err := json.Unmarshal([]byte(gate.PayloadJSON), &payload); err != nil {
			t.Fatalf("decode elevated payload: %v", err)
		}
		if payload.Job.WorkspaceScopeDigest != digestA {
			t.Fatalf("elevated job digest = %q, want %q", payload.Job.WorkspaceScopeDigest, digestA)
		}
		a7f1UpsertWorkspace(t, env, dev.ID, "cmd_a7f1_rb_elev_b", 1, env.mission.WorkspaceKey, dirB, nil, nil)
		runsBefore := a7f1RunCount(t, env)
		msgsBefore := len(env.messages())
		dispatchesBefore := a7f1CommandDispatchCount(env)
		sessionsBefore := len(env.sessionsByMission())

		_, err := env.h.HandleDeviceCommand(ctx, dev.ID, handoffDecideCommand(gate, "cmd_a7f1_rb_elev_decide", "approve"))
		if leaseCode(err) != protocol.CodeStaleGeneration {
			t.Fatalf("approve elevated after rebind err=%v, want STALE_GENERATION", err)
		}
		stored := env.gate(gate.ID)
		if stored.State != "pending_human" || stored.ConsumedOp != "" {
			t.Fatalf("rejected elevated approval mutated gate: %+v", stored)
		}
		if got := a7f1RunCount(t, env); got != runsBefore {
			t.Fatalf("rejected elevated approval created runs: before=%d after=%d", runsBefore, got)
		}
		if got := len(env.messages()); got != msgsBefore {
			t.Fatalf("rejected elevated approval appended messages: before=%d after=%d", msgsBefore, got)
		}
		if got := a7f1CommandDispatchCount(env); got != dispatchesBefore {
			t.Fatalf("rejected elevated approval recorded a dispatch message: before=%d after=%d", dispatchesBefore, got)
		}
		select {
		case job := <-jobs:
			t.Fatalf("rejected elevated approval dispatched a job: %+v", job)
		default:
		}

		opBefore := env.operationByID(t, payload.Job.OperationID)
		if _, err := env.h.BeginExecution(ctx, payload.Job); leaseCode(err) != protocol.CodeStaleGeneration {
			t.Fatalf("BeginExecution after rebind err=%v, want STALE_GENERATION", err)
		}
		if got := env.operationByID(t, payload.Job.OperationID); got != opBefore {
			t.Fatalf("rejected BeginExecution mutated operation: before=%+v after=%+v", opBefore, got)
		}
		if got := len(env.sessionsByMission()); got != sessionsBefore {
			t.Fatalf("rejected BeginExecution created sessions: before=%d after=%d", sessionsBefore, got)
		}
	})

	t.Run("elevated retry approval after rebind is rejected and not dispatched", func(t *testing.T) {
		env := newTestEnv(t, nil, nil)
		seedHandoffRoles(t, env)
		dev, _ := pairTestDevice(t, env, "mac", "macos")
		dirA, dirB := t.TempDir(), t.TempDir()
		a7f1UpsertWorkspace(t, env, dev.ID, "cmd_a7f1_rb_retry_a", 0, env.mission.WorkspaceKey, dirA, nil, nil)
		jobs := make(chan protocol.DispatchJob, 4)
		env.h.SetDispatchHook(func(job protocol.DispatchJob) { jobs <- job })
		req := protocol.ElevatedRetryProposal{
			MissionID: env.mission.ID, RunID: env.run.ID, OperationID: "op_a7f1_rb_source",
			Slot: "executor", ProviderKind: "engine-a", WorkspaceKey: env.mission.WorkspaceKey,
			Prompt: "retry after rebind",
		}
		gateID, err := env.h.ProposeElevatedRetryGate(ctx, req)
		if err != nil {
			t.Fatalf("ProposeElevatedRetryGate: %v", err)
		}
		gate := env.gate(gateID)
		a7f1UpsertWorkspace(t, env, dev.ID, "cmd_a7f1_rb_retry_b", 1, env.mission.WorkspaceKey, dirB, nil, nil)
		runsBefore := a7f1RunCount(t, env)
		msgsBefore := len(env.messages())

		_, err = env.h.HandleDeviceCommand(ctx, dev.ID, handoffDecideCommand(gate, "cmd_a7f1_rb_retry_decide", "approve"))
		if leaseCode(err) != protocol.CodeStaleGeneration {
			t.Fatalf("approve retry after rebind err=%v, want STALE_GENERATION", err)
		}
		stored := env.gate(gate.ID)
		if stored.State != "pending_human" || stored.ConsumedOp != "" {
			t.Fatalf("rejected retry approval mutated gate: %+v", stored)
		}
		if got := a7f1RunCount(t, env); got != runsBefore {
			t.Fatalf("rejected retry approval created runs: before=%d after=%d", runsBefore, got)
		}
		if got := len(env.messages()); got != msgsBefore {
			t.Fatalf("rejected retry approval appended messages: before=%d after=%d", msgsBefore, got)
		}
		select {
		case job := <-jobs:
			t.Fatalf("rejected retry approval dispatched a job: %+v", job)
		default:
		}
	})
}

func TestWave7f1UnboundHandoffCannotBeBypassedByLaterBinding(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	ctx := context.Background()
	seedHandoffRoles(t, env)
	dev, _ := pairTestDevice(t, env, "mac", "macos")
	ctrl, err := env.h.ControlState(ctx)
	if err != nil {
		t.Fatalf("ControlState: %v", err)
	}
	jobs := make(chan protocol.DispatchJob, 4)
	env.h.SetDispatchHook(func(job protocol.DispatchJob) { jobs <- job })
	proposal := protocol.HandoffDispatchProposal{
		MissionID: env.mission.ID, RunID: env.run.ID, SourceSessionID: env.attach.SessionID,
		SourceSlot: "orchestrator", TargetSlot: "executor", SessionMode: "new",
		PermissionTier: "readonly", Prompt: "unbound handoff",
	}
	gate, payload := proposeHandoffGate(t, env, proposal)
	if payload.Job.WorkspaceScopeDigest != workspaceScopeUnbound {
		t.Fatalf("unbound handoff job digest = %q, want %q", payload.Job.WorkspaceScopeDigest, workspaceScopeUnbound)
	}
	wantSubject, pe := handoffSubject(proposal, "engine-a", workspaceScopeUnbound, ctrl.Epoch, gate.ExpiresAt)
	if pe != nil {
		t.Fatalf("handoffSubject: %v", pe)
	}
	if gate.SubjectHash != wantSubject {
		t.Fatalf("unbound handoff subject = %q, want %q", gate.SubjectHash, wantSubject)
	}

	// Binding the workspace after the proposal must not make the unbound
	// approval executable.
	a7f1UpsertWorkspace(t, env, dev.ID, "cmd_a7f1_late_binding", 0, env.mission.WorkspaceKey, t.TempDir(), nil, nil)
	runsBefore := a7f1RunCount(t, env)
	msgsBefore := len(env.messages())
	_, err = env.h.HandleDeviceCommand(ctx, dev.ID, handoffDecideCommand(gate, "cmd_a7f1_late_binding_decide", "approve"))
	if leaseCode(err) != protocol.CodeStaleGeneration {
		t.Fatalf("approve handoff proposed while unbound err=%v, want STALE_GENERATION", err)
	}
	stored := env.gate(gate.ID)
	if stored.State != "pending_human" || stored.ConsumedOp != "" {
		t.Fatalf("rejected unbound approval mutated gate: %+v", stored)
	}
	if got := a7f1RunCount(t, env); got != runsBefore {
		t.Fatalf("rejected unbound approval created runs: before=%d after=%d", runsBefore, got)
	}
	if got := len(env.messages()); got != msgsBefore {
		t.Fatalf("rejected unbound approval appended messages: before=%d after=%d", msgsBefore, got)
	}
	select {
	case job := <-jobs:
		t.Fatalf("rejected unbound approval dispatched a job: %+v", job)
	default:
	}
}

func TestWave7f1BeginExecutionValidatesScopeDigestAndPersistsTurn(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	ctx := context.Background()
	dev, _ := pairTestDevice(t, env, "mac", "macos")
	primary := t.TempDir()
	extraA, extraB := t.TempDir(), t.TempDir()
	a7f1UpsertWorkspace(t, env, dev.ID, "cmd_a7f1_be_ws1", 0, env.mission.WorkspaceKey, primary, []string{extraA, extraB}, nil)
	digest1 := a7f1DigestOfBinding(t, env, env.mission.WorkspaceKey)
	ctrl, err := env.h.ControlState(ctx)
	if err != nil {
		t.Fatalf("ControlState: %v", err)
	}
	jobs := make(chan protocol.DispatchJob, 8)
	env.h.SetDispatchHook(func(job protocol.DispatchJob) { jobs <- job })
	dispatch := func(t *testing.T, msgID string) protocol.DispatchJob {
		t.Helper()
		mission := env.storedMission()
		if _, err := env.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
			V: protocol.Version, MsgID: msgID, Action: protocol.CommandDispatch,
			ExpectedRev: mission.Rev, MissionID: env.mission.ID, Slot: "executor",
			ProviderKind: "engine-a", Text: "scope test", PermissionTier: "readonly",
		}); err != nil {
			t.Fatalf("dispatch %s: %v", msgID, err)
		}
		select {
		case job := <-jobs:
			return job
		case <-time.After(2 * time.Second):
			t.Fatal("dispatch hook did not fire")
			return protocol.DispatchJob{}
		}
	}

	job1 := dispatch(t, "cmd_a7f1_be_dispatch1")
	if job1.WorkspaceScopeDigest != digest1 {
		t.Fatalf("job1 digest = %q, want %q", job1.WorkspaceScopeDigest, digest1)
	}
	sess1, err := env.h.BeginExecution(ctx, job1)
	if err != nil {
		t.Fatalf("BeginExecution(job1): %v", err)
	}
	if sess1.Epoch != ctrl.Epoch || sess1.TurnID == "" {
		t.Fatalf("BeginExecution session = %+v, want epoch %d and a turn", sess1, ctrl.Epoch)
	}
	op1 := env.operationByID(t, job1.OperationID)
	if op1.State != "running" || op1.SessionID != sess1.SessionID || op1.TurnID != sess1.TurnID {
		t.Fatalf("operation after BeginExecution = %+v, want running with session=%s turn=%s",
			op1, sess1.SessionID, sess1.TurnID)
	}

	// Reordering extra paths must not change the frozen digest.
	a7f1UpsertWorkspace(t, env, dev.ID, "cmd_a7f1_be_ws2", 1, env.mission.WorkspaceKey, primary, []string{extraB, extraA}, nil)
	if got := a7f1DigestOfBinding(t, env, env.mission.WorkspaceKey); got != digest1 {
		t.Fatalf("reordered extras digest = %q, want %q", got, digest1)
	}
	job2 := dispatch(t, "cmd_a7f1_be_dispatch2")
	if job2.WorkspaceScopeDigest != digest1 {
		t.Fatalf("job2 digest = %q, want %q", job2.WorkspaceScopeDigest, digest1)
	}
	sess2, err := env.h.BeginExecution(ctx, job2)
	if err != nil {
		t.Fatalf("BeginExecution(job2) with reordered extras: %v", err)
	}

	// Changing provider hints changes the digest and rejects earlier jobs.
	a7f1UpsertWorkspace(t, env, dev.ID, "cmd_a7f1_be_ws3", 2, env.mission.WorkspaceKey, primary, []string{extraB, extraA}, map[string]string{"model": "high"})
	digest3 := a7f1DigestOfBinding(t, env, env.mission.WorkspaceKey)
	if digest3 == digest1 {
		t.Fatal("hint change did not change the scope digest")
	}
	sessionsBefore := len(env.sessionsByMission())
	op1Before := env.operationByID(t, job1.OperationID)
	if _, err := env.h.BeginExecution(ctx, job1); leaseCode(err) != protocol.CodeStaleGeneration {
		t.Fatalf("BeginExecution(job1) after hint change err=%v, want STALE_GENERATION", err)
	}
	if got := env.operationByID(t, job1.OperationID); got != op1Before {
		t.Fatalf("rejected BeginExecution mutated operation: before=%+v after=%+v", op1Before, got)
	}
	if got := len(env.sessionsByMission()); got != sessionsBefore {
		t.Fatalf("rejected BeginExecution created sessions: before=%d after=%d", sessionsBefore, got)
	}
	if got := env.operationByID(t, job2.OperationID); got.SessionID != sess2.SessionID || got.TurnID != sess2.TurnID {
		t.Fatalf("job2 operation no longer records its execution turn: %+v", got)
	}

	job3 := dispatch(t, "cmd_a7f1_be_dispatch3")
	if job3.WorkspaceScopeDigest != digest3 {
		t.Fatalf("job3 digest = %q, want %q", job3.WorkspaceScopeDigest, digest3)
	}
	sess3, err := env.h.BeginExecution(ctx, job3)
	if err != nil {
		t.Fatalf("BeginExecution(job3): %v", err)
	}
	if sess3.Epoch != ctrl.Epoch {
		t.Fatalf("job3 session epoch = %d, want %d", sess3.Epoch, ctrl.Epoch)
	}
	job4 := dispatch(t, "cmd_a7f1_be_dispatch4")
	if job4.WorkspaceScopeDigest != digest3 {
		t.Fatalf("job4 digest = %q, want %q", job4.WorkspaceScopeDigest, digest3)
	}
	op4Before := env.operationByID(t, job4.OperationID)

	// Changing the primary path invalidates all jobs pinned to digest3.
	dirC := t.TempDir()
	a7f1UpsertWorkspace(t, env, dev.ID, "cmd_a7f1_be_ws4", 3, env.mission.WorkspaceKey, dirC, []string{extraB, extraA}, map[string]string{"model": "high"})
	if got := a7f1DigestOfBinding(t, env, env.mission.WorkspaceKey); got == digest3 {
		t.Fatal("primary path change did not change the scope digest")
	}
	sessionsBefore = len(env.sessionsByMission())
	if _, err := env.h.BeginExecution(ctx, job4); leaseCode(err) != protocol.CodeStaleGeneration {
		t.Fatalf("BeginExecution(job4) after primary change err=%v, want STALE_GENERATION", err)
	}
	if got := env.operationByID(t, job4.OperationID); got != op4Before {
		t.Fatalf("rejected BeginExecution mutated job4 operation: before=%+v after=%+v", op4Before, got)
	}
	if got := len(env.sessionsByMission()); got != sessionsBefore {
		t.Fatalf("rejected BeginExecution created sessions: before=%d after=%d", sessionsBefore, got)
	}
	eventsBefore := len(eventsOfKind(env, "session.attached"))
	if _, err := env.h.BeginExecution(ctx, job3); leaseCode(err) != protocol.CodeStaleGeneration {
		t.Fatalf("BeginExecution(job3) after primary change err=%v, want STALE_GENERATION", err)
	}
	if got := len(eventsOfKind(env, "session.attached")); got != eventsBefore {
		t.Fatalf("rejected BeginExecution appended session.attached events: %d, want %d", got, eventsBefore)
	}
}

// --- P1-04/05 final report boundary checks ----------------------------------

func TestWave7f1FinalReportsEnforceOperationEpochTurnAndSession(t *testing.T) {
	ctx := context.Background()

	t.Run("done and failed normal paths succeed", func(t *testing.T) {
		env := newExecutionMethodEnv(t)
		job, sess := beginExecutionForMethodTest(t, env, env.run.ID, "op_a7f1_done_ok", "executor")
		ctrl, err := env.h.ControlState(ctx)
		if err != nil {
			t.Fatalf("ControlState: %v", err)
		}
		if sess.Epoch != ctrl.Epoch {
			t.Fatalf("execution session epoch = %d, want %d", sess.Epoch, ctrl.Epoch)
		}
		op := env.operationByID(t, job.OperationID)
		if op.SessionID != sess.SessionID || op.TurnID != sess.TurnID {
			t.Fatalf("operation turn/session = %+v, want %s/%s", op, sess.SessionID, sess.TurnID)
		}
		if err := env.h.ReportExecutionDone(ctx, protocol.RunDoneReport{
			MissionID: job.MissionID, RunID: job.RunID, OperationID: job.OperationID,
			SessionID: sess.SessionID, TurnID: sess.TurnID, AuthorID: "executor", Summary: "done ok",
		}); err != nil {
			t.Fatalf("ReportExecutionDone: %v", err)
		}
		if got := getSession(t, env, sess.SessionID); !got.Active || got.State != "idle" || got.ActiveTurnID != "" {
			t.Fatalf("session after done = %+v", got)
		}
		if got := env.operationByID(t, job.OperationID); got.State != "completed" ||
			got.SessionID != sess.SessionID || got.TurnID != sess.TurnID {
			t.Fatalf("operation after done = %+v", got)
		}
		if got := a7f1ReportDoneCount(env); got != 1 {
			t.Fatalf("report.done messages = %d, want 1", got)
		}

		// A report without an explicit turn falls back to the persisted op turn.
		env2 := newExecutionMethodEnv(t)
		job2, sess2 := beginExecutionForMethodTest(t, env2, env2.run.ID, "op_a7f1_done_no_turn", "executor")
		if err := env2.h.ReportExecutionDone(ctx, protocol.RunDoneReport{
			MissionID: job2.MissionID, RunID: job2.RunID, OperationID: job2.OperationID,
			SessionID: sess2.SessionID, AuthorID: "executor", Summary: "done without explicit turn",
		}); err != nil {
			t.Fatalf("ReportExecutionDone without turn_id: %v", err)
		}
		if got := env2.operationByID(t, job2.OperationID); got.State != "completed" {
			t.Fatalf("operation after done without turn_id = %+v", got)
		}

		env3 := newExecutionMethodEnv(t)
		job3, sess3 := beginExecutionForMethodTest(t, env3, env3.run.ID, "op_a7f1_failed_ok", "executor")
		if err := env3.h.ReportExecutionFailed(ctx, protocol.RunFailedReport{
			MissionID: job3.MissionID, RunID: job3.RunID, OperationID: job3.OperationID,
			SessionID: sess3.SessionID, TurnID: sess3.TurnID, AuthorID: "executor",
			Code: "E_A7F1", Message: "failed normally",
		}); err != nil {
			t.Fatalf("ReportExecutionFailed: %v", err)
		}
		if got := getSession(t, env3, sess3.SessionID); !got.Active || got.State != "idle" || got.ActiveTurnID != "" {
			t.Fatalf("session after failed = %+v", got)
		}
		if got := env3.operationByID(t, job3.OperationID); got.State != "failed" {
			t.Fatalf("operation after failed = %+v", got)
		}
		if got := a7f1ReportDoneCount(env3); got != 1 {
			t.Fatalf("failed report.done messages = %d, want 1", got)
		}
	})

	t.Run("stale epoch after stop and rearm rejects done failed and finish", func(t *testing.T) {
		env := newExecutionMethodEnv(t)
		job, sess := beginExecutionForMethodTest(t, env, env.run.ID, "op_a7f1_stale_epoch", "executor")
		stop, err := env.h.Stop(ctx, "epoch swap")
		if err != nil {
			t.Fatalf("Stop: %v", err)
		}
		if _, err := env.h.Rearm(ctx, stop.Epoch); err != nil {
			t.Fatalf("Rearm: %v", err)
		}
		sessBefore := getSession(t, env, sess.SessionID)
		opBefore := env.operationByID(t, job.OperationID)
		msgsBefore := a7f1ReportDoneCount(env)

		if err := env.h.ReportExecutionDone(ctx, protocol.RunDoneReport{
			MissionID: job.MissionID, RunID: job.RunID, OperationID: job.OperationID,
			SessionID: sess.SessionID, TurnID: sess.TurnID, AuthorID: "executor", Summary: "stale done",
		}); leaseCode(err) != protocol.CodeStaleEpoch {
			t.Fatalf("stale-epoch done report err=%v, want STALE_EPOCH", err)
		}
		a7f1AssertFinalStateUnchanged(t, env, sess.SessionID, job.OperationID, sessBefore, opBefore, msgsBefore)

		if err := env.h.ReportExecutionFailed(ctx, protocol.RunFailedReport{
			MissionID: job.MissionID, RunID: job.RunID, OperationID: job.OperationID,
			SessionID: sess.SessionID, TurnID: sess.TurnID, AuthorID: "executor",
			Code: "E_STALE", Message: "stale failed",
		}); leaseCode(err) != protocol.CodeStaleEpoch {
			t.Fatalf("stale-epoch failed report err=%v, want STALE_EPOCH", err)
		}
		a7f1AssertFinalStateUnchanged(t, env, sess.SessionID, job.OperationID, sessBefore, opBefore, msgsBefore)

		if err := env.h.FinishExecution(ctx, protocol.ExecutionFinish{
			SessionID: sess.SessionID, OperationID: job.OperationID, TurnID: sess.TurnID,
		}); leaseCode(err) != protocol.CodeStaleEpoch {
			t.Fatalf("stale-epoch FinishExecution err=%v, want STALE_EPOCH", err)
		}
		a7f1AssertFinalStateUnchanged(t, env, sess.SessionID, job.OperationID, sessBefore, opBefore, msgsBefore)
	})

	t.Run("wrong or missing turn and session are rejected without side effects", func(t *testing.T) {
		env := newExecutionMethodEnv(t)
		job, sess := beginExecutionForMethodTest(t, env, env.run.ID, "op_a7f1_wrong_turn", "executor")
		sessBefore := getSession(t, env, sess.SessionID)
		opBefore := env.operationByID(t, job.OperationID)
		msgsBefore := a7f1ReportDoneCount(env)

		if err := env.h.ReportExecutionDone(ctx, protocol.RunDoneReport{
			MissionID: job.MissionID, RunID: job.RunID, OperationID: job.OperationID,
			SessionID: sess.SessionID, TurnID: "trn_a7f1_wrong", Summary: "wrong turn done",
		}); leaseCode(err) != protocol.CodeStaleGeneration {
			t.Fatalf("wrong-turn done report err=%v, want STALE_GENERATION", err)
		}
		a7f1AssertFinalStateUnchanged(t, env, sess.SessionID, job.OperationID, sessBefore, opBefore, msgsBefore)

		if err := env.h.ReportExecutionFailed(ctx, protocol.RunFailedReport{
			MissionID: job.MissionID, RunID: job.RunID, OperationID: job.OperationID,
			SessionID: sess.SessionID, TurnID: "trn_a7f1_wrong", Code: "E_WRONG", Message: "wrong turn failed",
		}); leaseCode(err) != protocol.CodeStaleGeneration {
			t.Fatalf("wrong-turn failed report err=%v, want STALE_GENERATION", err)
		}
		a7f1AssertFinalStateUnchanged(t, env, sess.SessionID, job.OperationID, sessBefore, opBefore, msgsBefore)

		if err := env.h.ReportExecutionDone(ctx, protocol.RunDoneReport{
			MissionID: job.MissionID, RunID: job.RunID, OperationID: job.OperationID,
			SessionID: "ses_a7f1_missing", TurnID: sess.TurnID, Summary: "missing session done",
		}); leaseCode(err) != protocol.CodeStaleGeneration {
			t.Fatalf("missing-session done report err=%v, want STALE_GENERATION", err)
		}
		a7f1AssertFinalStateUnchanged(t, env, sess.SessionID, job.OperationID, sessBefore, opBefore, msgsBefore)

		if err := env.h.FinishExecution(ctx, protocol.ExecutionFinish{
			SessionID: sess.SessionID, OperationID: job.OperationID, TurnID: "trn_a7f1_wrong",
		}); leaseCode(err) != protocol.CodeStaleGeneration {
			t.Fatalf("wrong-turn FinishExecution err=%v, want STALE_GENERATION", err)
		}
		a7f1AssertFinalStateUnchanged(t, env, sess.SessionID, job.OperationID, sessBefore, opBefore, msgsBefore)

		if err := env.h.FinishExecution(ctx, protocol.ExecutionFinish{
			SessionID: sess.SessionID, OperationID: job.OperationID,
		}); leaseCode(err) != protocol.CodeInvalidArgument {
			t.Fatalf("FinishExecution without turn_id err=%v, want INVALID_ARGUMENT", err)
		}
		a7f1AssertFinalStateUnchanged(t, env, sess.SessionID, job.OperationID, sessBefore, opBefore, msgsBefore)

		// The active turn changing on the same session also invalidates the
		// old turn boundary.
		changed := sessBefore
		changed.ActiveTurnID = "trn_a7f1_replaced"
		changed.Rev++
		if err := env.st.Write(ctx, func(q *store.Queries) error { return q.SaveSession(ctx, changed) }); err != nil {
			t.Fatalf("replace active turn: %v", err)
		}
		if err := env.h.ReportExecutionDone(ctx, protocol.RunDoneReport{
			MissionID: job.MissionID, RunID: job.RunID, OperationID: job.OperationID,
			SessionID: sess.SessionID, TurnID: sess.TurnID, Summary: "replaced turn done",
		}); leaseCode(err) != protocol.CodeStaleGeneration {
			t.Fatalf("replaced-turn done report err=%v, want STALE_GENERATION", err)
		}
		if got := getSession(t, env, sess.SessionID); got != changed {
			t.Fatalf("replaced-turn rejection mutated session: before=%+v after=%+v", changed, got)
		}
		if got := env.operationByID(t, job.OperationID); got != opBefore {
			t.Fatalf("replaced-turn rejection mutated operation: before=%+v after=%+v", opBefore, got)
		}
		if got := a7f1ReportDoneCount(env); got != msgsBefore {
			t.Fatalf("replaced-turn rejection appended messages: got %d, want %d", got, msgsBefore)
		}
	})

	t.Run("operation run mismatch and missing operation are stale", func(t *testing.T) {
		env := newExecutionMethodEnv(t)
		run2, err := env.h.CreateRun(ctx, CreateRunInput{MissionID: env.mission.ID})
		if err != nil {
			t.Fatalf("CreateRun: %v", err)
		}
		job2, sess2 := beginExecutionForMethodTest(t, env, run2.ID, "op_a7f1_other_run", "executor")
		sessBefore := getSession(t, env, sess2.SessionID)
		opBefore := env.operationByID(t, job2.OperationID)
		msgsBefore := a7f1ReportDoneCount(env)

		if err := env.h.ReportExecutionDone(ctx, protocol.RunDoneReport{
			MissionID: env.mission.ID, RunID: env.run.ID, OperationID: job2.OperationID,
			SessionID: sess2.SessionID, TurnID: sess2.TurnID, Summary: "cross-run done",
		}); leaseCode(err) != protocol.CodeStaleEpoch {
			t.Fatalf("cross-run done report err=%v, want STALE_EPOCH", err)
		}
		a7f1AssertFinalStateUnchanged(t, env, sess2.SessionID, job2.OperationID, sessBefore, opBefore, msgsBefore)

		if err := env.h.ReportExecutionFailed(ctx, protocol.RunFailedReport{
			MissionID: env.mission.ID, RunID: env.run.ID, OperationID: job2.OperationID,
			SessionID: sess2.SessionID, TurnID: sess2.TurnID, Code: "E_CROSS", Message: "cross-run failed",
		}); leaseCode(err) != protocol.CodeStaleEpoch {
			t.Fatalf("cross-run failed report err=%v, want STALE_EPOCH", err)
		}
		a7f1AssertFinalStateUnchanged(t, env, sess2.SessionID, job2.OperationID, sessBefore, opBefore, msgsBefore)

		if err := env.h.ReportExecutionDone(ctx, protocol.RunDoneReport{
			MissionID: env.mission.ID, RunID: env.run.ID, OperationID: "op_a7f1_missing",
			Summary: "missing operation",
		}); leaseCode(err) != protocol.CodeStaleEpoch {
			t.Fatalf("missing-operation done report err=%v, want STALE_EPOCH", err)
		}
		if got := a7f1ReportDoneCount(env); got != msgsBefore {
			t.Fatalf("missing-operation rejection appended messages: got %d, want %d", got, msgsBefore)
		}
		if err := env.h.FinishExecution(ctx, protocol.ExecutionFinish{
			SessionID: sess2.SessionID, OperationID: "op_a7f1_missing", TurnID: sess2.TurnID,
		}); leaseCode(err) != protocol.CodeStaleEpoch {
			t.Fatalf("missing-operation FinishExecution err=%v, want STALE_EPOCH", err)
		}
		a7f1AssertFinalStateUnchanged(t, env, sess2.SessionID, job2.OperationID, sessBefore, opBefore, msgsBefore)
	})

	t.Run("new turn for the slot rejects old turn reports and finish", func(t *testing.T) {
		env := newExecutionMethodEnv(t)
		job1, sess1 := beginExecutionForMethodTest(t, env, env.run.ID, "op_a7f1_old_turn", "executor")
		run2, err := env.h.CreateRun(ctx, CreateRunInput{MissionID: env.mission.ID})
		if err != nil {
			t.Fatalf("CreateRun: %v", err)
		}
		job2, sess2 := beginExecutionForMethodTest(t, env, run2.ID, "op_a7f1_new_turn", "executor")
		if sess2.SessionID == sess1.SessionID || sess2.TurnID == sess1.TurnID {
			t.Fatalf("new turn did not mint a new generation: old=%+v new=%+v", sess1, sess2)
		}
		oldSess := getSession(t, env, sess1.SessionID)
		if oldSess.Active || oldSess.ActiveTurnID != sess1.TurnID {
			t.Fatalf("old session after new turn = %+v, want inactive with old turn preserved", oldSess)
		}
		op1Before := env.operationByID(t, job1.OperationID)
		msgsBefore := a7f1ReportDoneCount(env)

		if err := env.h.ReportExecutionDone(ctx, protocol.RunDoneReport{
			MissionID: job1.MissionID, RunID: job1.RunID, OperationID: job1.OperationID,
			SessionID: sess1.SessionID, TurnID: sess1.TurnID, Summary: "old turn done",
		}); leaseCode(err) != protocol.CodeStaleGeneration {
			t.Fatalf("old-turn done report err=%v, want STALE_GENERATION", err)
		}
		a7f1AssertFinalStateUnchanged(t, env, sess1.SessionID, job1.OperationID, oldSess, op1Before, msgsBefore)

		if err := env.h.ReportExecutionFailed(ctx, protocol.RunFailedReport{
			MissionID: job1.MissionID, RunID: job1.RunID, OperationID: job1.OperationID,
			SessionID: sess1.SessionID, TurnID: sess1.TurnID, Code: "E_OLD", Message: "old turn failed",
		}); leaseCode(err) != protocol.CodeStaleGeneration {
			t.Fatalf("old-turn failed report err=%v, want STALE_GENERATION", err)
		}
		a7f1AssertFinalStateUnchanged(t, env, sess1.SessionID, job1.OperationID, oldSess, op1Before, msgsBefore)

		if err := env.h.FinishExecution(ctx, protocol.ExecutionFinish{
			SessionID: sess1.SessionID, OperationID: job1.OperationID, TurnID: sess1.TurnID,
		}); leaseCode(err) != protocol.CodeStaleGeneration {
			t.Fatalf("old-turn FinishExecution err=%v, want STALE_GENERATION", err)
		}
		a7f1AssertFinalStateUnchanged(t, env, sess1.SessionID, job1.OperationID, oldSess, op1Before, msgsBefore)

		if err := env.h.ReportExecutionDone(ctx, protocol.RunDoneReport{
			MissionID: job2.MissionID, RunID: job2.RunID, OperationID: job2.OperationID,
			SessionID: sess2.SessionID, TurnID: sess2.TurnID, Summary: "new turn done",
		}); err != nil {
			t.Fatalf("new-turn done report: %v", err)
		}
		if got := env.operationByID(t, job2.OperationID); got.State != "completed" {
			t.Fatalf("new-turn operation after done = %+v", got)
		}
	})
}

func TestWave7f1FinishExecutionValidatesOperationTurnAndIdempotentNoOp(t *testing.T) {
	ctx := context.Background()

	t.Run("matching active turn clears session and second finish is a no-op", func(t *testing.T) {
		env := newExecutionMethodEnv(t)
		job, sess := beginExecutionForMethodTest(t, env, env.run.ID, "op_a7f1_finish_ok", "executor")
		before := getSession(t, env, sess.SessionID)
		eventsBefore := len(eventsOfKind(env, "session.updated"))
		if err := env.h.FinishExecution(ctx, protocol.ExecutionFinish{
			SessionID: sess.SessionID, OperationID: job.OperationID, TurnID: sess.TurnID,
		}); err != nil {
			t.Fatalf("FinishExecution: %v", err)
		}
		finished := getSession(t, env, sess.SessionID)
		if !finished.Active || finished.State != "idle" || finished.ActiveTurnID != "" || finished.Rev != before.Rev+1 {
			t.Fatalf("session after FinishExecution = %+v, before=%+v", finished, before)
		}
		if got := len(eventsOfKind(env, "session.updated")); got != eventsBefore+1 {
			t.Fatalf("session.updated events after FinishExecution = %d, want %d", got, eventsBefore+1)
		}
		// The active turn is already cleared: the same finish is an idempotent no-op.
		if err := env.h.FinishExecution(ctx, protocol.ExecutionFinish{
			SessionID: sess.SessionID, OperationID: job.OperationID, TurnID: sess.TurnID,
		}); err != nil {
			t.Fatalf("repeated FinishExecution: %v", err)
		}
		if got := getSession(t, env, sess.SessionID); got != finished {
			t.Fatalf("repeated FinishExecution mutated session: before=%+v after=%+v", finished, got)
		}
		if got := len(eventsOfKind(env, "session.updated")); got != eventsBefore+1 {
			t.Fatalf("repeated FinishExecution appended events: %d, want %d", got, eventsBefore+1)
		}
	})

	t.Run("finish after a successful done report is an idempotent no-op", func(t *testing.T) {
		env := newExecutionMethodEnv(t)
		job, sess := beginExecutionForMethodTest(t, env, env.run.ID, "op_a7f1_finish_after_done", "executor")
		if err := env.h.ReportExecutionDone(ctx, protocol.RunDoneReport{
			MissionID: job.MissionID, RunID: job.RunID, OperationID: job.OperationID,
			SessionID: sess.SessionID, TurnID: sess.TurnID, AuthorID: "executor", Summary: "finished first",
		}); err != nil {
			t.Fatalf("ReportExecutionDone: %v", err)
		}
		afterDone := getSession(t, env, sess.SessionID)
		eventsBefore := len(eventsOfKind(env, "session.updated"))
		if err := env.h.FinishExecution(ctx, protocol.ExecutionFinish{
			SessionID: sess.SessionID, OperationID: job.OperationID, TurnID: sess.TurnID,
		}); err != nil {
			t.Fatalf("FinishExecution after done: %v", err)
		}
		if got := getSession(t, env, sess.SessionID); got != afterDone {
			t.Fatalf("FinishExecution after done mutated session: before=%+v after=%+v", afterDone, got)
		}
		if got := len(eventsOfKind(env, "session.updated")); got != eventsBefore {
			t.Fatalf("FinishExecution after done appended events: %d, want %d", got, eventsBefore)
		}
	})

	t.Run("legacy finish without operation id keeps its behavior", func(t *testing.T) {
		env := newExecutionMethodEnv(t)
		_, sess := beginExecutionForMethodTest(t, env, env.run.ID, "op_a7f1_legacy_finish", "executor")
		before := getSession(t, env, sess.SessionID)
		if err := env.h.FinishExecution(ctx, protocol.ExecutionFinish{SessionID: sess.SessionID}); err != nil {
			t.Fatalf("legacy FinishExecution: %v", err)
		}
		after := getSession(t, env, sess.SessionID)
		if after.ActiveTurnID != "" || after.State != "idle" || after.Rev != before.Rev+1 {
			t.Fatalf("legacy FinishExecution result = %+v, before=%+v", after, before)
		}
	})
}

func TestWave7f1StopCommandReplayAfterRearmKeepsNewEpochTokensAlive(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	ctx := context.Background()
	dev, _ := pairTestDevice(t, env, "mac", "macos")
	first, err := env.h.StopCommand(ctx, dev.ID, "stop_msg_token", "stop before rearm")
	if err != nil {
		t.Fatalf("first StopCommand: %v", err)
	}
	rearm := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_a7f1_rearm_for_token", Action: protocol.CommandRearm,
		ExpectedRev: first.Rev, ExpectedEpoch: first.Epoch,
	}
	if _, err := env.h.HandleDeviceCommand(ctx, dev.ID, rearm); err != nil {
		t.Fatalf("rearm: %v", err)
	}
	fresh, err := env.h.AttachObserve(ctx, AttachObserveInput{
		MissionID: env.mission.ID, RunID: env.run.ID, Slot: "reviewer", ActorID: "actor-new-epoch",
	})
	if err != nil {
		t.Fatalf("attach after rearm: %v", err)
	}
	if fresh.Epoch != first.Epoch {
		t.Fatalf("fresh token epoch = %d, want %d", fresh.Epoch, first.Epoch)
	}

	replayed, err := env.h.StopCommand(ctx, dev.ID, "stop_msg_token", "stop before rearm")
	if err != nil {
		t.Fatalf("replayed StopCommand: %v", err)
	}
	if replayed != first {
		t.Fatalf("replayed StopCommand = %+v, want %+v", replayed, first)
	}
	// Replaying the old receipt must not revoke capability tokens minted for
	// the new generation after Rearm.
	receipt := env.callOn(fresh, protocol.ToolReport, map[string]any{
		"kind": "progress", "phase": "a7f1", "text": "still authorized",
	})
	if receipt.Error != nil {
		t.Fatalf("fresh generation token after stop replay err=%+v, want success", receipt.Error)
	}
}

func TestWave7f1MCPHandoffPromptPinsScopeDigest(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	ctx := context.Background()
	seedHandoffRoles(t, env)
	dev, _ := pairTestDevice(t, env, "mac", "macos")
	a7f1UpsertWorkspace(t, env, dev.ID, "cmd_a7f1_mcp_ws", 0, env.mission.WorkspaceKey, t.TempDir(), nil, nil)
	digest := a7f1DigestOfBinding(t, env, env.mission.WorkspaceKey)
	ctrl, err := env.h.ControlState(ctx)
	if err != nil {
		t.Fatalf("ControlState: %v", err)
	}
	receipt := env.call(protocol.ToolHandoff, map[string]any{
		"target_slot": "reviewer", "objective_ref": "objective:a7f1-mcp",
		"artifact_ids": []string{}, "acceptance_ref": "acceptance:a7f1-mcp",
		"session_mode": "resume", "prompt": "mcp handoff prompt",
		"permission_tier": "readonly", "native_ref": "session-a7f1-mcp",
	})
	if receipt.Status != protocol.StatusQueued || receipt.Error != nil {
		t.Fatalf("MCP handoff receipt = %+v", receipt)
	}
	result := decodeResult(t, receipt)
	gateID, _ := result["gate_id"].(string)
	if gateID == "" {
		t.Fatalf("MCP handoff result missing gate_id: %+v", result)
	}
	gate := env.gate(gateID)
	var payload handoffDispatchPayload
	if err := json.Unmarshal([]byte(gate.PayloadJSON), &payload); err != nil {
		t.Fatalf("decode MCP handoff payload: %v", err)
	}
	if payload.Job.WorkspaceScopeDigest != digest || payload.Job.Epoch != ctrl.Epoch {
		t.Fatalf("MCP handoff job scope = digest:%q epoch:%d, want %q/%d",
			payload.Job.WorkspaceScopeDigest, payload.Job.Epoch, digest, ctrl.Epoch)
	}
	if gate.SubjectHash == "" {
		t.Fatal("MCP handoff gate has no subject hash")
	}
}

func TestWave7f1StopPersistsWithCancelledCallerContext(t *testing.T) {
	t.Run("Stop", func(t *testing.T) {
		env := newTestEnv(t, nil, nil)
		hook, calls := a7f1HookRecorder()
		env.h.SetStopHook(hook)
		before, err := env.h.ControlState(context.Background())
		if err != nil {
			t.Fatalf("ControlState: %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		stop, err := env.h.Stop(ctx, "cancelled caller")
		if err != nil {
			t.Fatalf("Stop with cancelled caller: %v", err)
		}
		if !stop.Stopped || stop.Epoch != before.Epoch+1 {
			t.Fatalf("Stop with cancelled caller = %+v, before=%+v", stop, before)
		}
		if got := calls(); len(got) != 1 || got[0] != before.Epoch {
			t.Fatalf("StopHook calls = %v, want [%d]", got, before.Epoch)
		}
		ctrl, err := env.h.ControlState(context.Background())
		if err != nil || !ctrl.Stopped || ctrl.Epoch != stop.Epoch {
			t.Fatalf("persisted control = %+v err=%v, want stopped epoch=%d", ctrl, err, stop.Epoch)
		}
	})

	t.Run("StopCommand", func(t *testing.T) {
		env := newTestEnv(t, nil, nil)
		dev, _ := pairTestDevice(t, env, "mac", "macos")
		hook, calls := a7f1HookRecorder()
		env.h.SetStopHook(hook)
		before, err := env.h.ControlState(context.Background())
		if err != nil {
			t.Fatalf("ControlState: %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		first, err := env.h.StopCommand(ctx, dev.ID, "stop_msg_cancelled", "cancelled caller")
		if err != nil {
			t.Fatalf("StopCommand with cancelled caller: %v", err)
		}
		if !first.Stopped || first.Epoch != before.Epoch+1 || first.EventSeq == 0 {
			t.Fatalf("StopCommand with cancelled caller = %+v, before=%+v", first, before)
		}
		if got := calls(); len(got) != 1 || got[0] != before.Epoch {
			t.Fatalf("StopHook calls = %v, want [%d]", got, before.Epoch)
		}
		var op store.Operation
		if err := env.st.Read(context.Background(), func(q *store.Queries) error {
			var e error
			op, e = q.GetOperationByMsg(context.Background(), "device:"+dev.ID, "stop_msg_cancelled")
			return e
		}); err != nil {
			t.Fatalf("read stop operation: %v", err)
		}
		if op.Kind != "stop" || op.State != "completed" || op.Epoch != first.Epoch {
			t.Fatalf("persisted stop operation = %+v", op)
		}
	})
}
