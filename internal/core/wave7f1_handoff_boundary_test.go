package core

import (
	"context"
	"encoding/json"
	"testing"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

// wave7f1ApprovePromptHandoff creates an MCP prompt handoff gate, optionally
// releasing the source turn first, approves it and returns the dispatched job.
func wave7f1ApprovePromptHandoff(t *testing.T, env *testEnv, msgPrefix string, releaseSource bool) (store.Gate, protocol.DispatchJob) {
	t.Helper()
	ctx := context.Background()
	seedHandoffRoles(t, env)
	dev, _ := pairTestDevice(t, env, "mac", "macos")
	jobs := make(chan protocol.DispatchJob, 4)
	env.h.SetDispatchHook(func(job protocol.DispatchJob) { jobs <- job })

	receipt := env.call(protocol.ToolHandoff, map[string]any{
		"target_slot": "reviewer", "objective_ref": "objective:mcp-boundary",
		"artifact_ids": []string{}, "acceptance_ref": "acceptance:mcp-boundary",
		"session_mode": "resume", "prompt": "请评审这次跨角色提案",
		"permission_tier": "readonly", "native_ref": "session-mcp-boundary",
	})
	if receipt.Status != protocol.StatusQueued || receipt.Error != nil {
		t.Fatalf("prompt handoff receipt = %+v", receipt)
	}
	result := decodeResult(t, receipt)
	gateID, _ := result["gate_id"].(string)
	if gateID == "" {
		t.Fatalf("prompt handoff result = %+v", result)
	}
	gate := env.gate(gateID)
	if gate.OwnerSession != env.attach.SessionID || gate.TurnID != env.attach.TurnID {
		t.Fatalf("prompt handoff gate source identity = %+v", gate)
	}
	if releaseSource {
		if err := env.h.FinishExecution(ctx, protocol.ExecutionFinish{SessionID: env.attach.SessionID}); err != nil {
			t.Fatalf("release source turn: %v", err)
		}
	}
	resp, err := env.h.HandleDeviceCommand(ctx, dev.ID, handoffDecideCommand(gate, msgPrefix, "approve"))
	if err != nil {
		t.Fatalf("approve prompt handoff: %v", err)
	}
	var decided protocol.GateSnapshot
	if err := json.Unmarshal(resp.Result, &decided); err != nil || decided.State != "consumed" {
		t.Fatalf("prompt handoff approval result = %s err=%v", resp.Result, err)
	}
	select {
	case job := <-jobs:
		return gate, job
	default:
		t.Fatal("approved prompt handoff did not dispatch a job")
		return store.Gate{}, protocol.DispatchJob{}
	}
}

// TestWave7f1MCPHandoffPreBeginFailureKeepsSourceTurnActive reproduces the
// P1-05 regression where the new dispatch operation prefilled the source
// session/turn. A pre-BeginExecution failure report (target busy, engine not
// ready, rebind, ...) must never finalize the source MCP turn.
func TestWave7f1MCPHandoffPreBeginFailureKeepsSourceTurnActive(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t, nil, nil)
	_, job := wave7f1ApprovePromptHandoff(t, env, "cmd_mcp_boundary_active", false)
	sourceBefore := getSession(t, env, env.attach.SessionID)
	if !sourceBefore.Active || sourceBefore.ActiveTurnID != env.attach.TurnID {
		t.Fatalf("source session before failure = %+v, want active source turn", sourceBefore)
	}
	opBefore := env.operationByID(t, job.OperationID)
	if opBefore.SessionID == env.attach.SessionID || opBefore.TurnID == env.attach.TurnID {
		t.Fatalf("handoff dispatch operation prefilled source boundary: %+v", opBefore)
	}
	reportsBefore := a7f1ReportDoneCount(env)

	if err := env.h.ReportExecutionFailed(ctx, protocol.RunFailedReport{
		MissionID: job.MissionID, RunID: job.RunID, OperationID: job.OperationID,
		AuthorID: "reviewer", Code: "TARGET_BUSY", Message: "目标角色正在执行其他任务",
	}); err != nil {
		t.Fatalf("pre-BeginExecution failure report: %v", err)
	}

	sourceAfter := getSession(t, env, env.attach.SessionID)
	if sourceAfter != sourceBefore {
		t.Fatalf("target failure mutated source session: before=%+v after=%+v", sourceBefore, sourceAfter)
	}
	if got := a7f1ReportDoneCount(env); got != reportsBefore+1 {
		t.Fatalf("pre-BeginExecution failure reports = %d, want %d", got, reportsBefore+1)
	}
	if op := env.operationByID(t, job.OperationID); op.State != "failed" {
		t.Fatalf("handoff target operation after failure = %+v, want failed", op)
	}
}

