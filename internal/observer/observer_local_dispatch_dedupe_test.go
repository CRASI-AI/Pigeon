package observer

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pigeon/internal/core"
	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

const observerWatermarkKind = "observer.watermark"

func observerDedupeOpID(missionID, slot, nativeRef, watermark string) string {
	key := missionID + "|" + slot + "|" + nativeRef + "|" + watermark
	return "obs:" + protocol.SHA256Hex([]byte(key))[:24]
}

func observerDedupeOperation(t *testing.T, env *observerTestEnv, id string) (store.Operation, bool) {
	t.Helper()
	var op store.Operation
	found := false
	if err := env.st.Read(context.Background(), func(q *store.Queries) error {
		var err error
		op, err = q.GetOperationByID(context.Background(), id)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		return nil
	}); err != nil {
		t.Fatalf("get operation %s: %v", id, err)
	}
	return op, found
}

func observerRequireWatermarkOperation(t *testing.T, env *observerTestEnv, missionID, slot, nativeRef, watermark string) store.Operation {
	t.Helper()
	opID := observerDedupeOpID(missionID, slot, nativeRef, watermark)
	op, found := observerDedupeOperation(t, env, opID)
	if !found {
		t.Fatalf("durable observer watermark operation %s for %q was not recorded", opID, watermark)
	}
	if op.ID != opID || op.PrincipalID != "observer" || op.MsgID != opID {
		t.Fatalf("watermark operation identity = %+v, want id/principal/msg %s/observer/%s", op, opID, opID)
	}
	if op.Kind != observerWatermarkKind || op.State != "completed" {
		t.Fatalf("watermark operation kind/state = %q/%q, want %q/completed", op.Kind, op.State, observerWatermarkKind)
	}
	if op.SessionID != testSessionID || op.NativeRef != nativeRef {
		t.Fatalf("watermark operation session/native = %q/%q", op.SessionID, op.NativeRef)
	}
	return op
}

func observerRequireNoWatermarkOperation(t *testing.T, env *observerTestEnv, missionID, slot, nativeRef, watermark string) {
	t.Helper()
	opID := observerDedupeOpID(missionID, slot, nativeRef, watermark)
	if _, found := observerDedupeOperation(t, env, opID); found {
		t.Fatalf("unexpected durable observer watermark operation %s for %q", opID, watermark)
	}
}

func observerReportByOpID(t *testing.T, env *observerTestEnv, opID string) store.Message {
	t.Helper()
	for _, message := range env.reportMessages() {
		if message.OpID == opID {
			return message
		}
	}
	t.Fatalf("report.done message with op_id %s not found", opID)
	return store.Message{}
}

func observerArtifactCount(t *testing.T, env *observerTestEnv) int {
	t.Helper()
	var count int
	if err := env.st.Read(context.Background(), func(q *store.Queries) error {
		artifacts, err := q.ListArtifactsByMission(context.Background(), env.missionID)
		if err != nil {
			return err
		}
		count = len(artifacts)
		return nil
	}); err != nil {
		t.Fatalf("list artifacts: %v", err)
	}
	return count
}

func observerObjectCount(t *testing.T, env *observerTestEnv) int {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(env.base, "objects"))
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatalf("read objects dir: %v", err)
	}
	return len(entries)
}

func observerInsertReportMessage(t *testing.T, env *observerTestEnv, id, opID string, body protocol.ReportDone, createdAt int64) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal report body: %v", err)
	}
	if err := env.st.Write(context.Background(), func(q *store.Queries) error {
		return q.InsertMessage(context.Background(), store.Message{
			ID: id, MissionID: env.missionID, SessionID: testSessionID, AuthorID: testSlot,
			Kind: "report.done", BodyJSON: string(raw), OpID: opID, CreatedAt: createdAt,
		})
	}); err != nil {
		t.Fatalf("insert report message: %v", err)
	}
}

