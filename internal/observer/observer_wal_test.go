package observer

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestObserverMCodeWALOnlyIdlePublishesFinalReportOnce keeps a real MiniMax
// SQLite writer open with autocheckpoint disabled. The status update to idle
// and the finalized assistant row are committed only to the -wal file, so the
// observer must read the WAL-visible state, mirror idle and publish the final
// report exactly once without ever writing into the provider database.
func TestObserverMCodeWALOnlyIdlePublishesFinalReportOnce(t *testing.T) {
	ctx := context.Background()
	const (
		nativeRef  = "mcode-wal-observer"
		finalReply = "WAL-only 事务中的终报"
	)
	dbPath := filepath.Join(t.TempDir(), "mcode", "runtime-state.sqlite")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatalf("mkdir mcode: %v", err)
	}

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
	toolRow := mcodeSeedRow{
		msgID: "msg_tool", createdAtMS: 100, content: "工具中间态", finishReason: "toolUse",
	}
	if _, err := seed.Exec(`INSERT INTO local_runtime_message_rows
		(session_id,msg_id,role,created_at_ms,data_json) VALUES (?,?,?,?,?)`,
		nativeRef, toolRow.msgID, "assistant", toolRow.createdAtMS, wave7f1MCodePayload(t, toolRow)); err != nil {
		_ = seed.Close()
		t.Fatalf("seed tool row: %v", err)
	}
	var busy, logFrames, checkpointed int
	if err := seed.QueryRow(`PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logFrames, &checkpointed); err != nil {
		_ = seed.Close()
		t.Fatalf("checkpoint seed: %v", err)
	}
	if err := seed.Close(); err != nil {
		t.Fatalf("close seed writer: %v", err)
	}

	writer, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open live mcode writer: %v", err)
	}
	writer.SetMaxOpenConns(1)
	defer func() {
		if err := writer.Close(); err != nil {
			t.Errorf("close live writer: %v", err)
		}
	}()
	if err := writer.QueryRow(`PRAGMA journal_mode=WAL`).Scan(&mode); err != nil {
		t.Fatalf("re-enable WAL: %v", err)
	}
	if strings.ToLower(mode) != "wal" {
		t.Fatalf("live journal_mode = %q, want wal", mode)
	}
	if _, err := writer.Exec(`PRAGMA wal_autocheckpoint=0`); err != nil {
		t.Fatalf("disable live autocheckpoint: %v", err)
	}

	env := newObserverTestEnv(t, "mcode", nativeRef)
	paths := wave7f1MCodePaths(t, dbPath)
	obs := New(env.h, nil, Options{Paths: paths})
	key := bindingKey{missionID: env.missionID, slot: testSlot, nativeRef: nativeRef}

	obs.PollOnce(ctx)
	if got := env.session().State; got != "running" {
		t.Fatalf("session state after initial poll = %q, want running", got)
	}
	if got := len(env.reportMessages()); got != 0 {
		t.Fatalf("initial poll published %d reports, want 0 for a tool-only fixture", got)
	}
	if got := wave7f1BaselineString(obs, key); got != "mcode:msg_tool" {
		t.Fatalf("initial baseline = %q, want mcode:msg_tool", got)
	}

	mainBefore, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("stat main database before WAL update: %v", err)
	}
	mainMtimeBefore, mainSizeBefore := fileStamp(mainBefore)
	var walMtimeBefore, walSizeBefore int64
	if walInfo, statErr := os.Stat(dbPath + "-wal"); statErr == nil {
		walMtimeBefore, walSizeBefore = fileStamp(walInfo)
	} else if !os.IsNotExist(statErr) {
		t.Fatalf("stat WAL before update: %v", statErr)
	}

	// Commit the idle status and finalized assistant row in one WAL-only
	// transaction while the writer remains open and autocheckpoint is off.
	tx, err := writer.Begin()
	if err != nil {
		t.Fatalf("begin WAL transaction: %v", err)
	}
	if _, err := tx.Exec(`UPDATE local_runtime_sessions SET status=? WHERE session_id=?`,
		"idle", nativeRef); err != nil {
		_ = tx.Rollback()
		t.Fatalf("write uncheckpointed idle status: %v", err)
	}
	finalRow := mcodeSeedRow{
		msgID: "msg_final", createdAtMS: 200, content: finalReply, finishReason: "stop",
	}
	if _, err := tx.Exec(`INSERT INTO local_runtime_message_rows
		(session_id,msg_id,role,created_at_ms,data_json) VALUES (?,?,?,?,?)`,
		nativeRef, finalRow.msgID, "assistant", finalRow.createdAtMS, wave7f1MCodePayload(t, finalRow)); err != nil {
		_ = tx.Rollback()
		t.Fatalf("write uncheckpointed final row: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit WAL transaction: %v", err)
	}

	mainAfter, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("stat main database after WAL update: %v", err)
	}
	mainMtimeAfter, mainSizeAfter := fileStamp(mainAfter)
	if mainMtimeAfter != mainMtimeBefore || mainSizeAfter != mainSizeBefore {
		t.Fatalf("main database changed during WAL-only commit: before=(%d,%d) after=(%d,%d)",
			mainMtimeBefore, mainSizeBefore, mainMtimeAfter, mainSizeAfter)
	}
	walInfoAfter, err := os.Stat(dbPath + "-wal")
	if err != nil {
		t.Fatalf("stat WAL after update: %v", err)
	}
	walMtimeAfter, walSizeAfter := fileStamp(walInfoAfter)
	if walSizeAfter == 0 {
		t.Fatal("expected a non-empty WAL after the uncheckpointed commit")
	}
	if walSizeAfter <= walSizeBefore {
		t.Fatalf("WAL did not grow during WAL-only commit: before=(%d,%d) after=(%d,%d)",
			walMtimeBefore, walSizeBefore, walMtimeAfter, walSizeAfter)
	}

	obs.PollOnce(ctx)
	if got := env.session().State; got != "idle" {
		t.Fatalf("session state after WAL-only idle commit = %q, want idle", got)
	}
	reports := env.reportMessages()
	if len(reports) != 1 {
		t.Fatalf("reports after WAL-only idle commit = %d, want 1", len(reports))
	}
	outcome, _ := decodeReportBody(t, reports[0].BodyJSON)
	if !strings.Contains(outcome, finalReply) {
		t.Fatalf("report outcome = %q, want final reply %q", outcome, finalReply)
	}
	if strings.Contains(outcome, "工具中间态") {
		t.Fatalf("report outcome = %q, leaked the tool intermediate row", outcome)
	}
	if got := wave7f1BaselineString(obs, key); got != "mcode:msg_final" {
		t.Fatalf("baseline after publish = %q, want mcode:msg_final", got)
	}

	obs.PollOnce(ctx)
	if got := len(env.reportMessages()); got != 1 {
		t.Fatalf("repeated poll after publish produced %d reports, want 1", got)
	}
	if got := env.session().State; got != "idle" {
		t.Fatalf("session state after repeated poll = %q, want idle", got)
	}
}

// TestAgySummaryCacheInvalidatesOnWALOnlyUpdate verifies that the agy summary
// cache stamp covers both the main database and its -wal sidecar. The row keeps
// found=true while running flips from true to false in a WAL-only update, so
// only a WAL-aware stamp comparison can invalidate the cached running state.
func TestAgySummaryCacheInvalidatesOnWALOnlyUpdate(t *testing.T) {
	ctx := context.Background()
	const ref = "agy-wal-cache"
	base := t.TempDir()
	dbPath := filepath.Join(base, "agy", "conversation_summaries.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatalf("mkdir agy: %v", err)
	}

	seed, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open agy seed writer: %v", err)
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
	if _, err := seed.Exec(`CREATE TABLE conversation_summaries (
		conversation_id TEXT PRIMARY KEY, status TEXT, not_fully_idle INTEGER,
		step_count INTEGER, last_modified_time TEXT)`); err != nil {
		_ = seed.Close()
		t.Fatalf("create agy table: %v", err)
	}
	if _, err := seed.Exec(`INSERT INTO conversation_summaries
		(conversation_id,status,not_fully_idle,step_count,last_modified_time)
		VALUES (?,?,?,?,?)`,
		ref, "CASCADE_RUN_STATUS_RUNNING", 1, 1, "2027-01-01 00:00:00+00:00"); err != nil {
		_ = seed.Close()
		t.Fatalf("seed agy row: %v", err)
	}
	var busy, logFrames, checkpointed int
	if err := seed.QueryRow(`PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logFrames, &checkpointed); err != nil {
		_ = seed.Close()
		t.Fatalf("checkpoint seed: %v", err)
	}
	if err := seed.Close(); err != nil {
		t.Fatalf("close agy seed writer: %v", err)
	}

	writer, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open live agy writer: %v", err)
	}
	writer.SetMaxOpenConns(1)
	defer func() {
		if err := writer.Close(); err != nil {
			t.Errorf("close live agy writer: %v", err)
		}
	}()
	if err := writer.QueryRow(`PRAGMA journal_mode=WAL`).Scan(&mode); err != nil {
		t.Fatalf("re-enable WAL: %v", err)
	}
	if strings.ToLower(mode) != "wal" {
		t.Fatalf("live journal_mode = %q, want wal", mode)
	}
	if _, err := writer.Exec(`PRAGMA wal_autocheckpoint=0`); err != nil {
		t.Fatalf("disable live autocheckpoint: %v", err)
	}
	// Warm the existing WAL with a harmless WAL-only update so the cache is
	// populated against a non-empty sidecar before the running->idle flip.
	if _, err := writer.Exec(`UPDATE conversation_summaries SET step_count=2 WHERE conversation_id=?`, ref); err != nil {
		t.Fatalf("warm WAL: %v", err)
	}

	paths := emptyPaths(base)
	paths.AgyDatabasePaths = []string{dbPath}
	paths.AgyBrainDirs = []string{filepath.Join(base, "agy", "brain")}
	resolver := newProviderResolver(paths)

	first := resolver.snapshot(ctx, "agy", ref)
	if !first.Found || !first.Running {
		t.Fatalf("initial agy snapshot = %+v, want Found/Running", first)
	}
	mainBefore, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("stat agy main before WAL update: %v", err)
	}
	mainMtimeBefore, mainSizeBefore := fileStamp(mainBefore)
	walBefore, err := os.Stat(dbPath + "-wal")
	if err != nil {
		t.Fatalf("stat agy WAL before update: %v", err)
	}
	walMtimeBefore, walSizeBefore := fileStamp(walBefore)
	if walSizeBefore == 0 {
		t.Fatal("expected a non-empty agy WAL before the cache-invalidating update")
	}

	if _, err := writer.Exec(`UPDATE conversation_summaries
		SET status=?, not_fully_idle=?, step_count=? WHERE conversation_id=?`,
		"CASCADE_RUN_STATUS_IDLE", 0, 3, ref); err != nil {
		t.Fatalf("write WAL-only idle transition: %v", err)
	}

	mainAfter, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("stat agy main after WAL update: %v", err)
	}
	mainMtimeAfter, mainSizeAfter := fileStamp(mainAfter)
	if mainMtimeAfter != mainMtimeBefore || mainSizeAfter != mainSizeBefore {
		t.Fatalf("agy main changed during WAL-only update: before=(%d,%d) after=(%d,%d)",
			mainMtimeBefore, mainSizeBefore, mainMtimeAfter, mainSizeAfter)
	}
	walAfter, err := os.Stat(dbPath + "-wal")
	if err != nil {
		t.Fatalf("stat agy WAL after update: %v", err)
	}
	walMtimeAfter, walSizeAfter := fileStamp(walAfter)
	if walMtimeAfter == walMtimeBefore && walSizeAfter == walSizeBefore {
		t.Fatalf("agy WAL stamp did not change: before=(%d,%d) after=(%d,%d)",
			walMtimeBefore, walSizeBefore, walMtimeAfter, walSizeAfter)
	}

	second := resolver.snapshot(ctx, "agy", ref)
	if !second.Found || second.Running {
		t.Fatalf("snapshot after WAL-only idle update = %+v, want Found/!Running", second)
	}

	resolver.mu.Lock()
	cached, ok := resolver.agySummaries[agySummaryRef{dbPath: dbPath, nativeRef: ref}]
	resolver.mu.Unlock()
	if !ok {
		t.Fatal("agy summary cache entry missing after snapshot")
	}
	if cached.mtime != mainMtimeAfter || cached.size != mainSizeAfter ||
		cached.walMtime != walMtimeAfter || cached.walSize != walSizeAfter {
		t.Fatalf("cache stamps = (%d,%d,%d,%d), want main=(%d,%d) wal=(%d,%d)",
			cached.mtime, cached.size, cached.walMtime, cached.walSize,
			mainMtimeAfter, mainSizeAfter, walMtimeAfter, walSizeAfter)
	}
	if !cached.found || cached.running {
		t.Fatalf("cache value = %+v, want found=true running=false", cached)
	}

	// Reading through the new WAL-aware opener must not checkpoint or mutate
	// the provider's main database.
	mainFinal, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("stat agy main after snapshot: %v", err)
	}
	mainMtimeFinal, mainSizeFinal := fileStamp(mainFinal)
	if mainMtimeFinal != mainMtimeBefore || mainSizeFinal != mainSizeBefore {
		t.Fatalf("agy main changed while observing: before=(%d,%d) after=(%d,%d)",
			mainMtimeBefore, mainSizeBefore, mainMtimeFinal, mainSizeFinal)
	}
}
