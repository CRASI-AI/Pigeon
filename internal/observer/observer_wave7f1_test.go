package observer

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pigeon/internal/core"
	"pigeon/internal/rosqlite"
	"pigeon/internal/store"
)

type mcodeSeedRow struct {
	msgID        string
	createdAtMS  int64
	content      string
	finishReason string
}

func wave7f1MCodeSchema(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := db.Exec(`CREATE TABLE local_runtime_sessions (
		session_id TEXT PRIMARY KEY, status TEXT)`); err != nil {
		t.Fatalf("create mcode sessions: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE local_runtime_message_rows (
		id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT NOT NULL, msg_id TEXT NOT NULL,
		role TEXT, created_at_ms INTEGER NOT NULL, data_json TEXT NOT NULL)`); err != nil {
		t.Fatalf("create mcode messages: %v", err)
	}
}

func wave7f1MCodePayload(t *testing.T, row mcodeSeedRow) string {
	t.Helper()
	payload := map[string]any{
		"msg_id": row.msgID, "role": "assistant", "msg_content": row.content,
		"thinking_content": "不应输出",
	}
	if row.finishReason != "" {
		payload["finish_reason"] = row.finishReason
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal mcode payload: %v", err)
	}
	return string(raw)
}

// wave7f1SeedMCodeDB creates a standalone mcode runtime database with one
// session row and assistant message rows, then closes it so all writes are
// checkpointed into the main database file.
func wave7f1SeedMCodeDB(t *testing.T, dbPath, nativeRef, status string, rows []mcodeSeedRow) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatalf("mkdir mcode: %v", err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("create mcode db: %v", err)
	}
	wave7f1MCodeSchema(t, db)
	if _, err := db.Exec(`INSERT INTO local_runtime_sessions(session_id,status) VALUES (?,?)`,
		nativeRef, status); err != nil {
		_ = db.Close()
		t.Fatalf("seed mcode session: %v", err)
	}
	for _, row := range rows {
		if _, err := db.Exec(`INSERT INTO local_runtime_message_rows
			(session_id,msg_id,role,created_at_ms,data_json) VALUES (?,?,?,?,?)`,
			nativeRef, row.msgID, "assistant", row.createdAtMS, wave7f1MCodePayload(t, row)); err != nil {
			_ = db.Close()
			t.Fatalf("seed mcode message %s: %v", row.msgID, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close mcode db: %v", err)
	}
}

func wave7f1MCodePaths(t *testing.T, dbPath string) ProviderPaths {
	t.Helper()
	base := t.TempDir()
	paths := emptyPaths(base)
	paths.MCodeSQLitePath = dbPath
	return paths
}

func TestMCodeSnapshotFinalReplyWhileStatusRunning(t *testing.T) {
	ctx := context.Background()
	const finalReply = "主库状态仍为运行中时的定稿回复"

	t.Run("started status with final row returns completed reply", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "mcode", "runtime-state.sqlite")
		wave7f1SeedMCodeDB(t, dbPath, "mcode-started-final", "started", []mcodeSeedRow{
			{msgID: "msg_final", createdAtMS: 200, content: finalReply, finishReason: "stop"},
		})
		resolver := newProviderResolver(wave7f1MCodePaths(t, dbPath))
		snapshot := resolver.snapshot(ctx, "mcode", "mcode-started-final")
		if !snapshot.Found || !snapshot.Running || !snapshot.ReplyCompleted {
			t.Fatalf("mcode started final snapshot = %+v, want Found/Running/ReplyCompleted", snapshot)
		}
		if snapshot.FinalReply != finalReply || snapshot.Watermark != "mcode:msg_final" {
			t.Fatalf("mcode started final reply = %+v", snapshot)
		}
	})

	t.Run("running status with final row returns completed reply", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "mcode", "runtime-state.sqlite")
		wave7f1SeedMCodeDB(t, dbPath, "mcode-running-final", "running", []mcodeSeedRow{
			{msgID: "msg_final", createdAtMS: 200, content: finalReply, finishReason: "stop"},
		})
		resolver := newProviderResolver(wave7f1MCodePaths(t, dbPath))
		snapshot := resolver.snapshot(ctx, "mcode", "mcode-running-final")
		if !snapshot.Found || !snapshot.Running || !snapshot.ReplyCompleted {
			t.Fatalf("mcode running final snapshot = %+v, want Found/Running/ReplyCompleted", snapshot)
		}
		if snapshot.FinalReply != finalReply || snapshot.Watermark != "mcode:msg_final" {
			t.Fatalf("mcode running final reply = %+v", snapshot)
		}
	})

	t.Run("tool-only row keeps fallback but is not completed", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "mcode", "runtime-state.sqlite")
		wave7f1SeedMCodeDB(t, dbPath, "mcode-tool-only", "running", []mcodeSeedRow{
			{msgID: "msg_tool", createdAtMS: 300, content: "工具中间态", finishReason: "toolUse"},
		})
		resolver := newProviderResolver(wave7f1MCodePaths(t, dbPath))
		snapshot := resolver.snapshot(ctx, "mcode", "mcode-tool-only")
		if !snapshot.Found || !snapshot.Running {
			t.Fatalf("mcode tool-only snapshot = %+v, want Found/Running", snapshot)
		}
		if snapshot.ReplyCompleted {
			t.Fatalf("mcode tool-only snapshot marked ReplyCompleted: %+v", snapshot)
		}
		if snapshot.FinalReply != "工具中间态" || snapshot.Watermark != "mcode:msg_tool" {
			t.Fatalf("mcode tool-only fallback = %+v", snapshot)
		}
	})

	t.Run("idle status with final row is completed", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "mcode", "runtime-state.sqlite")
		wave7f1SeedMCodeDB(t, dbPath, "mcode-idle-final", "idle", []mcodeSeedRow{
			{msgID: "msg_final", createdAtMS: 200, content: finalReply, finishReason: "stop"},
		})
		resolver := newProviderResolver(wave7f1MCodePaths(t, dbPath))
		snapshot := resolver.snapshot(ctx, "mcode", "mcode-idle-final")
		if !snapshot.Found || snapshot.Running || !snapshot.ReplyCompleted {
			t.Fatalf("mcode idle final snapshot = %+v, want Found/!Running/ReplyCompleted", snapshot)
		}
		if snapshot.FinalReply != finalReply || snapshot.Watermark != "mcode:msg_final" {
			t.Fatalf("mcode idle final reply = %+v", snapshot)
		}
	})

	t.Run("tool row then older final row prefers final reply", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "mcode", "runtime-state.sqlite")
		wave7f1SeedMCodeDB(t, dbPath, "mcode-tool-then-final", "running", []mcodeSeedRow{
			{msgID: "msg_final", createdAtMS: 200, content: finalReply, finishReason: "stop"},
			{msgID: "msg_tool", createdAtMS: 300, content: "工具中间态", finishReason: "toolUse"},
		})
		resolver := newProviderResolver(wave7f1MCodePaths(t, dbPath))
		snapshot := resolver.snapshot(ctx, "mcode", "mcode-tool-then-final")
		if !snapshot.Found || !snapshot.Running || !snapshot.ReplyCompleted {
			t.Fatalf("mcode tool-then-final snapshot = %+v, want Found/Running/ReplyCompleted", snapshot)
		}
		if snapshot.FinalReply != finalReply || snapshot.Watermark != "mcode:msg_final" {
			t.Fatalf("mcode tool-then-final reply = %+v", snapshot)
		}
	})
}

// TestMCodeSnapshotReadsFinalReplyDespiteWALLag covers the production WAL-only
// idle transition: MiniMax keeps its SQLite database in WAL mode with
// autocheckpoint disabled, so the session status update (idle) may live only in
// the -wal file while the main database still holds the stale "started" status
// and the finalized assistant row. The shared read-only opener must expose the
// WAL-visible idle state, and the snapshot must still carry the finalized reply
// with completed semantics. A copy of the main file alone, without any WAL
// sidecar, proves the fixture is genuinely WAL-lagged and still says "started".
func TestMCodeSnapshotReadsFinalReplyDespiteWALLag(t *testing.T) {
	ctx := context.Background()
	const (
		nativeRef  = "mcode-wal-lag"
		finalReply = "WAL 滞后期间已落主库的终报"
	)
	dbPath := filepath.Join(t.TempDir(), "mcode", "runtime-state.sqlite")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatalf("mkdir mcode: %v", err)
	}

	// Phase 1: write the schema, the "started" status and the final assistant
	// row in WAL mode, checkpoint explicitly and close the connection so the
	// main database file contains both rows.
	seed, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open mcode seed writer: %v", err)
	}
	seed.SetMaxOpenConns(1)
	var mode string
	if err := seed.QueryRow(`PRAGMA journal_mode=WAL`).Scan(&mode); err != nil {
		_ = seed.Close()
		t.Fatalf("enable WAL: %v", err)
	}
	if strings.ToLower(mode) != "wal" {
		_ = seed.Close()
		t.Fatalf("journal_mode = %q, want wal", mode)
	}
	if _, err := seed.Exec(`PRAGMA wal_autocheckpoint=0`); err != nil {
		_ = seed.Close()
		t.Fatalf("disable autocheckpoint: %v", err)
	}
	wave7f1MCodeSchema(t, seed)
	if _, err := seed.Exec(`INSERT INTO local_runtime_sessions(session_id,status) VALUES (?,?)`,
		nativeRef, "started"); err != nil {
		_ = seed.Close()
		t.Fatalf("seed session: %v", err)
	}
	finalRow := mcodeSeedRow{msgID: "msg_final", createdAtMS: 200, content: finalReply, finishReason: "stop"}
	if _, err := seed.Exec(`INSERT INTO local_runtime_message_rows
		(session_id,msg_id,role,created_at_ms,data_json) VALUES (?,?,?,?,?)`,
		nativeRef, finalRow.msgID, "assistant", finalRow.createdAtMS, wave7f1MCodePayload(t, finalRow)); err != nil {
		_ = seed.Close()
		t.Fatalf("seed final row: %v", err)
	}
	var busy, logFrames, checkpointed int
	if err := seed.QueryRow(`PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logFrames, &checkpointed); err != nil {
		_ = seed.Close()
		t.Fatalf("checkpoint seed: %v", err)
	}
	if err := seed.Close(); err != nil {
		t.Fatalf("close seed writer: %v", err)
	}

	// Phase 2: keep a writer open with autocheckpoint disabled and update the
	// status to idle. This write lands only in the -wal file; the main database
	// still holds the stale "started" status.
	writer, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open mcode live writer: %v", err)
	}
	writer.SetMaxOpenConns(1)
	if err := writer.QueryRow(`PRAGMA journal_mode=WAL`).Scan(&mode); err != nil {
		_ = writer.Close()
		t.Fatalf("re-enable WAL: %v", err)
	}
	if _, err := writer.Exec(`PRAGMA wal_autocheckpoint=0`); err != nil {
		_ = writer.Close()
		t.Fatalf("disable live autocheckpoint: %v", err)
	}
	if _, err := writer.Exec(`UPDATE local_runtime_sessions SET status=? WHERE session_id=?`,
		"idle", nativeRef); err != nil {
		_ = writer.Close()
		t.Fatalf("write uncheckpointed idle status: %v", err)
	}
	walInfo, err := os.Stat(dbPath + "-wal")
	if err != nil || walInfo.Size() == 0 {
		_ = writer.Close()
		t.Fatalf("expected a non-empty WAL file for the lag fixture, stat err=%v", err)
	}

	// Prove the lag from the main file alone: copy it into an isolated
	// directory with no -wal/-shm sidecar. That copy still carries "started"
	// even though the live writer has already committed "idle" to its WAL.
	mainOnlyPath := filepath.Join(t.TempDir(), "main-only.sqlite")
	mainBytes, err := os.ReadFile(dbPath)
	if err != nil {
		_ = writer.Close()
		t.Fatalf("read main database bytes: %v", err)
	}
	if err := os.WriteFile(mainOnlyPath, mainBytes, 0o600); err != nil {
		_ = writer.Close()
		t.Fatalf("write main-only copy: %v", err)
	}
	immutable, err := rosqlite.OpenImmutable(mainOnlyPath)
	if err != nil {
		_ = writer.Close()
		t.Fatalf("open isolated main-only copy: %v", err)
	}
	var mainStatus string
	if err := immutable.QueryRow(`SELECT status FROM local_runtime_sessions WHERE session_id=?`, nativeRef).Scan(&mainStatus); err != nil {
		_ = immutable.Close()
		_ = writer.Close()
		t.Fatalf("read main status: %v", err)
	}
	if err := immutable.Close(); err != nil {
		_ = writer.Close()
		t.Fatalf("close immutable reader: %v", err)
	}
	if mainStatus != "started" {
		_ = writer.Close()
		t.Fatalf("main-only copy status = %q, want stale started while WAL is uncheckpointed", mainStatus)
	}

	resolver := newProviderResolver(wave7f1MCodePaths(t, dbPath))
	snapshot := resolver.snapshot(ctx, "mcode", nativeRef)
	if !snapshot.Found || snapshot.Running || !snapshot.ReplyCompleted {
		_ = writer.Close()
		t.Fatalf("WAL-lag mcode snapshot = %+v, want Found/!Running/ReplyCompleted", snapshot)
	}
	if snapshot.FinalReply != finalReply || snapshot.Watermark != "mcode:msg_final" {
		_ = writer.Close()
		t.Fatalf("WAL-lag mcode reply = %+v", snapshot)
	}

	// Once the writer closes, SQLite checkpoints the idle update into the main
	// database; the snapshot must remain idle with the same finalized reply.
	if err := writer.Close(); err != nil {
		t.Fatalf("close live writer: %v", err)
	}
	after := resolver.snapshot(ctx, "mcode", nativeRef)
	if !after.Found || after.Running || !after.ReplyCompleted {
		t.Fatalf("post-checkpoint mcode snapshot = %+v, want Found/!Running/ReplyCompleted", after)
	}
	if after.FinalReply != finalReply || after.Watermark != "mcode:msg_final" {
		t.Fatalf("post-checkpoint mcode reply = %+v", after)
	}
}

