package core

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"pigeon/internal/protocol"
)

func waitAdminReportPush(t *testing.T, ch <-chan protocol.EventView) protocol.EventView {
	t.Helper()
	select {
	case evt := <-ch:
		return evt
	case <-time.After(2 * time.Second):
		t.Fatal("push hook was not invoked")
		return protocol.EventView{}
	}
}

func requireNoAdminReportPush(t *testing.T, ch <-chan protocol.EventView) {
	t.Helper()
	select {
	case evt := <-ch:
		t.Fatalf("unexpected push hook event: %+v", evt)
	case <-time.After(80 * time.Millisecond):
	}
}

func adminReportMessageByID(t *testing.T, messages protocol.MessageList, id string) protocol.MessageView {
	t.Helper()
	for _, message := range messages.Messages {
		if message.ID == id {
			return message
		}
	}
	t.Fatalf("message %s missing from %+v", id, messages.Messages)
	return protocol.MessageView{}
}

func adminReportArchiveMission(t *testing.T, e *testEnv, missionID string, rev int64, msgID string) {
	t.Helper()
	ctx := context.Background()
	pairing, err := e.h.CreatePairing(ctx, CreatePairingInput{TTLSeconds: 60, Name: "admin-report-test", Platform: "macos"})
	if err != nil {
		t.Fatalf("CreatePairing: %v", err)
	}
	paired, err := e.h.CompletePairing(ctx, protocol.PairCompleteRequest{
		Code: pairing.Code, Name: "admin-report-test", Platform: "macos",
	})
	if err != nil {
		t.Fatalf("CompletePairing: %v", err)
	}
	if _, err := e.h.HandleDeviceCommand(ctx, paired.Device.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: msgID, Action: protocol.CommandArchiveMission,
		MissionID: missionID, ExpectedRev: rev,
	}); err != nil {
		t.Fatalf("archive mission: %v", err)
	}
}

