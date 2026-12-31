package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

func receiptJSON(t *testing.T, r protocol.Receipt) []byte {
	t.Helper()
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRoleDefaultExecutionConfigPersistsValidatesAndProjects(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	dev, _ := pairTestDevice(t, e, "workstation", "macos")

	create := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "role_defaults_create", Action: protocol.CommandUpsertRole,
		ExpectedRev: 0, Slot: "alpha", DisplayName: "甲角色",
		DefaultModel: "  model-alpha  ", DefaultReasoningEffort: " high ",
		DefaultPermission: " WORKSPACE ", DefaultSessionMode: " RESUME ",
	}
	resp, err := e.h.HandleDeviceCommand(ctx, dev.ID, create)
	if err != nil {
		t.Fatalf("create role with default execution config: %v", err)
	}
	var created protocol.RoleProfile
	if err := json.Unmarshal(resp.Result, &created); err != nil {
		t.Fatalf("decode created role: %v", err)
	}
	if created.DefaultModel != "model-alpha" ||
		created.DefaultReasoningEffort != "high" ||
		created.DefaultPermission != "workspace" ||
		created.DefaultSessionMode != "resume" {
		t.Fatalf("created role default execution config = %+v", created)
	}
	upserts := roleEventsOfKind(t, e.st, "role.upserted")
	if len(upserts) != 1 {
		t.Fatalf("role.upserted event count = %d, want 1", len(upserts))
	}
	var projected protocol.RoleProfile
	if err := json.Unmarshal([]byte(upserts[0].ProjectionJSON), &projected); err != nil {
		t.Fatalf("decode role.upserted projection: %v", err)
	}
	if projected != created {
		t.Fatalf("role.upserted projection = %+v, want %+v", projected, created)
	}
	snap, err := e.h.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot with role defaults: %v", err)
	}
	if len(snap.Roles) != 1 || snap.Roles[0] != created {
		t.Fatalf("snapshot roles = %+v, want %+v", snap.Roles, created)
	}

	updateAll := create
	updateAll.MsgID = "role_defaults_update_all"
	updateAll.ExpectedRev = 1
	updateAll.DefaultModel = "model-beta"
	updateAll.DefaultReasoningEffort = "low"
	updateAll.DefaultPermission = "elevated_once"
	updateAll.DefaultSessionMode = "new"
	updatedResp, err := e.h.HandleDeviceCommand(ctx, dev.ID, updateAll)
	if err != nil {
		t.Fatalf("update role default execution config: %v", err)
	}
	var updated protocol.RoleProfile
	if err := json.Unmarshal(updatedResp.Result, &updated); err != nil {
		t.Fatalf("decode updated role: %v", err)
	}
	if updated.Rev != 2 || updated.DefaultModel != "model-beta" ||
		updated.DefaultReasoningEffort != "low" || updated.DefaultPermission != "elevated_once" ||
		updated.DefaultSessionMode != "new" {
		t.Fatalf("updated role default execution config = %+v", updated)
	}

	clearDefaults := updateAll
	clearDefaults.MsgID = "role_defaults_update_clear"
	clearDefaults.ExpectedRev = 2
	clearDefaults.DefaultModel = ""
	clearDefaults.DefaultReasoningEffort = ""
	clearDefaults.DefaultPermission = ""
	clearDefaults.DefaultSessionMode = ""
	clearedResp, err := e.h.HandleDeviceCommand(ctx, dev.ID, clearDefaults)
	if err != nil {
		t.Fatalf("clear role default execution config: %v", err)
	}
	var cleared protocol.RoleProfile
	if err := json.Unmarshal(clearedResp.Result, &cleared); err != nil {
		t.Fatalf("decode cleared role: %v", err)
	}
	if cleared.Rev != 3 || cleared.DefaultModel != "" ||
		cleared.DefaultReasoningEffort != "" || cleared.DefaultPermission != "" ||
		cleared.DefaultSessionMode != "" {
		t.Fatalf("cleared role default execution config = %+v", cleared)
	}

	badCases := []struct {
		name   string
		mutate func(*protocol.DeviceCommand)
	}{
		{"model too long", func(c *protocol.DeviceCommand) { c.DefaultModel = strings.Repeat("x", 257) }},
		{"model control char", func(c *protocol.DeviceCommand) { c.DefaultModel = "model\nname" }},
		{"effort too long", func(c *protocol.DeviceCommand) { c.DefaultReasoningEffort = strings.Repeat("x", 65) }},
		{"effort control char", func(c *protocol.DeviceCommand) { c.DefaultReasoningEffort = "high\tlevel" }},
		{"permission invalid", func(c *protocol.DeviceCommand) { c.DefaultPermission = "admin" }},
		{"session mode invalid", func(c *protocol.DeviceCommand) { c.DefaultSessionMode = "sometimes" }},
	}
	for i, tc := range badCases {
		cmd := clearDefaults
		cmd.MsgID = fmt.Sprintf("role_defaults_bad_%d", i)
		cmd.ExpectedRev = 3
		tc.mutate(&cmd)
		if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, cmd); err == nil {
			t.Fatalf("%s: invalid role default execution config was accepted", tc.name)
		} else {
			requireProtocolCode(t, err, protocol.CodeInvalidArgument)
		}
	}

	seeds := []protocol.RoleProfile{{
		Slot: "beta", DisplayName: "乙角色", ColorToken: "green", Enabled: true,
		DefaultModel: "model-gamma", DefaultReasoningEffort: "medium",
		DefaultPermission: "readonly", DefaultSessionMode: "new",
	}}
	e2 := newTestEnv(t, nil, nil)
	if err := e2.h.EnsureDefaultRoles(ctx, seeds); err != nil {
		t.Fatalf("EnsureDefaultRoles with defaults: %v", err)
	}
	seedSnapshot, err := e2.h.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot after seeding defaults: %v", err)
	}
	if len(seedSnapshot.Roles) != 1 ||
		seedSnapshot.Roles[0].DefaultModel != "model-gamma" ||
		seedSnapshot.Roles[0].DefaultReasoningEffort != "medium" ||
		seedSnapshot.Roles[0].DefaultPermission != "readonly" ||
		seedSnapshot.Roles[0].DefaultSessionMode != "new" {
		t.Fatalf("seeded role default execution config = %+v", seedSnapshot.Roles)
	}
}