// observerBeginLocalDispatch creates a real run and queued dispatch operation,
// then lets the real Hub begin execution on the observer's bound session.
func observerBeginLocalDispatch(t *testing.T, env *observerTestEnv, nativeRef, opID string) (protocol.DispatchJob, protocol.ExecutionSession) {
	t.Helper()
	ctx := context.Background()
	run, err := env.h.CreateRun(ctx, core.CreateRunInput{MissionID: env.missionID})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	var epoch int64
	if err := env.st.Read(ctx, func(q *store.Queries) error {
		ctrl, err := q.GetControl(ctx)
		if err != nil {
			return err
		}
		epoch = ctrl.Epoch
		return nil
	}); err != nil {
		t.Fatalf("read control: %v", err)
	}
	now := time.Now().UTC().UnixMilli()
	if err := env.st.Write(ctx, func(q *store.Queries) error {
		return q.InsertOperation(ctx, store.Operation{
			ID: opID, PrincipalID: "device:local-dispatch-test", MsgID: "dispatch:" + opID,
			RequestHash: protocol.SHA256Hex([]byte(opID)), Kind: "dispatch", RunID: run.ID, Epoch: epoch,
			PayloadJSON: `{"slot":"executor"}`, ResultJSON: `{"state":"queued"}`,
			State: "queued", Rev: 1, CreatedAt: now, UpdatedAt: now,
		})
	}); err != nil {
		t.Fatalf("insert dispatch operation: %v", err)
	}
	job := protocol.DispatchJob{
		MissionID: env.missionID, RunID: run.ID, OperationID: opID, Slot: testSlot,
		ProviderKind: "mcode", WorkspaceKey: testMissionKey, Permission: "readonly",
		Prompt: "local dispatch completion", NativeSessionID: nativeRef,
	}
	session, err := env.h.BeginExecution(ctx, job)
	if err != nil {
		t.Fatalf("BeginExecution: %v", err)
	}
	return job, session
}

func observerReportLocalDone(t *testing.T, env *observerTestEnv, job protocol.DispatchJob, session protocol.ExecutionSession, summary string) {
	t.Helper()
	if err := env.h.ReportExecutionDone(context.Background(), protocol.RunDoneReport{
		MissionID: job.MissionID, RunID: job.RunID, OperationID: job.OperationID,
		SessionID: session.SessionID, TurnID: session.TurnID, AuthorID: testSlot,
		Summary: summary,
	}); err != nil {
		t.Fatalf("ReportExecutionDone: %v", err)
	}
}

func observerReportLocalFailed(t *testing.T, env *observerTestEnv, job protocol.DispatchJob, session protocol.ExecutionSession) {
	t.Helper()
	if err := env.h.ReportExecutionFailed(context.Background(), protocol.RunFailedReport{
		MissionID: job.MissionID, RunID: job.RunID, OperationID: job.OperationID,
		SessionID: session.SessionID, TurnID: session.TurnID, AuthorID: testSlot,
		Code: "E_TEST", Message: "simulated local dispatch failure",
	}); err != nil {
		t.Fatalf("ReportExecutionFailed: %v", err)
	}
}

