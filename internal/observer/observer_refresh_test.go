package observer

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestObserverRefreshBindingNowNilSafeAndNoMatch(t *testing.T) {
	var nilObserver *Observer
	if err := nilObserver.RefreshBindingNow(context.Background(), "mis_test", "executor"); err != nil {
		t.Fatalf("nil observer RefreshBindingNow = %v, want nil", err)
	}
	nilHub := New(nil, nil, Options{})
	if err := nilHub.RefreshBindingNow(nil, "mis_test", "executor"); err != nil {
		t.Fatalf("nil-hub RefreshBindingNow = %v, want nil", err)
	}

	env := newObserverTestEnv(t, "mcode", "native-refresh-nomatch")
	obs := New(env.h, nil, Options{Paths: emptyPaths(t.TempDir())})
	for _, tc := range []struct {
		name      string
		missionID string
		slot      string
	}{
		{name: "empty mission", missionID: "", slot: testSlot},
		{name: "whitespace mission", missionID: "   ", slot: testSlot},
		{name: "empty slot", missionID: env.missionID, slot: ""},
		{name: "whitespace slot", missionID: env.missionID, slot: "   "},
		{name: "no matching binding", missionID: "mis_missing", slot: testSlot},
		{name: "wrong slot", missionID: env.missionID, slot: "reviewer"},
	} {
		if err := obs.RefreshBindingNow(nil, tc.missionID, tc.slot); err != nil {
			t.Fatalf("%s: RefreshBindingNow = %v, want nil", tc.name, err)
		}
	}
	if got := env.session().State; got != "idle" {
		t.Fatalf("no-match refresh changed session state to %q", got)
	}
}

func TestObserverRefreshBindingNowUsesOrdinaryPollDecision(t *testing.T) {
	ctx := context.Background()
	nativeRef := "mcode-refresh-poll"
	fixture := newMCodeFixture(t, nativeRef)
	env := newObserverTestEnv(t, "mcode", nativeRef)
	obs := New(env.h, nil, Options{PollInterval: 20 * time.Millisecond, Paths: fixture.paths})
	key := bindingKey{missionID: env.missionID, slot: testSlot, nativeRef: nativeRef}

	// First sighting through the refresh path establishes the baseline only:
	// the historical finalized reply must not be backfilled and no push is sent.
	if err := obs.RefreshBindingNow(nil, "  "+env.missionID+"  ", "  "+testSlot+"  "); err != nil {
		t.Fatalf("RefreshBindingNow first sighting: %v", err)
	}
	if got := len(env.reportMessages()); got != 0 {
		t.Fatalf("refresh first sighting backfilled %d historical reports", got)
	}
	if got := wave7f1BaselineString(obs, key); got != "mcode:msg_old" {
		t.Fatalf("baseline after refresh first sighting = %q, want mcode:msg_old", got)
	}
	env.requireNoPush()

	fixture.setRunning()
	if err := obs.RefreshBindingNow(ctx, env.missionID, testSlot); err != nil {
		t.Fatalf("RefreshBindingNow running: %v", err)
	}
	if got := env.session().State; got != "running" {
		t.Fatalf("session state after running refresh = %q, want running", got)
	}
	if got := len(env.reportMessages()); got != 0 {
		t.Fatalf("running refresh published %d reports", got)
	}

	fixture.setDone(newReplyText)
	if err := obs.RefreshBindingNow(ctx, env.missionID, testSlot); err != nil {
		t.Fatalf("RefreshBindingNow finalized reply: %v", err)
	}
	reports := env.reportMessages()
	if len(reports) != 1 {
		t.Fatalf("refresh finalized reply reports = %d, want 1", len(reports))
	}
	outcome, _ := decodeReportBody(t, reports[0].BodyJSON)
	if !strings.Contains(outcome, newReplyText) || strings.Contains(outcome, oldReplyText) {
		t.Fatalf("refresh published outcome = %q, want only %q", outcome, newReplyText)
	}
	if got := env.session().State; got != "idle" {
		t.Fatalf("session state after finalized refresh = %q, want idle", got)
	}
	if got := wave7f1BaselineString(obs, key); got != "mcode:msg_new" {
		t.Fatalf("baseline after finalized refresh = %q, want mcode:msg_new", got)
	}
	// The poll source publishes a normal live push, unlike SyncMissionNow's
	// silent first-sync exception.
	push := env.waitPush()
	if push.Kind != "report.done" || push.MissionID != env.missionID {
		t.Fatalf("refresh push = %+v, want report.done", push)
	}

	if err := obs.RefreshBindingNow(ctx, env.missionID, testSlot); err != nil {
		t.Fatalf("RefreshBindingNow repeat: %v", err)
	}
	if got := len(env.reportMessages()); got != 1 {
		t.Fatalf("repeated refresh produced %d reports, want 1", got)
	}
	env.requireNoPush()
}