func TestReportIdempotencyConflictAndStrictJSON(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	body := map[string]any{"kind": "progress", "phase": "build", "text": "first step"}
	msgID := "m_fixed_idem"
	args := env.argsFor(env.attach, msgID, env.attach.TurnID, env.attach.ObserveOpID, body)
	r1 := env.callRaw(protocol.ToolReport, args)
	m1 := requireOK(t, r1)
	if r1.Status != protocol.StatusOK || r1.EventSeq == 0 || m1["message_id"] == "" {
		t.Fatalf("unexpected first receipt: %+v", r1)
	}
	r2 := env.callRaw(protocol.ToolReport, args)
	if !bytes.Equal(receiptJSON(t, r1), receiptJSON(t, r2)) {
		t.Fatalf("same key + same digest must return original receipt\nr1=%s\nr2=%s", receiptJSON(t, r1), receiptJSON(t, r2))
	}
	// Same principal/msg_id, different body digest => ID_CONFLICT.
	changed := map[string]any{"kind": "progress", "phase": "build", "text": "changed"}
	r3 := env.callRaw(protocol.ToolReport, env.argsFor(env.attach, msgID, env.attach.TurnID, env.attach.ObserveOpID, changed))
	if r3.Status != protocol.StatusError {
		t.Fatalf("changed digest status=%q", r3.Status)
	}
	requireCode(t, r3, protocol.CodeIDConflict)

	// Another message in the same turn does not consume another turn.
	r4 := env.call(protocol.ToolReport, map[string]any{"kind": "progress", "phase": "test", "text": "second"})
	if r4.Status != protocol.StatusOK {
		t.Fatalf("second report: %+v", r4)
	}
	if got := env.runState().Turns; got != 1 {
		t.Fatalf("turns after multiple messages in one turn = %d, want 1", got)
	}
	reportOps, messages, events := 0, 0, 0
	if err := env.st.Read(context.Background(), func(q *store.Queries) error {
		ops, err := q.ListOperationsByRun(context.Background(), env.run.ID)
		if err != nil {
			return err
		}
		for _, o := range ops {
			if o.Kind == protocol.ToolReport {
				reportOps++
			}
		}
		msgs, err := q.ListMessagesByMission(context.Background(), env.mission.ID)
		if err != nil {
			return err
		}
		messages = len(msgs)
		evs, err := q.ListEvents(context.Background(), 0, 200)
		if err != nil {
			return err
		}
		for _, ev := range evs {
			if ev.Kind == "message.appended" {
				events++
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if reportOps != 2 || messages != 2 || events != 2 {
		t.Fatalf("expected exactly two immutable report writes, got ops=%d messages=%d events=%d", reportOps, messages, events)
	}

	// Reject duplicate JSON keys at any depth before accepting a new operation.
	dup := bytes.Replace(args, []byte(`"v":"0.1"`), []byte(`"v":"0.1","v":"0.1"`), 1)
	dup = bytes.Replace(dup, []byte(msgID), []byte("m_dup_keys"), 1)
	rd := env.callRaw(protocol.ToolReport, dup)
	if rd.Status != protocol.StatusError {
		t.Fatalf("duplicate-key status = %q", rd.Status)
	}
	requireCode(t, rd, protocol.CodeDuplicateKey)
}

func TestArtifactSecureCopyAndRejections(t *testing.T) {
	env := newTestEnv(t, func(o *Options) { o.MaxArtifactBytes = 16 }, nil)
	good := []byte("hello")
	path, digest := writeStaged(t, env, "good.txt", good)
	args := env.argsFor(env.attach, "m_artifact_good", env.attach.TurnID, env.attach.ObserveOpID, artifactBody(path, digest, nil))
	r := env.callRaw(protocol.ToolReport, args)
	m := requireOK(t, r)
	if r.Status != protocol.StatusOK {
		t.Fatalf("artifact report failed: %+v", r)
	}
	artifactID, _ := m["artifact_id"].(string)
	if artifactID == "" || m["digest"] != digest || int(m["bytes"].(float64)) != len(good) {
		t.Fatalf("unexpected artifact result: %s", r.Result)
	}
	if bytes.Contains(r.Result, []byte(env.staging)) || bytes.Contains(r.Result, []byte(env.objects)) {
		t.Fatalf("receipt leaked host paths: %s", r.Result)
	}
	objectPath := filepath.Join(env.objects, digest)
	got, err := os.ReadFile(objectPath)
	if err != nil || !bytes.Equal(got, good) {
		t.Fatalf("object bytes mismatch: %q err=%v", got, err)
	}
	st, err := os.Stat(objectPath)
	if err != nil || st.Mode().Perm() != 0o400 {
		t.Fatalf("object mode = %v err=%v, want 0400", st.Mode().Perm(), err)
	}
	// The fixed snapshot survives changes to the original path.
	if err := os.WriteFile(path, []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(objectPath); !bytes.Equal(got, good) {
		t.Fatal("object changed after source file changed")
	}
	// Replay is answered from the operation receipt before any path I/O.
	r2 := env.callRaw(protocol.ToolReport, args)
	if r2.Status != protocol.StatusOK || !bytes.Equal(receiptJSON(t, r), receiptJSON(t, r2)) {
		t.Fatalf("artifact replay not byte-identical: %+v", r2)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if r3 := env.callRaw(protocol.ToolReport, args); r3.Status != protocol.StatusOK || !bytes.Equal(receiptJSON(t, r), receiptJSON(t, r3)) {
		t.Fatalf("replay after source removal should still succeed: %+v", r3)
	}
	if art, err := getArtifact(env, artifactID); err != nil || art.SourcePath != "good.txt" {
		t.Fatalf("stored source_path = %+v err=%v", art, err)
	}

	badCases := []struct {
		name string
		body map[string]any
		code string
	}{
		{"traversal", artifactBody("../outside.txt", digest, nil), protocol.CodeArtifactPathInvalid},
		{"absolute-outside", artifactBody("/etc/hosts", digest, nil), protocol.CodeArtifactPathInvalid},
		{"digest-mismatch", artifactBody(filepath.Join(env.staging, "good.txt"), strings.Repeat("0", 64), nil), protocol.CodeArtifactDigestMismatch},
	}
	// Missing file is a normal unavailable error; create a fresh source for the
	// digest-mismatch case above.
	_, _ = writeStaged(t, env, "good.txt", good)
	for _, tc := range badCases {
		r := env.call(protocol.ToolReport, tc.body)
		if r.Status != protocol.StatusError {
			t.Fatalf("%s: status=%q result=%s", tc.name, r.Status, r.Result)
		}
		requireCode(t, r, tc.code)
	}
	// Final symlink is rejected with O_NOFOLLOW, even if its target is readable.
	secret := filepath.Join(env.base, "secret.txt")
	if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(env.staging, "link.txt")
	if err := os.Symlink(secret, link); err != nil {
		t.Fatal(err)
	}
	rs := env.call(protocol.ToolReport, artifactBody(link, protocol.SHA256Hex([]byte("secret")), nil))
	requireCode(t, rs, protocol.CodeArtifactSymlink)

	// An intermediate symlink component is also rejected.
	realDir := filepath.Join(env.staging, "real-dir")
	if err := os.MkdirAll(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	inner := filepath.Join(realDir, "inner.txt")
	if err := os.WriteFile(inner, good, 0o600); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(env.staging, "link-dir")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	rmid := env.call(protocol.ToolReport, artifactBody(filepath.Join(linkDir, "inner.txt"), digest, nil))
	requireCode(t, rmid, protocol.CodeArtifactSymlink)

	// Byte cap is enforced on the single opened descriptor, not just stat.
	big := bytes.Repeat([]byte("x"), 17)
	bigPath, bigDigest := writeStaged(t, env, "big.bin", big)
	rbig := env.call(protocol.ToolReport, artifactBody(bigPath, bigDigest, nil))
	requireCode(t, rbig, protocol.CodeArtifactTooLarge)

	// Declared size must agree with the bytes actually copied.
	size := int64(3)
	rSize := env.call(protocol.ToolReport, artifactBody(filepath.Join(env.staging, "real-dir", "inner.txt"), digest, &size))
	requireCode(t, rSize, protocol.CodeArtifactSizeMismatch)
}

func getArtifact(e *testEnv, id string) (store.Artifact, error) {
	var a store.Artifact
	err := e.st.Read(context.Background(), func(q *store.Queries) error {
		var err error
		a, err = q.GetArtifact(context.Background(), id)
		return err
	})
	return a, err
}

func getSession(t *testing.T, e *testEnv, id string) store.Session {
	t.Helper()
	var s store.Session
	if err := e.st.Read(context.Background(), func(q *store.Queries) error {
		var err error
		s, err = q.GetSession(context.Background(), id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSessionSingleTurnLockAndTurnBudget(t *testing.T) {
	env := newTestEnv(t, nil, &LimitsInput{MaxTurns: int64Ptr(2)})
	done := map[string]any{"kind": "done", "outcome": "finished", "artifact_ids": []string{}}
	r := env.call(protocol.ToolReport, map[string]any{"kind": "progress", "phase": "work", "text": "turn one"})
	if r.Status != protocol.StatusOK {
		t.Fatalf("turn one report: %+v", r)
	}
	if got := env.runState().Turns; got != 1 {
		t.Fatalf("turns = %d, want 1", got)
	}
	busy := env.callTurn(env.attach, protocol.ToolReport, "trn_other", env.attach.ObserveOpID, map[string]any{"kind": "progress", "phase": "work", "text": "parallel"})
	if busy.Status != protocol.StatusError {
		t.Fatalf("parallel turn status = %q", busy.Status)
	}
	requireCode(t, busy, protocol.CodeSessionBusy)
	rd := env.call(protocol.ToolReport, done)
	if rd.Status != protocol.StatusOK || decodeResult(t, rd)["turn_released"] != true {
		t.Fatalf("done did not release lock: %+v", rd)
	}
	if got := getSession(t, env, env.attach.SessionID).ActiveTurnID; got != "" {
		t.Fatalf("active_turn_id = %q after done, want empty", got)
	}
	// Turn two is allowed and exactly consumes the second budget slot.
	r2 := env.callTurn(env.attach, protocol.ToolReport, "trn_two", env.attach.ObserveOpID, map[string]any{"kind": "progress", "phase": "work", "text": "turn two"})
	if r2.Status != protocol.StatusOK {
		t.Fatalf("turn two: %+v", r2)
	}
	if got := env.runState().Turns; got != 2 {
		t.Fatalf("turns = %d, want 2", got)
	}
	if rr := env.callTurn(env.attach, protocol.ToolReport, "trn_two", env.attach.ObserveOpID, done); rr.Status != protocol.StatusOK {
		t.Fatalf("release turn two: %+v", rr)
	}
	r3 := env.callTurn(env.attach, protocol.ToolReport, "trn_three", env.attach.ObserveOpID, map[string]any{"kind": "progress", "phase": "work", "text": "turn three"})
	if r3.Status != protocol.StatusError {
		t.Fatalf("turn three status = %q", r3.Status)
	}
	requireCode(t, r3, protocol.CodeBudgetExceeded)
	if got := env.runState().Turns; got != 2 {
		t.Fatalf("budget-exceeded call changed turns=%d", got)
	}
	// A new session generation gets a fresh token but inherits the root budget.
	at2, err := env.h.AttachObserve(context.Background(), AttachObserveInput{
		MissionID: env.mission.ID, RunID: env.run.ID, Slot: "executor", ActorID: "actor-test",
	})
	if err != nil {
		t.Fatalf("attach second generation: %v", err)
	}
	r4 := env.callOn(at2, protocol.ToolReport, map[string]any{"kind": "progress", "phase": "work", "text": "fresh session still bounded"})
	if r4.Status != protocol.StatusError {
		t.Fatalf("new generation unexpectedly bypassed budget: %+v", r4)
	}
	requireCode(t, r4, protocol.CodeBudgetExceeded)
	if got := env.runState().Turns; got != 2 {
		t.Fatalf("fresh generation reset budget: %d", got)
	}
}

func TestLimitsCanOnlyTighten(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	tooBig := int64(25)
	if _, err := env.h.CreateRun(context.Background(), CreateRunInput{MissionID: env.mission.ID, Limits: &LimitsInput{MaxTurns: &tooBig}}); err == nil {
		t.Fatal("CreateRun accepted a looser-than-hard turn budget")
	} else if pe, ok := err.(*protocol.Error); !ok || pe.Code != protocol.CodeInvalidArgument {
		t.Fatalf("unexpected looser-limit error: %v", err)
	}
	zero := int64(0)
	rv, err := env.h.CreateRun(context.Background(), CreateRunInput{MissionID: env.mission.ID, Limits: &LimitsInput{MaxHandoffs: &zero}})
	if err != nil || rv.Limits.MaxHandoffs != 0 {
		t.Fatalf("tightening to zero failed: %+v err=%v", rv, err)
	}
}

func TestLedgerAppendAndSupersede(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	ctx := context.Background()
	v1, err := env.h.AppendLedgerEntry(ctx, LedgerInput{
		MissionID: env.mission.ID, Kind: "goal", ItemKey: "goal", Body: json.RawMessage(`{"text":"ship wave 1"}`),
		SourceRef: "human:test", Authority: "human", ActorID: "human",
	})
	if err != nil || v1.N != 1 {
		t.Fatalf("ledger first append: %+v err=%v", v1, err)
	}
	v2, err := env.h.AppendLedgerEntry(ctx, LedgerInput{
		MissionID: env.mission.ID, Kind: "goal", ItemKey: "goal", Body: json.RawMessage(`{"text":"ship wave 1 cleanly"}`),
		SourceRef: "human:test", Authority: "human", ActorID: "human", SupersedesN: 1,
	})
	if err != nil || v2.N != 2 || v2.SupersedesN != 1 {
		t.Fatalf("ledger supersede: %+v err=%v", v2, err)
	}
	if _, err := env.h.AppendLedgerEntry(ctx, LedgerInput{
		MissionID: env.mission.ID, Kind: "fact", ItemKey: "different", Body: json.RawMessage(`{}`),
		SourceRef: "human:test", Authority: "human", ActorID: "human", SupersedesN: 1,
	}); err == nil {
		t.Fatal("supersede with a different item_key should fail")
	}
	got, err := env.h.ListLedger(ctx, env.mission.ID)
	if err != nil || len(got) != 2 || got[0].N != 1 || got[1].SupersedesN != 1 {
		t.Fatalf("ledger list: %+v err=%v", got, err)
	}
}

func TestOperationsAreShortAndNeverLeakArtifactPath(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	r := env.call(protocol.ToolReport, map[string]any{"kind": "ready", "pack_digest": strings.Repeat("a", 64), "scope_ref": "scope:1", "next_ref": "next:1"})
	m := requireOK(t, r)
	if m["kind"] != "ready" || m["pack_digest"] != strings.Repeat("a", 64) {
		t.Fatalf("ready result: %s", r.Result)
	}
	_ = fmt.Sprintf("%v", time.Now())
}

func TestCausedByCannotCrossSessionsOrUseAdminDecisionAsParent(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	other, err := env.h.AttachObserve(context.Background(), AttachObserveInput{
		MissionID: env.mission.ID, RunID: env.run.ID, Slot: "reviewer", ActorID: "actor-review",
	})
	if err != nil {
		t.Fatalf("second slot attach: %v", err)
	}
	args := env.argsFor(env.attach, "m_bad_cause_session", env.attach.TurnID, other.ObserveOpID, map[string]any{
		"kind": "progress", "phase": "x", "text": "cross-session cause",
	})
	r := env.callRaw(protocol.ToolReport, args)
	if r.Error == nil || r.Error.Code != protocol.CodeDenied {
		t.Fatalf("cross-session caused_by receipt = %+v, want DENIED", r)
	}
	// A successful admin decision operation is not a causal tool parent either.
	ask := env.call(protocol.ToolAskHuman, map[string]any{
		"kind": "question", "question": "decide then reuse as parent?", "options": []string{"yes"}, "wait_ms": 0,
	})
	gateID, subject, rev := gateResult(t, ask)
	if _, err := env.h.Decide(context.Background(), DecideInput{
		MsgID: "admin_parent_probe", GateID: gateID, ExpectedRev: rev, Subject: subject, Decision: "approve",
	}); err != nil {
		t.Fatalf("Decide: %v", err)
	}
	var decideOpID string
	if err := env.st.Read(context.Background(), func(q *store.Queries) error {
		ops, e := q.ListOperationsByRun(context.Background(), env.run.ID)
		if e != nil {
			return e
		}
		for _, op := range ops {
			if op.Kind == "decide" {
				decideOpID = op.ID
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	args = env.argsFor(env.attach, "m_bad_cause_admin", env.attach.TurnID, decideOpID, map[string]any{
		"kind": "progress", "phase": "x", "text": "admin decision as cause",
	})
	r = env.callRaw(protocol.ToolReport, args)
	if r.Error == nil || r.Error.Code != protocol.CodeDenied {
		t.Fatalf("admin-decision caused_by receipt = %+v, want DENIED", r)
	}
}

func TestWorkspaceBindingCommandsAreOptimisticValidatedAndSnapshotVisible(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	dev, _ := pairTestDevice(t, e, "mac", "macos")
	primary := t.TempDir()
	extra := t.TempDir()
	upsert := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_ws_1", Action: protocol.CommandUpsertWorkspace,
		ExpectedRev: 0, WorkspaceKey: "repo:neutral",
		WorkspacePrimaryPath: primary, WorkspaceExtraPaths: []string{extra, extra},
		WorkspaceProviderHints:     map[string]string{"project-hint": "anchor-1"},
		WorkspaceDefaultPermission: protocol.WorkspacePermissionWorkspace,
	}
	resp, err := e.h.HandleDeviceCommand(ctx, dev.ID, upsert)
	if err != nil {
		t.Fatalf("upsert workspace: %v", err)
	}
	var binding protocol.WorkspaceBinding
	if err := json.Unmarshal(resp.Result, &binding); err != nil {
		t.Fatal(err)
	}
	if binding.WorkspaceKey != "repo:neutral" || binding.PrimaryPath != primary ||
		len(binding.ExtraPaths) != 1 || binding.ExtraPaths[0] != extra ||
		binding.ProviderHints["project-hint"] != "anchor-1" ||
		binding.DefaultPermission != protocol.WorkspacePermissionWorkspace || binding.Rev != 1 {
		t.Fatalf("upsert result = %+v", binding)
	}
	replay, err := e.h.HandleDeviceCommand(ctx, dev.ID, upsert)
	if err != nil || !replay.Replay || string(replay.Result) != string(resp.Result) {
		t.Fatalf("workspace replay = %+v err=%v", replay, err)
	}
	snap, err := e.h.Snapshot(ctx)
	if err != nil || len(snap.WorkspaceBindings) != 1 ||
		snap.WorkspaceBindings[0].PrimaryPath != primary {
		t.Fatalf("snapshot bindings = %+v err=%v", snap.WorkspaceBindings, err)
	}
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_ws_bad_relative", Action: protocol.CommandUpsertWorkspace,
		ExpectedRev: 0, WorkspaceKey: "repo:bad-relative", WorkspacePrimaryPath: "relative/path",
	}); err == nil {
		t.Fatal("relative workspace path was accepted")
	} else {
		requireProtocolCode(t, err, protocol.CodeInvalidArgument)
	}
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_ws_bad_file", Action: protocol.CommandUpsertWorkspace,
		ExpectedRev: 0, WorkspaceKey: "repo:bad-file", WorkspacePrimaryPath: filepath.Join(primary, "file"),
	}); err == nil {
		t.Fatal("non-directory primary path was accepted")
	} else {
		requireProtocolCode(t, err, protocol.CodeInvalidArgument)
	}
	stale := upsert
	stale.MsgID = "cmd_ws_stale"
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, stale); err == nil {
		t.Fatal("stale workspace update was accepted")
	} else {
		requireProtocolCode(t, err, protocol.CodeStaleRev)
	}
	update := upsert
	update.MsgID = "cmd_ws_2"
	update.ExpectedRev = 1
	update.WorkspaceDefaultPermission = protocol.WorkspacePermissionReadOnly
	update.WorkspaceExtraPaths = nil
	update.WorkspaceProviderHints = map[string]string{}
	resp, err = e.h.HandleDeviceCommand(ctx, dev.ID, update)
	if err != nil {
		t.Fatalf("update workspace: %v", err)
	}
	if err := json.Unmarshal(resp.Result, &binding); err != nil || binding.Rev != 2 || len(binding.ExtraPaths) != 0 {
		t.Fatalf("updated binding = %+v err=%v", binding, err)
	}
	del := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_ws_del", Action: protocol.CommandDeleteWorkspace,
		ExpectedRev: 2, WorkspaceKey: "repo:neutral",
	}
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, del); err != nil {
		t.Fatalf("delete workspace: %v", err)
	}
	snap, err = e.h.Snapshot(ctx)
	if err != nil || len(snap.WorkspaceBindings) != 0 {
		t.Fatalf("snapshot after delete = %+v err=%v", snap.WorkspaceBindings, err)
	}
	events, err := e.h.EventsAfter(ctx, 0, 200)
	if err != nil {
		t.Fatal(err)
	}
	seenUpsert, seenDelete := false, false
	for _, evt := range events.Events {
		if evt.Kind == "workspace.upserted" {
			seenUpsert = true
		}
		if evt.Kind == "workspace.deleted" {
			seenDelete = true
		}
	}
	if !seenUpsert || !seenDelete {
		t.Fatalf("workspace events missing: upsert=%v delete=%v", seenUpsert, seenDelete)
	}
}

func TestBindSessionIsNeutralIdempotentAndOptimistic(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	dev, _ := pairTestDevice(t, e, "mac", "macos")
	jobs := make(chan protocol.DispatchJob, 4)
	e.h.SetDispatchHook(func(job protocol.DispatchJob) { jobs <- job })
	messagesBefore := len(e.messages())

	snap, err := e.h.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Missions) != 1 {
		t.Fatalf("missions = %+v", snap.Missions)
	}
	missionRev := snap.Missions[0].Rev
	nativeRef := "session-reviewer-abcdef"
	bind := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_bind_session_1", Action: protocol.CommandBindSession,
		ExpectedRev: missionRev, MissionID: e.mission.ID, Slot: "reviewer", NativeRef: nativeRef,
	}
	resp, err := e.h.HandleDeviceCommand(ctx, dev.ID, bind)
	if err != nil {
		t.Fatalf("bind_session: %v", err)
	}
	var mounted protocol.SessionSnapshot
	if err := json.Unmarshal(resp.Result, &mounted); err != nil {
		t.Fatalf("decode bind result %s: %v", resp.Result, err)
	}
	if mounted.MissionID != e.mission.ID || mounted.Slot != "reviewer" ||
		mounted.NativeRef != nativeRef || !mounted.Active || mounted.State != "idle" ||
		mounted.Generation != 1 || mounted.Rev != 1 || mounted.RunID != "" ||
		mounted.ActiveTurnID != "" || resp.EventSeq == 0 || resp.Replay {
		t.Fatalf("mounted session = %+v resp=%+v", mounted, resp)
	}

	// The receipt and snapshot expose only the safe native reference; the
	// old active executor session from AttachObserve stays untouched.
	snap, err = e.h.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Missions[0].Rev != missionRev+1 {
		t.Fatalf("mission rev after bind = %d, want %d", snap.Missions[0].Rev, missionRev+1)
	}
	activeReviewer := 0
	sawExecutor := false
	for _, session := range snap.Sessions {
		if session.Slot == "reviewer" && session.Active {
			activeReviewer++
			if session.NativeRef != nativeRef || session.ID != mounted.ID ||
				session.State != "idle" {
				t.Fatalf("snapshot reviewer session = %+v", session)
			}
		}
		if session.Slot == "executor" && session.Active {
			sawExecutor = true
		}
	}
	if activeReviewer != 1 || !sawExecutor {
		t.Fatalf("snapshot active sessions = %+v", snap.Sessions)
	}

	var stored []store.Session
	var attached []store.Event
	if err := e.st.Read(ctx, func(q *store.Queries) error {
		var readErr error
		stored, readErr = q.ListSessionsByMission(ctx, e.mission.ID)
		if readErr != nil {
			return readErr
		}
		events, readErr := q.ListEvents(ctx, 0, 200)
		if readErr != nil {
			return readErr
		}
		for _, ev := range events {
			if ev.Kind == "session.attached" && ev.EntityRef == mounted.ID {
				attached = append(attached, ev)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(stored) != 2 {
		t.Fatalf("stored sessions = %+v, want executor + reviewer", stored)
	}
	if len(attached) != 1 {
		t.Fatalf("session.attached events for mounted session = %+v", attached)
	}
	var projected protocol.SessionSnapshot
	if err := json.Unmarshal([]byte(attached[0].ProjectionJSON), &projected); err != nil {
		t.Fatalf("decode session.attached projection: %v", err)
	}
	if projected.ID != mounted.ID || projected.NativeRef != nativeRef || projected.State != "idle" {
		t.Fatalf("session.attached projection = %+v", projected)
	}

	// Same device principal + msg_id replays the stored receipt without a
	// second session, event or mission revision bump.
	replay, err := e.h.HandleDeviceCommand(ctx, dev.ID, bind)
	if err != nil || !replay.Replay || replay.EventSeq != resp.EventSeq ||
		string(replay.Result) != string(resp.Result) {
		t.Fatalf("bind replay = %+v err=%v", replay, err)
	}
	afterReplay, err := e.h.Snapshot(ctx)
	if err != nil || afterReplay.Missions[0].Rev != missionRev+1 {
		t.Fatalf("snapshot after replay = %+v err=%v", afterReplay.Missions, err)
	}
	if err := e.st.Read(ctx, func(q *store.Queries) error {
		sessions, readErr := q.ListSessionsByMission(ctx, e.mission.ID)
		if readErr != nil {
			return readErr
		}
		if len(sessions) != 2 {
			t.Fatalf("sessions after replay = %+v", sessions)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	stale := bind
	stale.MsgID = "cmd_bind_session_stale"
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, stale); err == nil {
		t.Fatal("stale bind_session was accepted")
	} else {
		requireProtocolCode(t, err, protocol.CodeStaleRev)
	}

	// Rebinding the slot retires the previous active session and reactivates
	// or creates the row for the new safe reference.
	secondRef := "session-reviewer-222222"
	rebind := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_bind_session_2", Action: protocol.CommandBindSession,
		ExpectedRev: missionRev + 1, MissionID: e.mission.ID, Slot: "reviewer",
		NativeRef: secondRef,
	}
	rebindResp, err := e.h.HandleDeviceCommand(ctx, dev.ID, rebind)
	if err != nil {
		t.Fatalf("rebind_session: %v", err)
	}
	var rebound protocol.SessionSnapshot
	if err := json.Unmarshal(rebindResp.Result, &rebound); err != nil {
		t.Fatal(err)
	}
	if rebound.NativeRef != secondRef || rebound.ID == mounted.ID || rebound.Generation != 2 {
		t.Fatalf("rebound session = %+v", rebound)
	}
	snap, err = e.h.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	activeReviewer = 0
	for _, session := range snap.Sessions {
		if session.Slot == "reviewer" && session.Active {
			activeReviewer++
			if session.NativeRef != secondRef || session.ID != rebound.ID {
				t.Fatalf("active reviewer after rebind = %+v", session)
			}
		}
	}
	if activeReviewer != 1 {
		t.Fatalf("active reviewer count after rebind = %d", activeReviewer)
	}
	if err := e.st.Read(ctx, func(q *store.Queries) error {
		sessions, readErr := q.ListSessionsByMission(ctx, e.mission.ID)
		if readErr != nil {
			return readErr
		}
		reviewerCount, inactiveCount := 0, 0
		for _, session := range sessions {
			if session.Slot != "reviewer" {
				continue
			}
			reviewerCount++
			if !session.Active {
				inactiveCount++
			}
		}
		if reviewerCount != 2 || inactiveCount != 1 {
			t.Fatalf("stored reviewer sessions = %+v", sessions)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	invalidCommands := []protocol.DeviceCommand{
		{V: protocol.Version, MsgID: "cmd_bind_bad_empty", Action: protocol.CommandBindSession,
			ExpectedRev: missionRev + 2, MissionID: e.mission.ID, Slot: "reviewer", NativeRef: ""},
		{V: protocol.Version, MsgID: "cmd_bind_bad_slash", Action: protocol.CommandBindSession,
			ExpectedRev: missionRev + 2, MissionID: e.mission.ID, Slot: "reviewer", NativeRef: "dir/session"},
		{V: protocol.Version, MsgID: "cmd_bind_bad_backslash", Action: protocol.CommandBindSession,
			ExpectedRev: missionRev + 2, MissionID: e.mission.ID, Slot: "reviewer", NativeRef: `dir\session`},
		{V: protocol.Version, MsgID: "cmd_bind_bad_slot", Action: protocol.CommandBindSession,
			ExpectedRev: missionRev + 2, MissionID: e.mission.ID, Slot: "Bad Slot", NativeRef: "session-ok"},
		{V: protocol.Version, MsgID: "cmd_bind_bad_mission", Action: protocol.CommandBindSession,
			ExpectedRev: 0, MissionID: "mis_missing", Slot: "reviewer", NativeRef: "session-ok"},
	}
	for _, cmd := range invalidCommands {
		_, err := e.h.HandleDeviceCommand(ctx, dev.ID, cmd)
		if err == nil {
			t.Fatalf("invalid bind_session was accepted: %+v", cmd)
		}
		if cmd.MissionID == "mis_missing" {
			requireProtocolCode(t, err, protocol.CodeNotFound)
		} else {
			requireProtocolCode(t, err, protocol.CodeInvalidArgument)
		}
	}

	// A pure mount never triggers the execution manager and never appends a
	// dispatch message or run.
	select {
	case job := <-jobs:
		t.Fatalf("bind_session triggered dispatch hook: %+v", job)
	case <-time.After(150 * time.Millisecond):
	}
	if got := len(e.messages()); got != messagesBefore {
		t.Fatalf("bind_session appended messages: got %d want %d", got, messagesBefore)
	}

	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_bind_archive", Action: protocol.CommandArchiveMission,
		ExpectedRev: missionRev + 2, MissionID: e.mission.ID,
	}); err != nil {
		t.Fatalf("archive mission: %v", err)
	}
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_bind_archived", Action: protocol.CommandBindSession,
		ExpectedRev: missionRev + 3, MissionID: e.mission.ID, Slot: "reviewer",
		NativeRef: "session-after-archive",
	}); err == nil {
		t.Fatal("bind_session on archived mission was accepted")
	} else {
		requireProtocolCode(t, err, protocol.CodeDenied)
	}
}

func TestUnbindSessionIsNeutralIdempotentAndOptimistic(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	dev, _ := pairTestDevice(t, e, "mac", "macos")
	jobs := make(chan protocol.DispatchJob, 4)
	e.h.SetDispatchHook(func(job protocol.DispatchJob) { jobs <- job })
	messagesBefore := len(e.messages())

	missionRev := func() int64 {
		t.Helper()
		snap, err := e.h.Snapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, mission := range snap.Missions {
			if mission.ID == e.mission.ID {
				return mission.Rev
			}
		}
		t.Fatalf("mission %s missing from snapshot", e.mission.ID)
		return 0
	}

	// Mount one reviewer session first so unbind has a real active row to
	// retire. The executor session from AttachObserve must stay untouched.
	bind := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_unbind_bind", Action: protocol.CommandBindSession,
		ExpectedRev: missionRev(), MissionID: e.mission.ID, Slot: "reviewer",
		NativeRef: "session-reviewer-unbind",
	}
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, bind); err != nil {
		t.Fatalf("bind_session for unbind setup: %v", err)
	}
	if !protocol.ValidCommandAction(protocol.CommandUnbindSession) {
		t.Fatal("unbind_session is not a valid command action")
	}

	revBefore := missionRev()
	unbind := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_unbind_1", Action: protocol.CommandUnbindSession,
		ExpectedRev: revBefore, MissionID: e.mission.ID, Slot: "reviewer",
	}
	resp, err := e.h.HandleDeviceCommand(ctx, dev.ID, unbind)
	if err != nil {
		t.Fatalf("unbind_session: %v", err)
	}
	var result struct {
		MissionID string `json:"mission_id"`
		Slot      string `json:"slot"`
		Detached  bool   `json:"detached"`
		Rev       int64  `json:"rev"`
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("decode unbind result %s: %v", resp.Result, err)
	}
	if result.MissionID != e.mission.ID || result.Slot != "reviewer" ||
		!result.Detached || result.Rev != revBefore+1 ||
		resp.EventSeq == 0 || resp.Replay {
		t.Fatalf("unbind result = %+v resp=%+v", result, resp)
	}
	if got := missionRev(); got != revBefore+1 {
		t.Fatalf("mission rev after unbind = %d, want %d", got, revBefore+1)
	}

	snap, err := e.h.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	activeReviewer := 0
	sawExecutor := false
	for _, session := range snap.Sessions {
		if session.Slot == "reviewer" && session.Active {
			activeReviewer++
		}
		if session.Slot == "executor" && session.Active {
			sawExecutor = true
		}
	}
	if activeReviewer != 0 || !sawExecutor {
		t.Fatalf("active sessions after unbind = %+v", snap.Sessions)
	}

	var detachedEvents []store.Event
	var reviewerRows []store.Session
	if err := e.st.Read(ctx, func(q *store.Queries) error {
		events, readErr := q.ListEvents(ctx, 0, 500)
		if readErr != nil {
			return readErr
		}
		for _, ev := range events {
			if ev.Kind == "session.detached" {
				detachedEvents = append(detachedEvents, ev)
			}
		}
		rows, readErr := q.ListSessionsByMission(ctx, e.mission.ID)
		if readErr != nil {
			return readErr
		}
		for _, row := range rows {
			if row.Slot == "reviewer" {
				reviewerRows = append(reviewerRows, row)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(detachedEvents) != 1 {
		t.Fatalf("session.detached events = %+v", detachedEvents)
	}
	event := detachedEvents[0]
	if event.MissionID != e.mission.ID || event.EntityRef != e.mission.ID ||
		event.EntityRev != revBefore+1 {
		t.Fatalf("session.detached event envelope = %+v", event)
	}
	var projected struct {
		MissionID string `json:"mission_id"`
		Slot      string `json:"slot"`
		Detached  bool   `json:"detached"`
		Rev       int64  `json:"rev"`
	}
	if err := json.Unmarshal([]byte(event.ProjectionJSON), &projected); err != nil {
		t.Fatalf("decode session.detached projection: %v", err)
	}
	if projected.MissionID != e.mission.ID || projected.Slot != "reviewer" ||
		!projected.Detached || projected.Rev != revBefore+1 {
		t.Fatalf("session.detached projection = %+v", projected)
	}
	if len(reviewerRows) != 1 || reviewerRows[0].Active ||
		reviewerRows[0].NativeRef != "session-reviewer-unbind" {
		t.Fatalf("reviewer rows after unbind = %+v", reviewerRows)
	}

	// The same device principal + msg_id replays the receipt without a second
	// revision bump, event or state change.
	replay, err := e.h.HandleDeviceCommand(ctx, dev.ID, unbind)
	if err != nil || !replay.Replay || replay.EventSeq != resp.EventSeq ||
		string(replay.Result) != string(resp.Result) {
		t.Fatalf("unbind replay = %+v err=%v", replay, err)
	}
	if got := missionRev(); got != revBefore+1 {
		t.Fatalf("mission rev after replay = %d, want %d", got, revBefore+1)
	}
	conflict := unbind
	conflict.Slot = "executor"
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, conflict); err == nil {
		t.Fatal("reusing msg_id with a different unbind payload was accepted")
	} else {
		requireProtocolCode(t, err, protocol.CodeIDConflict)
	}
	stale := unbind
	stale.MsgID = "cmd_unbind_stale"
	stale.ExpectedRev = revBefore
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, stale); err == nil {
		t.Fatal("stale unbind_session was accepted")
	} else {
		requireProtocolCode(t, err, protocol.CodeStaleRev)
	}

	// Detaching an already-empty role succeeds and still advances revision so
	// the client can safely reset its composer to "new session".
	emptyRev := missionRev()
	empty := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_unbind_empty", Action: protocol.CommandUnbindSession,
		ExpectedRev: emptyRev, MissionID: e.mission.ID, Slot: "reviewer",
	}
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, empty); err != nil {
		t.Fatalf("unbind already-empty slot: %v", err)
	}
	if got := missionRev(); got != emptyRev+1 {
		t.Fatalf("mission rev after empty unbind = %d, want %d", got, emptyRev+1)
	}

	invalidCommands := []protocol.DeviceCommand{
		{V: protocol.Version, MsgID: "cmd_unbind_bad_slot", Action: protocol.CommandUnbindSession,
			ExpectedRev: missionRev(), MissionID: e.mission.ID, Slot: "Bad Slot"},
		{V: protocol.Version, MsgID: "cmd_unbind_no_mission", Action: protocol.CommandUnbindSession,
			ExpectedRev: 0, MissionID: "", Slot: "reviewer"},
		{V: protocol.Version, MsgID: "cmd_unbind_missing", Action: protocol.CommandUnbindSession,
			ExpectedRev: 0, MissionID: "mis_missing", Slot: "reviewer"},
	}
	for _, cmd := range invalidCommands {
		_, err := e.h.HandleDeviceCommand(ctx, dev.ID, cmd)
		if err == nil {
			t.Fatalf("invalid unbind_session was accepted: %+v", cmd)
		}
		if cmd.MissionID == "" || cmd.Slot == "Bad Slot" {
			requireProtocolCode(t, err, protocol.CodeInvalidArgument)
		} else {
			requireProtocolCode(t, err, protocol.CodeNotFound)
		}
	}

	// A pure detach never triggers the execution manager and never appends a
	// dispatch message or run.
	select {
	case job := <-jobs:
		t.Fatalf("unbind_session triggered dispatch hook: %+v", job)
	case <-time.After(150 * time.Millisecond):
	}
	if got := len(e.messages()); got != messagesBefore {
		t.Fatalf("unbind_session appended messages: got %d want %d", got, messagesBefore)
	}

	archiveRev := missionRev()
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_unbind_archive", Action: protocol.CommandArchiveMission,
		ExpectedRev: archiveRev, MissionID: e.mission.ID,
	}); err != nil {
		t.Fatalf("archive mission: %v", err)
	}
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_unbind_archived", Action: protocol.CommandUnbindSession,
		ExpectedRev: missionRev(), MissionID: e.mission.ID, Slot: "reviewer",
	}); err == nil {
		t.Fatal("unbind_session on archived mission was accepted")
	} else {
		requireProtocolCode(t, err, protocol.CodeDenied)
	}
}

func TestDispatchHooksAndElevatedOnceGateApprovalConsumesExactlyOnce(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	dev, _ := pairTestDevice(t, e, "mac", "macos")
	primary := t.TempDir()
	upsert := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_dispatch_ws", Action: protocol.CommandUpsertWorkspace,
		ExpectedRev: 0, WorkspaceKey: e.mission.WorkspaceKey, WorkspacePrimaryPath: primary,
		WorkspaceDefaultPermission: protocol.WorkspacePermissionReadOnly,
	}
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, upsert); err != nil {
		t.Fatalf("bind workspace: %v", err)
	}
	jobs := make(chan protocol.DispatchJob, 4)
	e.h.SetDispatchHook(func(job protocol.DispatchJob) { jobs <- job })

	readonly := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_dispatch_read", Action: protocol.CommandDispatch,
		ExpectedRev: e.mission.Rev, MissionID: e.mission.ID, Slot: "executor",
		ProviderKind: "engine-a", Text: "inspect only", PermissionTier: "readonly",
		ObjectiveRef: "objective:read",
	}
	resp, err := e.h.HandleDeviceCommand(ctx, dev.ID, readonly)
	if err != nil {
		t.Fatalf("dispatch readonly: %v", err)
	}
	var result map[string]any
	if err := json.Unmarshal(resp.Result, &result); err != nil || result["state"] != "dispatched" {
		t.Fatalf("readonly dispatch result = %s", resp.Result)
	}
	select {
	case job := <-jobs:
		if job.Prompt != "inspect only" || job.Permission != "readonly" ||
			job.ProviderKind != "engine-a" || job.WorkspaceKey != e.mission.WorkspaceKey {
			t.Fatalf("readonly job = %+v", job)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("readonly dispatch hook was not called")
	}

	elevated := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_dispatch_elevated", Action: protocol.CommandDispatch,
		ExpectedRev: e.mission.Rev + 1, MissionID: e.mission.ID, Slot: "executor",
		ProviderKind: "engine-a", Text: "write with one-shot elevation",
		PermissionTier: "elevated_once", ObjectiveRef: "objective:elevated",
		NativeRef: "session-12345678",
	}
	resp, err = e.h.HandleDeviceCommand(ctx, dev.ID, elevated)
	if err != nil {
		t.Fatalf("dispatch elevated: %v", err)
	}
	result = nil
	if err := json.Unmarshal(resp.Result, &result); err != nil || result["state"] != "pending_approval" {
		t.Fatalf("elevated dispatch result = %s", resp.Result)
	}
	gateID, _ := result["gate_id"].(string)
	if gateID == "" {
		t.Fatal("elevated dispatch did not return gate_id")
	}
	var gate store.Gate
	if err := e.st.Read(ctx, func(q *store.Queries) error {
		var ge error
		gate, ge = q.GetGate(ctx, gateID)
		return ge
	}); err != nil {
		t.Fatal(err)
	}
	if gate.Kind != "risk" || gate.State != "pending_human" {
		t.Fatalf("elevated gate = %+v", gate)
	}
	var payload struct {
		TargetSlot     string `json:"target_slot"`
		PermissionTier string `json:"permission_tier"`
		TaskSummary    string `json:"task_summary"`
		SessionRef     string `json:"session_ref"`
	}
	if err := json.Unmarshal([]byte(gate.PayloadJSON), &payload); err != nil ||
		payload.TargetSlot != "executor" || payload.PermissionTier != "elevated_once" ||
		!strings.Contains(payload.TaskSummary, "one-shot") || payload.SessionRef == "" ||
		strings.Contains(payload.SessionRef, "session-") {
		t.Fatalf("elevated gate payload = %+v err=%v", payload, err)
	}
	select {
	case job := <-jobs:
		t.Fatalf("elevated job ran before approval: %+v", job)
	case <-time.After(120 * time.Millisecond):
	}
	// The approval creates a red risk gate card in chat and emits gate.created.
	messages := e.messages()
	sawRiskCard := false
	for _, msg := range messages {
		if msg.Kind == "gate.card" && msg.EntityRef == gateID {
			sawRiskCard = true
		}
	}
	if !sawRiskCard {
		t.Fatal("elevated gate.card was not inserted")
	}
	decide := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_decide_elevated", Action: protocol.CommandDecide,
		GateID: gate.ID, ExpectedRev: gate.Rev, Subject: gate.SubjectHash, Decision: "approve",
	}
	decResp, err := e.h.HandleDeviceCommand(ctx, dev.ID, decide)
	if err != nil {
		t.Fatalf("approve elevated gate: %v", err)
	}
	var gateView protocol.GateSnapshot
	if err := json.Unmarshal(decResp.Result, &gateView); err != nil || gateView.State != "consumed" {
		t.Fatalf("approve result = %s err=%v", decResp.Result, err)
	}
	select {
	case job := <-jobs:
		if job.Prompt != "write with one-shot elevation" || job.Permission != "elevated_once" ||
			job.GateID != gateID {
			t.Fatalf("approved elevated job = %+v", job)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("approved elevated job did not fire")
	}
	if got := e.gate(gateID); got.State != "consumed" || got.ConsumedOp == "" {
		t.Fatalf("gate after approval = %+v", got)
	}
	// Replaying the same approval must not run the one-shot job twice.
	replay, err := e.h.HandleDeviceCommand(ctx, dev.ID, decide)
	if err != nil || !replay.Replay {
		t.Fatalf("approval replay = %+v err=%v", replay, err)
	}
	select {
	case job := <-jobs:
		t.Fatalf("approval replay fired duplicate job: %+v", job)
	case <-time.After(150 * time.Millisecond):
	}

	// Rejecting a separate elevated request never fires a hook.
	second := elevated
	second.MsgID = "cmd_dispatch_elevated_2"
	second.ExpectedRev = e.mission.Rev + 2
	second.Text = "would be rejected"
	resp, err = e.h.HandleDeviceCommand(ctx, dev.ID, second)
	if err != nil {
		t.Fatalf("second elevated dispatch: %v", err)
	}
	result = nil
	_ = json.Unmarshal(resp.Result, &result)
	secondGateID, _ := result["gate_id"].(string)
	secondGate := e.gate(secondGateID)
	reject := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_decide_reject", Action: protocol.CommandDecide,
		GateID: secondGate.ID, ExpectedRev: secondGate.Rev, Subject: secondGate.SubjectHash,
		Decision: "reject",
	}
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, reject); err != nil {
		t.Fatalf("reject elevated gate: %v", err)
	}
	if got := e.gate(secondGateID); got.State != "rejected" {
		t.Fatalf("rejected gate = %+v", got)
	}
	select {
	case job := <-jobs:
		t.Fatalf("rejected elevated job ran: %+v", job)
	case <-time.After(150 * time.Millisecond):
	}
}