// TestObserverLocalDispatchWatermarkDedupeSurvivesSyncAndRestart covers path A:
// the committed local reply already consumed the external watermark, so manual
// sync and a fresh Observer after restart must not republish it.
func TestObserverLocalDispatchWatermarkDedupeSurvivesSyncAndRestart(t *testing.T) {
	const (
		nativeRef  = "mcode-local-sync-dedupe"
		localReply = "本机派发的唯一终报"
	)
	ctx := context.Background()
	fixture := newMCodeFixture(t, nativeRef)
	env := newObserverTestEnv(t, "mcode", nativeRef)
	obs := New(env.h, nil, Options{Paths: fixture.paths})
	obs.PollOnce(ctx)

	job, session := observerBeginLocalDispatch(t, env, nativeRef, "op_local_sync_dedupe")
	fixture.setDone(localReply)
	observerReportLocalDone(t, env, job, session, localReply)
	obs.OnDispatchFinished(env.missionID, testSlot, nativeRef, true)
	observerRequireWatermarkOperation(t, env, env.missionID, testSlot, nativeRef, "mcode:msg_new")

	synced, err := obs.SyncMissionNow(ctx, env.missionID, "")
	if err != nil {
		t.Fatalf("SyncMissionNow immediately after local completion: %v", err)
	}
	if synced != 0 {
		t.Fatalf("SyncMissionNow immediately after local completion synced %d, want 0", synced)
	}
	reports := env.reportMessages()
	if len(reports) != 1 {
		t.Fatalf("report.done messages after immediate sync = %d, want 1", len(reports))
	}
	outcome, _ := decodeReportBody(t, reports[0].BodyJSON)
	if !strings.Contains(outcome, localReply) || strings.HasPrefix(outcome, observedHeader) {
		t.Fatalf("sole report after immediate sync = %q, want the original local reply", outcome)
	}

	restarted := New(env.h, nil, Options{Paths: fixture.paths})
	synced, err = restarted.SyncMissionNow(ctx, env.missionID, "")
	if err != nil {
		t.Fatalf("SyncMissionNow after restart: %v", err)
	}
	if synced != 0 {
		t.Fatalf("SyncMissionNow after restart synced %d, want 0", synced)
	}
	restarted.PollOnce(ctx)
	if got := len(env.reportMessages()); got != 1 {
		t.Fatalf("report.done messages after restart sync and poll = %d, want 1", got)
	}
	observerRequireWatermarkOperation(t, env, env.missionID, testSlot, nativeRef, "mcode:msg_new")
}

// TestObserverLateFlushAfterLocalDispatchIsDeduplicatedByBody covers path B:
// the completion hook runs while the provider still exposes the old watermark.
// The later same-body watermark must be consumed by the durable body fallback,
// whether poll or manual sync reaches it first.
func TestObserverLateFlushAfterLocalDispatchIsDeduplicatedByBody(t *testing.T) {
	for _, tc := range []struct {
		name      string
		nativeRef string
		syncFirst bool
	}{
		{name: "poll first", nativeRef: "mcode-late-flush-poll"},
		{name: "sync first", nativeRef: "mcode-late-flush-sync", syncFirst: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const localReply = "延迟落盘但仍是同一轮本机终报"
			ctx := context.Background()
			fixture := newMCodeFixture(t, tc.nativeRef)
			env := newObserverTestEnv(t, "mcode", tc.nativeRef)
			obs := New(env.h, nil, Options{Paths: fixture.paths})
			obs.PollOnce(ctx)

			job, session := observerBeginLocalDispatch(t, env, tc.nativeRef, "op_late_flush_"+tc.name)
			// Deliberately leave the provider fixture at the old watermark while
			// the local turn commits and its completion hook reads the snapshot.
			observerReportLocalDone(t, env, job, session, localReply)
			obs.OnDispatchFinished(env.missionID, testSlot, tc.nativeRef, true)
			observerRequireWatermarkOperation(t, env, env.missionID, testSlot, tc.nativeRef, "mcode:msg_old")
			observerRequireNoWatermarkOperation(t, env, env.missionID, testSlot, tc.nativeRef, "mcode:msg_new")

			// The provider flushes the completed turn only after the hook.
			fixture.setDone(localReply)
			if tc.syncFirst {
				synced, err := obs.SyncMissionNow(ctx, env.missionID, "")
				if err != nil {
					t.Fatalf("SyncMissionNow late flush: %v", err)
				}
				if synced != 0 {
					t.Fatalf("SyncMissionNow late flush synced %d, want 0", synced)
				}
				observerRequireWatermarkOperation(t, env, env.missionID, testSlot, tc.nativeRef, "mcode:msg_new")
				obs.PollOnce(ctx)
			} else {
				obs.PollOnce(ctx)
				observerRequireWatermarkOperation(t, env, env.missionID, testSlot, tc.nativeRef, "mcode:msg_new")
				synced, err := obs.SyncMissionNow(ctx, env.missionID, "")
				if err != nil {
					t.Fatalf("SyncMissionNow after late-flush poll: %v", err)
				}
				if synced != 0 {
					t.Fatalf("SyncMissionNow after late-flush poll synced %d, want 0", synced)
				}
			}
			reports := env.reportMessages()
			if len(reports) != 1 {
				t.Fatalf("report.done messages after late flush = %d, want 1", len(reports))
			}
			outcome, _ := decodeReportBody(t, reports[0].BodyJSON)
			if !strings.Contains(outcome, localReply) || strings.HasPrefix(outcome, observedHeader) {
				t.Fatalf("sole late-flush report = %q, want the original local reply", outcome)
			}
			observerRequireWatermarkOperation(t, env, env.missionID, testSlot, tc.nativeRef, "mcode:msg_new")
		})
	}
}

