package core

import (
	"context"
	"encoding/json"
	"testing"

	"pigeon/internal/protocol"
)

// wave7A2EventsAfter drains every event after the cursor through the public
// replay API, the same path a device uses to catch up without a snapshot.
func wave7A2EventsAfter(t *testing.T, e *testEnv, after int64) []protocol.EventView {
	t.Helper()
	ctx := context.Background()
	var out []protocol.EventView
	cursor := after
	for page := 0; page < 20; page++ {
		batch, err := e.h.EventsAfter(ctx, cursor, 200)
		if err != nil {
			t.Fatalf("EventsAfter(%d): %v", cursor, err)
		}
		out = append(out, batch.Events...)
		if len(batch.Events) == 0 || !batch.HasMore {
			return out
		}
		cursor = batch.Events[len(batch.Events)-1].Seq
	}
	t.Fatalf("EventsAfter pagination did not terminate")
	return nil
}

func wave7A2LastSeq(events []protocol.EventView) int64 {
	var seq int64
	for _, ev := range events {
		if ev.Seq > seq {
			seq = ev.Seq
		}
	}
	return seq
}

func wave7A2EventOfKind(t *testing.T, events []protocol.EventView, kind string) protocol.EventView {
	t.Helper()
	var found []protocol.EventView
	for _, ev := range events {
		if ev.Kind == kind {
			found = append(found, ev)
		}
	}
	if len(found) == 0 {
		t.Fatalf("no %s event in %d replay events", kind, len(events))
	}
	return found[len(found)-1]
}

func wave7A2MissionSnapshot(t *testing.T, e *testEnv) protocol.MissionSnapshot {
	t.Helper()
	snap, err := e.h.Snapshot(context.Background())
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	for _, m := range snap.Missions {
		if m.ID == e.mission.ID {
			return m
		}
	}
	t.Fatalf("mission %s missing from snapshot", e.mission.ID)
	return protocol.MissionSnapshot{}
}

func wave7A2Projection(t *testing.T, ev protocol.EventView) map[string]json.RawMessage {
	t.Helper()
	var proj map[string]json.RawMessage
	if err := json.Unmarshal(ev.Projection, &proj); err != nil {
		t.Fatalf("event %s seq=%d projection is not an object: %v (%s)", ev.Kind, ev.Seq, err, ev.Projection)
	}
	return proj
}

// wave7A2MissionRev asserts the projection carries a top-level integer
// mission_rev and returns it.
func wave7A2MissionRev(t *testing.T, ev protocol.EventView) int64 {
	t.Helper()
	proj := wave7A2Projection(t, ev)
	raw, ok := proj["mission_rev"]
	if !ok {
		t.Fatalf("event %s seq=%d projection missing top-level mission_rev: %s", ev.Kind, ev.Seq, ev.Projection)
	}
	var rev int64
	if err := json.Unmarshal(raw, &rev); err != nil {
		t.Fatalf("event %s seq=%d mission_rev is not an integer: %s", ev.Kind, ev.Seq, raw)
	}
	return rev
}

