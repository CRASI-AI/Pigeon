package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"pigeon/internal/core"
	"pigeon/internal/protocol"
	"pigeon/internal/uds"
)

type e2eBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *e2eBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *e2eBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func wave2RepoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func buildWave2Binary(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "pgw2bin-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	bin := filepath.Join(dir, "pigeond")
	cmd := exec.Command("go", "build", "-buildvcs=false", "-o", bin, "./cmd/pigeond")
	cmd.Dir = wave2RepoRoot(t)
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go build pigeond: %v\n%s", err, out)
	}
	return bin
}

type e2eAdminOutput struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  *protocol.Error `json:"error"`
}

func wave2Admin(t *testing.T, bin, socket string, args ...string) json.RawMessage {
	t.Helper()
	full := append([]string{"admin", args[0], "--socket", socket}, args[1:]...)
	cmd := exec.Command(bin, full...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("pigeond admin %s failed: %v\nstdout=%s\nstderr=%s", args[0], err, stdout.String(), stderr.String())
	}
	var out e2eAdminOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("decode admin output: %v\n%s", err, stdout.String())
	}
	if !out.OK {
		t.Fatalf("admin %s not ok: %+v", args[0], out.Error)
	}
	return out.Result
}

func e2eHTTP(t *testing.T, method, url, token string, body any) (int, []byte) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, out
}

func e2eDialWS(t *testing.T, base, token string, after int64) *websocket.Conn {
	t.Helper()
	url := "ws" + strings.TrimPrefix(base, "http") + fmt.Sprintf("/v0/events/ws?after=%d", after)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + token}},
	})
	if err != nil {
		t.Fatalf("e2e websocket dial: %v", err)
	}
	t.Cleanup(func() { _ = c.CloseNow() })
	return c
}

func decodeE2EMCP(t *testing.T, res *sdk.CallToolResult) protocol.Receipt {
	t.Helper()
	if res == nil || len(res.Content) == 0 {
		t.Fatal("empty MCP CallToolResult")
	}
	tc, ok := res.Content[0].(*sdk.TextContent)
	if !ok {
		t.Fatalf("MCP content type = %T", res.Content[0])
	}
	var rec protocol.Receipt
	if err := json.Unmarshal([]byte(tc.Text), &rec); err != nil {
		t.Fatalf("decode MCP receipt: %v\n%s", err, tc.Text)
	}
	return rec
}

func e2eResultMap(t *testing.T, rec protocol.Receipt) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Result, &m); err != nil {
		t.Fatalf("decode receipt result: %v (%s)", err, rec.Result)
	}
	return m
}

