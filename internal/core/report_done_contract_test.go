package core

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

const reportDoneContractFixturePath = "../../testdata/contracts/report_done_fixtures.json"

type reportDoneContractFixtureFile struct {
	Schema       string                      `json:"schema"`
	NewFormat    []reportDoneContractFixture `json:"new_format"`
	LegacyFormat []reportDoneContractFixture `json:"legacy_format"`
}

type reportDoneContractFixture struct {
	ID     string                        `json:"id"`
	Body   json.RawMessage               `json:"body"`
	Expect reportDoneContractExpectation `json:"expect"`
}

type reportDoneContractExpectation struct {
	IsFailure         bool   `json:"is_failure"`
	IsExternalSync    bool   `json:"is_external_sync"`
	IsTruncated       bool   `json:"is_truncated"`
	PushOutcomeStatus string `json:"push_outcome_status"`
}

func loadReportDoneContractFixtures(t *testing.T) []reportDoneContractFixture {
	t.Helper()
	data, err := os.ReadFile(reportDoneContractFixturePath)
	if err != nil {
		t.Fatalf("read shared report.done fixture %s: %v", reportDoneContractFixturePath, err)
	}
	var file reportDoneContractFixtureFile
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatalf("decode shared report.done fixture: %v", err)
	}
	if file.Schema != "pigeon.report_done.contract_fixtures.v1" {
		t.Fatalf("fixture schema = %q", file.Schema)
	}
	all := make([]reportDoneContractFixture, 0, len(file.NewFormat)+len(file.LegacyFormat))
	all = append(all, file.NewFormat...)
	all = append(all, file.LegacyFormat...)
	if len(all) != 9 {
		t.Fatalf("fixture cases = %d, want 9", len(all))
	}
	return all
}