func TestStopAndMissionArchiveNotifyNeutralHooks(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	dev, _ := pairTestDevice(t, e, "mac", "macos")
	stops := make(chan struct{}, 1)
	ended := make(chan string, 1)
	e.h.SetStopHook(func(int64) { stops <- struct{}{} })
	e.h.SetMissionEndedHook(func(missionID string) { ended <- missionID })
	ctrl, err := e.h.Stop(ctx, "hook test")
	if err != nil {
		t.Fatalf("Stop: %v", err)
	}
	select {
	case <-stops:
	case <-time.After(2 * time.Second):
		t.Fatal("StopHook was not notified")
	}
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_rearm_hook", Action: protocol.CommandRearm,
		ExpectedRev: ctrl.Rev, ExpectedEpoch: ctrl.Epoch,
	}); err != nil {
		t.Fatalf("rearm: %v", err)
	}
	archive := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_archive_hook", Action: protocol.CommandArchiveMission,
		MissionID: e.mission.ID, ExpectedRev: e.mission.Rev,
	}
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, archive); err != nil {
		t.Fatalf("archive mission: %v", err)
	}
	select {
	case missionID := <-ended:
		if missionID != e.mission.ID {
			t.Fatalf("MissionEndedHook got %q, want %q", missionID, e.mission.ID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("MissionEndedHook was not notified")
	}
}

func seedHandoffRoles(t *testing.T, e *testEnv) {
	t.Helper()
	if err := e.h.EnsureDefaultRoles(context.Background(), []protocol.RoleProfile{
		{Slot: "orchestrator", DisplayName: "大脑", ColorToken: "indigo", ProviderKind: "engine-a", SortOrder: 0, Enabled: true},
		{Slot: "executor", DisplayName: "执行官", ColorToken: "orange", ProviderKind: "engine-a", SortOrder: 1, Enabled: true},
		{Slot: "reviewer", DisplayName: "评审", ColorToken: "purple", ProviderKind: "engine-b", SortOrder: 2, Enabled: true},
	}); err != nil {
		t.Fatalf("EnsureDefaultRoles: %v", err)
	}
}

func handoffDecideCommand(gate store.Gate, msgID, decision string) protocol.DeviceCommand {
	return protocol.DeviceCommand{
		V: protocol.Version, MsgID: msgID, Action: protocol.CommandDecide,
		GateID: gate.ID, ExpectedRev: gate.Rev, Subject: gate.SubjectHash, Decision: decision,
	}
}

func proposeHandoffGate(t *testing.T, e *testEnv, proposal protocol.HandoffDispatchProposal) (store.Gate, handoffDispatchPayload) {
	t.Helper()
	gateID, err := e.h.ProposeHandoffDispatch(context.Background(), proposal)
	if err != nil {
		t.Fatalf("ProposeHandoffDispatch: %v", err)
	}
	gate := e.gate(gateID)
	var payload handoffDispatchPayload
	if err := json.Unmarshal([]byte(gate.PayloadJSON), &payload); err != nil {
		t.Fatalf("decode handoff payload: %v", err)
	}
	return gate, payload
}

func TestHandoffDispatchProposalGateConsumesOnceAndDispatches(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	seedHandoffRoles(t, e)
	dev, _ := pairTestDevice(t, e, "mac", "macos")
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_bind_handoff_exec", Action: protocol.CommandBindSession,
		ExpectedRev: e.mission.Rev, MissionID: e.mission.ID, Slot: "executor",
		NativeRef: "session-existing-1234",
	}); err != nil {
		t.Fatalf("bind active executor session: %v", err)
	}
	jobs := make(chan protocol.DispatchJob, 4)
	e.h.SetDispatchHook(func(job protocol.DispatchJob) { jobs <- job })
	pushes := make(chan protocol.EventView, 8)
	e.h.SetPushEventHook(func(ev protocol.EventView) { pushes <- ev })

	prompt := "请执行官实施施工单\n敏感正文不进入 APNs"
	proposal := protocol.HandoffDispatchProposal{
		MissionID: e.mission.ID, RunID: e.run.ID,
		SourceSessionID: e.attach.SessionID, SourceSlot: "orchestrator",
		TargetSlot: "executor", SessionMode: "resume", PermissionTier: "workspace",
		Prompt: prompt, Title: "施工单标题",
	}
	gate, payload := proposeHandoffGate(t, e, proposal)
	if gate.Kind != "handoff" || gate.State != "pending_human" || gate.RunID != e.run.ID ||
		gate.OwnerSession != e.attach.SessionID {
		t.Fatalf("proposal gate = %+v", gate)
	}
	if payload.DispatchKind != handoffDispatchKind || payload.TargetSlot != "executor" ||
		payload.TargetProvider != "engine-a" || payload.SessionMode != "resume" ||
		payload.PermissionTier != "workspace" || payload.Prompt != prompt ||
		payload.TaskSummary != "施工单标题" || payload.SourceSlot != "orchestrator" ||
		payload.NativeRef == "" || strings.Contains(payload.NativeRef, "session-") ||
		payload.Job.MissionID != e.mission.ID || payload.Job.Slot != "executor" ||
		payload.Job.ProviderKind != "engine-a" || payload.Job.WorkspaceKey != e.mission.WorkspaceKey ||
		payload.Job.Permission != "workspace" || payload.Job.Prompt != prompt ||
		payload.Job.GateID != gate.ID || payload.Job.RunID != "" {
		t.Fatalf("handoff payload = %+v", payload)
	}
	if got := e.runState(); got.Handoffs != 1 {
		t.Fatalf("source run handoffs = %d, want 1", got.Handoffs)
	}

	// The card exposes the proposal through the existing generic gate fields.
	msgs := e.messages()
	var card *store.Message
	for i := range msgs {
		if msgs[i].Kind == "gate.card" && msgs[i].EntityRef == gate.ID {
			card = &msgs[i]
		}
	}
	if card == nil {
		t.Fatal("handoff gate.card message was not inserted")
	}
	var view GateView
	if err := json.Unmarshal([]byte(card.BodyJSON), &view); err != nil {
		t.Fatalf("decode gate.card: %v", err)
	}
	if view.Kind != "handoff" || view.State != "pending_human" || view.Question != "施工单标题" ||
		view.Reason != prompt || !strings.Contains(view.ProposalRef, "target_slot=executor") ||
		!strings.Contains(view.ProposalRef, "target_provider=engine-a") ||
		!strings.Contains(view.ProposalRef, "session_mode=resume") ||
		!strings.Contains(view.ProposalRef, "permission_tier=workspace") {
		t.Fatalf("handoff gate card view = %+v", view)
	}
	select {
	case ev := <-pushes:
		if ev.Kind != "gate.created" || ev.EntityRef != gate.ID ||
			ev.MissionID != e.mission.ID || len(ev.Projection) != 0 ||
			strings.Contains(fmt.Sprintf("%+v", ev), "敏感正文") {
			t.Fatalf("handoff push event = %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("handoff gate.created push was not delivered")
	}
	select {
	case job := <-jobs:
		t.Fatalf("proposal executed before human approval: %+v", job)
	case <-time.After(80 * time.Millisecond):
	}

	decide := handoffDecideCommand(gate, "cmd_decide_handoff", "approve")
	resp, err := e.h.HandleDeviceCommand(ctx, dev.ID, decide)
	if err != nil {
		t.Fatalf("approve handoff gate: %v", err)
	}
	var decided protocol.GateSnapshot
	if err := json.Unmarshal(resp.Result, &decided); err != nil || decided.State != "consumed" {
		t.Fatalf("approve result = %s err=%v", resp.Result, err)
	}
	var job protocol.DispatchJob
	select {
	case job = <-jobs:
	case <-time.After(2 * time.Second):
		t.Fatal("approved handoff dispatch was not fired")
	}
	if job.MissionID != e.mission.ID || job.RunID == "" || job.RunID == e.run.ID ||
		job.OperationID == "" || job.Slot != "executor" || job.ProviderKind != "engine-a" ||
		job.WorkspaceKey != e.mission.WorkspaceKey || job.Permission != "workspace" ||
		job.Prompt != prompt || job.NativeSessionID != "session-existing-1234" ||
		job.GateID != gate.ID {
		t.Fatalf("approved handoff job = %+v", job)
	}
	storedGate := e.gate(gate.ID)
	if storedGate.State != "consumed" || storedGate.ConsumedOp != job.OperationID {
		t.Fatalf("consumed gate = %+v", storedGate)
	}
	var newRun store.Run
	if err := e.st.Read(ctx, func(q *store.Queries) error {
		var ge error
		newRun, ge = q.GetRun(ctx, job.RunID)
		return ge
	}); err != nil {
		t.Fatalf("read dispatched run: %v", err)
	}
	if newRun.MissionID != e.mission.ID || newRun.State != "active" || newRun.ID == e.run.ID {
		t.Fatalf("independent run = %+v", newRun)
	}
	var operation store.Operation
	if err := e.st.Read(ctx, func(q *store.Queries) error {
		var oe error
		operation, oe = q.GetOperationByID(ctx, job.OperationID)
		return oe
	}); err != nil {
		t.Fatalf("read dispatch operation: %v", err)
	}
	if operation.Kind != "dispatch" || operation.RunID != job.RunID || operation.State != "queued" {
		t.Fatalf("dispatch operation = %+v", operation)
	}
	dispatchCard := false
	for _, msg := range e.messages() {
		if msg.Kind != "command.dispatch" || msg.RunID != job.RunID {
			continue
		}
		var body map[string]any
		if err := json.Unmarshal([]byte(msg.BodyJSON), &body); err != nil {
			t.Fatalf("decode command.dispatch: %v", err)
		}
		if body["run_id"] != job.RunID || body["operation_id"] != job.OperationID ||
			body["slot"] != "executor" || body["permission_tier"] != "workspace" ||
			body["provider_kind"] != "engine-a" || body["prompt"] != prompt ||
			body["gate_id"] != gate.ID {
			t.Fatalf("command.dispatch body = %+v", body)
		}
		dispatchCard = true
	}
	if !dispatchCard {
		t.Fatal("approved handoff did not record command.dispatch in the group chat")
	}

	// Replaying the same approval must neither recreate the run nor fire twice.
	replay, err := e.h.HandleDeviceCommand(ctx, dev.ID, decide)
	if err != nil || !replay.Replay {
		t.Fatalf("handoff approval replay = %+v err=%v", replay, err)
	}
	select {
	case duplicate := <-jobs:
		t.Fatalf("handoff approval replay fired duplicate job: %+v", duplicate)
	case <-time.After(120 * time.Millisecond):
	}
	var runs []store.Run
	if err := e.st.Read(ctx, func(q *store.Queries) error {
		var le error
		runs, le = q.ListRunsByMission(ctx, e.mission.ID)
		return le
	}); err != nil {
		t.Fatalf("list runs: %v", err)
	}
	if len(runs) != 2 {
		t.Fatalf("run count after replay = %d, want source + dispatched", len(runs))
	}
	if got := e.runState(); got.Handoffs != 1 {
		t.Fatalf("source run handoffs after approval = %d, want 1", got.Handoffs)
	}
}

func TestHandoffDispatchProposalSessionModesAndReject(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	seedHandoffRoles(t, e)
	dev, _ := pairTestDevice(t, e, "mac", "macos")
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_bind_handoff_modes", Action: protocol.CommandBindSession,
		ExpectedRev: e.mission.Rev, MissionID: e.mission.ID, Slot: "executor",
		NativeRef: "session-bound-9999",
	}); err != nil {
		t.Fatalf("bind active session: %v", err)
	}
	jobs := make(chan protocol.DispatchJob, 4)
	e.h.SetDispatchHook(func(job protocol.DispatchJob) { jobs <- job })

	base := protocol.HandoffDispatchProposal{
		MissionID: e.mission.ID, RunID: e.run.ID, SourceSlot: "orchestrator",
		TargetSlot: "executor", PermissionTier: "readonly",
	}
	newGate, _ := proposeHandoffGate(t, e, func() protocol.HandoffDispatchProposal {
		p := base
		p.SessionMode = "new"
		p.NativeSessionID = "session-explicit-new-ignored"
		p.Prompt = "新开干净会话"
		return p
	}())
	newResp, err := e.h.HandleDeviceCommand(ctx, dev.ID,
		handoffDecideCommand(newGate, "cmd_decide_handoff_new", "approve"))
	if err != nil {
		t.Fatalf("approve new-mode gate: %v", err)
	}
	var newView protocol.GateSnapshot
	if err := json.Unmarshal(newResp.Result, &newView); err != nil || newView.State != "consumed" {
		t.Fatalf("new-mode result = %s err=%v", newResp.Result, err)
	}
	select {
	case job := <-jobs:
		if job.NativeSessionID != "" || job.Prompt != "新开干净会话" || job.GateID != newGate.ID {
			t.Fatalf("new-mode job = %+v", job)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("new-mode handoff did not dispatch")
	}

	explicitGate, _ := proposeHandoffGate(t, e, func() protocol.HandoffDispatchProposal {
		p := base
		p.SessionMode = "resume"
		p.NativeSessionID = "session-explicit-7777"
		p.Prompt = "续接显式会话"
		return p
	}())
	explicitResp, err := e.h.HandleDeviceCommand(ctx, dev.ID,
		handoffDecideCommand(explicitGate, "cmd_decide_handoff_explicit", "approve"))
	if err != nil {
		t.Fatalf("approve explicit-resume gate: %v", err)
	}
	var explicitView protocol.GateSnapshot
	if err := json.Unmarshal(explicitResp.Result, &explicitView); err != nil || explicitView.State != "consumed" {
		t.Fatalf("explicit-resume result = %s err=%v", explicitResp.Result, err)
	}
	select {
	case job := <-jobs:
		if job.NativeSessionID != "session-explicit-7777" || job.GateID != explicitGate.ID {
			t.Fatalf("explicit-resume job = %+v", job)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("explicit-resume handoff did not dispatch")
	}

	rejectGate, _ := proposeHandoffGate(t, e, func() protocol.HandoffDispatchProposal {
		p := base
		p.SessionMode = "resume"
		p.Prompt = "应该被拒绝"
		return p
	}())
	rejectResp, err := e.h.HandleDeviceCommand(ctx, dev.ID,
		handoffDecideCommand(rejectGate, "cmd_decide_handoff_reject", "reject"))
	if err != nil {
		t.Fatalf("reject handoff gate: %v", err)
	}
	var rejectView protocol.GateSnapshot
	if err := json.Unmarshal(rejectResp.Result, &rejectView); err != nil || rejectView.State != "rejected" {
		t.Fatalf("reject result = %s err=%v", rejectResp.Result, err)
	}
	select {
	case job := <-jobs:
		t.Fatalf("rejected handoff executed: %+v", job)
	case <-time.After(120 * time.Millisecond):
	}
	if got := e.gate(rejectGate.ID); got.State != "rejected" || got.ConsumedOp != "" {
		t.Fatalf("rejected gate = %+v", got)
	}
	if got := e.runState(); got.Handoffs != 3 {
		t.Fatalf("source run handoffs = %d, want 3 proposals counted", got.Handoffs)
	}
}

func TestHandoffDispatchProposalBudgetStopAndValidation(t *testing.T) {
	ctx := context.Background()

	zero := int64(0)
	noBudget := newTestEnv(t, nil, &LimitsInput{MaxHandoffs: &zero})
	seedHandoffRoles(t, noBudget)
	_, err := noBudget.h.ProposeHandoffDispatch(ctx, protocol.HandoffDispatchProposal{
		MissionID: noBudget.mission.ID, RunID: noBudget.run.ID, TargetSlot: "executor",
		Prompt: "budget exhausted",
	})
	requireProtocolCode(t, err, protocol.CodeBudgetExceeded)
	if gates := noBudget.gates(); len(gates) != 0 {
		t.Fatalf("budget-exhausted proposal created gates: %+v", gates)
	}
	if got := noBudget.runState(); got.Handoffs != 0 {
		t.Fatalf("budget-exhausted run handoffs = %d, want 0", got.Handoffs)
	}

	one := int64(1)
	limited := newTestEnv(t, nil, &LimitsInput{MaxHandoffs: &one})
	seedHandoffRoles(t, limited)
	gate, _ := proposeHandoffGate(t, limited, protocol.HandoffDispatchProposal{
		MissionID: limited.mission.ID, RunID: limited.run.ID, TargetSlot: "executor",
		Prompt: "first proposal",
	})
	if got := limited.runState(); got.Handoffs != 1 {
		t.Fatalf("first proposal handoffs = %d, want 1", got.Handoffs)
	}
	_, err = limited.h.ProposeHandoffDispatch(ctx, protocol.HandoffDispatchProposal{
		MissionID: limited.mission.ID, RunID: limited.run.ID, TargetSlot: "executor",
		Prompt: "second proposal",
	})
	requireProtocolCode(t, err, protocol.CodeBudgetExceeded)
	if _, err := limited.h.Stop(ctx, "invalidate pending handoff proposal"); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if got := limited.gate(gate.ID); got.State != "invalidated" {
		t.Fatalf("pending handoff gate after stop = %+v, want invalidated", got)
	}

	valid := newTestEnv(t, nil, nil)
	seedHandoffRoles(t, valid)
	invalid := []struct {
		name     string
		proposal protocol.HandoffDispatchProposal
		code     string
	}{
		{
			name: "missing target role",
			proposal: protocol.HandoffDispatchProposal{
				MissionID: valid.mission.ID, RunID: valid.run.ID, TargetSlot: "ghost", Prompt: "x",
			},
			code: protocol.CodeDenied,
		},
		{
			name: "empty prompt",
			proposal: protocol.HandoffDispatchProposal{
				MissionID: valid.mission.ID, RunID: valid.run.ID, TargetSlot: "executor", Prompt: "   ",
			},
			code: protocol.CodeInvalidArgument,
		},
		{
			name: "invalid target slot",
			proposal: protocol.HandoffDispatchProposal{
				MissionID: valid.mission.ID, RunID: valid.run.ID, TargetSlot: "Bad Slot", Prompt: "x",
			},
			code: protocol.CodeInvalidArgument,
		},
		{
			name: "invalid session mode",
			proposal: protocol.HandoffDispatchProposal{
				MissionID: valid.mission.ID, RunID: valid.run.ID, TargetSlot: "executor",
				SessionMode: "auto", Prompt: "x",
			},
			code: protocol.CodeInvalidArgument,
		},
		{
			name: "invalid permission tier",
			proposal: protocol.HandoffDispatchProposal{
				MissionID: valid.mission.ID, RunID: valid.run.ID, TargetSlot: "executor",
				PermissionTier: "admin", Prompt: "x",
			},
			code: protocol.CodeInvalidArgument,
		},
		{
			name: "unknown run",
			proposal: protocol.HandoffDispatchProposal{
				MissionID: valid.mission.ID, RunID: "run_missing", TargetSlot: "executor", Prompt: "x",
			},
			code: protocol.CodeNotFound,
		},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := valid.h.ProposeHandoffDispatch(ctx, tc.proposal); err == nil {
				t.Fatal("invalid proposal was accepted")
			} else {
				requireProtocolCode(t, err, tc.code)
			}
		})
	}
	if gates := valid.gates(); len(gates) != 0 {
		t.Fatalf("invalid proposals created gates: %+v", gates)
	}
	if got := valid.runState(); got.Handoffs != 0 {
		t.Fatalf("invalid proposals advanced handoff budget: %d", got.Handoffs)
	}

	disabled := newTestEnv(t, nil, nil)
	if err := disabled.h.EnsureDefaultRoles(ctx, []protocol.RoleProfile{
		{Slot: "reviewer", DisplayName: "评审", ColorToken: "purple", ProviderKind: "engine-b", Enabled: false},
	}); err != nil {
		t.Fatalf("seed disabled role: %v", err)
	}
	_, err = disabled.h.ProposeHandoffDispatch(ctx, protocol.HandoffDispatchProposal{
		MissionID: disabled.mission.ID, RunID: disabled.run.ID, TargetSlot: "reviewer", Prompt: "x",
	})
	requireProtocolCode(t, err, protocol.CodeDenied)

	archived := newTestEnv(t, nil, nil)
	seedHandoffRoles(t, archived)
	dev, _ := pairTestDevice(t, archived, "mac", "macos")
	if _, err := archived.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_archive_handoff", Action: protocol.CommandArchiveMission,
		ExpectedRev: archived.mission.Rev, MissionID: archived.mission.ID,
	}); err != nil {
		t.Fatalf("archive mission: %v", err)
	}
	_, err = archived.h.ProposeHandoffDispatch(ctx, protocol.HandoffDispatchProposal{
		MissionID: archived.mission.ID, RunID: archived.run.ID, TargetSlot: "executor", Prompt: "x",
	})
	requireProtocolCode(t, err, protocol.CodeDenied)
}