// TestObserverHistoricalLocalReportBodyDedupeFindsExactAndTruncatedRows covers
// legacy local report.done rows that predate durable watermark rows and the
// Wave 7e origin field. Matching rows must consume the new watermark without
// adding a chat message, event, session revision, artifact row or object file.
func TestObserverHistoricalLocalReportBodyDedupeFindsExactAndTruncatedRows(t *testing.T) {
	prefix := strings.Repeat("本机历史正文。", 6000)
	continued := prefix + strings.Repeat("后续完整外部内容", 1000)
	if len([]byte(continued)) <= 128<<10 {
		t.Fatalf("long fixture bytes = %d, want > 128 KiB", len([]byte(continued)))
	}
	for _, tc := range []struct {
		name      string
		nativeRef string
		summary   string
		body      protocol.ReportDone
	}{
		{
			name: "legacy exact without origin", nativeRef: "mcode-history-exact",
			summary: "历史本机完成正文",
			body:    protocol.ReportDone{Kind: "done", Outcome: "历史本机完成正文", ArtifactIDs: []string{}},
		},
		{
			name: "truncated flag without suffix", nativeRef: "mcode-history-flag",
			summary: continued,
			body: protocol.ReportDone{
				Kind: "done", Outcome: prefix, ArtifactIDs: []string{}, Truncated: true,
			},
		},
		{
			name: "artifact suffix without flag", nativeRef: "mcode-history-artifact-note",
			summary: continued,
			body: protocol.ReportDone{
				Kind: "done", Outcome: prefix + "\n…全文见只读产物卡", ArtifactIDs: []string{},
			},
		},
		{
			name: "oversize suffix without flag", nativeRef: "mcode-history-oversize-note",
			summary: continued,
			body: protocol.ReportDone{
				Kind: "done", Outcome: prefix + "\n…输出过长，未能生成只读产物卡", ArtifactIDs: []string{},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			fixture := newMCodeFixture(t, tc.nativeRef)
			env := newObserverTestEnv(t, "mcode", tc.nativeRef)
			observerInsertReportMessage(t, env, "msg_legacy_"+tc.nativeRef, "op_legacy_"+tc.nativeRef,
				tc.body, time.Now().UTC().UnixMilli())
			beforeSession := env.session()
			beforeEvents := len(env.events())
			beforeArtifacts := observerArtifactCount(t, env)
			beforeObjects := observerObjectCount(t, env)

			fixture.setDone(tc.summary)
			obs := New(env.h, nil, Options{Paths: fixture.paths})
			synced, err := obs.SyncMissionNow(ctx, env.missionID, "")
			if err != nil {
				t.Fatalf("SyncMissionNow historical local body: %v", err)
			}
			if synced != 0 {
				t.Fatalf("SyncMissionNow historical local body synced %d, want 0", synced)
			}
			if got := len(env.reportMessages()); got != 1 {
				t.Fatalf("report.done messages = %d, want only the historical local row", got)
			}
			afterSession := env.session()
			if afterSession.State != beforeSession.State || afterSession.Rev != beforeSession.Rev ||
				afterSession.UpdatedAt != beforeSession.UpdatedAt {
				t.Fatalf("historical dedupe changed session: before=%+v after=%+v", beforeSession, afterSession)
			}
			if got := len(env.events()); got != beforeEvents {
				t.Fatalf("historical dedupe appended %d events", got-beforeEvents)
			}
			if got := observerArtifactCount(t, env); got != beforeArtifacts {
				t.Fatalf("historical dedupe created %d artifact rows", got-beforeArtifacts)
			}
			if got := observerObjectCount(t, env); got != beforeObjects {
				t.Fatalf("historical dedupe created %d immutable object files", got-beforeObjects)
			}
			observerRequireWatermarkOperation(t, env, env.missionID, testSlot, tc.nativeRef, "mcode:msg_new")
		})
	}
}