func decodeStoredReportDone(t *testing.T, message store.Message) (protocol.ReportDone, map[string]json.RawMessage) {
	t.Helper()
	if message.Kind != "report.done" {
		t.Fatalf("message %s kind = %q, want report.done", message.ID, message.Kind)
	}
	var body protocol.ReportDone
	if err := json.Unmarshal([]byte(message.BodyJSON), &body); err != nil {
		t.Fatalf("decode report.done %s: %v", message.ID, err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(message.BodyJSON), &raw); err != nil {
		t.Fatalf("decode report.done raw %s: %v", message.ID, err)
	}
	return body, raw
}

func requireSingleReportDone(t *testing.T, env *testEnv) store.Message {
	t.Helper()
	var found []store.Message
	for _, message := range env.messages() {
		if message.Kind == "report.done" {
			found = append(found, message)
		}
	}
	if len(found) != 1 {
		t.Fatalf("report.done messages = %d, want exactly 1: %+v", len(found), found)
	}
	return found[0]
}

func requireNoTruncatedKey(t *testing.T, raw map[string]json.RawMessage, body string) {
	t.Helper()
	if _, ok := raw["truncated"]; ok {
		t.Fatalf("truncated=false must be omitted: %s", body)
	}
}

func TestClassifyPushOutcomeMatchesSharedContractFixtures(t *testing.T) {
	fixtures := loadReportDoneContractFixtures(t)
	for _, fixture := range fixtures {
		fixture := fixture
		t.Run(fixture.ID, func(t *testing.T) {
			var body map[string]json.RawMessage
			if err := json.Unmarshal(fixture.Body, &body); err != nil {
				t.Fatalf("decode fixture body: %v", err)
			}
			if got := classifyPushOutcome(body); got != fixture.Expect.PushOutcomeStatus {
				t.Errorf("classifyPushOutcome(%s) = %q, want %q",
					fixture.ID, got, fixture.Expect.PushOutcomeStatus)
			}
		})
	}
}

func TestClassifyPushOutcomeStructuredPrecedence(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{
			name: "external origin with ordinary text",
			body: `{"kind":"done","outcome":"普通完成","outcome_status":"done","origin":"external_sync"}`,
			want: "external_sync",
		},
		{
			name: "external origin beats structured failure",
			body: `{"kind":"done","outcome":"执行失败：外部失败","outcome_status":"failed","origin":"external_sync"}`,
			want: "external_sync",
		},
		{
			name: "local origin beats legacy external header",
			body: `{"kind":"done","outcome":"【外部会话同步】\n本机派发结果","outcome_status":"done","origin":"local_dispatch"}`,
			want: "done",
		},
		{
			name: "non-external structured origin ignores legacy external flag",
			body: `{"kind":"done","external_sync":true,"outcome":"普通完成","outcome_status":"done","origin":"mcp_report"}`,
			want: "done",
		},
		{
			name: "structured done beats 执行失败 prefix",
			body: `{"kind":"done","outcome":"执行失败：旧文案与实际状态冲突","outcome_status":"done","origin":"local_dispatch"}`,
			want: "done",
		},
		{
			name: "structured done beats failed boolean and status",
			body: `{"kind":"done","outcome":"实际完成","outcome_status":"done","origin":"admin_report","failed":true,"status":"failed"}`,
			want: "done",
		},
		{
			name: "structured failed wins",
			body: `{"kind":"done","outcome":"管理端上报失败","outcome_status":"failed","origin":"admin_report"}`,
			want: "failed",
		},
		{
			name: "structured interrupted maps to failed",
			body: `{"kind":"done","outcome":"服务已重启，上一条在途执行已中断","outcome_status":"interrupted","origin":"recovery"}`,
			want: "failed",
		},
		{
			name: "origin is trimmed and case-folded before precedence",
			body: `{"kind":"done","outcome":"普通完成","outcome_status":"done","origin":" External_Sync "}`,
			want: "external_sync",
		},
		{
			name: "outcome_status is trimmed and case-folded",
			body: `{"kind":"done","outcome":"服务已重启","outcome_status":" Interrupted ","origin":"recovery"}`,
			want: "failed",
		},
		{
			name: "blank origin falls back to legacy external header",
			body: `{"kind":"done","outcome":"【外部会话同步】\n旧格式回复","origin":"   "}`,
			want: "external_sync",
		},
		{
			name: "missing origin falls back to legacy external flag",
			body: `{"kind":"done","external_sync":true,"outcome":"旧格式回复"}`,
			want: "external_sync",
		},
		{
			name: "legacy external marker beats interrupted without structured origin",
			body: `{"kind":"done","outcome":"【外部会话同步】\n旧格式回复","outcome_status":"interrupted"}`,
			want: "external_sync",
		},
		{
			name: "missing structured fields legacy done",
			body: `{"kind":"done","outcome":"旧格式完成","artifact_ids":[]}`,
			want: "done",
		},
		{
			name: "missing structured fields legacy failed prefix",
			body: `{"kind":"done","outcome":"执行失败：旧格式失败","artifact_ids":[]}`,
			want: "failed",
		},
		{
			name: "missing outcome_status falls back to failed status",
			body: `{"kind":"done","status":"failed","outcome":"旧格式失败"}`,
			want: "failed",
		},
		{
			name: "missing outcome_status falls back to error status",
			body: `{"kind":"done","status":"error","outcome":"旧格式错误"}`,
			want: "failed",
		},
		{
			name: "missing outcome_status falls back to failed boolean",
			body: `{"kind":"done","failed":true,"outcome":"旧格式失败"}`,
			want: "failed",
		},
		{
			name: "empty body defaults to done",
			body: `{}`,
			want: "done",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var body map[string]json.RawMessage
			if err := json.Unmarshal([]byte(tc.body), &body); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			if got := classifyPushOutcome(body); got != tc.want {
				t.Errorf("classifyPushOutcome(%s) = %q, want %q", tc.body, got, tc.want)
			}
		})
	}
}

