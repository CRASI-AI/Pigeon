package observer

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pigeon/internal/core"
	"pigeon/internal/protocol"
	"pigeon/internal/store"

	_ "modernc.org/sqlite"
)

const (
	testMissionKey    = "repo:observer-test"
	testSessionID     = "ses_observer"
	testSlot          = "executor"
	oldReplyText      = "旧的历史回复"
	newReplyText      = "新的完成回复"
	observedHeader    = "【外部会话同步】\n"
	maxTestReplyBytes = 128 << 10
)

type observerTestEnv struct {
	t         *testing.T
	h         *core.Hub
	st        *store.Store
	base      string
	missionID string
	pushes    chan protocol.EventView
}

func newObserverTestEnv(t *testing.T, providerKind, nativeRef string) *observerTestEnv {
	t.Helper()
	base := t.TempDir()
	st, err := store.Open(context.Background(), filepath.Join(base, "pigeond.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	h, err := core.NewHub(st, core.Options{
		StagingDir: filepath.Join(base, "staging"),
		ObjectsDir: filepath.Join(base, "objects"),
	})
	if err != nil {
		_ = st.Close()
		t.Fatalf("core.NewHub: %v", err)
	}
	mission, err := h.CreateMission(context.Background(), core.CreateMissionInput{
		Title: "外部会话观察测试", WorkspaceKey: testMissionKey, TemplateRef: "core/0.1",
	})
	if err != nil {
		t.Fatalf("CreateMission: %v", err)
	}
	now := time.Now().UTC().UnixMilli()
	err = st.Write(context.Background(), func(q *store.Queries) error {
		if err := q.InsertRole(context.Background(), store.RoleProfile{
			Slot: testSlot, DisplayName: "执行", ColorToken: "blue",
			ProviderKind: providerKind, SortOrder: 0, Enabled: true, Rev: 1,
			CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return err
		}
		if err := q.InsertWorkspaceBinding(context.Background(), store.WorkspaceBinding{
			WorkspaceKey: testMissionKey, PrimaryPath: filepath.Join(base, "workspace"),
			ExtraPathsJSON: "[]", ProviderHintsJSON: "{}", DefaultPermission: "readonly",
			Rev: 1, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return err
		}
		return q.InsertSession(context.Background(), store.Session{
			ID: testSessionID, MissionID: mission.ID, Slot: testSlot, Generation: 1,
			Active: true, ActorID: "runner:" + testSlot + ":" + mission.ID,
			BindingRef: testMissionKey, NativeRef: nativeRef, State: "idle",
			Rev: 1, UpdatedAt: now,
		})
	})
	if err != nil {
		_ = st.Close()
		t.Fatalf("seed observer session: %v", err)
	}
	pushes := make(chan protocol.EventView, 16)
	h.SetPushEventHook(func(ev protocol.EventView) {
		select {
		case pushes <- ev:
		default:
		}
	})
	env := &observerTestEnv{
		t: t, h: h, st: st, base: base, missionID: mission.ID, pushes: pushes,
	}
	t.Cleanup(func() { _ = st.Close() })
	return env
}

func (e *observerTestEnv) session() store.Session {
	e.t.Helper()
	var out store.Session
	if err := e.st.Read(context.Background(), func(q *store.Queries) error {
		var err error
		out, err = q.GetSession(context.Background(), testSessionID)
		return err
	}); err != nil {
		e.t.Fatalf("get session: %v", err)
	}
	return out
}

func (e *observerTestEnv) messages() []store.Message {
	e.t.Helper()
	var out []store.Message
	if err := e.st.Read(context.Background(), func(q *store.Queries) error {
		var err error
		out, err = q.ListMessagesByMission(context.Background(), e.missionID)
		return err
	}); err != nil {
		e.t.Fatalf("list messages: %v", err)
	}
	return out
}

func (e *observerTestEnv) reportMessages() []store.Message {
	e.t.Helper()
	out := make([]store.Message, 0)
	for _, message := range e.messages() {
		if message.Kind == "report.done" {
			out = append(out, message)
		}
	}
	return out
}

func (e *observerTestEnv) events() []store.Event {
	e.t.Helper()
	var out []store.Event
	if err := e.st.Read(context.Background(), func(q *store.Queries) error {
		var err error
		out, err = q.ListEvents(context.Background(), 0, 10000)
		return err
	}); err != nil {
		e.t.Fatalf("list events: %v", err)
	}
	return out
}

func (e *observerTestEnv) waitPush() protocol.EventView {
	e.t.Helper()
	select {
	case ev := <-e.pushes:
		return ev
	case <-time.After(2 * time.Second):
		e.t.Fatal("push hook was not invoked")
		return protocol.EventView{}
	}
}

func (e *observerTestEnv) requireNoPush() {
	e.t.Helper()
	select {
	case ev := <-e.pushes:
		e.t.Fatalf("unexpected push event: %+v", ev)
	case <-time.After(40 * time.Millisecond):
	}
}

func decodeReportBody(t *testing.T, body string) (string, []string) {
	t.Helper()
	var parsed struct {
		Kind        string   `json:"kind"`
		Outcome     string   `json:"outcome"`
		ArtifactIDs []string `json:"artifact_ids"`
	}
	if err := json.Unmarshal([]byte(body), &parsed); err != nil {
		t.Fatalf("decode report.done body: %v", err)
	}
	return parsed.Outcome, parsed.ArtifactIDs
}

func appendJSONLines(t *testing.T, path string, values ...any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir fixture: %v", err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	defer f.Close()
	for _, value := range values {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatalf("marshal fixture: %v", err)
		}
		if _, err := f.Write(append(raw, '\n')); err != nil {
			t.Fatalf("write fixture: %v", err)
		}
	}
}

func execFixtureSQL(t *testing.T, path, query string, args ...any) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open fixture sqlite: %v", err)
	}
	if _, err := db.Exec(query, args...); err != nil {
		_ = db.Close()
		t.Fatalf("exec fixture sqlite: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close fixture sqlite: %v", err)
	}
}

func emptyPaths(base string) ProviderPaths {
	return ProviderPaths{
		AgyDatabasePaths: []string{filepath.Join(base, "no-agy", "conversation_summaries.db")},
		AgyBrainDirs:     []string{filepath.Join(base, "no-agy", "brain")},
		CodexSessionsDir: filepath.Join(base, "no-codex", "sessions"),
		DSHSessionsDir:   filepath.Join(base, "no-dsh", "sessions"),
		MCodeSQLitePath:  filepath.Join(base, "no-mcode", "runtime-state.sqlite"),
	}
}

type providerFixture struct {
	paths      ProviderPaths
	nativeRef  string
	watermark  string
	setRunning func()
	setDone    func(reply string)
}