func TestAdminReportWritesRoleAuthoredMessagesEventsAndSanitizedPush(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	pushes := make(chan protocol.EventView, 8)
	e.h.SetPushEventHook(func(evt protocol.EventView) { pushes <- evt })

	done, err := e.h.AdminReport(ctx, AdminReportInput{
		MissionID: e.mission.ID, Summary: "  本轮交付完成  ",
	})
	if err != nil {
		t.Fatalf("AdminReport done: %v", err)
	}
	if done.MissionID != e.mission.ID || done.WorkspaceKey != e.mission.WorkspaceKey ||
		done.Slot != "executor" || done.AuthorID != "executor" || done.Status != "done" ||
		done.MessageKind != "report.done" || done.MessageID == "" || done.EventSeq == 0 || done.At == "" {
		t.Fatalf("done result = %+v", done)
	}
	donePush := waitAdminReportPush(t, pushes)
	if donePush.Kind != "report.done" || donePush.MissionID != e.mission.ID ||
		donePush.Seq != done.EventSeq || len(donePush.Projection) != 0 {
		t.Fatalf("done push event = %+v", donePush)
	}
	pushJSON, _ := json.Marshal(donePush)
	if strings.Contains(string(pushJSON), "本轮交付完成") {
		t.Fatalf("push event leaked the report summary: %s", pushJSON)
	}

	progress, err := e.h.AdminReport(ctx, AdminReportInput{
		MissionID: e.mission.ID, Slot: "reviewer", Status: "progress", Summary: "正在检查差异",
	})
	if err != nil {
		t.Fatalf("AdminReport progress: %v", err)
	}
	if progress.AuthorID != "reviewer" || progress.Status != "progress" || progress.MessageKind != "report.progress" {
		t.Fatalf("progress result = %+v", progress)
	}
	requireNoAdminReportPush(t, pushes)

	failed, err := e.h.AdminReport(ctx, AdminReportInput{
		MissionID: e.mission.ID, Status: "failed", Summary: "构建失败",
	})
	if err != nil {
		t.Fatalf("AdminReport failed: %v", err)
	}
	if failed.Status != "failed" || failed.MessageKind != "report.done" || failed.AuthorID != "executor" {
		t.Fatalf("failed result = %+v", failed)
	}
	failedPush := waitAdminReportPush(t, pushes)
	if failedPush.Kind != "report.done" || failedPush.Seq != failed.EventSeq ||
		len(failedPush.Projection) != 0 {
		t.Fatalf("failed push event = %+v", failedPush)
	}
	failedPushJSON, _ := json.Marshal(failedPush)
	if strings.Contains(string(failedPushJSON), "构建失败") {
		t.Fatalf("failed push event leaked the report summary: %s", failedPushJSON)
	}

	messages, err := e.h.ListMissionMessages(ctx, e.mission.ID, 100)
	if err != nil {
		t.Fatalf("ListMissionMessages: %v", err)
	}
	doneMessage := adminReportMessageByID(t, messages, done.MessageID)
	if doneMessage.AuthorID != "executor" || doneMessage.Kind != "report.done" ||
		doneMessage.SessionID != "" || doneMessage.RunID != "" {
		t.Fatalf("done message = %+v", doneMessage)
	}
	var doneBody protocol.ReportDone
	if err := json.Unmarshal(doneMessage.Body, &doneBody); err != nil {
		t.Fatalf("decode done body: %v", err)
	}
	if doneBody.Kind != "done" || doneBody.Outcome != "本轮交付完成" || len(doneBody.ArtifactIDs) != 0 {
		t.Fatalf("done body = %+v", doneBody)
	}
	progressMessage := adminReportMessageByID(t, messages, progress.MessageID)
	if progressMessage.AuthorID != "reviewer" || progressMessage.Kind != "report.progress" {
		t.Fatalf("progress message = %+v", progressMessage)
	}
	var progressBody protocol.ReportProgress
	if err := json.Unmarshal(progressMessage.Body, &progressBody); err != nil {
		t.Fatalf("decode progress body: %v", err)
	}
	if progressBody.Kind != "progress" || progressBody.Text != "正在检查差异" || progressBody.Phase == "" {
		t.Fatalf("progress body = %+v", progressBody)
	}
	failedMessage := adminReportMessageByID(t, messages, failed.MessageID)
	var failedBody protocol.ReportDone
	if err := json.Unmarshal(failedMessage.Body, &failedBody); err != nil {
		t.Fatalf("decode failed body: %v", err)
	}
	if !strings.HasPrefix(failedBody.Outcome, "执行失败") ||
		failedBody.Outcome != "执行失败：构建失败" {
		t.Fatalf("failed body outcome = %q", failedBody.Outcome)
	}

	alreadyPrefixed, err := e.h.AdminReport(ctx, AdminReportInput{
		MissionID: e.mission.ID, Status: "failed", Summary: "执行失败：保留原前缀",
	})
	if err != nil {
		t.Fatalf("AdminReport prefixed failure: %v", err)
	}
	_ = waitAdminReportPush(t, pushes)
	messages, err = e.h.ListMissionMessages(ctx, e.mission.ID, 100)
	if err != nil {
		t.Fatalf("ListMissionMessages: %v", err)
	}
	var prefixedBody protocol.ReportDone
	if err := json.Unmarshal(adminReportMessageByID(t, messages, alreadyPrefixed.MessageID).Body, &prefixedBody); err != nil {
		t.Fatal(err)
	}
	if prefixedBody.Outcome != "执行失败：保留原前缀" {
		t.Fatalf("prefixed failure outcome = %q", prefixedBody.Outcome)
	}

	for _, result := range []AdminReportResult{done, progress, failed} {
		batch, err := e.h.EventsAfter(ctx, result.EventSeq-1, 1)
		if err != nil {
			t.Fatalf("EventsAfter: %v", err)
		}
		if len(batch.Events) != 1 || batch.Events[0].Seq != result.EventSeq ||
			batch.Events[0].Kind != "message.appended" || batch.Events[0].EntityRef != result.MessageID {
			t.Fatalf("report event = %+v", batch.Events)
		}
		var projection map[string]any
		if err := json.Unmarshal(batch.Events[0].Projection, &projection); err != nil {
			t.Fatalf("decode event projection: %v", err)
		}
		if projection["kind"] != result.MessageKind || projection["message_id"] != result.MessageID {
			t.Fatalf("event projection = %v", projection)
		}
	}
}

