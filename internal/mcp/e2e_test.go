package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"pigeon/internal/core"
	"pigeon/internal/protocol"
	"pigeon/internal/store"
	"pigeon/internal/uds"
	udsclient "pigeon/internal/uds/client"
)

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

type adminOutput struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  *protocol.Error `json:"error"`
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func buildPigeond(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "pgw1bin-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	bin := filepath.Join(dir, "pigeond")
	cmd := exec.Command("go", "build", "-buildvcs=false", "-o", bin, "./cmd/pigeond")
	cmd.Dir = repoRoot(t)
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go build pigeond: %v\n%s", err, out)
	}
	return bin
}

func adminCLI(t *testing.T, bin, socket string, args ...string) json.RawMessage {
	t.Helper()
	if len(args) == 0 {
		t.Fatal("adminCLI requires a subcommand")
	}
	full := append([]string{"admin", args[0], "--socket", socket}, args[1:]...)
	cmd := exec.Command(bin, full...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("pigeond admin %s failed: %v\nstdout=%s\nstderr=%s", args[0], err, stdout.String(), stderr.String())
	}
	var out adminOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("decode admin output: %v\n%s", err, stdout.String())
	}
	if !out.OK {
		t.Fatalf("admin %s returned not ok: %+v", args[0], out.Error)
	}
	return out.Result
}

func decodeCallResult(t *testing.T, res *sdk.CallToolResult) protocol.Receipt {
	t.Helper()
	if res == nil {
		t.Fatal("nil CallToolResult")
	}
	if len(res.Content) == 0 {
		t.Fatal("empty CallToolResult content")
	}
	tc, ok := res.Content[0].(*sdk.TextContent)
	if !ok {
		t.Fatalf("content type = %T, want *TextContent", res.Content[0])
	}
	var rec protocol.Receipt
	if err := json.Unmarshal([]byte(tc.Text), &rec); err != nil {
		t.Fatalf("decode receipt text: %v\n%s", err, tc.Text)
	}
	if res.IsError != protocol.IsErrorStatus(rec.Status) {
		t.Fatalf("isError=%v but receipt status=%q", res.IsError, rec.Status)
	}
	if res.StructuredContent == nil {
		t.Fatal("structuredContent is missing")
	}
	if b, err := json.Marshal(res.StructuredContent); err != nil || !json.Valid(b) {
		t.Fatalf("structuredContent is not valid JSON: %v", err)
	}
	return rec
}

func resultMap(t *testing.T, r protocol.Receipt) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(r.Result, &m); err != nil {
		t.Fatalf("decode result: %v (result=%s)", err, r.Result)
	}
	return m
}

