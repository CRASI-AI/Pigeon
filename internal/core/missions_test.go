package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

func storedMission(t *testing.T, e *testEnv, id string) store.Mission {
	t.Helper()
	var out store.Mission
	if err := e.st.Read(context.Background(), func(q *store.Queries) error {
		var err error
		out, err = q.GetMission(context.Background(), id)
		return err
	}); err != nil {
		t.Fatalf("get mission %s: %v", id, err)
	}
	return out
}

func storedSession(t *testing.T, e *testEnv, id string) store.Session {
	t.Helper()
	var out store.Session
	if err := e.st.Read(context.Background(), func(q *store.Queries) error {
		var err error
		out, err = q.GetSession(context.Background(), id)
		return err
	}); err != nil {
		t.Fatalf("get session %s: %v", id, err)
	}
	return out
}

func storedLease(t *testing.T, e *testEnv, key string) store.Lease {
	t.Helper()
	var out store.Lease
	if err := e.st.Read(context.Background(), func(q *store.Queries) error {
		var err error
		out, err = q.GetLease(context.Background(), key)
		return err
	}); err != nil {
		t.Fatalf("get lease %s: %v", key, err)
	}
	return out
}

func storedArtifact(t *testing.T, e *testEnv, id string) store.Artifact {
	t.Helper()
	var out store.Artifact
	if err := e.st.Read(context.Background(), func(q *store.Queries) error {
		var err error
		out, err = q.GetArtifact(context.Background(), id)
		return err
	}); err != nil {
		t.Fatalf("get artifact %s: %v", id, err)
	}
	return out
}

func lifecycleEvents(t *testing.T, e *testEnv) []store.Event {
	t.Helper()
	var out []store.Event
	if err := e.st.Read(context.Background(), func(q *store.Queries) error {
		var err error
		out, err = q.ListEvents(context.Background(), 0, 1000)
		return err
	}); err != nil {
		t.Fatalf("list events: %v", err)
	}
	return out
}

func reportArtifactAt(t *testing.T, e *testEnv, at AttachObserveResult, rel string, data []byte) (string, string) {
	t.Helper()
	path, digest := writeStaged(t, e, rel, data)
	receipt := e.callArgs(at, protocol.ToolReport, e.nextMsg(), at.TurnID, at.ObserveOpID, artifactBody(path, digest, nil))
	if receipt.Status != protocol.StatusOK || receipt.Error != nil {
		t.Fatalf("report artifact %s: status=%s error=%+v result=%s", rel, receipt.Status, receipt.Error, receipt.Result)
	}
	result := decodeResult(t, receipt)
	id, _ := result["artifact_id"].(string)
	if id == "" {
		t.Fatalf("report artifact %s: result=%s", rel, receipt.Result)
	}
	return id, digest
}