// wave7f1BaselineString reads the in-memory baseline watermark for a binding.
// It centralises the test-side access to Observer.baselines so the baseline
// representation can evolve with the observer state machine.
func wave7f1BaselineString(obs *Observer, key bindingKey) string {
	obs.mu.Lock()
	defer obs.mu.Unlock()
	return obs.baselines[key].watermark
}

func wave7f1BaselineEntry(obs *Observer, key bindingKey) baselineState {
	obs.mu.Lock()
	defer obs.mu.Unlock()
	return obs.baselines[key]
}

func wave7f1UpdateMCodeRow(t *testing.T, dbPath, msgID, content, finishReason string) {
	t.Helper()
	payload := map[string]any{
		"msg_id": msgID, "role": "assistant", "msg_content": content,
		"thinking_content": "不应输出", "finish_reason": finishReason,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal mcode update: %v", err)
	}
	execFixtureSQL(t, dbPath,
		`UPDATE local_runtime_message_rows SET data_json=? WHERE msg_id=?`, string(raw), msgID)
}

// TestObserverFirstPollBaselineDoesNotSwallowSyncMissionNow reproduces P1-01:
// a poll that runs before SyncMissionNow establishes the baseline for a
// historical reply W without publishing it. A manual sync must still try the
// durable publish for W instead of returning early because the in-memory
// baseline already equals W.
func TestObserverFirstPollBaselineDoesNotSwallowSyncMissionNow(t *testing.T) {
	nativeRef := "mcode-first-poll-then-sync"
	fixture := newMCodeFixture(t, nativeRef)
	env := newObserverTestEnv(t, "mcode", nativeRef)
	obs := New(env.h, nil, Options{PollInterval: 20 * time.Millisecond, Paths: fixture.paths})
	ctx := context.Background()
	key := bindingKey{missionID: env.missionID, slot: testSlot, nativeRef: nativeRef}

	obs.PollOnce(ctx)
	if reports := env.reportMessages(); len(reports) != 0 {
		t.Fatalf("first poll backfilled %d reports", len(reports))
	}
	if got := wave7f1BaselineString(obs, key); got != "mcode:msg_old" {
		t.Fatalf("baseline after first poll = %q, want mcode:msg_old", got)
	}
	if entry := wave7f1BaselineEntry(obs, key); entry.pending {
		t.Fatalf("first-poll baseline for a finalized historical reply = %+v, want confirmed history", entry)
	}
	env.requireNoPush()

	synced, err := obs.SyncMissionNow(ctx, env.missionID, "")
	if err != nil {
		t.Fatalf("SyncMissionNow after first poll: %v", err)
	}
	if synced != 1 {
		t.Fatalf("SyncMissionNow synced = %d, want 1 after a poll established the baseline", synced)
	}
	reports := env.reportMessages()
	if len(reports) != 1 {
		t.Fatalf("reports after SyncMissionNow = %d, want 1", len(reports))
	}
	outcome, _ := decodeReportBody(t, reports[0].BodyJSON)
	if !strings.Contains(outcome, oldReplyText) {
		t.Fatalf("synced outcome = %q, want the historical reply that the first poll skipped", outcome)
	}
	if got := wave7f1BaselineString(obs, key); got != "mcode:msg_old" {
		t.Fatalf("baseline after sync = %q, want mcode:msg_old", got)
	}
	// The first sync after a silent baseline establishment is still silent.
	env.requireNoPush()

	synced, err = obs.SyncMissionNow(ctx, env.missionID, "")
	if err != nil {
		t.Fatalf("repeat SyncMissionNow: %v", err)
	}
	if synced != 0 {
		t.Fatalf("repeat SyncMissionNow synced = %d, want 0 (durable operation dedupe)", synced)
	}
	if got := len(env.reportMessages()); got != 1 {
		t.Fatalf("repeat sync reports = %d, want 1", got)
	}
	env.requireNoPush()

	obs.PollOnce(ctx)
	if got := len(env.reportMessages()); got != 1 {
		t.Fatalf("poll after sync reports = %d, want 1", got)
	}
	env.requireNoPush()
}