func TestPushMetadataUsesStructuredOutcomePrecedence(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	ctx := context.Background()
	seedPushMetadataRoles(t, env)

	fixtures := loadReportDoneContractFixtures(t)
	for _, fixture := range fixtures {
		insertPushMetadataMessage(
			t, env, "msg_wave7e_fixture_"+fixture.ID, "report.done",
			env.attach.SessionID, "executor", "op_wave7e_fixture_"+fixture.ID,
			string(fixture.Body),
		)
	}

	type pushCase struct {
		id   string
		body string
		want string
	}
	cases := []pushCase{}
	for _, fixture := range fixtures {
		cases = append(cases, pushCase{
			id:   "msg_wave7e_fixture_" + fixture.ID,
			want: fixture.Expect.PushOutcomeStatus,
		})
	}
	cases = append(cases,
		pushCase{
			id:   "msg_wave7e_conflict_local_external",
			body: `{"kind":"done","outcome":"【外部会话同步】\n本机派发冲突文本","artifact_ids":["art_wave7e_1"],"outcome_status":"done","origin":"local_dispatch"}`,
			want: "done",
		},
		pushCase{
			id:   "msg_wave7e_conflict_done_failed_text",
			body: `{"kind":"done","outcome":"执行失败：状态为 done 的冲突文本","artifact_ids":[],"outcome_status":"done","origin":"local_dispatch"}`,
			want: "done",
		},
		pushCase{
			id:   "msg_wave7e_conflict_external_no_prefix",
			body: `{"kind":"done","outcome":"没有旧前缀的外部回复","artifact_ids":[],"outcome_status":"done","origin":"external_sync"}`,
			want: "external_sync",
		},
		pushCase{
			id:   "msg_wave7e_conflict_external_failed",
			body: `{"kind":"done","outcome":"执行失败：外部失败","artifact_ids":[],"outcome_status":"failed","origin":"external_sync"}`,
			want: "external_sync",
		},
		pushCase{
			id:   "msg_wave7e_conflict_interrupted",
			body: `{"kind":"done","outcome":"服务已重启，上一条在途执行已中断","artifact_ids":[],"outcome_status":"interrupted","origin":"recovery"}`,
			want: "failed",
		},
		pushCase{
			id:   "msg_wave7e_fallback_legacy_done",
			body: `{"kind":"done","outcome":"旧格式完成","artifact_ids":[]}`,
			want: "done",
		},
		pushCase{
			id:   "msg_wave7e_fallback_legacy_failed",
			body: `{"kind":"done","outcome":"执行失败：旧格式失败","artifact_ids":[]}`,
			want: "failed",
		},
		pushCase{
			id:   "msg_wave7e_fallback_legacy_external_flag",
			body: `{"kind":"done","external_sync":true,"outcome":"旧格式同步","artifact_ids":[]}`,
			want: "external_sync",
		},
		pushCase{
			id:   "msg_wave7e_fallback_legacy_external_status",
			body: `{"kind":"done","status":"external_sync","outcome":"旧格式同步","artifact_ids":[]}`,
			want: "external_sync",
		},
		pushCase{
			id:   "msg_wave7e_fallback_status_failed",
			body: `{"kind":"done","status":"failed","outcome":"旧格式状态失败","artifact_ids":[]}`,
			want: "failed",
		},
		pushCase{
			id:   "msg_wave7e_fallback_failed_bool",
			body: `{"kind":"done","failed":true,"outcome":"旧格式布尔失败","artifact_ids":[]}`,
			want: "failed",
		},
	)
	for _, tc := range cases {
		if tc.body != "" {
			insertPushMetadataMessage(
				t, env, tc.id, "report.done", "", "executor", "op_"+tc.id, tc.body,
			)
		}
	}
	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			meta := env.h.PushEventMetadata(ctx, protocol.EventView{
				MissionID: env.mission.ID, Kind: "report.done", EntityRef: tc.id,
			})
			if meta.OutcomeStatus != tc.want {
				t.Errorf("push outcome_status = %q, want %q", meta.OutcomeStatus, tc.want)
			}
		})
	}
}

