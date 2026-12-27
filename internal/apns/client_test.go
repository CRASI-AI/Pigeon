package apns

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func newTestKey(t *testing.T) (*ecdsa.PrivateKey, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate P-256 key: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal PKCS#8: %v", err)
	}
	return key, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
}

func discardLogger() *log.Logger { return log.New(io.Discard, "", 0) }

func decodeJWTPart(t *testing.T, part string, dst any) {
	t.Helper()
	raw, err := base64.RawURLEncoding.DecodeString(part)
	if err != nil {
		t.Fatalf("base64url decode: %v", err)
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		t.Fatalf("JWT JSON decode: %v (%s)", err, raw)
	}
}

// verifyProviderToken checks the ES256 JWS signature with the public key and
// returns its decoded header and claims. It fails if the signature is not the
// fixed 64-byte JWS R||S form.
func verifyProviderToken(t *testing.T, token string, pub *ecdsa.PublicKey) (map[string]any, map[string]any) {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("JWT has %d parts, want 3", len(parts))
	}
	var header, claims map[string]any
	decodeJWTPart(t, parts[0], &header)
	decodeJWTPart(t, parts[1], &claims)
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatalf("decode JWT signature: %v", err)
	}
	if len(sig) != 64 {
		t.Fatalf("ES256 signature is %d bytes, want fixed 64-byte R||S", len(sig))
	}
	r := new(big.Int).SetBytes(sig[:32])
	s := new(big.Int).SetBytes(sig[32:])
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(pub, digest[:], r, s) {
		t.Fatal("ES256 signature did not verify with the .p8 public key")
	}
	return header, claims
}

func TestProviderTokenES256VerifiesAndIsCachedFor45Minutes(t *testing.T) {
	key, _ := newTestKey(t)
	now := time.Unix(1700000000, 0)
	ts := &tokenSource{key: key, keyID: "TESTKEY123", teamID: "teamfixture", now: func() time.Time { return now }}

	first, err := ts.token()
	if err != nil {
		t.Fatalf("token: %v", err)
	}
	header, claims := verifyProviderToken(t, first, &key.PublicKey)
	if header["alg"] != "ES256" || header["kid"] != "TESTKEY123" {
		t.Fatalf("JWT header = %v", header)
	}
	if claims["iss"] != "teamfixture" || claims["iat"] != float64(1700000000) {
		t.Fatalf("JWT claims = %v", claims)
	}

	now = now.Add(44 * time.Minute)
	same, err := ts.token()
	if err != nil {
		t.Fatalf("cached token: %v", err)
	}
	if same != first {
		t.Fatal("provider token was re-signed before the 45-minute cache window")
	}

	now = now.Add(time.Minute) // exactly 45 minutes after the first issuance
	refreshed, err := ts.token()
	if err != nil {
		t.Fatalf("refreshed token: %v", err)
	}
	if refreshed == first {
		t.Fatal("provider token was not refreshed at the 45-minute boundary")
	}
	verifyProviderToken(t, refreshed, &key.PublicKey)

	// ES256 verification must reject a DER signature. Prove the encoded form is
	// the raw 64-byte one, not ASN.1 DER wrapped in base64url.
	parts := strings.Split(first, ".")
	raw, _ := base64.RawURLEncoding.DecodeString(parts[2])
	if len(raw) != 64 {
		t.Fatalf("raw signature length = %d", len(raw))
	}
}

type capturedRequest struct {
	proto  string
	method string
	path   string
	header http.Header
	body   []byte
}

func newHTTP2APNsServer(t *testing.T, respond func(http.ResponseWriter, *http.Request)) (*httptest.Server, *x509.CertPool) {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(respond))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	return srv, pool
}

