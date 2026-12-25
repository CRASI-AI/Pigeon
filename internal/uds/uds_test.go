package uds

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"pigeon/internal/core"
	"pigeon/internal/protocol"
	"pigeon/internal/store"
	udsclient "pigeon/internal/uds/client"
)

type udsFixture struct {
	dir    string
	socket string
	srv    *Server
	hub    *core.Hub
	st     *store.Store
	client *udsclient.Client
	done   chan error
}

func newUDSFixture(t *testing.T) *udsFixture {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "pgw1uds-")
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(context.Background(), filepath.Join(dir, "pigeond.db"))
	if err != nil {
		_ = os.RemoveAll(dir)
		t.Fatal(err)
	}
	hub, err := core.NewHub(st, core.Options{})
	if err != nil {
		_ = st.Close()
		_ = os.RemoveAll(dir)
		t.Fatal(err)
	}
	srv, err := Listen(dir, hub, nil)
	if err != nil {
		_ = st.Close()
		_ = os.RemoveAll(dir)
		t.Fatal(err)
	}
	f := &udsFixture{dir: dir, socket: srv.SocketPath(), srv: srv, hub: hub, st: st, client: udsclient.NewClient(srv.SocketPath()), done: make(chan error, 1)}
	go func() { f.done <- srv.Serve() }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Shutdown(ctx)
		cancel()
		select {
		case <-f.done:
		case <-time.After(2 * time.Second):
			t.Error("uds server did not stop during cleanup")
		}
		f.client.CloseIdleConnections()
		_ = st.Close()
		_ = os.RemoveAll(dir)
	})
	return f
}

func (f *udsFixture) admin(t *testing.T, op string, input any) *AdminResponse {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := f.client.Admin(ctx, op, input)
	if err != nil {
		t.Fatalf("admin %s transport: %v", op, err)
	}
	return resp
}

func decodeAdminResult(t *testing.T, resp *AdminResponse, dst any) {
	t.Helper()
	if !resp.OK {
		t.Fatalf("admin failed: %+v", resp.Error)
	}
	if err := json.Unmarshal(resp.Result, dst); err != nil {
		t.Fatalf("decode admin result %s: %v", resp.Result, err)
	}
}

func TestPrivateSocketPermissionsHealthAndSingleInstanceLock(t *testing.T) {
	f := newUDSFixture(t)
	// Explicitly sabotage the ambient proxy variables: the UDS client's
	// Transport.Proxy is nil, so this must have no effect on local calls.
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := f.client.Health(ctx); err != nil {
		t.Fatalf("health over UDS with poisoned proxy env: %v", err)
	}
	dirInfo, err := os.Stat(f.dir)
	if err != nil || dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("data dir mode=%v err=%v, want 0700", dirInfo.Mode().Perm(), err)
	}
	sockInfo, err := os.Lstat(f.socket)
	if err != nil || sockInfo.Mode().Perm() != 0o600 || sockInfo.Mode()&os.ModeSocket == 0 {
		t.Fatalf("socket mode=%v err=%v, want socket 0600", sockInfo.Mode(), err)
	}
	if _, err := Listen(f.dir, f.hub, nil); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("second Listen error=%v, want ErrAlreadyRunning", err)
	}
}