func TestExecutionDoneAndFailedProducersEmitStructuredFields(t *testing.T) {
	ctx := context.Background()

	t.Run("done without truncation", func(t *testing.T) {
		env := newExecutionMethodEnv(t)
		job, sess := beginExecutionForMethodTest(t, env, env.run.ID, "op_wave7e_done_plain", "executor")
		if err := env.h.ReportExecutionDone(ctx, protocol.RunDoneReport{
			MissionID: job.MissionID, RunID: job.RunID, OperationID: job.OperationID,
			SessionID: sess.SessionID, AuthorID: "executor", Summary: "任务已完成",
			ArtifactIDs: []string{},
		}); err != nil {
			t.Fatalf("ReportExecutionDone: %v", err)
		}
		message := requireSingleReportDone(t, env)
		body, raw := decodeStoredReportDone(t, message)
		if body.Kind != "done" || body.Outcome != "任务已完成" ||
			body.ArtifactIDs == nil || len(body.ArtifactIDs) != 0 {
			t.Fatalf("done body = %s", message.BodyJSON)
		}
		if body.OutcomeStatus != "done" || body.Origin != "local_dispatch" || body.Truncated {
			t.Fatalf("done structured fields = %+v (body=%s)", body, message.BodyJSON)
		}
		requireNoTruncatedKey(t, raw, message.BodyJSON)
		if got := getSession(t, env, sess.SessionID); got.State != "idle" || got.ActiveTurnID != "" {
			t.Fatalf("session after done = %+v", got)
		}
		if op := env.operationByID(t, job.OperationID); op.State != "completed" {
			t.Fatalf("operation after done = %+v", op)
		}
	})

	t.Run("done with truncated flag preserves artifact", func(t *testing.T) {
		env := newExecutionMethodEnv(t)
		job, sess := beginExecutionForMethodTest(t, env, env.run.ID, "op_wave7e_done_truncated", "executor")
		artifactID, err := env.h.StoreExecutionArtifact(ctx, protocol.RunArtifactInput{
			MissionID: job.MissionID, RunID: job.RunID, SessionID: sess.SessionID,
			AuthorID: "executor", Name: "reply.md", MediaType: "text/markdown",
			Data: []byte(strings.Repeat("长答复正文", 100)),
		})
		if err != nil || artifactID == "" {
			t.Fatalf("StoreExecutionArtifact = %q, %v", artifactID, err)
		}
		if err := env.h.ReportExecutionDone(ctx, protocol.RunDoneReport{
			MissionID: job.MissionID, RunID: job.RunID, OperationID: job.OperationID,
			SessionID: sess.SessionID, AuthorID: "executor",
			Summary: "长答复摘要\n…全文见只读产物卡", ArtifactIDs: []string{artifactID},
			Truncated: true,
		}); err != nil {
			t.Fatalf("ReportExecutionDone: %v", err)
		}
		message := requireSingleReportDone(t, env)
		body, raw := decodeStoredReportDone(t, message)
		if body.Kind != "done" || body.Outcome != "长答复摘要\n…全文见只读产物卡" ||
			!reflect.DeepEqual(body.ArtifactIDs, []string{artifactID}) {
			t.Fatalf("truncated done body = %s", message.BodyJSON)
		}
		if body.OutcomeStatus != "done" || body.Origin != "local_dispatch" || !body.Truncated {
			t.Fatalf("truncated done structured fields = %+v (body=%s)", body, message.BodyJSON)
		}
		if got := string(raw["truncated"]); got != "true" {
			t.Fatalf("truncated body key = %s, want true (body=%s)", got, message.BodyJSON)
		}
	})

	t.Run("failed keeps legacy prefix and adds structured failure", func(t *testing.T) {
		env := newExecutionMethodEnv(t)
		job, sess := beginExecutionForMethodTest(t, env, env.run.ID, "op_wave7e_failed", "executor")
		if err := env.h.ReportExecutionFailed(ctx, protocol.RunFailedReport{
			MissionID: job.MissionID, RunID: job.RunID, OperationID: job.OperationID,
			SessionID: sess.SessionID, AuthorID: "executor", Code: "E_BUILD", Message: "构建失败",
		}); err != nil {
			t.Fatalf("ReportExecutionFailed: %v", err)
		}
		message := requireSingleReportDone(t, env)
		body, raw := decodeStoredReportDone(t, message)
		if body.Kind != "done" || body.Outcome != "执行失败 [E_BUILD]：构建失败" ||
			body.ArtifactIDs == nil || len(body.ArtifactIDs) != 0 {
			t.Fatalf("failed done body = %s", message.BodyJSON)
		}
		if body.OutcomeStatus != "failed" || body.Origin != "local_dispatch" || body.Truncated {
			t.Fatalf("failed structured fields = %+v (body=%s)", body, message.BodyJSON)
		}
		requireNoTruncatedKey(t, raw, message.BodyJSON)
		if got := getSession(t, env, sess.SessionID); got.State != "idle" || got.ActiveTurnID != "" {
			t.Fatalf("session after failed = %+v", got)
		}
		if op := env.operationByID(t, job.OperationID); op.State != "failed" {
			t.Fatalf("operation after failed = %+v", op)
		}
	})

	t.Run("direct oversize summary is marked truncated even without run_sink flag", func(t *testing.T) {
		env := newExecutionMethodEnv(t)
		job, sess := beginExecutionForMethodTest(t, env, env.run.ID, "op_wave7e_done_direct_long", "executor")
		summary := strings.Repeat("超长直调摘要", 12000)
		if len([]byte(summary)) <= maxExecutionReplyBytes {
			t.Fatalf("test fixture summary bytes = %d, want > %d",
				len([]byte(summary)), maxExecutionReplyBytes)
		}
		if err := env.h.ReportExecutionDone(ctx, protocol.RunDoneReport{
			MissionID: job.MissionID, RunID: job.RunID, OperationID: job.OperationID,
			SessionID: sess.SessionID, AuthorID: "executor",
			Summary: summary, ArtifactIDs: []string{},
		}); err != nil {
			t.Fatalf("ReportExecutionDone: %v", err)
		}
		message := requireSingleReportDone(t, env)
		body, raw := decodeStoredReportDone(t, message)
		if body.OutcomeStatus != "done" || body.Origin != "local_dispatch" || !body.Truncated {
			t.Fatalf("direct oversize structured fields = %+v (body=%s)", body, message.BodyJSON)
		}
		if got := string(raw["truncated"]); got != "true" {
			t.Fatalf("direct oversize truncated key = %s, want true", got)
		}
		if len([]byte(body.Outcome)) > maxExecutionReplyBytes {
			t.Fatalf("direct oversize outcome bytes = %d, want <= %d",
				len([]byte(body.Outcome)), maxExecutionReplyBytes)
		}
	})
}