func runProviderLifecycle(t *testing.T, kind string, fixture providerFixture) {
	t.Helper()
	env := newObserverTestEnv(t, kind, fixture.nativeRef)
	obs := New(env.h, nil, Options{PollInterval: 20 * time.Millisecond, Paths: fixture.paths})
	ctx := context.Background()

	// First sighting: establish the baseline and mirror the current idle state
	// without backfilling the historical reply.
	obs.PollOnce(ctx)
	if reports := env.reportMessages(); len(reports) != 0 {
		t.Fatalf("first poll backfilled %d messages", len(reports))
	}
	if got := env.session().State; got != "idle" {
		t.Fatalf("initial session state = %q", got)
	}
	obs.mu.Lock()
	baseline := obs.baselines[bindingKey{missionID: env.missionID, slot: testSlot, nativeRef: fixture.nativeRef}].watermark
	obs.mu.Unlock()
	if baseline == "" {
		t.Fatal("first poll did not record a baseline watermark")
	}

	fixture.setRunning()
	obs.PollOnce(ctx)
	if got := env.session().State; got != "running" {
		t.Fatalf("session state after provider running = %q", got)
	}
	runningEvents := 0
	for _, ev := range env.events() {
		if ev.Kind == "session.updated" {
			var projection struct {
				State string `json:"state"`
			}
			if json.Unmarshal([]byte(ev.ProjectionJSON), &projection) == nil && projection.State == "running" {
				runningEvents++
			}
		}
	}
	if runningEvents == 0 {
		t.Fatal("running transition did not append session.updated")
	}
	obs.PollOnce(ctx)
	if reports := env.reportMessages(); len(reports) != 0 {
		t.Fatal("running poll published a reply")
	}
	env.requireNoPush()

	fixture.setDone(newReplyText)
	obs.PollOnce(ctx)
	reports := env.reportMessages()
	if len(reports) != 1 {
		t.Fatalf("completed poll published %d reports, want 1", len(reports))
	}
	report := reports[0]
	if report.AuthorID != testSlot || report.SessionID != testSessionID {
		t.Fatalf("report identity = author %q session %q", report.AuthorID, report.SessionID)
	}
	outcome, artifactIDs := decodeReportBody(t, report.BodyJSON)
	if !strings.HasPrefix(outcome, observedHeader) || !strings.Contains(outcome, newReplyText) {
		t.Fatalf("report outcome = %q", outcome)
	}
	if len(artifactIDs) != 0 {
		t.Fatalf("normal reply produced artifacts: %+v", artifactIDs)
	}
	if got := env.session().State; got != "idle" {
		t.Fatalf("session state after completed reply = %q", got)
	}
	push := env.waitPush()
	if push.Kind != "report.done" || push.MissionID != env.missionID || len(push.Projection) != 0 {
		t.Fatalf("push event = %+v", push)
	}
	encodedPush, _ := json.Marshal(push)
	if strings.Contains(string(encodedPush), newReplyText) {
		t.Fatal("push payload leaked reply text")
	}

	// Repeated polling never republishes the same watermark.
	obs.PollOnce(ctx)
	obs.PollOnce(ctx)
	if got := len(env.reportMessages()); got != 1 {
		t.Fatalf("repeat polls produced %d reports", got)
	}
	env.requireNoPush()

	// A fresh observer establishes its baseline from the current snapshot.
	restarted := New(env.h, nil, Options{PollInterval: 20 * time.Millisecond, Paths: fixture.paths})
	restarted.PollOnce(ctx)
	if got := len(env.reportMessages()); got != 1 {
		t.Fatalf("restarted observer produced %d reports", got)
	}
	env.requireNoPush()

	// The operations idempotency row is durable even across a new Hub.
	restartedHub, err := core.NewHub(env.st, core.Options{
		StagingDir: filepath.Join(env.base, "staging"),
		ObjectsDir: filepath.Join(env.base, "objects"),
	})
	if err != nil {
		t.Fatalf("restart hub: %v", err)
	}
	published, err := restartedHub.PublishObservedTurnReport(context.Background(), core.ObservedTurnReportInput{
		MissionID: env.missionID, SessionID: testSessionID, Slot: testSlot,
		NativeRef: fixture.nativeRef, Watermark: fixture.watermark, Summary: newReplyText,
	})
	if err != nil {
		t.Fatalf("dedup publish: %v", err)
	}
	if published {
		t.Fatal("durable operation row did not suppress the replay")
	}
	if got := len(env.reportMessages()); got != 1 {
		t.Fatalf("dedup replay produced %d reports", got)
	}
}

