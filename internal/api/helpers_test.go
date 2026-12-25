package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"pigeon/internal/core"
	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

type apiTestEnv struct {
	t      *testing.T
	st     *store.Store
	hub    *core.Hub
	srv    *Server
	base   string
	client *http.Client

	mission core.MissionView
	run     core.RunView
	attach  core.AttachObserveResult

	macDevice    protocol.DeviceView
	macToken     string
	iphoneDevice protocol.DeviceView
	iphoneToken  string
}

func newAPIEnv(t *testing.T, tune ...func(*Options)) *apiTestEnv {
	t.Helper()
	base := t.TempDir()
	st, err := store.Open(context.Background(), filepath.Join(base, "pigeond.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	hub, err := core.NewHub(st, core.Options{})
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}
	e := &apiTestEnv{t: t, st: st, hub: hub, client: &http.Client{Timeout: 10 * time.Second}}
	e.mission, err = hub.CreateMission(context.Background(), core.CreateMissionInput{
		Title: "API test mission", WorkspaceKey: "repo:api-test", TemplateRef: "core/0.1",
	})
	if err != nil {
		t.Fatalf("CreateMission: %v", err)
	}
	e.run, err = hub.CreateRun(context.Background(), core.CreateRunInput{MissionID: e.mission.ID})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	e.attach, err = hub.AttachObserve(context.Background(), core.AttachObserveInput{
		MissionID: e.mission.ID, RunID: e.run.ID, Slot: "executor", ActorID: "api-test-actor",
	})
	if err != nil {
		t.Fatalf("AttachObserve: %v", err)
	}
	e.macDevice, e.macToken = e.pairDevice("sim-mac", "macos")
	e.iphoneDevice, e.iphoneToken = e.pairDevice("sim-iphone", "ios")

	opts := Options{Heartbeat: 80 * time.Millisecond, PollInterval: 10 * time.Millisecond}
	for _, fn := range tune {
		fn(&opts)
	}
	srv, err := Listen("127.0.0.1:0", hub, opts)
	if err != nil {
		_ = st.Close()
		t.Fatalf("api.Listen: %v", err)
	}
	e.srv = srv
	e.base = "http://" + srv.Addr()
	go func() { _ = srv.Serve() }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		_ = st.Close()
	})
	return e
}

func (e *apiTestEnv) pairDevice(name, platform string) (protocol.DeviceView, string) {
	e.t.Helper()
	p, err := e.hub.CreatePairing(context.Background(), core.CreatePairingInput{TTLSeconds: 60, Name: name, Platform: platform})
	if err != nil {
		e.t.Fatalf("CreatePairing: %v", err)
	}
	resp, err := e.hub.CompletePairing(context.Background(), protocol.PairCompleteRequest{Code: p.Code, Name: name, Platform: platform})
	if err != nil {
		e.t.Fatalf("CompletePairing: %v", err)
	}
	return resp.Device, resp.Token
}

func (e *apiTestEnv) do(method, path, token string, body any) (int, []byte) {
	e.t.Helper()
	var rdr io.Reader
	if body != nil {
		switch b := body.(type) {
		case []byte:
			rdr = bytes.NewReader(b)
		case string:
			rdr = strings.NewReader(b)
		default:
			raw, err := json.Marshal(body)
			if err != nil {
				e.t.Fatalf("marshal request body: %v", err)
			}
			rdr = bytes.NewReader(raw)
		}
	}
	req, err := http.NewRequest(method, e.base+path, rdr)
	if err != nil {
		e.t.Fatalf("NewRequest: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatalf("read %s %s: %v", method, path, err)
	}
	return resp.StatusCode, out
}

func (e *apiTestEnv) snapshot(token string) protocol.Snapshot {
	e.t.Helper()
	status, body := e.do("GET", "/v0/snapshot", token, nil)
	if status != http.StatusOK {
		e.t.Fatalf("snapshot status=%d body=%s", status, body)
	}
	var snap protocol.Snapshot
	if err := json.Unmarshal(body, &snap); err != nil {
		e.t.Fatalf("decode snapshot: %v", err)
	}
	return snap
}

func (e *apiTestEnv) reportArtifact(rel string, data []byte, mediaType string) (string, string) {
	e.t.Helper()
	staging := filepath.Join(filepath.Dir(e.st.Path()), "staging")
	path := filepath.Join(staging, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		e.t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	raw, _ := json.Marshal(map[string]any{
		"v": protocol.Version, "msg_id": "api_art_" + rel, "mission_id": e.mission.ID,
		"run_id": e.run.ID, "session_id": e.attach.SessionID, "generation": e.attach.Generation,
		"turn_id": e.attach.TurnID, "caused_by": e.attach.ObserveOpID,
		"body": map[string]any{"kind": "artifact", "staged_path": path, "digest": digest, "media_type": mediaType},
	})
	receipt := e.hub.Call(context.Background(), e.attach.Token, protocol.ToolReport, raw)
	if receipt.Status != protocol.StatusOK || receipt.Error != nil {
		e.t.Fatalf("report artifact: %+v", receipt)
	}
	var result map[string]any
	if err := json.Unmarshal(receipt.Result, &result); err != nil {
		e.t.Fatal(err)
	}
	id, _ := result["artifact_id"].(string)
	if id == "" {
		e.t.Fatalf("artifact result = %s", receipt.Result)
	}
	return id, digest
}

func (e *apiTestEnv) dialWS(token string, after int64) *websocket.Conn {
	e.t.Helper()
	url := "ws" + strings.TrimPrefix(e.base, "http") + fmt.Sprintf("/v0/events/ws?after=%d", after)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + token}},
	})
	if err != nil {
		e.t.Fatalf("websocket dial: %v", err)
	}
	e.t.Cleanup(func() { _ = c.CloseNow() })
	return c
}

func readWSFrame(c *websocket.Conn, timeout time.Duration) (wsFrame, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	_, b, err := c.Read(ctx)
	if err != nil {
		return wsFrame{}, err
	}
	var f wsFrame
	if err := json.Unmarshal(b, &f); err != nil {
		return wsFrame{}, err
	}
	return f, nil
}

func readWSFrameOK(t *testing.T, c *websocket.Conn, timeout time.Duration) wsFrame {
	t.Helper()
	f, err := readWSFrame(c, timeout)
	if err != nil {
		t.Fatalf("read websocket frame: %v", err)
	}
	return f
}

// readUntilSeq consumes frames until an events frame reaches wantSeq, and
// returns every event seen on the way. Heartbeats and hello frames are ignored.
func readUntilSeq(t *testing.T, c *websocket.Conn, wantSeq int64, timeout time.Duration) []protocol.EventView {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var seen []protocol.EventView
	for {
		remain := time.Until(deadline)
		if remain <= 0 {
			t.Fatalf("timed out waiting for event seq %d (saw %d events)", wantSeq, len(seen))
		}
		f, err := readWSFrame(c, remain)
		if err != nil {
			t.Fatalf("websocket read waiting for seq %d after %d events: %v", wantSeq, len(seen), err)
		}
		switch f.Type {
		case "hello":
			continue
		case "events":
			for _, ev := range f.Events {
				seen = append(seen, ev)
				if ev.Seq >= wantSeq {
					return seen
				}
			}
		default:
			continue
		}
	}
}

func findEvent(events []protocol.EventView, seq int64) (protocol.EventView, bool) {
	for _, ev := range events {
		if ev.Seq == seq {
			return ev, true
		}
	}
	return protocol.EventView{}, false
}
