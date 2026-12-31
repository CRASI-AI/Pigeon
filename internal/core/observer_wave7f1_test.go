package core

import (
	"context"
	"encoding/json"
	"testing"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

// wave7f1PrepareObservedSession creates one mounted observed session with a
// released logical turn (ActiveTurnID == "") in the requested state so a
// publication can be attempted.
func wave7f1PrepareObservedSession(t *testing.T, nativeRef, state string) (*testEnv, store.Session) {
	t.Helper()
	env := newTestEnv(t, nil, nil)
	ctx := context.Background()
	if err := env.h.SetExecutionSessionNativeRef(ctx, env.attach.SessionID, nativeRef); err != nil {
		t.Fatalf("SetExecutionSessionNativeRef: %v", err)
	}
	if err := env.h.FinishExecution(ctx, protocol.ExecutionFinish{
		SessionID: env.attach.SessionID, State: state,
	}); err != nil {
		t.Fatalf("FinishExecution: %v", err)
	}
	return env, observerOwnershipSession(t, env.st, env.attach.SessionID)
}

// wave7f1SessionUpdatedStates returns the projected states of every
// session.updated event appended after eventsFrom.
func wave7f1SessionUpdatedStates(t *testing.T, st *store.Store, eventsFrom int) []string {
	t.Helper()
	events := observerOwnershipEvents(t, st)
	if eventsFrom > len(events) {
		t.Fatalf("event log shrank from %d to %d", eventsFrom, len(events))
	}
	out := make([]string, 0)
	for _, ev := range events[eventsFrom:] {
		if ev.Kind != "session.updated" {
			continue
		}
		var projection struct {
			State string `json:"state"`
		}
		if err := json.Unmarshal([]byte(ev.ProjectionJSON), &projection); err != nil {
			t.Fatalf("decode session.updated projection: %v", err)
		}
		out = append(out, projection.State)
	}
	return out
}

func TestListObservedSessionBindingsIncludesSessionRev(t *testing.T) {
	ctx := context.Background()
	env, sess := wave7f1PrepareObservedSession(t, "native-wave7f1-bind", "idle")
	bindings, err := env.h.ListObservedSessionBindings(ctx)
	if err != nil {
		t.Fatalf("ListObservedSessionBindings: %v", err)
	}
	found := false
	for _, binding := range bindings {
		if binding.MissionID != env.mission.ID || binding.Slot != env.attach.Slot {
			continue
		}
		found = true
		if binding.SessionID != sess.ID {
			t.Fatalf("binding session_id = %q, want %q", binding.SessionID, sess.ID)
		}
		if binding.SessionRev != sess.Rev {
			t.Fatalf("binding session_rev = %d, want %d", binding.SessionRev, sess.Rev)
		}
		if binding.State != sess.State {
			t.Fatalf("binding state = %q, want %q", binding.State, sess.State)
		}
	}
	if !found {
		t.Fatal("observed session binding was not listed")
	}
}

func TestPublishObservedTurnReportWritesFinalStateInSingleTransaction(t *testing.T) {
	ctx := context.Background()

	t.Run("running final state writes one running event without idle", func(t *testing.T) {
		const (
			nativeRef = "native-wave7f1-running"
			watermark = "wm-wave7f1-running"
		)
		env, before := wave7f1PrepareObservedSession(t, nativeRef, "running")
		eventsBefore := len(observerOwnershipEvents(t, env.st))
		messagesBefore := observerOwnershipMessageCount(t, env.st, env.mission.ID)
		opID := observedTurnOpID(env.mission.ID, env.attach.Slot, nativeRef, watermark)
		if observerOwnershipOperationExists(t, env.st, opID) {
			t.Fatal("report operation unexpectedly exists before publish")
		}

		published, err := env.h.PublishObservedTurnReport(ctx, ObservedTurnReportInput{
			MissionID: env.mission.ID, SessionID: env.attach.SessionID, Slot: env.attach.Slot,
			NativeRef: nativeRef, Watermark: watermark, Summary: "运行中定稿的外部回复",
			FinalState: "running", ExpectedSessionRev: before.Rev,
		})
		if err != nil || !published {
			t.Fatalf("PublishObservedTurnReport = %v, %v; want true, nil", published, err)
		}
		after := observerOwnershipSession(t, env.st, env.attach.SessionID)
		if after.State != "running" || after.ActiveTurnID != "" {
			t.Fatalf("session after publish = %+v, want running with no active turn", after)
		}
		if after.Rev != before.Rev+1 {
			t.Fatalf("session rev after publish = %d, want %d (single transaction)", after.Rev, before.Rev+1)
		}
		states := wave7f1SessionUpdatedStates(t, env.st, eventsBefore)
		if len(states) != 1 || states[0] != "running" {
			t.Fatalf("session.updated states after publish = %v, want exactly [running] (no transient idle)", states)
		}
		if got := observerOwnershipMessageCount(t, env.st, env.mission.ID); got != messagesBefore+1 {
			t.Fatalf("publish messages = %d, want %d", got, messagesBefore+1)
		}
		if !observerOwnershipOperationExists(t, env.st, opID) {
			t.Fatal("publish did not write its durable operation row")
		}
	})

	t.Run("empty final state still writes idle", func(t *testing.T) {
		const (
			nativeRef = "native-wave7f1-default-idle"
			watermark = "wm-wave7f1-default-idle"
		)
		env, before := wave7f1PrepareObservedSession(t, nativeRef, "running")
		eventsBefore := len(observerOwnershipEvents(t, env.st))
		published, err := env.h.PublishObservedTurnReport(ctx, ObservedTurnReportInput{
			MissionID: env.mission.ID, SessionID: env.attach.SessionID, Slot: env.attach.Slot,
			NativeRef: nativeRef, Watermark: watermark, Summary: "默认回到空闲的外部回复",
			ExpectedSessionRev: before.Rev,
		})
		if err != nil || !published {
			t.Fatalf("PublishObservedTurnReport = %v, %v; want true, nil", published, err)
		}
		after := observerOwnershipSession(t, env.st, env.attach.SessionID)
		if after.State != "idle" {
			t.Fatalf("session state after publish = %q, want idle", after.State)
		}
		if states := wave7f1SessionUpdatedStates(t, env.st, eventsBefore); len(states) != 1 || states[0] != "idle" {
			t.Fatalf("session.updated states after publish = %v, want exactly [idle]", states)
		}
	})

	t.Run("invalid final state is rejected without writes", func(t *testing.T) {
		const (
			nativeRef = "native-wave7f1-invalid-state"
			watermark = "wm-wave7f1-invalid-state"
		)
		env, before := wave7f1PrepareObservedSession(t, nativeRef, "running")
		eventsBefore := len(observerOwnershipEvents(t, env.st))
		messagesBefore := observerOwnershipMessageCount(t, env.st, env.mission.ID)
		opID := observedTurnOpID(env.mission.ID, env.attach.Slot, nativeRef, watermark)
		published, err := env.h.PublishObservedTurnReport(ctx, ObservedTurnReportInput{
			MissionID: env.mission.ID, SessionID: env.attach.SessionID, Slot: env.attach.Slot,
			NativeRef: nativeRef, Watermark: watermark, Summary: "非法最终状态",
			FinalState: "paused", ExpectedSessionRev: before.Rev,
		})
		if published {
			t.Fatal("publish with invalid final state reported success")
		}
		requireProtocolCode(t, err, protocol.CodeInvalidArgument)
		after := observerOwnershipSession(t, env.st, env.attach.SessionID)
		if after.State != before.State || after.Rev != before.Rev || after.UpdatedAt != before.UpdatedAt {
			t.Fatalf("invalid final state changed session: before=%+v after=%+v", before, after)
		}
		if got := observerOwnershipMessageCount(t, env.st, env.mission.ID); got != messagesBefore {
			t.Fatalf("invalid final state appended %d messages", got-messagesBefore)
		}
		if got := len(observerOwnershipEvents(t, env.st)); got != eventsBefore {
			t.Fatalf("invalid final state appended %d events", got-eventsBefore)
		}
		if observerOwnershipOperationExists(t, env.st, opID) {
			t.Fatal("invalid final state wrote its operation row")
		}
	})

	t.Run("expected revision mismatch returns false without writes", func(t *testing.T) {
		const (
			nativeRef = "native-wave7f1-stale-rev"
			watermark = "wm-wave7f1-stale-rev"
		)
		env, bound := wave7f1PrepareObservedSession(t, nativeRef, "idle")
		// Another turn/release bumps the revision after the observer listed
		// the binding; the stale expected rev must be rejected atomically.
		if err := env.h.FinishExecution(ctx, protocol.ExecutionFinish{
			SessionID: env.attach.SessionID, State: "running",
		}); err != nil {
			t.Fatalf("FinishExecution bump: %v", err)
		}
		current := observerOwnershipSession(t, env.st, env.attach.SessionID)
		if current.Rev != bound.Rev+1 {
			t.Fatalf("session rev after bump = %d, want %d", current.Rev, bound.Rev+1)
		}
		eventsBefore := len(observerOwnershipEvents(t, env.st))
		messagesBefore := observerOwnershipMessageCount(t, env.st, env.mission.ID)
		opID := observedTurnOpID(env.mission.ID, env.attach.Slot, nativeRef, watermark)
		published, err := env.h.PublishObservedTurnReport(ctx, ObservedTurnReportInput{
			MissionID: env.mission.ID, SessionID: env.attach.SessionID, Slot: env.attach.Slot,
			NativeRef: nativeRef, Watermark: watermark, Summary: "过期 revision 不应发布",
			FinalState: "idle", ExpectedSessionRev: bound.Rev,
		})
		if err != nil || published {
			t.Fatalf("stale revision publish = %v, %v; want false, nil", published, err)
		}
		after := observerOwnershipSession(t, env.st, env.attach.SessionID)
		if after.State != "running" || after.Rev != current.Rev || after.UpdatedAt != current.UpdatedAt {
			t.Fatalf("stale revision publish changed session: before=%+v after=%+v", current, after)
		}
		if got := observerOwnershipMessageCount(t, env.st, env.mission.ID); got != messagesBefore {
			t.Fatalf("stale revision publish appended %d messages", got-messagesBefore)
		}
		if got := len(observerOwnershipEvents(t, env.st)); got != eventsBefore {
			t.Fatalf("stale revision publish appended %d events", got-eventsBefore)
		}
		if observerOwnershipOperationExists(t, env.st, opID) {
			t.Fatal("stale revision publish wrote its operation row")
		}

		// Retrying with the fresh revision publishes and lands the final state.
		published, err = env.h.PublishObservedTurnReport(ctx, ObservedTurnReportInput{
			MissionID: env.mission.ID, SessionID: env.attach.SessionID, Slot: env.attach.Slot,
			NativeRef: nativeRef, Watermark: watermark, Summary: "刷新 revision 后发布",
			FinalState: "idle", ExpectedSessionRev: current.Rev,
		})
		if err != nil || !published {
			t.Fatalf("fresh revision publish = %v, %v; want true, nil", published, err)
		}
		retried := observerOwnershipSession(t, env.st, env.attach.SessionID)
		if retried.State != "idle" || retried.Rev != current.Rev+1 {
			t.Fatalf("session after retried publish = %+v, want idle rev %d", retried, current.Rev+1)
		}
		states := wave7f1SessionUpdatedStates(t, env.st, eventsBefore)
		if len(states) != 1 || states[0] != "idle" {
			t.Fatalf("session.updated states after retried publish = %v, want exactly [idle]", states)
		}
	})
}
