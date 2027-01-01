package core

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

func dedupeInsertReportDone(t *testing.T, env *testEnv, id, opID string, body protocol.ReportDone) {
	t.Helper()
	if err := env.st.Write(context.Background(), func(q *store.Queries) error {
		return q.InsertMessage(context.Background(), store.Message{
			ID: id, MissionID: env.mission.ID, SessionID: env.attach.SessionID,
			AuthorID: env.attach.Slot, Kind: "report.done",
			BodyJSON: string(marshalRaw(body)), OpID: opID, CreatedAt: env.h.nowMS(),
		})
	}); err != nil {
		t.Fatalf("insert report.done fixture: %v", err)
	}
}

func TestRecordObservedWatermarkConsumedIsIdempotentMetadataOnly(t *testing.T) {
	ctx := context.Background()
	const nativeRef = "native-record-watermark"
	env, _ := wave7f1PrepareObservedSession(t, nativeRef, "idle")
	input := ObservedWatermarkInput{
		MissionID: env.mission.ID, SessionID: env.attach.SessionID, Slot: env.attach.Slot,
		NativeRef: nativeRef, Watermark: "wm-record-watermark",
	}
	opID := observedTurnOpID(input.MissionID, input.Slot, input.NativeRef, input.Watermark)
	beforeSession := observerOwnershipSession(t, env.st, env.attach.SessionID)
	beforeMessages := observerOwnershipMessageCount(t, env.st, env.mission.ID)
	beforeArtifacts := observerOwnershipArtifactCount(t, env.st, env.mission.ID)
	beforeEvents := len(observerOwnershipEvents(t, env.st))
	pushes := make(chan protocol.EventView, 1)
	env.h.SetPushEventHook(func(ev protocol.EventView) { pushes <- ev })

	if err := env.h.RecordObservedWatermarkConsumed(ctx, input); err != nil {
		t.Fatalf("RecordObservedWatermarkConsumed: %v", err)
	}
	op := env.operationByID(t, opID)
	var ctrl store.ControlState
	if err := env.st.Read(ctx, func(q *store.Queries) error {
		var err error
		ctrl, err = q.GetControl(ctx)
		return err
	}); err != nil {
		t.Fatalf("get control: %v", err)
	}
	if op.ID != opID || op.PrincipalID != observedOperationPrincipal || op.MsgID != opID {
		t.Fatalf("watermark operation identity = %+v", op)
	}
	if op.Kind != observedWatermarkOperationKind || op.State != "completed" {
		t.Fatalf("watermark operation kind/state = %q/%q", op.Kind, op.State)
	}
	if op.SessionID != input.SessionID || op.NativeRef != nativeRef || op.Epoch != ctrl.Epoch {
		t.Fatalf("watermark operation scope = %+v, want session=%s native=%s epoch=%d",
			op, input.SessionID, nativeRef, ctrl.Epoch)
	}
	if op.RequestHash != observedTurnRequestHash(input.MissionID, input.Slot, input.NativeRef, input.Watermark) {
		t.Fatalf("watermark request hash = %q", op.RequestHash)
	}
	if op.RunID != "" || op.TurnID != "" || op.ParentID != "" || op.Attempt != 0 || op.Rev != 1 {
		t.Fatalf("watermark operation carried unexpected execution fields: %+v", op)
	}
	if after := observerOwnershipSession(t, env.st, env.attach.SessionID); after != beforeSession {
		t.Fatalf("watermark recording changed session: before=%+v after=%+v", beforeSession, after)
	}
	if got := observerOwnershipMessageCount(t, env.st, env.mission.ID); got != beforeMessages {
		t.Fatalf("watermark recording appended %d messages", got-beforeMessages)
	}
	if got := observerOwnershipArtifactCount(t, env.st, env.mission.ID); got != beforeArtifacts {
		t.Fatalf("watermark recording appended %d artifacts", got-beforeArtifacts)
	}
	if got := len(observerOwnershipEvents(t, env.st)); got != beforeEvents {
		t.Fatalf("watermark recording appended %d events", got-beforeEvents)
	}
	entries, err := os.ReadDir(env.objects)
	if err != nil {
		t.Fatalf("read objects dir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("watermark recording created %d immutable objects", len(entries))
	}
	select {
	case ev := <-pushes:
		t.Fatalf("watermark recording emitted a push event: %+v", ev)
	default:
	}

	if err := env.h.RecordObservedWatermarkConsumed(ctx, input); err != nil {
		t.Fatalf("idempotent RecordObservedWatermarkConsumed: %v", err)
	}
	if again := env.operationByID(t, opID); again != op {
		t.Fatalf("idempotent watermark call changed operation: before=%+v after=%+v", op, again)
	}
	if got := observerOwnershipMessageCount(t, env.st, env.mission.ID); got != beforeMessages {
		t.Fatalf("idempotent watermark call appended messages: %d", got-beforeMessages)
	}

	// The secondary idempotency key is (principal_id, msg_id), not only the
	// primary operation id. Seed a row with that identity under another id.
	env2, _ := wave7f1PrepareObservedSession(t, "native-record-watermark-msg", "idle")
	input2 := ObservedWatermarkInput{
		MissionID: env2.mission.ID, SessionID: env2.attach.SessionID, Slot: env2.attach.Slot,
		NativeRef: "native-record-watermark-msg", Watermark: "wm-record-watermark-msg",
	}
	opID2 := observedTurnOpID(input2.MissionID, input2.Slot, input2.NativeRef, input2.Watermark)
	var ctrl2 store.ControlState
	if err := env2.st.Read(ctx, func(q *store.Queries) error {
		var err error
		ctrl2, err = q.GetControl(ctx)
		return err
	}); err != nil {
		t.Fatalf("get second control: %v", err)
	}
	existing := store.Operation{
		ID: "op_existing_watermark_msg", PrincipalID: observedOperationPrincipal, MsgID: opID2,
		RequestHash: "seed-hash", Kind: observedWatermarkOperationKind, SessionID: input2.SessionID,
		Epoch: ctrl2.Epoch, PayloadJSON: "{}", ResultJSON: "{}", State: "completed",
		NativeRef: input2.NativeRef, Rev: 1, CreatedAt: 1, UpdatedAt: 1,
	}
	if err := env2.st.Write(ctx, func(q *store.Queries) error {
		return q.InsertOperation(ctx, existing)
	}); err != nil {
		t.Fatalf("seed existing watermark operation: %v", err)
	}
	if err := env2.h.RecordObservedWatermarkConsumed(ctx, input2); err != nil {
		t.Fatalf("RecordObservedWatermarkConsumed with msg-only existing row: %v", err)
	}
	if observerOwnershipOperationExists(t, env2.st, opID2) {
		t.Fatal("watermark recorder inserted a second row despite the (principal_id,msg_id) match")
	}
	if got := env2.operationByID(t, existing.ID); got != existing {
		t.Fatalf("msg-only existing watermark operation changed: before=%+v after=%+v", existing, got)
	}

	requireProtocolCode(t, env.h.RecordObservedWatermarkConsumed(ctx, ObservedWatermarkInput{}),
		protocol.CodeInvalidArgument)
}

type coreDedupeMessage struct {
	id   string
	opID string
	body protocol.ReportDone
}

func TestPublishObservedTurnReportDeduplicatesLatestLocalReportBody(t *testing.T) {
	ctx := context.Background()
	prefix := strings.Repeat("相同历史前缀。", 600)
	if len([]byte(prefix)) < observedDedupeMinPrefixBytes {
		t.Fatalf("fixture prefix bytes = %d, want at least %d", len([]byte(prefix)), observedDedupeMinPrefixBytes)
	}
	shortPrefix := strings.Repeat("短", 30)
	shortSummary := shortPrefix + strings.Repeat("新", 200)
	if len([]byte(shortPrefix)) >= observedDedupeMinPrefixBytes ||
		len([]byte(shortSummary)) < observedDedupeMinPrefixBytes {
		t.Fatalf("short prefix fixture bytes = %d/%d", len([]byte(shortPrefix)), len([]byte(shortSummary)))
	}
	tests := []struct {
		name      string
		nativeRef string
		summary   string
		messages  []coreDedupeMessage
		suppress  bool
	}{
		{
			name: "latest legacy exact body without origin", nativeRef: "native-dedupe-legacy-exact",
			summary: "相同正文",
			messages: []coreDedupeMessage{{
				id: "msg_legacy_exact", opID: "op_legacy_exact",
				body: protocol.ReportDone{Kind: "done", Outcome: "相同正文", ArtifactIDs: []string{}},
			}},
			suppress: true,
		},
		{
			name: "normalizes external prefix on explicit local origin", nativeRef: "native-dedupe-prefix",
			summary: "相同正文",
			messages: []coreDedupeMessage{{
				id: "msg_local_prefix", opID: "op_local_prefix",
				body: protocol.ReportDone{
					Kind: "done", Outcome: "【外部会话同步】\n相同正文", ArtifactIDs: []string{},
					Origin: "local_dispatch",
				},
			}},
			suppress: true,
		},
		{
			name: "truncated flag matches longer summary prefix", nativeRef: "native-dedupe-truncated",
			summary: prefix + "外部完整后续",
			messages: []coreDedupeMessage{{
				id: "msg_local_truncated", opID: "op_local_truncated",
				body: protocol.ReportDone{
					Kind: "done", Outcome: prefix, ArtifactIDs: []string{}, Truncated: true,
				},
			}},
			suppress: true,
		},
		{
			name: "artifact suffix without truncated flag matches prefix", nativeRef: "native-dedupe-artifact-note",
			summary: prefix + "外部完整后续",
			messages: []coreDedupeMessage{{
				id: "msg_local_artifact_note", opID: "op_local_artifact_note",
				body: protocol.ReportDone{
					Kind: "done", Outcome: prefix + "\n…全文见只读产物卡", ArtifactIDs: []string{},
				},
			}},
			suppress: true,
		},
		{
			name: "local oversize suffix without truncated flag matches prefix", nativeRef: "native-dedupe-oversize-note",
			summary: prefix + "外部完整后续",
			messages: []coreDedupeMessage{{
				id: "msg_local_oversize_note", opID: "op_local_oversize_note",
				body: protocol.ReportDone{
					Kind: "done", Outcome: prefix + "\n…输出过长，未能生成只读产物卡", ArtifactIDs: []string{},
				},
			}},
			suppress: true,
		},
		{
			name: "truncated prefix shorter than 256 bytes does not match", nativeRef: "native-dedupe-short-prefix",
			summary: shortSummary,
			messages: []coreDedupeMessage{{
				id: "msg_local_short", opID: "op_local_short",
				body: protocol.ReportDone{
					Kind: "done", Outcome: shortPrefix, ArtifactIDs: []string{}, Truncated: true,
				},
			}},
			suppress: false,
		},
		{
			name: "older matching local body does not suppress newer local body", nativeRef: "native-dedupe-older-only",
			summary: "更早但已过去的正文",
			messages: []coreDedupeMessage{
				{
					id: "msg_local_older", opID: "op_local_older",
					body: protocol.ReportDone{Kind: "done", Outcome: "更早但已过去的正文", ArtifactIDs: []string{}},
				},
				{
					id: "msg_local_newer", opID: "op_local_newer",
					body: protocol.ReportDone{Kind: "done", Outcome: "最新一轮不同正文", ArtifactIDs: []string{}},
				},
			},
			suppress: false,
		},
		{
			name: "latest external obs row with same body still publishes", nativeRef: "native-dedupe-external-row",
			summary: "外部同步正文",
			messages: []coreDedupeMessage{{
				id: "msg_previous_external", opID: "obs:previous-external",
				body: protocol.ReportDone{
					Kind: "done", Outcome: "【外部会话同步】\n外部同步正文", ArtifactIDs: []string{},
					Origin: "external_sync",
				},
			}},
			suppress: false,
		},
		{
			name: "latest other origin with same body still publishes", nativeRef: "native-dedupe-other-origin",
			summary: "其他来源正文",
			messages: []coreDedupeMessage{{
				id: "msg_other_origin", opID: "op_other_origin",
				body: protocol.ReportDone{
					Kind: "done", Outcome: "其他来源正文", ArtifactIDs: []string{},
					Origin: "mcp_report",
				},
			}},
			suppress: false,
		},
		{
			name: "latest local different body still publishes", nativeRef: "native-dedupe-different-body",
			summary: "真正的新一轮不同正文",
			messages: []coreDedupeMessage{{
				id: "msg_local_previous", opID: "op_local_previous",
				body: protocol.ReportDone{Kind: "done", Outcome: "本机上一轮正文", ArtifactIDs: []string{}},
			}},
			suppress: false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env, _ := wave7f1PrepareObservedSession(t, tc.nativeRef, "idle")
			for _, msg := range tc.messages {
				dedupeInsertReportDone(t, env, msg.id, msg.opID, msg.body)
			}
			beforeMessages := observerOwnershipMessageCount(t, env.st, env.mission.ID)
			beforeEvents := len(observerOwnershipEvents(t, env.st))
			beforeSession := observerOwnershipSession(t, env.st, env.attach.SessionID)
			watermark := "wm-" + tc.nativeRef
			opID := observedTurnOpID(env.mission.ID, env.attach.Slot, tc.nativeRef, watermark)
			published, err := env.h.PublishObservedTurnReport(ctx, ObservedTurnReportInput{
				MissionID: env.mission.ID, SessionID: env.attach.SessionID, Slot: env.attach.Slot,
				NativeRef: tc.nativeRef, Watermark: watermark, Summary: tc.summary,
			})
			if err != nil {
				t.Fatalf("PublishObservedTurnReport: %v", err)
			}
			if published != !tc.suppress {
				t.Fatalf("PublishObservedTurnReport published=%v, want %v", published, !tc.suppress)
			}
			op := env.operationByID(t, opID)
			if tc.suppress {
				if op.Kind != observedWatermarkOperationKind || op.State != "completed" {
					t.Fatalf("dedupe operation = %+v, want completed watermark", op)
				}
				if got := observerOwnershipMessageCount(t, env.st, env.mission.ID); got != beforeMessages {
					t.Fatalf("dedupe appended %d messages", got-beforeMessages)
				}
				if got := len(observerOwnershipEvents(t, env.st)); got != beforeEvents {
					t.Fatalf("dedupe appended %d events", got-beforeEvents)
				}
				if after := observerOwnershipSession(t, env.st, env.attach.SessionID); after != beforeSession {
					t.Fatalf("dedupe changed session: before=%+v after=%+v", beforeSession, after)
				}
				return
			}
			if op.Kind != observedOperationKind || op.State != "completed" {
				t.Fatalf("published operation = %+v, want completed observer.report", op)
			}
			if got := observerOwnershipMessageCount(t, env.st, env.mission.ID); got != beforeMessages+1 {
				t.Fatalf("published messages = %d, want %d", got, beforeMessages+1)
			}
			var messages []store.Message
			if err := env.st.Read(ctx, func(q *store.Queries) error {
				var err error
				messages, err = q.ListMessagesByMission(ctx, env.mission.ID)
				return err
			}); err != nil {
				t.Fatalf("list messages: %v", err)
			}
			var publishedMessage store.Message
			for _, message := range messages {
				if message.OpID == opID {
					publishedMessage = message
					break
				}
			}
			if publishedMessage.ID == "" {
				t.Fatalf("published report with op_id %s not found", opID)
			}
			var body protocol.ReportDone
			if err := json.Unmarshal([]byte(publishedMessage.BodyJSON), &body); err != nil {
				t.Fatalf("decode published report: %v", err)
			}
			if !strings.HasPrefix(body.Outcome, observedReplyHeader) ||
				!strings.Contains(body.Outcome, tc.summary) {
				t.Fatalf("published outcome = %q, want external body containing %q", body.Outcome, tc.summary)
			}
		})
	}
}