// TestObserverNewExternalReplyAfterLocalDispatchStillPublishes guards the
// false-positive boundary: a genuinely different new external turn publishes,
// and a latest external_sync row never body-dedupes an external repeat.
func TestObserverNewExternalReplyAfterLocalDispatchStillPublishes(t *testing.T) {
	for _, tc := range []struct {
		name      string
		nativeRef string
		syncFirst bool
	}{
		{name: "poll publishes new external reply", nativeRef: "mcode-new-external-poll"},
		{name: "sync publishes new external reply", nativeRef: "mcode-new-external-sync", syncFirst: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const (
				localReply    = "本机完成的上一轮正文"
				externalReply = "外部真正开始的下一轮不同正文"
			)
			ctx := context.Background()
			fixture := newMCodeFixture(t, tc.nativeRef)
			env := newObserverTestEnv(t, "mcode", tc.nativeRef)
			obs := New(env.h, nil, Options{Paths: fixture.paths})
			obs.PollOnce(ctx)

			job, session := observerBeginLocalDispatch(t, env, tc.nativeRef, "op_new_external_"+tc.name)
			fixture.setDone(localReply)
			observerReportLocalDone(t, env, job, session, localReply)
			obs.OnDispatchFinished(env.missionID, testSlot, tc.nativeRef, true)

			insertMCodeMessage(t, fixture.paths.MCodeSQLitePath, tc.nativeRef,
				"msg_external_new", 400, externalReply, "stop")
			if tc.syncFirst {
				synced, err := obs.SyncMissionNow(ctx, env.missionID, "")
				if err != nil {
					t.Fatalf("SyncMissionNow new external reply: %v", err)
				}
				if synced != 1 {
					t.Fatalf("SyncMissionNow new external reply synced %d, want 1", synced)
				}
				obs.PollOnce(ctx)
				synced, err = obs.SyncMissionNow(ctx, env.missionID, "")
				if err != nil {
					t.Fatalf("repeat SyncMissionNow after new external reply: %v", err)
				}
				if synced != 0 {
					t.Fatalf("repeat SyncMissionNow synced %d, want 0", synced)
				}
			} else {
				obs.PollOnce(ctx)
				synced, err := obs.SyncMissionNow(ctx, env.missionID, "")
				if err != nil {
					t.Fatalf("SyncMissionNow after polled new external reply: %v", err)
				}
				if synced != 0 {
					t.Fatalf("SyncMissionNow after polled new external reply synced %d, want 0", synced)
				}
			}
			reports := env.reportMessages()
			if len(reports) != 2 {
				t.Fatalf("report.done messages after new external reply = %d, want 2", len(reports))
			}
			externalOpID := observerDedupeOpID(env.missionID, testSlot, tc.nativeRef, "mcode:msg_external_new")
			externalMessage := observerReportByOpID(t, env, externalOpID)
			outcome, _ := decodeReportBody(t, externalMessage.BodyJSON)
			if !strings.HasPrefix(outcome, observedHeader) || !strings.Contains(outcome, externalReply) ||
				strings.Contains(outcome, localReply) {
				t.Fatalf("new external report outcome = %q", outcome)
			}
			op, found := observerDedupeOperation(t, env,
				observerDedupeOpID(env.missionID, testSlot, tc.nativeRef, "mcode:msg_external_new"))
			if !found || op.Kind != "observer.report" || op.State != "completed" {
				t.Fatalf("new external report operation = %+v found=%v", op, found)
			}

			// A later external turn with the same text still publishes: only
			// the latest row matters, and it is now an external_sync obs row.
			eventsBeforeRepeat := len(env.events())
			insertMCodeMessage(t, fixture.paths.MCodeSQLitePath, tc.nativeRef,
				"msg_external_repeat", 500, externalReply, "stop")
			obs.PollOnce(ctx)
			reports = env.reportMessages()
			if len(reports) != 3 {
				t.Fatalf("report.done messages after repeated external body = %d, want 3", len(reports))
			}
			if got := len(env.events()); got != eventsBeforeRepeat+2 {
				t.Fatalf("repeated external publication appended %d events, want 2", got-eventsBeforeRepeat)
			}
		})
	}
}