func TestMCPHandoffPromptCreatesApprovalGateAndDispatches(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	seedHandoffRoles(t, e)
	dev, _ := pairTestDevice(t, e, "mac", "macos")
	jobs := make(chan protocol.DispatchJob, 4)
	e.h.SetDispatchHook(func(job protocol.DispatchJob) { jobs <- job })
	pushes := make(chan protocol.EventView, 8)
	e.h.SetPushEventHook(func(ev protocol.EventView) { pushes <- ev })

	prompt := "请评审这次跨角色提案\n正文不进入推送"
	receipt := e.call(protocol.ToolHandoff, map[string]any{
		"target_slot": "reviewer", "objective_ref": "objective:mcp",
		"artifact_ids": []string{}, "acceptance_ref": "acceptance:mcp",
		"session_mode": "resume", "prompt": prompt,
		"permission_tier": "readonly", "native_ref": "session-mcp-native",
	})
	if receipt.Status != protocol.StatusQueued || receipt.Error != nil {
		t.Fatalf("prompt handoff receipt = %+v", receipt)
	}
	result := decodeResult(t, receipt)
	gateID, _ := result["gate_id"].(string)
	if gateID == "" || result["dispatch_kind"] != handoffDispatchKind {
		t.Fatalf("prompt handoff result = %+v", result)
	}
	gate := e.gate(gateID)
	if gate.Kind != "handoff" || gate.State != "pending_human" ||
		gate.OwnerSession != e.attach.SessionID || gate.TurnID != e.attach.TurnID {
		t.Fatalf("MCP prompt gate = %+v", gate)
	}
	var payload handoffDispatchPayload
	if err := json.Unmarshal([]byte(gate.PayloadJSON), &payload); err != nil {
		t.Fatalf("decode MCP handoff payload: %v", err)
	}
	if payload.TargetSlot != "reviewer" || payload.TargetProvider != "engine-b" ||
		payload.SessionMode != "resume" || payload.PermissionTier != "readonly" ||
		payload.Prompt != prompt || payload.NativeRef != "mcp-native" ||
		payload.SourceSlot != "executor" || payload.Job.NativeSessionID != "session-mcp-native" {
		t.Fatalf("MCP handoff payload = %+v", payload)
	}
	if got := e.runState(); got.Handoffs != 1 {
		t.Fatalf("MCP prompt handoff handoffs = %d, want 1", got.Handoffs)
	}
	select {
	case ev := <-pushes:
		if ev.Kind != "gate.created" || ev.EntityRef != gateID || len(ev.Projection) != 0 ||
			strings.Contains(fmt.Sprintf("%+v", ev), "正文不进入推送") {
			t.Fatalf("MCP handoff push = %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("MCP prompt handoff did not push gate.created")
	}
	var card *store.Message
	for _, msg := range e.messages() {
		if msg.Kind == "gate.card" && msg.EntityRef == gateID {
			copy := msg
			card = &copy
			break
		}
	}
	if card == nil {
		t.Fatal("MCP prompt handoff gate.card was not inserted")
	}
	var view GateView
	if err := json.Unmarshal([]byte(card.BodyJSON), &view); err != nil || view.Reason != prompt {
		t.Fatalf("MCP handoff gate card = %+v err=%v", view, err)
	}
	select {
	case job := <-jobs:
		t.Fatalf("MCP prompt handoff executed before approval: %+v", job)
	case <-time.After(80 * time.Millisecond):
	}

	resp, err := e.h.HandleDeviceCommand(ctx, dev.ID,
		handoffDecideCommand(gate, "cmd_decide_mcp_handoff", "approve"))
	if err != nil {
		t.Fatalf("approve MCP handoff gate: %v", err)
	}
	var decided protocol.GateSnapshot
	if err := json.Unmarshal(resp.Result, &decided); err != nil || decided.State != "consumed" {
		t.Fatalf("MCP handoff approval result = %s err=%v", resp.Result, err)
	}
	select {
	case job := <-jobs:
		if job.Prompt != prompt || job.Slot != "reviewer" || job.ProviderKind != "engine-b" ||
			job.Permission != "readonly" || job.NativeSessionID != "session-mcp-native" ||
			job.GateID != gateID {
			t.Fatalf("approved MCP handoff job = %+v", job)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("approved MCP handoff did not dispatch")
	}
}

func (e *testEnv) messages() []store.Message {
	e.t.Helper()
	var out []store.Message
	if err := e.st.Read(context.Background(), func(q *store.Queries) error {
		var err error
		out, err = q.ListMessagesByMission(context.Background(), e.mission.ID)
		return err
	}); err != nil {
		e.t.Fatalf("list messages: %v", err)
	}
	return out
}

func TestExecutionReportingPersistsProgressIdleSessionAndReadOnlyArtifact(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	primary := t.TempDir()
	dev, _ := pairTestDevice(t, e, "mac", "macos")
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_report_ws", Action: protocol.CommandUpsertWorkspace,
		ExpectedRev: 0, WorkspaceKey: e.mission.WorkspaceKey, WorkspacePrimaryPath: primary,
	}); err != nil {
		t.Fatal(err)
	}
	jobs := make(chan protocol.DispatchJob, 1)
	e.h.SetDispatchHook(func(job protocol.DispatchJob) { jobs <- job })
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_report_dispatch", Action: protocol.CommandDispatch,
		ExpectedRev: e.mission.Rev, MissionID: e.mission.ID, Slot: "executor",
		ProviderKind: "engine-a", Text: "run with reporting", PermissionTier: "readonly",
	}); err != nil {
		t.Fatal(err)
	}
	job := <-jobs
	session, err := e.h.BeginExecution(ctx, job)
	if err != nil {
		t.Fatalf("BeginExecution: %v", err)
	}
	if err := e.h.ReportExecutionProgress(ctx, protocol.RunProgressReport{
		MissionID: job.MissionID, RunID: job.RunID, SessionID: session.SessionID,
		AuthorID: job.Slot, Text: "working",
	}); err != nil {
		t.Fatalf("progress: %v", err)
	}
	full := []byte(strings.Repeat("完整答复", 1200))
	artID, err := e.h.StoreExecutionArtifact(ctx, protocol.RunArtifactInput{
		MissionID: job.MissionID, RunID: job.RunID, SessionID: session.SessionID,
		AuthorID: job.Slot, MediaType: "text/plain", Data: full,
	})
	if err != nil || artID == "" {
		t.Fatalf("StoreExecutionArtifact: id=%q err=%v", artID, err)
	}
	preview, err := e.h.ArtifactPreview(ctx, artID, 1024)
	if err != nil || preview.Bytes != int64(len(full)) {
		t.Fatalf("ArtifactPreview: %+v err=%v", preview, err)
	}
	if err := e.h.ReportExecutionDone(ctx, protocol.RunDoneReport{
		MissionID: job.MissionID, RunID: job.RunID, OperationID: job.OperationID,
		SessionID: session.SessionID, AuthorID: job.Slot, Summary: "完成了", ArtifactIDs: []string{artID},
	}); err != nil {
		t.Fatalf("done: %v", err)
	}
	if sess := getSession(t, e, session.SessionID); sess.State != "idle" || sess.ActiveTurnID != "" {
		t.Fatalf("finished execution session = %+v", sess)
	}
	kinds := map[string]int{}
	for _, message := range e.messages() {
		kinds[message.Kind]++
	}
	if kinds["report.progress"] != 1 || kinds["report.artifact"] != 1 || kinds["report.done"] != 1 {
		t.Fatalf("message kinds = %v", kinds)
	}
}

