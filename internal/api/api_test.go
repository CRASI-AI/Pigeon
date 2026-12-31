package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"pigeon/internal/core"
	"pigeon/internal/discovery"
	"pigeon/internal/protocol"
	"pigeon/internal/quota"
	"pigeon/internal/store"
	"pigeon/internal/telemetry"
)

type staticCatalogProvider struct {
	mu          sync.Mutex
	calls       int
	lastRefresh bool
	catalog     protocol.EngineCatalog
}

func (p *staticCatalogProvider) Catalog(_ context.Context, refresh bool) protocol.EngineCatalog {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	p.lastRefresh = refresh
	return p.catalog
}

func TestValidateBindAddrRules(t *testing.T) {
	allowed := []string{
		"127.0.0.1:0", "127.0.0.1:8080", "[::1]:8080", "localhost:8080",
		"10.0.0.5:80", "172.16.3.4:80", "192.168.1.4:80",
		"100.64.0.2:8080", "100.127.255.254:1", "[fd12:3456::1]:8080",
	}
	for _, addr := range allowed {
		if err := ValidateBindAddr(addr); err != nil {
			t.Errorf("ValidateBindAddr(%q) = %v, want allowed", addr, err)
		}
	}
	rejected := []string{
		"0.0.0.0:8080", "[::]:8080", ":8080", "", "8.8.8.8:8080",
		"169.254.1.1:80", "224.0.0.1:80", "example.com:8080",
		"127.0.0.1", "127.0.0.1:notaport", "100.128.0.1:80",
	}
	for _, addr := range rejected {
		if err := ValidateBindAddr(addr); err == nil {
			t.Errorf("ValidateBindAddr(%q) succeeded, want rejection", addr)
		}
	}
	if _, err := Listen("0.0.0.0:0", nil, Options{}); err == nil {
		t.Fatal("Listen(0.0.0.0) succeeded, want wildcard rejection")
	}
	if _, err := Listen("[::]:0", nil, Options{}); err == nil {
		t.Fatal("Listen([::]) succeeded, want wildcard rejection")
	}
}

func TestHTTPAuthPairingAndSnapshot(t *testing.T) {
	e := newAPIEnv(t)
	ctx := context.Background()

	unauthed := []struct{ method, path, body string }{
		{"GET", "/v0/snapshot", ""},
		{"GET", "/v0/events?after=0", ""},
		{"GET", "/v0/quotas", ""},
		{"GET", "/v0/artifacts/not-an-id", ""},
		{"GET", "/v0/engines/catalog", ""},
		{"GET", "/v0/artifacts/" + "art_" + strings.Repeat("0", 32) + "/raw", ""},
		{"POST", "/v0/missions/" + "mis_missing" + "/attachments", ""},
		{"POST", "/v0/commands", `{}`},
		{"POST", "/v0/stop", `{}`},
	}
	for _, tc := range unauthed {
		var body any
		if tc.body != "" {
			body = tc.body
		}
		status, out := e.do(tc.method, tc.path, "", body)
		if status != http.StatusUnauthorized {
			t.Errorf("%s %s without token = %d (%s), want 401", tc.method, tc.path, status, out)
		}
	}
	if status, _ := e.do("GET", "/v0/snapshot", "not-a-real-token", nil); status != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d, want 401", status)
	}

	// One-time pairing over the only unauthenticated route.
	p, err := e.hub.CreatePairing(ctx, core.CreatePairingInput{TTLSeconds: 30})
	if err != nil {
		t.Fatalf("CreatePairing: %v", err)
	}
	status, body := e.do("POST", "/v0/pair/complete", "", map[string]any{
		"code": p.Code, "name": "simulated phone", "platform": "ios",
	})
	if status != http.StatusOK {
		t.Fatalf("pair complete status=%d body=%s", status, body)
	}
	var pr protocol.PairCompleteResponse
	if err := json.Unmarshal(body, &pr); err != nil || pr.Token == "" || pr.Device.ID == "" {
		t.Fatalf("pair complete response = %s err=%v", body, err)
	}
	if pr.Device.Platform != "ios" || pr.Device.Name != "simulated phone" {
		t.Fatalf("paired device = %+v", pr.Device)
	}
	// The same code can never be used a second time.
	if status, _ := e.do("POST", "/v0/pair/complete", "", map[string]any{
		"code": p.Code, "name": "again", "platform": "ios",
	}); status != http.StatusUnauthorized {
		t.Fatalf("second pair complete status=%d, want 401", status)
	}
	if status, _ := e.do("POST", "/v0/pair/complete", "", map[string]any{
		"code": "not-a-pairing-code", "name": "again", "platform": "ios",
	}); status != http.StatusUnauthorized {
		t.Fatalf("unknown pair code status=%d, want 401", status)
	}
	// The freshly minted token works for the authenticated snapshot.
	snap := e.snapshot(pr.Token)
	if snap.V != protocol.Version || snap.StreamID == "" || snap.HighWater == 0 {
		t.Fatalf("snapshot envelope = %+v", snap)
	}
	if len(snap.Missions) != 1 || snap.Missions[0].ID != e.mission.ID {
		t.Fatalf("snapshot missions = %+v", snap.Missions)
	}
	foundSession := false
	for _, s := range snap.Sessions {
		if s.ID == e.attach.SessionID && s.Active {
			foundSession = true
		}
	}
	if !foundSession {
		t.Fatalf("snapshot active sessions = %+v", snap.Sessions)
	}

	// Malformed command bodies are strict-decoded and rejected.
	if status, _ := e.do("POST", "/v0/commands", e.macToken, `{"v":"0.1","msg_id":"x","action":"post","expected_rev":1,"unknown":true}`); status != http.StatusBadRequest {
		t.Fatalf("strict decode status=%d, want 400", status)
	}
}

func TestHTTPEngineCatalogIsAuthenticatedReadOnlyAndHonorsRefresh(t *testing.T) {
	provider := &staticCatalogProvider{catalog: protocol.EngineCatalog{
		V: protocol.Version, GeneratedAt: "2026-12-29T08:00:00Z",
		Engines: []protocol.EngineCatalogEntry{
			{
				Provider: "engine-a", SupportsModel: true, SupportsEffort: true,
				SupportsImages: true, DefaultEfforts: []string{"low", "high"},
				Models: []protocol.EngineModelOption{{ID: "model-a", DisplayName: "Model A"}},
			},
			{Provider: "engine-b", SupportsImages: true, Models: []protocol.EngineModelOption{}},
		},
	}}
	e := newAPIEnv(t, func(opts *Options) { opts.Catalog = provider })
	if status, _ := e.do("GET", "/v0/engines/catalog", "", nil); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated catalog status = %d, want 401", status)
	}
	status, body := e.do("GET", "/v0/engines/catalog", e.macToken, nil)
	if status != http.StatusOK {
		t.Fatalf("catalog status=%d body=%s", status, body)
	}
	var got protocol.EngineCatalog
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode catalog: %v (%s)", err, body)
	}
	if got.V != protocol.Version || len(got.Engines) != 2 || got.Engines[0].Models[0].ID != "model-a" {
		t.Fatalf("catalog = %+v", got)
	}
	provider.mu.Lock()
	if provider.calls != 1 || provider.lastRefresh {
		t.Fatalf("first catalog call = calls:%d refresh:%v", provider.calls, provider.lastRefresh)
	}
	provider.mu.Unlock()
	status, _ = e.do("GET", "/v0/engines/catalog?refresh=1", e.iphoneToken, nil)
	if status != http.StatusOK {
		t.Fatalf("forced catalog status = %d", status)
	}
	provider.mu.Lock()
	if provider.calls != 2 || !provider.lastRefresh {
		t.Fatalf("forced catalog call = calls:%d refresh:%v", provider.calls, provider.lastRefresh)
	}
	provider.mu.Unlock()
	// A second authenticated device gets the same read-only catalog.
	if status, _ := e.do("GET", "/v0/engines/catalog", e.iphoneToken, nil); status != http.StatusOK {
		t.Fatalf("iphone catalog status = %d", status)
	}
}

func TestHTTPImagesUploadFetchHeadersLimitsAndDispatch(t *testing.T) {
	e := newAPIEnv(t)
	ctx := context.Background()
	png := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 13, 'I', 'H', 'D', 'R'}
	doRaw := func(method, path, token, contentType string, body []byte) (int, http.Header, []byte) {
		t.Helper()
		req, err := http.NewRequest(method, e.base+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := e.client.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		out, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read %s %s: %v", method, path, err)
		}
		return resp.StatusCode, resp.Header.Clone(), out
	}

	path := "/v0/missions/" + e.mission.ID + "/attachments"
	if status, _, _ := doRaw("POST", path, "", "image/png", png); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated upload status = %d, want 401", status)
	}
	if status, _, _ := doRaw("POST", path, e.macToken, "image/gif", []byte("GIF89a")); status != http.StatusBadRequest {
		t.Fatalf("unsupported upload status = %d, want 400", status)
	}
	if status, _, _ := doRaw("POST", path, e.macToken, "image/png", bytes.Repeat([]byte{0}, 10<<20+1)); status == http.StatusOK {
		t.Fatal("oversized upload succeeded")
	}
	status, _, body := doRaw("POST", path, e.macToken, "image/png", png)
	if status != http.StatusOK {
		t.Fatalf("upload status=%d body=%s", status, body)
	}
	var uploaded protocol.UploadedAttachment
	if err := json.Unmarshal(body, &uploaded); err != nil {
		t.Fatalf("decode upload: %v (%s)", err, body)
	}
	if uploaded.ID == "" || uploaded.MediaType != "image/png" ||
		uploaded.Bytes != int64(len(png)) || uploaded.Digest != protocol.SHA256Hex(png) {
		t.Fatalf("uploaded = %+v", uploaded)
	}
	// Same digest in the same mission is idempotent.
	status, _, body = doRaw("POST", path, e.iphoneToken, "image/png", png)
	if status != http.StatusOK {
		t.Fatalf("idempotent upload status=%d body=%s", status, body)
	}
	var again protocol.UploadedAttachment
	if err := json.Unmarshal(body, &again); err != nil || again.ID != uploaded.ID {
		t.Fatalf("idempotent upload = %+v err=%v", again, err)
	}

	rawPath := "/v0/artifacts/" + uploaded.ID + "/raw"
	if status, _, _ := doRaw("GET", rawPath, "", "", nil); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated raw status = %d, want 401", status)
	}
	status, headers, body := doRaw("GET", rawPath, e.macToken, "", nil)
	if status != http.StatusOK {
		t.Fatalf("raw status=%d body=%s", status, body)
	}
	if !bytes.Equal(body, png) ||
		headers.Get("Content-Type") != "image/png" ||
		headers.Get("Cache-Control") != "private, max-age=3600" ||
		headers.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("raw response headers=%v body=%x", headers, body)
	}
	_, textArtifactID := e.reportArtifact("api-text.txt", []byte("not image"), "text/plain")
	if status, _, _ := doRaw("GET", "/v0/artifacts/"+textArtifactID+"/raw", e.macToken, "", nil); status != http.StatusBadRequest {
		t.Fatalf("non-image raw status = %d, want 400", status)
	}

	snap := e.snapshot(e.macToken)
	status, body = e.do("POST", "/v0/commands", e.macToken, map[string]any{
		"v": protocol.Version, "msg_id": "cmd_http_image_dispatch", "action": "dispatch",
		"expected_rev": snap.Missions[0].Rev, "mission_id": e.mission.ID,
		"slot": "executor", "provider_kind": "engine-a", "permission_tier": "readonly",
		"model": "model-a", "reasoning_effort": "high", "attachment_ids": []string{uploaded.ID},
	})
	if status != http.StatusOK {
		t.Fatalf("image dispatch status=%d body=%s", status, body)
	}
	var cmdResp protocol.CommandResponse
	if err := json.Unmarshal(body, &cmdResp); err != nil || cmdResp.Status != protocol.StatusOK {
		t.Fatalf("image dispatch response = %s err=%v", body, err)
	}
	messages, err := e.hub.ListMissionMessages(ctx, e.mission.ID, 100)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, message := range messages.Messages {
		if message.Kind != "command.dispatch" {
			continue
		}
		var dispatchBody map[string]any
		if err := json.Unmarshal(message.Body, &dispatchBody); err != nil {
			t.Fatal(err)
		}
		if dispatchBody["prompt"] == "请查看附图" && dispatchBody["model"] == "model-a" &&
			dispatchBody["reasoning_effort"] == "high" {
			if ids, _ := dispatchBody["attachment_ids"].([]any); len(ids) == 1 && ids[0] == uploaded.ID {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("dispatch message did not preserve image options: %+v", messages.Messages)
	}
}

func TestHTTPEventsPaginationAndArtifactPreview(t *testing.T) {
	e := newAPIEnv(t)
	initial := e.snapshot(e.macToken)

	// Walk every event over HTTP with a two-row cursor page.
	after := int64(0)
	pages := 0
	seen := 0
	for {
		status, body := e.do("GET", fmt.Sprintf("/v0/events?after=%d&limit=2", after), e.macToken, nil)
		if status != http.StatusOK {
			t.Fatalf("events status=%d body=%s", status, body)
		}
		var batch protocol.EventsBatch
		if err := json.Unmarshal(body, &batch); err != nil {
			t.Fatal(err)
		}
		if batch.StreamID != initial.StreamID || batch.After != after {
			t.Fatalf("batch envelope = %+v", batch)
		}
		for _, ev := range batch.Events {
			if ev.Seq <= after {
				t.Fatalf("event seq %d is not after %d", ev.Seq, after)
			}
			after = ev.Seq
			seen++
		}
		pages++
		if !batch.HasMore {
			if batch.HighWater != initial.HighWater {
				t.Fatalf("high water %d != snapshot %d", batch.HighWater, initial.HighWater)
			}
			break
		}
		if pages > 100 {
			t.Fatal("event pagination did not terminate")
		}
	}
	if after != initial.HighWater || seen != int(initial.HighWater) {
		t.Fatalf("walked %d events ending %d, want %d", seen, after, initial.HighWater)
	}
	if status, _ := e.do("GET", "/v0/events?after=-1", e.macToken, nil); status != http.StatusBadRequest {
		t.Fatalf("negative after status=%d, want 400", status)
	}
	if status, _ := e.do("GET", "/v0/events?limit=0", e.macToken, nil); status != http.StatusBadRequest {
		t.Fatalf("zero limit status=%d, want 400", status)
	}

	data := []byte("wave two preview body 你好世界 with enough bytes to truncate")
	id, digest := e.reportArtifact("api-preview.md", data, "text/markdown")
	status, body := e.do("GET", "/v0/artifacts/"+id+"?max_bytes=12", e.macToken, nil)
	if status != http.StatusOK {
		t.Fatalf("preview status=%d body=%s", status, body)
	}
	var pv protocol.ArtifactPreview
	if err := json.Unmarshal(body, &pv); err != nil {
		t.Fatal(err)
	}
	if !pv.Truncated || pv.PreviewBytes > 12 || pv.Digest != digest || pv.Bytes != int64(len(data)) {
		t.Fatalf("preview = %+v", pv)
	}
	if !strings.HasPrefix(string(data), pv.Preview) {
		t.Fatalf("preview is not a prefix of the object")
	}
	if pv.PreviewSHA256 == "" || pv.Truncated == false {
		t.Fatalf("preview missing digest/truncated marker")
	}
	if strings.Contains(string(body), e.base) || strings.Contains(string(body), e.st.Path()) {
		t.Fatalf("preview response leaked host path: %s", body)
	}
	// Without max_bytes the full text is returned.
	status, body = e.do("GET", "/v0/artifacts/"+id, e.macToken, nil)
	if status != http.StatusOK {
		t.Fatalf("full preview status=%d", status)
	}
	if err := json.Unmarshal(body, &pv); err != nil {
		t.Fatal(err)
	}
	if pv.Truncated || pv.Preview != string(data) {
		t.Fatalf("full preview = %+v", pv)
	}
	if status, _ := e.do("GET", "/v0/artifacts/bad", e.macToken, nil); status != http.StatusBadRequest {
		t.Fatalf("bad artifact id status=%d, want 400", status)
	}
	missing := "art_" + strings.Repeat("0", 32)
	if status, _ := e.do("GET", "/v0/artifacts/"+missing, e.macToken, nil); status != http.StatusNotFound {
		t.Fatalf("missing artifact status=%d, want 404", status)
	}
	binID, _ := e.reportArtifact("api-binary.bin", []byte{0, 1, 2, 3, 4, 5, 6, 7}, "application/octet-stream")
	if status, _ := e.do("GET", "/v0/artifacts/"+binID, e.macToken, nil); status != http.StatusBadRequest {
		t.Fatalf("binary preview status=%d, want 400", status)
	}
}

func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestWebSocketReplayLiveAndRevocation(t *testing.T) {
	e := newAPIEnv(t)
	ctx := context.Background()
	initial := e.snapshot(e.macToken)

	ws := e.dialWS(e.macToken, 0)
	hello := readWSFrameOK(t, ws, 2*time.Second)
	if hello.Type != "hello" || hello.StreamID != initial.StreamID || hello.HighWater < initial.HighWater {
		t.Fatalf("hello frame = %+v", hello)
	}
	readUntilSeq(t, ws, initial.HighWater, 3*time.Second)

	// Live event: a device post must be pushed without polling the HTTP API.
	status, body := e.do("POST", "/v0/commands", e.macToken, map[string]any{
		"v": protocol.Version, "msg_id": "ws_post_1", "action": "post",
		"expected_rev": 1, "mission_id": e.mission.ID, "text": "hello over websocket",
	})
	if status != http.StatusOK {
		t.Fatalf("post command status=%d body=%s", status, body)
	}
	var cmdResp protocol.CommandResponse
	if err := json.Unmarshal(body, &cmdResp); err != nil || cmdResp.Status != protocol.StatusOK {
		t.Fatalf("post response = %s err=%v", body, err)
	}
	live := readUntilSeq(t, ws, cmdResp.EventSeq, 3*time.Second)
	ev, ok := findEvent(live, cmdResp.EventSeq)
	if !ok || ev.Kind != "message.appended" || !strings.Contains(string(ev.Projection), "hello over websocket") {
		t.Fatalf("live event = %+v", ev)
	}
	lastSeq := cmdResp.EventSeq

	_ = ws.Close(websocket.StatusNormalClosure, "test reconnect")
	waitFor(t, 2*time.Second, "server to forget the closed mac connection", func() bool {
		return e.srv.connectionCount(e.macDevice.ID) == 0
	})

	// Append events while disconnected; reconnect with after=lastSeq must
	// replay exactly the missed suffix (zero loss).
	off1, err := e.hub.PostMessage(ctx, core.PostMessageInput{MissionID: e.mission.ID, AuthorID: "offline-test", Text: "offline one", ExpectedRev: 2})
	if err != nil {
		t.Fatalf("offline post 1: %v", err)
	}
	off2, err := e.hub.PostMessage(ctx, core.PostMessageInput{MissionID: e.mission.ID, AuthorID: "offline-test", Text: "offline two", ExpectedRev: 3})
	if err != nil {
		t.Fatalf("offline post 2: %v", err)
	}
	ws2 := e.dialWS(e.macToken, lastSeq)
	hello2 := readWSFrameOK(t, ws2, 2*time.Second)
	if hello2.Type != "hello" || hello2.After != lastSeq {
		t.Fatalf("reconnect hello = %+v", hello2)
	}
	replayed := readUntilSeq(t, ws2, off2.EventSeq, 3*time.Second)
	if replayed[0].Seq != lastSeq+1 {
		t.Fatalf("replay started at %d, want %d", replayed[0].Seq, lastSeq+1)
	}
	if _, ok := findEvent(replayed, off1.EventSeq); !ok {
		t.Fatalf("replay missed offline event %d", off1.EventSeq)
	}
	for _, ev := range replayed {
		if ev.Seq <= lastSeq {
			t.Fatalf("replay returned already-seen event %d", ev.Seq)
		}
	}

	// Revocation must close the iPhone WS immediately and reject reconnects.
	wsPhone := e.dialWS(e.iphoneToken, 0)
	readWSFrameOK(t, wsPhone, 2*time.Second)
	waitFor(t, 2*time.Second, "iphone connection registration", func() bool {
		return e.srv.connectionCount(e.iphoneDevice.ID) == 1
	})
	if _, err := e.hub.RevokeDevice(ctx, e.iphoneDevice.ID); err != nil {
		t.Fatalf("RevokeDevice: %v", err)
	}
	waitFor(t, 2*time.Second, "revoked iphone WebSocket to be kicked", func() bool {
		return e.srv.connectionCount(e.iphoneDevice.ID) == 0
	})
	// Buffered frames may still be readable briefly; the connection must end
	// with a close/error rather than staying usable.
	revokeDeadline := time.Now().Add(2 * time.Second)
	closed := false
	for time.Now().Before(revokeDeadline) {
		_, rerr := readWSFrame(wsPhone, time.Until(revokeDeadline))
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
		t.Fatal("revoked iPhone WebSocket was not closed")
	}
	if status, _ := e.do("GET", "/v0/snapshot", e.iphoneToken, nil); status != http.StatusUnauthorized {
		t.Fatalf("revoked token snapshot status=%d, want 401", status)
	}
	url := "ws" + strings.TrimPrefix(e.base, "http") + "/v0/events/ws?after=0"
	dctx, dcancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer dcancel()
	if c, _, err := websocket.Dial(dctx, url, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + e.iphoneToken}},
	}); err == nil {
		_ = c.CloseNow()
		t.Fatal("revoked device reconnected its WebSocket")
	}
	// The other device stays connected and authorised.
	if e.srv.connectionCount(e.macDevice.ID) != 1 {
		t.Fatalf("mac connection count = %d after iphone revocation", e.srv.connectionCount(e.macDevice.ID))
	}
	if status, _ := e.do("GET", "/v0/snapshot", e.macToken, nil); status != http.StatusOK {
		t.Fatalf("mac snapshot status=%d after iphone revocation", status)
	}
}