// TestObserverPendingBaselinePublishesFinalizedSameWatermark reproduces the
// second P1-01 shape: the first poll observes a running, not-yet-finalized
// watermark W (here the mcode tool-call fallback for msg_tool). The baseline
// must be recorded as pending instead of confirmed history, so when the very
// same watermark later carries a finalized reply the poll publishes it.
func TestObserverPendingBaselinePublishesFinalizedSameWatermark(t *testing.T) {
	const (
		nativeRef = "mcode-pending-baseline"
		finalText = "同一水位的真实终报"
	)
	fixture := newMCodeFixture(t, nativeRef)
	env := newObserverTestEnv(t, "mcode", nativeRef)
	obs := New(env.h, nil, Options{PollInterval: 20 * time.Millisecond, Paths: fixture.paths})
	ctx := context.Background()
	key := bindingKey{missionID: env.missionID, slot: testSlot, nativeRef: nativeRef}
	dbPath := fixture.paths.MCodeSQLitePath

	// First sighting: the session is running and only a tool-call intermediate
	// row is visible. It carries watermark mcode:msg_tool but is not final.
	execFixtureSQL(t, dbPath, `DELETE FROM local_runtime_message_rows`)
	execFixtureSQL(t, dbPath, `UPDATE local_runtime_sessions SET status=? WHERE session_id=?`,
		"running", nativeRef)
	insertMCodeMessage(t, dbPath, nativeRef, "msg_tool", 300, "工具中间态", "toolUse")

	obs.PollOnce(ctx)
	if reports := env.reportMessages(); len(reports) != 0 {
		t.Fatalf("pending first poll published %d reports", len(reports))
	}
	if got := wave7f1BaselineString(obs, key); got != "mcode:msg_tool" {
		t.Fatalf("pending baseline = %q, want mcode:msg_tool", got)
	}
	if entry := wave7f1BaselineEntry(obs, key); entry.watermark != "mcode:msg_tool" || !entry.pending {
		t.Fatalf("pending baseline entry = %+v, want pending mcode:msg_tool", entry)
	}
	if got := env.session().State; got != "running" {
		t.Fatalf("session state after running first poll = %q, want running", got)
	}
	env.requireNoPush()

	// The very same row/watermark becomes a finalized reply: only the finish
	// reason and content change, so the watermark stays mcode:msg_tool.
	wave7f1UpdateMCodeRow(t, dbPath, "msg_tool", finalText, "stop")
	obs.PollOnce(ctx)
	reports := env.reportMessages()
	if len(reports) != 1 {
		t.Fatalf("finalized same-watermark poll published %d reports, want 1", len(reports))
	}
	outcome, _ := decodeReportBody(t, reports[0].BodyJSON)
	if !strings.Contains(outcome, finalText) || strings.Contains(outcome, "工具中间态") {
		t.Fatalf("published outcome = %q, want finalized reply only", outcome)
	}
	if got := wave7f1BaselineString(obs, key); got != "mcode:msg_tool" {
		t.Fatalf("baseline after publish = %q, want the unchanged watermark mcode:msg_tool", got)
	}
	if entry := wave7f1BaselineEntry(obs, key); entry.watermark != "mcode:msg_tool" || entry.pending {
		t.Fatalf("baseline entry after publish = %+v, want confirmed mcode:msg_tool", entry)
	}
	if got := env.session().State; got != "running" {
		t.Fatalf("session state after running finalized publish = %q, want running", got)
	}
	push := env.waitPush()
	if push.Kind != "report.done" || push.MissionID != env.missionID {
		t.Fatalf("finalized same-watermark push = %+v", push)
	}

	// Once confirmed, the same watermark is history again: repeat polls must
	// not republish it.
	obs.PollOnce(ctx)
	obs.PollOnce(ctx)
	if got := len(env.reportMessages()); got != 1 {
		t.Fatalf("repeat polls after finalized publish produced %d reports, want 1", got)
	}
	env.requireNoPush()
}