func TestWave7A2MissionRevProjectionAcrossProducers(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	dev, _ := pairTestDevice(t, e, "wave7a2-device-a", "macos")

	snap, err := e.h.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	rev := wave7A2MissionSnapshot(t, e).Rev
	cursor := snap.HighWater
	progress := []int64{rev}
	recordRev := func(kind string, want int64) {
		t.Helper()
		got := wave7A2MissionSnapshot(t, e).Rev
		if got != want {
			t.Fatalf("mission rev after %s = %d, want %d", kind, got, want)
		}
		if len(progress) > 0 && want <= progress[len(progress)-1] {
			t.Fatalf("mission rev after %s did not advance: %d <= %d", kind, want, progress[len(progress)-1])
		}
		progress = append(progress, want)
	}

	// --- A posts a human note: message.appended -------------------------
	postResp, err := e.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "wave7a2_a_post", Action: protocol.CommandPost,
		ExpectedRev: rev, MissionID: e.mission.ID, Text: "device A note",
	})
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	var posted PostMessageResult
	if err := json.Unmarshal(postResp.Result, &posted); err != nil {
		t.Fatalf("decode post result: %v", err)
	}
	rev++
	if posted.Rev != rev {
		t.Fatalf("post receipt rev = %d, want %d", posted.Rev, rev)
	}
	recordRev("message.appended", rev)

	events := wave7A2EventsAfter(t, e, cursor)
	cursor = wave7A2LastSeq(events)
	msgEvt := wave7A2EventOfKind(t, events, "message.appended")
	if got := wave7A2MissionRev(t, msgEvt); got != rev {
		t.Fatalf("message.appended mission_rev = %d, want %d (projection %s)", got, rev, msgEvt.Projection)
	}
	var msgProj struct {
		Message    protocol.MessageView `json:"message"`
		MissionRev int64                `json:"mission_rev"`
	}
	if err := json.Unmarshal(msgEvt.Projection, &msgProj); err != nil {
		t.Fatalf("decode message.appended projection: %v", err)
	}
	if msgProj.Message.ID != posted.Message.ID || msgProj.Message.MissionID != e.mission.ID ||
		msgProj.Message.AuthorID != "device:"+dev.ID || msgProj.Message.Kind != "chat.human" ||
		msgProj.Message.OpID == "" || msgProj.Message.CreatedAt == "" {
		t.Fatalf("message.appended still must carry the full message, got %+v", msgProj.Message)
	}
	var msgBody struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(msgProj.Message.Body, &msgBody); err != nil || msgBody.Text != "device A note" {
		t.Fatalf("message body = %s err=%v", msgProj.Message.Body, err)
	}

	// --- A binds a role session: session.attached -----------------------
	bindResp, err := e.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "wave7a2_a_bind", Action: protocol.CommandBindSession,
		ExpectedRev: rev, MissionID: e.mission.ID, Slot: "reviewer",
		NativeRef: "session-reviewer-wave7a2",
	})
	if err != nil {
		t.Fatalf("bind_session: %v", err)
	}
	var mounted protocol.SessionSnapshot
	if err := json.Unmarshal(bindResp.Result, &mounted); err != nil {
		t.Fatalf("decode bind receipt: %v", err)
	}
	if mounted.ID == "" || mounted.MissionID != e.mission.ID || mounted.Slot != "reviewer" ||
		mounted.NativeRef != "session-reviewer-wave7a2" || !mounted.Active {
		t.Fatalf("bind receipt = %+v", mounted)
	}
	rev++
	recordRev("session.attached", rev)

	events = wave7A2EventsAfter(t, e, cursor)
	cursor = wave7A2LastSeq(events)
	attachEvt := wave7A2EventOfKind(t, events, "session.attached")
	if attachEvt.EntityRef != mounted.ID {
		t.Fatalf("session.attached entity_ref = %s, want %s", attachEvt.EntityRef, mounted.ID)
	}
	if got := wave7A2MissionRev(t, attachEvt); got != rev {
		t.Fatalf("session.attached mission_rev = %d, want %d (projection %s)", got, rev, attachEvt.Projection)
	}
	attachProj := wave7A2Projection(t, attachEvt)
	// Every field of the pre-existing session projection must remain at the
	// same top-level key.
	for _, key := range []string{
		"id", "mission_id", "slot", "generation", "active", "actor_id",
		"state", "rev", "updated_at",
	} {
		if _, ok := attachProj[key]; !ok {
			t.Fatalf("session.attached projection lost %q: %s", key, attachEvt.Projection)
		}
	}
	var attachSessionRev int64
	if err := json.Unmarshal(attachProj["rev"], &attachSessionRev); err != nil {
		t.Fatalf("decode session.attached rev: %v", err)
	}
	if attachSessionRev != mounted.Rev {
		t.Fatalf("session.attached rev = %d, want session rev %d", attachSessionRev, mounted.Rev)
	}
	var projectedSession protocol.SessionSnapshot
	if err := json.Unmarshal(attachEvt.Projection, &projectedSession); err != nil {
		t.Fatalf("decode session.attached projection as SessionSnapshot: %v", err)
	}
	if projectedSession != mounted {
		t.Fatalf("session.attached projection = %+v, want receipt session %+v", projectedSession, mounted)
	}
	var bindReceiptKeys map[string]json.RawMessage
	if err := json.Unmarshal(bindResp.Result, &bindReceiptKeys); err != nil {
		t.Fatalf("decode bind receipt keys: %v", err)
	}
	if _, ok := bindReceiptKeys["mission_rev"]; ok {
		t.Fatalf("bind command receipt shape changed: %s", bindResp.Result)
	}

	// --- A unbinds the role session: session.detached -------------------
	unbindResp, err := e.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "wave7a2_a_unbind", Action: protocol.CommandUnbindSession,
		ExpectedRev: rev, MissionID: e.mission.ID, Slot: "reviewer",
	})
	if err != nil {
		t.Fatalf("unbind_session: %v", err)
	}
	rev++
	recordRev("session.detached", rev)

	events = wave7A2EventsAfter(t, e, cursor)
	cursor = wave7A2LastSeq(events)
	detachEvt := wave7A2EventOfKind(t, events, "session.detached")
	if detachEvt.EntityRef != e.mission.ID || detachEvt.EntityRev != rev {
		t.Fatalf("session.detached envelope = %+v, want entity_ref=%s entity_rev=%d", detachEvt, e.mission.ID, rev)
	}
	if got := wave7A2MissionRev(t, detachEvt); got != rev {
		t.Fatalf("session.detached mission_rev = %d, want %d (projection %s)", got, rev, detachEvt.Projection)
	}
	var detached struct {
		MissionID string `json:"mission_id"`
		Slot      string `json:"slot"`
		Detached  bool   `json:"detached"`
		Rev       int64  `json:"rev"`
	}
	if err := json.Unmarshal(detachEvt.Projection, &detached); err != nil {
		t.Fatalf("decode session.detached projection: %v", err)
	}
	if detached.MissionID != e.mission.ID || detached.Slot != "reviewer" || !detached.Detached {
		t.Fatalf("session.detached legacy fields = %+v", detached)
	}
	if detached.Rev != rev {
		t.Fatalf("session.detached legacy rev = %d, want mission rev %d", detached.Rev, rev)
	}
	if string(unbindResp.Result) == "" {
		t.Fatal("unbind receipt must not be empty")
	}
	var receipt struct {
		MissionID string `json:"mission_id"`
		Slot      string `json:"slot"`
		Detached  bool   `json:"detached"`
		Rev       int64  `json:"rev"`
	}
	if err := json.Unmarshal(unbindResp.Result, &receipt); err != nil {
		t.Fatalf("decode unbind receipt: %v", err)
	}
	if receipt.MissionID != e.mission.ID || receipt.Slot != "reviewer" || !receipt.Detached || receipt.Rev != rev {
		t.Fatalf("unbind receipt = %+v, want legacy fields at rev %d", receipt, rev)
	}
	var receiptKeys map[string]json.RawMessage
	if err := json.Unmarshal(unbindResp.Result, &receiptKeys); err != nil {
		t.Fatalf("decode unbind receipt keys: %v", err)
	}
	if _, ok := receiptKeys["mission_rev"]; ok || len(receiptKeys) != 4 {
		t.Fatalf("unbind command receipt shape changed: %s", unbindResp.Result)
	}

	// --- A appends a ledger entry: ledger.appended ----------------------
	ledgerView, err := e.h.AppendLedgerEntry(ctx, LedgerInput{
		MissionID: e.mission.ID, Kind: "decision", ItemKey: "wave7a2:decision",
		Body: json.RawMessage(`{"text":"ship it"}`),
	})
	if err != nil {
		t.Fatalf("AppendLedgerEntry: %v", err)
	}
	rev++
	if ledgerView.N != 1 {
		t.Fatalf("ledger entry n = %d, want 1", ledgerView.N)
	}
	recordRev("ledger.appended", rev)

	events = wave7A2EventsAfter(t, e, cursor)
	cursor = wave7A2LastSeq(events)
	ledgerEvt := wave7A2EventOfKind(t, events, "ledger.appended")
	if got := wave7A2MissionRev(t, ledgerEvt); got != rev {
		t.Fatalf("ledger.appended mission_rev = %d, want %d (projection %s)", got, rev, ledgerEvt.Projection)
	}
	var ledgerProj struct {
		N           int64  `json:"n"`
		Kind        string `json:"kind"`
		ItemKey     string `json:"item_key"`
		SupersedesN *int64 `json:"supersedes_n"`
		MissionRev  int64  `json:"mission_rev"`
	}
	if err := json.Unmarshal(ledgerEvt.Projection, &ledgerProj); err != nil {
		t.Fatalf("decode ledger.appended projection: %v", err)
	}
	if ledgerProj.N != ledgerView.N || ledgerProj.Kind != "decision" ||
		ledgerProj.ItemKey != "wave7a2:decision" || ledgerProj.SupersedesN == nil ||
		*ledgerProj.SupersedesN != 0 {
		t.Fatalf("ledger.appended legacy fields = %+v (raw %s)", ledgerProj, ledgerEvt.Projection)
	}
	ledgerMission := wave7A2MissionSnapshot(t, e)
	if ledgerMission.Rev != rev || ledgerMission.LedgerRev != 1 {
		t.Fatalf("mission after ledger = %+v, want rev=%d ledger_rev=1", ledgerMission, rev)
	}
	_ = cursor
}