func TestStopBroadcastAdvancesEpochAndIsIdempotent(t *testing.T) {
	e := newAPIEnv(t)
	snap := e.snapshot(e.macToken)
	ws := e.dialWS(e.macToken, snap.HighWater)
	hello := readWSFrameOK(t, ws, 2*time.Second)
	if hello.Type != "hello" {
		t.Fatalf("hello = %+v", hello)
	}

	status, body := e.do("POST", "/v0/stop", e.macToken, map[string]any{"reason": "wave2 stop test"})
	if status != http.StatusOK {
		t.Fatalf("stop status=%d body=%s", status, body)
	}
	var stop struct {
		Epoch    int64 `json:"epoch"`
		Stopped  bool  `json:"stopped"`
		Rev      int64 `json:"rev"`
		EventSeq int64 `json:"event_seq"`
	}
	if err := json.Unmarshal(body, &stop); err != nil || !stop.Stopped || stop.Epoch != snap.Control.Epoch+1 || stop.EventSeq == 0 {
		t.Fatalf("stop response = %s err=%v", body, err)
	}
	events := readUntilSeq(t, ws, stop.EventSeq, 3*time.Second)
	ev, ok := findEvent(events, stop.EventSeq)
	if !ok || ev.Kind != "control.stopped" {
		t.Fatalf("stop event = %+v", ev)
	}
	var proj map[string]any
	if err := json.Unmarshal(ev.Projection, &proj); err != nil || proj["epoch"] != float64(stop.Epoch) || proj["stopped"] != true {
		t.Fatalf("control.stopped projection = %s", ev.Projection)
	}

	// A repeated urgent stop is idempotent: epoch must not advance again.
	status, body = e.do("POST", "/v0/stop", e.macToken, map[string]any{"reason": "again"})
	if status != http.StatusOK {
		t.Fatalf("second stop status=%d", status)
	}
	var stop2 struct {
		Epoch   int64 `json:"epoch"`
		Stopped bool  `json:"stopped"`
	}
	if err := json.Unmarshal(body, &stop2); err != nil || !stop2.Stopped || stop2.Epoch != stop.Epoch {
		t.Fatalf("second stop = %s", body)
	}
	// Ordinary commands are refused while stopped, but stop itself succeeded
	// without any queue interaction.
	status, body = e.do("POST", "/v0/commands", e.macToken, map[string]any{
		"v": protocol.Version, "msg_id": "post_while_stopped", "action": "post",
		"expected_rev": 1, "mission_id": e.mission.ID, "text": "blocked",
	})
	if status != http.StatusConflict {
		t.Fatalf("post while stopped status=%d body=%s, want 409", status, body)
	}
	var errResp protocol.CommandResponse
	if err := json.Unmarshal(body, &errResp); err != nil || errResp.Error == nil || errResp.Error.Code != protocol.CodeStopped {
		t.Fatalf("post while stopped error = %s", body)
	}
}

func TestStopMsgIDReplayAfterRearmDoesNotStopNewGeneration(t *testing.T) {
	e := newAPIEnv(t)
	before := e.snapshot(e.macToken)

	status, body := e.do("POST", "/v0/stop", e.macToken, map[string]any{
		"reason": "idempotent stop", "msg_id": "api_stop_idem_1",
	})
	if status != http.StatusOK {
		t.Fatalf("first stop status=%d body=%s", status, body)
	}
	var first struct {
		Epoch    int64 `json:"epoch"`
		Stopped  bool  `json:"stopped"`
		Rev      int64 `json:"rev"`
		EventSeq int64 `json:"event_seq"`
	}
	if err := json.Unmarshal(body, &first); err != nil {
		t.Fatalf("decode first stop: %v body=%s", err, body)
	}
	if !first.Stopped || first.Epoch != before.Control.Epoch+1 || first.Rev == 0 || first.EventSeq == 0 {
		t.Fatalf("first stop = %+v before=%+v", first, before.Control)
	}

	status, body = e.do("POST", "/v0/commands", e.macToken, map[string]any{
		"v": protocol.Version, "msg_id": "api_rearm_after_stop", "action": "rearm",
		"expected_rev": first.Rev, "expected_epoch": first.Epoch,
	})
	if status != http.StatusOK {
		t.Fatalf("rearm status=%d body=%s", status, body)
	}
	rearmed := e.snapshot(e.macToken)
	if rearmed.Control.Stopped || rearmed.Control.Epoch != first.Epoch || rearmed.Control.Rev != first.Rev+1 {
		t.Fatalf("control after rearm = %+v, want rearmed epoch=%d rev=%d", rearmed.Control, first.Epoch, first.Rev+1)
	}

	// The same device retries the original Stop (lost receipt) after Rearm.
	// It must replay the original receipt and must not stop the new epoch.
	status, body = e.do("POST", "/v0/stop", e.macToken, map[string]any{
		"reason": "idempotent stop", "msg_id": "api_stop_idem_1",
	})
	if status != http.StatusOK {
		t.Fatalf("replayed stop status=%d body=%s", status, body)
	}
	var replayed struct {
		Epoch   int64 `json:"epoch"`
		Stopped bool  `json:"stopped"`
		Rev     int64 `json:"rev"`
	}
	if err := json.Unmarshal(body, &replayed); err != nil {
		t.Fatalf("decode replayed stop: %v body=%s", err, body)
	}
	if replayed.Epoch != first.Epoch || replayed.Rev != first.Rev {
		t.Fatalf("replayed stop receipt = %+v, want original epoch=%d rev=%d", replayed, first.Epoch, first.Rev)
	}
	afterReplay := e.snapshot(e.macToken)
	if afterReplay.Control.Stopped || afterReplay.Control.Epoch != rearmed.Control.Epoch ||
		afterReplay.Control.Rev != rearmed.Control.Rev {
		t.Fatalf("replayed Stop changed control state: after=%+v rearmed=%+v", afterReplay.Control, rearmed.Control)
	}

	// A fresh Stop still works and advances the epoch exactly once.
	status, body = e.do("POST", "/v0/stop", e.macToken, map[string]any{
		"reason": "new stop", "msg_id": "api_stop_idem_2",
	})
	if status != http.StatusOK {
		t.Fatalf("second real stop status=%d body=%s", status, body)
	}
	var second struct {
		Epoch   int64 `json:"epoch"`
		Stopped bool  `json:"stopped"`
	}
	if err := json.Unmarshal(body, &second); err != nil || !second.Stopped || second.Epoch != first.Epoch+1 {
		t.Fatalf("second real stop = %s err=%v", body, err)
	}

	// Reusing the original msg_id with a different reason is a conflict.
	status, body = e.do("POST", "/v0/stop", e.macToken, map[string]any{
		"reason": "different reason", "msg_id": "api_stop_idem_1",
	})
	if status != http.StatusConflict {
		t.Fatalf("conflicting stop msg_id status=%d body=%s, want 409", status, body)
	}
}

type blockingQuotaProvider struct{}

func (blockingQuotaProvider) Snapshot(ctx context.Context) protocol.QuotaSnapshot {
	<-ctx.Done()
	return protocol.QuotaSnapshot{Provider: "blocked", Status: protocol.QuotaStatusUnavailable, Windows: []protocol.QuotaWindow{}, Note: "timed out"}
}

func TestCommandsHTTPAndQuotaNonBlocking(t *testing.T) {
	agg := quota.NewAggregator([]quota.Entry{
		{Slot: "orchestrator", ProviderName: "blocked", Provider: blockingQuotaProvider{}},
		{Slot: "executor", ProviderName: "dsf", Provider: quota.EmptyProvider{ProviderName: "dsf"}},
	}, quota.AggregatorOptions{Timeout: time.Second, TTL: time.Minute, RefreshEvery: time.Hour})
	qctx, qcancel := context.WithCancel(context.Background())
	defer qcancel()
	agg.Start(qctx)
	e := newAPIEnv(t, func(o *Options) { o.Quota = agg })

	// The quota endpoint must return immediately even while the native source
	// is blocked, and the main control plane must stay responsive.
	start := time.Now()
	status, body := e.do("GET", "/v0/quotas", e.macToken, nil)
	if status != http.StatusOK || time.Since(start) > 500*time.Millisecond {
		t.Fatalf("quotas status=%d elapsed=%v body=%s", status, time.Since(start), body)
	}
	var ql protocol.QuotaList
	if err := json.Unmarshal(body, &ql); err != nil || ql.V != protocol.Version || len(ql.Quotas) != 2 {
		t.Fatalf("quota list = %s err=%v", body, err)
	}
	statuses := map[string]string{}
	for _, q := range ql.Quotas {
		statuses[q.Slot] = q.Status
	}
	if statuses["executor"] != protocol.QuotaStatusUnconfigured {
		t.Fatalf("executor quota status = %q, want unconfigured", statuses["executor"])
	}

	start = time.Now()
	status, body = e.do("POST", "/v0/commands", e.macToken, map[string]any{
		"v": protocol.Version, "msg_id": "http_mission_1", "action": "create_mission",
		"expected_rev": 0, "title": "HTTP command mission", "workspace_key": "repo:http-command",
	})
	if status != http.StatusOK || time.Since(start) > 500*time.Millisecond {
		t.Fatalf("create_mission status=%d elapsed=%v body=%s", status, time.Since(start), body)
	}
	var cr protocol.CommandResponse
	if err := json.Unmarshal(body, &cr); err != nil || cr.Status != protocol.StatusOK {
		t.Fatalf("create_mission response = %s", body)
	}
	var mv core.MissionView
	if err := json.Unmarshal(cr.Result, &mv); err != nil || mv.ID == "" || mv.Rev != 1 {
		t.Fatalf("create_mission result = %s", cr.Result)
	}
	// Replay by msg_id is stable.
	status, body = e.do("POST", "/v0/commands", e.macToken, map[string]any{
		"v": protocol.Version, "msg_id": "http_mission_1", "action": "create_mission",
		"expected_rev": 0, "title": "HTTP command mission", "workspace_key": "repo:http-command",
	})
	if status != http.StatusOK {
		t.Fatalf("create_mission replay status=%d", status)
	}
	if err := json.Unmarshal(body, &cr); err != nil || !cr.Replay {
		t.Fatalf("create_mission replay response = %s", body)
	}

	// post, dispatch, stale revision, and rearm through the same endpoint.
	status, body = e.do("POST", "/v0/commands", e.macToken, map[string]any{
		"v": protocol.Version, "msg_id": "http_post_1", "action": "post",
		"expected_rev": 1, "mission_id": mv.ID, "text": "device chat",
	})
	if status != http.StatusOK {
		t.Fatalf("post status=%d body=%s", status, body)
	}
	var postResp protocol.CommandResponse
	if err := json.Unmarshal(body, &postResp); err != nil {
		t.Fatal(err)
	}
	var pm core.PostMessageResult
	if err := json.Unmarshal(postResp.Result, &pm); err != nil || pm.Rev != 2 || pm.Message.ID == "" {
		t.Fatalf("post result = %s", postResp.Result)
	}
	status, body = e.do("POST", "/v0/commands", e.macToken, map[string]any{
		"v": protocol.Version, "msg_id": "http_dispatch_1", "action": "dispatch",
		"expected_rev": 2, "mission_id": mv.ID, "slot": "reviewer", "objective_ref": "objective:http",
	})
	if status != http.StatusOK {
		t.Fatalf("dispatch status=%d body=%s", status, body)
	}
	if err := json.Unmarshal(body, &cr); err != nil {
		t.Fatal(err)
	}
	var dm map[string]any
	if err := json.Unmarshal(cr.Result, &dm); err != nil || dm["run_id"] == "" || dm["state"] != "queued" {
		t.Fatalf("dispatch result = %s", cr.Result)
	}
	status, body = e.do("POST", "/v0/commands", e.macToken, map[string]any{
		"v": protocol.Version, "msg_id": "http_post_stale", "action": "post",
		"expected_rev": 1, "mission_id": mv.ID, "text": "stale",
	})
	if status != http.StatusConflict {
		t.Fatalf("stale post status=%d body=%s, want 409", status, body)
	}
	var errResp protocol.CommandResponse
	if err := json.Unmarshal(body, &errResp); err != nil || errResp.Error == nil || errResp.Error.Code != protocol.CodeStaleRev {
		t.Fatalf("stale post error = %s", body)
	}

	// Stop then rearm through the device command envelope.
	status, body = e.do("POST", "/v0/stop", e.macToken, map[string]any{"reason": "rearm test"})
	if status != http.StatusOK {
		t.Fatalf("stop status=%d", status)
	}
	var stop struct {
		Epoch int64 `json:"epoch"`
		Rev   int64 `json:"rev"`
	}
	if err := json.Unmarshal(body, &stop); err != nil {
		t.Fatal(err)
	}
	status, body = e.do("POST", "/v0/commands", e.macToken, map[string]any{
		"v": protocol.Version, "msg_id": "http_rearm_1", "action": "rearm",
		"expected_rev": stop.Rev, "expected_epoch": stop.Epoch,
	})
	if status != http.StatusOK {
		t.Fatalf("rearm status=%d body=%s", status, body)
	}
	if err := json.Unmarshal(body, &cr); err != nil {
		t.Fatal(err)
	}
	var cv core.ControlView
	if err := json.Unmarshal(cr.Result, &cv); err != nil || cv.Stopped || cv.Epoch != stop.Epoch {
		t.Fatalf("rearm result = %s", cr.Result)
	}

	// Let the background refresh finish its bounded timeout and confirm the
	// blocked source is reported as unavailable, not fatal.
	waitFor(t, 4*time.Second, "blocked quota refresh to degrade", func() bool {
		_, b := e.do("GET", "/v0/quotas", e.macToken, nil)
		var l protocol.QuotaList
		if json.Unmarshal(b, &l) != nil {
			return false
		}
		for _, q := range l.Quotas {
			if q.Slot == "orchestrator" {
				return q.Status == protocol.QuotaStatusUnavailable
			}
		}
		return false
	})
}