// TestWave2DualProcessDualDeviceClosedLoop is the Wave 2 acceptance spine. It
// starts the real built binary (serve + mcp subcommand), pairs two simulated
// devices, connects both WebSockets, drives a real MCP ask_human, approves it
// over HTTP, checks both WS clients see the same gate.changed event, and
// finally revokes one device and verifies its live socket is cut.
func TestWave2DualProcessDualDeviceClosedLoop(t *testing.T) {
	bin := buildWave2Binary(t)
	dataDir, err := os.MkdirTemp("", "pgw2e2e-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dataDir) })
	socket := filepath.Join(dataDir, uds.SocketName)
	emptyPath := t.TempDir()
	codexDir := filepath.Join(dataDir, "no-codex-sessions")

	serveCtx, serveCancel := context.WithCancel(context.Background())
	defer serveCancel()
	serveCmd := exec.CommandContext(serveCtx, bin, "serve", "--data-dir", dataDir,
		"--http-addr", "127.0.0.1:0", "--codex-sessions-dir", codexDir)
	// Hide any real agy from the child so quota refresh is a pure fixture-free
	// timeout/unavailable path and never touches the user's real harness state.
	serveCmd.Env = append(withoutEnv(os.Environ(), "PATH"), "PATH="+emptyPath)
	serveLog := &e2eBuffer{}
	serveCmd.Stdout, serveCmd.Stderr = serveLog, serveLog
	if err := serveCmd.Start(); err != nil {
		t.Fatalf("start serve: %v", err)
	}
	serveDone := make(chan error, 1)
	go func() { serveDone <- serveCmd.Wait(); close(serveDone) }()
	stopServe := func() {
		if serveCmd.Process == nil {
			return
		}
		_ = serveCmd.Process.Signal(os.Interrupt)
		select {
		case <-serveDone:
		case <-time.After(8 * time.Second):
			serveCancel()
			select {
			case <-serveDone:
			case <-time.After(2 * time.Second):
				_ = serveCmd.Process.Kill()
				<-serveDone
			}
		}
	}
	t.Cleanup(stopServe)

	addrRE := regexp.MustCompile(`http api listening on (127\.0\.0\.1:\d+)`)
	deadline := time.Now().Add(15 * time.Second)
	var base string
	for time.Now().Before(deadline) {
		select {
		case <-serveDone:
			t.Fatalf("serve exited early\n%s", serveLog.String())
		default:
		}
		if m := addrRE.FindStringSubmatch(serveLog.String()); m != nil {
			base = "http://" + m[1]
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if base == "" {
		t.Fatalf("serve did not report an HTTP address\n%s", serveLog.String())
	}

	// ---- pair simulated Mac and iPhone through the local admin + HTTP API ----
	pair := func(name, platform string) (protocol.DeviceView, string) {
		raw := wave2Admin(t, bin, socket, "pair", "--ttl-seconds", "60", "--name", name, "--platform", platform)
		var pairing protocol.Pairing
		if err := json.Unmarshal(raw, &pairing); err != nil || pairing.Code == "" || pairing.ExpiresAt == "" {
			t.Fatalf("pairing output = %s err=%v", raw, err)
		}
		status, body := e2eHTTP(t, "POST", base+"/v0/pair/complete", "", map[string]any{
			"code": pairing.Code, "name": name, "platform": platform,
		})
		if status != 200 {
			t.Fatalf("pair complete status=%d body=%s", status, body)
		}
		var pr protocol.PairCompleteResponse
		if err := json.Unmarshal(body, &pr); err != nil || pr.Token == "" || pr.Device.ID == "" {
			t.Fatalf("pair complete = %s", body)
		}
		return pr.Device, pr.Token
	}
	macDevice, macToken := pair("E2E simulated Mac", "macos")
	phoneDevice, phoneToken := pair("E2E simulated iPhone", "ios")

	// Listing devices must not expose bearer tokens or hashes.
	devicesRaw := wave2Admin(t, bin, socket, "devices")
	if strings.Contains(string(devicesRaw), macToken) || strings.Contains(string(devicesRaw), phoneToken) {
		t.Fatal("admin devices leaked a bearer token")
	}
	var listed []protocol.DeviceView
	if err := json.Unmarshal(devicesRaw, &listed); err != nil || len(listed) != 2 {
		t.Fatalf("admin devices = %s err=%v", devicesRaw, err)
	}

	// APNs token update entry point exists (no push is sent in Wave 2).
	apnsRaw := wave2Admin(t, bin, socket, "update-device-apns", "--device-id", macDevice.ID, "--apns-token", "apns-test-placeholder")
	var apnsDevice protocol.DeviceView
	if err := json.Unmarshal(apnsRaw, &apnsDevice); err != nil || apnsDevice.APNSToken != "apns-test-placeholder" {
		t.Fatalf("update-device-apns = %s err=%v", apnsRaw, err)
	}

	// ---- both devices open WebSockets before any command ----
	macWS := e2eDialWS(t, base, macToken, 0)
	phoneWS := e2eDialWS(t, base, phoneToken, 0)
	for _, c := range []*websocket.Conn{macWS, phoneWS} {
		hello := readWSFrameOK(t, c, 3*time.Second)
		if hello.Type != "hello" || hello.StreamID == "" {
			t.Fatalf("websocket hello = %+v", hello)
		}
	}

	// ---- Mac device creates the mission and dispatch intent over HTTP ----
	status, body := e2eHTTP(t, "POST", base+"/v0/commands", macToken, map[string]any{
		"v": protocol.Version, "msg_id": "e2e_mission_1", "action": "create_mission",
		"expected_rev": 0, "title": "Wave 2 dual-process E2E", "workspace_key": "repo:wave2-e2e",
	})
	if status != 200 {
		t.Fatalf("create_mission status=%d body=%s", status, body)
	}
	var cmdResp protocol.CommandResponse
	if err := json.Unmarshal(body, &cmdResp); err != nil {
		t.Fatal(err)
	}
	var mission core.MissionView
	if err := json.Unmarshal(cmdResp.Result, &mission); err != nil || mission.ID == "" {
		t.Fatalf("mission result = %s", cmdResp.Result)
	}
	status, body = e2eHTTP(t, "POST", base+"/v0/commands", macToken, map[string]any{
		"v": protocol.Version, "msg_id": "e2e_dispatch_1", "action": "dispatch",
		"expected_rev": 1, "mission_id": mission.ID, "slot": "executor", "objective_ref": "objective:e2e-wave2",
	})
	if status != 200 {
		t.Fatalf("dispatch status=%d body=%s", status, body)
	}
	if err := json.Unmarshal(body, &cmdResp); err != nil {
		t.Fatal(err)
	}
	var dispatch map[string]any
	if err := json.Unmarshal(cmdResp.Result, &dispatch); err != nil || dispatch["run_id"] == "" {
		t.Fatalf("dispatch result = %s", cmdResp.Result)
	}
	runID, _ := dispatch["run_id"].(string)

	// ---- real admin attach-observe + real pigeond mcp child over stdio ----
	var attach core.AttachObserveResult
	if err := json.Unmarshal(wave2Admin(t, bin, socket, "attach-observe",
		"--mission-id", mission.ID, "--run-id", runID, "--slot", "executor", "--actor-id", "e2e-wave2-actor"), &attach); err != nil {
		t.Fatalf("decode attach: %v", err)
	}
	if attach.Token == "" || attach.TurnID == "" || attach.ObserveOpID == "" {
		t.Fatalf("attach result incomplete")
	}

	mcpLog := &e2eBuffer{}
	mcpCmd := exec.Command(bin, "mcp", "--socket", socket)
	mcpCmd.Env = append(os.Environ(), "PIGEON_TOKEN="+attach.Token)
	mcpCmd.Stderr = mcpLog
	mcpClient := sdk.NewClient(&sdk.Implementation{Name: "pigeon-wave2-e2e", Version: "0.1.0"}, nil)
	transport := &sdk.CommandTransport{Command: mcpCmd, TerminateDuration: 2 * time.Second}
	rootCtx, rootCancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer rootCancel()
	mcpSession, err := mcpClient.Connect(rootCtx, transport, nil)
	if err != nil {
		t.Fatalf("mcp initialize over stdio: %v\nmcp stderr=%s\nserve=%s", err, mcpLog.String(), serveLog.String())
	}
	t.Cleanup(func() { _ = mcpSession.Close() })

	envelope := func(msgID string, body any) map[string]any {
		return map[string]any{
			"v": protocol.Version, "msg_id": msgID, "mission_id": mission.ID, "run_id": runID,
			"session_id": attach.SessionID, "generation": attach.Generation, "turn_id": attach.TurnID,
			"caused_by": attach.ObserveOpID, "body": body,
		}
	}
	callMCP := func(name string, args map[string]any) (*sdk.CallToolResult, error) {
		cctx, cancel := context.WithTimeout(context.Background(), 25000*time.Millisecond)
		defer cancel()
		return mcpSession.CallTool(cctx, &sdk.CallToolParams{Name: name, Arguments: args})
	}

	res, err := callMCP("report", envelope("e2e_report_progress", map[string]any{
		"kind": "progress", "phase": "wave2-e2e", "text": "started from real pigeond mcp",
	}))
	if err != nil {
		t.Fatalf("report progress: %v", err)
	}
	rec := decodeE2EMCP(t, res)
	if rec.Status != protocol.StatusOK || rec.Error != nil {
		t.Fatalf("progress receipt = %+v", rec)
	}

	// Report an artifact that is large enough to require HTTP truncation.
	artifactData := []byte(strings.Repeat("wave2 artifact line\n", 40))
	staging := filepath.Join(dataDir, "staging")
	if err := os.MkdirAll(staging, 0o700); err != nil {
		t.Fatal(err)
	}
	artifactPath := filepath.Join(staging, "e2e-wave2-artifact.txt")
	if err := os.WriteFile(artifactPath, artifactData, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(artifactData)
	digest := hex.EncodeToString(sum[:])
	res, err = callMCP("report", envelope("e2e_report_artifact", map[string]any{
		"kind": "artifact", "staged_path": artifactPath, "digest": digest, "media_type": "text/plain",
	}))
	if err != nil {
		t.Fatalf("report artifact: %v", err)
	}
	rec = decodeE2EMCP(t, res)
	if rec.Status != protocol.StatusOK || rec.Error != nil {
		t.Fatalf("artifact receipt = %+v", rec)
	}
	art := e2eResultMap(t, rec)
	artifactID, _ := art["artifact_id"].(string)
	if artifactID == "" || art["digest"] != digest {
		t.Fatalf("artifact result = %s", rec.Result)
	}

	// Ask the human and block; the iPhone will approve over HTTP.
	askParams := &sdk.CallToolParams{
		Name: "ask_human",
		Arguments: envelope("e2e_ask_human", map[string]any{
			"kind": "question", "question": "Approve the Wave 2 E2E artifact?",
			"options": []string{"yes", "no"}, "wait_ms": 20000,
		}),
	}
	askCtx, askCancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer askCancel()
	type askOutcome struct {
		res *sdk.CallToolResult
		err error
	}
	askCh := make(chan askOutcome, 1)
	go func() {
		r, e := mcpSession.CallTool(askCtx, askParams)
		askCh <- askOutcome{res: r, err: e}
	}()

	// iPhone polls snapshot over HTTP until the gate is pending.
	var gate protocol.GateSnapshot
	gateDeadline := time.Now().Add(8 * time.Second)
	for {
		status, body = e2eHTTP(t, "GET", base+"/v0/snapshot", phoneToken, nil)
		if status != 200 {
			t.Fatalf("snapshot status=%d body=%s", status, body)
		}
		var snap protocol.Snapshot
		if err := json.Unmarshal(body, &snap); err != nil {
			t.Fatal(err)
		}
		for _, g := range snap.Gates {
			if g.State == "pending_human" && g.Question == "Approve the Wave 2 E2E artifact?" {
				gate = g
			}
		}
		if gate.GateID != "" {
			break
		}
		if time.Now().After(gateDeadline) {
			t.Fatalf("ask_human did not produce a pending gate\nmcp stderr=%s", mcpLog.String())
		}
		time.Sleep(20 * time.Millisecond)
	}

	// iPhone previews the artifact over the authenticated HTTP API.
	status, body = e2eHTTP(t, "GET", base+"/v0/artifacts/"+artifactID+"?max_bytes=48", phoneToken, nil)
	if status != 200 {
		t.Fatalf("artifact preview status=%d body=%s", status, body)
	}
	var preview protocol.ArtifactPreview
	if err := json.Unmarshal(body, &preview); err != nil {
		t.Fatal(err)
	}
	if !preview.Truncated || preview.Digest != digest || preview.PreviewBytes > 48 || preview.Preview == "" {
		t.Fatalf("artifact preview = %+v", preview)
	}
	if strings.Contains(string(body), dataDir) {
		t.Fatal("HTTP artifact preview leaked a host path")
	}

	// iPhone decides approve through the unified command route.
	decideStart := time.Now()
	status, body = e2eHTTP(t, "POST", base+"/v0/commands", phoneToken, map[string]any{
		"v": protocol.Version, "msg_id": "e2e_decide_1", "action": "decide",
		"expected_rev": gate.Rev, "gate_id": gate.GateID, "subject": gate.Subject,
		"decision": "approve", "reply_text": "approved from simulated iPhone", "selected_option": "yes",
	})
	if status != 200 {
		t.Fatalf("decide status=%d body=%s", status, body)
	}
	if err := json.Unmarshal(body, &cmdResp); err != nil {
		t.Fatal(err)
	}
	var decidedView core.GateView
	if err := json.Unmarshal(cmdResp.Result, &decidedView); err != nil || decidedView.State != "approved" || decidedView.Rev != gate.Rev+1 {
		t.Fatalf("decide result = %s err=%v", cmdResp.Result, err)
	}
	decisionSeq := cmdResp.EventSeq
	if decisionSeq == 0 {
		t.Fatal("decide response did not carry the decision event seq")
	}

	// The blocked MCP call must wake promptly with the exact latest event seq.
	select {
	case out := <-askCh:
		if out.err != nil {
			t.Fatalf("ask_human over stdio failed: %v\nmcp stderr=%s", out.err, mcpLog.String())
		}
		rec = decodeE2EMCP(t, out.res)
		if rec.Status != protocol.StatusOK || rec.Error != nil {
			t.Fatalf("ask_human final receipt = %+v", rec)
		}
		m := e2eResultMap(t, rec)
		if m["gate_id"] != gate.GateID || m["state"] != "approved" || m["blocked"] != false ||
			m["decision"] != "approve" || m["reply_text"] != "approved from simulated iPhone" ||
			m["selected_option"] != "yes" {
			t.Fatalf("ask_human structured result = %s", rec.Result)
		}
		if rec.EventSeq != decisionSeq {
			t.Fatalf("ask_human event_seq = %d, want latest decision seq %d", rec.EventSeq, decisionSeq)
		}
		if d := time.Since(decideStart); d > 4*time.Second {
			t.Fatalf("blocked MCP ask was not woken promptly: %v", d)
		}
	case <-time.After(6 * time.Second):
		t.Fatalf("ask_human did not receive the HTTP decision\nmcp stderr=%s", mcpLog.String())
	}

	// Both live WebSockets must receive the same gate.changed event.
	var eventProjection string
	for i, c := range []*websocket.Conn{macWS, phoneWS} {
		evs := readUntilSeq(t, c, decisionSeq, 6*time.Second)
		ev, ok := findEvent(evs, decisionSeq)
		if !ok || ev.Kind != "gate.changed" {
			t.Fatalf("ws %d decision event = %+v (found=%v)", i, ev, ok)
		}
		if i == 0 {
			eventProjection = string(ev.Projection)
		} else if string(ev.Projection) != eventProjection {
			t.Fatalf("mac and iphone WS projections differ:\n%s\n%s", eventProjection, ev.Projection)
		}
		var proj map[string]any
		if err := json.Unmarshal(ev.Projection, &proj); err != nil {
			t.Fatal(err)
		}
		if proj["gate_id"] != gate.GateID || proj["state"] != "approved" || proj["rev"] != float64(gate.Rev+1) {
			t.Fatalf("gate.changed projection = %s", ev.Projection)
		}
	}

	// ---- revoke the simulated iPhone: live WS cut + reconnect refused ----
	revokeRaw := wave2Admin(t, bin, socket, "revoke-device", "--device-id", phoneDevice.ID)
	var revoked protocol.DeviceView
	if err := json.Unmarshal(revokeRaw, &revoked); err != nil || revoked.Active || revoked.RevokedAt == "" {
		t.Fatalf("revoke-device = %s err=%v", revokeRaw, err)
	}
	revokeAt := time.Now()
	closed := false
	revokeDeadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(revokeDeadline) {
		_, rerr := readWSFrame(phoneWS, time.Until(revokeDeadline))
		if rerr == nil {
			continue
		}
		if errors.Is(rerr, context.DeadlineExceeded) {
			break
		}
		closed = true
		break
	}
	if !closed {
		t.Fatal("revoked iPhone WebSocket was not cut promptly")
	}
	if time.Since(revokeAt) > 3*time.Second {
		t.Fatalf("revocation took too long to cut the WS: %v", time.Since(revokeAt))
	}
	if status, _ := e2eHTTP(t, "GET", base+"/v0/snapshot", phoneToken, nil); status != 401 {
		t.Fatalf("revoked iPhone snapshot status=%d, want 401", status)
	}
	wsURL := "ws" + strings.TrimPrefix(base, "http") + "/v0/events/ws?after=0"
	dctx, dcancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer dcancel()
	if c, _, err := websocket.Dial(dctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + phoneToken}},
	}); err == nil {
		_ = c.CloseNow()
		t.Fatal("revoked iPhone reconnected its WebSocket")
	}

	// Mac remains authorised: post another message and observe it live.
	status, body = e2eHTTP(t, "GET", base+"/v0/snapshot", macToken, nil)
	if status != 200 {
		t.Fatalf("mac snapshot status=%d body=%s", status, body)
	}
	var afterSnap protocol.Snapshot
	if err := json.Unmarshal(body, &afterSnap); err != nil {
		t.Fatal(err)
	}
	var currentRev int64
	for _, m := range afterSnap.Missions {
		if m.ID == mission.ID {
			currentRev = m.Rev
		}
	}
	status, body = e2eHTTP(t, "POST", base+"/v0/commands", macToken, map[string]any{
		"v": protocol.Version, "msg_id": "e2e_post_after_revoke", "action": "post",
		"expected_rev": currentRev, "mission_id": mission.ID, "text": "mac still connected",
	})
	if status != 200 {
		t.Fatalf("mac post after iphone revoke status=%d body=%s", status, body)
	}
	if err := json.Unmarshal(body, &cmdResp); err != nil {
		t.Fatal(err)
	}
	evs := readUntilSeq(t, macWS, cmdResp.EventSeq, 4*time.Second)
	if ev, ok := findEvent(evs, cmdResp.EventSeq); !ok || ev.Kind != "message.appended" {
		t.Fatalf("mac live event after revoke = %+v", ev)
	}

	// ---- clean shutdown, no token leakage into logs, socket removed ----
	if err := mcpSession.Close(); err != nil {
		t.Fatalf("close MCP session: %v", err)
	}
	if strings.Contains(mcpLog.String(), attach.Token) {
		t.Fatal("capability token leaked into MCP stderr log")
	}
	stopServe()
	if strings.Contains(serveLog.String(), macToken) || strings.Contains(serveLog.String(), phoneToken) ||
		strings.Contains(serveLog.String(), attach.Token) {
		t.Fatal("a token leaked into serve logs")
	}
	if _, err := os.Stat(socket); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket was not cleaned up after graceful shutdown: %v", err)
	}
}