// wave7f1Watchdog bounds the negative assertion "nothing else entered the
// critical section while the seat lock is held". It is only a safety net: the
// positive coordination in these tests is channel-based and the fixed code
// never waits on this timer for synchronization.
const wave7f1Watchdog = 300 * time.Millisecond

type wave7f1PublishCall struct {
	watermark   string
	finalState  string
	expectedRev int64
}

// wave7f1BlockingHub wraps the real Hub and blocks the first publish inside
// the observer's critical section until releaseFirst is closed, while tracking
// how many publications are in flight at once.
type wave7f1BlockingHub struct {
	inner        Hub
	inflight     atomic.Int32
	maxInflight  atomic.Int32
	entered      chan wave7f1PublishCall
	releaseFirst chan struct{}
	blockFirst   atomic.Bool
	mu           sync.Mutex
	publishOrder []string
}

func (h *wave7f1BlockingHub) ListObservedSessionBindings(ctx context.Context) ([]core.ObservedSessionBinding, error) {
	return h.inner.ListObservedSessionBindings(ctx)
}

func (h *wave7f1BlockingHub) SyncObservedSessionState(ctx context.Context, missionID, sessionID, slot, newState string) error {
	return h.inner.SyncObservedSessionState(ctx, missionID, sessionID, slot, newState)
}