type blockingTelemetryProvider struct{}

func (blockingTelemetryProvider) Snapshot(ctx context.Context) protocol.SessionTelemetry {
	<-ctx.Done()
	return protocol.SessionTelemetry{
		Provider: "blocked", Status: protocol.TelemetryStatusUnavailable,
		HealthTier: protocol.HealthTierUnknown, Note: "timed out",
	}
}

func TestTelemetryHTTPIsAuthenticatedCachedAndNonBlocking(t *testing.T) {
	agg := telemetry.NewAggregator([]telemetry.Entry{
		{Slot: "executor", ProviderName: "dsh", Provider: blockingTelemetryProvider{}},
		{Slot: "mapper", ProviderName: "mcode", Provider: telemetry.EmptyProvider{ProviderName: "mcode"}},
	}, telemetry.AggregatorOptions{Timeout: time.Second, TTL: time.Minute, RefreshEvery: time.Hour})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	agg.Start(ctx)
	e := newAPIEnv(t, func(o *Options) { o.Telemetry = agg })

	if status, _ := e.do("GET", "/v0/telemetry", "", nil); status != http.StatusUnauthorized {
		t.Fatalf("telemetry without token status=%d, want 401", status)
	}
	if status, _ := e.do("GET", "/v0/telemetry", "not-a-real-token", nil); status != http.StatusUnauthorized {
		t.Fatalf("telemetry with wrong token status=%d, want 401", status)
	}

	// The HTTP path reads the cache only: it returns immediately while the
	// background provider is still blocked.
	start := time.Now()
	status, body := e.do("GET", "/v0/telemetry", e.macToken, nil)
	if status != http.StatusOK || time.Since(start) > 500*time.Millisecond {
		t.Fatalf("telemetry status=%d elapsed=%v body=%s", status, time.Since(start), body)
	}
	var list protocol.TelemetryList
	if err := json.Unmarshal(body, &list); err != nil || list.V != protocol.Version ||
		list.GeneratedAt == "" || len(list.Telemetry) != 2 {
		t.Fatalf("telemetry list = %s err=%v", body, err)
	}
	for _, item := range list.Telemetry {
		if item.Slot == "mapper" && (item.Status != protocol.TelemetryStatusUnconfigured ||
			item.HealthTier != protocol.HealthTierUnknown) {
			t.Fatalf("mapper telemetry = %+v", item)
		}
	}

	// After the bounded source timeout, the cache reports an honest unavailable
	// state (not a 500 and not a fabricated context window).
	waitFor(t, 4*time.Second, "blocked telemetry refresh to degrade", func() bool {
		_, b := e.do("GET", "/v0/telemetry", e.macToken, nil)
		var l protocol.TelemetryList
		if json.Unmarshal(b, &l) != nil {
			return false
		}
		for _, item := range l.Telemetry {
			if item.Slot == "executor" {
				return item.Status == protocol.TelemetryStatusUnavailable && item.HealthTier == protocol.HealthTierUnknown
			}
		}
		return false
	})
}

func TestTelemetryHTTPOffByDefaultAndEmptyListIsArray(t *testing.T) {
	e := newAPIEnv(t)
	status, body := e.do("GET", "/v0/telemetry", e.macToken, nil)
	if status != http.StatusOK {
		t.Fatalf("telemetry without aggregator status=%d body=%s", status, body)
	}
	if !strings.Contains(string(body), `"telemetry":[]`) {
		t.Fatalf("telemetry without aggregator must be an empty array: %s", body)
	}
	var list protocol.TelemetryList
	if err := json.Unmarshal(body, &list); err != nil || list.V != protocol.Version || len(list.Telemetry) != 0 {
		t.Fatalf("empty telemetry envelope = %s err=%v", body, err)
	}
}