// TestPigeondServeAndMCPRealStdioJSONRPC is the Wave 1 acceptance spine. It
// builds the real single binary, starts "pigeond serve", talks to it through
// the real admin CLI, and drives "pigeond mcp" over real newline-delimited
// stdio JSON-RPC using the official MCP Go client.
func TestPigeondServeAndMCPRealStdioJSONRPC(t *testing.T) {
	bin := buildPigeond(t)
	dataDir, err := os.MkdirTemp("/tmp", "pgw1e2e-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dataDir) })
	socket := filepath.Join(dataDir, uds.SocketName)

	serveCtx, serveCancel := context.WithCancel(context.Background())
	defer serveCancel()
	serveCmd := exec.CommandContext(serveCtx, bin, "serve", "--data-dir", dataDir)
	serveLog := &lockedBuffer{}
	serveCmd.Stdout = serveLog
	serveCmd.Stderr = serveLog
	if err := serveCmd.Start(); err != nil {
		t.Fatalf("start serve: %v", err)
	}
	serveDone := make(chan error, 1)
	var serveErr error
	var serveStopOnce sync.Once
	go func() {
		serveErr = serveCmd.Wait()
		serveDone <- serveErr
		close(serveDone)
	}()
	stopServe := func() {
		serveStopOnce.Do(func() {
			_ = serveCmd.Process.Signal(os.Interrupt)
			select {
			case <-serveDone:
			case <-time.After(5 * time.Second):
				serveCancel()
				<-serveDone
			}
		})
	}
	t.Cleanup(stopServe)

	client := udsclient.NewClient(socket)
	defer client.CloseIdleConnections()
	deadline := time.Now().Add(10 * time.Second)
	for {
		select {
		case <-serveDone:
			t.Fatalf("serve exited early: %v\n%s", serveErr, serveLog.String())
		default:
		}
		hctx, hcancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		herr := client.Health(hctx)
		hcancel()
		if herr == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("serve did not become healthy: %v\n%s", herr, serveLog.String())
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Admin setup through the real built CLI, including --limits tightening.
	var mission core.MissionView
	if err := json.Unmarshal(adminCLI(t, bin, socket, "create-mission", "--title", "E2E Mission", "--workspace-key", "repo:e2e"), &mission); err != nil {
		t.Fatalf("decode mission: %v", err)
	}
	var run core.RunView
	if err := json.Unmarshal(adminCLI(t, bin, socket, "create-run", "--mission-id", mission.ID, "--limits", `{"max_turns":4,"max_handoffs":4}`), &run); err != nil {
		t.Fatalf("decode run: %v", err)
	}
	if run.Limits.MaxTurns != 4 || run.Limits.MaxHandoffs != 4 {
		t.Fatalf("tightened limits not persisted: %+v", run.Limits)
	}
	var attach core.AttachObserveResult
	if err := json.Unmarshal(adminCLI(t, bin, socket, "attach-observe", "--mission-id", mission.ID, "--run-id", run.ID, "--slot", "executor", "--actor-id", "actor-e2e"), &attach); err != nil {
		t.Fatalf("decode attach: %v", err)
	}
	if attach.Token == "" || attach.TurnID == "" || attach.ObserveOpID == "" {
		t.Fatalf("attach result incomplete: %+v", attach)
	}

	// Start the real mcp subcommand via the official SDK CommandTransport. Its
	// stdin/stdout are the real stdio JSON-RPC channel.
	mcpCmd := exec.Command(bin, "mcp", "--socket", socket)
	mcpCmd.Env = append(os.Environ(), "PIGEON_TOKEN="+attach.Token)
	mcpLog := &lockedBuffer{}
	mcpCmd.Stderr = mcpLog
	mcpClient := sdk.NewClient(&sdk.Implementation{Name: "pigeon-e2e-client", Version: "0.1.0"}, nil)
	transport := &sdk.CommandTransport{Command: mcpCmd, TerminateDuration: 2 * time.Second}
	rootCtx, rootCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer rootCancel()
	session, err := mcpClient.Connect(rootCtx, transport, nil)
	if err != nil {
		t.Fatalf("mcp initialize over stdio: %v\nstderr=%s\nserve=%s", err, mcpLog.String(), serveLog.String())
	}
	mcpClosed := false
	t.Cleanup(func() {
		if !mcpClosed {
			_ = session.Close()
		}
	})

	listRes, err := session.ListTools(rootCtx, nil)
	if err != nil {
		t.Fatalf("tools/list: %v\nstderr=%s", err, mcpLog.String())
	}
	var names []string
	for _, tool := range listRes.Tools {
		names = append(names, tool.Name)
		if tool.InputSchema == nil {
			t.Errorf("tool %s has no input schema", tool.Name)
		}
	}
	sort.Strings(names)
	want := append([]string(nil), protocol.ToolNames...)
	sort.Strings(want)
	if fmt.Sprint(names) != fmt.Sprint(want) {
		t.Fatalf("tools/list = %v, want exactly %v", names, want)
	}

	envelope := func(msgID, turn, cause string, body any) map[string]any {
		return map[string]any{
			"v": protocol.Version, "msg_id": msgID, "mission_id": mission.ID, "run_id": run.ID,
			"session_id": attach.SessionID, "generation": attach.Generation, "turn_id": turn,
			"caused_by": cause, "body": body,
		}
	}
	call := func(name string, args map[string]any) (*sdk.CallToolResult, error) {
		cctx, cancel := context.WithTimeout(context.Background(), 25000*time.Millisecond)
		defer cancel()
		return session.CallTool(cctx, &sdk.CallToolParams{Name: name, Arguments: args})
	}

	// 1) report progress over real stdio.
	res, err := call("report", envelope("m_e2e_progress", attach.TurnID, attach.ObserveOpID, map[string]any{
		"kind": "progress", "phase": "e2e", "text": "started over stdio",
	}))
	if err != nil {
		t.Fatalf("report progress rpc: %v", err)
	}
	rec := decodeCallResult(t, res)
	if rec.Status != protocol.StatusOK || rec.Error != nil {
		t.Fatalf("report progress receipt: %+v", rec)
	}

	// 2) report artifact: write valid bytes under the Hub staging root.
	staging := filepath.Join(dataDir, "staging")
	artifactBytes := []byte("wave 1 end to end artifact\n")
	artifactPath := filepath.Join(staging, "e2e-artifact.txt")
	if err := os.WriteFile(artifactPath, artifactBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(artifactBytes)
	digest := hex.EncodeToString(sum[:])
	res, err = call("report", envelope("m_e2e_artifact", attach.TurnID, attach.ObserveOpID, map[string]any{
		"kind": "artifact", "staged_path": artifactPath, "digest": digest, "media_type": "text/plain",
	}))
	if err != nil {
		t.Fatalf("report artifact rpc: %v", err)
	}
	rec = decodeCallResult(t, res)
	if rec.Status != protocol.StatusOK || rec.Error != nil {
		t.Fatalf("report artifact receipt: %+v", rec)
	}
	artResult := resultMap(t, rec)
	artifactID, _ := artResult["artifact_id"].(string)
	if artifactID == "" || artResult["digest"] != digest {
		t.Fatalf("artifact result = %s", rec.Result)
	}

	// 3) ask_human blocks over stdio; another local admin side decides; the
	// blocked MCP call must receive the structured approval immediately.
	askParams := &sdk.CallToolParams{
		Name: "ask_human",
		Arguments: envelope("m_e2e_ask", attach.TurnID, attach.ObserveOpID, map[string]any{
			"kind": "plan", "question": "Approve the E2E artifact plan?", "proposal_ref": artifactID,
			"options": []string{"yes", "no"}, "wait_ms": 20000,
		}),
	}
	askCtx, askCancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer askCancel()
	askCh := make(chan struct {
		res *sdk.CallToolResult
		err error
	}, 1)
	go func() {
		r, e := session.CallTool(askCtx, askParams)
		askCh <- struct {
			res *sdk.CallToolResult
			err error
		}{r, e}
	}()

	// Read the persisted gate from an independent SQLite connection (WAL read)
	// to obtain its authoritative id/rev/subject for the other side's decide.
	ro, err := store.Open(context.Background(), filepath.Join(dataDir, "pigeond.db"))
	if err != nil {
		t.Fatalf("open read connection: %v\n%s", err, serveLog.String())
	}
	defer ro.Close()
	var gate store.Gate
	waitDeadline := time.Now().Add(8 * time.Second)
	for {
		if err := ro.Read(context.Background(), func(q *store.Queries) error {
			gs, e := q.ListGatesByMission(context.Background(), mission.ID)
			if e != nil {
				return e
			}
			for _, g := range gs {
				if g.State == "pending_human" {
					gate = g
					return nil
				}
			}
			return nil
		}); err != nil {
			t.Fatalf("read gate: %v", err)
		}
		if gate.ID != "" {
			break
		}
		if time.Now().After(waitDeadline) {
			t.Fatalf("ask_human did not create a pending gate over stdio\nstderr=%s", mcpLog.String())
		}
		time.Sleep(15 * time.Millisecond)
	}

	decideStart := time.Now()
	decideArgs := []string{"decide", "--msg-id", "e2e_decide_1", "--gate-id", gate.ID,
		"--expected-rev", fmt.Sprint(gate.Rev), "--subject", gate.SubjectHash, "--decision", "approve",
		"--reply-text", "approved by e2e", "--selected-option", "yes", "--decider-id", "human-e2e"}
	decideResult := adminCLI(t, bin, socket, decideArgs...)
	var decided core.GateView
	if err := json.Unmarshal(decideResult, &decided); err != nil {
		t.Fatalf("decode decide result: %v", err)
	}
	if decided.State != "approved" || decided.Rev != gate.Rev+1 {
		t.Fatalf("decide view = %+v", decided)
	}
	// Same msg_id and same request returns the original successful decision,
	// even though expected_rev has already advanced.
	var replayedDecision core.GateView
	if err := json.Unmarshal(adminCLI(t, bin, socket, decideArgs...), &replayedDecision); err != nil {
		t.Fatalf("decode replayed decide: %v", err)
	}
	if replayedDecision.State != decided.State || replayedDecision.Rev != decided.Rev || replayedDecision.Decision != decided.Decision {
		t.Fatalf("idempotent decide replay changed result: first=%+v second=%+v", decided, replayedDecision)
	}
	select {
	case out := <-askCh:
		if out.err != nil {
			t.Fatalf("ask_human over stdio failed: %v\nstderr=%s", out.err, mcpLog.String())
		}
		rec := decodeCallResult(t, out.res)
		if rec.Status != protocol.StatusOK || rec.Error != nil {
			t.Fatalf("ask_human after approve: %+v", rec)
		}
		m := resultMap(t, rec)
		if m["gate_id"] != gate.ID || m["state"] != "approved" || m["blocked"] != false ||
			m["decision"] != "approve" || m["reply_text"] != "approved by e2e" || m["selected_option"] != "yes" {
			t.Fatalf("structured approval returned by MCP = %s", rec.Result)
		}
		if d := time.Since(decideStart); d > 4*time.Second {
			t.Fatalf("blocked MCP call was not woken promptly: %v", d)
		}
	case <-time.After(5 * time.Second):
		askCancel()
		t.Fatalf("ask_human over stdio did not receive decision wake\nstderr=%s", mcpLog.String())
	}

	// 4) gate_wait returns the authoritative approved state over the same stdio session.
	res, err = call("gate_wait", envelope("m_e2e_gate_wait", attach.TurnID, attach.ObserveOpID, map[string]any{
		"gate_id": gate.ID, "wait_ms": 0,
	}))
	if err != nil {
		t.Fatalf("gate_wait rpc: %v", err)
	}
	rec = decodeCallResult(t, res)
	if rec.Status != protocol.StatusOK || rec.Error != nil {
		t.Fatalf("gate_wait receipt: %+v", rec)
	}
	if gm := resultMap(t, rec); gm["state"] != "approved" || gm["reply_text"] != "approved by e2e" {
		t.Fatalf("gate_wait result = %s", rec.Result)
	}

	// 5) handoff is the fourth real stdio tool and queues under budget.
	res, err = call("handoff", envelope("m_e2e_handoff", attach.TurnID, attach.ObserveOpID, map[string]any{
		"target_slot": "reviewer", "objective_ref": "obj:e2e", "artifact_ids": []string{artifactID},
		"acceptance_ref": "acceptance:e2e", "session_mode": "new",
	}))
	if err != nil {
		t.Fatalf("handoff rpc: %v", err)
	}
	rec = decodeCallResult(t, res)
	if rec.Status != protocol.StatusQueued || rec.Error != nil {
		t.Fatalf("handoff receipt = %+v", rec)
	}
	if hm := resultMap(t, rec); hm["target_slot"] != "reviewer" {
		t.Fatalf("handoff result = %s", rec.Result)
	}

	// The still-open MCP session can be closed cleanly; no token must appear in
	// its stderr logs (stdout is protocol-only or the SDK client would fail).
	if err := session.Close(); err != nil {
		t.Fatalf("close MCP session: %v", err)
	}
	mcpClosed = true
	if logs := mcpLog.String(); bytes.Contains([]byte(logs), []byte(attach.Token)) {
		t.Fatal("capability token appeared in MCP stderr log")
	}

	// Last admin CLI coverage: stop/rearm using the current epoch.
	var stopped core.ControlView
	if err := json.Unmarshal(adminCLI(t, bin, socket, "stop", "--reason", "e2e final smoke"), &stopped); err != nil {
		t.Fatalf("decode stop: %v", err)
	}
	if !stopped.Stopped || stopped.Epoch != attach.Epoch+1 {
		t.Fatalf("stop view = %+v, attach epoch = %d", stopped, attach.Epoch)
	}
	var rearmed core.ControlView
	if err := json.Unmarshal(adminCLI(t, bin, socket, "rearm", "--epoch", fmt.Sprint(stopped.Epoch)), &rearmed); err != nil {
		t.Fatalf("decode rearm: %v", err)
	}
	if rearmed.Stopped || rearmed.Epoch != stopped.Epoch {
		t.Fatalf("rearm view = %+v", rearmed)
	}

	// Graceful shutdown: the persistent "serve" process exits on SIGINT.
	stopServe()
	if serveErr != nil {
		t.Fatalf("serve exited with error: %v\n%s", serveErr, serveLog.String())
	}
	if serveLog.String() != "" && bytes.Contains([]byte(serveLog.String()), []byte(attach.Token)) {
		t.Fatal("capability token appeared in serve stderr log")
	}
	if _, err := os.Stat(socket); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket was not cleaned up after graceful shutdown: %v", err)
	}
	// No leftover TCP/localhost server path is part of this test; all calls used
	// the private UDS. This also asserts graceful exit did not report an error.
	select {
	case <-serveDone:
	default:
		t.Fatal("serve process still running after stopServe")
	}
	// Fully stopping the outer command context is harmless after exit.
	rootCancel()
	askCancel()
}

// A serve process that disappears without its clean-shutdown marker must make
// the next boot persist Stop before it will accept new work.
func TestUncleanServeExitFreezesNextStartup(t *testing.T) {
	bin := buildPigeond(t)
	dir, err := os.MkdirTemp("/tmp", "pgw1crash-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, uds.SocketName)

	start := func() (*exec.Cmd, chan error, *lockedBuffer, *udsclient.Client) {
		cmd := exec.Command(bin, "serve", "--data-dir", dir)
		logBuf := &lockedBuffer{}
		cmd.Stdout, cmd.Stderr = logBuf, logBuf
		if err := cmd.Start(); err != nil {
			t.Fatalf("start serve: %v", err)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait(); close(done) }()
		c := udsclient.NewClient(socket)
		deadline := time.Now().Add(8 * time.Second)
		for {
			select {
			case <-done:
				t.Fatalf("serve exited early\n%s", logBuf.String())
			default:
			}
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			err := c.Health(ctx)
			cancel()
			if err == nil {
				return cmd, done, logBuf, c
			}
			if time.Now().After(deadline) {
				_ = cmd.Process.Kill()
				t.Fatalf("serve not healthy: %v\n%s", err, logBuf.String())
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	cmd1, done1, _, client1 := start()
	defer client1.CloseIdleConnections()
	var mission core.MissionView
	if err := json.Unmarshal(adminCLI(t, bin, socket, "create-mission", "--title", "Crash test", "--workspace-key", "repo:crash"), &mission); err != nil {
		t.Fatal(err)
	}
	var run core.RunView
	if err := json.Unmarshal(adminCLI(t, bin, socket, "create-run", "--mission-id", mission.ID), &run); err != nil {
		t.Fatal(err)
	}
	// Simulate a crash: SIGKILL leaves both the socket and the running marker.
	if err := cmd1.Process.Kill(); err != nil {
		t.Fatalf("kill serve: %v", err)
	}
	<-done1
	client1.CloseIdleConnections()
	if unclean, err := uds.UncleanPreviousRun(dir); err != nil || !unclean {
		t.Fatalf("after SIGKILL unclean=%v err=%v, want marker present", unclean, err)
	}

	cmd2, done2, log2, client2 := start()
	defer client2.CloseIdleConnections()
	stopped := false
	t.Cleanup(func() {
		if stopped {
			return
		}
		_ = cmd2.Process.Signal(os.Interrupt)
		select {
		case <-done2:
		case <-time.After(3 * time.Second):
			_ = cmd2.Process.Kill()
			<-done2
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ctrlResp, err := client2.Admin(ctx, uds.AdminControl, nil)
	if err != nil || ctrlResp == nil || !ctrlResp.OK {
		t.Fatalf("admin control after crash restart: resp=%+v err=%v\n%s", ctrlResp, err, log2.String())
	}
	var cv core.ControlView
	if err := json.Unmarshal(ctrlResp.Result, &cv); err != nil {
		t.Fatal(err)
	}
	if !cv.Stopped || cv.Epoch < 2 {
		t.Fatalf("unclean restart did not persist Stop: %+v\n%s", cv, log2.String())
	}
	// No capability token can be issued while the crash-frozen Hub is stopped.
	attachResp, err := client2.Admin(ctx, uds.AdminAttachObserve, core.AttachObserveInput{
		MissionID: mission.ID, RunID: run.ID, Slot: "executor", ActorID: "crash-test",
	})
	if err != nil || attachResp == nil || attachResp.OK || attachResp.Error == nil || attachResp.Error.Code != protocol.CodeStopped {
		t.Fatalf("attach after crash freeze = %+v err=%v, want STOPPED", attachResp, err)
	}
	// Only an explicit rearm with the current epoch resumes service.
	rearmResp, err := client2.Admin(ctx, uds.AdminRearm, map[string]any{"expected_epoch": cv.Epoch})
	if err != nil || rearmResp == nil || !rearmResp.OK {
		t.Fatalf("rearm after crash freeze: resp=%+v err=%v", rearmResp, err)
	}
	if err := cmd2.Process.Signal(os.Interrupt); err != nil {
		t.Fatalf("interrupt serve: %v", err)
	}
	select {
	case <-done2:
		stopped = true
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not stop cleanly after crash test")
	}
	if unclean, err := uds.UncleanPreviousRun(dir); err != nil || unclean {
		t.Fatalf("after clean shutdown unclean=%v err=%v, want marker removed", unclean, err)
	}
}