func TestArchiveMissionInvalidatesWorkAndKeepsHistoryReadOnly(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	dev, _ := pairTestDevice(t, e, "mac", "macos")

	_, artifactID := e.reportArtifact("archive-readonly.txt", []byte("archived preview body\n"))
	ask := e.call(protocol.ToolAskHuman, map[string]any{
		"kind": "question", "question": "Approve before archive?",
		"options": []string{"yes", "no"}, "wait_ms": 0,
	})
	if ask.Status != protocol.StatusPending {
		t.Fatalf("ask before archive: %+v", ask)
	}
	var pending store.Gate
	for _, g := range e.gates() {
		if g.State == "pending_human" {
			pending = g
		}
	}
	if pending.ID == "" {
		t.Fatal("pending gate was not created")
	}
	if _, err := e.h.AcquireLease(ctx, e.mission.WorkspaceKey, e.attach.SessionID, e.attach.TurnID, time.Minute); err != nil {
		t.Fatalf("AcquireLease: %v", err)
	}
	sessionBefore := storedSession(t, e, e.attach.SessionID)

	archive := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "mission_archive_1", Action: protocol.CommandArchiveMission,
		MissionID: e.mission.ID, ExpectedRev: e.mission.Rev,
	}
	resp, err := e.h.HandleDeviceCommand(ctx, dev.ID, archive)
	if err != nil {
		t.Fatalf("archive_mission: %v", err)
	}
	if resp.Replay || resp.EventSeq == 0 {
		t.Fatalf("archive receipt = %+v", resp)
	}
	var view MissionView
	if err := json.Unmarshal(resp.Result, &view); err != nil {
		t.Fatalf("archive result %s: %v", resp.Result, err)
	}
	if view.State != "archived" || view.Rev != e.mission.Rev+1 {
		t.Fatalf("archive view = %+v", view)
	}
	if m := storedMission(t, e, e.mission.ID); m.State != "archived" || m.Rev != view.Rev {
		t.Fatalf("stored archived mission = %+v", m)
	}

	gate := e.gate(pending.ID)
	if gate.State != "invalidated" || gate.Rev != pending.Rev+1 {
		t.Fatalf("gate after archive = %+v, pending was %+v", gate, pending)
	}
	var gateChangedSeq int64
	if err := e.st.Read(ctx, func(q *store.Queries) error {
		var e error
		gateChangedSeq, e = q.EventSeqForEntityRev(ctx, "gate.changed", gate.ID, gate.Rev)
		return e
	}); err != nil || gateChangedSeq == 0 {
		t.Fatalf("gate.changed event seq = %d err=%v", gateChangedSeq, err)
	}

	sessionAfter := storedSession(t, e, e.attach.SessionID)
	if sessionAfter.Active || sessionAfter.State != "ended" || sessionAfter.Rev != sessionBefore.Rev+1 {
		t.Fatalf("session after archive = %+v, before %+v", sessionAfter, sessionBefore)
	}
	if lease := storedLease(t, e, e.mission.WorkspaceKey); lease.State != "released" {
		t.Fatalf("lease after archive = %+v", lease)
	}

	var archivedEvent *store.Event
	archivedEvents := 0
	for _, ev := range lifecycleEvents(t, e) {
		if ev.Kind == "mission.archived" && ev.EntityRef == e.mission.ID {
			archivedEvents++
			copy := ev
			archivedEvent = &copy
		}
	}
	if archivedEvent == nil || archivedEvents != 1 {
		t.Fatalf("mission.archived events = %d", archivedEvents)
	}
	if archivedEvent.Seq != resp.EventSeq || archivedEvent.EntityRev != view.Rev || archivedEvent.MissionID != e.mission.ID {
		t.Fatalf("mission.archived event = %+v, receipt seq %d", archivedEvent, resp.EventSeq)
	}
	var projection protocol.MissionSnapshot
	if err := json.Unmarshal([]byte(archivedEvent.ProjectionJSON), &projection); err != nil {
		t.Fatalf("mission.archived projection: %v", err)
	}
	if projection.ID != e.mission.ID || projection.State != "archived" || projection.Rev != view.Rev ||
		projection.Title != view.Title || projection.WorkspaceKey != view.WorkspaceKey {
		t.Fatalf("mission.archived projection = %+v", projection)
	}

	// Every in-memory capability token for the mission is revoked.
	if _, te := e.h.tokens.lookup(e.attach.Token, e.h.clockNow()); te == nil {
		t.Fatal("mission capability token survived archive")
	} else if te.Code != protocol.CodeStaleEpoch {
		t.Fatalf("revoked token lookup error = %+v", te)
	}
	tokenCall := e.h.Call(ctx, e.attach.Token, protocol.ToolReport, []byte(`{}`))
	if tokenCall.Error == nil || tokenCall.Error.Code != protocol.CodeStaleEpoch {
		t.Fatalf("capability call after archive = %+v", tokenCall)
	}

	// Read-only history and artifact preview stay available.
	messages, err := e.h.ListMissionMessages(ctx, e.mission.ID, 100)
	if err != nil || len(messages.Messages) == 0 {
		t.Fatalf("history after archive: messages=%d err=%v", len(messages.Messages), err)
	}
	preview, err := e.h.ArtifactPreview(ctx, artifactID, 0)
	if err != nil || !strings.HasPrefix(preview.Preview, "archived preview body") {
		t.Fatalf("artifact preview after archive: %+v err=%v", preview, err)
	}

	// Every new write entry point is denied for an archived mission.
	if _, err := e.h.PostMessage(ctx, PostMessageInput{
		MissionID: e.mission.ID, AuthorID: "archive-test", Text: "must be denied", ExpectedRev: view.Rev,
	}); err == nil {
		t.Fatal("PostMessage succeeded on an archived mission")
	} else {
		requireProtocolCode(t, err, protocol.CodeDenied)
	}
	deniedCommands := []protocol.DeviceCommand{
		{V: protocol.Version, MsgID: "mission_archive_post", Action: protocol.CommandPost,
			MissionID: e.mission.ID, ExpectedRev: view.Rev, Text: "must be denied"},
		{V: protocol.Version, MsgID: "mission_archive_dispatch", Action: protocol.CommandDispatch,
			MissionID: e.mission.ID, ExpectedRev: view.Rev, Slot: "executor", ObjectiveRef: "objective:archive"},
	}
	for _, cmd := range deniedCommands {
		if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, cmd); err == nil {
			t.Fatalf("%s succeeded on an archived mission", cmd.Action)
		} else {
			requireProtocolCode(t, err, protocol.CodeDenied)
		}
	}
	if _, err := e.h.CreateRun(ctx, CreateRunInput{MissionID: e.mission.ID}); err == nil {
		t.Fatal("CreateRun succeeded on an archived mission")
	} else {
		requireProtocolCode(t, err, protocol.CodeDenied)
	}
	if _, err := e.h.AttachObserve(ctx, AttachObserveInput{
		MissionID: e.mission.ID, RunID: e.run.ID, Slot: "executor",
	}); err == nil {
		t.Fatal("AttachObserve succeeded on an archived mission")
	} else {
		requireProtocolCode(t, err, protocol.CodeDenied)
	}

	// The same msg_id replays the original receipt; a fresh msg_id with the
	// current revision returns the existing view without bumping it again.
	replay, err := e.h.HandleDeviceCommand(ctx, dev.ID, archive)
	if err != nil || !replay.Replay || string(replay.Result) != string(resp.Result) ||
		replay.EventSeq != resp.EventSeq {
		t.Fatalf("archive replay = %+v err=%v", replay, err)
	}
	again := archive
	again.MsgID = "mission_archive_2"
	again.ExpectedRev = view.Rev
	noop, err := e.h.HandleDeviceCommand(ctx, dev.ID, again)
	if err != nil {
		t.Fatalf("archive no-op: %v", err)
	}
	var noopView MissionView
	if err := json.Unmarshal(noop.Result, &noopView); err != nil || noopView.Rev != view.Rev ||
		noopView.State != "archived" || noop.EventSeq != resp.EventSeq {
		t.Fatalf("archive no-op view = %s err=%v", noop.Result, err)
	}
	archivedEvents = 0
	for _, ev := range lifecycleEvents(t, e) {
		if ev.Kind == "mission.archived" && ev.EntityRef == e.mission.ID {
			archivedEvents++
		}
	}
	if archivedEvents != 1 {
		t.Fatalf("repeated archive emitted %d mission.archived events", archivedEvents)
	}
}