func TestMissionMessagesReadOnlyAuthPaginationAndNotFound(t *testing.T) {
	e := newAPIEnv(t)
	ctx := context.Background()
	base := "/v0/missions/" + e.mission.ID + "/messages"

	// The new read route is device-authenticated like every non-pairing /v0 route.
	if status, _ := e.do("GET", base, "", nil); status != http.StatusUnauthorized {
		t.Fatalf("mission messages without token status=%d, want 401", status)
	}
	if status, _ := e.do("GET", base, "not-a-real-token", nil); status != http.StatusUnauthorized {
		t.Fatalf("mission messages with wrong token status=%d, want 401", status)
	}

	// Empty mission history: defaults to limit 100 and an explicit empty array.
	status, body := e.do("GET", base, e.macToken, nil)
	if status != http.StatusOK {
		t.Fatalf("empty history status=%d body=%s", status, body)
	}
	var empty protocol.MessageList
	if err := json.Unmarshal(body, &empty); err != nil {
		t.Fatal(err)
	}
	if empty.V != protocol.Version || empty.MissionID != e.mission.ID || empty.StreamID == "" ||
		empty.Limit != 100 || empty.HasMore || len(empty.Messages) != 0 {
		t.Fatalf("empty message list = %+v", empty)
	}
	if !strings.Contains(string(body), `"messages":[]`) {
		t.Fatalf("empty history must encode messages as an array, got %s", body)
	}

	// limit bounds: 1..500, and non-numeric input is a protocol error.
	for _, q := range []string{"limit=0", "limit=501", "limit=-1", "limit=abc"} {
		status, body := e.do("GET", base+"?"+q, e.macToken, nil)
		if status != http.StatusBadRequest {
			t.Fatalf("%s status=%d body=%s, want 400", q, status, body)
		}
		var er protocol.CommandResponse
		if err := json.Unmarshal(body, &er); err != nil || er.Error == nil || er.Error.Code != protocol.CodeInvalidArgument {
			t.Fatalf("%s error envelope = %s", q, body)
		}
	}

	// Seed 105 human messages with deterministic timestamps; the read path must
	// return the newest window in chronological order, and has_more must tell
	// the client the window clipped. Writing through the DAO in one transaction
	// keeps this read-only test fast and its ordering pinned.
	seedBase := time.Now().Add(-2 * time.Hour).UnixMilli()
	if err := e.st.Write(ctx, func(q *store.Queries) error {
		for i := 0; i < 105; i++ {
			body, _ := json.Marshal(map[string]string{"text": fmt.Sprintf("history %03d", i)})
			if err := q.InsertMessage(ctx, store.Message{
				ID: fmt.Sprintf("msg_wave3a_seed_%03d", i), MissionID: e.mission.ID,
				AuthorID: "seed-author", Kind: "chat.human", BodyJSON: string(body),
				CreatedAt: seedBase + int64(i)*1000,
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("seed messages: %v", err)
	}
	textOf := func(m protocol.MessageView) string {
		var b struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(m.Body, &b); err != nil {
			t.Fatalf("decode message body %s: %v", m.Body, err)
		}
		return b.Text
	}

	status, body = e.do("GET", base, e.macToken, nil)
	if status != http.StatusOK {
		t.Fatalf("default history status=%d body=%s", status, body)
	}
	var page protocol.MessageList
	if err := json.Unmarshal(body, &page); err != nil {
		t.Fatal(err)
	}
	if page.Limit != 100 || len(page.Messages) != 100 || !page.HasMore {
		t.Fatalf("default page envelope = limit %d messages %d has_more %v", page.Limit, len(page.Messages), page.HasMore)
	}
	if textOf(page.Messages[0]) != "history 005" || textOf(page.Messages[99]) != "history 104" {
		t.Fatalf("default page boundaries = %q .. %q", textOf(page.Messages[0]), textOf(page.Messages[99]))
	}
	for i := 1; i < len(page.Messages); i++ {
		if page.Messages[i-1].CreatedAt > page.Messages[i].CreatedAt ||
			(page.Messages[i-1].CreatedAt == page.Messages[i].CreatedAt && page.Messages[i-1].ID > page.Messages[i].ID) {
			t.Fatalf("messages are not chronologically ordered at %d", i)
		}
	}

	status, body = e.do("GET", base+"?limit=3", e.macToken, nil)
	if status != http.StatusOK {
		t.Fatalf("limit=3 status=%d body=%s", status, body)
	}
	var tail protocol.MessageList
	if err := json.Unmarshal(body, &tail); err != nil {
		t.Fatal(err)
	}
	if tail.Limit != 3 || len(tail.Messages) != 3 || !tail.HasMore ||
		textOf(tail.Messages[0]) != "history 102" || textOf(tail.Messages[2]) != "history 104" {
		t.Fatalf("limit=3 page = %+v", tail)
	}

	status, body = e.do("GET", base+"?limit=500", e.macToken, nil)
	if status != http.StatusOK {
		t.Fatalf("limit=500 status=%d body=%s", status, body)
	}
	var full protocol.MessageList
	if err := json.Unmarshal(body, &full); err != nil {
		t.Fatal(err)
	}
	if full.Limit != 500 || len(full.Messages) != 105 || full.HasMore {
		t.Fatalf("limit=500 envelope = limit %d messages %d has_more %v", full.Limit, len(full.Messages), full.HasMore)
	}
	if full.StreamID != empty.StreamID {
		t.Fatalf("stream id changed across reads: %q -> %q", empty.StreamID, full.StreamID)
	}

	// The read path never emits a host staging path from an artifact report body.
	artifactID, _ := e.reportArtifact("mission-messages-redaction.md", []byte("bounded preview text\n"), "text/markdown")
	status, body = e.do("GET", base+"?limit=1", e.macToken, nil)
	if status != http.StatusOK {
		t.Fatalf("artifact message status=%d body=%s", status, body)
	}
	if strings.Contains(string(body), "staged_path") || strings.Contains(string(body), e.st.Path()) {
		t.Fatalf("message history leaked a host staging path: %s", body)
	}
	var newest protocol.MessageList
	if err := json.Unmarshal(body, &newest); err != nil {
		t.Fatal(err)
	}
	if len(newest.Messages) != 1 || newest.Messages[0].Kind != "report.artifact" ||
		newest.Messages[0].EntityRef != artifactID {
		t.Fatalf("newest artifact message = %+v", newest.Messages)
	}

	// Reading is read-only: it does not append events or change high water.
	before := e.snapshot(e.macToken).HighWater
	if status, _ := e.do("GET", base+"?limit=10", e.macToken, nil); status != http.StatusOK {
		t.Fatalf("read-only check status=%d", status)
	}
	if after := e.snapshot(e.macToken).HighWater; after != before {
		t.Fatalf("message reads changed high water: %d -> %d", before, after)
	}

	// Unknown mission is 404 with a structured protocol error.
	missing := "/v0/missions/mis_does_not_exist/messages"
	status, body = e.do("GET", missing, e.macToken, nil)
	if status != http.StatusNotFound {
		t.Fatalf("missing mission status=%d body=%s, want 404", status, body)
	}
	var nf protocol.CommandResponse
	if err := json.Unmarshal(body, &nf); err != nil || nf.Error == nil || nf.Error.Code != protocol.CodeNotFound {
		t.Fatalf("missing mission error envelope = %s", body)
	}
	if status, _ := e.do("POST", base, e.macToken, `{}`); status != http.StatusMethodNotAllowed {
		t.Fatalf("POST message history status=%d, want 405 (read-only route)", status)
	}
}

func TestMissionMessagesGateCardProjectsCurrentGateState(t *testing.T) {
	for _, action := range []string{"approve", "stop"} {
		t.Run(action, func(t *testing.T) {
			e := newAPIEnv(t)
			ctx := context.Background()
			rawAsk, err := json.Marshal(map[string]any{
				"v": protocol.Version, "msg_id": "api_gate_state_ask_" + action,
				"mission_id": e.attach.MissionID, "run_id": e.attach.RunID,
				"session_id": e.attach.SessionID, "generation": e.attach.Generation,
				"turn_id": e.attach.TurnID, "caused_by": e.attach.ObserveOpID,
				"body": map[string]any{
					"kind": "question", "question": "Ship this change?",
					"options": []string{"yes", "no"}, "wait_ms": 0,
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			receipt := e.hub.Call(ctx, e.attach.Token, protocol.ToolAskHuman, rawAsk)
			if receipt.Status != protocol.StatusPending || receipt.Error != nil {
				t.Fatalf("ask_human receipt = %+v", receipt)
			}
			var created core.GateView
			if err := json.Unmarshal(receipt.Result, &created); err != nil {
				t.Fatalf("decode created gate: %v result=%s", err, receipt.Result)
			}
			if created.GateID == "" || created.State != "pending_human" || created.Rev != 1 {
				t.Fatalf("created gate = %+v", created)
			}

			base := "/v0/missions/" + e.mission.ID + "/messages"
			status, body := e.do("GET", base, e.macToken, nil)
			if status != http.StatusOK {
				t.Fatalf("initial messages status=%d body=%s", status, body)
			}
			var initial protocol.MessageList
			if err := json.Unmarshal(body, &initial); err != nil {
				t.Fatal(err)
			}
			gateMsgID := ""
			for _, m := range initial.Messages {
				if m.Kind != "gate.card" || m.EntityRef != created.GateID {
					continue
				}
				gateMsgID = m.ID
				var gv core.GateView
				if err := json.Unmarshal(m.Body, &gv); err != nil {
					t.Fatalf("decode initial gate.card body: %v", err)
				}
				if gv.State != "pending_human" || gv.Rev != 1 {
					t.Fatalf("initial gate.card = %+v, want pending_human rev 1", gv)
				}
			}
			if gateMsgID == "" {
				t.Fatalf("initial message window has no gate.card for %s: %+v", created.GateID, initial.Messages)
			}

			finalState := ""
			wantRev := int64(0)
			switch action {
			case "approve":
				status, body = e.do("POST", "/v0/commands", e.macToken, map[string]any{
					"v": protocol.Version, "msg_id": "api_gate_state_decide_" + action,
					"action": "decide", "expected_rev": created.Rev,
					"mission_id": e.mission.ID, "gate_id": created.GateID,
					"subject": created.Subject, "decision": "approve",
					"reply_text": "ship it", "selected_option": "yes",
				})
				if status != http.StatusOK {
					t.Fatalf("decide status=%d body=%s", status, body)
				}
				var response protocol.CommandResponse
				if err := json.Unmarshal(body, &response); err != nil {
					t.Fatal(err)
				}
				if response.Status != protocol.StatusOK || response.Error != nil {
					t.Fatalf("decide response = %s", body)
				}
				var decided core.GateView
				if err := json.Unmarshal(response.Result, &decided); err != nil {
					t.Fatalf("decode decide result: %v result=%s", err, response.Result)
				}
				if decided.State != "approved" || decided.Rev <= 1 {
					t.Fatalf("decided gate = %+v, want approved rev > 1", decided)
				}
				finalState = decided.State
				wantRev = decided.Rev
			case "stop":
				status, body = e.do("POST", "/v0/stop", e.macToken, map[string]any{
					"reason": "gate card projection regression",
				})
				if status != http.StatusOK {
					t.Fatalf("stop status=%d body=%s", status, body)
				}
				finalState = "invalidated"
				wantRev = created.Rev + 1
			}

			// A cold-start client has no local gate projection: it reads the
			// snapshot and then the message window over HTTP.
			snap := e.snapshot(e.macToken)
			status, body = e.do("GET", base+"?limit=100", e.macToken, nil)
			if status != http.StatusOK {
				t.Fatalf("cold-start messages status=%d body=%s", status, body)
			}
			var list protocol.MessageList
			if err := json.Unmarshal(body, &list); err != nil {
				t.Fatal(err)
			}
			if list.StreamID != snap.StreamID || list.HighWater != snap.HighWater {
				t.Fatalf("cold-start snapshot/messages disagree: snapshot=%+v messages=%+v", snap, list)
			}
			found := false
			for _, m := range list.Messages {
				if m.Kind != "gate.card" || m.EntityRef != created.GateID {
					continue
				}
				found = true
				var gv core.GateView
				if err := json.Unmarshal(m.Body, &gv); err != nil {
					t.Fatalf("decode cold-start gate.card body: %v", err)
				}
				if gv.State != finalState || gv.Rev != wantRev || gv.Blocked {
					t.Fatalf("cold-start gate.card = %+v, want state=%s rev=%d blocked=false", gv, finalState, wantRev)
				}
				if action == "approve" &&
					(gv.Decision != "approve" || gv.ReplyText != "ship it" || gv.SelectedOption != "yes") {
					t.Fatalf("cold-start approved gate.card lost its decision: %+v", gv)
				}
			}
			if !found {
				t.Fatalf("cold-start message window has no gate.card for %s: %+v", created.GateID, list.Messages)
			}

			// The projection is read-only: the stored message body stays the
			// immutable creation-time history.
			var stored store.Message
			if err := e.st.Read(ctx, func(q *store.Queries) error {
				var getErr error
				stored, getErr = q.GetMessage(ctx, gateMsgID)
				return getErr
			}); err != nil {
				t.Fatalf("read stored gate.card: %v", err)
			}
			var storedBody core.GateView
			if err := json.Unmarshal([]byte(stored.BodyJSON), &storedBody); err != nil {
				t.Fatalf("decode stored gate.card: %v", err)
			}
			if storedBody.State != "pending_human" || storedBody.Rev != 1 {
				t.Fatalf("stored gate.card was rewritten: %+v", storedBody)
			}
		})
	}
}

func TestRoleCommandsSnapshotAndWebSocketSync(t *testing.T) {
	e := newAPIEnv(t)
	ctx := context.Background()
	initial := e.snapshot(e.macToken)

	direct, err := e.hub.Snapshot(ctx)
	if err != nil {
		t.Fatalf("direct snapshot: %v", err)
	}
	if direct.Roles == nil {
		t.Fatal("Hub.Snapshot must initialize Roles as a non-nil slice")
	}

	ws := e.dialWS(e.macToken, initial.HighWater)
	if hello := readWSFrameOK(t, ws, 2*time.Second); hello.Type != "hello" {
		t.Fatalf("hello frame = %+v", hello)
	}

	// A chat message exists before the role is deleted and must survive.
	postStatus, postBody := e.do("POST", "/v0/commands", e.macToken, map[string]any{
		"v": protocol.Version, "msg_id": "api_role_keep_message", "action": "post",
		"expected_rev": initial.Missions[0].Rev, "mission_id": e.mission.ID,
		"text": "keep this message after role deletion",
	})
	if postStatus != http.StatusOK {
		t.Fatalf("post message status=%d body=%s", postStatus, postBody)
	}
	beforeMessagesStatus, beforeMessagesBody := e.do(
		"GET", "/v0/missions/"+e.mission.ID+"/messages?limit=100", e.macToken, nil)
	if beforeMessagesStatus != http.StatusOK {
		t.Fatalf("message history status=%d body=%s", beforeMessagesStatus, beforeMessagesBody)
	}
	var beforeMessages protocol.MessageList
	if err := json.Unmarshal(beforeMessagesBody, &beforeMessages); err != nil {
		t.Fatalf("decode message history: %v", err)
	}

	create := map[string]any{
		"v": protocol.Version, "msg_id": "api_role_create", "action": protocol.CommandUpsertRole,
		"expected_rev": 0, "slot": "alpha", "display_name": " 审计员 ",
		"description": "检查质量", "color_token": "pink", "provider_kind": "provider-a",
		"sort_order": 3, "enabled": true,
	}
	status, body := e.do("POST", "/v0/commands", e.macToken, create)
	if status != http.StatusOK {
		t.Fatalf("upsert_role create status=%d body=%s", status, body)
	}
	var createResp protocol.CommandResponse
	if err := json.Unmarshal(body, &createResp); err != nil || createResp.Status != protocol.StatusOK {
		t.Fatalf("upsert_role create response = %s err=%v", body, err)
	}
	var created protocol.RoleProfile
	if err := json.Unmarshal(createResp.Result, &created); err != nil {
		t.Fatalf("decode created role: %v result=%s", err, createResp.Result)
	}
	if created.Slot != "alpha" || created.DisplayName != "审计员" || created.ColorToken != "pink" ||
		created.ProviderKind != "provider-a" || created.SortOrder != 3 || !created.Enabled ||
		created.Rev != 1 || created.CreatedAt == "" {
		t.Fatalf("created role = %+v", created)
	}

	createdEvents := readUntilSeq(t, ws, createResp.EventSeq, 3*time.Second)
	createdEvent, ok := findEvent(createdEvents, createResp.EventSeq)
	if !ok || createdEvent.Kind != "role.upserted" || createdEvent.EntityRef != "alpha" ||
		createdEvent.EntityRev != 1 {
		t.Fatalf("role upsert event = %+v (ok=%v)", createdEvent, ok)
	}
	var createdProjection protocol.RoleProfile
	if err := json.Unmarshal(createdEvent.Projection, &createdProjection); err != nil {
		t.Fatalf("decode role event projection: %v", err)
	}
	if createdProjection != created {
		t.Fatalf("role event projection = %+v, want %+v", createdProjection, created)
	}

	snap := e.snapshot(e.macToken)
	if len(snap.Roles) != 1 || snap.Roles[0] != created {
		t.Fatalf("snapshot roles after create = %+v", snap.Roles)
	}
	if snap.Roles == nil {
		t.Fatal("snapshot roles after create is nil")
	}

	// The same msg_id returns the stored receipt and writes no duplicate.
	status, body = e.do("POST", "/v0/commands", e.macToken, create)
	if status != http.StatusOK {
		t.Fatalf("upsert_role replay status=%d body=%s", status, body)
	}
	var replay protocol.CommandResponse
	if err := json.Unmarshal(body, &replay); err != nil || !replay.Replay ||
		string(replay.Result) != string(createResp.Result) {
		t.Fatalf("upsert_role replay = %s err=%v", body, err)
	}

	stale := map[string]any{
		"v": protocol.Version, "msg_id": "api_role_stale", "action": protocol.CommandUpsertRole,
		"expected_rev": 0, "slot": "alpha", "display_name": "另一个名字",
		"color_token": "green", "sort_order": 4, "enabled": true,
	}
	status, body = e.do("POST", "/v0/commands", e.macToken, stale)
	if status != http.StatusConflict {
		t.Fatalf("stale upsert_role status=%d body=%s, want 409", status, body)
	}
	var staleResp protocol.CommandResponse
	if err := json.Unmarshal(body, &staleResp); err != nil || staleResp.Error == nil ||
		staleResp.Error.Code != protocol.CodeStaleRev {
		t.Fatalf("stale upsert_role response = %s err=%v", body, err)
	}

	update := map[string]any{
		"v": protocol.Version, "msg_id": "api_role_update", "action": protocol.CommandUpsertRole,
		"expected_rev": created.Rev, "slot": "alpha", "display_name": "质量审计",
		"description": "", "color_token": "green", "provider_kind": "",
		"sort_order": 7, "enabled": false,
	}
	status, body = e.do("POST", "/v0/commands", e.macToken, update)
	if status != http.StatusOK {
		t.Fatalf("upsert_role update status=%d body=%s", status, body)
	}
	var updateResp protocol.CommandResponse
	if err := json.Unmarshal(body, &updateResp); err != nil || updateResp.Status != protocol.StatusOK {
		t.Fatalf("upsert_role update response = %s err=%v", body, err)
	}
	var updated protocol.RoleProfile
	if err := json.Unmarshal(updateResp.Result, &updated); err != nil {
		t.Fatalf("decode updated role: %v", err)
	}
	if updated.Rev != 2 || updated.DisplayName != "质量审计" || updated.ColorToken != "green" ||
		updated.ProviderKind != "" || updated.SortOrder != 7 || updated.Enabled {
		t.Fatalf("updated role = %+v", updated)
	}
	updatedEvents := readUntilSeq(t, ws, updateResp.EventSeq, 3*time.Second)
	updatedEvent, ok := findEvent(updatedEvents, updateResp.EventSeq)
	if !ok || updatedEvent.Kind != "role.upserted" || updatedEvent.EntityRev != 2 {
		t.Fatalf("role update event = %+v (ok=%v)", updatedEvent, ok)
	}
	snap = e.snapshot(e.macToken)
	if len(snap.Roles) != 1 || snap.Roles[0] != updated {
		t.Fatalf("snapshot roles after update = %+v", snap.Roles)
	}

	staleDelete := map[string]any{
		"v": protocol.Version, "msg_id": "api_role_delete_stale", "action": protocol.CommandDeleteRole,
		"expected_rev": 1, "slot": "alpha",
	}
	status, body = e.do("POST", "/v0/commands", e.macToken, staleDelete)
	if status != http.StatusConflict {
		t.Fatalf("stale delete_role status=%d body=%s, want 409", status, body)
	}

	remove := map[string]any{
		"v": protocol.Version, "msg_id": "api_role_delete", "action": protocol.CommandDeleteRole,
		"expected_rev": updated.Rev, "slot": "alpha",
	}
	status, body = e.do("POST", "/v0/commands", e.macToken, remove)
	if status != http.StatusOK {
		t.Fatalf("delete_role status=%d body=%s", status, body)
	}
	var removeResp protocol.CommandResponse
	if err := json.Unmarshal(body, &removeResp); err != nil || removeResp.Status != protocol.StatusOK {
		t.Fatalf("delete_role response = %s err=%v", body, err)
	}
	deletedEvents := readUntilSeq(t, ws, removeResp.EventSeq, 3*time.Second)
	deletedEvent, ok := findEvent(deletedEvents, removeResp.EventSeq)
	if !ok || deletedEvent.Kind != "role.deleted" || deletedEvent.EntityRef != "alpha" ||
		deletedEvent.EntityRev != 3 {
		t.Fatalf("role delete event = %+v (ok=%v)", deletedEvent, ok)
	}

	status, body = e.do("POST", "/v0/commands", e.macToken, remove)
	if status != http.StatusOK {
		t.Fatalf("delete_role replay status=%d body=%s", status, body)
	}
	var removeReplay protocol.CommandResponse
	if err := json.Unmarshal(body, &removeReplay); err != nil || !removeReplay.Replay ||
		string(removeReplay.Result) != string(removeResp.Result) {
		t.Fatalf("delete_role replay = %s err=%v", body, err)
	}

	snap = e.snapshot(e.macToken)
	if len(snap.Roles) != 0 {
		t.Fatalf("snapshot roles after delete = %#v", snap.Roles)
	}
	if len(snap.Sessions) != len(initial.Sessions) || len(snap.Missions) != len(initial.Missions) {
		t.Fatalf("role deletion changed sessions/missions: before=%d/%d after=%d/%d",
			len(initial.Sessions), len(initial.Missions), len(snap.Sessions), len(snap.Missions))
	}

	afterMessagesStatus, afterMessagesBody := e.do(
		"GET", "/v0/missions/"+e.mission.ID+"/messages?limit=100", e.macToken, nil)
	if afterMessagesStatus != http.StatusOK {
		t.Fatalf("message history after delete status=%d body=%s", afterMessagesStatus, afterMessagesBody)
	}
	var afterMessages protocol.MessageList
	if err := json.Unmarshal(afterMessagesBody, &afterMessages); err != nil {
		t.Fatalf("decode message history after delete: %v", err)
	}
	if len(afterMessages.Messages) != len(beforeMessages.Messages) {
		t.Fatalf("role deletion changed message count: %d -> %d",
			len(beforeMessages.Messages), len(afterMessages.Messages))
	}
	foundKept := false
	for _, message := range afterMessages.Messages {
		if message.Kind == "chat.human" && strings.Contains(string(message.Body), "keep this message") {
			foundKept = true
		}
	}
	if !foundKept {
		t.Fatal("chat message disappeared after role deletion")
	}
}

func TestMissionArchiveAndDeleteCommandsSyncWebSocket(t *testing.T) {
	e := newAPIEnv(t)
	ctx := context.Background()

	artifactID, _ := e.reportArtifact("api-lifecycle.md", []byte("api archive preview\n"), "text/markdown")
	rawAsk, err := json.Marshal(map[string]any{
		"v": protocol.Version, "msg_id": "api_lifecycle_ask",
		"mission_id": e.attach.MissionID, "run_id": e.attach.RunID,
		"session_id": e.attach.SessionID, "generation": e.attach.Generation,
		"turn_id": e.attach.TurnID, "caused_by": e.attach.ObserveOpID,
		"body": map[string]any{
			"kind": "question", "question": "Archive this mission?",
			"options": []string{"yes", "no"}, "wait_ms": 0,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ask := e.hub.Call(ctx, e.attach.Token, protocol.ToolAskHuman, rawAsk)
	if ask.Status != protocol.StatusPending || ask.Error != nil {
		t.Fatalf("ask_human before archive = %+v", ask)
	}
	var gate core.GateView
	if err := json.Unmarshal(ask.Result, &gate); err != nil || gate.GateID == "" {
		t.Fatalf("decode pending gate: %v result=%s", err, ask.Result)
	}

	initial := e.snapshot(e.macToken)
	var missionRev int64
	for _, mission := range initial.Missions {
		if mission.ID == e.mission.ID {
			missionRev = mission.Rev
		}
	}
	if missionRev == 0 {
		t.Fatalf("initial snapshot missions = %+v", initial.Missions)
	}
	ws := e.dialWS(e.macToken, initial.HighWater)
	if hello := readWSFrameOK(t, ws, 2*time.Second); hello.Type != "hello" {
		t.Fatalf("hello frame = %+v", hello)
	}

	archivePayload := map[string]any{
		"v": protocol.Version, "msg_id": "api_lifecycle_archive",
		"action": protocol.CommandArchiveMission, "mission_id": e.mission.ID,
		"expected_rev": missionRev,
	}
	status, body := e.do("POST", "/v0/commands", e.macToken, archivePayload)
	if status != http.StatusOK {
		t.Fatalf("archive_mission status=%d body=%s", status, body)
	}
	var archiveResp protocol.CommandResponse
	if err := json.Unmarshal(body, &archiveResp); err != nil || archiveResp.Status != protocol.StatusOK ||
		archiveResp.EventSeq == 0 || archiveResp.Replay {
		t.Fatalf("archive_mission response = %s err=%v", body, err)
	}
	var archived core.MissionView
	if err := json.Unmarshal(archiveResp.Result, &archived); err != nil {
		t.Fatalf("decode archive result: %v result=%s", err, archiveResp.Result)
	}
	if archived.ID != e.mission.ID || archived.State != "archived" || archived.Rev != missionRev+1 {
		t.Fatalf("archived mission = %+v", archived)
	}
	archiveEvents := readUntilSeq(t, ws, archiveResp.EventSeq, 3*time.Second)
	archivedEvent, ok := findEvent(archiveEvents, archiveResp.EventSeq)
	if !ok || archivedEvent.Kind != "mission.archived" || archivedEvent.EntityRef != e.mission.ID ||
		archivedEvent.EntityRev != archived.Rev || archivedEvent.MissionID != e.mission.ID {
		t.Fatalf("mission.archived event = %+v (ok=%v)", archivedEvent, ok)
	}
	var archivedProjection protocol.MissionSnapshot
	if err := json.Unmarshal(archivedEvent.Projection, &archivedProjection); err != nil {
		t.Fatalf("decode mission.archived projection: %v", err)
	}
	if archivedProjection.ID != e.mission.ID || archivedProjection.State != "archived" ||
		archivedProjection.Rev != archived.Rev {
		t.Fatalf("mission.archived projection = %+v", archivedProjection)
	}
	gateChanged := false
	for _, ev := range archiveEvents {
		if ev.Kind == "gate.changed" && ev.EntityRef == gate.GateID && ev.EntityRev == gate.Rev+1 {
			gateChanged = true
		}
	}
	if !gateChanged {
		t.Fatalf("archive stream did not include the invalidated gate.changed event: %+v", archiveEvents)
	}

	afterArchive := e.snapshot(e.macToken)
	for _, mission := range afterArchive.Missions {
		if mission.ID == e.mission.ID && (mission.State != "archived" || mission.Rev != archived.Rev) {
			t.Fatalf("snapshot archived mission = %+v", mission)
		}
	}
	for _, session := range afterArchive.Sessions {
		if session.MissionID == e.mission.ID {
			t.Fatalf("snapshot still lists an active session after archive: %+v", session)
		}
	}
	for _, candidate := range afterArchive.Gates {
		if candidate.GateID == gate.GateID {
			t.Fatalf("snapshot still lists open gate after archive: %+v", candidate)
		}
	}

	// Archived history and artifact previews remain readable over HTTP.
	status, body = e.do("GET", "/v0/missions/"+e.mission.ID+"/messages?limit=100", e.macToken, nil)
	if status != http.StatusOK {
		t.Fatalf("archived history status=%d body=%s", status, body)
	}
	var history protocol.MessageList
	if err := json.Unmarshal(body, &history); err != nil || len(history.Messages) == 0 {
		t.Fatalf("archived history = %s err=%v", body, err)
	}
	status, body = e.do("GET", "/v0/artifacts/"+artifactID, e.macToken, nil)
	if status != http.StatusOK {
		t.Fatalf("archived artifact preview status=%d body=%s", status, body)
	}
	var preview protocol.ArtifactPreview
	if err := json.Unmarshal(body, &preview); err != nil || preview.Preview == "" {
		t.Fatalf("archived artifact preview = %s err=%v", body, err)
	}

	// Writes to the archived mission are denied with the stable protocol code.
	deniedPost := map[string]any{
		"v": protocol.Version, "msg_id": "api_lifecycle_post_denied", "action": protocol.CommandPost,
		"mission_id": e.mission.ID, "expected_rev": archived.Rev, "text": "must be denied",
	}
	status, body = e.do("POST", "/v0/commands", e.macToken, deniedPost)
	if status != http.StatusBadRequest {
		t.Fatalf("post to archived mission status=%d body=%s, want 400", status, body)
	}
	var deniedResp protocol.CommandResponse
	if err := json.Unmarshal(body, &deniedResp); err != nil || deniedResp.Error == nil ||
		deniedResp.Error.Code != protocol.CodeDenied {
		t.Fatalf("post to archived mission response = %s err=%v", body, err)
	}

	deletePayload := map[string]any{
		"v": protocol.Version, "msg_id": "api_lifecycle_delete",
		"action": protocol.CommandDeleteMission, "mission_id": e.mission.ID,
		"expected_rev": archived.Rev,
	}
	status, body = e.do("POST", "/v0/commands", e.macToken, deletePayload)
	if status != http.StatusOK {
		t.Fatalf("delete_mission status=%d body=%s", status, body)
	}
	var deleteResp protocol.CommandResponse
	if err := json.Unmarshal(body, &deleteResp); err != nil || deleteResp.Status != protocol.StatusOK ||
		deleteResp.EventSeq == 0 || deleteResp.Replay {
		t.Fatalf("delete_mission response = %s err=%v", body, err)
	}
	var deleted core.MissionDeletedView
	if err := json.Unmarshal(deleteResp.Result, &deleted); err != nil {
		t.Fatalf("decode delete result: %v result=%s", err, deleteResp.Result)
	}
	if !deleted.Deleted || deleted.MissionID != e.mission.ID || deleted.Rev != archived.Rev+1 {
		t.Fatalf("delete result = %+v", deleted)
	}
	deleteEvents := readUntilSeq(t, ws, deleteResp.EventSeq, 3*time.Second)
	deletedEvent, ok := findEvent(deleteEvents, deleteResp.EventSeq)
	if !ok || deletedEvent.Kind != "mission.deleted" || deletedEvent.EntityRef != e.mission.ID ||
		deletedEvent.EntityRev != deleted.Rev || deletedEvent.MissionID != e.mission.ID {
		t.Fatalf("mission.deleted event = %+v (ok=%v)", deletedEvent, ok)
	}
	var deletedProjection struct {
		MissionID string `json:"mission_id"`
		Rev       int64  `json:"rev"`
		Deleted   bool   `json:"deleted"`
	}
	if err := json.Unmarshal(deletedEvent.Projection, &deletedProjection); err != nil {
		t.Fatalf("decode mission.deleted projection: %v", err)
	}
	if deletedProjection.MissionID != e.mission.ID || deletedProjection.Rev != deleted.Rev ||
		!deletedProjection.Deleted {
		t.Fatalf("mission.deleted projection = %+v", deletedProjection)
	}

	afterDelete := e.snapshot(e.macToken)
	for _, mission := range afterDelete.Missions {
		if mission.ID == e.mission.ID {
			t.Fatalf("snapshot still contains deleted mission: %+v", mission)
		}
	}
	for _, session := range afterDelete.Sessions {
		if session.MissionID == e.mission.ID {
			t.Fatalf("snapshot still contains session of deleted mission: %+v", session)
		}
	}
	for _, candidate := range afterDelete.Gates {
		if candidate.MissionID == e.mission.ID {
			t.Fatalf("snapshot still contains gate of deleted mission: %+v", candidate)
		}
	}
	if status, _ := e.do("GET", "/v0/missions/"+e.mission.ID+"/messages", e.macToken, nil); status != http.StatusNotFound {
		t.Fatalf("deleted mission history status=%d, want 404", status)
	}
	if status, _ := e.do("GET", "/v0/artifacts/"+artifactID, e.macToken, nil); status != http.StatusNotFound {
		t.Fatalf("deleted artifact preview status=%d, want 404", status)
	}

	// Retained msg_id receipts make the delete safely replayable even though
	// the mission row is gone.
	status, body = e.do("POST", "/v0/commands", e.macToken, deletePayload)
	if status != http.StatusOK {
		t.Fatalf("delete_mission replay status=%d body=%s", status, body)
	}
	var deleteReplay protocol.CommandResponse
	if err := json.Unmarshal(body, &deleteReplay); err != nil || !deleteReplay.Replay ||
		string(deleteReplay.Result) != string(deleteResp.Result) {
		t.Fatalf("delete_mission replay = %s err=%v", body, err)
	}
}

func TestDeviceAPNSTokenUpdateIsSelfOnlyValidatedAndClearable(t *testing.T) {
	e := newAPIEnv(t)
	ctx := context.Background()
	path := "/v0/devices/apns"

	if status, _ := e.do("POST", path, "", map[string]any{"apns_token": "aabb"}); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated APNs update status=%d, want 401", status)
	}
	if status, _ := e.do("GET", path, e.macToken, nil); status != http.StatusMethodNotAllowed {
		t.Fatalf("GET APNs update status=%d, want 405", status)
	}

	valid := strings.Repeat("ab", 32)
	status, body := e.do("POST", path, e.macToken, map[string]any{"apns_token": valid})
	if status != http.StatusOK {
		t.Fatalf("APNs update status=%d body=%s", status, body)
	}
	var updated protocol.DeviceView
	if err := json.Unmarshal(body, &updated); err != nil {
		t.Fatalf("decode APNs update response: %v body=%s", err, body)
	}
	if updated.ID != e.macDevice.ID || updated.APNSToken != valid || !updated.Active {
		t.Fatalf("APNs update response = %+v", updated)
	}
	devices, err := e.hub.ListDevices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tokens := map[string]string{}
	for _, d := range devices {
		tokens[d.ID] = d.APNSToken
	}
	if tokens[e.macDevice.ID] != valid {
		t.Fatalf("stored mac APNs token = %q", tokens[e.macDevice.ID])
	}
	if tokens[e.iphoneDevice.ID] != "" {
		t.Fatalf("APNs update changed another device: %q", tokens[e.iphoneDevice.ID])
	}

	// The request has no device id field: naming another device is rejected by
	// strict decoding and never reaches the store.
	status, body = e.do("POST", path, e.macToken, map[string]any{
		"apns_token": "should-not-apply", "device_id": e.iphoneDevice.ID,
	})
	if status != http.StatusBadRequest {
		t.Fatalf("cross-device APNs update status=%d body=%s, want 400", status, body)
	}
	var envelope protocol.CommandResponse
	if err := json.Unmarshal(body, &envelope); err != nil || envelope.Error == nil || envelope.Error.Code != protocol.CodeInvalidArgument {
		t.Fatalf("cross-device error envelope = %s", body)
	}
	devices, _ = e.hub.ListDevices(ctx)
	for _, d := range devices {
		if d.ID == e.iphoneDevice.ID && d.APNSToken != "" {
			t.Fatal("cross-device APNs update modified the other device")
		}
		if d.ID == e.macDevice.ID && d.APNSToken != valid {
			t.Fatalf("rejected update changed the caller token: %q", d.APNSToken)
		}
	}

	invalidBodies := []string{
		`{"apns_token":"bad\nnewline"}`,
		`{"apns_token":` + `"` + strings.Repeat("a", 4097) + `"}`,
		`{"apns_token":5}`,
		`{"apns_token":"ok","unknown":true}`,
		`{"apns_token":"ok"} trailing`,
		`not-json`,
	}
	for _, raw := range invalidBodies {
		status, body := e.do("POST", path, e.macToken, raw)
		if status != http.StatusBadRequest {
			t.Errorf("invalid APNs body %q status=%d body=%s, want 400", raw, status, body)
		}
	}
	devices, _ = e.hub.ListDevices(ctx)
	for _, d := range devices {
		if d.ID == e.macDevice.ID && d.APNSToken != valid {
			t.Fatalf("an invalid update mutated the mac token: %q", d.APNSToken)
		}
	}

	// Empty string clears only the authenticated device's token.
	status, body = e.do("POST", path, e.macToken, map[string]any{"apns_token": ""})
	if status != http.StatusOK {
		t.Fatalf("clear APNs token status=%d body=%s", status, body)
	}
	var cleared protocol.DeviceView
	if err := json.Unmarshal(body, &cleared); err != nil || cleared.ID != e.macDevice.ID || cleared.APNSToken != "" {
		t.Fatalf("cleared device = %s err=%v", body, err)
	}
	devices, _ = e.hub.ListDevices(ctx)
	for _, d := range devices {
		if d.ID == e.macDevice.ID && d.APNSToken != "" {
			t.Fatal("clear did not empty the authenticated device's APNs token")
		}
	}

	// The other paired device can update its own token independently.
	iphoneToken := strings.Repeat("cd", 32)
	status, _ = e.do("POST", path, e.iphoneToken, map[string]any{"apns_token": iphoneToken})
	if status != http.StatusOK {
		t.Fatalf("iphone APNs update status=%d", status)
	}
	devices, _ = e.hub.ListDevices(ctx)
	for _, d := range devices {
		if d.ID == e.iphoneDevice.ID && d.APNSToken != iphoneToken {
			t.Fatalf("iphone own APNs token = %q", d.APNSToken)
		}
		if d.ID == e.macDevice.ID && d.APNSToken != "" {
			t.Fatalf("iphone update backfilled the mac token: %q", d.APNSToken)
		}
	}
}

func TestPushEventHookReceivesOnlyCommittedNeutralSummaries(t *testing.T) {
	e := newAPIEnv(t)
	ctx := context.Background()
	hooks := make(chan protocol.EventView, 32)
	e.hub.SetPushEventHook(func(ev protocol.EventView) { hooks <- ev })

	waitKind := func(want string) protocol.EventView {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case ev := <-hooks:
				if ev.Kind != want {
					t.Fatalf("hook kind = %q, want %q (event=%+v)", ev.Kind, want, ev)
				}
				return ev
			case <-deadline:
				t.Fatalf("timed out waiting for %s hook", want)
			}
		}
	}
	callReport := func(msgID string, body map[string]any) protocol.Receipt {
		t.Helper()
		raw, err := json.Marshal(map[string]any{
			"v": protocol.Version, "msg_id": msgID,
			"mission_id": e.attach.MissionID, "run_id": e.attach.RunID,
			"session_id": e.attach.SessionID, "generation": e.attach.Generation,
			"turn_id": e.attach.TurnID, "caused_by": e.attach.ObserveOpID,
			"body": body,
		})
		if err != nil {
			t.Fatal(err)
		}
		receipt := e.hub.Call(ctx, e.attach.Token, protocol.ToolReport, raw)
		if receipt.Error != nil || receipt.Status != protocol.StatusOK {
			t.Fatalf("report %s receipt = %+v", msgID, receipt)
		}
		return receipt
	}

	callReport("api_push_ready", map[string]any{
		"kind": "ready", "pack_digest": strings.Repeat("a", 64),
		"scope_ref": "scope:push", "next_ref": "next:push",
	})
	ready := waitKind("report.ready")
	if ready.MissionID != e.mission.ID || ready.Seq == 0 || len(ready.Projection) != 0 {
		t.Fatalf("report.ready neutral event = %+v", ready)
	}

	callReport("api_push_done", map[string]any{
		"kind": "done", "outcome": "green",
	})
	done := waitKind("report.done")
	if done.MissionID != e.mission.ID || done.Seq == 0 || len(done.Projection) != 0 {
		t.Fatalf("report.done neutral event = %+v", done)
	}
	status, body := e.do("GET", "/v0/missions/"+e.mission.ID+"/messages?limit=100", e.macToken, nil)
	if status != http.StatusOK {
		t.Fatalf("report.done message history status=%d body=%s", status, body)
	}
	var history protocol.MessageList
	if err := json.Unmarshal(body, &history); err != nil {
		t.Fatalf("decode report.done message history: %v", err)
	}
	foundDone := false
	for _, message := range history.Messages {
		if message.Kind != "report.done" {
			continue
		}
		var messageBody map[string]json.RawMessage
		if err := json.Unmarshal(message.Body, &messageBody); err != nil {
			t.Fatalf("decode report.done body: %v", err)
		}
		if string(messageBody["artifact_ids"]) != "[]" {
			t.Fatalf("report.done artifact_ids = %s, want []", messageBody["artifact_ids"])
		}
		foundDone = true
	}
	if !foundDone {
		t.Fatal("report.done message missing from history")
	}

	rawAsk, err := json.Marshal(map[string]any{
		"v": protocol.Version, "msg_id": "api_push_ask",
		"mission_id": e.attach.MissionID, "run_id": e.attach.RunID,
		"session_id": e.attach.SessionID, "generation": e.attach.Generation,
		"turn_id": e.attach.TurnID, "caused_by": e.attach.ObserveOpID,
		"body": map[string]any{
			"kind": "question", "question": "PRIVATE QUESTION must not reach the hook",
			"options": []string{"yes", "no"}, "reason": "PRIVATE REASON", "wait_ms": 0,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	receipt := e.hub.Call(ctx, e.attach.Token, protocol.ToolAskHuman, rawAsk)
	if receipt.Error != nil || receipt.Status != protocol.StatusPending {
		t.Fatalf("ask_human receipt = %+v", receipt)
	}
	var gate core.GateView
	if err := json.Unmarshal(receipt.Result, &gate); err != nil {
		t.Fatalf("decode gate: %v", err)
	}
	created := waitKind("gate.created")
	if created.MissionID != e.mission.ID || created.EntityRef != gate.GateID ||
		created.Seq == 0 || len(created.Projection) != 0 {
		t.Fatalf("gate.created neutral event = %+v gate=%s", created, gate.GateID)
	}
	if strings.Contains(string(created.Projection), "PRIVATE") {
		t.Fatalf("hook event leaked gate projection: %s", created.Projection)
	}

	if _, err := e.hub.Stop(ctx, "push hook test"); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	stopped := waitKind("control.stopped")
	if stopped.MissionID != "" || stopped.EntityRef != "control:global" ||
		stopped.Seq == 0 || len(stopped.Projection) != 0 {
		t.Fatalf("control.stopped neutral event = %+v", stopped)
	}

	// No duplicate hook callbacks for these committed events.
	select {
	case extra := <-hooks:
		t.Fatalf("unexpected extra push hook event: %+v", extra)
	case <-time.After(200 * time.Millisecond):
	}
}

type scopedAPIProvider struct{}

func (scopedAPIProvider) Snapshot(context.Context) protocol.SessionTelemetry {
	return protocol.SessionTelemetry{
		Provider: "codex", Status: protocol.TelemetryStatusOK,
		InputTokens: 10, TotalTokens: 10, Source: "api-global",
	}
}

func (scopedAPIProvider) SnapshotForSession(_ context.Context, sessionID string) protocol.SessionTelemetry {
	percent := 42.0
	return protocol.SessionTelemetry{
		Provider: "codex", Status: protocol.TelemetryStatusOK, NativeRef: sessionID,
		InputTokens: 4242, TotalTokens: 4242, ContextUsedTokens: 42, ContextWindow: 100,
		ContextUsedPercent: &percent, Source: "api-scoped",
	}
}

// missionTelemetryAPIProvider has a deliberately loud global snapshot so a
// regression to the global cache is immediately visible in the response.
type missionTelemetryAPIProvider struct {
	snapshots map[string]protocol.SessionTelemetry
}

func (missionTelemetryAPIProvider) Snapshot(context.Context) protocol.SessionTelemetry {
	return protocol.SessionTelemetry{
		Provider: "codex", Status: protocol.TelemetryStatusOK,
		InputTokens: 999999, TotalTokens: 999999, CompactionCount: 9,
		Source: "global-must-not-leak",
	}
}

func (p missionTelemetryAPIProvider) SnapshotForSession(_ context.Context, sessionID string) protocol.SessionTelemetry {
	if snapshot, ok := p.snapshots[sessionID]; ok {
		return snapshot
	}
	return protocol.SessionTelemetry{
		Provider: "codex", Status: protocol.TelemetryStatusUnavailable,
		HealthTier: protocol.HealthTierUnknown, Source: "fixture-codex",
		Note: "no fixture log for this session",
	}
}

func missionTelemetryBySlot(t *testing.T, list protocol.MissionTelemetryList) map[string]protocol.SessionTelemetry {
	t.Helper()
	out := make(map[string]protocol.SessionTelemetry, len(list.Telemetry))
	for _, item := range list.Telemetry {
		if _, exists := out[item.Slot]; exists {
			t.Fatalf("duplicate telemetry slot %q in %+v", item.Slot, list)
		}
		out[item.Slot] = item
	}
	return out
}

func TestMissionTelemetryIsScopedToActiveSessionsAndNeverFallsBack(t *testing.T) {
	ctx := context.Background()
	reviewerNative := "session-1234567890abcdef"
	orchestratorNative := "session-missing-000000"
	mapperNative := "session-mapper-abcdef"
	otherNative := "session-bbbbbbbbbbbbbbbb"
	reviewerPercent := 85.0
	otherPercent := 10.0
	provider := missionTelemetryAPIProvider{snapshots: map[string]protocol.SessionTelemetry{
		reviewerNative: {
			Slot: "provider-side-slot", Provider: "codex", Status: protocol.TelemetryStatusOK,
			NativeRef: "provider-side-ref", InputTokens: 4242, OutputTokens: 100, TotalTokens: 4342,
			ContextUsedTokens: 85, ContextWindow: 100, ContextUsedPercent: &reviewerPercent,
			CompactionCount: 2, LastCompactedAt: "2026-12-26T10:05:00Z", Source: "fixture-codex",
		},
		otherNative: {
			Provider: "codex", Status: protocol.TelemetryStatusOK,
			InputTokens: 777, TotalTokens: 777, ContextUsedTokens: 10, ContextWindow: 100,
			ContextUsedPercent: &otherPercent, CompactionCount: 1, Source: "fixture-codex",
		},
	}}
	agg := telemetry.NewAggregator([]telemetry.Entry{
		{Slot: "executor", ProviderName: "codex", Provider: provider},
	}, telemetry.AggregatorOptions{Timeout: time.Second, TTL: time.Minute, RefreshEvery: time.Hour})
	e := newAPIEnv(t, func(o *Options) { o.Telemetry = agg })
	if err := e.hub.EnsureDefaultRoles(ctx, []protocol.RoleProfile{
		{Slot: "orchestrator", DisplayName: "大脑", ColorToken: "indigo", ProviderKind: "codex", SortOrder: 0, Enabled: true},
		{Slot: "reviewer", DisplayName: "评审", ColorToken: "purple", ProviderKind: "codex", SortOrder: 1, Enabled: true},
		{Slot: "executor", DisplayName: "执行官", ColorToken: "orange", ProviderKind: "codex", SortOrder: 2, Enabled: true},
		{Slot: "mapper", DisplayName: "测绘", ColorToken: "teal", ProviderKind: "unlisted-engine", SortOrder: 3, Enabled: true},
	}); err != nil {
		t.Fatalf("seed roles: %v", err)
	}
	attach := func(missionID, runID, slot, actorID, nativeRef string) core.AttachObserveResult {
		t.Helper()
		result, err := e.hub.AttachObserve(ctx, core.AttachObserveInput{
			MissionID: missionID, RunID: runID, Slot: slot,
			ActorID: actorID, NativeRef: nativeRef,
		})
		if err != nil {
			t.Fatalf("attach %s: %v", slot, err)
		}
		return result
	}
	reviewer := attach(e.mission.ID, e.run.ID, "reviewer", "api-reviewer", reviewerNative)
	orchestrator := attach(e.mission.ID, e.run.ID, "orchestrator", "api-orchestrator", orchestratorNative)
	mapper := attach(e.mission.ID, e.run.ID, "mapper", "api-mapper", mapperNative)

	otherMission, err := e.hub.CreateMission(ctx, core.CreateMissionInput{
		Title: "Other API mission", WorkspaceKey: "repo:api-other", TemplateRef: "core/0.1",
	})
	if err != nil {
		t.Fatalf("create other mission: %v", err)
	}
	otherRun, err := e.hub.CreateRun(ctx, core.CreateRunInput{MissionID: otherMission.ID})
	if err != nil {
		t.Fatalf("create other run: %v", err)
	}
	other := attach(otherMission.ID, otherRun.ID, "executor", "api-other-actor", otherNative)

	emptyMission, err := e.hub.CreateMission(ctx, core.CreateMissionInput{
		Title: "Empty API mission", WorkspaceKey: "repo:api-empty", TemplateRef: "core/0.1",
	})
	if err != nil {
		t.Fatalf("create empty mission: %v", err)
	}

	path := "/v0/missions/" + e.mission.ID + "/telemetry"
	if status, _ := e.do("GET", path, "", nil); status != http.StatusUnauthorized {
		t.Fatalf("mission telemetry without token status=%d, want 401", status)
	}
	if status, _ := e.do("GET", path, "not-a-real-token", nil); status != http.StatusUnauthorized {
		t.Fatalf("mission telemetry with wrong token status=%d, want 401", status)
	}
	status, body := e.do("GET", "/v0/missions/mis_missing/telemetry", e.macToken, nil)
	if status != http.StatusNotFound || !strings.Contains(string(body), "NOT_FOUND") {
		t.Fatalf("missing mission telemetry status=%d body=%s", status, body)
	}
	status, body = e.do("GET", path, e.macToken, nil)
	if status != http.StatusOK {
		t.Fatalf("mission telemetry status=%d body=%s", status, body)
	}
	var list protocol.MissionTelemetryList
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatalf("decode mission telemetry: %v", err)
	}
	if list.V != protocol.Version || list.MissionID != e.mission.ID ||
		list.GeneratedAt == "" || len(list.Telemetry) != 4 {
		t.Fatalf("mission telemetry envelope = %+v", list)
	}
	bySlot := missionTelemetryBySlot(t, list)

	gotReviewer := bySlot["reviewer"]
	if gotReviewer.SessionID != reviewer.SessionID || gotReviewer.Slot != "reviewer" ||
		gotReviewer.NativeRef != "1234567890ab" ||
		gotReviewer.Status != protocol.TelemetryStatusOK ||
		gotReviewer.HealthTier != protocol.HealthTierRecommended ||
		gotReviewer.CompactionCount != 2 ||
		gotReviewer.LastCompactedAt != "2026-12-26T10:05:00Z" ||
		gotReviewer.InputTokens != 4242 || gotReviewer.OutputTokens != 100 ||
		gotReviewer.ContextUsedPercent == nil || *gotReviewer.ContextUsedPercent != 85 {
		t.Fatalf("reviewer telemetry = %+v", gotReviewer)
	}

	gotExecutor := bySlot["executor"]
	if gotExecutor.SessionID != e.attach.SessionID || gotExecutor.NativeRef != "" ||
		gotExecutor.Status != protocol.TelemetryStatusUnavailable ||
		gotExecutor.HealthTier != protocol.HealthTierUnknown ||
		gotExecutor.InputTokens != 0 || gotExecutor.CompactionCount != 0 ||
		gotExecutor.Note == "" {
		t.Fatalf("executor (no native_ref) telemetry = %+v", gotExecutor)
	}

	gotOrchestrator := bySlot["orchestrator"]
	if gotOrchestrator.SessionID != orchestrator.SessionID ||
		gotOrchestrator.NativeRef != "missing-0000" ||
		gotOrchestrator.Status != protocol.TelemetryStatusUnavailable ||
		gotOrchestrator.HealthTier != protocol.HealthTierUnknown ||
		gotOrchestrator.InputTokens != 0 || gotOrchestrator.CompactionCount != 0 ||
		gotOrchestrator.Note == "" {
		t.Fatalf("orchestrator (missing log) telemetry = %+v", gotOrchestrator)
	}

	gotMapper := bySlot["mapper"]
	if gotMapper.SessionID != mapper.SessionID || gotMapper.NativeRef != "mapper-abcde" ||
		gotMapper.Provider != "unlisted-engine" ||
		gotMapper.Status != protocol.TelemetryStatusUnavailable ||
		gotMapper.HealthTier != protocol.HealthTierUnknown ||
		gotMapper.InputTokens != 0 || gotMapper.Note == "" {
		t.Fatalf("mapper (unsupported provider) telemetry = %+v", gotMapper)
	}
	for _, forbidden := range []string{
		"global-must-not-leak", "999999", reviewerNative, orchestratorNative,
		mapperNative, "provider-side-ref", "provider-side-slot",
	} {
		if strings.Contains(string(body), forbidden) {
			t.Fatalf("mission telemetry leaked forbidden value %q: %s", forbidden, body)
		}
	}

	status, body = e.do("GET", "/v0/missions/"+otherMission.ID+"/telemetry", e.macToken, nil)
	if status != http.StatusOK {
		t.Fatalf("other mission telemetry status=%d body=%s", status, body)
	}
	var otherList protocol.MissionTelemetryList
	if err := json.Unmarshal(body, &otherList); err != nil {
		t.Fatalf("decode other mission telemetry: %v", err)
	}
	if len(otherList.Telemetry) != 1 {
		t.Fatalf("other mission telemetry = %+v", otherList)
	}
	gotOther := otherList.Telemetry[0]
	if gotOther.SessionID != other.SessionID || gotOther.Slot != "executor" ||
		gotOther.NativeRef != "bbbbbbbbbbbb" || gotOther.InputTokens != 777 ||
		gotOther.CompactionCount != 1 || gotOther.Status != protocol.TelemetryStatusOK {
		t.Fatalf("other mission telemetry item = %+v", gotOther)
	}
	if strings.Contains(string(body), "1234567890ab") || strings.Contains(string(body), "4242") {
		t.Fatalf("other mission telemetry leaked mission A data: %s", body)
	}

	status, body = e.do("GET", "/v0/missions/"+emptyMission.ID+"/telemetry", e.macToken, nil)
	if status != http.StatusOK || !strings.Contains(string(body), `"telemetry":[]`) {
		t.Fatalf("empty mission telemetry status=%d body=%s", status, body)
	}
}

type apiTestExternalSyncer struct {
	mu     sync.Mutex
	calls  []string
	onSync func(ctx context.Context, missionID, onlySlot string) (int, error)
}

func (s *apiTestExternalSyncer) SyncMissionNow(ctx context.Context, missionID, onlySlot string) (int, error) {
	s.mu.Lock()
	s.calls = append(s.calls, missionID+"|"+onlySlot)
	fn := s.onSync
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, missionID, onlySlot)
	}
	return 0, nil
}

func (s *apiTestExternalSyncer) recorded() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

func TestExternalSyncOnBindIsSilentIdempotentAndLaterReplyPushes(t *testing.T) {
	ctx := context.Background()
	syncer := &apiTestExternalSyncer{}
	e := newAPIEnv(t, func(o *Options) { o.Observer = syncer })
	if err := e.hub.EnsureDefaultRoles(ctx, []protocol.RoleProfile{
		{Slot: "reviewer", DisplayName: "评审", ColorToken: "purple", ProviderKind: "codex", SortOrder: 1, Enabled: true},
	}); err != nil {
		t.Fatalf("seed roles: %v", err)
	}
	pushes := make(chan protocol.EventView, 8)
	e.hub.SetPushEventHook(func(ev protocol.EventView) {
		select {
		case pushes <- ev:
		default:
		}
	})
	const nativeRef = "session-bindsync-1"
	syncer.onSync = func(ctx context.Context, missionID, onlySlot string) (int, error) {
		bindings, err := e.hub.ListObservedSessionBindings(ctx)
		if err != nil {
			return 0, err
		}
		synced := 0
		for _, binding := range bindings {
			if binding.MissionID != missionID || (onlySlot != "" && binding.Slot != onlySlot) {
				continue
			}
			published, err := e.hub.PublishObservedTurnReport(ctx, core.ObservedTurnReportInput{
				MissionID: binding.MissionID, SessionID: binding.SessionID, Slot: binding.Slot,
				NativeRef: binding.NativeRef, Watermark: "api-sync:1",
				Summary: "绑定即同步的最新回复", SilentPush: true,
			})
			if err != nil {
				return synced, err
			}
			if published {
				synced++
			}
		}
		return synced, nil
	}
	snap, err := e.hub.Snapshot(ctx)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	var missionRev int64
	for _, mission := range snap.Missions {
		if mission.ID == e.mission.ID {
			missionRev = mission.Rev
		}
	}
	if missionRev == 0 {
		t.Fatalf("mission missing from snapshot: %+v", snap.Missions)
	}
	bind := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_api_bind_sync", Action: protocol.CommandBindSession,
		ExpectedRev: missionRev, MissionID: e.mission.ID, Slot: "reviewer", NativeRef: nativeRef,
	}
	status, body := e.do("POST", "/v0/commands", e.macToken, bind)
	if status != http.StatusOK {
		t.Fatalf("bind_session status=%d body=%s", status, body)
	}
	var resp protocol.CommandResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode bind response: %v", err)
	}
	var bound protocol.SessionSnapshot
	if err := json.Unmarshal(resp.Result, &bound); err != nil {
		t.Fatalf("decode bound session: %v", err)
	}

	waitForBindSync := func(condition func() bool) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if condition() {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatal("timed out waiting for bind sync")
	}
	waitForBindSync(func() bool {
		for _, call := range syncer.recorded() {
			if call == e.mission.ID+"|reviewer" {
				return true
			}
		}
		return false
	})
	waitForBindSync(func() bool {
		status, body := e.do("GET", "/v0/missions/"+e.mission.ID+"/messages?limit=100", e.macToken, nil)
		if status != http.StatusOK {
			return false
		}
		return strings.Contains(string(body), "绑定即同步的最新回复")
	})

	// The bind-triggered sync is silent: it lands in chat but fires no push.
	select {
	case ev := <-pushes:
		t.Fatalf("bind sync triggered unexpected push: %+v", ev)
	case <-time.After(150 * time.Millisecond):
	}

	// Manual sync route requires auth and is idempotent for the same watermark.
	status, _ = e.do("POST", "/v0/missions/"+e.mission.ID+"/sync-external", "", nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("manual sync without token status=%d, want 401", status)
	}
	status, body = e.do("POST", "/v0/missions/"+e.mission.ID+"/sync-external", e.macToken, nil)
	if status != http.StatusOK {
		t.Fatalf("manual sync status=%d body=%s", status, body)
	}
	var syncResp struct {
		OK     bool `json:"ok"`
		Synced int  `json:"synced"`
	}
	if err := json.Unmarshal(body, &syncResp); err != nil {
		t.Fatalf("decode manual sync response: %v", err)
	}
	if !syncResp.OK || syncResp.Synced != 0 {
		t.Fatalf("manual sync response = %+v body=%s, want ok synced=0", syncResp, body)
	}
	status, body = e.do("GET", "/v0/missions/"+e.mission.ID+"/messages?limit=100", e.macToken, nil)
	if status != http.StatusOK {
		t.Fatalf("messages status=%d body=%s", status, body)
	}
	if strings.Count(string(body), "绑定即同步的最新回复") != 1 {
		t.Fatalf("manual sync duplicated or lost reply: %s", body)
	}
	select {
	case ev := <-pushes:
		t.Fatalf("manual sync triggered unexpected push: %+v", ev)
	case <-time.After(100 * time.Millisecond):
	}

	// A later real external reply (SilentPush=false) triggers the normal push.
	published, err := e.hub.PublishObservedTurnReport(ctx, core.ObservedTurnReportInput{
		MissionID: e.mission.ID, SessionID: bound.ID, Slot: "reviewer", NativeRef: nativeRef,
		Watermark: "api-sync:2", Summary: "后续真实新回复", SilentPush: false,
	})
	if err != nil || !published {
		t.Fatalf("later publish = %v, %v; want true, nil", published, err)
	}
	select {
	case ev := <-pushes:
		if ev.Kind != "report.done" || ev.MissionID != e.mission.ID {
			t.Fatalf("later life push = %+v", ev)
		}
		encoded, _ := json.Marshal(ev)
		if strings.Contains(string(encoded), "后续真实新回复") {
			t.Fatal("push payload leaked reply text")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("later real reply did not trigger APNs push hook")
	}
}

func TestBindSessionSnapshotAndMissionTelemetryLinkage(t *testing.T) {
	ctx := context.Background()
	nativeRef := "session-1234567890abcdef"
	percent := 85.0
	provider := missionTelemetryAPIProvider{snapshots: map[string]protocol.SessionTelemetry{
		nativeRef: {
			Provider: "codex", Status: protocol.TelemetryStatusOK,
			InputTokens: 4242, OutputTokens: 100, TotalTokens: 4342,
			ContextUsedTokens: 85, ContextWindow: 100, ContextUsedPercent: &percent,
			CompactionCount: 2, Source: "fixture-bind-session",
		},
	}}
	agg := telemetry.NewAggregator([]telemetry.Entry{
		{Slot: "executor", ProviderName: "codex", Provider: provider},
	}, telemetry.AggregatorOptions{Timeout: time.Second, TTL: time.Minute, RefreshEvery: time.Hour})
	e := newAPIEnv(t, func(o *Options) { o.Telemetry = agg })
	if err := e.hub.EnsureDefaultRoles(ctx, []protocol.RoleProfile{
		{Slot: "reviewer", DisplayName: "评审", ColorToken: "purple", ProviderKind: "codex", SortOrder: 1, Enabled: true},
	}); err != nil {
		t.Fatalf("seed roles: %v", err)
	}
	snap, err := e.hub.Snapshot(ctx)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	var missionRev int64
	for _, mission := range snap.Missions {
		if mission.ID == e.mission.ID {
			missionRev = mission.Rev
		}
	}
	if missionRev == 0 {
		t.Fatalf("mission missing from snapshot: %+v", snap.Missions)
	}
	bind := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_api_bind_session", Action: protocol.CommandBindSession,
		ExpectedRev: missionRev, MissionID: e.mission.ID, Slot: "reviewer", NativeRef: nativeRef,
	}
	status, body := e.do("POST", "/v0/commands", e.macToken, bind)
	if status != http.StatusOK {
		t.Fatalf("bind_session status=%d body=%s", status, body)
	}
	var resp protocol.CommandResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode bind response: %v", err)
	}
	if resp.Status != protocol.StatusOK || resp.Replay {
		t.Fatalf("bind response envelope = %+v", resp)
	}
	var mounted protocol.SessionSnapshot
	if err := json.Unmarshal(resp.Result, &mounted); err != nil {
		t.Fatalf("decode mounted session: %v", err)
	}
	if mounted.MissionID != e.mission.ID || mounted.Slot != "reviewer" ||
		mounted.NativeRef != nativeRef || !mounted.Active || mounted.State != "idle" {
		t.Fatalf("mounted session = %+v", mounted)
	}
	status, body = e.do("POST", "/v0/commands", e.macToken, bind)
	if status != http.StatusOK {
		t.Fatalf("bind replay status=%d body=%s", status, body)
	}
	var replay protocol.CommandResponse
	if err := json.Unmarshal(body, &replay); err != nil {
		t.Fatal(err)
	}
	if !replay.Replay || replay.EventSeq != resp.EventSeq || string(replay.Result) != string(resp.Result) {
		t.Fatalf("bind replay = %+v", replay)
	}

	status, body = e.do("GET", "/v0/snapshot", e.macToken, nil)
	if status != http.StatusOK {
		t.Fatalf("snapshot status=%d body=%s", status, body)
	}
	var after protocol.Snapshot
	if err := json.Unmarshal(body, &after); err != nil {
		t.Fatal(err)
	}
	foundMissionRev := int64(0)
	for _, mission := range after.Missions {
		if mission.ID == e.mission.ID {
			foundMissionRev = mission.Rev
		}
	}
	if foundMissionRev != missionRev+1 {
		t.Fatalf("mission rev after bind = %d, want %d", foundMissionRev, missionRev+1)
	}
	foundSnapshotSession := false
	for _, session := range after.Sessions {
		if session.ID == mounted.ID && session.Slot == "reviewer" && session.Active {
			foundSnapshotSession = true
			if session.NativeRef != nativeRef || session.State != "idle" {
				t.Fatalf("snapshot session = %+v", session)
			}
		}
	}
	if !foundSnapshotSession {
		t.Fatalf("mounted session missing from snapshot: %+v", after.Sessions)
	}

	status, body = e.do("GET", "/v0/missions/"+e.mission.ID+"/telemetry", e.macToken, nil)
	if status != http.StatusOK {
		t.Fatalf("mission telemetry status=%d body=%s", status, body)
	}
	var list protocol.MissionTelemetryList
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatal(err)
	}
	var reviewer *protocol.SessionTelemetry
	for i := range list.Telemetry {
		if list.Telemetry[i].Slot == "reviewer" {
			reviewer = &list.Telemetry[i]
		}
	}
	if reviewer == nil {
		t.Fatalf("reviewer telemetry missing: %+v", list.Telemetry)
	}
	if reviewer.SessionID != mounted.ID || reviewer.NativeRef != "1234567890ab" ||
		reviewer.Provider != "codex" || reviewer.Status != protocol.TelemetryStatusOK ||
		reviewer.HealthTier != protocol.HealthTierRecommended ||
		reviewer.InputTokens != 4242 || reviewer.CompactionCount != 2 ||
		reviewer.ContextUsedPercent == nil || *reviewer.ContextUsedPercent != 85 ||
		reviewer.ContextUsedTokens != 85 || reviewer.ContextWindow != 100 {
		t.Fatalf("reviewer telemetry after bind = %+v", reviewer)
	}
}

func TestUnbindSessionRouteDetachesActiveRoleAndReplays(t *testing.T) {
	ctx := context.Background()
	e := newAPIEnv(t)
	snap, err := e.hub.Snapshot(ctx)
	if err != nil {
		t.Fatalf("snapshot before bind: %v", err)
	}
	var missionRev int64
	for _, mission := range snap.Missions {
		if mission.ID == e.mission.ID {
			missionRev = mission.Rev
		}
	}
	if missionRev == 0 {
		t.Fatalf("mission missing from snapshot: %+v", snap.Missions)
	}
	bind := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_api_unbind_bind", Action: protocol.CommandBindSession,
		ExpectedRev: missionRev, MissionID: e.mission.ID, Slot: "reviewer",
		NativeRef: "session-api-unbind",
	}
	status, body := e.do("POST", "/v0/commands", e.macToken, bind)
	if status != http.StatusOK {
		t.Fatalf("bind_session status=%d body=%s", status, body)
	}

	snap, err = e.hub.Snapshot(ctx)
	if err != nil {
		t.Fatalf("snapshot after bind: %v", err)
	}
	var boundRev int64
	for _, mission := range snap.Missions {
		if mission.ID == e.mission.ID {
			boundRev = mission.Rev
		}
	}
	if boundRev != missionRev+1 {
		t.Fatalf("mission rev after bind = %d, want %d", boundRev, missionRev+1)
	}
	unbind := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_api_unbind_session", Action: protocol.CommandUnbindSession,
		ExpectedRev: boundRev, MissionID: e.mission.ID, Slot: "reviewer",
	}
	status, body = e.do("POST", "/v0/commands", e.macToken, unbind)
	if status != http.StatusOK {
		t.Fatalf("unbind_session status=%d body=%s", status, body)
	}
	var resp protocol.CommandResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode unbind response: %v", err)
	}
	if resp.Status != protocol.StatusOK || resp.Replay || resp.EventSeq == 0 {
		t.Fatalf("unbind response envelope = %+v", resp)
	}
	var result struct {
		MissionID string `json:"mission_id"`
		Slot      string `json:"slot"`
		Detached  bool   `json:"detached"`
		Rev       int64  `json:"rev"`
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("decode unbind result: %v", err)
	}
	if result.MissionID != e.mission.ID || result.Slot != "reviewer" ||
		!result.Detached || result.Rev != boundRev+1 {
		t.Fatalf("unbind result = %+v", result)
	}

	status, body = e.do("POST", "/v0/commands", e.macToken, unbind)
	if status != http.StatusOK {
		t.Fatalf("unbind replay status=%d body=%s", status, body)
	}
	var replay protocol.CommandResponse
	if err := json.Unmarshal(body, &replay); err != nil {
		t.Fatalf("decode unbind replay: %v", err)
	}
	if !replay.Replay || replay.EventSeq != resp.EventSeq ||
		string(replay.Result) != string(resp.Result) {
		t.Fatalf("unbind replay = %+v", replay)
	}

	status, body = e.do("GET", "/v0/snapshot", e.macToken, nil)
	if status != http.StatusOK {
		t.Fatalf("snapshot after unbind status=%d body=%s", status, body)
	}
	var after protocol.Snapshot
	if err := json.Unmarshal(body, &after); err != nil {
		t.Fatalf("decode snapshot after unbind: %v", err)
	}
	foundMissionRev := int64(0)
	for _, mission := range after.Missions {
		if mission.ID == e.mission.ID {
			foundMissionRev = mission.Rev
		}
	}
	if foundMissionRev != boundRev+1 {
		t.Fatalf("mission rev after unbind = %d, want %d", foundMissionRev, boundRev+1)
	}
	sawExecutor := false
	for _, session := range after.Sessions {
		if session.Slot == "reviewer" && session.Active {
			t.Fatalf("reviewer session remained active after unbind: %+v", session)
		}
		if session.Slot == "executor" && session.Active {
			sawExecutor = true
		}
	}
	if !sawExecutor {
		t.Fatalf("executor session was affected by reviewer unbind: %+v", after.Sessions)
	}
}