// TestWave7f1MCPHandoffPreBeginFailureAfterSourceReleasedStillReports makes
// sure a failure report is not rejected as STALE_GENERATION when the source
// MCP turn already finished before a human approved the handoff.
func TestWave7f1MCPHandoffPreBeginFailureAfterSourceReleasedStillReports(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t, nil, nil)
	_, job := wave7f1ApprovePromptHandoff(t, env, "cmd_mcp_boundary_released", true)
	sourceBefore := getSession(t, env, env.attach.SessionID)
	if sourceBefore.ActiveTurnID != "" || sourceBefore.State != "idle" {
		t.Fatalf("source session after release = %+v, want idle without active turn", sourceBefore)
	}
	reportsBefore := a7f1ReportDoneCount(env)

	if err := env.h.ReportExecutionFailed(ctx, protocol.RunFailedReport{
		MissionID: job.MissionID, RunID: job.RunID, OperationID: job.OperationID,
		AuthorID: "reviewer", Code: "ENGINE_NOT_READY", Message: "目标引擎尚未接入",
	}); err != nil {
		t.Fatalf("pre-BeginExecution failure report after source release: %v", err)
	}

	sourceAfter := getSession(t, env, env.attach.SessionID)
	if sourceAfter != sourceBefore {
		t.Fatalf("failure report mutated released source session: before=%+v after=%+v", sourceBefore, sourceAfter)
	}
	if got := a7f1ReportDoneCount(env); got != reportsBefore+1 {
		t.Fatalf("failure reports after source release = %d, want %d", got, reportsBefore+1)
	}
	if op := env.operationByID(t, job.OperationID); op.State != "failed" {
		t.Fatalf("handoff target operation after failure = %+v, want failed", op)
	}
}

// TestWave7f1LegacyQueuedHandoffOperationDoesNotUseSourceTurnBoundary covers
// operations already persisted by an older binary that prefilled the source
// session/turn on a still-queued dispatch. The execution boundary only exists
// after BeginExecution enters a running state.
func TestWave7f1LegacyQueuedHandoffOperationDoesNotUseSourceTurnBoundary(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t, nil, nil)
	seedHandoffRoles(t, env)
	run, err := env.h.CreateRun(ctx, CreateRunInput{MissionID: env.mission.ID})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	ctrl, err := env.h.ControlState(ctx)
	if err != nil {
		t.Fatalf("ControlState: %v", err)
	}
	now := env.h.nowMS()
	opID := "op_legacy_queued_handoff"
	if err := env.st.Write(ctx, func(q *store.Queries) error {
		return q.InsertOperation(ctx, store.Operation{
			ID: opID, PrincipalID: handoffProposalPrincipal, MsgID: "handoff-approved:legacy",
			RequestHash: "legacy-source-scope", Kind: "dispatch", RunID: run.ID,
			SessionID: env.attach.SessionID, TurnID: env.attach.TurnID, Epoch: ctrl.Epoch,
			PayloadJSON: "{}", ResultJSON: "{}", State: "queued", Rev: 1,
			CreatedAt: now, UpdatedAt: now,
		})
	}); err != nil {
		t.Fatalf("insert legacy operation: %v", err)
	}
	sourceBefore := getSession(t, env, env.attach.SessionID)
	reportsBefore := a7f1ReportDoneCount(env)

	if err := env.h.ReportExecutionFailed(ctx, protocol.RunFailedReport{
		MissionID: env.mission.ID, RunID: run.ID, OperationID: opID,
		AuthorID: "reviewer", Code: "TARGET_BUSY", Message: "目标槽忙",
	}); err != nil {
		t.Fatalf("legacy queued failure report: %v", err)
	}
	if got := getSession(t, env, env.attach.SessionID); got != sourceBefore {
		t.Fatalf("legacy queued failure mutated source session: before=%+v after=%+v", sourceBefore, got)
	}
	if got := a7f1ReportDoneCount(env); got != reportsBefore+1 {
		t.Fatalf("legacy queued failure reports = %d, want %d", got, reportsBefore+1)
	}
	if op := env.operationByID(t, opID); op.State != "failed" {
		t.Fatalf("legacy queued operation after failure = %+v, want failed", op)
	}
}

// TestWave7f1SuccessReportRequiresRunningExecutionBoundary ensures a success
// report cannot complete an operation that never entered execution.
func TestWave7f1SuccessReportRequiresRunningExecutionBoundary(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t, nil, nil)
	seedHandoffRoles(t, env)
	run, err := env.h.CreateRun(ctx, CreateRunInput{MissionID: env.mission.ID})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	ctrl, err := env.h.ControlState(ctx)
	if err != nil {
		t.Fatalf("ControlState: %v", err)
	}
	now := env.h.nowMS()
	opID := "op_legacy_queued_success"
	if err := env.st.Write(ctx, func(q *store.Queries) error {
		return q.InsertOperation(ctx, store.Operation{
			ID: opID, PrincipalID: handoffProposalPrincipal, MsgID: "handoff-approved:legacy-success",
			RequestHash: "legacy-source-scope", Kind: "dispatch", RunID: run.ID,
			SessionID: env.attach.SessionID, TurnID: env.attach.TurnID, Epoch: ctrl.Epoch,
			PayloadJSON: "{}", ResultJSON: "{}", State: "queued", Rev: 1,
			CreatedAt: now, UpdatedAt: now,
		})
	}); err != nil {
		t.Fatalf("insert legacy operation: %v", err)
	}
	sourceBefore := getSession(t, env, env.attach.SessionID)
	reportsBefore := a7f1ReportDoneCount(env)

	if err := env.h.ReportExecutionDone(ctx, protocol.RunDoneReport{
		MissionID: env.mission.ID, RunID: run.ID, OperationID: opID,
		Summary: "未执行却声称完成",
	}); err == nil {
		t.Fatal("success report completed a queued operation without an execution turn")
	}
	if got := getSession(t, env, env.attach.SessionID); got != sourceBefore {
		t.Fatalf("rejected success report mutated source session: before=%+v after=%+v", sourceBefore, got)
	}
	if got := a7f1ReportDoneCount(env); got != reportsBefore {
		t.Fatalf("rejected success report appended %d reports", got-reportsBefore)
	}
}