func (h *wave7f1BlockingHub) PublishObservedTurnReport(ctx context.Context, in core.ObservedTurnReportInput) (bool, error) {
	current := h.inflight.Add(1)
	defer h.inflight.Add(-1)
	for {
		max := h.maxInflight.Load()
		if current <= max || h.maxInflight.CompareAndSwap(max, current) {
			break
		}
	}
	h.mu.Lock()
	h.publishOrder = append(h.publishOrder, in.Watermark)
	h.mu.Unlock()
	h.entered <- wave7f1PublishCall{
		watermark: in.Watermark, finalState: in.FinalState, expectedRev: in.ExpectedSessionRev,
	}
	if h.blockFirst.CompareAndSwap(true, false) {
		<-h.releaseFirst
	}
	return h.inner.PublishObservedTurnReport(ctx, in)
}

func (h *wave7f1BlockingHub) order() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.publishOrder...)
}

// wave7f1CaptureHub records the publish inputs and mirrored states while
// delegating to the real Hub.
type wave7f1CaptureHub struct {
	inner      Hub
	mu         sync.Mutex
	publishes  []core.ObservedTurnReportInput
	syncStates []string
}

func (h *wave7f1CaptureHub) ListObservedSessionBindings(ctx context.Context) ([]core.ObservedSessionBinding, error) {
	return h.inner.ListObservedSessionBindings(ctx)
}

func (h *wave7f1CaptureHub) SyncObservedSessionState(ctx context.Context, missionID, sessionID, slot, newState string) error {
	h.mu.Lock()
	h.syncStates = append(h.syncStates, newState)
	h.mu.Unlock()
	return h.inner.SyncObservedSessionState(ctx, missionID, sessionID, slot, newState)
}

func (h *wave7f1CaptureHub) PublishObservedTurnReport(ctx context.Context, in core.ObservedTurnReportInput) (bool, error) {
	h.mu.Lock()
	h.publishes = append(h.publishes, in)
	h.mu.Unlock()
	return h.inner.PublishObservedTurnReport(ctx, in)
}

