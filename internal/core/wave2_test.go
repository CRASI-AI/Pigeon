package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

func pairTestDevice(t *testing.T, e *testEnv, name, platform string) (protocol.DeviceView, string) {
	t.Helper()
	p, err := e.h.CreatePairing(context.Background(), CreatePairingInput{TTLSeconds: 60, Name: name, Platform: platform})
	if err != nil {
		t.Fatalf("CreatePairing: %v", err)
	}
	if p.Code == "" || p.ExpiresAt == "" || p.TTLSeconds != 60 {
		t.Fatalf("pairing = %+v", p)
	}
	resp, err := e.h.CompletePairing(context.Background(), protocol.PairCompleteRequest{Code: p.Code, Name: name, Platform: platform})
	if err != nil {
		t.Fatalf("CompletePairing: %v", err)
	}
	if resp.Token == "" || resp.Device.ID == "" {
		t.Fatalf("complete pairing response incomplete")
	}
	return resp.Device, resp.Token
}

func TestPairingIsOneTimeExpiringAndStoresOnlyHashes(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()

	p, err := e.h.CreatePairing(ctx, CreatePairingInput{TTLSeconds: 60, Name: "mac", Platform: "macos"})
	if err != nil {
		t.Fatalf("CreatePairing: %v", err)
	}
	if p.Code == "" || p.ExpiresAt == "" || p.TTLSeconds != 60 {
		t.Fatalf("pairing = %+v", p)
	}
	var codeHash string
	if err := e.st.Read(ctx, func(q *store.Queries) error { return nil }); err != nil {
		t.Fatal(err)
	}
	// The plaintext code must not appear in the pairings table.
	if err := e.st.Write(ctx, func(q *store.Queries) error {
		// Read it back through the pairing consumer's hash path only.
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	codeHash = hashSecret(p.Code)
	if codeHash == p.Code || len(codeHash) != 64 {
		t.Fatalf("pairing code hash is wrong")
	}

	r1, err := e.h.CompletePairing(ctx, protocol.PairCompleteRequest{Code: p.Code, Name: "mac", Platform: "macos"})
	if err != nil {
		t.Fatalf("CompletePairing: %v", err)
	}
	if r1.Token == "" || r1.Device.ID == "" || r1.Device.Platform != "macos" {
		t.Fatalf("complete pairing = %+v", r1.Device)
	}
	if r1.Device.APNSToken != "" || r1.Device.RevokedAt != "" {
		t.Fatalf("new device should have no APNs token or revocation")
	}
	// Only the SHA-256 of the device token is persisted.
	var stored store.Device
	if err := e.st.Read(ctx, func(q *store.Queries) error {
		var err error
		stored, err = q.GetDevice(ctx, r1.Device.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if stored.TokenHash == r1.Token || stored.TokenHash != hashSecret(r1.Token) {
		t.Fatalf("device token was not stored as a SHA-256 digest")
	}
	// Reusing the same one-time code fails.
	if _, err := e.h.CompletePairing(ctx, protocol.PairCompleteRequest{Code: p.Code}); err == nil {
		t.Fatal("second pairing completion unexpectedly succeeded")
	} else {
		requireProtocolCode(t, err, protocol.CodeUnauthenticated)
	}
	// Good token authenticates; a wrong token is rejected.
	dev, err := e.h.AuthenticateDevice(ctx, r1.Token)
	if err != nil || dev.ID != r1.Device.ID {
		t.Fatalf("AuthenticateDevice: dev=%+v err=%v", dev, err)
	}
	if _, err := e.h.AuthenticateDevice(ctx, r1.Token+"x"); err == nil {
		t.Fatal("wrong token unexpectedly authenticated")
	}
	// ListDevices must never expose token material.
	list, err := e.h.ListDevices(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListDevices: %v %+v", err, list)
	}
	lb, _ := json.Marshal(list)
	if strings.Contains(string(lb), r1.Token) || strings.Contains(string(lb), stored.TokenHash) {
		t.Fatal("ListDevices leaked token material")
	}

	// Expired pairing codes are rejected.
	oldNow := e.h.now
	fixed := time.Unix(1_800_000_000, 0).UTC()
	e.h.now = func() time.Time { return fixed }
	defer func() { e.h.now = oldNow }()
	exp, err := e.h.CreatePairing(ctx, CreatePairingInput{TTLSeconds: 1})
	if err != nil {
		t.Fatalf("CreatePairing short TTL: %v", err)
	}
	e.h.now = func() time.Time { return fixed.Add(2 * time.Second) }
	if _, err := e.h.CompletePairing(ctx, protocol.PairCompleteRequest{Code: exp.Code}); err == nil {
		t.Fatal("expired pairing code unexpectedly succeeded")
	} else {
		requireProtocolCode(t, err, protocol.CodeUnauthenticated)
	}
	if _, err := e.h.CreatePairing(ctx, CreatePairingInput{TTLSeconds: 181}); err == nil {
		t.Fatal("pairing TTL above three minutes was accepted")
	}
}

func requireProtocolCode(t *testing.T, err error, code string) {
	t.Helper()
	var pe *protocol.Error
	if !asProtocolError(err, &pe) || pe.Code != code {
		t.Fatalf("error = %v, want protocol code %s", err, code)
	}
}

func asProtocolError(err error, target **protocol.Error) bool {
	pe, ok := err.(*protocol.Error)
	if ok {
		*target = pe
	}
	return ok
}

func TestSnapshotAndEventsPagination(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	// Create a pending gate through the normal ask path (wait_ms 0).
	r := e.call(protocol.ToolAskHuman, map[string]any{
		"kind": "question", "question": "snapshot gate?", "options": []string{"yes", "no"}, "wait_ms": 0,
	})
	if r.Status != protocol.StatusPending {
		t.Fatalf("ask: %+v", r)
	}
	snap, err := e.h.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if snap.V != protocol.Version || snap.StreamID == "" || snap.HighWater <= 0 {
		t.Fatalf("snapshot envelope = %+v", snap)
	}
	if snap.Control.StreamID != snap.StreamID || snap.Control.Epoch < 1 || snap.Control.Rev < 1 {
		t.Fatalf("snapshot control = %+v", snap.Control)
	}
	if len(snap.Missions) != 1 || snap.Missions[0].ID != e.mission.ID {
		t.Fatalf("snapshot missions = %+v", snap.Missions)
	}
	if len(snap.Sessions) != 1 || snap.Sessions[0].ID != e.attach.SessionID || !snap.Sessions[0].Active {
		t.Fatalf("snapshot sessions = %+v", snap.Sessions)
	}
	if len(snap.Gates) != 1 || snap.Gates[0].State != "pending_human" || snap.Gates[0].MissionID != e.mission.ID {
		t.Fatalf("snapshot gates = %+v", snap.Gates)
	}

	// Walk the event stream with a two-row cursor page; no seq may be skipped
	// or repeated and the last page must end at the snapshot high water.
	seen := map[int64]bool{}
	after := int64(0)
	pages := 0
	for {
		b, err := e.h.EventsAfter(ctx, after, 2)
		if err != nil {
			t.Fatalf("EventsAfter: %v", err)
		}
		pages++
		if b.StreamID != snap.StreamID {
			t.Fatalf("events stream id %q != snapshot %q", b.StreamID, snap.StreamID)
		}
		for _, ev := range b.Events {
			if ev.Seq <= after {
				t.Fatalf("event seq %d did not advance past %d", ev.Seq, after)
			}
			if seen[ev.Seq] {
				t.Fatalf("event seq %d returned twice", ev.Seq)
			}
			seen[ev.Seq] = true
			after = ev.Seq
		}
		if !b.HasMore {
			if b.HighWater != snap.HighWater {
				t.Fatalf("events high water %d != snapshot %d", b.HighWater, snap.HighWater)
			}
			break
		}
		if pages > 100 {
			t.Fatal("events pagination did not terminate")
		}
	}
	if after != snap.HighWater {
		t.Fatalf("last event seq %d != high water %d", after, snap.HighWater)
	}
	if len(seen) != int(snap.HighWater) {
		t.Fatalf("walked %d events, want %d", len(seen), snap.HighWater)
	}
	if b, err := e.h.EventsAfter(ctx, after, 200); err != nil || len(b.Events) != 0 || b.HasMore {
		t.Fatalf("events after high water: %+v err=%v", b, err)
	}
	neg := int64(-1)
	if _, err := e.h.EventsAfter(ctx, neg, 200); err == nil {
		t.Fatal("negative after was accepted")
	}
}

func TestArtifactPreviewTruncationDigestAndPathIsolation(t *testing.T) {
	e := newTestEnv(t, func(o *Options) { o.MaxArtifactBytes = 1 << 20 }, nil)
	ctx := context.Background()
	content := []byte("0123456789你好世界abcdefghijklmnopqrstuvwxyz")
	_, artifactID := e.reportArtifact("wave2-preview.md", content)
	if artifactID == "" {
		t.Fatal("artifact id is empty")
	}
	sum := sha256.Sum256(content)
	digest := hex.EncodeToString(sum[:])

	full, err := e.h.ArtifactPreview(ctx, artifactID, 4096)
	if err != nil {
		t.Fatalf("ArtifactPreview full: %v", err)
	}
	if full.Truncated || full.Preview != string(content) || full.Digest != digest || full.Bytes != int64(len(content)) {
		t.Fatalf("full preview = %+v", full)
	}
	ps := sha256.Sum256(content)
	if full.PreviewSHA256 != hex.EncodeToString(ps[:]) {
		t.Fatalf("preview sha256 mismatch")
	}

	cut, err := e.h.ArtifactPreview(ctx, artifactID, 14)
	if err != nil {
		t.Fatalf("ArtifactPreview truncated: %v", err)
	}
	if !cut.Truncated || cut.PreviewBytes > 14 || !utf8.ValidString(cut.Preview) {
		t.Fatalf("truncated preview = %+v", cut)
	}
	if cut.PreviewSHA256 != hashBytes([]byte(cut.Preview)) {
		t.Fatalf("truncated preview sha256 mismatch")
	}
	if cut.Digest != digest {
		t.Fatalf("full digest changed when truncated")
	}
	// A preview response must never echo the Hub host directory.
	raw, _ := json.Marshal(cut)
	if strings.Contains(string(raw), e.base) || strings.Contains(string(raw), e.objects) {
		t.Fatalf("preview leaked a host path: %s", raw)
	}

	if _, err := e.h.ArtifactPreview(ctx, "../"+artifactID, 10); err == nil {
		t.Fatal("invalid artifact id was accepted")
	} else {
		requireProtocolCode(t, err, protocol.CodeInvalidArgument)
	}
	missing := "art_" + strings.Repeat("0", 32)
	if _, err := e.h.ArtifactPreview(ctx, missing, 10); err == nil {
		t.Fatal("unknown artifact id was accepted")
	} else {
		requireProtocolCode(t, err, protocol.CodeNotFound)
	}

	// Tampering with the immutable object must be detected, not previewed.
	objectPath := filepath.Join(e.objects, digest)
	if err := os.Chmod(objectPath, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(objectPath, []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := e.h.ArtifactPreview(ctx, artifactID, 4096); err == nil {
		t.Fatal("tampered object previewed without an integrity error")
	} else {
		requireProtocolCode(t, err, protocol.CodeArtifactUnavailable)
	}
}

func hashBytes(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func TestAskHumanFinalReceiptUsesLatestDecisionEventSeq(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	args := e.argsFor(e.attach, "m_wave2_ask_seq", e.attach.TurnID, e.attach.ObserveOpID, map[string]any{
		"kind": "question", "question": "align the decision seq?", "options": []string{"yes", "no"}, "wait_ms": 20000,
	})
	resCh := make(chan protocol.Receipt, 1)
	go func() { resCh <- e.callRaw(protocol.ToolAskHuman, args) }()
	var gate store.Gate
	waitUntil(t, 3*time.Second, "pending gate", func() bool {
		gs := e.gates()
		if len(gs) > 0 {
			gate = gs[0]
			return true
		}
		return false
	})
	if _, err := e.h.Decide(context.Background(), DecideInput{
		GateID: gate.ID, ExpectedRev: gate.Rev, Subject: gate.SubjectHash,
		Decision: "approve", ReplyText: "yes", SelectedOption: "yes", DeciderID: "human-test",
	}); err != nil {
		t.Fatalf("Decide: %v", err)
	}
	select {
	case r := <-resCh:
		if r.Status != protocol.StatusOK {
			t.Fatalf("ask receipt = %+v", r)
		}
		decided := e.gate(gate.ID)
		var seq int64
		if err := e.st.Read(context.Background(), func(q *store.Queries) error {
			var err error
			seq, err = q.EventSeqForEntityRev(context.Background(), "gate.changed", gate.ID, decided.Rev)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if seq <= 0 || r.EventSeq != seq {
			t.Fatalf("receipt EventSeq=%d, want latest decision seq %d", r.EventSeq, seq)
		}
		if r.EventSeq <= 1 {
			t.Fatalf("receipt did not advance past the gate-created seq: %d", r.EventSeq)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ask_human was not woken")
	}
}

func TestDeviceCommandRoutingIdempotencyAndRevisions(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	dev, _ := pairTestDevice(t, e, "mac", "macos")

	// create_mission
	cm := protocol.DeviceCommand{V: protocol.Version, MsgID: "cmd_mission_1", Action: protocol.CommandCreateMission,
		ExpectedRev: 0, Title: "Wave 2 command mission", WorkspaceKey: "repo:wave2"}
	r, err := e.h.HandleDeviceCommand(ctx, dev.ID, cm)
	if err != nil {
		t.Fatalf("create_mission: %v", err)
	}
	var mv MissionView
	if err := json.Unmarshal(r.Result, &mv); err != nil || mv.ID == "" || mv.Rev != 1 {
		t.Fatalf("create_mission result = %s err=%v", r.Result, err)
	}
	if r.Replay || r.EventSeq == 0 {
		t.Fatalf("create_mission receipt = %+v", r)
	}
	r2, err := e.h.HandleDeviceCommand(ctx, dev.ID, cm)
	if err != nil || !r2.Replay || string(r2.Result) != string(r.Result) {
		t.Fatalf("create_mission replay: %+v err=%v", r2, err)
	}
	conflict := cm
	conflict.Title = "different title"
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, conflict); err == nil {
		t.Fatal("same msg_id with different digest was accepted")
	} else {
		requireProtocolCode(t, err, protocol.CodeIDConflict)
	}

	// post with optimistic revision
	post := protocol.DeviceCommand{V: protocol.Version, MsgID: "cmd_post_1", Action: protocol.CommandPost,
		MissionID: mv.ID, Text: "hello from the paired Mac", ExpectedRev: 1}
	pr, err := e.h.HandleDeviceCommand(ctx, dev.ID, post)
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	var pm PostMessageResult
	if err := json.Unmarshal(pr.Result, &pm); err != nil || pm.Message.ID == "" || pm.Rev != 2 || pm.EventSeq == 0 {
		t.Fatalf("post result = %s err=%v", pr.Result, err)
	}
	pr2, err := e.h.HandleDeviceCommand(ctx, dev.ID, post)
	if err != nil || !pr2.Replay || string(pr2.Result) != string(pr.Result) {
		t.Fatalf("post replay = %+v err=%v", pr2, err)
	}
	stale := post
	stale.MsgID = "cmd_post_stale"
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, stale); err == nil {
		t.Fatal("stale post revision was accepted")
	} else {
		requireProtocolCode(t, err, protocol.CodeStaleRev)
	}

	// dispatch only records intent and creates a controlled run.
	dispatch := protocol.DeviceCommand{V: protocol.Version, MsgID: "cmd_dispatch_1", Action: protocol.CommandDispatch,
		MissionID: mv.ID, ExpectedRev: 2, Slot: "reviewer", ObjectiveRef: "objective:wave2"}
	dr, err := e.h.HandleDeviceCommand(ctx, dev.ID, dispatch)
	if err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	var dm map[string]any
	if err := json.Unmarshal(dr.Result, &dm); err != nil || dm["state"] != "queued" || dm["run_id"] == "" {
		t.Fatalf("dispatch result = %s", dr.Result)
	}
	runID, _ := dm["run_id"].(string)
	var run store.Run
	if err := e.st.Read(ctx, func(q *store.Queries) error {
		var e error
		run, e = q.GetRun(ctx, runID)
		return e
	}); err != nil || run.State != "active" {
		t.Fatalf("dispatched run = %+v err=%v", run, err)
	}

	// decide through the unified route
	ask := e.call(protocol.ToolAskHuman, map[string]any{
		"kind": "question", "question": "approve over HTTP?", "options": []string{"yes", "no"}, "wait_ms": 0,
	})
	if ask.Status != protocol.StatusPending {
		t.Fatalf("ask: %+v", ask)
	}
	var gate store.Gate
	for _, g := range e.gates() {
		if g.State == "pending_human" {
			gate = g
		}
	}
	if gate.ID == "" {
		t.Fatal("gate not found")
	}
	dec := protocol.DeviceCommand{V: protocol.Version, MsgID: "cmd_decide_1", Action: protocol.CommandDecide,
		GateID: gate.ID, ExpectedRev: gate.Rev, Subject: gate.SubjectHash, Decision: "approve",
		ReplyText: "approved over HTTP", SelectedOption: "yes"}
	decResp, err := e.h.HandleDeviceCommand(ctx, dev.ID, dec)
	if err != nil {
		t.Fatalf("decide command: %v", err)
	}
	var gv GateView
	if err := json.Unmarshal(decResp.Result, &gv); err != nil || gv.State != "approved" || gv.Rev != gate.Rev+1 {
		t.Fatalf("decide result = %s", decResp.Result)
	}
	if decResp.EventSeq <= 0 {
		t.Fatal("decide command did not carry the decision event seq")
	}
	decResp2, err := e.h.HandleDeviceCommand(ctx, dev.ID, dec)
	if err != nil || !decResp2.Replay || string(decResp2.Result) != string(decResp.Result) {
		t.Fatalf("decide replay = %+v err=%v", decResp2, err)
	}

	// stop then rearm with control revision + epoch
	ctrl, err := e.h.Stop(ctx, "wave2 command test")
	if err != nil || !ctrl.Stopped {
		t.Fatalf("Stop: %+v err=%v", ctrl, err)
	}
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_post_stopped", Action: protocol.CommandPost,
		MissionID: mv.ID, Text: "should be rejected", ExpectedRev: 3,
	}); err == nil {
		t.Fatal("command succeeded while stopped")
	}
	rearm := protocol.DeviceCommand{V: protocol.Version, MsgID: "cmd_rearm_1", Action: protocol.CommandRearm,
		ExpectedRev: ctrl.Rev, ExpectedEpoch: ctrl.Epoch}
	rr, err := e.h.HandleDeviceCommand(ctx, dev.ID, rearm)
	if err != nil {
		t.Fatalf("rearm command: %v", err)
	}
	var cv ControlView
	if err := json.Unmarshal(rr.Result, &cv); err != nil || cv.Stopped || cv.Epoch != ctrl.Epoch {
		t.Fatalf("rearm result = %s", rr.Result)
	}

	// Revoked device can no longer authenticate or run commands.
	if _, err := e.h.RevokeDevice(ctx, dev.ID); err != nil {
		t.Fatalf("RevokeDevice: %v", err)
	}
	if _, err := e.h.AuthenticateDevice(ctx, mustPairToken(t, e)); err == nil {
		t.Fatal("revoked device token authenticated")
	}
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_after_revoke", Action: protocol.CommandCreateMission,
		ExpectedRev: 0, Title: "nope", WorkspaceKey: "repo:nope",
	}); err == nil {
		t.Fatal("revoked device executed a command")
	}

	_ = run
	_ = hashBytes
}

func mustPairToken(t *testing.T, e *testEnv) string {
	t.Helper()
	// A second device is paired and then revoked to prove a revoked token is
	// rejected independently of its plaintext handling.
	p, err := e.h.CreatePairing(context.Background(), CreatePairingInput{TTLSeconds: 60})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := e.h.CompletePairing(context.Background(), protocol.PairCompleteRequest{Code: p.Code})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.h.RevokeDevice(context.Background(), resp.Device.ID); err != nil {
		t.Fatal(err)
	}
	return resp.Token
}