func TestWave7A2DeviceBUsesEventDerivedMissionRevForNextCommand(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	devA, _ := pairTestDevice(t, e, "wave7a2-device-a", "macos")
	devB, _ := pairTestDevice(t, e, "wave7a2-device-b", "macos")

	snap, err := e.h.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	initialRev := wave7A2MissionSnapshot(t, e).Rev
	cursor := snap.HighWater

	// A posts; B receives the broadcast and learns mission_rev from the event
	// projection alone (no snapshot refetch).
	if _, err := e.h.HandleDeviceCommand(ctx, devA.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "wave7a2_dual_a_post", Action: protocol.CommandPost,
		ExpectedRev: initialRev, MissionID: e.mission.ID, Text: "hello from A",
	}); err != nil {
		t.Fatalf("A post: %v", err)
	}
	events := wave7A2EventsAfter(t, e, cursor)
	cursor = wave7A2LastSeq(events)
	eventRev := wave7A2MissionRev(t, wave7A2EventOfKind(t, events, "message.appended"))
	if eventRev != initialRev+1 {
		t.Fatalf("message.appended mission_rev = %d, want %d", eventRev, initialRev+1)
	}

	// Control: a sender still using the pre-broadcast revision hits STALE_REV.
	_, err = e.h.HandleDeviceCommand(ctx, devB.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "wave7a2_dual_b_stale_post", Action: protocol.CommandPost,
		ExpectedRev: initialRev, MissionID: e.mission.ID, Text: "stale",
	})
	requireProtocolCode(t, err, protocol.CodeStaleRev)

	// B immediately binds a session with the event-derived revision.
	if _, err := e.h.HandleDeviceCommand(ctx, devB.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "wave7a2_dual_b_bind", Action: protocol.CommandBindSession,
		ExpectedRev: eventRev, MissionID: e.mission.ID, Slot: "reviewer",
		NativeRef: "session-reviewer-b-1",
	}); err != nil {
		t.Fatalf("B bind with event-derived rev %d: %v", eventRev, err)
	}
	currentRev := wave7A2MissionSnapshot(t, e).Rev
	if currentRev != eventRev+1 {
		t.Fatalf("mission rev after B bind = %d, want %d", currentRev, eventRev+1)
	}
	events = wave7A2EventsAfter(t, e, cursor)
	cursor = wave7A2LastSeq(events)
	eventRev = wave7A2MissionRev(t, wave7A2EventOfKind(t, events, "session.attached"))
	if eventRev != currentRev {
		t.Fatalf("session.attached mission_rev = %d, want %d", eventRev, currentRev)
	}

	// A appends a ledger entry. There is no expected_rev on this path, but the
	// broadcast still advances the revision B can use.
	if _, err := e.h.AppendLedgerEntry(ctx, LedgerInput{
		MissionID: e.mission.ID, Kind: "fact", ItemKey: "wave7a2:fact",
		Body: json.RawMessage(`{"ok":true}`),
	}); err != nil {
		t.Fatalf("A ledger append: %v", err)
	}
	currentRev++
	if got := wave7A2MissionSnapshot(t, e).Rev; got != currentRev {
		t.Fatalf("mission rev after ledger = %d, want %d", got, currentRev)
	}
	events = wave7A2EventsAfter(t, e, cursor)
	cursor = wave7A2LastSeq(events)
	eventRev = wave7A2MissionRev(t, wave7A2EventOfKind(t, events, "ledger.appended"))
	if eventRev != currentRev {
		t.Fatalf("ledger.appended mission_rev = %d, want %d", eventRev, currentRev)
	}

	// B unbinds using the revision learned from the ledger broadcast.
	if _, err := e.h.HandleDeviceCommand(ctx, devB.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "wave7a2_dual_b_unbind", Action: protocol.CommandUnbindSession,
		ExpectedRev: eventRev, MissionID: e.mission.ID, Slot: "reviewer",
	}); err != nil {
		t.Fatalf("B unbind with event-derived rev %d: %v", eventRev, err)
	}
	currentRev++
	if got := wave7A2MissionSnapshot(t, e).Rev; got != currentRev {
		t.Fatalf("mission rev after B unbind = %d, want %d", got, currentRev)
	}
	events = wave7A2EventsAfter(t, e, cursor)
	cursor = wave7A2LastSeq(events)
	detachEvt := wave7A2EventOfKind(t, events, "session.detached")
	eventRev = wave7A2MissionRev(t, detachEvt)
	if eventRev != currentRev {
		t.Fatalf("session.detached mission_rev = %d, want %d", eventRev, currentRev)
	}
	var detachedRev struct {
		Rev int64 `json:"rev"`
	}
	if err := json.Unmarshal(detachEvt.Projection, &detachedRev); err != nil || detachedRev.Rev != eventRev {
		t.Fatalf("session.detached legacy rev = %d (err=%v), want mission_rev %d", detachedRev.Rev, err, eventRev)
	}

	// B posts using the event-derived revision learned from session.detached.
	postResp, err := e.h.HandleDeviceCommand(ctx, devB.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "wave7a2_dual_b_post", Action: protocol.CommandPost,
		ExpectedRev: eventRev, MissionID: e.mission.ID, Text: "reply from B",
	})
	if err != nil {
		t.Fatalf("B post with event-derived rev %d: %v", eventRev, err)
	}
	var posted PostMessageResult
	if err := json.Unmarshal(postResp.Result, &posted); err != nil {
		t.Fatalf("decode B post result: %v", err)
	}
	if posted.Rev != eventRev+1 {
		t.Fatalf("B post receipt rev = %d, want %d", posted.Rev, eventRev+1)
	}
	if got := wave7A2MissionSnapshot(t, e).Rev; got != posted.Rev {
		t.Fatalf("mission rev after B post = %d, want %d", got, posted.Rev)
	}

	// Control: A still holding the first post's revision is now stale too.
	_, err = e.h.HandleDeviceCommand(ctx, devA.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "wave7a2_dual_a_stale_post", Action: protocol.CommandPost,
		ExpectedRev: initialRev + 1, MissionID: e.mission.ID, Text: "late",
	})
	requireProtocolCode(t, err, protocol.CodeStaleRev)

	_ = cursor
}