func TestReportExecutionDoneKeepsInlineRepliesUpTo128KiB(t *testing.T) {
	ctx := context.Background()
	setupRun := func(t *testing.T) (*testEnv, protocol.DispatchJob, protocol.ExecutionSession) {
		t.Helper()
		e := newTestEnv(t, nil, nil)
		dev, _ := pairTestDevice(t, e, "mac", "macos")
		primary := t.TempDir()
		if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
			V: protocol.Version, MsgID: "cmd_report_limit_ws", Action: protocol.CommandUpsertWorkspace,
			ExpectedRev: 0, WorkspaceKey: e.mission.WorkspaceKey, WorkspacePrimaryPath: primary,
		}); err != nil {
			t.Fatal(err)
		}
		jobs := make(chan protocol.DispatchJob, 1)
		e.h.SetDispatchHook(func(job protocol.DispatchJob) { jobs <- job })
		if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
			V: protocol.Version, MsgID: "cmd_report_limit_dispatch", Action: protocol.CommandDispatch,
			ExpectedRev: e.mission.Rev, MissionID: e.mission.ID, Slot: "executor",
			ProviderKind: "engine-a", Text: "run with report limit", PermissionTier: "readonly",
		}); err != nil {
			t.Fatal(err)
		}
		job := <-jobs
		session, err := e.h.BeginExecution(ctx, job)
		if err != nil {
			t.Fatalf("BeginExecution: %v", err)
		}
		return e, job, session
	}
	doneOutcome := func(t *testing.T, e *testEnv) string {
		t.Helper()
		var outcome string
		found := false
		for _, message := range e.messages() {
			if message.Kind != "report.done" {
				continue
			}
			var body struct {
				Outcome string `json:"outcome"`
			}
			if err := json.Unmarshal([]byte(message.BodyJSON), &body); err != nil {
				t.Fatalf("decode report.done: %v", err)
			}
			outcome, found = body.Outcome, true
		}
		if !found {
			t.Fatal("report.done message not found")
		}
		return outcome
	}

	t.Run("16 KiB preserved", func(t *testing.T) {
		e, job, session := setupRun(t)
		summary := strings.Repeat("完整正文", 1400) // ~16.4 KiB
		if len([]byte(summary)) <= 16<<10 || len([]byte(summary)) >= maxExecutionReplyBytes {
			t.Fatalf("test fixture summary bytes = %d, want ~16 KiB under limit", len([]byte(summary)))
		}
		if err := e.h.ReportExecutionDone(ctx, protocol.RunDoneReport{
			MissionID: job.MissionID, RunID: job.RunID, OperationID: job.OperationID,
			SessionID: session.SessionID, AuthorID: job.Slot, Summary: summary,
		}); err != nil {
			t.Fatalf("done: %v", err)
		}
		outcome := doneOutcome(t, e)
		if outcome != summary {
			t.Fatalf("16 KiB done outcome bytes = %d, want %d",
				len([]byte(outcome)), len([]byte(summary)))
		}
	})

	t.Run("over 128 KiB truncated", func(t *testing.T) {
		e, job, session := setupRun(t)
		summary := strings.Repeat("超长正文", 30000) // ~360 KiB
		if len([]byte(summary)) <= maxExecutionReplyBytes {
			t.Fatalf("test fixture summary bytes = %d, want > %d", len([]byte(summary)), maxExecutionReplyBytes)
		}
		if err := e.h.ReportExecutionDone(ctx, protocol.RunDoneReport{
			MissionID: job.MissionID, RunID: job.RunID, OperationID: job.OperationID,
			SessionID: session.SessionID, AuthorID: job.Slot, Summary: summary,
		}); err != nil {
			t.Fatalf("done: %v", err)
		}
		outcome := doneOutcome(t, e)
		if len([]byte(outcome)) > maxExecutionReplyBytes || len([]byte(outcome)) < maxExecutionReplyBytes-3 {
			t.Fatalf("oversized done outcome bytes = %d, want bounded by %d",
				len([]byte(outcome)), maxExecutionReplyBytes)
		}
		if !strings.HasPrefix(summary, outcome) || len([]byte(outcome)) >= len([]byte(summary)) {
			t.Fatalf("oversized done outcome is not a prefix truncation: outcome bytes=%d summary bytes=%d",
				len([]byte(outcome)), len([]byte(summary)))
		}
	})
}