func TestRenameMissionCommandValidatesAndPublishesEvent(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	dev, _ := pairTestDevice(t, e, "rename-mac", "macos")
	rename := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_rename_1", Action: protocol.CommandRenameMission,
		MissionID: e.mission.ID, ExpectedRev: e.mission.Rev, Title: "  Wave 4b-9 新群名  ",
	}
	resp, err := e.h.HandleDeviceCommand(ctx, dev.ID, rename)
	if err != nil {
		t.Fatalf("rename_mission: %v", err)
	}
	if resp.Status != protocol.StatusOK || resp.Replay || resp.EventSeq == 0 {
		t.Fatalf("rename receipt = %+v", resp)
	}
	var view MissionView
	if err := json.Unmarshal(resp.Result, &view); err != nil {
		t.Fatalf("decode rename result: %v result=%s", err, resp.Result)
	}
	if view.Title != "Wave 4b-9 新群名" || view.Rev != e.mission.Rev+1 {
		t.Fatalf("renamed view = %+v", view)
	}
	if stored := storedMission(t, e, e.mission.ID); stored.Title != view.Title || stored.Rev != view.Rev {
		t.Fatalf("stored renamed mission = %+v", stored)
	}

	var updated *store.Event
	updatedCount := 0
	for _, ev := range lifecycleEvents(t, e) {
		if ev.Kind == "mission.updated" && ev.EntityRef == e.mission.ID {
			updatedCount++
			copy := ev
			updated = &copy
		}
	}
	if updated == nil || updatedCount != 1 {
		t.Fatalf("mission.updated events = %d", updatedCount)
	}
	if updated.Seq != resp.EventSeq || updated.EntityRev != view.Rev || updated.MissionID != e.mission.ID {
		t.Fatalf("mission.updated event = %+v receipt seq=%d", updated, resp.EventSeq)
	}
	var projection protocol.MissionSnapshot
	if err := json.Unmarshal([]byte(updated.ProjectionJSON), &projection); err != nil {
		t.Fatalf("mission.updated projection: %v", err)
	}
	if projection.ID != e.mission.ID || projection.Title != view.Title || projection.Rev != view.Rev {
		t.Fatalf("mission.updated projection = %+v", projection)
	}

	// The same msg_id and request replay the stored receipt without a new event.
	replay, err := e.h.HandleDeviceCommand(ctx, dev.ID, rename)
	if err != nil {
		t.Fatalf("rename replay: %v", err)
	}
	if !replay.Replay || replay.Status != protocol.StatusOK || replay.EventSeq != resp.EventSeq {
		t.Fatalf("rename replay = %+v", replay)
	}
	count := 0
	for _, ev := range lifecycleEvents(t, e) {
		if ev.Kind == "mission.updated" && ev.EntityRef == e.mission.ID {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("replay appended mission.updated: %d", count)
	}

	// Blank titles are rejected without advancing the mission revision.
	blank := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_rename_blank", Action: protocol.CommandRenameMission,
		MissionID: e.mission.ID, ExpectedRev: view.Rev, Title: "   ",
	}
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, blank); err == nil {
		t.Fatal("blank rename was accepted")
	} else {
		requireProtocolCode(t, err, protocol.CodeInvalidArgument)
	}
	if stored := storedMission(t, e, e.mission.ID); stored.Title != view.Title || stored.Rev != view.Rev {
		t.Fatalf("blank rename changed mission = %+v", stored)
	}

	// An old expected_rev is a conflict, not an overwrite.
	stale := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_rename_stale", Action: protocol.CommandRenameMission,
		MissionID: e.mission.ID, ExpectedRev: e.mission.Rev, Title: "过期改名",
	}
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, stale); err == nil {
		t.Fatal("stale rename was accepted")
	} else {
		requireProtocolCode(t, err, protocol.CodeStaleRev)
	}

	// Archived missions return an explicit business rejection.
	archive := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_rename_archive", Action: protocol.CommandArchiveMission,
		MissionID: e.mission.ID, ExpectedRev: view.Rev,
	}
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, archive); err != nil {
		t.Fatalf("archive before rename: %v", err)
	}
	archived := storedMission(t, e, e.mission.ID)
	afterArchive := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_rename_archived", Action: protocol.CommandRenameMission,
		MissionID: e.mission.ID, ExpectedRev: archived.Rev, Title: "归档后改名",
	}
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, afterArchive); err == nil {
		t.Fatal("archived rename was accepted")
	} else {
		requireProtocolCode(t, err, protocol.CodeDenied)
	}
	if got := storedMission(t, e, e.mission.ID); got.Title != archived.Title || got.Rev != archived.Rev {
		t.Fatalf("archived rename changed mission = %+v", got)
	}
}