func TestClientDeliversRedactedPayloadOverHTTP2WithAPNsHeaders(t *testing.T) {
	key, pemBytes := newTestKey(t)
	requests := make(chan capturedRequest, 4)
	srv, pool := newHTTP2APNsServer(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests <- capturedRequest{
			proto: r.Proto, method: r.Method, path: r.URL.Path,
			header: r.Header.Clone(), body: body,
		}
		w.Header().Set("apns-id", "00000000-0000-0000-0000-000000000000")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	})
	client, err := NewClient(Config{
		KeyPEM: pemBytes, KeyID: "TESTKEY123", TeamID: "teamfixture",
		Topic: "com.example.pigeon.app", Environment: "sandbox",
		Endpoint: srv.URL, RootCAs: pool, Logger: discardLogger(),
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.Close()

	n := Notification{
		Kind: "gate.created", MissionID: "mis_alpha", MissionTitle: "部署评审", GateID: "gate_7",
	}
	const deviceToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	if !client.Enqueue("dev_1", deviceToken, n) {
		t.Fatal("Enqueue returned false for an empty queue")
	}
	if !client.Enqueue("dev_1", deviceToken, n) {
		t.Fatal("Enqueue returned false for the second item")
	}

	var got []capturedRequest
	for i := 0; i < 2; i++ {
		select {
		case r := <-requests:
			got = append(got, r)
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for request %d", i)
		}
	}
	for i, r := range got {
		if r.proto != "HTTP/2.0" {
			t.Errorf("request %d proto = %q, want HTTP/2.0", i, r.proto)
		}
		if r.method != http.MethodPost || r.path != "/3/device/"+deviceToken {
			t.Errorf("request %d = %s %s", i, r.method, r.path)
		}
		wantHeaders := map[string]string{
			"apns-topic":       "com.example.pigeon.app",
			"apns-push-type":   "alert",
			"apns-priority":    "10",
			"apns-collapse-id": CollapseID(n),
			"content-type":     "application/json",
		}
		for name, want := range wantHeaders {
			if value := r.header.Get(name); value != want {
				t.Errorf("request %d %s = %q, want %q", i, name, value, want)
			}
		}
		if len(r.header.Get("apns-collapse-id")) > 64 {
			t.Errorf("apns-collapse-id is longer than 64 bytes")
		}
		auth := r.header.Get("authorization")
		if !strings.HasPrefix(auth, "bearer ") {
			t.Fatalf("authorization header = %q", auth)
		}
		verifyProviderToken(t, strings.TrimPrefix(auth, "bearer "), &key.PublicKey)
		if !bytes.Equal(r.body, mustBuildPayload(t, n)) {
			t.Errorf("request %d body did not match the redacted payload builder", i)
		}
	}
	if got[0].header.Get("authorization") != got[1].header.Get("authorization") {
		t.Error("two back-to-back deliveries did not reuse the cached provider token")
	}
}

func mustBuildPayload(t *testing.T, n Notification) []byte {
	t.Helper()
	b, err := BuildPayload(n)
	if err != nil {
		t.Fatalf("BuildPayload: %v", err)
	}
	return b
}

func TestPayloadIsStructurallyRedactedAndTitleIsSanitized(t *testing.T) {
	// The constructor's input type must expose exactly the four summary fields.
	typ := reflect.TypeOf(Notification{})
	if typ.NumField() != 4 {
		t.Fatalf("Notification has %d fields, want exactly 4", typ.NumField())
	}
	wantFields := []string{"Kind", "MissionID", "MissionTitle", "GateID"}
	for i, want := range wantFields {
		if typ.Field(i).Name != want || typ.Field(i).Type.Kind() != reflect.String {
			t.Fatalf("Notification field %d = %s %s, want %s string", i, typ.Field(i).Name, typ.Field(i).Type, want)
		}
	}
	bp := reflect.TypeOf(BuildPayload)
	if bp.NumIn() != 1 || bp.In(0) != typ {
		t.Fatalf("BuildPayload signature = %v, want func(Notification) ([]byte, error)", bp)
	}

	secretTitle := "  第一行\n第二行\r\n" + strings.Repeat("长", 40) + "  "
	n := Notification{Kind: "gate.created", MissionID: "mis_alpha", MissionTitle: secretTitle, GateID: "gate_1"}
	payload, err := BuildPayload(n)
	if err != nil {
		t.Fatalf("BuildPayload: %v", err)
	}
	if bytes.ContainsAny(payload, "\r\n") {
		t.Fatal("payload contains a raw line break")
	}
	var decoded struct {
		APS struct {
			Alert struct {
				Title string `json:"title"`
				Body  string `json:"body"`
			} `json:"alert"`
			Sound string `json:"sound"`
		} `json:"aps"`
		Kind      string `json:"kind"`
		MissionID string `json:"mission_id"`
		GateID    string `json:"gate_id"`
	}
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if utf8.RuneCountInString(decoded.APS.Alert.Body) > 36 {
		t.Fatalf("alert body has %d runes, want <= 36", utf8.RuneCountInString(decoded.APS.Alert.Body))
	}
	if !strings.HasPrefix(decoded.APS.Alert.Body, "第一行 第二行 长") {
		t.Fatalf("sanitized title = %q", decoded.APS.Alert.Body)
	}
	if decoded.Kind != "gate.created" || decoded.MissionID != "mis_alpha" || decoded.GateID != "gate_1" {
		t.Fatalf("decoded summary fields = %+v", decoded)
	}
	if decoded.APS.Alert.Title == "" || decoded.APS.Sound != "default" {
		t.Fatalf("aps alert = %+v", decoded.APS)
	}

	// The JSON key surface is an exact allowlist: no business body can ride
	// along even if a future changes accidentally kept a domain object around.
	var generic map[string]any
	if err := json.Unmarshal(payload, &generic); err != nil {
		t.Fatal(err)
	}
	allowedTop := map[string]bool{"aps": true, "kind": true, "mission_id": true, "gate_id": true}
	for key := range generic {
		if !allowedTop[key] {
			t.Errorf("payload top-level key %q is not in the allowlist", key)
		}
	}
	aps := generic["aps"].(map[string]any)
	for key := range aps {
		if key != "alert" && key != "sound" {
			t.Errorf("payload aps key %q is not in the allowlist", key)
		}
	}
	alert := aps["alert"].(map[string]any)
	for key := range alert {
		if key != "title" && key != "body" {
			t.Errorf("payload alert key %q is not in the allowlist", key)
		}
	}

	text := string(payload)
	for _, forbidden := range []string{
		"question", "options", "reason", "reply_text", "replyText", "outcome",
		"staged_path", "/Users/", "/home/", "artifact", "secret-body",
	} {
		if strings.Contains(strings.ToLower(text), strings.ToLower(forbidden)) {
			t.Errorf("payload leaked forbidden content %q: %s", forbidden, text)
		}
	}
	if len(payload) > 4096 {
		t.Fatalf("payload is %d bytes, above the APNs limit", len(payload))
	}

	// Empty title uses the fixed neutral fallback, never an empty alert.
	fallback, err := BuildPayload(Notification{Kind: "report.done", MissionID: "mis_x"})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(fallback, []byte("打开 Pigeon")) {
		t.Fatalf("fallback payload = %s", fallback)
	}
}

func TestInvalidTokenCallbacksOn410And400Reasons(t *testing.T) {
	cases := []struct {
		name        string
		status      int
		reason      string
		wantInvalid bool
	}{
		{"410-gone", http.StatusGone, "Unregistered", true},
		{"410-any-reason", http.StatusGone, "SomethingElse", true},
		{"400-bad-device-token", http.StatusBadRequest, "BadDeviceToken", true},
		{"400-unregistered", http.StatusBadRequest, "Unregistered", true},
		{"400-bad-topic", http.StatusBadRequest, "BadTopic", false},
		{"500-server", http.StatusInternalServerError, "InternalServerError", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, pemBytes := newTestKey(t)
			served := make(chan struct{}, 1)
			srv, pool := newHTTP2APNsServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(`{"reason":"` + tc.reason + `"}`))
				served <- struct{}{}
			})
			callback := make(chan string, 1)
			client, err := NewClient(Config{
				KeyPEM: pemBytes, KeyID: "TESTKEY123", TeamID: "teamfixture",
				Topic: "com.example.pigeon.app", Endpoint: srv.URL, RootCAs: pool,
				Logger:         discardLogger(),
				OnInvalidToken: func(deviceID string) { callback <- deviceID },
			})
			if err != nil {
				t.Fatalf("NewClient: %v", err)
			}
			client.Enqueue("dev_invalid", "abcdef", Notification{Kind: "report.done", MissionID: "mis_1"})
			select {
			case <-served:
			case <-time.After(5 * time.Second):
				t.Fatal("mock APNs server did not receive a request")
			}
			// Close waits for the worker to finish processing the response.
			client.Close()
			if tc.wantInvalid {
				select {
				case got := <-callback:
					if got != "dev_invalid" {
						t.Fatalf("OnInvalidToken device = %q", got)
					}
				default:
					t.Fatal("OnInvalidToken was not called")
				}
			} else {
				select {
				case got := <-callback:
					t.Fatalf("OnInvalidToken called unexpectedly with %q", got)
				default:
				}
			}
		})
	}
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func TestQueueIsBoundedAndDropLogContainsNoSensitiveData(t *testing.T) {
	_, pemBytes := newTestKey(t)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var once sync.Once
	srv, pool := newHTTP2APNsServer(t, func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { started <- struct{}{} })
		<-release
		w.WriteHeader(http.StatusOK)
	})
	logs := &lockedBuffer{}
	client, err := NewClient(Config{
		KeyPEM: pemBytes, KeyID: "TESTKEY123", TeamID: "teamfixture",
		Topic: "com.example.pigeon.app", Endpoint: srv.URL, RootCAs: pool,
		Logger: log.New(logs, "", 0), QueueSize: 1,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	n := Notification{Kind: "gate.created", MissionID: "mis_sensitive_name", MissionTitle: "绝密任务", GateID: "gate_x"}
	const token = "secret-device-token-value"
	if !client.Enqueue("device-1", token, n) {
		t.Fatal("first Enqueue should succeed")
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not start the first delivery")
	}
	if !client.Enqueue("device-1", token, n) {
		t.Fatal("second Enqueue should fill the queue")
	}
	if client.Enqueue("device-1", token, n) {
		t.Fatal("third Enqueue should be dropped by the bounded queue")
	}
	if got := client.Dropped(); got != 1 {
		t.Fatalf("Dropped = %d, want 1", got)
	}
	logText := logs.String()
	if !strings.Contains(logText, "dropped=1") {
		t.Fatalf("drop log = %q, want a count line", logText)
	}
	for _, secret := range []string{token, "device-1", "mis_sensitive_name", "绝密任务", "gate_x"} {
		if strings.Contains(logText, secret) {
			t.Errorf("drop log leaked %q: %s", secret, logText)
		}
	}
	close(release)
	client.Close()
	// The second job is also drained after the release channel is closed.
	if client.Dropped() != 1 {
		t.Errorf("Dropped changed after drain: %d", client.Dropped())
	}
}

func TestProxyIsScopedToTheAPNSTransportOnly(t *testing.T) {
	_, pemBytes := newTestKey(t)
	const envProxy = "http://127.0.0.1:65530"
	t.Setenv("HTTPS_PROXY", envProxy)
	t.Setenv("https_proxy", envProxy)

	withoutProxy, err := NewClient(Config{
		KeyPEM: pemBytes, KeyID: "TESTKEY123", TeamID: "teamfixture",
		Topic: "com.example.pigeon.app", Logger: discardLogger(),
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer withoutProxy.Close()
	if withoutProxy.transport.Proxy != nil {
		t.Fatal("APNs transport consulted the proxy environment without --apns-proxy")
	}
	if withoutProxy.http.Transport != withoutProxy.transport {
		t.Fatal("APNs client transport is not the configured transport")
	}
	if got := os.Getenv("HTTPS_PROXY"); got != envProxy {
		t.Fatalf("HTTPS_PROXY changed to %q", got)
	}

	withProxy, err := NewClient(Config{
		KeyPEM: pemBytes, KeyID: "TESTKEY123", TeamID: "teamfixture",
		Topic: "com.example.pigeon.app", ProxyURL: "http://127.0.0.1:7890",
		Logger: discardLogger(),
	})
	if err != nil {
		t.Fatalf("NewClient with proxy: %v", err)
	}
	defer withProxy.Close()
	if withProxy.transport.Proxy == nil {
		t.Fatal("APNs transport has no Proxy when --apns-proxy is set")
	}
	req, _ := http.NewRequest(http.MethodPost, "https://api.sandbox.push.apple.com/3/device/x", nil)
	proxied, err := withProxy.transport.Proxy(req)
	if err != nil || proxied.Host != "127.0.0.1:7890" {
		t.Fatalf("APNs proxy URL = %v err=%v", proxied, err)
	}
	if got := os.Getenv("HTTPS_PROXY"); got != envProxy {
		t.Fatalf("HTTPS_PROXY was mutated to %q", got)
	}
}

func TestRequestTimeoutDefaultIsTenSecondsAndBadKeysAreRejected(t *testing.T) {
	if DefaultRequestTimeout != 10*time.Second {
		t.Fatalf("DefaultRequestTimeout = %v, want 10s", DefaultRequestTimeout)
	}
	_, pemBytes := newTestKey(t)
	client, err := NewClient(Config{
		KeyPEM: pemBytes, KeyID: "K", TeamID: "T", Topic: "com.example.x",
		Logger: discardLogger(), RequestTimeout: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	if client.timeout != 10*time.Second {
		t.Fatalf("client default timeout = %v", client.timeout)
	}
	client.Close()
	if _, err := NewClient(Config{KeyPEM: []byte("not a pem"), KeyID: "K", TeamID: "T", Topic: "x"}); err == nil {
		t.Fatal("NewClient accepted a non-PEM key")
	}
	other, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(other)
	p384 := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	if _, err := NewClient(Config{KeyPEM: p384, KeyID: "K", TeamID: "T", Topic: "x"}); err == nil {
		t.Fatal("NewClient accepted a non-P-256 key")
	}
}
