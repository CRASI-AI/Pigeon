package core

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

func observerOwnershipSession(t *testing.T, st *store.Store, sessionID string) store.Session {
	t.Helper()
	var out store.Session
	if err := st.Read(context.Background(), func(q *store.Queries) error {
		var err error
		out, err = q.GetSession(context.Background(), sessionID)
		return err
	}); err != nil {
		t.Fatalf("get session %s: %v", sessionID, err)
	}
	return out
}

func observerOwnershipEvents(t *testing.T, st *store.Store) []store.Event {
	t.Helper()
	var out []store.Event
	if err := st.Read(context.Background(), func(q *store.Queries) error {
		var err error
		out, err = q.ListEvents(context.Background(), 0, 10000)
		return err
	}); err != nil {
		t.Fatalf("list events: %v", err)
	}
	return out
}

func observerOwnershipMessageCount(t *testing.T, st *store.Store, missionID string) int {
	t.Helper()
	var out int
	if err := st.Read(context.Background(), func(q *store.Queries) error {
		messages, err := q.ListMessagesByMission(context.Background(), missionID)
		if err != nil {
			return err
		}
		out = len(messages)
		return nil
	}); err != nil {
		t.Fatalf("list messages: %v", err)
	}
	return out
}

func observerOwnershipArtifactCount(t *testing.T, st *store.Store, missionID string) int {
	t.Helper()
	var out int
	if err := st.Read(context.Background(), func(q *store.Queries) error {
		artifacts, err := q.ListArtifactsByMission(context.Background(), missionID)
		if err != nil {
			return err
		}
		out = len(artifacts)
		return nil
	}); err != nil {
		t.Fatalf("list artifacts: %v", err)
	}
	return out
}

func observerOwnershipOperationExists(t *testing.T, st *store.Store, opID string) bool {
	t.Helper()
	var exists bool
	if err := st.Read(context.Background(), func(q *store.Queries) error {
		_, err := q.GetOperationByID(context.Background(), opID)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		exists = true
		return nil
	}); err != nil {
		t.Fatalf("get operation %s: %v", opID, err)
	}
	return exists
}

// observerOwnershipSetRunning simulates a local dispatch that has activated its
// turn on the session after AttachObserve created the binding.
func observerOwnershipSetRunning(t *testing.T, st *store.Store, sessionID string) store.Session {
	t.Helper()
	now := time.Now().UTC().UnixMilli()
	var out store.Session
	if err := st.Write(context.Background(), func(q *store.Queries) error {
		sess, err := q.GetSession(context.Background(), sessionID)
		if err != nil {
			return err
		}
		sess.State = "running"
		sess.Rev++
		sess.UpdatedAt = now
		if err := q.SaveSession(context.Background(), sess); err != nil {
			return err
		}
		out = sess
		return nil
	}); err != nil {
		t.Fatalf("mark session running: %v", err)
	}
	return out
}

func TestSyncObservedSessionStateYieldsToActiveLocalTurn(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	nativeRef := "native-b2-state"
	if err := e.h.SetExecutionSessionNativeRef(ctx, e.attach.SessionID, nativeRef); err != nil {
		t.Fatalf("SetExecutionSessionNativeRef: %v", err)
	}
	before := observerOwnershipSetRunning(t, e.st, e.attach.SessionID)
	if before.ActiveTurnID == "" {
		t.Fatal("test setup lost the local ActiveTurnID")
	}
	eventsBefore := len(observerOwnershipEvents(t, e.st))

	if err := e.h.SyncObservedSessionState(ctx, e.mission.ID, e.attach.SessionID, e.attach.Slot, "idle"); err != nil {
		t.Fatalf("SyncObservedSessionState: %v", err)
	}
	after := observerOwnershipSession(t, e.st, e.attach.SessionID)
	if after.State != before.State || after.ActiveTurnID != before.ActiveTurnID ||
		after.Rev != before.Rev || after.UpdatedAt != before.UpdatedAt {
		t.Fatalf("observed state sync clobbered active local turn: before=%+v after=%+v", before, after)
	}
	if events := len(observerOwnershipEvents(t, e.st)); events != eventsBefore {
		t.Fatalf("observed state sync appended %d events for an active local turn", events-eventsBefore)
	}

	// Once FinishExecution releases the logical turn, the same mirror works.
	if err := e.h.FinishExecution(ctx, protocol.ExecutionFinish{SessionID: e.attach.SessionID, State: "running"}); err != nil {
		t.Fatalf("FinishExecution: %v", err)
	}
	released := observerOwnershipSession(t, e.st, e.attach.SessionID)
	if released.ActiveTurnID != "" || released.State != "running" {
		t.Fatalf("session after FinishExecution = %+v", released)
	}
	if err := e.h.SyncObservedSessionState(ctx, e.mission.ID, e.attach.SessionID, e.attach.Slot, "idle"); err != nil {
		t.Fatalf("SyncObservedSessionState after release: %v", err)
	}
	afterRelease := observerOwnershipSession(t, e.st, e.attach.SessionID)
	if afterRelease.State != "idle" || afterRelease.ActiveTurnID != "" || afterRelease.Rev <= released.Rev {
		t.Fatalf("state sync after FinishExecution = %+v (released rev %d)", afterRelease, released.Rev)
	}
}