func apiWorkspaceDiscoveryFixture(t *testing.T) (string, *discovery.Scanner, string) {
	t.Helper()
	workspace := t.TempDir()
	codexRoot := filepath.Join(t.TempDir(), "codex")
	if err := os.MkdirAll(filepath.Join(codexRoot, "2026", "12", "27"), 0o700); err != nil {
		t.Fatal(err)
	}
	sessionID := "12121212-1212-4212-8212-121212121212"
	payload, _ := json.Marshal(map[string]any{"id": sessionID, "cwd": workspace})
	line, _ := json.Marshal(map[string]any{"type": "session_meta", "payload": json.RawMessage(payload)})
	if err := os.WriteFile(
		filepath.Join(codexRoot, "2026", "12", "27", "rollout-"+sessionID+".jsonl"),
		append(line, '\n'), 0o600,
	); err != nil {
		t.Fatal(err)
	}
	scanner := discovery.NewScanner(discovery.Options{
		CodexSessionsDir: codexRoot,
		DSHSessionsDir:   filepath.Join(t.TempDir(), "missing-dsh"),
		MCodeSQLitePath:  filepath.Join(t.TempDir(), "missing-mcode.sqlite"),
		AgySQLitePath:    filepath.Join(t.TempDir(), "missing-agy.sqlite"),
	})
	return workspace, scanner, sessionID
}