func TestObservedTurnReportProducerEmitsStructuredExternalFields(t *testing.T) {
	ctx := context.Background()

	prepare := func(t *testing.T, nativeRef string) *testEnv {
		t.Helper()
		env := newTestEnv(t, nil, nil)
		if err := env.h.SetExecutionSessionNativeRef(ctx, env.attach.SessionID, nativeRef); err != nil {
			t.Fatalf("SetExecutionSessionNativeRef: %v", err)
		}
		if err := env.h.FinishExecution(ctx, protocol.ExecutionFinish{
			SessionID: env.attach.SessionID, State: "idle",
		}); err != nil {
			t.Fatalf("FinishExecution: %v", err)
		}
		return env
	}

	t.Run("short reply is not truncated", func(t *testing.T) {
		env := prepare(t, "native-wave7e-short")
		published, err := env.h.PublishObservedTurnReport(ctx, ObservedTurnReportInput{
			MissionID: env.mission.ID, SessionID: env.attach.SessionID, Slot: env.attach.Slot,
			NativeRef: "native-wave7e-short", Watermark: "wm-wave7e-short",
			Summary: "外部会话回复",
		})
		if err != nil || !published {
			t.Fatalf("PublishObservedTurnReport = %v, %v; want true, nil", published, err)
		}
		message := requireSingleReportDone(t, env)
		body, raw := decodeStoredReportDone(t, message)
		if body.Kind != "done" || body.Outcome != "【外部会话同步】\n外部会话回复" ||
			body.ArtifactIDs == nil || len(body.ArtifactIDs) != 0 {
			t.Fatalf("short observer body = %s", message.BodyJSON)
		}
		if body.OutcomeStatus != "done" || body.Origin != "external_sync" || body.Truncated {
			t.Fatalf("short observer structured fields = %+v (body=%s)", body, message.BodyJSON)
		}
		requireNoTruncatedKey(t, raw, message.BodyJSON)
	})

	t.Run("oversized reply is truncated with artifact", func(t *testing.T) {
		env := prepare(t, "native-wave7e-long")
		summary := strings.Repeat("外部同步长回复", 7000)
		if len([]byte(summary)) <= maxObservedReplyBytes {
			t.Fatalf("test fixture reply bytes = %d, want > %d", len([]byte(summary)), maxObservedReplyBytes)
		}
		published, err := env.h.PublishObservedTurnReport(ctx, ObservedTurnReportInput{
			MissionID: env.mission.ID, SessionID: env.attach.SessionID, Slot: env.attach.Slot,
			NativeRef: "native-wave7e-long", Watermark: "wm-wave7e-long",
			Summary: summary,
		})
		if err != nil || !published {
			t.Fatalf("PublishObservedTurnReport = %v, %v; want true, nil", published, err)
		}
		message := requireSingleReportDone(t, env)
		body, raw := decodeStoredReportDone(t, message)
		if body.Kind != "done" || !strings.HasPrefix(body.Outcome, "【外部会话同步】\n") ||
			!strings.Contains(body.Outcome, "…全文见只读产物卡") {
			t.Fatalf("long observer outcome = %q", body.Outcome)
		}
		if len([]byte(body.Outcome)) > maxObservedReplyBytes {
			t.Fatalf("long observer outcome bytes = %d, want <= %d",
				len([]byte(body.Outcome)), maxObservedReplyBytes)
		}
		if len(body.ArtifactIDs) != 1 {
			t.Fatalf("long observer artifact_ids = %v, want 1 artifact", body.ArtifactIDs)
		}
		if body.OutcomeStatus != "done" || body.Origin != "external_sync" || !body.Truncated {
			t.Fatalf("long observer structured fields = %+v (body=%s)", body, message.BodyJSON)
		}
		if got := string(raw["truncated"]); got != "true" {
			t.Fatalf("long observer truncated key = %s, want true", got)
		}
	})
}