func TestDeleteMissionCascadeAndExclusiveObjectCleanup(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	dev, _ := pairTestDevice(t, e, "mac", "macos")

	other, err := e.h.CreateMission(ctx, CreateMissionInput{
		Title: "Other mission", WorkspaceKey: "repo:other", TemplateRef: "core/0.1",
	})
	if err != nil {
		t.Fatalf("CreateMission other: %v", err)
	}
	otherRun, err := e.h.CreateRun(ctx, CreateRunInput{MissionID: other.ID})
	if err != nil {
		t.Fatalf("CreateRun other: %v", err)
	}
	otherAttach, err := e.h.AttachObserve(ctx, AttachObserveInput{
		MissionID: other.ID, RunID: otherRun.ID, Slot: "executor", ActorID: "actor-other",
	})
	if err != nil {
		t.Fatalf("AttachObserve other: %v", err)
	}

	shared := []byte("shared immutable object\n")
	_, artOne := e.reportArtifact("delete-exclusive-one.txt", []byte("exclusive one object\n"))
	_, artSharedOne := e.reportArtifact("delete-shared-one.txt", shared)
	artSharedOther, _ := reportArtifactAt(t, e, otherAttach, "delete-shared-other.txt", shared)
	artOther, _ := reportArtifactAt(t, e, otherAttach, "delete-exclusive-other.txt", []byte("exclusive other object\n"))

	aOne := storedArtifact(t, e, artOne)
	aSharedOne := storedArtifact(t, e, artSharedOne)
	aSharedOther := storedArtifact(t, e, artSharedOther)
	aOther := storedArtifact(t, e, artOther)
	if aSharedOne.ObjectKey != aSharedOther.ObjectKey {
		t.Fatalf("shared object keys differ: %q != %q", aSharedOne.ObjectKey, aSharedOther.ObjectKey)
	}
	if aOne.ObjectKey == aSharedOne.ObjectKey || aOther.ObjectKey == aSharedOne.ObjectKey {
		t.Fatal("test artifacts unexpectedly share an object key")
	}

	if _, err := e.h.AppendLedgerEntry(ctx, LedgerInput{
		MissionID: e.mission.ID, Kind: "goal", ItemKey: "goal-delete",
		Body: json.RawMessage(`{"text":"to remove"}`), ActorID: "lifecycle-test",
	}); err != nil {
		t.Fatalf("AppendLedgerEntry: %v", err)
	}
	ask := e.call(protocol.ToolAskHuman, map[string]any{
		"kind": "question", "question": "Delete with a pending gate?",
		"options": []string{"yes", "no"}, "wait_ms": 0,
	})
	if ask.Status != protocol.StatusPending {
		t.Fatalf("ask before delete: %+v", ask)
	}
	if _, err := e.h.AcquireLease(ctx, e.mission.WorkspaceKey, e.attach.SessionID, e.attach.TurnID, time.Minute); err != nil {
		t.Fatalf("AcquireLease: %v", err)
	}

	// A malformed object key must never let cleanup escape ObjectsDir.
	sentinelPath := filepath.Join(e.base, "keep-this-sentinel.txt")
	sentinelContent := []byte("repository or original session sentinel")
	if err := os.WriteFile(sentinelPath, sentinelContent, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.st.Write(ctx, func(q *store.Queries) error {
		return q.InsertArtifact(ctx, store.Artifact{
			ID: "art_" + strings.Repeat("e", 32), MissionID: e.mission.ID,
			Digest: strings.Repeat("f", 64), Bytes: int64(len(sentinelContent)),
			MediaType: "text/plain", ObjectKey: "../keep-this-sentinel.txt",
			SourcePath: "keep-this-sentinel.txt", CreatedAt: e.h.nowMS(),
		})
	}); err != nil {
		t.Fatalf("insert sentinel artifact: %v", err)
	}

	before := storedMission(t, e, e.mission.ID)
	deleteCmd := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "mission_delete_1", Action: protocol.CommandDeleteMission,
		MissionID: e.mission.ID, ExpectedRev: before.Rev,
	}
	resp, err := e.h.HandleDeviceCommand(ctx, dev.ID, deleteCmd)
	if err != nil {
		t.Fatalf("delete_mission: %v", err)
	}
	if resp.Replay || resp.EventSeq == 0 {
		t.Fatalf("delete receipt = %+v", resp)
	}
	var deleted MissionDeletedView
	if err := json.Unmarshal(resp.Result, &deleted); err != nil {
		t.Fatalf("delete result %s: %v", resp.Result, err)
	}
	if !deleted.Deleted || deleted.MissionID != e.mission.ID || deleted.Rev != before.Rev+1 {
		t.Fatalf("delete view = %+v", deleted)
	}

	if _, err := e.h.tokens.lookup(e.attach.Token, e.h.clockNow()); err == nil {
		t.Fatal("mission capability token survived delete")
	}
	if lease := storedLease(t, e, e.mission.WorkspaceKey); lease.State != "released" {
		t.Fatalf("lease after delete = %+v", lease)
	}

	// Child-to-parent cascade removed every mission-owned row.
	if _, err := e.h.ListMissionMessages(ctx, e.mission.ID, 100); err == nil {
		t.Fatal("history is still available after delete")
	} else {
		requireProtocolCode(t, err, protocol.CodeNotFound)
	}
	if _, err := e.h.ArtifactPreview(ctx, artOne, 0); err == nil {
		t.Fatal("artifact preview is still available after delete")
	} else {
		requireProtocolCode(t, err, protocol.CodeNotFound)
	}
	var (
		gatesAfter     []store.Gate
		messagesAfter  []store.Message
		artifactsAfter []store.Artifact
		sessionsAfter  []store.Session
		runsAfter      []store.Run
		ledgerAfter    []store.LedgerEntry
	)
	if err := e.st.Read(ctx, func(q *store.Queries) error {
		var err error
		if gatesAfter, err = q.ListGatesByMission(ctx, e.mission.ID); err != nil {
			return err
		}
		if messagesAfter, err = q.ListMessagesByMission(ctx, e.mission.ID); err != nil {
			return err
		}
		if artifactsAfter, err = q.ListArtifactsByMission(ctx, e.mission.ID); err != nil {
			return err
		}
		if sessionsAfter, err = q.ListSessionsByMission(ctx, e.mission.ID); err != nil {
			return err
		}
		if runsAfter, err = q.ListRunsByMission(ctx, e.mission.ID); err != nil {
			return err
		}
		ledgerAfter, err = q.ListLedgerEntries(ctx, e.mission.ID)
		return err
	}); err != nil {
		t.Fatalf("read deleted mission rows: %v", err)
	}
	if len(gatesAfter) != 0 || len(messagesAfter) != 0 || len(artifactsAfter) != 0 ||
		len(sessionsAfter) != 0 || len(runsAfter) != 0 || len(ledgerAfter) != 0 {
		t.Fatalf("cascade left rows: gates=%d messages=%d artifacts=%d sessions=%d runs=%d ledger=%d",
			len(gatesAfter), len(messagesAfter), len(artifactsAfter), len(sessionsAfter), len(runsAfter), len(ledgerAfter))
	}
	var getMissionErr error
	if err := e.st.Read(ctx, func(q *store.Queries) error {
		_, getMissionErr = q.GetMission(ctx, e.mission.ID)
		return nil
	}); err != nil || !errors.Is(getMissionErr, store.ErrNotFound) {
		t.Fatalf("mission row after delete err=%v readErr=%v", getMissionErr, err)
	}

	var deletedEvent *store.Event
	for _, ev := range lifecycleEvents(t, e) {
		if ev.Kind == "mission.deleted" && ev.EntityRef == e.mission.ID {
			copy := ev
			deletedEvent = &copy
		}
	}
	if deletedEvent == nil || deletedEvent.Seq != resp.EventSeq || deletedEvent.EntityRev != deleted.Rev ||
		deletedEvent.MissionID != e.mission.ID {
		t.Fatalf("mission.deleted event = %+v receipt=%+v", deletedEvent, resp)
	}
	var projection map[string]any
	if err := json.Unmarshal([]byte(deletedEvent.ProjectionJSON), &projection); err != nil {
		t.Fatalf("mission.deleted projection: %v", err)
	}
	if projection["mission_id"] != e.mission.ID || projection["deleted"] != true {
		t.Fatalf("mission.deleted projection = %v", projection)
	}
	if rev, ok := projection["rev"].(float64); !ok || int64(rev) != deleted.Rev {
		t.Fatalf("mission.deleted projection rev = %v", projection["rev"])
	}

	// Only the exclusive object file is removed. Shared and other mission
	// objects remain, as does the pre-existing out-of-store sentinel.
	if _, err := os.Stat(filepath.Join(e.objects, aOne.ObjectKey)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("exclusive object still exists: err=%v", err)
	}
	for _, key := range []string{aSharedOne.ObjectKey, aOther.ObjectKey} {
		if _, err := os.Stat(filepath.Join(e.objects, key)); err != nil {
			t.Fatalf("retained object %s: %v", key, err)
		}
	}
	if data, err := os.ReadFile(sentinelPath); err != nil || string(data) != string(sentinelContent) {
		t.Fatalf("out-of-store sentinel changed: err=%v data=%q", err, data)
	}
	preview, err := e.h.ArtifactPreview(ctx, artSharedOther, 0)
	if err != nil || !strings.HasPrefix(preview.Preview, "shared immutable object") {
		t.Fatalf("other mission's shared artifact preview: %+v err=%v", preview, err)
	}
	if otherBefore := storedMission(t, e, other.ID); otherBefore.State != "active" {
		t.Fatalf("other mission changed: %+v", otherBefore)
	}
	if sessions, err := e.h.ListMissionMessages(ctx, other.ID, 100); err != nil || len(sessions.Messages) == 0 {
		t.Fatalf("other mission history: %+v err=%v", sessions.Messages, err)
	}

	// Replaying the same msg_id succeeds from the retained operation receipt;
	// a fresh id for the now-deleted mission is NOT_FOUND.
	replay, err := e.h.HandleDeviceCommand(ctx, dev.ID, deleteCmd)
	if err != nil || !replay.Replay || string(replay.Result) != string(resp.Result) {
		t.Fatalf("delete replay = %+v err=%v", replay, err)
	}
	fresh := deleteCmd
	fresh.MsgID = "mission_delete_2"
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, fresh); err == nil {
		t.Fatal("deleting an already deleted mission unexpectedly succeeded")
	} else {
		requireProtocolCode(t, err, protocol.CodeNotFound)
	}
}