func bindAPIWorkspace(t *testing.T, e *apiTestEnv, workspace string) {
	t.Helper()
	cmd := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "cmd_api_workspace_bind", Action: protocol.CommandUpsertWorkspace,
		ExpectedRev: 0, WorkspaceKey: e.mission.WorkspaceKey, WorkspacePrimaryPath: workspace,
		WorkspaceDefaultPermission: protocol.WorkspacePermissionReadOnly,
	}
	if _, err := e.hub.HandleDeviceCommand(context.Background(), e.macDevice.ID, cmd); err != nil {
		t.Fatalf("bind workspace: %v", err)
	}
}

func TestWorkspaceSessionsRouteIsAuthenticatedBoundedAndNotFound(t *testing.T) {
	workspace, scanner, _ := apiWorkspaceDiscoveryFixture(t)
	e := newAPIEnv(t, func(o *Options) { o.Discovery = scanner })
	bindAPIWorkspace(t, e, workspace)
	path := "/v0/workspaces/" + e.mission.WorkspaceKey + "/sessions"
	if status, _ := e.do("GET", path, "", nil); status != http.StatusUnauthorized {
		t.Fatalf("workspace sessions without token status=%d, want 401", status)
	}
	if status, _ := e.do("GET", path, "not-a-real-token", nil); status != http.StatusUnauthorized {
		t.Fatalf("workspace sessions with wrong token status=%d, want 401", status)
	}
	status, body := e.do("GET", path, e.macToken, nil)
	if status != http.StatusOK {
		t.Fatalf("workspace sessions status=%d body=%s", status, body)
	}
	var list protocol.WorkspaceSessionList
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatal(err)
	}
	if list.V != protocol.Version || list.WorkspaceKey != e.mission.WorkspaceKey ||
		list.GeneratedAt == "" || len(list.Sessions) != 1 || list.Sessions[0].Provider != "codex" ||
		!list.Sessions[0].Resumable || list.Sessions[0].Origin != "cli" {
		t.Fatalf("workspace session list = %+v", list)
	}
	if strings.Contains(string(body), workspace) || strings.Contains(string(body), "rollout-") {
		t.Fatalf("workspace session list leaked a host path: %s", body)
	}
	status, body = e.do("GET", "/v0/workspaces/repo:missing/sessions", e.macToken, nil)
	if status != http.StatusNotFound || !strings.Contains(string(body), "NOT_FOUND") {
		t.Fatalf("missing workspace binding status=%d body=%s", status, body)
	}
}