func TestRecoverySynthesizedDoneEmitsInterruptedRecoveryFields(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	ctx := context.Background()
	if _, err := env.h.AdminReport(ctx, AdminReportInput{
		MissionID: env.mission.ID, Slot: "reviewer", Status: "progress", Summary: "评审中",
	}); err != nil {
		t.Fatalf("AdminReport progress: %v", err)
	}
	rep, err := env.h.Recover(ctx)
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if rep.ClosedProgressReports != 1 {
		t.Fatalf("recovery closed progress = %d, want 1", rep.ClosedProgressReports)
	}
	message := requireSingleReportDone(t, env)
	body, raw := decodeStoredReportDone(t, message)
	if body.Kind != "done" || body.Outcome != recoveryInterruptedOutcome ||
		body.ArtifactIDs == nil || len(body.ArtifactIDs) != 0 {
		t.Fatalf("recovery done body = %s", message.BodyJSON)
	}
	if body.OutcomeStatus != "interrupted" || body.Origin != "recovery" || body.Truncated {
		t.Fatalf("recovery structured fields = %+v (body=%s)", body, message.BodyJSON)
	}
	requireNoTruncatedKey(t, raw, message.BodyJSON)
	if got := string(raw["artifact_ids"]); got != "[]" {
		t.Fatalf("recovery artifact_ids = %s, want []", got)
	}
	if message.AuthorID != "reviewer" {
		t.Fatalf("recovery done author = %q, want reviewer", message.AuthorID)
	}
}

func TestMCPReportDoneProducerEnrichesStructuredFields(t *testing.T) {
	t.Run("client omits structured fields", func(t *testing.T) {
		env := newTestEnv(t, nil, nil)
		receipt := env.call(protocol.ToolReport, map[string]any{
			"kind": "done", "outcome": "MCP 上报：任务已完成", "artifact_ids": []string{},
		})
		if receipt.Status != protocol.StatusOK {
			t.Fatalf("report done receipt = %+v", receipt)
		}
		message := requireSingleReportDone(t, env)
		body, raw := decodeStoredReportDone(t, message)
		if body.Kind != "done" || body.Outcome != "MCP 上报：任务已完成" ||
			body.ArtifactIDs == nil || len(body.ArtifactIDs) != 0 {
			t.Fatalf("mcp done body = %s", message.BodyJSON)
		}
		if body.OutcomeStatus != "done" || body.Origin != "mcp_report" || body.Truncated {
			t.Fatalf("mcp done structured fields = %+v (body=%s)", body, message.BodyJSON)
		}
		requireNoTruncatedKey(t, raw, message.BodyJSON)
		if got := getSession(t, env, env.attach.SessionID); got.ActiveTurnID != "" {
			t.Fatalf("session after mcp done = %+v", got)
		}
	})

	t.Run("client-supplied structured fields are normalized", func(t *testing.T) {
		env := newTestEnv(t, nil, nil)
		receipt := env.call(protocol.ToolReport, map[string]any{
			"kind": "done", "outcome": "MCP 上报：客户端误标", "artifact_ids": []string{},
			"outcome_status": "failed", "origin": "local_dispatch", "truncated": true,
		})
		if receipt.Status != protocol.StatusOK {
			t.Fatalf("report done receipt = %+v", receipt)
		}
		message := requireSingleReportDone(t, env)
		body, raw := decodeStoredReportDone(t, message)
		if body.Kind != "done" || body.Outcome != "MCP 上报：客户端误标" {
			t.Fatalf("mcp normalized body = %s", message.BodyJSON)
		}
		if body.OutcomeStatus != "done" || body.Origin != "mcp_report" || body.Truncated {
			t.Fatalf("mcp normalized structured fields = %+v (body=%s)", body, message.BodyJSON)
		}
		requireNoTruncatedKey(t, raw, message.BodyJSON)
	})
}