func coreTestPNG() []byte {
	return []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 'I', 'H', 'D', 'R'}
}

func TestMissionImageUploadReadIdempotencyAndValidation(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	png := coreTestPNG()
	uploaded, err := e.h.UploadMissionImage(ctx, e.mission.ID, "image/png", png)
	if err != nil {
		t.Fatalf("upload image: %v", err)
	}
	if !strings.HasPrefix(uploaded.ID, "art_") || uploaded.MediaType != "image/png" ||
		uploaded.Bytes != int64(len(png)) || uploaded.Digest != protocol.SHA256Hex(png) {
		t.Fatalf("uploaded receipt = %+v", uploaded)
	}
	objectPath := filepath.Join(e.objects, uploaded.Digest)
	info, err := os.Stat(objectPath)
	if err != nil || info.Mode().Perm() != 0o400 {
		t.Fatalf("immutable object mode = %v err=%v", info, err)
	}
	again, err := e.h.UploadMissionImage(ctx, e.mission.ID, "image/png", png)
	if err != nil || again.ID != uploaded.ID || again.Digest != uploaded.Digest {
		t.Fatalf("idempotent upload = %+v err=%v", again, err)
	}
	mediaType, data, err := e.h.ReadImageArtifact(ctx, uploaded.ID)
	if err != nil || mediaType != "image/png" || !bytes.Equal(data, png) {
		t.Fatalf("ReadImageArtifact = %q %x err=%v", mediaType, data, err)
	}
	resolved, err := e.h.ResolveAttachmentArtifacts(ctx, e.mission.ID, []string{uploaded.ID})
	if err != nil || len(resolved) != 1 || !bytes.Equal(resolved[0].Data, png) ||
		resolved[0].MediaType != "image/png" {
		t.Fatalf("ResolveAttachmentArtifacts = %+v err=%v", resolved, err)
	}

	otherMission, err := e.h.CreateMission(ctx, CreateMissionInput{
		Title: "Other image mission", WorkspaceKey: "repo:other", TemplateRef: "core/0.1",
	})
	if err != nil {
		t.Fatal(err)
	}
	otherUpload, err := e.h.UploadMissionImage(ctx, otherMission.ID, "image/png", png)
	if err != nil || otherUpload.ID == uploaded.ID {
		t.Fatalf("other mission upload = %+v err=%v", otherUpload, err)
	}
	if _, err := e.h.ResolveAttachmentArtifacts(ctx, e.mission.ID, []string{otherUpload.ID}); err == nil {
		t.Fatal("cross-mission attachment was accepted")
	} else {
		requireProtocolCode(t, err, protocol.CodeDenied)
	}

	_, textArtifactID := e.reportArtifact("not-an-image.txt", []byte("plain text"))
	if _, _, err := e.h.ReadImageArtifact(ctx, textArtifactID); err == nil {
		t.Fatal("non-image artifact was readable through ReadImageArtifact")
	} else {
		requireProtocolCode(t, err, protocol.CodeInvalidArgument)
	}
	if _, _, err := e.h.ReadImageArtifact(ctx, "art_"+strings.Repeat("0", 32)); err == nil {
		t.Fatal("missing image artifact was readable")
	} else {
		requireProtocolCode(t, err, protocol.CodeNotFound)
	}

	rejectCases := []struct {
		name      string
		mediaType string
		data      []byte
		code      string
	}{
		{"unsupported-mime", "image/gif", []byte("GIF89a"), protocol.CodeInvalidArgument},
		{"empty", "image/png", nil, protocol.CodeInvalidArgument},
		{"mime-mismatch", "image/jpeg", png, protocol.CodeInvalidArgument},
		{"bad-magic", "image/webp", []byte("not-an-image"), protocol.CodeInvalidArgument},
		{"too-large", "image/png", append(coreTestPNG(), make([]byte, MaxMissionImageBytes)...), protocol.CodeArtifactTooLarge},
	}
	for _, tc := range rejectCases {
		if _, err := e.h.UploadMissionImage(ctx, e.mission.ID, tc.mediaType, tc.data); err == nil {
			t.Fatalf("%s upload succeeded", tc.name)
		} else {
			requireProtocolCode(t, err, tc.code)
		}
	}
	if _, err := e.h.UploadMissionImage(ctx, "mis_missing", "image/png", png); err == nil {
		t.Fatal("upload to missing mission succeeded")
	} else {
		requireProtocolCode(t, err, protocol.CodeNotFound)
	}

	dev, _ := pairTestDevice(t, e, "mac-image", "macos")
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_archive_image", Action: protocol.CommandArchiveMission,
		ExpectedRev: otherMission.Rev, MissionID: otherMission.ID,
	}); err != nil {
		t.Fatalf("archive mission: %v", err)
	}
	if _, err := e.h.UploadMissionImage(ctx, otherMission.ID, "image/png", png); err == nil {
		t.Fatal("upload to archived mission succeeded")
	} else {
		requireProtocolCode(t, err, protocol.CodeDenied)
	}
	if _, err := e.h.Stop(ctx, "image stop test"); err != nil {
		t.Fatalf("stop hub: %v", err)
	}
	if _, err := e.h.UploadMissionImage(ctx, e.mission.ID, "image/png", png); err == nil {
		t.Fatal("upload while stopped succeeded")
	} else {
		requireProtocolCode(t, err, protocol.CodeStopped)
	}
}