// TestObserverUncommittedDispatchHookDoesNotPersistWatermark covers failed
// local completion: committed=false must neither consume the later external
// watermark nor prevent the observer from publishing that external reply.
func TestObserverUncommittedDispatchHookDoesNotPersistWatermark(t *testing.T) {
	const (
		nativeRef = "mcode-uncommitted-watermark"
		localFail = "failed"
	)
	ctx := context.Background()
	fixture := newMCodeFixture(t, nativeRef)
	env := newObserverTestEnv(t, "mcode", nativeRef)
	obs := New(env.h, nil, Options{Paths: fixture.paths})
	obs.PollOnce(ctx)
	key := bindingKey{missionID: env.missionID, slot: testSlot, nativeRef: nativeRef}
	if got := wave7f1BaselineString(obs, key); got != "mcode:msg_old" {
		t.Fatalf("initial baseline = %q, want mcode:msg_old", got)
	}

	job, session := observerBeginLocalDispatch(t, env, nativeRef, "op_uncommitted_"+localFail)
	observerReportLocalFailed(t, env, job, session)
	if got := len(env.reportMessages()); got != 1 {
		t.Fatalf("failed local dispatch report.done messages = %d, want 1", got)
	}
	obs.OnDispatchFinished(env.missionID, testSlot, nativeRef, false)
	if got := wave7f1BaselineString(obs, key); got != "mcode:msg_old" {
		t.Fatalf("uncommitted hook changed baseline to %q, want mcode:msg_old", got)
	}
	observerRequireNoWatermarkOperation(t, env, env.missionID, testSlot, nativeRef, "mcode:msg_old")
	observerRequireNoWatermarkOperation(t, env, env.missionID, testSlot, nativeRef, "mcode:msg_new")

	fixture.setDone(newReplyText)
	obs.PollOnce(ctx)
	reports := env.reportMessages()
	if len(reports) != 2 {
		t.Fatalf("report.done messages after uncommitted hook and external completion = %d, want 2", len(reports))
	}
	externalOpID := observerDedupeOpID(env.missionID, testSlot, nativeRef, "mcode:msg_new")
	externalMessage := observerReportByOpID(t, env, externalOpID)
	outcome, _ := decodeReportBody(t, externalMessage.BodyJSON)
	if !strings.HasPrefix(outcome, observedHeader) || !strings.Contains(outcome, newReplyText) {
		t.Fatalf("external report after uncommitted hook = %q", outcome)
	}
	op, found := observerDedupeOperation(t, env,
		observerDedupeOpID(env.missionID, testSlot, nativeRef, "mcode:msg_new"))
	if !found || op.Kind != "observer.report" || op.State != "completed" {
		t.Fatalf("external report operation after uncommitted hook = %+v found=%v", op, found)
	}
}