func withoutEnv(env []string, key string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// TestServeDefaultsHTTPOff guards the default-off rule at runtime: without
// --http-addr the built binary serves only its Unix socket and opens no TCP
// listening socket.
func TestServeDefaultsHTTPOff(t *testing.T) {
	bin := buildWave2Binary(t)
	dataDir, err := os.MkdirTemp("", "pgw2off-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dataDir) })
	serveCmd := exec.Command(bin, "serve", "--data-dir", dataDir)
	logBuf := &e2eBuffer{}
	serveCmd.Stdout, serveCmd.Stderr = logBuf, logBuf
	if err := serveCmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- serveCmd.Wait(); close(done) }()
	t.Cleanup(func() {
		if serveCmd.Process != nil {
			_ = serveCmd.Process.Signal(os.Interrupt)
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				_ = serveCmd.Process.Kill()
			}
		}
	})
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-done:
			t.Fatalf("serve exited early\n%s", logBuf.String())
		default:
		}
		if strings.Contains(logBuf.String(), "serving socket=") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !strings.Contains(logBuf.String(), "serving socket=") {
		t.Fatalf("serve did not become ready\n%s", logBuf.String())
	}
	if strings.Contains(logBuf.String(), "http api listening") {
		t.Fatalf("serve opened the HTTP API without --http-addr\n%s", logBuf.String())
	}
	if lsof, err := exec.LookPath("lsof"); err == nil {
		out, _ := exec.Command(lsof, "-nP", "-a", "-p", fmt.Sprint(serveCmd.Process.Pid), "-iTCP", "-sTCP:LISTEN").CombinedOutput()
		if strings.Contains(string(out), "LISTEN") {
			t.Fatalf("serve without --http-addr has a TCP listener:\n%s", out)
		}
	}
	_ = serveCmd.Process.Signal(os.Interrupt)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not shut down after SIGINT")
	}
}