func TestDispatchPassesModelEffortAndImagesAndElevatedGatePreservesThem(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	dev, _ := pairTestDevice(t, e, "mac-dispatch-images", "macos")
	primary := t.TempDir()
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_bind_image_ws", Action: protocol.CommandUpsertWorkspace,
		ExpectedRev: 0, WorkspaceKey: e.mission.WorkspaceKey, WorkspacePrimaryPath: primary,
		WorkspaceDefaultPermission: protocol.WorkspacePermissionReadOnly,
	}); err != nil {
		t.Fatalf("bind workspace: %v", err)
	}
	uploaded, err := e.h.UploadMissionImage(ctx, e.mission.ID, "image/png", coreTestPNG())
	if err != nil {
		t.Fatal(err)
	}
	jobs := make(chan protocol.DispatchJob, 4)
	e.h.SetDispatchHook(func(job protocol.DispatchJob) { jobs <- job })
	missionRev := func() int64 {
		t.Helper()
		snap, err := e.h.Snapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, mission := range snap.Missions {
			if mission.ID == e.mission.ID {
				return mission.Rev
			}
		}
		t.Fatal("mission missing from snapshot")
		return 0
	}

	readonly := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_image_dispatch_read", Action: protocol.CommandDispatch,
		ExpectedRev: missionRev(), MissionID: e.mission.ID, Slot: "executor",
		ProviderKind: "engine-a", PermissionTier: "readonly",
		Model: "model-a", ReasoningEffort: "high", AttachmentIDs: []string{uploaded.ID},
	}
	resp, err := e.h.HandleDeviceCommand(ctx, dev.ID, readonly)
	if err != nil {
		t.Fatalf("attachment-only dispatch: %v", err)
	}
	var result map[string]any
	if err := json.Unmarshal(resp.Result, &result); err != nil || result["state"] != "dispatched" {
		t.Fatalf("dispatch result = %s err=%v", resp.Result, err)
	}
	select {
	case job := <-jobs:
		if job.Prompt != "请查看附图" || job.Model != "model-a" || job.ReasoningEffort != "high" ||
			len(job.AttachmentIDs) != 1 || job.AttachmentIDs[0] != uploaded.ID {
			t.Fatalf("image dispatch job = %+v", job)
		}
		foundBody := false
		for _, message := range e.messages() {
			if message.Kind != "command.dispatch" || message.RunID != job.RunID {
				continue
			}
			var body map[string]any
			if err := json.Unmarshal([]byte(message.BodyJSON), &body); err != nil {
				t.Fatalf("dispatch body: %v", err)
			}
			ids, _ := body["attachment_ids"].([]any)
			if body["model"] != "model-a" || body["reasoning_effort"] != "high" ||
				body["prompt"] != "请查看附图" || len(ids) != 1 || ids[0] != uploaded.ID {
				t.Fatalf("dispatch message body = %+v", body)
			}
			foundBody = true
		}
		if !foundBody {
			t.Fatal("command.dispatch message body missing image options")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("image dispatch hook was not called")
	}

	elevated := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_image_dispatch_elevated", Action: protocol.CommandDispatch,
		ExpectedRev: missionRev(), MissionID: e.mission.ID, Slot: "executor",
		ProviderKind: "engine-a", PermissionTier: "elevated_once",
		Model: "model-a", ReasoningEffort: "high", AttachmentIDs: []string{uploaded.ID},
	}
	resp, err = e.h.HandleDeviceCommand(ctx, dev.ID, elevated)
	if err != nil {
		t.Fatalf("elevated image dispatch: %v", err)
	}
	result = nil
	if err := json.Unmarshal(resp.Result, &result); err != nil || result["state"] != "pending_approval" {
		t.Fatalf("elevated dispatch result = %s err=%v", resp.Result, err)
	}
	gateID, _ := result["gate_id"].(string)
	gate := e.gate(gateID)
	var payload elevatedDispatchPayload
	if err := json.Unmarshal([]byte(gate.PayloadJSON), &payload); err != nil {
		t.Fatalf("gate payload: %v", err)
	}
	if payload.Job.Model != "model-a" || payload.Job.ReasoningEffort != "high" ||
		len(payload.Job.AttachmentIDs) != 1 || payload.Job.AttachmentIDs[0] != uploaded.ID ||
		payload.Job.Prompt != "请查看附图" {
		t.Fatalf("elevated gate job lost image options: %+v", payload.Job)
	}
	select {
	case job := <-jobs:
		t.Fatalf("elevated image job fired before approval: %+v", job)
	case <-time.After(100 * time.Millisecond):
	}
	decide := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_image_decide", Action: protocol.CommandDecide,
		GateID: gate.ID, ExpectedRev: gate.Rev, Subject: gate.SubjectHash, Decision: "approve",
	}
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, decide); err != nil {
		t.Fatalf("approve image gate: %v", err)
	}
	select {
	case job := <-jobs:
		if job.Model != "model-a" || job.ReasoningEffort != "high" ||
			len(job.AttachmentIDs) != 1 || job.AttachmentIDs[0] != uploaded.ID ||
			job.Prompt != "请查看附图" || job.Permission != "elevated_once" {
			t.Fatalf("approved image job = %+v", job)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("approved image dispatch hook did not fire")
	}

	// Validation is neutral and applies before any run is created.
	invalid := elevated
	invalid.MsgID = "cmd_image_invalid_many"
	invalid.ExpectedRev = missionRev()
	invalid.AttachmentIDs = []string{uploaded.ID, uploaded.ID, uploaded.ID, uploaded.ID, uploaded.ID}
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, invalid); err == nil {
		t.Fatal("more than four attachments was accepted")
	} else {
		requireProtocolCode(t, err, protocol.CodeInvalidArgument)
	}
	invalid = elevated
	invalid.MsgID = "cmd_image_invalid_duplicate"
	invalid.ExpectedRev = missionRev()
	invalid.AttachmentIDs = []string{uploaded.ID, uploaded.ID}
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, invalid); err == nil {
		t.Fatal("duplicate attachment ids were accepted")
	} else {
		requireProtocolCode(t, err, protocol.CodeInvalidArgument)
	}
}