func newAgyFixture(t *testing.T, nativeRef string) providerFixture {
	t.Helper()
	base := t.TempDir()
	dbPath := filepath.Join(base, "agy", "conversation_summaries.db")
	brainDir := filepath.Join(base, "agy", "brain")
	transcript := filepath.Join(brainDir, nativeRef, ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatalf("mkdir agy: %v", err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("create agy db: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE conversation_summaries (
		conversation_id TEXT PRIMARY KEY, status TEXT, not_fully_idle INTEGER,
		step_count INTEGER, last_modified_time TEXT)`); err != nil {
		t.Fatalf("create agy table: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO conversation_summaries
		(conversation_id,status,not_fully_idle,step_count,last_modified_time)
		VALUES (?,?,?,?,?)`,
		nativeRef, "CASCADE_RUN_STATUS_IDLE", 0, 1, "2026-12-29 00:00:00+00:00"); err != nil {
		t.Fatalf("seed agy row: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close agy db: %v", err)
	}
	appendJSONLines(t, transcript, map[string]any{
		"step_index": 1, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
		"created_at": "2026-12-29T00:00:01Z", "content": oldReplyText,
	})
	paths := emptyPaths(base)
	paths.AgyDatabasePaths = []string{dbPath}
	paths.AgyBrainDirs = []string{brainDir}
	return providerFixture{
		paths: paths, nativeRef: nativeRef, watermark: "agy:2",
		setRunning: func() {
			execFixtureSQL(t, dbPath,
				`UPDATE conversation_summaries SET status=?, not_fully_idle=? WHERE conversation_id=?`,
				"CASCADE_RUN_STATUS_RUNNING", 1, nativeRef)
		},
		setDone: func(reply string) {
			execFixtureSQL(t, dbPath,
				`UPDATE conversation_summaries SET status=?, not_fully_idle=?, step_count=? WHERE conversation_id=?`,
				"CASCADE_RUN_STATUS_IDLE", 0, 2, nativeRef)
			appendJSONLines(t, transcript, map[string]any{
				"step_index": 2, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
				"created_at": "2026-12-29T00:00:02Z", "content": reply,
			})
		},
	}
}

func newCodexFixture(t *testing.T, nativeRef string) providerFixture {
	t.Helper()
	base := t.TempDir()
	root := filepath.Join(base, "codex", "sessions")
	path := filepath.Join(root, "2026", "12", "29", "rollout-2026-12-29T10-00-00-"+nativeRef+".jsonl")
	appendJSONLines(t, path,
		map[string]any{"type": "session_meta", "payload": map[string]any{"id": nativeRef, "session_id": nativeRef}},
		map[string]any{"type": "event_msg", "payload": map[string]any{"type": "task_started"}},
		map[string]any{"type": "response_item", "payload": map[string]any{
			"type": "message", "role": "assistant", "phase": "final_answer", "id": "msg_old",
			"content": []map[string]any{{"type": "output_text", "text": oldReplyText}},
		}},
		map[string]any{"type": "event_msg", "payload": map[string]any{"type": "task_complete"}},
	)
	paths := emptyPaths(base)
	paths.CodexSessionsDir = root
	return providerFixture{
		paths: paths, nativeRef: nativeRef, watermark: "codex:msg_new",
		setRunning: func() {
			appendJSONLines(t, path, map[string]any{
				"type": "event_msg", "payload": map[string]any{"type": "user_message"},
			})
		},
		setDone: func(reply string) {
			appendJSONLines(t, path,
				map[string]any{"type": "response_item", "payload": map[string]any{
					"type": "message", "role": "assistant", "phase": "final_answer", "id": "msg_new",
					"content": []map[string]any{{"type": "output_text", "text": reply}},
				}},
				map[string]any{"type": "event_msg", "payload": map[string]any{"type": "task_complete"}},
			)
		},
	}
}

func newDSHFixture(t *testing.T, nativeRef string) providerFixture {
	t.Helper()
	base := t.TempDir()
	root := filepath.Join(base, "dsh", "sessions")
	path := filepath.Join(root, "bucket", nativeRef, "session.v4.jsonl.zstd")
	appendJSONLines(t, path,
		map[string]any{"type": "turn/start", "seq": 1, "data": map[string]any{"turn": 1}},
		map[string]any{"type": "assistant/message", "seq": 2, "data": map[string]any{
			"message": map[string]any{"role": "assistant", "content": []map[string]any{
				{"type": "reasoning", "text": "不应输出"},
				{"type": "text", "text": oldReplyText},
			}},
		}},
		map[string]any{"type": "turn/end", "seq": 3, "data": map[string]any{"turn": 1}},
	)
	zstdScript := filepath.Join(base, "fake-zstd.sh")
	if err := os.WriteFile(zstdScript, []byte("#!/bin/sh\nshift\nexec cat \"$@\"\n"), 0o700); err != nil {
		t.Fatalf("write fake zstd: %v", err)
	}
	paths := emptyPaths(base)
	paths.DSHSessionsDir = root
	paths.ZstdPath = zstdScript
	return providerFixture{
		paths: paths, nativeRef: nativeRef, watermark: "dsh:5",
		setRunning: func() {
			appendJSONLines(t, path, map[string]any{
				"type": "turn/start", "seq": 4, "data": map[string]any{"turn": 2},
			})
		},
		setDone: func(reply string) {
			appendJSONLines(t, path,
				map[string]any{"type": "assistant/message", "seq": 5, "data": map[string]any{
					"message": map[string]any{"role": "assistant", "content": []map[string]any{
						{"type": "reasoning", "text": "隐藏思考"},
						{"type": "tool-call", "name": "noop"},
						{"type": "text", "text": reply},
					}},
				}},
				map[string]any{"type": "turn/end", "seq": 6, "data": map[string]any{"turn": 2}},
			)
		},
	}
}

func newMCodeFixture(t *testing.T, nativeRef string) providerFixture {
	t.Helper()
	base := t.TempDir()
	dbPath := filepath.Join(base, "mcode", "runtime-state.sqlite")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatalf("mkdir mcode: %v", err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("create mcode db: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE local_runtime_sessions (
		session_id TEXT PRIMARY KEY, status TEXT)`); err != nil {
		t.Fatalf("create mcode sessions: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE local_runtime_message_rows (
		id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT NOT NULL, msg_id TEXT NOT NULL,
		role TEXT, created_at_ms INTEGER NOT NULL, data_json TEXT NOT NULL)`); err != nil {
		t.Fatalf("create mcode messages: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO local_runtime_sessions(session_id,status) VALUES (?,?)`,
		nativeRef, "idle"); err != nil {
		t.Fatalf("seed mcode session: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close mcode db: %v", err)
	}
	insertMCodeMessage(t, dbPath, nativeRef, "msg_old", 100, oldReplyText, "stop")
	paths := emptyPaths(base)
	paths.MCodeSQLitePath = dbPath
	doneCalls := 0
	return providerFixture{
		paths: paths, nativeRef: nativeRef, watermark: "mcode:msg_new",
		setRunning: func() {
			execFixtureSQL(t, dbPath,
				`UPDATE local_runtime_sessions SET status=? WHERE session_id=?`, "running", nativeRef)
		},
		setDone: func(reply string) {
			execFixtureSQL(t, dbPath,
				`UPDATE local_runtime_sessions SET status=? WHERE session_id=?`, "idle", nativeRef)
			doneCalls++
			msgID := "msg_new"
			if doneCalls > 1 {
				msgID = "msg_new_" + intString(doneCalls)
			}
			insertMCodeMessage(t, dbPath, nativeRef, msgID, 200+int64(doneCalls), reply, "stop")
		},
	}
}

func insertMCodeMessage(t *testing.T, dbPath, nativeRef, msgID string, createdAt int64, content, finishReason string) {
	t.Helper()
	payload := map[string]any{
		"msg_id": msgID, "role": "assistant", "msg_content": content,
		"thinking_content": "不应输出",
	}
	if finishReason != "" {
		payload["finish_reason"] = finishReason
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal mcode payload: %v", err)
	}
	execFixtureSQL(t, dbPath,
		`INSERT INTO local_runtime_message_rows(session_id,msg_id,role,created_at_ms,data_json)
		 VALUES (?,?,?,?,?)`, nativeRef, msgID, "assistant", createdAt, string(raw))
}

func TestObservedProvidersLifecycle(t *testing.T) {
	const agyRef = "agy-native-1"
	const codexRef = "codex-native-1"
	const dshRef = "dsh-native-1"
	const mcodeRef = "mcode-native-1"
	t.Run("Antigravity", func(t *testing.T) {
		runProviderLifecycle(t, "agy", newAgyFixture(t, agyRef))
	})
	t.Run("AntigravityCLIAlias", func(t *testing.T) {
		runProviderLifecycle(t, "antigravity", newAgyFixture(t, agyRef))
	})
	t.Run("Codex", func(t *testing.T) {
		runProviderLifecycle(t, "codex", newCodexFixture(t, codexRef))
	})
	t.Run("DSH", func(t *testing.T) {
		runProviderLifecycle(t, "dsh", newDSHFixture(t, dshRef))
	})
	t.Run("DSFAlias", func(t *testing.T) {
		runProviderLifecycle(t, "dsf", newDSHFixture(t, dshRef))
	})
	t.Run("MCode", func(t *testing.T) {
		runProviderLifecycle(t, "mcode", newMCodeFixture(t, mcodeRef))
	})
	t.Run("MiniMaxAlias", func(t *testing.T) {
		runProviderLifecycle(t, "minimax", newMCodeFixture(t, mcodeRef))
	})
}

type testDispatchGate struct {
	active bool
}

func (g *testDispatchGate) HasActiveDispatch(_, _ string) bool { return g.active }

func TestObserverYieldsToOwnDispatchAndHookAdvancesBaseline(t *testing.T) {
	nativeRef := "native-own-dispatch"
	fixture := newMCodeFixture(t, nativeRef)
	env := newObserverTestEnv(t, "mcode", nativeRef)
	gate := &testDispatchGate{}
	obs := New(env.h, gate, Options{PollInterval: 20 * time.Millisecond, Paths: fixture.paths})
	ctx := context.Background()
	obs.PollOnce(ctx)

	gate.active = true
	fixture.setRunning()
	obs.PollOnce(ctx)
	if got := env.session().State; got != "idle" {
		t.Fatalf("observer changed session state while own dispatch was active: %q", got)
	}
	fixture.setDone(newReplyText)
	obs.PollOnce(ctx)
	if got := len(env.reportMessages()); got != 0 {
		t.Fatalf("observer published %d messages while own dispatch was active", got)
	}
	// The adapter manager invokes this hook while HasActiveDispatch is still
	// true; it must advance the baseline past Pigeon's own completed turn.
	obs.OnDispatchFinished(env.missionID, testSlot, nativeRef, true)
	gate.active = false
	obs.PollOnce(ctx)
	if got := len(env.reportMessages()); got != 0 {
		t.Fatalf("hook did not suppress the own-dispatch reply: %d reports", got)
	}

	// A later genuinely external turn still publishes once after the baseline.
	fixture.setRunning()
	obs.PollOnce(ctx)
	if got := env.session().State; got != "running" {
		t.Fatalf("session state for later external turn = %q", got)
	}
	fixture.setDone("外部后续回复")
	obs.PollOnce(ctx)
	if got := len(env.reportMessages()); got != 1 {
		t.Fatalf("later external reply reports = %d", got)
	}
	outcome, _ := decodeReportBody(t, env.reportMessages()[0].BodyJSON)
	if !strings.Contains(outcome, "外部后续回复") || strings.Contains(outcome, newReplyText) {
		t.Fatalf("unexpected published outcome = %q", outcome)
	}
}

func TestObservedLongReplyOverflowsToArtifact(t *testing.T) {
	nativeRef := "native-long-reply"
	fixture := newMCodeFixture(t, nativeRef)
	env := newObserverTestEnv(t, "mcode", nativeRef)
	obs := New(env.h, nil, Options{PollInterval: 20 * time.Millisecond, Paths: fixture.paths})
	ctx := context.Background()
	obs.PollOnce(ctx)
	longReplyBody := strings.Repeat("这是一段很长的外部回复。", 4000)
	longReply := "# 完整交付\n\n" + longReplyBody
	if len([]byte(longReply)) <= maxTestReplyBytes {
		t.Fatalf("test fixture long reply bytes = %d, want > %d", len([]byte(longReply)), maxTestReplyBytes)
	}
	fixture.setDone(longReply)
	obs.PollOnce(ctx)
	reports := env.reportMessages()
	if len(reports) != 1 {
		t.Fatalf("long reply reports = %d", len(reports))
	}
	outcome, artifactIDs := decodeReportBody(t, reports[0].BodyJSON)
	if len([]byte(outcome)) > maxTestReplyBytes || !strings.Contains(outcome, "全文见只读产物卡") {
		t.Fatalf("bounded outcome bytes=%d outcome=%q", len([]byte(outcome)), outcome)
	}
	if len(artifactIDs) != 1 {
		t.Fatalf("artifact_ids = %+v", artifactIDs)
	}
	var artifact store.Artifact
	if err := env.st.Read(ctx, func(q *store.Queries) error {
		var err error
		artifact, err = q.GetArtifact(ctx, artifactIDs[0])
		return err
	}); err != nil {
		t.Fatalf("get artifact: %v", err)
	}
	if artifact.MediaType != "text/markdown" || artifact.SourcePath != "external-reply.md" ||
		artifact.Bytes <= maxTestReplyBytes {
		t.Fatalf("artifact metadata = %+v", artifact)
	}
	preview, err := env.h.ArtifactPreview(ctx, artifactIDs[0], 0)
	if err != nil {
		t.Fatalf("artifact preview: %v", err)
	}
	if !strings.Contains(preview.Preview, longReplyBody) ||
		!strings.HasPrefix(preview.Preview, observedHeader) {
		t.Fatal("artifact preview does not contain the full prefixed reply")
	}
	push := env.waitPush()
	if push.Kind != "report.done" || len(push.Projection) != 0 {
		t.Fatalf("long reply push = %+v", push)
	}
}

func TestObservedMediumReplyStaysInline(t *testing.T) {
	nativeRef := "native-medium-reply"
	fixture := newMCodeFixture(t, nativeRef)
	env := newObserverTestEnv(t, "mcode", nativeRef)
	obs := New(env.h, nil, Options{PollInterval: 20 * time.Millisecond, Paths: fixture.paths})
	ctx := context.Background()
	obs.PollOnce(ctx)
	reply := strings.Repeat("这是一段中等长度的外部回复。", 300)
	if len([]byte(reply)) <= 11<<10 || len([]byte(reply)) >= maxTestReplyBytes {
		t.Fatalf("test fixture reply bytes = %d, want ~12 KiB under limit", len([]byte(reply)))
	}
	fixture.setDone(reply)
	obs.PollOnce(ctx)
	reports := env.reportMessages()
	if len(reports) != 1 {
		t.Fatalf("medium reply reports = %d", len(reports))
	}
	outcome, artifactIDs := decodeReportBody(t, reports[0].BodyJSON)
	if outcome != observedHeader+reply {
		t.Fatalf("medium outcome was not preserved inline: bytes=%d want=%d",
			len([]byte(outcome)), len([]byte(observedHeader+reply)))
	}
	if len(artifactIDs) != 0 {
		t.Fatalf("artifact_ids = %+v, want empty", artifactIDs)
	}
	if strings.Contains(outcome, "全文见只读产物卡") {
		t.Fatal("medium reply was unexpectedly marked as artifact overflow")
	}
	var artifactCount int
	if err := env.st.Read(ctx, func(q *store.Queries) error {
		artifacts, err := q.ListArtifactsByMission(ctx, env.missionID)
		artifactCount = len(artifacts)
		return err
	}); err != nil {
		t.Fatalf("list artifacts: %v", err)
	}
	if artifactCount != 0 {
		t.Fatalf("medium reply created %d artifacts, want 0", artifactCount)
	}
}

func TestObservedPublisherRejectsInvalidAndHonorsStoppedAndArchived(t *testing.T) {
	nativeRef := "native-publisher-guard"
	fixture := newMCodeFixture(t, nativeRef)
	env := newObserverTestEnv(t, "mcode", nativeRef)
	obs := New(env.h, nil, Options{Paths: fixture.paths})
	obs.PollOnce(context.Background())
	fixture.setDone(newReplyText)
	input := core.ObservedTurnReportInput{
		MissionID: env.missionID, SessionID: testSessionID, Slot: testSlot,
		NativeRef: nativeRef, Watermark: "manual:1",
		Summary: strings.Repeat("超长已停止回复", 500),
	}
	if _, err := env.h.PublishObservedTurnReport(context.Background(), core.ObservedTurnReportInput{
		MissionID: env.missionID, SessionID: testSessionID, Slot: testSlot,
		NativeRef: nativeRef, Watermark: "manual:bad", Summary: "   ",
	}); err == nil {
		t.Fatal("blank observed reply was accepted")
	}
	if _, err := env.h.Stop(context.Background(), "test stop"); err != nil {
		t.Fatalf("stop hub: %v", err)
	}
	published, err := env.h.PublishObservedTurnReport(context.Background(), input)
	if err != nil || published {
		t.Fatalf("stopped publish = %v, %v", published, err)
	}
	if got := len(env.reportMessages()); got != 0 {
		t.Fatalf("stopped publish appended %d messages", got)
	}
	entries, readErr := os.ReadDir(filepath.Join(env.base, "objects"))
	if readErr != nil {
		t.Fatalf("read objects dir: %v", readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("stopped publish wrote %d object files", len(entries))
	}
}

func TestObserverSyncMissionNowSilentFirstSyncIdempotentAndLaterLivePush(t *testing.T) {
	nativeRef := "native-sync-now"
	fixture := newMCodeFixture(t, nativeRef)
	env := newObserverTestEnv(t, "mcode", nativeRef)
	obs := New(env.h, nil, Options{PollInterval: 20 * time.Millisecond, Paths: fixture.paths})
	ctx := context.Background()

	// Binding triggers SyncMissionNow before any poll baseline exists: the
	// latest completed reply is published immediately with a silent push.
	synced, err := obs.SyncMissionNow(ctx, env.missionID, "")
	if err != nil {
		t.Fatalf("SyncMissionNow first: %v", err)
	}
	if synced != 1 {
		t.Fatalf("first sync count = %d, want 1", synced)
	}
	reports := env.reportMessages()
	if len(reports) != 1 {
		t.Fatalf("first sync reports = %d, want 1", len(reports))
	}
	outcome, _ := decodeReportBody(t, reports[0].BodyJSON)
	if !strings.HasPrefix(outcome, observedHeader) || !strings.Contains(outcome, oldReplyText) {
		t.Fatalf("first sync outcome = %q", outcome)
	}
	if got := env.session().State; got != "idle" {
		t.Fatalf("session state after sync = %q", got)
	}
	obs.mu.Lock()
	baseline := obs.baselines[bindingKey{missionID: env.missionID, slot: testSlot, nativeRef: nativeRef}].watermark
	obs.mu.Unlock()
	if baseline != "mcode:msg_old" {
		t.Fatalf("sync baseline = %q, want mcode:msg_old", baseline)
	}
	env.requireNoPush()

	// Repeating the sync, including with a specific slot and from a fresh
	// observer (process restart), is durably idempotent and still silent.
	synced, err = obs.SyncMissionNow(ctx, env.missionID, testSlot)
	if err != nil || synced != 0 {
		t.Fatalf("repeat sync = %d, %v; want 0, nil", synced, err)
	}
	restarted := New(env.h, nil, Options{Paths: fixture.paths})
	synced, err = restarted.SyncMissionNow(ctx, env.missionID, "")
	if err != nil || synced != 0 {
		t.Fatalf("restarted sync = %d, %v; want 0, nil", synced, err)
	}
	synced, err = restarted.SyncMissionNow(ctx, env.missionID, "reviewer")
	if err != nil || synced != 0 {
		t.Fatalf("other slot sync = %d, %v; want 0, nil", synced, err)
	}
	if got := len(env.reportMessages()); got != 1 {
		t.Fatalf("repeat sync reports = %d, want 1", got)
	}
	env.requireNoPush()

	// A subsequent real external turn still publishes normally and triggers
	// the lock-screen push hook without leaking the reply body.
	fixture.setRunning()
	obs.PollOnce(ctx)
	if got := env.session().State; got != "running" {
		t.Fatalf("session state for later external turn = %q", got)
	}
	fixture.setDone(newReplyText)
	obs.PollOnce(ctx)
	reports = env.reportMessages()
	if len(reports) != 2 {
		t.Fatalf("later live reply reports = %d, want 2", len(reports))
	}
	outcome, _ = decodeReportBody(t, reports[1].BodyJSON)
	if !strings.Contains(outcome, newReplyText) {
		t.Fatalf("later live outcome = %q", outcome)
	}
	push := env.waitPush()
	if push.Kind != "report.done" || push.MissionID != env.missionID {
		t.Fatalf("later live push = %+v", push)
	}
	encodedPush, _ := json.Marshal(push)
	if strings.Contains(string(encodedPush), newReplyText) {
		t.Fatal("later live push payload leaked reply text")
	}
}

func TestObserverSyncMissionNowYieldsToActiveDispatchGate(t *testing.T) {
	nativeRef := "native-sync-gate"
	fixture := newMCodeFixture(t, nativeRef)
	env := newObserverTestEnv(t, "mcode", nativeRef)
	gate := &testDispatchGate{active: true}
	obs := New(env.h, gate, Options{PollInterval: 20 * time.Millisecond, Paths: fixture.paths})
	ctx := context.Background()
	synced, err := obs.SyncMissionNow(ctx, env.missionID, "")
	if err != nil || synced != 0 {
		t.Fatalf("gated sync = %d, %v; want 0, nil", synced, err)
	}
	if got := len(env.reportMessages()); got != 0 {
		t.Fatalf("gated sync reports = %d, want 0", got)
	}
	env.requireNoPush()
	gate.active = false
	synced, err = obs.SyncMissionNow(ctx, env.missionID, "")
	if err != nil || synced != 1 {
		t.Fatalf("ungated sync = %d, %v; want 1, nil", synced, err)
	}
	if got := len(env.reportMessages()); got != 1 {
		t.Fatalf("ungated sync reports = %d, want 1", got)
	}
	env.requireNoPush()
}

func TestAgyTruncatedTranscriptFallsBackToFullFile(t *testing.T) {
	nativeRef := "agy-truncated-1"
	fixture := newAgyFixture(t, nativeRef)
	logsDir := filepath.Join(fixture.paths.AgyBrainDirs[0], nativeRef, ".system_generated", "logs")
	transcript := filepath.Join(logsDir, "transcript.jsonl")
	appendJSONLines(t, transcript, map[string]any{
		"step_index": 2, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
		"created_at": "2026-12-29T00:00:02Z", "content": "截断版本",
		"truncated_fields": []string{"content"},
	})
	appendJSONLines(t, filepath.Join(logsDir, "transcript_full.jsonl"), map[string]any{
		"step_index": 2, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
		"created_at": "2026-12-29T00:00:02Z", "content": "完整版本",
	})
	resolver := newProviderResolver(fixture.paths)
	snapshot := resolver.snapshot(context.Background(), "agy", nativeRef)
	if !snapshot.Found || snapshot.Running {
		t.Fatalf("agy snapshot state = %+v", snapshot)
	}
	if snapshot.Watermark != "agy:2" || snapshot.FinalReply != "完整版本" {
		t.Fatalf("agy truncated fallback = %+v", snapshot)
	}
}

func TestMCodeSkipsToolIntermediateAndThinkingContent(t *testing.T) {
	nativeRef := "mcode-tool-preference"
	fixture := newMCodeFixture(t, nativeRef)
	fixture.setDone("最终答复")
	insertMCodeMessage(t, fixture.paths.MCodeSQLitePath, nativeRef, "msg_tool", 300, "工具中间态", "toolUse")
	resolver := newProviderResolver(fixture.paths)
	snapshot := resolver.snapshot(context.Background(), "mcode", nativeRef)
	if !snapshot.Found || snapshot.Running {
		t.Fatalf("mcode snapshot state = %+v", snapshot)
	}
	if snapshot.FinalReply != "最终答复" || snapshot.Watermark != "mcode:msg_new" {
		t.Fatalf("mcode final preference = %+v", snapshot)
	}
	if strings.Contains(snapshot.FinalReply, "不应输出") || strings.Contains(snapshot.FinalReply, "工具中间态") {
		t.Fatalf("mcode leaked thinking/tool content: %q", snapshot.FinalReply)
	}
}

func TestAgyPublishesFinalizedReplyWhileSummaryStillRunning(t *testing.T) {
	nativeRef := "agy-running-finalized"
	fixture := newAgyFixture(t, nativeRef)
	env := newObserverTestEnv(t, "agy", nativeRef)
	obs := New(env.h, nil, Options{PollInterval: 20 * time.Millisecond, Paths: fixture.paths})
	ctx := context.Background()

	obs.PollOnce(ctx)
	if reports := env.reportMessages(); len(reports) != 0 {
		t.Fatalf("initial poll published %d reports", len(reports))
	}
	fixture.setRunning()
	obs.PollOnce(ctx)
	if got := env.session().State; got != "running" {
		t.Fatalf("session state after summary running = %q", got)
	}
	if reports := env.reportMessages(); len(reports) != 0 {
		t.Fatalf("running poll published %d reports", len(reports))
	}

	const finalizedReply = "运行中仍然定稿的答复"
	logsDir := filepath.Join(fixture.paths.AgyBrainDirs[0], nativeRef, ".system_generated", "logs")
	appendJSONLines(t, filepath.Join(logsDir, "transcript.jsonl"), map[string]any{
		"step_index": 2, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
		"created_at": "2026-12-29T00:00:02Z", "content": finalizedReply,
	})
	obs.PollOnce(ctx)
	reports := env.reportMessages()
	if len(reports) != 1 {
		t.Fatalf("finalized reply while running published %d reports, want 1", len(reports))
	}
	outcome, _ := decodeReportBody(t, reports[0].BodyJSON)
	if !strings.Contains(outcome, finalizedReply) {
		t.Fatalf("finalized running outcome = %q", outcome)
	}
	push := env.waitPush()
	if push.Kind != "report.done" || push.MissionID != env.missionID {
		t.Fatalf("finalized running push = %+v", push)
	}
	obs.mu.Lock()
	baseline := obs.baselines[bindingKey{missionID: env.missionID, slot: testSlot, nativeRef: nativeRef}].watermark
	obs.mu.Unlock()
	if baseline != "agy:2" {
		t.Fatalf("baseline after finalized running reply = %q, want agy:2", baseline)
	}
	for _, state := range wave7f1SessionUpdatedStates(t, env.events(), 0) {
		if state == "idle" {
			t.Fatal("publishing a finalized reply while the summary is running exposed a transient idle session.updated")
		}
	}
	eventsAfterPublish := len(env.events())

	obs.PollOnce(ctx)
	obs.PollOnce(ctx)
	if got := len(env.reportMessages()); got != 1 {
		t.Fatalf("repeat polls after finalized running reply produced %d reports", got)
	}
	if got := env.session().State; got != "running" {
		t.Fatalf("session state still mirrors running summary after repeat polls: %q", got)
	}
	if got := len(env.events()); got != eventsAfterPublish {
		t.Fatalf("repeat polls after finalized running reply appended %d events, want 0", got-eventsAfterPublish)
	}
	env.requireNoPush()
}

func TestAgySkipsToolCallIntermediateTranscriptRecords(t *testing.T) {
	nativeRef := "agy-tool-intermediate"
	fixture := newAgyFixture(t, nativeRef)
	env := newObserverTestEnv(t, "agy", nativeRef)
	obs := New(env.h, nil, Options{PollInterval: 20 * time.Millisecond, Paths: fixture.paths})
	ctx := context.Background()

	obs.PollOnce(ctx)
	fixture.setRunning()
	obs.PollOnce(ctx)
	logsDir := filepath.Join(fixture.paths.AgyBrainDirs[0], nativeRef, ".system_generated", "logs")
	appendJSONLines(t, filepath.Join(logsDir, "transcript.jsonl"), map[string]any{
		"step_index": 2, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
		"created_at": "2026-12-29T00:00:02Z", "content": "工具中间步骤",
		"tool_calls": []map[string]any{{"id": "call-1", "name": "run_command"}},
	})
	resolver := newProviderResolver(fixture.paths)
	snapshot := resolver.snapshot(ctx, "agy", nativeRef)
	if !snapshot.Found || !snapshot.Running {
		t.Fatalf("agy tool intermediate snapshot state = %+v", snapshot)
	}
	if snapshot.Watermark != "agy:1" || snapshot.FinalReply != oldReplyText {
		t.Fatalf("tool_calls record was treated as final reply: %+v", snapshot)
	}
	obs.PollOnce(ctx)
	if reports := env.reportMessages(); len(reports) != 0 {
		t.Fatalf("tool_calls intermediate published %d reports", len(reports))
	}
	env.requireNoPush()
}

// TestObserverSyncMissionNowPublishesFinalizedReplyWhileRunningWithoutConsumingWatermark
// reproduces the cross-path divergence where a manual sync skipped a finalized
// reply that was still marked running but advanced the baseline anyway. The
// following poll then saw the same watermark and the reply was never written.
func TestObserverSyncMissionNowPublishesFinalizedReplyWhileRunningWithoutConsumingWatermark(t *testing.T) {
	nativeRef := "agy-sync-now-running-finalized"
	fixture := newAgyFixture(t, nativeRef)
	env := newObserverTestEnv(t, "agy", nativeRef)
	obs := New(env.h, nil, Options{PollInterval: 20 * time.Millisecond, Paths: fixture.paths})
	ctx := context.Background()

	obs.PollOnce(ctx)
	if reports := env.reportMessages(); len(reports) != 0 {
		t.Fatalf("initial poll published %d reports", len(reports))
	}
	fixture.setRunning()
	obs.PollOnce(ctx)
	if got := env.session().State; got != "running" {
		t.Fatalf("session state after summary running = %q", got)
	}
	if reports := env.reportMessages(); len(reports) != 0 {
		t.Fatalf("running poll published %d reports", len(reports))
	}

	const finalizedReply = "同步时仍在运行但已定稿"
	logsDir := filepath.Join(fixture.paths.AgyBrainDirs[0], nativeRef, ".system_generated", "logs")
	appendJSONLines(t, filepath.Join(logsDir, "transcript.jsonl"), map[string]any{
		"step_index": 2, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
		"created_at": "2026-12-29T00:00:02Z", "content": finalizedReply,
	})
	key := bindingKey{missionID: env.missionID, slot: testSlot, nativeRef: nativeRef}
	baseline := func() string {
		obs.mu.Lock()
		defer obs.mu.Unlock()
		return obs.baselines[key].watermark
	}
	if got := baseline(); got != "agy:1" {
		t.Fatalf("baseline before sync = %q, want agy:1", got)
	}

	synced, err := obs.SyncMissionNow(ctx, env.missionID, "")
	if err != nil {
		t.Fatalf("SyncMissionNow: %v", err)
	}
	if synced != 1 {
		t.Fatalf("SyncMissionNow synced = %d, want 1", synced)
	}
	if got := env.session().State; got != "running" {
		t.Fatalf("session state immediately after SyncMissionNow = %q, want running", got)
	}
	reports := env.reportMessages()
	if len(reports) != 1 {
		t.Fatalf("after SyncMissionNow reports = %d, want 1", len(reports))
	}
	outcome, _ := decodeReportBody(t, reports[0].BodyJSON)
	if !strings.Contains(outcome, finalizedReply) {
		t.Fatalf("synced outcome = %q", outcome)
	}
	if got := baseline(); got != "agy:2" {
		t.Fatalf("baseline after sync = %q, want agy:2", got)
	}
	env.requireNoPush()

	obs.PollOnce(ctx)
	if got := len(env.reportMessages()); got != 1 {
		t.Fatalf("poll after sync produced %d reports, want 1", got)
	}
	if got := env.session().State; got != "running" {
		t.Fatalf("session state after post-sync poll = %q, want running", got)
	}
	if synced, err := obs.SyncMissionNow(ctx, env.missionID, ""); err != nil || synced != 0 {
		t.Fatalf("repeat sync = %d, %v; want 0, nil", synced, err)
	}
	if got := len(env.reportMessages()); got != 1 {
		t.Fatalf("final reports = %d, want exactly 1", got)
	}
}

// TestObserverSyncMissionNowFirstSyncMarksEmptyWatermarkBaseline ensures the
// first manual sync still records an existing baseline when the provider has
// no completed reply yet, so the first subsequent reply is not mistaken for
// first-sight history and silently dropped.
func TestObserverSyncMissionNowFirstSyncMarksEmptyWatermarkBaseline(t *testing.T) {
	nativeRef := "agy-sync-now-empty-baseline"
	fixture := newAgyFixture(t, nativeRef)
	env := newObserverTestEnv(t, "agy", nativeRef)
	obs := New(env.h, nil, Options{PollInterval: 20 * time.Millisecond, Paths: fixture.paths})
	ctx := context.Background()

	transcript := filepath.Join(fixture.paths.AgyBrainDirs[0], nativeRef, ".system_generated", "logs", "transcript.jsonl")
	if err := os.Remove(transcript); err != nil {
		t.Fatalf("remove initial transcript: %v", err)
	}
	synced, err := obs.SyncMissionNow(ctx, env.missionID, "")
	if err != nil || synced != 0 {
		t.Fatalf("empty sync = %d, %v; want 0, nil", synced, err)
	}
	key := bindingKey{missionID: env.missionID, slot: testSlot, nativeRef: nativeRef}
	obs.mu.Lock()
	entry, hasBaseline := obs.baselines[key]
	baseline := entry.watermark
	obs.mu.Unlock()
	if !hasBaseline || baseline != "" {
		t.Fatalf("first sync baseline = %q, present=%v; want a present empty baseline", baseline, hasBaseline)
	}

	fixture.setDone(newReplyText)
	obs.PollOnce(ctx)
	reports := env.reportMessages()
	if len(reports) != 1 {
		t.Fatalf("poll after empty baseline published %d reports, want 1", len(reports))
	}
	outcome, _ := decodeReportBody(t, reports[0].BodyJSON)
	if !strings.Contains(outcome, newReplyText) {
		t.Fatalf("published outcome = %q", outcome)
	}
}

func TestDecideObservation(t *testing.T) {
	reply := "定稿回复"
	cases := []struct {
		name string
		in   observationInput
		want observationDecision
	}{
		{
			name: "dispatch active skips mirror publish and baseline",
			in: observationInput{
				source: observationSourcePoll, hasBaseline: true, lastWatermark: "w1",
				snapshot:       ObservedSnapshot{Found: true, Watermark: "w2", FinalReply: reply, ReplyCompleted: true},
				dispatchActive: true,
			},
			want: observationDecision{Skip: true},
		},
		{
			name: "missing session skips everything",
			in: observationInput{
				source: observationSourceSyncNow, hasBaseline: true, lastWatermark: "w1",
				snapshot: ObservedSnapshot{Found: false, Watermark: "w2", FinalReply: reply, ReplyCompleted: true},
			},
			want: observationDecision{Skip: true},
		},
		{
			name: "first poll establishes empty baseline without publishing",
			in: observationInput{
				source: observationSourcePoll, hasBaseline: false,
				snapshot: ObservedSnapshot{Found: true},
			},
			want: observationDecision{DesiredState: "idle", AdvanceBaseline: true, Baseline: ""},
		},
		{
			name: "first poll with historical reply only establishes baseline",
			in: observationInput{
				source: observationSourcePoll, hasBaseline: false,
				snapshot: ObservedSnapshot{Found: true, Watermark: "w1", FinalReply: reply, ReplyCompleted: true},
			},
			want: observationDecision{DesiredState: "idle", AdvanceBaseline: true, Baseline: "w1"},
		},
		{
			name: "first poll mirrors running state",
			in: observationInput{
				source: observationSourcePoll, hasBaseline: false,
				snapshot: ObservedSnapshot{Found: true, Running: true, Watermark: "w1"},
			},
			want: observationDecision{
				DesiredState: "running", AdvanceBaseline: true, Baseline: "w1", BaselinePending: true,
			},
		},
		{
			name: "first sync publishes finalized reply silently",
			in: observationInput{
				source: observationSourceSyncNow, hasBaseline: false,
				snapshot: ObservedSnapshot{Found: true, Watermark: "w1", FinalReply: reply, ReplyCompleted: true},
			},
			want: observationDecision{
				DesiredState: "idle", Publish: true, SilentPush: true,
				AdvanceBaseline: true, Baseline: "w1",
			},
		},
		{
			name: "first sync publishes running finalized reply silently",
			in: observationInput{
				source: observationSourceSyncNow, hasBaseline: false,
				snapshot: ObservedSnapshot{
					Found: true, Running: true, ReplyCompleted: true, Watermark: "w2", FinalReply: reply,
				},
			},
			want: observationDecision{
				DesiredState: "running", Publish: true, SilentPush: true,
				AdvanceBaseline: true, Baseline: "w2",
			},
		},
		{
			name: "first sync running unfinalized advances baseline without publishing",
			in: observationInput{
				source: observationSourceSyncNow, hasBaseline: false,
				snapshot: ObservedSnapshot{
					Found: true, Running: true, ReplyCompleted: false, Watermark: "w2", FinalReply: "partial",
				},
			},
			want: observationDecision{
				DesiredState: "running", AdvanceBaseline: true, Baseline: "w2", BaselinePending: true,
			},
		},
		{
			name: "first sync without reply marks empty baseline",
			in: observationInput{
				source: observationSourceSyncNow, hasBaseline: false,
				snapshot: ObservedSnapshot{Found: true},
			},
			want: observationDecision{DesiredState: "idle", AdvanceBaseline: true, Baseline: ""},
		},
		{
			name: "first sync with empty final reply advances baseline",
			in: observationInput{
				source: observationSourceSyncNow, hasBaseline: false,
				snapshot: ObservedSnapshot{Found: true, Watermark: "w1", FinalReply: "  "},
			},
			want: observationDecision{
				DesiredState: "idle", AdvanceBaseline: true, Baseline: "w1", BaselinePending: true,
			},
		},
		{
			name: "same watermark does not republish or advance",
			in: observationInput{
				source: observationSourcePoll, hasBaseline: true, lastWatermark: "w1",
				snapshot: ObservedSnapshot{Found: true, Watermark: "w1", FinalReply: reply, ReplyCompleted: true},
			},
			want: observationDecision{DesiredState: "idle"},
		},
		{
			name: "pending baseline publishes finalized same watermark in poll",
			in: observationInput{
				source: observationSourcePoll, hasBaseline: true, lastWatermark: "w1", baselinePending: true,
				snapshot: ObservedSnapshot{Found: true, Watermark: "w1", FinalReply: reply, ReplyCompleted: true},
			},
			want: observationDecision{
				DesiredState: "idle", Publish: true, AdvanceBaseline: true, Baseline: "w1",
			},
		},
		{
			name: "pending baseline publishes finalized same watermark while running",
			in: observationInput{
				source: observationSourcePoll, hasBaseline: true, lastWatermark: "w1", baselinePending: true,
				snapshot: ObservedSnapshot{
					Found: true, Running: true, Watermark: "w1", FinalReply: reply, ReplyCompleted: true,
				},
			},
			want: observationDecision{
				DesiredState: "running", Publish: true, AdvanceBaseline: true, Baseline: "w1",
			},
		},
		{
			name: "pending baseline stays pending while same watermark is unfinalized",
			in: observationInput{
				source: observationSourcePoll, hasBaseline: true, lastWatermark: "w1", baselinePending: true,
				snapshot: ObservedSnapshot{
					Found: true, Running: true, Watermark: "w1", FinalReply: "partial", ReplyCompleted: false,
				},
			},
			want: observationDecision{DesiredState: "running"},
		},
		{
			name: "pending baseline same watermark sync publishes silently",
			in: observationInput{
				source: observationSourceSyncNow, hasBaseline: true, lastWatermark: "w1", baselinePending: true,
				snapshot: ObservedSnapshot{
					Found: true, Running: true, Watermark: "w1", FinalReply: reply, ReplyCompleted: true,
				},
			},
			want: observationDecision{
				DesiredState: "running", Publish: true, SilentPush: true,
				AdvanceBaseline: true, Baseline: "w1",
			},
		},
		{
			name: "confirmed baseline same watermark sync attempts publish",
			in: observationInput{
				source: observationSourceSyncNow, hasBaseline: true, lastWatermark: "w1",
				snapshot: ObservedSnapshot{Found: true, Watermark: "w1", FinalReply: reply, ReplyCompleted: true},
			},
			want: observationDecision{
				DesiredState: "idle", Publish: true, SilentPush: true,
				AdvanceBaseline: true, Baseline: "w1",
			},
		},
		{
			name: "confirmed baseline same watermark sync unfinalized does not publish",
			in: observationInput{
				source: observationSourceSyncNow, hasBaseline: true, lastWatermark: "w1",
				snapshot: ObservedSnapshot{
					Found: true, Running: true, Watermark: "w1", FinalReply: "partial", ReplyCompleted: false,
				},
			},
			want: observationDecision{DesiredState: "running"},
		},
		{
			name: "new finalized idle reply publishes and advances",
			in: observationInput{
				source: observationSourcePoll, hasBaseline: true, lastWatermark: "w1",
				snapshot: ObservedSnapshot{Found: true, Watermark: "w2", FinalReply: reply, ReplyCompleted: true},
			},
			want: observationDecision{
				DesiredState: "idle", Publish: true, AdvanceBaseline: true, Baseline: "w2",
			},
		},
		{
			name: "new running finalized reply publishes in poll",
			in: observationInput{
				source: observationSourcePoll, hasBaseline: true, lastWatermark: "w1",
				snapshot: ObservedSnapshot{
					Found: true, Running: true, ReplyCompleted: true, Watermark: "w2", FinalReply: reply,
				},
			},
			want: observationDecision{
				DesiredState: "running", Publish: true, AdvanceBaseline: true, Baseline: "w2",
			},
		},
		{
			name: "new running unfinalized reply is left for later",
			in: observationInput{
				source: observationSourcePoll, hasBaseline: true, lastWatermark: "w1",
				snapshot: ObservedSnapshot{
					Found: true, Running: true, ReplyCompleted: false, Watermark: "w2", FinalReply: reply,
				},
			},
			want: observationDecision{DesiredState: "running"},
		},
		{
			name: "new watermark with blank final reply is left for later",
			in: observationInput{
				source: observationSourcePoll, hasBaseline: true, lastWatermark: "w1",
				snapshot: ObservedSnapshot{
					Found: true, Watermark: "w2", FinalReply: "   ", ReplyCompleted: true,
				},
			},
			want: observationDecision{DesiredState: "idle"},
		},
		{
			name: "sync new running finalized reply publishes silently",
			in: observationInput{
				source: observationSourceSyncNow, hasBaseline: true, lastWatermark: "w1",
				snapshot: ObservedSnapshot{
					Found: true, Running: true, ReplyCompleted: true, Watermark: "w2", FinalReply: reply,
				},
			},
			want: observationDecision{
				DesiredState: "running", Publish: true, SilentPush: true,
				AdvanceBaseline: true, Baseline: "w2",
			},
		},
		{
			name: "sync new running unfinalized reply does not consume watermark",
			in: observationInput{
				source: observationSourceSyncNow, hasBaseline: true, lastWatermark: "w1",
				snapshot: ObservedSnapshot{
					Found: true, Running: true, ReplyCompleted: false, Watermark: "w2", FinalReply: reply,
				},
			},
			want: observationDecision{DesiredState: "running"},
		},
		{
			name: "sync new blank final reply does not consume watermark",
			in: observationInput{
				source: observationSourceSyncNow, hasBaseline: true, lastWatermark: "w1",
				snapshot: ObservedSnapshot{Found: true, Watermark: "w2", FinalReply: ""},
			},
			want: observationDecision{DesiredState: "idle"},
		},
		{
			name: "empty baseline publishes the first new reply",
			in: observationInput{
				source: observationSourcePoll, hasBaseline: true, lastWatermark: "",
				snapshot: ObservedSnapshot{Found: true, Watermark: "w1", FinalReply: reply, ReplyCompleted: true},
			},
			want: observationDecision{
				DesiredState: "idle", Publish: true, AdvanceBaseline: true, Baseline: "w1",
			},
		},
		{
			name: "empty watermark after baseline does nothing",
			in: observationInput{
				source: observationSourceSyncNow, hasBaseline: true, lastWatermark: "w1",
				snapshot: ObservedSnapshot{Found: true, FinalReply: reply, ReplyCompleted: true},
			},
			want: observationDecision{DesiredState: "idle"},
		},
		{
			name: "codex-style idle without ReplyCompleted publishes in poll",
			in: observationInput{
				source: observationSourcePoll, hasBaseline: true, lastWatermark: "w1",
				snapshot: ObservedSnapshot{Found: true, Watermark: "w2", FinalReply: reply},
			},
			want: observationDecision{
				DesiredState: "idle", Publish: true, AdvanceBaseline: true, Baseline: "w2",
			},
		},
		{
			name: "codex-style idle without ReplyCompleted first sync publishes silently",
			in: observationInput{
				source: observationSourceSyncNow, hasBaseline: false,
				snapshot: ObservedSnapshot{Found: true, Watermark: "w2", FinalReply: reply},
			},
			want: observationDecision{
				DesiredState: "idle", Publish: true, SilentPush: true,
				AdvanceBaseline: true, Baseline: "w2",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := decideObservation(tc.in)
			if got != tc.want {
				t.Fatalf("decideObservation() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

type recordingObserverHub struct {
	listCalls    int
	syncCalls    int
	publishCalls int
	bindings     []core.ObservedSessionBinding
}

func (h *recordingObserverHub) ListObservedSessionBindings(context.Context) ([]core.ObservedSessionBinding, error) {
	h.listCalls++
	return h.bindings, nil
}

func (h *recordingObserverHub) SyncObservedSessionState(context.Context, string, string, string, string) error {
	h.syncCalls++
	return nil
}

func (h *recordingObserverHub) PublishObservedTurnReport(context.Context, core.ObservedTurnReportInput) (bool, error) {
	h.publishCalls++
	return true, nil
}

func TestObserverDispatchFinishedUncommittedReturnsBeforeListingBindings(t *testing.T) {
	hub := &recordingObserverHub{bindings: []core.ObservedSessionBinding{{
		MissionID: "m1", Slot: testSlot, SessionID: testSessionID, NativeRef: "native-1",
	}}}
	obs := New(hub, nil, Options{Paths: emptyPaths(t.TempDir())})
	obs.OnDispatchFinished("m1", testSlot, "native-1", false)
	if hub.listCalls != 0 || hub.syncCalls != 0 || hub.publishCalls != 0 {
		t.Fatalf("uncommitted hook touched hub: list=%d sync=%d publish=%d",
			hub.listCalls, hub.syncCalls, hub.publishCalls)
	}
	obs.mu.Lock()
	baselineCount := len(obs.baselines)
	obs.mu.Unlock()
	if baselineCount != 0 {
		t.Fatalf("uncommitted hook recorded %d baselines", baselineCount)
	}
}

func TestObserverUncommittedDispatchHookLeavesWatermarkForLaterPoll(t *testing.T) {
	nativeRef := "mcode-uncommitted-hook"
	fixture := newMCodeFixture(t, nativeRef)
	env := newObserverTestEnv(t, "mcode", nativeRef)
	gate := &testDispatchGate{}
	obs := New(env.h, gate, Options{PollInterval: 20 * time.Millisecond, Paths: fixture.paths})
	ctx := context.Background()
	obs.PollOnce(ctx)
	key := bindingKey{missionID: env.missionID, slot: testSlot, nativeRef: nativeRef}
	baseline := func() string {
		obs.mu.Lock()
		defer obs.mu.Unlock()
		return obs.baselines[key].watermark
	}
	if got := baseline(); got != "mcode:msg_old" {
		t.Fatalf("initial baseline = %q, want mcode:msg_old", got)
	}

	gate.active = true
	fixture.setRunning()
	obs.PollOnce(ctx)
	fixture.setDone(newReplyText)
	obs.PollOnce(ctx)
	if got := len(env.reportMessages()); got != 0 {
		t.Fatalf("observer published %d reports while own dispatch was active", got)
	}

	// The manager calls the hook with committed=false when the terminal report
	// was not committed. The observer must not consume the reply watermark.
	obs.OnDispatchFinished(env.missionID, testSlot, nativeRef, false)
	if got := baseline(); got != "mcode:msg_old" {
		t.Fatalf("uncommitted hook advanced baseline to %q, want mcode:msg_old", got)
	}

	gate.active = false
	obs.PollOnce(ctx)
	reports := env.reportMessages()
	if len(reports) != 1 {
		t.Fatalf("poll after uncommitted hook published %d reports, want 1", len(reports))
	}
	outcome, _ := decodeReportBody(t, reports[0].BodyJSON)
	if !strings.Contains(outcome, newReplyText) {
		t.Fatalf("published outcome = %q", outcome)
	}
	if got := baseline(); got != "mcode:msg_new" {
		t.Fatalf("baseline after later poll = %q, want mcode:msg_new", got)
	}
	push := env.waitPush()
	if push.Kind != "report.done" || push.MissionID != env.missionID {
		t.Fatalf("later poll push = %+v", push)
	}
	obs.PollOnce(ctx)
	if got := len(env.reportMessages()); got != 1 {
		t.Fatalf("repeat poll after recovery produced %d reports, want 1", got)
	}
}

// TestObserverOwnershipRejectedPublishDoesNotConsumeWatermark reproduces the
// combination of the write-transaction ownership guard with watermark
// advancement: publication is skipped while a local turn owns the session, so
// the old baseline must be kept for a later retry instead of consuming the
// unpublished reply forever.
func TestObserverOwnershipRejectedPublishDoesNotConsumeWatermark(t *testing.T) {
	nativeRef := "mcode-ownership-retry"
	fixture := newMCodeFixture(t, nativeRef)
	env := newObserverTestEnv(t, "mcode", nativeRef)
	gate := &testDispatchGate{} // always false: only core ownership blocks publication
	obs := New(env.h, gate, Options{PollInterval: 20 * time.Millisecond, Paths: fixture.paths})
	ctx := context.Background()
	key := bindingKey{missionID: env.missionID, slot: testSlot, nativeRef: nativeRef}
	baseline := func() string {
		obs.mu.Lock()
		defer obs.mu.Unlock()
		return obs.baselines[key].watermark
	}

	obs.PollOnce(ctx)
	if got := baseline(); got != "mcode:msg_old" {
		t.Fatalf("initial baseline = %q, want mcode:msg_old", got)
	}
	fixture.setDone(newReplyText)
	// A local turn starts owning the session; the gate itself stays false so the
	// core write-transaction ownership guard is what rejects the publication.
	now := time.Now().UTC().UnixMilli()
	if err := env.st.Write(ctx, func(q *store.Queries) error {
		sess, err := q.GetSession(ctx, testSessionID)
		if err != nil {
			return err
		}
		sess.State = "running"
		sess.ActiveTurnID = "trn_ownership_retry"
		sess.Rev++
		sess.UpdatedAt = now
		return q.SaveSession(ctx, sess)
	}); err != nil {
		t.Fatalf("mark local turn active: %v", err)
	}
	owned := env.session()

	obs.PollOnce(ctx)
	if got := len(env.reportMessages()); got != 0 {
		t.Fatalf("ownership-rejected poll published %d reports, want 0", got)
	}
	after := env.session()
	if after.State != "running" || after.ActiveTurnID != "trn_ownership_retry" ||
		after.Rev != owned.Rev || after.UpdatedAt != owned.UpdatedAt {
		t.Fatalf("ownership-rejected poll clobbered local turn: before=%+v after=%+v", owned, after)
	}
	if got := baseline(); got != "mcode:msg_old" {
		t.Fatalf("ownership-rejected publish advanced baseline to %q, want mcode:msg_old", got)
	}
	env.requireNoPush()

	// Once the local turn releases ownership, the pending external reply must
	// still publish exactly once and advance the baseline.
	if err := env.h.FinishExecution(ctx, protocol.ExecutionFinish{SessionID: testSessionID, State: "running"}); err != nil {
		t.Fatalf("FinishExecution: %v", err)
	}
	released := env.session()
	if released.ActiveTurnID != "" || released.State != "running" {
		t.Fatalf("session after FinishExecution = %+v", released)
	}
	obs.PollOnce(ctx)
	reports := env.reportMessages()
	if len(reports) != 1 {
		t.Fatalf("poll after ownership release published %d reports, want 1", len(reports))
	}
	outcome, _ := decodeReportBody(t, reports[0].BodyJSON)
	if !strings.Contains(outcome, newReplyText) {
		t.Fatalf("recovered outcome = %q", outcome)
	}
	if got := baseline(); got != "mcode:msg_new" {
		t.Fatalf("baseline after recovered poll = %q, want mcode:msg_new", got)
	}
	if got := env.session().State; got != "idle" {
		t.Fatalf("session state after recovered poll = %q, want idle", got)
	}
	push := env.waitPush()
	if push.Kind != "report.done" || push.MissionID != env.missionID {
		t.Fatalf("recovered push = %+v", push)
	}
	obs.PollOnce(ctx)
	if got := len(env.reportMessages()); got != 1 {
		t.Fatalf("repeat poll after recovery produced %d reports, want 1", got)
	}
}

// flipAfterFirstDispatchGate reports the seat as unowned on the first check
// of a pass and owned on every later check, reproducing a local dispatch that
// starts after the observer's initial ownership check.
type flipAfterFirstDispatchGate struct {
	calls           int
	activeFromNowOn bool
}

func (g *flipAfterFirstDispatchGate) HasActiveDispatch(_, _ string) bool {
	g.calls++
	if g.calls == 1 {
		return false
	}
	return g.activeFromNowOn
}

func TestObserverGateFlipWindowPreservesActiveLocalTurn(t *testing.T) {
	nativeRef := "mcode-gate-flip"
	fixture := newMCodeFixture(t, nativeRef)
	env := newObserverTestEnv(t, "mcode", nativeRef)
	gate := &flipAfterFirstDispatchGate{}
	obs := New(env.h, gate, Options{PollInterval: 20 * time.Millisecond, Paths: fixture.paths})
	ctx := context.Background()
	key := bindingKey{missionID: env.missionID, slot: testSlot, nativeRef: nativeRef}

	obs.PollOnce(ctx)
	gate.calls = 0
	fixture.setRunning()
	obs.PollOnce(ctx)
	if got := env.session().State; got != "running" {
		t.Fatalf("session state after running poll = %q", got)
	}

	fixture.setDone(newReplyText)
	// Simulate a local dispatch starting inside the observer's gate window: the
	// first HasActiveDispatch check is still false, while the session row is
	// already owned by a local running turn.
	now := time.Now().UTC().UnixMilli()
	if err := env.st.Write(ctx, func(q *store.Queries) error {
		sess, err := q.GetSession(ctx, testSessionID)
		if err != nil {
			return err
		}
		sess.State = "running"
		sess.ActiveTurnID = "trn_gate_flip"
		sess.Rev++
		sess.UpdatedAt = now
		return q.SaveSession(ctx, sess)
	}); err != nil {
		t.Fatalf("mark local turn active: %v", err)
	}
	owned := env.session()
	obs.mu.Lock()
	baselineBefore := obs.baselines[key].watermark
	obs.mu.Unlock()

	gate.calls = 0
	gate.activeFromNowOn = true
	obs.PollOnce(ctx)

	after := env.session()
	if after.State != "running" || after.ActiveTurnID != "trn_gate_flip" ||
		after.Rev != owned.Rev || after.UpdatedAt != owned.UpdatedAt {
		t.Fatalf("gate-flip poll clobbered local running turn: before=%+v after=%+v", owned, after)
	}
	if got := len(env.reportMessages()); got != 0 {
		t.Fatalf("gate-flip poll published %d reports while local dispatch was active", got)
	}
	obs.mu.Lock()
	baselineAfter := obs.baselines[key].watermark
	obs.mu.Unlock()
	if baselineAfter != baselineBefore {
		t.Fatalf("gate-flip poll advanced baseline from %q to %q", baselineBefore, baselineAfter)
	}
	env.requireNoPush()

	// Release the local turn; the pending external reply must still publish once.
	if err := env.h.FinishExecution(ctx, protocol.ExecutionFinish{SessionID: testSessionID, State: "running"}); err != nil {
		t.Fatalf("FinishExecution: %v", err)
	}
	released := env.session()
	if released.ActiveTurnID != "" || released.State != "running" {
		t.Fatalf("session after FinishExecution = %+v", released)
	}
	gate.calls = 0
	gate.activeFromNowOn = false
	obs.PollOnce(ctx)
	reports := env.reportMessages()
	if len(reports) != 1 {
		t.Fatalf("poll after local turn release published %d reports, want 1", len(reports))
	}
	outcome, _ := decodeReportBody(t, reports[0].BodyJSON)
	if !strings.Contains(outcome, newReplyText) {
		t.Fatalf("recovered outcome = %q", outcome)
	}
	if got := env.session().State; got != "idle" {
		t.Fatalf("session state after recovered poll = %q, want idle", got)
	}
	push := env.waitPush()
	if push.Kind != "report.done" || push.MissionID != env.missionID {
		t.Fatalf("recovered push = %+v", push)
	}
	obs.mu.Lock()
	finalBaseline := obs.baselines[key].watermark
	obs.mu.Unlock()
	if finalBaseline != "mcode:msg_new" {
		t.Fatalf("final baseline = %q, want mcode:msg_new", finalBaseline)
	}
}

func TestNormalizeProviderKindUsesEngineRegistryAliases(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"agy", "agy"},
		{"antigravity", "agy"},
		{" ANTIGRAVITY ", "agy"},
		{"codex", "codex"},
		{" Codex ", "codex"},
		{"dsh", "dsh"},
		{"dsf", "dsh"},
		{"deepseek", "dsh"},
		{"deepseek-flash", "dsh"},
		{" DeepSeek-Flash ", "dsh"},
		{"mcode", "mcode"},
		{"m4", "mcode"},
		{"minimax", "mcode"},
		{"minimax-code", "mcode"},
		{" MiniMax-Code ", "mcode"},
		{"unknown-engine", ""},
		{"none", ""},
		{"", ""},
		{"   ", ""},
	}
	for _, tc := range cases {
		if got := normalizeProviderKind(tc.raw); got != tc.want {
			t.Errorf("normalizeProviderKind(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}