func TestMissionLifecycleCommandsValidateRevisionStoppedAndMissing(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	dev, _ := pairTestDevice(t, e, "mac", "macos")

	for _, action := range []string{protocol.CommandArchiveMission, protocol.CommandDeleteMission} {
		stale := protocol.DeviceCommand{
			V: protocol.Version, MsgID: "mission_lifecycle_stale_" + action,
			Action: action, MissionID: e.mission.ID, ExpectedRev: e.mission.Rev + 1,
		}
		if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, stale); err == nil {
			t.Fatalf("%s accepted a stale revision", action)
		} else {
			requireProtocolCode(t, err, protocol.CodeStaleRev)
		}
		missing := protocol.DeviceCommand{
			V: protocol.Version, MsgID: "mission_lifecycle_missing_" + action,
			Action: action, MissionID: "mis_does_not_exist", ExpectedRev: 1,
		}
		if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, missing); err == nil {
			t.Fatalf("%s accepted a missing mission", action)
		} else {
			requireProtocolCode(t, err, protocol.CodeNotFound)
		}
	}
	if m := storedMission(t, e, e.mission.ID); m.State != "active" || m.Rev != e.mission.Rev {
		t.Fatalf("failed lifecycle commands changed mission: %+v", m)
	}

	if _, err := e.h.Stop(ctx, "mission lifecycle validation"); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	for _, action := range []string{protocol.CommandArchiveMission, protocol.CommandDeleteMission} {
		cmd := protocol.DeviceCommand{
			V: protocol.Version, MsgID: "mission_lifecycle_stopped_" + action,
			Action: action, MissionID: e.mission.ID, ExpectedRev: e.mission.Rev,
		}
		if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, cmd); err == nil {
			t.Fatalf("%s accepted a stopped hub", action)
		} else {
			requireProtocolCode(t, err, protocol.CodeStopped)
		}
	}
}
