package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"pigeon/internal/core"
	"pigeon/internal/protocol"
	"pigeon/internal/quota"
	"pigeon/internal/store"
)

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