func TestAdminReportWorkspaceSelectionArchivedAndStoppedBoundaries(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()

	second, err := e.h.CreateMission(ctx, CreateMissionInput{Title: "newest active", WorkspaceKey: e.mission.WorkspaceKey})
	if err != nil {
		t.Fatalf("CreateMission second: %v", err)
	}
	if _, err := e.h.PostMessage(ctx, PostMessageInput{
		MissionID: second.ID, AuthorID: "local-human", Text: "bump second", ExpectedRev: second.Rev,
	}); err != nil {
		t.Fatalf("PostMessage second: %v", err)
	}
	archived, err := e.h.CreateMission(ctx, CreateMissionInput{Title: "archived newer", WorkspaceKey: e.mission.WorkspaceKey})
	if err != nil {
		t.Fatalf("CreateMission archived: %v", err)
	}
	adminReportArchiveMission(t, e, archived.ID, archived.Rev, "admin-report-archive")

	projected, err := e.h.AdminReport(ctx, AdminReportInput{
		MissionID: archived.ID, Summary: "must not write archived",
	})
	if projected.MessageID != "" {
		t.Fatalf("archived report wrote a message: %+v", projected)
	}
	requireProtocolCode(t, err, protocol.CodeDenied)

	byWorkspace, err := e.h.AdminReport(ctx, AdminReportInput{
		WorkspaceKey: e.mission.WorkspaceKey, Summary: "selected by workspace",
	})
	if err != nil {
		t.Fatalf("AdminReport by workspace: %v", err)
	}
	if byWorkspace.MissionID != second.ID {
		t.Fatalf("workspace selection = %+v, want mission %s", byWorkspace, second.ID)
	}
	secondMessages, err := e.h.ListMissionMessages(ctx, second.ID, 100)
	if err != nil {
		t.Fatalf("second messages: %v", err)
	}
	adminReportMessageByID(t, secondMessages, byWorkspace.MessageID)
	firstMessages, err := e.h.ListMissionMessages(ctx, e.mission.ID, 100)
	if err != nil {
		t.Fatalf("first messages: %v", err)
	}
	for _, message := range firstMessages.Messages {
		if message.ID == byWorkspace.MessageID {
			t.Fatalf("workspace report landed on the wrong mission: %+v", message)
		}
	}
	if _, err := e.h.AdminReport(ctx, AdminReportInput{WorkspaceKey: "repo:missing", Summary: "no mission"}); err == nil {
		t.Fatal("workspace without an active mission was accepted")
	} else {
		requireProtocolCode(t, err, protocol.CodeNotFound)
	}

	invalid := []AdminReportInput{
		{Summary: "missing selector"},
		{MissionID: e.mission.ID},
		{MissionID: e.mission.ID, Summary: "   "},
		{MissionID: e.mission.ID, Summary: strings.Repeat("a", adminReportMaxSummaryBytes+1)},
		{MissionID: e.mission.ID, Summary: "bad status", Status: "unknown"},
		{MissionID: e.mission.ID, Summary: "bad slot", Slot: "Bad Slot"},
	}
	for _, input := range invalid {
		if _, err := e.h.AdminReport(ctx, input); err == nil {
			t.Fatalf("invalid AdminReport input was accepted: %+v", input)
		} else {
			requireProtocolCode(t, err, protocol.CodeInvalidArgument)
		}
	}
	if _, err := e.h.AdminReport(ctx, AdminReportInput{
		MissionID: e.mission.ID, Summary: strings.Repeat("a", adminReportMaxSummaryBytes),
	}); err != nil {
		t.Fatalf("max-size summary was rejected: %v", err)
	}

	if _, err := e.h.Stop(ctx, "admin report stopped test"); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if _, err := e.h.AdminReport(ctx, AdminReportInput{
		MissionID: e.mission.ID, Summary: "must not write while stopped",
	}); err == nil {
		t.Fatal("AdminReport succeeded while the hub was stopped")
	} else {
		requireProtocolCode(t, err, protocol.CodeStopped)
	}
}