func (h *wave7f1CaptureHub) inputs() []core.ObservedTurnReportInput {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]core.ObservedTurnReportInput(nil), h.publishes...)
}

// wave7f1SessionUpdatedStates returns the projected states of session.updated
// events appended after index from.
func wave7f1SessionUpdatedStates(t *testing.T, events []store.Event, from int) []string {
	t.Helper()
	if from > len(events) {
		t.Fatalf("event log shrank from %d to %d", from, len(events))
	}
	out := make([]string, 0)
	for _, ev := range events[from:] {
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

// TestObserverSerializesConcurrentSubmissionsPerSeat proves that a poll and a
// manual sync for the same (mission, slot) cannot overlap their read snapshot,
// publication and baseline commit: the higher watermark published by the sync
// stays the final baseline instead of being overwritten by the older poll.
func TestObserverSerializesConcurrentSubmissionsPerSeat(t *testing.T) {
	const (
		nativeRef  = "mcode-serialize-seat"
		higherText = "更高水位的终报"
	)
	fixture := newMCodeFixture(t, nativeRef)
	env := newObserverTestEnv(t, "mcode", nativeRef)
	hub := &wave7f1BlockingHub{
		inner: env.h, entered: make(chan wave7f1PublishCall, 4),
		releaseFirst: make(chan struct{}),
	}
	hub.blockFirst.Store(true)
	obs := New(hub, nil, Options{PollInterval: 20 * time.Millisecond, Paths: fixture.paths})
	ctx := context.Background()
	key := bindingKey{missionID: env.missionID, slot: testSlot, nativeRef: nativeRef}

	// Baseline for the historical reply, then a new finalized reply becomes the
	// first publishable watermark.
	obs.PollOnce(ctx)
	if got := len(env.reportMessages()); got != 0 {
		t.Fatalf("baseline poll published %d reports", got)
	}
	fixture.setDone(newReplyText)

	pollDone := make(chan struct{})
	go func() {
		obs.PollOnce(ctx)
		close(pollDone)
	}()
	first := <-hub.entered
	if first.watermark != "mcode:msg_new" {
		close(hub.releaseFirst)
		<-pollDone
		t.Fatalf("first publish watermark = %q, want mcode:msg_new", first.watermark)
	}

	// While the poll sits inside PublishObservedTurnReport, a newer external
	// turn finalizes. A manual sync starting now must wait for the seat.
	insertMCodeMessage(t, fixture.paths.MCodeSQLitePath, nativeRef, "msg_newer", 500, higherText, "stop")

	var (
		synced  int
		syncErr error
	)
	syncDone := make(chan struct{})
	go func() {
		synced, syncErr = obs.SyncMissionNow(ctx, env.missionID, "")
		close(syncDone)
	}()

	select {
	case second := <-hub.entered:
		close(hub.releaseFirst)
		<-pollDone
		<-syncDone
		t.Fatalf("second publish entered while the first publish was still in flight: %+v", second)
	case <-time.After(wave7f1Watchdog):
	}
	close(hub.releaseFirst)
	<-pollDone
	second := <-hub.entered
	<-syncDone

	if second.watermark != "mcode:msg_newer" {
		t.Fatalf("second publish watermark = %q, want mcode:msg_newer", second.watermark)
	}
	if syncErr != nil {
		t.Fatalf("SyncMissionNow: %v", syncErr)
	}
	if synced != 1 {
		t.Fatalf("SyncMissionNow synced = %d, want 1", synced)
	}
	if got := hub.maxInflight.Load(); got != 1 {
		t.Fatalf("max concurrent publishes = %d, want 1", got)
	}
	if got := hub.order(); len(got) != 2 || got[0] != "mcode:msg_new" || got[1] != "mcode:msg_newer" {
		t.Fatalf("publish order = %v, want [mcode:msg_new mcode:msg_newer]", got)
	}
	if got := wave7f1BaselineString(obs, key); got != "mcode:msg_newer" {
		t.Fatalf("final baseline = %q, want the higher watermark mcode:msg_newer", got)
	}
	if entry := wave7f1BaselineEntry(obs, key); entry.pending {
		t.Fatalf("final baseline entry = %+v, want confirmed", entry)
	}
	reports := env.reportMessages()
	if len(reports) != 2 {
		t.Fatalf("published reports = %d, want 2", len(reports))
	}
	seenText := map[string]bool{}
	for _, report := range reports {
		outcome, _ := decodeReportBody(t, report.BodyJSON)
		if strings.Contains(outcome, newReplyText) {
			seenText["older"] = true
		}
		if strings.Contains(outcome, higherText) {
			seenText["higher"] = true
		}
	}
	if !seenText["older"] || !seenText["higher"] {
		t.Fatalf("published outcomes = %v, want both the older and the higher reply", seenText)
	}
}

// TestObserverOnDispatchFinishedWaitsForSeatLock proves the completion hook
// advances the baseline under the same (mission, slot) lock as polling, so a
// stale poll baseline can never overwrite the newer position confirmed by the
// hook.
func TestObserverOnDispatchFinishedWaitsForSeatLock(t *testing.T) {
	nativeRef := "mcode-serialize-hook"
	fixture := newMCodeFixture(t, nativeRef)
	env := newObserverTestEnv(t, "mcode", nativeRef)
	hub := &wave7f1BlockingHub{
		inner: env.h, entered: make(chan wave7f1PublishCall, 4),
		releaseFirst: make(chan struct{}),
	}
	hub.blockFirst.Store(true)
	obs := New(hub, nil, Options{PollInterval: 20 * time.Millisecond, Paths: fixture.paths})
	ctx := context.Background()
	key := bindingKey{missionID: env.missionID, slot: testSlot, nativeRef: nativeRef}

	obs.PollOnce(ctx)
	fixture.setDone(newReplyText)
	pollDone := make(chan struct{})
	go func() {
		obs.PollOnce(ctx)
		close(pollDone)
	}()
	if first := <-hub.entered; first.watermark != "mcode:msg_new" {
		close(hub.releaseFirst)
		<-pollDone
		t.Fatalf("first publish watermark = %q, want mcode:msg_new", first.watermark)
	}

	// A still newer reply appears while the poll is publishing the older one.
	insertMCodeMessage(t, fixture.paths.MCodeSQLitePath, nativeRef, "msg_newer", 500, "hook 确认的更高水位", "stop")
	hookDone := make(chan struct{})
	go func() {
		obs.OnDispatchFinished(env.missionID, testSlot, nativeRef, true)
		close(hookDone)
	}()

	select {
	case <-hookDone:
		close(hub.releaseFirst)
		<-pollDone
		t.Fatalf("OnDispatchFinished advanced the baseline while a publish for the same seat was in flight")
	case <-time.After(wave7f1Watchdog):
	}
	close(hub.releaseFirst)
	<-pollDone
	<-hookDone

	if got := wave7f1BaselineString(obs, key); got != "mcode:msg_newer" {
		t.Fatalf("final baseline = %q, want mcode:msg_newer from the completion hook", got)
	}
	if got := len(env.reportMessages()); got != 1 {
		t.Fatalf("published reports = %d, want 1", got)
	}
}

// TestObserverDispatchFinishedOnlyConfirmsMatchingSeat keeps the existing seat
// and nativeRef filter intact: the completion hook must not confirm a
// different slot or a different native session.
func TestObserverDispatchFinishedOnlyConfirmsMatchingSeat(t *testing.T) {
	nativeRef := "mcode-hook-filter"
	fixture := newMCodeFixture(t, nativeRef)
	env := newObserverTestEnv(t, "mcode", nativeRef)
	obs := New(env.h, nil, Options{PollInterval: 20 * time.Millisecond, Paths: fixture.paths})
	ctx := context.Background()
	key := bindingKey{missionID: env.missionID, slot: testSlot, nativeRef: nativeRef}

	obs.PollOnce(ctx)
	if got := wave7f1BaselineString(obs, key); got != "mcode:msg_old" {
		t.Fatalf("initial baseline = %q, want mcode:msg_old", got)
	}
	insertMCodeMessage(t, fixture.paths.MCodeSQLitePath, nativeRef, "msg_newer", 500, "更高水位", "stop")

	obs.OnDispatchFinished(env.missionID, "reviewer", nativeRef, true)
	if got := wave7f1BaselineString(obs, key); got != "mcode:msg_old" {
		t.Fatalf("hook for another slot changed baseline to %q", got)
	}
	obs.OnDispatchFinished(env.missionID, testSlot, "other-native", true)
	if got := wave7f1BaselineString(obs, key); got != "mcode:msg_old" {
		t.Fatalf("hook for another nativeRef changed baseline to %q", got)
	}
	obs.OnDispatchFinished(env.missionID, testSlot, nativeRef, true)
	if got := wave7f1BaselineString(obs, key); got != "mcode:msg_newer" {
		t.Fatalf("matching hook baseline = %q, want mcode:msg_newer", got)
	}
}

// TestObserverPublishesFinalizedRunningReplyInSingleTransaction reproduces
// P1-03 at the observer layer: publishing a finalized reply from a running
// provider must commit the final running state, with the publish inputs
// carrying FinalState and the binding revision, and must not expose a
// transient idle state.
func TestObserverPublishesFinalizedRunningReplyInSingleTransaction(t *testing.T) {
	const nativeRef = "mcode-running-finalized-single-tx"
	t.Run("poll publishes finalized running reply", func(t *testing.T) {
		const finalText = "运行中定稿的真实终报"
		fixture := newMCodeFixture(t, nativeRef)
		env := newObserverTestEnv(t, "mcode", nativeRef)
		hub := &wave7f1CaptureHub{inner: env.h}
		obs := New(hub, nil, Options{PollInterval: 20 * time.Millisecond, Paths: fixture.paths})
		ctx := context.Background()
		key := bindingKey{missionID: env.missionID, slot: testSlot, nativeRef: nativeRef}

		obs.PollOnce(ctx)
		fixture.setRunning()
		obs.PollOnce(ctx)
		if got := env.session().State; got != "running" {
			t.Fatalf("session state after running poll = %q, want running", got)
		}
		runningRev := env.session().Rev
		eventsBefore := len(env.events())

		// The provider stays "running" while a finalized reply row appears.
		insertMCodeMessage(t, fixture.paths.MCodeSQLitePath, nativeRef, "msg_new", 300, finalText, "stop")
		obs.PollOnce(ctx)

		reports := env.reportMessages()
		if len(reports) != 1 {
			t.Fatalf("running finalized poll published %d reports, want 1", len(reports))
		}
		outcome, _ := decodeReportBody(t, reports[0].BodyJSON)
		if !strings.Contains(outcome, finalText) {
			t.Fatalf("running finalized outcome = %q", outcome)
		}
		after := env.session()
		if after.State != "running" || after.ActiveTurnID != "" {
			t.Fatalf("session after publish = %+v, want running without active turn", after)
		}
		states := wave7f1SessionUpdatedStates(t, env.events(), eventsBefore)
		if len(states) != 1 || states[0] != "running" {
			t.Fatalf("session.updated states from publish = %v, want exactly [running]", states)
		}
		for _, state := range wave7f1SessionUpdatedStates(t, env.events(), 0) {
			if state == "idle" {
				t.Fatalf("observer exposed a transient idle session.updated event while publishing a running reply")
			}
		}
		inputs := hub.inputs()
		if len(inputs) != 1 {
			t.Fatalf("publish inputs = %d, want 1", len(inputs))
		}
		if inputs[0].FinalState != "running" {
			t.Fatalf("publish FinalState = %q, want running", inputs[0].FinalState)
		}
		if inputs[0].ExpectedSessionRev != runningRev {
			t.Fatalf("publish ExpectedSessionRev = %d, want binding rev %d", inputs[0].ExpectedSessionRev, runningRev)
		}
		if got := wave7f1BaselineString(obs, key); got != "mcode:msg_new" {
			t.Fatalf("baseline after running finalized publish = %q, want mcode:msg_new", got)
		}
		push := env.waitPush()
		if push.Kind != "report.done" || push.MissionID != env.missionID {
			t.Fatalf("running finalized push = %+v", push)
		}

		// Repeat polls must neither republish nor append another state event.
		eventsAfterPublish := len(env.events())
		obs.PollOnce(ctx)
		obs.PollOnce(ctx)
		if got := len(env.reportMessages()); got != 1 {
			t.Fatalf("repeat polls produced %d reports, want 1", got)
		}
		if got := env.session().State; got != "running" {
			t.Fatalf("session state after repeat polls = %q, want running", got)
		}
		if got := len(env.events()); got != eventsAfterPublish {
			t.Fatalf("repeat polls appended %d events, want 0", got-eventsAfterPublish)
		}
		env.requireNoPush()
	})

	t.Run("first sync publishes running finalized reply in one transaction", func(t *testing.T) {
		const (
			ref       = "mcode-first-sync-running-finalized"
			finalText = "首次同步时运行中已定稿"
		)
		fixture := newMCodeFixture(t, ref)
		// The session status stays "running" with only a finalized reply row.
		execFixtureSQL(t, fixture.paths.MCodeSQLitePath,
			`UPDATE local_runtime_sessions SET status=? WHERE session_id=?`, "running", ref)
		insertMCodeMessage(t, fixture.paths.MCodeSQLitePath, ref, "msg_final", 300, finalText, "stop")
		env := newObserverTestEnv(t, "mcode", ref)
		hub := &wave7f1CaptureHub{inner: env.h}
		obs := New(hub, nil, Options{PollInterval: 20 * time.Millisecond, Paths: fixture.paths})
		ctx := context.Background()
		before := env.session()
		eventsBefore := len(env.events())

		synced, err := obs.SyncMissionNow(ctx, env.missionID, "")
		if err != nil {
			t.Fatalf("SyncMissionNow: %v", err)
		}
		if synced != 1 {
			t.Fatalf("SyncMissionNow synced = %d, want 1", synced)
		}
		reports := env.reportMessages()
		if len(reports) != 1 {
			t.Fatalf("first sync reports = %d, want 1", len(reports))
		}
		outcome, _ := decodeReportBody(t, reports[0].BodyJSON)
		if !strings.Contains(outcome, finalText) {
			t.Fatalf("first sync outcome = %q", outcome)
		}
		after := env.session()
		if after.State != "running" || after.ActiveTurnID != "" {
			t.Fatalf("session after first sync = %+v, want running", after)
		}
		if after.Rev != before.Rev+1 {
			t.Fatalf("session rev after first sync = %d, want %d (one state transaction)", after.Rev, before.Rev+1)
		}
		states := wave7f1SessionUpdatedStates(t, env.events(), eventsBefore)
		if len(states) != 1 || states[0] != "running" {
			t.Fatalf("session.updated states from first sync = %v, want exactly [running]", states)
		}
		inputs := hub.inputs()
		if len(inputs) != 1 {
			t.Fatalf("publish inputs = %d, want 1", len(inputs))
		}
		if inputs[0].FinalState != "running" {
			t.Fatalf("first sync FinalState = %q, want running", inputs[0].FinalState)
		}
		if inputs[0].ExpectedSessionRev != before.Rev {
			t.Fatalf("first sync ExpectedSessionRev = %d, want %d", inputs[0].ExpectedSessionRev, before.Rev)
		}
		env.requireNoPush()
	})
}