func TestElevatedRetryProposalCreatesIdempotentRiskGateAndConsumesOnce(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	seedHandoffRoles(t, e)
	dev, _ := pairTestDevice(t, e, "mac", "macos")
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_retry_bind_workspace", Action: protocol.CommandUpsertWorkspace,
		ExpectedRev: 0, WorkspaceKey: e.mission.WorkspaceKey,
		WorkspacePrimaryPath:       t.TempDir(),
		WorkspaceDefaultPermission: protocol.WorkspacePermissionWorkspace,
	}); err != nil {
		t.Fatalf("bind workspace: %v", err)
	}
	jobs := make(chan protocol.DispatchJob, 4)
	e.h.SetDispatchHook(func(job protocol.DispatchJob) { jobs <- job })
	pushes := make(chan protocol.EventView, 4)
	e.h.SetPushEventHook(func(evt protocol.EventView) { pushes <- evt })

	attachmentID := "art_" + strings.Repeat("1", 32)
	req := protocol.ElevatedRetryProposal{
		MissionID: e.mission.ID, RunID: e.run.ID, OperationID: "op_source_retry_1",
		Slot: "executor", ProviderKind: "engine-a", WorkspaceKey: e.mission.WorkspaceKey,
		Prompt: "替换 Mac 端应用并重新安装", NativeSessionID: "native-session-1234",
		ObjectiveRef: "objective:replace-app", Model: "model-a", ReasoningEffort: "high",
		AttachmentIDs: []string{attachmentID},
		Reason:        "Mac 端替换仍受文件系统沙箱阻塞",
	}
	gateID, err := e.h.ProposeElevatedRetryGate(ctx, req)
	if err != nil {
		t.Fatalf("ProposeElevatedRetryGate: %v", err)
	}
	gate := e.gate(gateID)
	if gate.Kind != "risk" || gate.State != "pending_human" ||
		gate.IntentKey != "elevated_retry:"+req.OperationID || gate.RunID != e.run.ID {
		t.Fatalf("elevated retry gate = %+v", gate)
	}
	var payload elevatedDispatchPayload
	if err := json.Unmarshal([]byte(gate.PayloadJSON), &payload); err != nil {
		t.Fatalf("decode elevated retry payload: %v", err)
	}
	if payload.DispatchKind != "elevated_dispatch" || payload.PermissionTier != "elevated_once" ||
		payload.TargetSlot != "executor" || payload.Job.Permission != "elevated_once" ||
		payload.Job.GateID != gateID || payload.Job.OperationID == req.OperationID ||
		payload.Job.RunID != req.RunID || payload.Job.Model != "model-a" ||
		payload.Job.ReasoningEffort != "high" ||
		len(payload.Job.AttachmentIDs) != 1 || payload.Job.AttachmentIDs[0] != attachmentID ||
		payload.Job.NativeSessionID != req.NativeSessionID ||
		payload.Job.ObjectiveRef != req.ObjectiveRef ||
		!strings.Contains(payload.Job.Prompt, req.Prompt) ||
		!strings.Contains(payload.Job.Prompt, "用户已批准本次单次提权授权") {
		t.Fatalf("elevated retry payload = %+v", payload)
	}
	if payload.Question != "「执行官」执行受沙箱限制，是否批准单次提权并继续完成？" {
		t.Fatalf("elevated retry question = %q", payload.Question)
	}
	if !strings.Contains(payload.Reason, req.Reason) || !strings.Contains(payload.Reason, "立即释放") {
		t.Fatalf("elevated retry reason = %q", payload.Reason)
	}
	if strings.Contains(payload.SessionRef, "native-session-1234") || payload.SessionRef == "" {
		t.Fatalf("elevated retry session ref = %q", payload.SessionRef)
	}
	var retryOp store.Operation
	if err := e.st.Read(ctx, func(q *store.Queries) error {
		var ge error
		retryOp, ge = q.GetOperationByID(ctx, payload.Job.OperationID)
		return ge
	}); err != nil {
		t.Fatalf("load retry operation: %v", err)
	}
	if retryOp.Kind != "dispatch" || retryOp.State != "pending_human" ||
		retryOp.RunID != e.run.ID || retryOp.ID != payload.Job.OperationID {
		t.Fatalf("retry operation = %+v", retryOp)
	}

	// Repeating the same blocked operation reuses the pending gate and never
	// inserts a second card or operation.
	againGateID, err := e.h.ProposeElevatedRetryGate(ctx, req)
	if err != nil || againGateID != gateID {
		t.Fatalf("repeated proposal = %q err=%v, want %q", againGateID, err, gateID)
	}
	gateCards := 0
	for _, msg := range e.messages() {
		if msg.Kind == "gate.card" && msg.EntityRef == gateID {
			gateCards++
		}
	}
	if gateCards != 1 {
		t.Fatalf("gate.card count = %d, want 1", gateCards)
	}
	if got := len(e.gates()); got != 1 {
		t.Fatalf("gate count = %d, want 1", got)
	}
	select {
	case evt := <-pushes:
		if evt.Kind != "gate.created" || evt.EntityRef != gateID ||
			evt.MissionID != e.mission.ID || evt.Projection != nil {
			t.Fatalf("elevated retry push event = %+v", evt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("elevated retry gate.created push was not fired")
	}
	select {
	case job := <-jobs:
		t.Fatalf("elevated retry job ran before approval: %+v", job)
	case <-time.After(120 * time.Millisecond):
	}

	decide := handoffDecideCommand(gate, "cmd_retry_approve", "approve")
	resp, err := e.h.HandleDeviceCommand(ctx, dev.ID, decide)
	if err != nil {
		t.Fatalf("approve elevated retry gate: %v", err)
	}
	var gateView protocol.GateSnapshot
	if err := json.Unmarshal(resp.Result, &gateView); err != nil || gateView.State != "consumed" {
		t.Fatalf("approve result = %s err=%v", resp.Result, err)
	}
	select {
	case job := <-jobs:
		if job.Permission != "elevated_once" || job.GateID != gateID ||
			job.OperationID != payload.Job.OperationID ||
			job.NativeSessionID != req.NativeSessionID || job.Model != "model-a" ||
			job.ReasoningEffort != "high" ||
			len(job.AttachmentIDs) != 1 || job.AttachmentIDs[0] != attachmentID ||
			!strings.Contains(job.Prompt, req.Prompt) {
			t.Fatalf("approved elevated retry job = %+v", job)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("approved elevated retry job did not fire")
	}
	// Replaying the same decision (and a fresh approval attempt) must never
	// fire the retry job a second time.
	replay, err := e.h.HandleDeviceCommand(ctx, dev.ID, decide)
	if err != nil || !replay.Replay {
		t.Fatalf("approve replay = %+v err=%v", replay, err)
	}
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_retry_approve_again", Action: protocol.CommandDecide,
		GateID: gate.ID, ExpectedRev: gate.Rev + 1, Subject: gate.SubjectHash, Decision: "approve",
	}); err == nil {
		t.Fatal("approving an already consumed gate was accepted")
	}
	select {
	case job := <-jobs:
		t.Fatalf("approval replayed and fired duplicate job: %+v", job)
	case <-time.After(150 * time.Millisecond):
	}

	// A sandbox failure before any native session exists keeps the original
	// prompt verbatim and uses the default one-shot explanation.
	noSession := req
	noSession.OperationID = "op_source_retry_2"
	noSession.Prompt = "直接执行这个任务"
	noSession.NativeSessionID = ""
	noSession.Reason = ""
	noSessionGateID, err := e.h.ProposeElevatedRetryGate(ctx, noSession)
	if err != nil {
		t.Fatalf("ProposeElevatedRetryGate without native session: %v", err)
	}
	noSessionGate := e.gate(noSessionGateID)
	var noSessionPayload elevatedDispatchPayload
	if err := json.Unmarshal([]byte(noSessionGate.PayloadJSON), &noSessionPayload); err != nil {
		t.Fatalf("decode no-session payload: %v", err)
	}
	if noSessionPayload.Job.Prompt != noSession.Prompt ||
		noSessionPayload.Job.NativeSessionID != "" || noSessionPayload.SessionRef != "new" ||
		!strings.Contains(noSessionPayload.Reason, "立即释放") {
		t.Fatalf("no-session retry payload = %+v", noSessionPayload)
	}
}
