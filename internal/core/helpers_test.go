package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

type testEnv struct {
	t          *testing.T
	h          *Hub
	st         *store.Store
	base       string
	staging    string
	objects    string
	dbPath     string
	mission    MissionView
	run        RunView
	attach     AttachObserveResult
	msgCounter atomic.Int64
}

func newTestEnv(t *testing.T, mutate func(*Options), limits *LimitsInput) *testEnv {
	t.Helper()
	base := t.TempDir()
	st, err := store.Open(context.Background(), filepath.Join(base, "pigeond.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	opts := Options{}
	if mutate != nil {
		mutate(&opts)
	}
	if opts.StagingDir == "" {
		opts.StagingDir = filepath.Join(base, "staging")
	}
	if opts.ObjectsDir == "" {
		opts.ObjectsDir = filepath.Join(base, "objects")
	}
	h, err := NewHub(st, opts)
	if err != nil {
		_ = st.Close()
		t.Fatalf("NewHub: %v", err)
	}
	e := &testEnv{t: t, h: h, st: st, base: base, staging: opts.StagingDir, objects: opts.ObjectsDir, dbPath: st.Path()}
	t.Cleanup(func() { _ = st.Close() })
	e.mission, err = h.CreateMission(context.Background(), CreateMissionInput{
		Title: "Wave 1 test", WorkspaceKey: "repo:test", TemplateRef: "core/0.1",
	})
	if err != nil {
		t.Fatalf("CreateMission: %v", err)
	}
	e.run, err = h.CreateRun(context.Background(), CreateRunInput{MissionID: e.mission.ID, Limits: limits})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	e.attach, err = h.AttachObserve(context.Background(), AttachObserveInput{
		MissionID: e.mission.ID, RunID: e.run.ID, Slot: "executor", ActorID: "actor-test",
	})
	if err != nil {
		t.Fatalf("AttachObserve: %v", err)
	}
	return e
}

func (e *testEnv) nextMsg() string {
	return fmt.Sprintf("m_test_%d", e.msgCounter.Add(1))
}

func (e *testEnv) argsFor(at AttachObserveResult, msgID, turnID, cause string, body any) []byte {
	m := map[string]any{
		"v": protocol.Version, "msg_id": msgID, "mission_id": at.MissionID,
		"run_id": at.RunID, "session_id": at.SessionID, "generation": at.Generation,
		"turn_id": turnID, "caused_by": cause, "body": body,
	}
	b, err := json.Marshal(m)
	if err != nil {
		e.t.Fatalf("marshal args: %v", err)
	}
	return b
}

func (e *testEnv) callRaw(tool string, raw []byte) protocol.Receipt {
	return e.h.Call(context.Background(), e.attach.Token, tool, raw)
}

func (e *testEnv) callArgs(at AttachObserveResult, tool, msgID, turnID, cause string, body any) protocol.Receipt {
	return e.h.Call(context.Background(), at.Token, tool, e.argsFor(at, msgID, turnID, cause, body))
}

func (e *testEnv) call(tool string, body any) protocol.Receipt {
	return e.callArgs(e.attach, tool, e.nextMsg(), e.attach.TurnID, e.attach.ObserveOpID, body)
}

func (e *testEnv) callOn(at AttachObserveResult, tool string, body any) protocol.Receipt {
	return e.callArgs(at, tool, e.nextMsg(), at.TurnID, at.ObserveOpID, body)
}

func (e *testEnv) callTurn(at AttachObserveResult, tool, turnID, cause string, body any) protocol.Receipt {
	return e.callArgs(at, tool, e.nextMsg(), turnID, cause, body)
}

func decodeResult(t *testing.T, r protocol.Receipt) map[string]any {
	t.Helper()
	if len(r.Result) == 0 {
		t.Fatalf("receipt has no result: %+v", r)
	}
	var m map[string]any
	if err := json.Unmarshal(r.Result, &m); err != nil {
		t.Fatalf("decode result %s: %v", r.Result, err)
	}
	return m
}

func requireOK(t *testing.T, r protocol.Receipt) map[string]any {
	t.Helper()
	if r.Status != protocol.StatusOK && r.Status != protocol.StatusPending && r.Status != protocol.StatusQueued && r.Status != protocol.StatusHeld {
		t.Fatalf("unexpected status=%q error=%v result=%s", r.Status, r.Error, r.Result)
	}
	return decodeResult(t, r)
}

func requireCode(t *testing.T, r protocol.Receipt, code string) {
	t.Helper()
	if r.Error == nil || r.Error.Code != code {
		t.Fatalf("status=%q error=%+v, want code %s (result=%s)", r.Status, r.Error, code, r.Result)
	}
}

func writeStaged(t *testing.T, e *testEnv, rel string, data []byte) (string, string) {
	t.Helper()
	p := filepath.Join(e.staging, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return p, hex.EncodeToString(sum[:])
}

func artifactBody(resolvedPath, digest string, size *int64) map[string]any {
	b := map[string]any{"kind": "artifact", "staged_path": resolvedPath, "digest": digest, "media_type": "text/plain"}
	if size != nil {
		b["size"] = *size
	}
	return b
}

func (e *testEnv) reportArtifact(rel string, data []byte) (protocol.Receipt, string) {
	e.t.Helper()
	p, digest := writeStaged(e.t, e, rel, data)
	r := e.call(protocol.ToolReport, artifactBody(p, digest, nil))
	if r.Status != protocol.StatusOK {
		e.t.Fatalf("report artifact %s: status=%s error=%+v result=%s", rel, r.Status, r.Error, r.Result)
	}
	m := decodeResult(e.t, r)
	id, _ := m["artifact_id"].(string)
	return r, id
}

func (e *testEnv) gates() []store.Gate {
	e.t.Helper()
	var out []store.Gate
	if err := e.st.Read(context.Background(), func(q *store.Queries) error {
		var err error
		out, err = q.ListGatesByMission(context.Background(), e.mission.ID)
		return err
	}); err != nil {
		e.t.Fatalf("list gates: %v", err)
	}
	return out
}

func (e *testEnv) gate(id string) store.Gate {
	e.t.Helper()
	var out store.Gate
	if err := e.st.Read(context.Background(), func(q *store.Queries) error {
		var err error
		out, err = q.GetGate(context.Background(), id)
		return err
	}); err != nil {
		e.t.Fatalf("get gate: %v", err)
	}
	return out
}

func (e *testEnv) runState() store.Run {
	e.t.Helper()
	var out store.Run
	if err := e.st.Read(context.Background(), func(q *store.Queries) error {
		var err error
		out, err = q.GetRun(context.Background(), e.run.ID)
		return err
	}); err != nil {
		e.t.Fatalf("get run: %v", err)
	}
	return out
}

func (e *testEnv) operations() []store.Operation {
	e.t.Helper()
	var out []store.Operation
	if err := e.st.Read(context.Background(), func(q *store.Queries) error {
		var err error
		out, err = q.ListOperationsByRun(context.Background(), e.run.ID)
		return err
	}); err != nil {
		e.t.Fatalf("list operations: %v", err)
	}
	return out
}

func waitUntil(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(3 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func gateResult(t *testing.T, r protocol.Receipt) (gateID, subject string, rev int64) {
	t.Helper()
	m := decodeResult(t, r)
	gateID, _ = m["gate_id"].(string)
	subject, _ = m["subject"].(string)
	if f, ok := m["rev"].(float64); ok {
		rev = int64(f)
	}
	return
}

func int64Ptr(v int64) *int64 { return &v }