func TestDiscoveryProjectsRouteIsAuthenticatedAndMarksBoundProjects(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	alpha := filepath.Join(home, "Projects", "alpha-project")
	beta := filepath.Join(home, "Projects", "beta-project")
	for _, dir := range []string{alpha, beta} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	projectsDir := filepath.Join(base, "projects-config")
	if err := os.MkdirAll(projectsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	fileURI := func(path string) string {
		return (&url.URL{Scheme: "file", Path: path}).String()
	}
	writeProject := func(name, id, path string) {
		body, err := json.Marshal(map[string]any{
			"id": id, "name": name,
			"projectResources": map[string]any{
				"resources": []map[string]any{{"folderUri": fileURI(path)}},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(projectsDir, id+".json"), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeProject("Alpha Project", "project-alpha", alpha)
	writeProject("Beta Project", "project-beta", beta)
	scanner := discovery.NewScanner(discovery.Options{
		HomeDir:          home,
		AgyProjectsDir:   projectsDir,
		AgySQLitePath:    filepath.Join(base, "missing-agy.db"),
		AgyCLISQLitePath: filepath.Join(base, "missing-agy-cli.db"),
		CodexStatePath:   filepath.Join(base, "missing-codex.db"),
		DSHSessionsDir:   filepath.Join(base, "missing-dsh"),
		MCodeSQLitePath:  filepath.Join(base, "missing-mcode.db"),
	})
	e := newAPIEnv(t, func(o *Options) { o.Discovery = scanner })
	if status, _ := e.do("GET", "/v0/discovery/projects", "", nil); status != http.StatusUnauthorized {
		t.Fatalf("discovery projects without token status=%d, want 401", status)
	}
	if status, _ := e.do("GET", "/v0/discovery/projects", "not-a-real-token", nil); status != http.StatusUnauthorized {
		t.Fatalf("discovery projects with wrong token status=%d, want 401", status)
	}
	bindAPIWorkspace(t, e, alpha)
	status, body := e.do("GET", "/v0/discovery/projects", e.macToken, nil)
	if status != http.StatusOK {
		t.Fatalf("discovery projects status=%d body=%s", status, body)
	}
	var list protocol.DiscoveredProjectList
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatal(err)
	}
	if list.V != protocol.Version || list.GeneratedAt == "" || len(list.Projects) != 2 {
		t.Fatalf("discovery project list = %+v", list)
	}
	if list.Projects[0].DisplayName != "Alpha Project" || list.Projects[1].DisplayName != "Beta Project" {
		t.Fatalf("discovery project order = %+v", list.Projects)
	}
	alphaCanonical, err := filepath.EvalSymlinks(alpha)
	if err != nil {
		t.Fatal(err)
	}
	betaCanonical, err := filepath.EvalSymlinks(beta)
	if err != nil {
		t.Fatal(err)
	}
	alphaProject := list.Projects[0]
	betaProject := list.Projects[1]
	if alphaProject.PrimaryPath != alphaCanonical || !alphaProject.AlreadyBound ||
		alphaProject.BoundWorkspaceKey != e.mission.WorkspaceKey ||
		alphaProject.ProviderHints["agy"] != "project-alpha" {
		t.Fatalf("bound discovery project = %+v", alphaProject)
	}
	if betaProject.PrimaryPath != betaCanonical || betaProject.AlreadyBound ||
		betaProject.BoundWorkspaceKey != "" ||
		betaProject.ProviderHints["agy"] != "project-beta" {
		t.Fatalf("unbound discovery project = %+v", betaProject)
	}
	if strings.Join(alphaProject.Providers, ",") != "agy" || alphaProject.SessionCount != 0 {
		t.Fatalf("discovery project providers/sessions = %+v", alphaProject)
	}
}

func TestTelemetryWorkspaceScopeFallsBackAndUsesLatestDiscoveredSession(t *testing.T) {
	workspace, scanner, sessionID := apiWorkspaceDiscoveryFixture(t)
	agg := telemetry.NewAggregator([]telemetry.Entry{
		{Slot: "executor", ProviderName: "codex", Provider: scopedAPIProvider{}},
	}, telemetry.AggregatorOptions{Timeout: time.Second, TTL: time.Minute, RefreshEvery: time.Hour})
	e := newAPIEnv(t, func(o *Options) {
		o.Discovery = scanner
		o.Telemetry = agg
	})
	status, body := e.do("GET", "/v0/telemetry?workspace_key=repo:unbound", e.macToken, nil)
	if status != http.StatusOK {
		t.Fatalf("unbound workspace telemetry status=%d body=%s", status, body)
	}
	var fallback protocol.ScopedTelemetryList
	if err := json.Unmarshal(body, &fallback); err != nil {
		t.Fatal(err)
	}
	if fallback.Scope != protocol.TelemetryScopeGlobal || fallback.WorkspaceKey != "repo:unbound" ||
		fallback.FallbackReason != "workspace_not_found" {
		t.Fatalf("unbound workspace telemetry = %+v", fallback)
	}
	bindAPIWorkspace(t, e, workspace)
	status, body = e.do("GET", "/v0/telemetry?workspace_key="+e.mission.WorkspaceKey, e.macToken, nil)
	if status != http.StatusOK {
		t.Fatalf("scoped workspace telemetry status=%d body=%s", status, body)
	}
	var scoped protocol.ScopedTelemetryList
	if err := json.Unmarshal(body, &scoped); err != nil {
		t.Fatal(err)
	}
	if scoped.Scope != protocol.TelemetryScopeWorkspace || scoped.FallbackReason != "" ||
		len(scoped.Telemetry) != 1 || scoped.Telemetry[0].NativeRef != sessionID ||
		scoped.Telemetry[0].InputTokens != 4242 {
		t.Fatalf("scoped workspace telemetry = %+v", scoped)
	}
	if status, _ := e.do("GET", "/v0/telemetry?workspace_key=bad/key", "", nil); status != http.StatusUnauthorized {
		t.Fatalf("workspace telemetry without token status=%d, want 401", status)
	}
	if status, _ := e.do("GET", "/v0/telemetry?workspace_key=bad/key", e.macToken, nil); status != http.StatusBadRequest {
		t.Fatalf("invalid workspace key telemetry status=%d, want 400", status)
	}
}

func TestHandoffDispatchProposalFlowsThroughSnapshotMessagesAndApproval(t *testing.T) {
	e := newAPIEnv(t)
	ctx := context.Background()
	if err := e.hub.EnsureDefaultRoles(ctx, []protocol.RoleProfile{
		{
			Slot: "executor", DisplayName: "执行官", ColorToken: "orange",
			ProviderKind: "dsf", SortOrder: 0, Enabled: true,
		},
	}); err != nil {
		t.Fatalf("seed roles: %v", err)
	}
	prompt := "请执行官实施施工单\n第二行保留完整正文"
	gateID, err := e.hub.ProposeHandoffDispatch(ctx, protocol.HandoffDispatchProposal{
		MissionID: e.mission.ID, RunID: e.run.ID,
		SourceSessionID: e.attach.SessionID, SourceSlot: "orchestrator",
		TargetSlot: "executor", SessionMode: "resume", PermissionTier: "elevated_once",
		Prompt: prompt, Title: "跨角色提案",
	})
	if err != nil {
		t.Fatalf("ProposeHandoffDispatch: %v", err)
	}
	snap := e.snapshot(e.macToken)
	var snapshotGate *protocol.GateSnapshot
	for i := range snap.Gates {
		if snap.Gates[i].GateID == gateID {
			snapshotGate = &snap.Gates[i]
			break
		}
	}
	if snapshotGate == nil {
		t.Fatalf("pending handoff gate missing from snapshot: %+v", snap.Gates)
	}
	if snapshotGate.Kind != "handoff" || snapshotGate.State != "pending_human" ||
		snapshotGate.Question != "跨角色提案" || snapshotGate.Reason != prompt ||
		!strings.Contains(snapshotGate.ProposalRef, "target_slot=executor") ||
		!strings.Contains(snapshotGate.ProposalRef, "target_provider=dsf") ||
		!strings.Contains(snapshotGate.ProposalRef, "session_mode=resume") ||
		!strings.Contains(snapshotGate.ProposalRef, "permission_tier=elevated_once") {
		t.Fatalf("snapshot handoff gate = %+v", *snapshotGate)
	}

	messagesPath := "/v0/missions/" + e.mission.ID + "/messages?limit=100"
	status, body := e.do("GET", messagesPath, e.macToken, nil)
	if status != http.StatusOK {
		t.Fatalf("message history status=%d body=%s", status, body)
	}
	var history protocol.MessageList
	if err := json.Unmarshal(body, &history); err != nil {
		t.Fatalf("decode message history: %v", err)
	}
	cardSeen := false
	for _, message := range history.Messages {
		if message.Kind != "gate.card" || message.EntityRef != gateID {
			continue
		}
		var card core.GateView
		if err := json.Unmarshal(message.Body, &card); err != nil {
			t.Fatalf("decode gate.card: %v", err)
		}
		if card.Kind != "handoff" || card.Question != "跨角色提案" ||
			card.Reason != prompt || card.ProposalRef != snapshotGate.ProposalRef {
			t.Fatalf("gate.card handoff view = %+v", card)
		}
		cardSeen = true
	}
	if !cardSeen {
		t.Fatal("handoff gate.card missing from message history")
	}

	status, body = e.do("POST", "/v0/commands", e.macToken, map[string]any{
		"v": protocol.Version, "msg_id": "api_handoff_decide", "action": "decide",
		"expected_rev": snapshotGate.Rev, "mission_id": e.mission.ID,
		"gate_id": gateID, "subject": snapshotGate.Subject, "decision": "approve",
	})
	if status != http.StatusOK {
		t.Fatalf("approve handoff status=%d body=%s", status, body)
	}
	var response protocol.CommandResponse
	if err := json.Unmarshal(body, &response); err != nil {
		t.Fatalf("decode approve response: %v", err)
	}
	if response.Status != protocol.StatusOK || response.Error != nil {
		t.Fatalf("approve handoff response = %s", body)
	}
	var consumed core.GateView
	if err := json.Unmarshal(response.Result, &consumed); err != nil ||
		consumed.State != "consumed" || consumed.GateID != gateID {
		t.Fatalf("consumed handoff gate = %+v err=%v result=%s", consumed, err, response.Result)
	}

	status, body = e.do("GET", messagesPath, e.macToken, nil)
	if status != http.StatusOK {
		t.Fatalf("message history after approve status=%d body=%s", status, body)
	}
	var after protocol.MessageList
	if err := json.Unmarshal(body, &after); err != nil {
		t.Fatalf("decode message history after approve: %v", err)
	}
	dispatchSeen := false
	for _, message := range after.Messages {
		if message.Kind != "command.dispatch" {
			continue
		}
		var dispatchBody map[string]any
		if err := json.Unmarshal(message.Body, &dispatchBody); err != nil {
			t.Fatalf("decode command.dispatch: %v", err)
		}
		if dispatchBody["gate_id"] != gateID {
			continue
		}
		if dispatchBody["slot"] != "executor" || dispatchBody["provider_kind"] != "dsf" ||
			dispatchBody["permission_tier"] != "elevated_once" ||
			dispatchBody["prompt"] != prompt || dispatchBody["run_id"] == "" ||
			dispatchBody["run_id"] == e.run.ID {
			t.Fatalf("command.dispatch body = %+v", dispatchBody)
		}
		dispatchSeen = true
	}
	if !dispatchSeen {
		t.Fatal("approved handoff did not append command.dispatch over HTTP")
	}
}

func TestRenameMissionCommandHTTPContract(t *testing.T) {
	e := newAPIEnv(t)
	ctx := context.Background()
	initial := e.snapshot(e.macToken)
	var missionRev int64
	for _, mission := range initial.Missions {
		if mission.ID == e.mission.ID {
			missionRev = mission.Rev
		}
	}
	if missionRev == 0 {
		t.Fatalf("initial snapshot missions = %+v", initial.Missions)
	}
	payload := map[string]any{
		"v": protocol.Version, "msg_id": "api_rename_1",
		"action": protocol.CommandRenameMission, "mission_id": e.mission.ID,
		"expected_rev": missionRev, "title": "  重命名后的群聊  ",
	}
	status, body := e.do("POST", "/v0/commands", e.macToken, payload)
	if status != http.StatusOK {
		t.Fatalf("rename_mission status=%d body=%s", status, body)
	}
	var resp protocol.CommandResponse
	if err := json.Unmarshal(body, &resp); err != nil || resp.Status != protocol.StatusOK ||
		resp.Replay || resp.EventSeq == 0 {
		t.Fatalf("rename_mission response = %s err=%v", body, err)
	}
	var renamed core.MissionView
	if err := json.Unmarshal(resp.Result, &renamed); err != nil {
		t.Fatalf("decode rename result: %v result=%s", err, resp.Result)
	}
	if renamed.Title != "重命名后的群聊" || renamed.Rev != missionRev+1 || renamed.State != "active" {
		t.Fatalf("renamed mission = %+v", renamed)
	}

	events, err := e.hub.EventsAfter(ctx, resp.EventSeq-1, 20)
	if err != nil {
		t.Fatalf("events after rename: %v", err)
	}
	foundEvent := false
	for _, ev := range events.Events {
		if ev.Seq != resp.EventSeq {
			continue
		}
		if ev.Kind != "mission.updated" || ev.MissionID != e.mission.ID ||
			ev.EntityRef != e.mission.ID || ev.EntityRev != renamed.Rev {
			t.Fatalf("mission.updated event = %+v", ev)
		}
		var projection protocol.MissionSnapshot
		if err := json.Unmarshal(ev.Projection, &projection); err != nil {
			t.Fatalf("decode mission.updated projection: %v", err)
		}
		if projection.ID != e.mission.ID || projection.Title != renamed.Title ||
			projection.Rev != renamed.Rev || projection.UpdatedAt != renamed.UpdatedAt {
			t.Fatalf("mission.updated projection = %+v", projection)
		}
		foundEvent = true
	}
	if !foundEvent {
		t.Fatalf("rename receipt seq %d missing from event stream %+v", resp.EventSeq, events.Events)
	}
	after := e.snapshot(e.macToken)
	for _, mission := range after.Missions {
		if mission.ID == e.mission.ID && (mission.Title != renamed.Title || mission.Rev != renamed.Rev) {
			t.Fatalf("snapshot mission after rename = %+v", mission)
		}
	}

	// Replaying the exact command returns the stored receipt and appends no event.
	status, body = e.do("POST", "/v0/commands", e.macToken, payload)
	if status != http.StatusOK {
		t.Fatalf("rename replay status=%d body=%s", status, body)
	}
	var replay protocol.CommandResponse
	if err := json.Unmarshal(body, &replay); err != nil || !replay.Replay ||
		replay.EventSeq != resp.EventSeq || replay.Status != protocol.StatusOK {
		t.Fatalf("rename replay = %s err=%v", body, err)
	}
	updatedCount := 0
	if err := e.st.Read(ctx, func(q *store.Queries) error {
		rows, err := q.ListEvents(ctx, 0, 10000)
		if err != nil {
			return err
		}
		for _, ev := range rows {
			if ev.Kind == "mission.updated" && ev.EntityRef == e.mission.ID {
				updatedCount++
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("count mission.updated events: %v", err)
	}
	if updatedCount != 1 {
		t.Fatalf("mission.updated events after replay = %d", updatedCount)
	}

	// Blank titles and stale revisions return stable protocol errors.
	blank := map[string]any{
		"v": protocol.Version, "msg_id": "api_rename_blank",
		"action": protocol.CommandRenameMission, "mission_id": e.mission.ID,
		"expected_rev": renamed.Rev, "title": "   ",
	}
	status, body = e.do("POST", "/v0/commands", e.macToken, blank)
	if status != http.StatusBadRequest {
		t.Fatalf("blank rename status=%d body=%s", status, body)
	}
	var rejected protocol.CommandResponse
	if err := json.Unmarshal(body, &rejected); err != nil || rejected.Error == nil ||
		rejected.Error.Code != protocol.CodeInvalidArgument {
		t.Fatalf("blank rename response = %s err=%v", body, err)
	}
	stale := map[string]any{
		"v": protocol.Version, "msg_id": "api_rename_stale",
		"action": protocol.CommandRenameMission, "mission_id": e.mission.ID,
		"expected_rev": missionRev, "title": "过期改名",
	}
	status, body = e.do("POST", "/v0/commands", e.macToken, stale)
	if status != http.StatusConflict {
		t.Fatalf("stale rename status=%d body=%s", status, body)
	}
	if err := json.Unmarshal(body, &rejected); err != nil || rejected.Error == nil ||
		rejected.Error.Code != protocol.CodeStaleRev {
		t.Fatalf("stale rename response = %s err=%v", body, err)
	}

	// Archiving closes the mutation path with a business denial.
	archive := map[string]any{
		"v": protocol.Version, "msg_id": "api_rename_archive",
		"action": protocol.CommandArchiveMission, "mission_id": e.mission.ID,
		"expected_rev": renamed.Rev,
	}
	status, body = e.do("POST", "/v0/commands", e.macToken, archive)
	if status != http.StatusOK {
		t.Fatalf("archive for rename status=%d body=%s", status, body)
	}
	var archivedResp protocol.CommandResponse
	if err := json.Unmarshal(body, &archivedResp); err != nil {
		t.Fatalf("decode archive: %v", err)
	}
	var archived core.MissionView
	if err := json.Unmarshal(archivedResp.Result, &archived); err != nil {
		t.Fatalf("decode archive result: %v", err)
	}
	archivedRename := map[string]any{
		"v": protocol.Version, "msg_id": "api_rename_archived",
		"action": protocol.CommandRenameMission, "mission_id": e.mission.ID,
		"expected_rev": archived.Rev, "title": "归档后改名",
	}
	status, body = e.do("POST", "/v0/commands", e.macToken, archivedRename)
	if status != http.StatusBadRequest {
		t.Fatalf("archived rename status=%d body=%s", status, body)
	}
	if err := json.Unmarshal(body, &rejected); err != nil || rejected.Error == nil ||
		rejected.Error.Code != protocol.CodeDenied {
		t.Fatalf("archived rename response = %s err=%v", body, err)
	}
}

type apiTestHistoryReader struct {
	list        protocol.SessionHistoryList
	lastMission string
	lastSlot    string
	lastLimit   int
}

func (r *apiTestHistoryReader) SessionHistory(
	_ context.Context, missionID, slot string, limit int,
) (protocol.SessionHistoryList, error) {
	r.lastMission = missionID
	r.lastSlot = slot
	r.lastLimit = limit
	return r.list, nil
}

func TestMissionSessionHistoryRequiresAuthAndReturnsList(t *testing.T) {
	reader := &apiTestHistoryReader{list: protocol.SessionHistoryList{
		V: protocol.Version, Slot: "executor",
		Provider: "agy", NativeRef: "native-ref-1", Title: "合成会话",
		GeneratedAt: "2026-12-29T00:00:00Z",
		HasMore:     true, TotalItems: 3,
		Items: []protocol.SessionHistoryItem{
			{
				ID: "item_1", Role: "user", Content: "第一问",
				CreatedAt: "2026-12-29T00:00:01Z", TurnIndex: 1,
			},
			{
				ID: "item_2", Role: "assistant", Content: "**第一答**",
				CreatedAt: "2026-12-29T00:00:02Z", Truncated: true, TurnIndex: 2,
			},
		},
	}}
	e := newAPIEnv(t, func(o *Options) { o.History = reader })
	path := "/v0/missions/" + e.mission.ID + "/sessions/executor/history?limit=7"

	status, _ := e.do("GET", path, "", nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated history status = %d, want 401", status)
	}
	if reader.lastMission != "" {
		t.Fatal("unauthenticated request reached the history reader")
	}

	status, body := e.do("GET", path, e.macToken, nil)
	if status != http.StatusOK {
		t.Fatalf("authenticated history status=%d body=%s", status, body)
	}
	var list protocol.SessionHistoryList
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatalf("decode history: %v", err)
	}
	if list.MissionID != e.mission.ID || list.Slot != "executor" ||
		list.Provider != "agy" || list.NativeRef != "native-ref-1" {
		t.Fatalf("history envelope = %+v", list)
	}
	if !list.HasMore || list.TotalItems != 3 || len(list.Items) != 2 {
		t.Fatalf("history list = %+v", list)
	}
	if list.Items[0].Role != "user" || list.Items[1].Role != "assistant" ||
		!list.Items[1].Truncated {
		t.Fatalf("history items = %+v", list.Items)
	}
	if reader.lastMission != e.mission.ID || reader.lastSlot != "executor" ||
		reader.lastLimit != 7 {
		t.Fatalf("reader args = %q %q %d",
			reader.lastMission, reader.lastSlot, reader.lastLimit)
	}

	status, _ = e.do(
		"GET", "/v0/missions/"+e.mission.ID+"/sessions/executor/history?limit=abc",
		e.macToken, nil,
	)
	if status != http.StatusBadRequest {
		t.Fatalf("non-numeric limit status = %d, want 400", status)
	}
}

func TestMissionSessionHistoryWithoutReaderReturnsEmptyList(t *testing.T) {
	e := newAPIEnv(t)
	status, body := e.do(
		"GET", "/v0/missions/"+e.mission.ID+"/sessions/executor/history",
		e.macToken, nil,
	)
	if status != http.StatusOK {
		t.Fatalf("history without reader status=%d body=%s", status, body)
	}
	var list protocol.SessionHistoryList
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatalf("decode history: %v", err)
	}
	if list.Items == nil || len(list.Items) != 0 || list.Note == "" {
		t.Fatalf("history without reader = %+v", list)
	}
}

func TestMissionFilePreviewIsAuthenticatedBoundedAndSafe(t *testing.T) {
	e := newAPIEnv(t)
	root := t.TempDir()
	primary := filepath.Join(root, "workspace")
	extra := filepath.Join(root, "extra")
	outside := filepath.Join(root, "outside")
	for _, dir := range []string{primary, extra, outside} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	_, err := e.hub.HandleDeviceCommand(context.Background(), e.macDevice.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "api_workspace_files_bind",
		Action: protocol.CommandUpsertWorkspace, ExpectedRev: 0,
		WorkspaceKey: e.mission.WorkspaceKey, WorkspacePrimaryPath: primary,
		WorkspaceExtraPaths: []string{extra},
	})
	if err != nil {
		t.Fatalf("bind workspace: %v", err)
	}
	if err := os.WriteFile(
		filepath.Join(primary, "README.md"), []byte("# 标题\n\n中文内容\n"), 0o600,
	); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(primary, "main.go"),
		[]byte("package main\n\nfunc main() {\n\tprintln(\"hi\")\n}\n"), 0o600,
	); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(primary, ".env"), []byte("TOKEN=hidden\n"), 0o600,
	); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "leak.txt"), []byte("leak\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(
		filepath.Join(outside, "leak.txt"), filepath.Join(primary, "escape.txt"),
	); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(primary, "nul.bin"), []byte("a\x00b"), 0o600,
	); err != nil {
		t.Fatal(err)
	}

	basePath := "/v0/missions/" + e.mission.ID + "/files"
	status, _ := e.do("GET", basePath+"?path=README.md", "", nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated file preview status = %d, want 401", status)
	}

	status, body := e.do("GET", basePath+"?path=README.md", e.macToken, nil)
	if status != http.StatusOK {
		t.Fatalf("markdown preview status=%d body=%s", status, body)
	}
	var markdown protocol.WorkspaceFilePreview
	if err := json.Unmarshal(body, &markdown); err != nil {
		t.Fatalf("decode markdown preview: %v", err)
	}
	if markdown.V != protocol.Version || markdown.MissionID != e.mission.ID ||
		markdown.WorkspaceKey != e.mission.WorkspaceKey ||
		markdown.Kind != "markdown" || markdown.Language != "markdown" ||
		markdown.RelativePath != "README.md" || markdown.Content != "# 标题\n\n中文内容\n" {
		t.Fatalf("markdown preview = %+v", markdown)
	}

	codeQuery := url.Values{}
	codeQuery.Set("path", filepath.Join(primary, "main.go"))
	codeQuery.Set("start_line", "3")
	codeQuery.Set("end_line", "5")
	status, body = e.do("GET", basePath+"?"+codeQuery.Encode(), e.macToken, nil)
	if status != http.StatusOK {
		t.Fatalf("code preview status=%d body=%s", status, body)
	}
	var code protocol.WorkspaceFilePreview
	if err := json.Unmarshal(body, &code); err != nil {
		t.Fatalf("decode code preview: %v", err)
	}
	if code.Kind != "code" || code.Language != "go" || code.RelativePath != "main.go" ||
		code.HighlightStart != 3 || code.HighlightEnd != 5 {
		t.Fatalf("code preview = %+v", code)
	}

	escapeQuery := url.Values{}
	escapeQuery.Set("path", filepath.Join(primary, "..", "outside", "leak.txt"))
	status, body = e.do("GET", basePath+"?"+escapeQuery.Encode(), e.macToken, nil)
	if status != http.StatusBadRequest {
		t.Fatalf("traversal preview status=%d body=%s", status, body)
	}
	var traversal protocol.CommandResponse
	if err := json.Unmarshal(body, &traversal); err != nil ||
		traversal.Error == nil || traversal.Error.Code != protocol.CodeDenied {
		t.Fatalf("traversal preview response = %s err=%v", body, err)
	}

	for _, pathValue := range []string{"escape.txt", ".env"} {
		query := url.Values{}
		query.Set("path", pathValue)
		status, body = e.do("GET", basePath+"?"+query.Encode(), e.macToken, nil)
		if status != http.StatusBadRequest {
			t.Fatalf("%s preview status=%d body=%s", pathValue, status, body)
		}
		var denied protocol.CommandResponse
		if err := json.Unmarshal(body, &denied); err != nil ||
			denied.Error == nil || denied.Error.Code != protocol.CodeDenied {
			t.Fatalf("%s preview response = %s err=%v", pathValue, body, err)
		}
	}

	status, body = e.do("GET", basePath+"?path=nul.bin", e.macToken, nil)
	if status != http.StatusBadRequest {
		t.Fatalf("binary preview status=%d body=%s", status, body)
	}
	var binary protocol.CommandResponse
	if err := json.Unmarshal(body, &binary); err != nil ||
		binary.Error == nil || binary.Error.Code != protocol.CodeInvalidArgument ||
		binary.Error.Message != "暂仅支持预览文本、Markdown 与代码文件" {
		t.Fatalf("binary preview response = %s err=%v", body, err)
	}

	status, body = e.do("GET", basePath+"?path=main.go&start_line=abc", e.macToken, nil)
	if status != http.StatusBadRequest {
		t.Fatalf("bad line query status=%d body=%s, want 400", status, body)
	}
}