func TestUDSAdminAndRPCBusinessFlow(t *testing.T) {
	f := newUDSFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var m core.MissionView
	decodeAdminResult(t, f.admin(t, AdminCreateMission, core.CreateMissionInput{Title: "UDS mission", WorkspaceKey: "repo:uds"}), &m)
	if m.ID == "" || m.Rev != 1 {
		t.Fatalf("mission = %+v", m)
	}
	var r core.RunView
	decodeAdminResult(t, f.admin(t, AdminCreateRun, core.CreateRunInput{MissionID: m.ID, Limits: &core.LimitsInput{MaxTurns: int64p(4)}}), &r)
	if r.ID == "" || r.Limits.MaxTurns != 4 {
		t.Fatalf("run = %+v", r)
	}
	var at core.AttachObserveResult
	decodeAdminResult(t, f.admin(t, AdminAttachObserve, core.AttachObserveInput{
		MissionID: m.ID, RunID: r.ID, Slot: "executor", ActorID: "actor-uds",
	}), &at)
	if at.Token == "" || at.ObserveOpID == "" || at.Generation != 1 {
		t.Fatalf("attach = %+v", at)
	}

	args := map[string]any{
		"v": protocol.Version, "msg_id": "m_uds_1", "mission_id": m.ID, "run_id": r.ID,
		"session_id": at.SessionID, "generation": at.Generation, "turn_id": at.TurnID,
		"caused_by": at.ObserveOpID,
		"body":      map[string]any{"kind": "progress", "phase": "boot", "text": "via uds"},
	}
	raw, _ := json.Marshal(args)
	rec, err := f.client.CallTool(ctx, at.Token, protocol.ToolReport, raw)
	if err != nil || rec.Status != protocol.StatusOK || rec.Error != nil {
		t.Fatalf("CallTool report: %+v err=%v", rec, err)
	}
	// Same UDS/HTTP shape, invalid token must be a structured receipt error.
	badArgs := map[string]any{}
	for k, v := range args {
		badArgs[k] = v
	}
	badArgs["msg_id"] = "m_uds_bad_token"
	badRaw, _ := json.Marshal(badArgs)
	bad, err := f.client.CallTool(ctx, "not-a-real-token", protocol.ToolReport, badRaw)
	if err != nil {
		t.Fatalf("CallTool transport with invalid token: %v", err)
	}
	if bad.Status != protocol.StatusError || bad.Error == nil || bad.Error.Code != protocol.CodeUnauthenticated {
		t.Fatalf("invalid token receipt = %+v", bad)
	}

	// Queue a gate, then stop/rearm via the same local admin channel. The old
	// token must fail with STOPPED and then STALE_EPOCH without revival.
	askArgs := map[string]any{
		"v": protocol.Version, "msg_id": "m_uds_ask", "mission_id": m.ID, "run_id": r.ID,
		"session_id": at.SessionID, "generation": at.Generation, "turn_id": at.TurnID,
		"caused_by": at.ObserveOpID,
		"body":      map[string]any{"kind": "question", "question": "kill me?", "options": []string{"yes"}, "wait_ms": 0},
	}
	askRaw, _ := json.Marshal(askArgs)
	askR, err := f.client.CallTool(ctx, at.Token, protocol.ToolAskHuman, askRaw)
	if err != nil || askR.Status != protocol.StatusPending {
		t.Fatalf("ask via UDS: %+v err=%v", askR, err)
	}
	var stop core.ControlView
	decodeAdminResult(t, f.admin(t, AdminStop, map[string]any{"reason": "uds test"}), &stop)
	if !stop.Stopped || stop.Epoch != at.Epoch+1 {
		t.Fatalf("stop view=%+v epoch=%d", stop, at.Epoch)
	}
	stoppedR, err := f.client.CallTool(ctx, at.Token, protocol.ToolReport, raw)
	if err != nil || stoppedR.Error == nil || stoppedR.Error.Code != protocol.CodeStopped {
		t.Fatalf("old token during stop = %+v err=%v", stoppedR, err)
	}
	var rearm core.ControlView
	decodeAdminResult(t, f.admin(t, AdminRearm, map[string]any{"expected_epoch": stop.Epoch}), &rearm)
	if rearm.Stopped || rearm.Epoch != stop.Epoch {
		t.Fatalf("rearm view=%+v", rearm)
	}
	staleR, err := f.client.CallTool(ctx, at.Token, protocol.ToolReport, raw)
	if err != nil || staleR.Error == nil || staleR.Error.Code != protocol.CodeStaleEpoch {
		t.Fatalf("old token after rearm = %+v err=%v", staleR, err)
	}

	// Reject malformed JSON/tool wrappers at the transport boundary as a receipt,
	// not as an HTTP/TCP server error page.
	body, status, err := postRawUDS(ctx, f.socket, []byte(`{"tool":"report","arguments":{`), at.Token)
	if err != nil || status != 200 {
		t.Fatalf("malformed RPC transport: status=%d err=%v", status, err)
	}
	var malformed protocol.Receipt
	if err := json.Unmarshal(body, &malformed); err != nil || malformed.Error == nil || malformed.Error.Code != protocol.CodeInvalidJSON {
		t.Fatalf("malformed RPC response=%s err=%v", body, err)
	}
}

func int64p(v int64) *int64 { return &v }

func TestRunningMarkerDetectsUncleanExitAndSupportsCleanRemoval(t *testing.T) {
	dir := t.TempDir()
	unclean, err := UncleanPreviousRun(dir)
	if err != nil || unclean {
		t.Fatalf("fresh directory unclean=%v err=%v, want false/nil", unclean, err)
	}
	cleanup, err := MarkRunning(dir)
	if err != nil {
		t.Fatalf("MarkRunning: %v", err)
	}
	st, err := os.Stat(filepath.Join(dir, RunningMarkerName))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("marker mode/stat = %v, %v; want 0600", st, err)
	}
	unclean, err = UncleanPreviousRun(dir)
	if err != nil || !unclean {
		t.Fatalf("marker not detected: unclean=%v err=%v", unclean, err)
	}
	if err := cleanup(); err != nil {
		t.Fatalf("cleanup marker: %v", err)
	}
	unclean, err = UncleanPreviousRun(dir)
	if err != nil || unclean {
		t.Fatalf("clean removal not observed: unclean=%v err=%v", unclean, err)
	}
	if err := cleanup(); err != nil {
		t.Fatalf("cleanup should be idempotent: %v", err)
	}
}

func postRawUDS(ctx context.Context, socket string, body []byte, token string) ([]byte, int, error) {
	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://pigeond/v0/rpc", bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Transport: tr}).Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return b, resp.StatusCode, err
}