func TestPublishObservedTurnReportYieldsToActiveLocalTurn(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	nativeRef := "native-b2-publish"
	if err := e.h.SetExecutionSessionNativeRef(ctx, e.attach.SessionID, nativeRef); err != nil {
		t.Fatalf("SetExecutionSessionNativeRef: %v", err)
	}
	before := observerOwnershipSetRunning(t, e.st, e.attach.SessionID)
	if before.ActiveTurnID == "" {
		t.Fatal("test setup lost the local ActiveTurnID")
	}
	eventsBefore := len(observerOwnershipEvents(t, e.st))
	messagesBefore := observerOwnershipMessageCount(t, e.st, e.mission.ID)
	artifactsBefore := observerOwnershipArtifactCount(t, e.st, e.mission.ID)
	opID := observedTurnOpID(e.mission.ID, e.attach.Slot, nativeRef, "wm-b2-blocked")
	if observerOwnershipOperationExists(t, e.st, opID) {
		t.Fatal("blocked report operation unexpectedly exists before publish")
	}
	input := ObservedTurnReportInput{
		MissionID: e.mission.ID, SessionID: e.attach.SessionID, Slot: e.attach.Slot,
		NativeRef: nativeRef, Watermark: "wm-b2-blocked", Summary: "不应写入的本机回合外部同步",
	}
	published, err := e.h.PublishObservedTurnReport(ctx, input)
	if err != nil || published {
		t.Fatalf("PublishObservedTurnReport during active local turn = %v, %v; want false, nil", published, err)
	}
	after := observerOwnershipSession(t, e.st, e.attach.SessionID)
	if after.State != before.State || after.ActiveTurnID != before.ActiveTurnID ||
		after.Rev != before.Rev || after.UpdatedAt != before.UpdatedAt {
		t.Fatalf("observed publish clobbered active local turn: before=%+v after=%+v", before, after)
	}
	if got := observerOwnershipMessageCount(t, e.st, e.mission.ID); got != messagesBefore {
		t.Fatalf("blocked publish appended %d messages", got-messagesBefore)
	}
	if observerOwnershipOperationExists(t, e.st, opID) {
		t.Fatal("blocked publish wrote its operation row")
	}
	if got := observerOwnershipArtifactCount(t, e.st, e.mission.ID); got != artifactsBefore {
		t.Fatalf("blocked publish wrote %d artifacts", got-artifactsBefore)
	}
	if got := len(observerOwnershipEvents(t, e.st)); got != eventsBefore {
		t.Fatalf("blocked publish appended %d events", got-eventsBefore)
	}

	// The precheck must also avoid materializing an oversized object before the
	// authoritative write-transaction guard can reject the report.
	oversized := input
	oversized.Watermark = "wm-b2-oversized"
	oversized.Summary = strings.Repeat("超长未提交外部同步回复", 5000)
	published, err = e.h.PublishObservedTurnReport(ctx, oversized)
	if err != nil || published {
		t.Fatalf("oversized publish during active local turn = %v, %v; want false, nil", published, err)
	}
	entries, readErr := os.ReadDir(e.objects)
	if readErr != nil && !os.IsNotExist(readErr) {
		t.Fatalf("read objects dir: %v", readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("blocked oversized publish wrote %d object files", len(entries))
	}
	if got := observerOwnershipArtifactCount(t, e.st, e.mission.ID); got != artifactsBefore {
		t.Fatalf("blocked oversized publish wrote %d artifacts", got-artifactsBefore)
	}

	// After FinishExecution releases the logical turn, the same publish works.
	if err := e.h.FinishExecution(ctx, protocol.ExecutionFinish{SessionID: e.attach.SessionID, State: "idle"}); err != nil {
		t.Fatalf("FinishExecution: %v", err)
	}
	released := observerOwnershipSession(t, e.st, e.attach.SessionID)
	if released.ActiveTurnID != "" || released.State != "idle" {
		t.Fatalf("session after FinishExecution = %+v", released)
	}
	published, err = e.h.PublishObservedTurnReport(ctx, input)
	if err != nil || !published {
		t.Fatalf("PublishObservedTurnReport after FinishExecution = %v, %v; want true, nil", published, err)
	}
	afterPublish := observerOwnershipSession(t, e.st, e.attach.SessionID)
	if afterPublish.State != "idle" || afterPublish.ActiveTurnID != "" || afterPublish.Rev <= released.Rev {
		t.Fatalf("session after recovered publish = %+v (released rev %d)", afterPublish, released.Rev)
	}
	if got := observerOwnershipMessageCount(t, e.st, e.mission.ID); got != messagesBefore+1 {
		t.Fatalf("recovered publish messages = %d, want %d", got, messagesBefore+1)
	}
	if !observerOwnershipOperationExists(t, e.st, opID) {
		t.Fatal("recovered publish did not write its operation row")
	}
	if got := observerOwnershipArtifactCount(t, e.st, e.mission.ID); got != artifactsBefore {
		t.Fatalf("recovered short publish wrote %d artifacts", got-artifactsBefore)
	}
	if got := len(observerOwnershipEvents(t, e.st)); got <= eventsBefore {
		t.Fatal("recovered publish did not append events")
	}
}