func TestAdminReportProducersEmitStructuredFields(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	ctx := context.Background()

	done, err := env.h.AdminReport(ctx, AdminReportInput{
		MissionID: env.mission.ID, Slot: "executor", Status: "done", Summary: "  本轮交付完成  ",
	})
	if err != nil {
		t.Fatalf("AdminReport done: %v", err)
	}
	failed, err := env.h.AdminReport(ctx, AdminReportInput{
		MissionID: env.mission.ID, Slot: "executor", Status: "failed", Summary: "构建失败",
	})
	if err != nil {
		t.Fatalf("AdminReport failed: %v", err)
	}
	progress, err := env.h.AdminReport(ctx, AdminReportInput{
		MissionID: env.mission.ID, Slot: "reviewer", Status: "progress", Summary: "正在检查差异",
	})
	if err != nil {
		t.Fatalf("AdminReport progress: %v", err)
	}
	messages := map[string]store.Message{}
	for _, message := range env.messages() {
		messages[message.ID] = message
	}

	doneMessage, ok := messages[done.MessageID]
	if !ok {
		t.Fatalf("admin done message %s missing", done.MessageID)
	}
	doneBody, doneRaw := decodeStoredReportDone(t, doneMessage)
	if doneBody.Kind != "done" || doneBody.Outcome != "本轮交付完成" ||
		doneBody.ArtifactIDs == nil || len(doneBody.ArtifactIDs) != 0 {
		t.Fatalf("admin done body = %s", doneMessage.BodyJSON)
	}
	if doneBody.OutcomeStatus != "done" || doneBody.Origin != "admin_report" || doneBody.Truncated {
		t.Fatalf("admin done structured fields = %+v (body=%s)", doneBody, doneMessage.BodyJSON)
	}
	requireNoTruncatedKey(t, doneRaw, doneMessage.BodyJSON)

	failedMessage, ok := messages[failed.MessageID]
	if !ok {
		t.Fatalf("admin failed message %s missing", failed.MessageID)
	}
	failedBody, failedRaw := decodeStoredReportDone(t, failedMessage)
	if failedBody.Kind != "done" || failedBody.Outcome != "执行失败：构建失败" ||
		failedBody.ArtifactIDs == nil || len(failedBody.ArtifactIDs) != 0 {
		t.Fatalf("admin failed body = %s", failedMessage.BodyJSON)
	}
	if failedBody.OutcomeStatus != "failed" || failedBody.Origin != "admin_report" || failedBody.Truncated {
		t.Fatalf("admin failed structured fields = %+v (body=%s)", failedBody, failedMessage.BodyJSON)
	}
	requireNoTruncatedKey(t, failedRaw, failedMessage.BodyJSON)

	progressMessage, ok := messages[progress.MessageID]
	if !ok {
		t.Fatalf("admin progress message %s missing", progress.MessageID)
	}
	if progressMessage.Kind != "report.progress" {
		t.Fatalf("admin progress kind = %q, want report.progress", progressMessage.Kind)
	}
	var progressBody protocol.ReportProgress
	if err := json.Unmarshal([]byte(progressMessage.BodyJSON), &progressBody); err != nil {
		t.Fatalf("decode admin progress body: %v", err)
	}
	if progressBody.Kind != "progress" || progressBody.Text != "正在检查差异" {
		t.Fatalf("admin progress body = %+v", progressBody)
	}
}