func TestPublishObservedTurnReportLocalBodyDedupeSkipsArtifactObject(t *testing.T) {
	ctx := context.Background()
	const nativeRef = "native-dedupe-orphan-object"
	env, _ := wave7f1PrepareObservedSession(t, nativeRef, "idle")
	prefix := strings.Repeat("本机长历史正文。", 6000)
	summary := prefix + strings.Repeat("外部后续完整内容", 1000)
	if len([]byte(summary)) <= maxObservedReplyBytes {
		t.Fatalf("fixture summary bytes = %d, want > %d", len([]byte(summary)), maxObservedReplyBytes)
	}
	dedupeInsertReportDone(t, env, "msg_local_long_history", "op_local_long_history",
		protocol.ReportDone{Kind: "done", Outcome: prefix, ArtifactIDs: []string{}, Truncated: true})
	beforeSession := observerOwnershipSession(t, env.st, env.attach.SessionID)
	beforeEvents := len(observerOwnershipEvents(t, env.st))
	beforeMessages := observerOwnershipMessageCount(t, env.st, env.mission.ID)
	beforeArtifacts := observerOwnershipArtifactCount(t, env.st, env.mission.ID)
	watermark := "wm-dedupe-orphan-object"
	published, err := env.h.PublishObservedTurnReport(ctx, ObservedTurnReportInput{
		MissionID: env.mission.ID, SessionID: env.attach.SessionID, Slot: env.attach.Slot,
		NativeRef: nativeRef, Watermark: watermark, Summary: summary,
	})
	if err != nil || published {
		t.Fatalf("oversized local duplicate publish = %v, %v; want false, nil", published, err)
	}
	if got := observerOwnershipMessageCount(t, env.st, env.mission.ID); got != beforeMessages {
		t.Fatalf("dedupe appended %d messages", got-beforeMessages)
	}
	if got := observerOwnershipArtifactCount(t, env.st, env.mission.ID); got != beforeArtifacts {
		t.Fatalf("dedupe appended %d artifacts", got-beforeArtifacts)
	}
	entries, err := os.ReadDir(env.objects)
	if err != nil {
		t.Fatalf("read objects dir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("oversized dedupe created %d orphan object files", len(entries))
	}
	if got := len(observerOwnershipEvents(t, env.st)); got != beforeEvents {
		t.Fatalf("dedupe appended %d events", got-beforeEvents)
	}
	if after := observerOwnershipSession(t, env.st, env.attach.SessionID); after != beforeSession {
		t.Fatalf("dedupe changed session: before=%+v after=%+v", beforeSession, after)
	}
	op := env.operationByID(t, observedTurnOpID(env.mission.ID, env.attach.Slot, nativeRef, watermark))
	if op.Kind != observedWatermarkOperationKind || op.State != "completed" {
		t.Fatalf("oversized dedupe operation = %+v", op)
	}
}
