// Package apns implements Pigeon's privacy-preserving Apple Push Notification
// service sender. It uses only the Go standard library: an ES256 provider JWT
// is signed from an APNs .p8 P-256 key, cached for 45 minutes, and used for
// HTTP/2 delivery to APNs.
//
// The notification payload carries only a neutral kind, a mission id, a
// sanitized mission title (<= 36 runes) and an optional gate id. Chat text,
// gate questions/options/reasons/replies, report outcomes, artifact bodies and
// file paths are structurally impossible to pass to BuildPayload.
package apns

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

const (
	// DefaultQueueSize bounds the asynchronous delivery backlog.
	DefaultQueueSize = 64
	// DefaultRequestTimeout bounds one APNs HTTP request.
	DefaultRequestTimeout = 10 * time.Second
	// providerTokenLifetime is comfortably below APNs' one-hour token lifetime
	// and well above Apple's 20-minute minimum provider-token refresh gap.
	providerTokenLifetime = 45 * time.Minute
	// maxMissionTitleRunes is the hard upper bound on the title copied into a
	// lock-screen alert.
	maxMissionTitleRunes = 36
	maxPayloadBytes      = 4096
	maxCollapseIDBytes   = 64

	sandboxEndpoint    = "https://api.sandbox.push.apple.com"
	productionEndpoint = "https://api.push.apple.com"
)

// Notification is the complete, structurally redacted input to the payload
// builder. It has exactly four summary fields by design: there is no way to
// express question, options, reason, reply text, outcome, message body or a
// filesystem path. Adding a field here is a privacy red-line regression.
type Notification struct {
	Kind         string
	MissionID    string
	MissionTitle string
	GateID       string
}

type alertPayload struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

type apsPayload struct {
	Alert alertPayload `json:"alert"`
	Sound string       `json:"sound"`
}

type pushPayload struct {
	APS       apsPayload `json:"aps"`
	Kind      string     `json:"kind"`
	MissionID string     `json:"mission_id,omitempty"`
	GateID    string     `json:"gate_id,omitempty"`
}

// sanitizeMissionTitle removes control characters and line breaks (all
// whitespace is collapsed to single spaces) and truncates by rune, not byte,
// to at most 36 characters.
func sanitizeMissionTitle(title string) string {
	clean := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return ' '
		}
		return r
	}, title)
	clean = strings.Join(strings.Fields(clean), " ")
	runes := []rune(clean)
	if len(runes) > maxMissionTitleRunes {
		runes = runes[:maxMissionTitleRunes]
	}
	return strings.TrimSpace(string(runes))
}

func alertTitleFor(kind string) string {
	switch kind {
	case "gate.created":
		return "Pigeon · 需要你拍板"
	case "report.ready":
		return "Pigeon · 报告已就绪"
	case "report.done":
		return "Pigeon · 任务已完成"
	case "control.stopped":
		return "Pigeon · 已全局急停"
	default:
		return "Pigeon · 新动态"
	}
}

func alertFallbackBody(kind string) string {
	switch kind {
	case "gate.created":
		return "打开 Pigeon 查看待处理审批"
	case "report.ready":
		return "打开 Pigeon 查看报告"
	case "report.done":
		return "打开 Pigeon 查看结果"
	case "control.stopped":
		return "打开 Pigeon 查看或恢复"
	default:
		return "打开 Pigeon 查看"
	}
}

// BuildPayload constructs the lock-screen JSON from the four redacted summary
// fields only. The mission title is sanitized and rune-truncated to <= 36.
func BuildPayload(n Notification) ([]byte, error) {
	title := sanitizeMissionTitle(n.MissionTitle)
	body := title
	if body == "" {
		body = alertFallbackBody(n.Kind)
	}
	p := pushPayload{
		APS: apsPayload{
			Alert: alertPayload{Title: alertTitleFor(n.Kind), Body: body},
			Sound: "default",
		},
		Kind:      n.Kind,
		MissionID: n.MissionID,
		GateID:    n.GateID,
	}
	b, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("apns: marshal payload: %w", err)
	}
	if len(b) > maxPayloadBytes {
		return nil, fmt.Errorf("apns: payload is too large (%d bytes)", len(b))
	}
	return b, nil
}

// CollapseID returns a stable, deterministic value at most 64 bytes long.
// It is derived only from the summary identity fields, never from content.
func CollapseID(n Notification) string {
	sum := sha256.Sum256([]byte("pigeon|" + n.Kind + "|" + n.MissionID + "|" + n.GateID))
	id := hex.EncodeToString(sum[:])
	if len(id) > maxCollapseIDBytes {
		id = id[:maxCollapseIDBytes]
	}
	return id
}

// Config configures one APNs sender. KeyPEM is the parsed content of an Apple
// .p8 auth key; it is never logged or persisted by this package.
type Config struct {
	KeyPEM         []byte
	KeyID          string
	TeamID         string
	Topic          string
	Environment    string // "sandbox" (default) or "production"
	ProxyURL       string // applied only to this client's Transport.Proxy
	Logger         *log.Logger
	OnInvalidToken func(deviceID string)

	// Endpoint, RootCAs, QueueSize and RequestTimeout are seams for the local
	// self-signed HTTP/2 tests and never need to be set in production.
	Endpoint       string
	RootCAs        *x509.CertPool
	QueueSize      int
	RequestTimeout time.Duration
}

type job struct {
	deviceID    string
	deviceToken string
	payload     []byte
	collapseID  string
}

type Client struct {
	logger    *log.Logger
	endpoint  string
	topic     string
	timeout   time.Duration
	http      *http.Client
	transport *http.Transport
	tokens    *tokenSource
	invalid   func(string)

	queue     chan job
	ctx       context.Context
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	closeOnce sync.Once
	mu        sync.Mutex
	closed    bool
	dropped   atomic.Uint64
}

// NewClient validates the .p8 key and configuration, then starts one
// asynchronous delivery worker. A nil OnInvalidToken is allowed.
func NewClient(cfg Config) (*Client, error) {
	key, err := parsePrivateKey(cfg.KeyPEM)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(cfg.KeyID) == "" || strings.TrimSpace(cfg.TeamID) == "" {
		return nil, errors.New("apns: key id and team id are required")
	}
	if !validHeaderValue(cfg.Topic) {
		return nil, errors.New("apns: topic is required")
	}
	env := strings.ToLower(strings.TrimSpace(cfg.Environment))
	if env == "" {
		env = "sandbox"
	}
	endpoint := ""
	switch env {
	case "sandbox":
		endpoint = sandboxEndpoint
	case "production":
		endpoint = productionEndpoint
	default:
		return nil, fmt.Errorf("apns: unknown environment %q (want sandbox or production)", cfg.Environment)
	}
	if cfg.Endpoint != "" {
		endpoint = strings.TrimRight(cfg.Endpoint, "/")
	}

	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	if cfg.RootCAs != nil {
		tlsConfig.RootCAs = cfg.RootCAs
	}
	transport := &http.Transport{
		// Deliberately nil unless --apns-proxy was supplied. This transport
		// never consults HTTP_PROXY/HTTPS_PROXY or mutates the process environment.
		Proxy:             nil,
		TLSClientConfig:   tlsConfig,
		ForceAttemptHTTP2: true,
		MaxIdleConns:      4,
		IdleConnTimeout:   90 * time.Second,
	}
	if strings.TrimSpace(cfg.ProxyURL) != "" {
		proxyURL, perr := url.Parse(strings.TrimSpace(cfg.ProxyURL))
		if perr != nil || proxyURL.Host == "" ||
			(proxyURL.Scheme != "http" && proxyURL.Scheme != "https" && proxyURL.Scheme != "socks5") {
			return nil, errors.New("apns: proxy must be an http(s):// or socks5:// URL")
		}
		transport.Proxy = http.ProxyURL(proxyURL)
	}
	httpClient := &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	timeout := cfg.RequestTimeout
	if timeout <= 0 {
		timeout = DefaultRequestTimeout
	}
	queueSize := cfg.QueueSize
	if queueSize <= 0 {
		queueSize = DefaultQueueSize
	}
	logger := cfg.Logger
	if logger == nil {
		logger = log.New(os.Stderr, "pigeon-apns: ", log.LstdFlags|log.LUTC)
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := &Client{
		logger: logger, endpoint: endpoint, topic: cfg.Topic, timeout: timeout,
		http: httpClient, transport: transport, invalid: cfg.OnInvalidToken,
		tokens: &tokenSource{key: key, keyID: cfg.KeyID, teamID: cfg.TeamID, now: time.Now},
		queue:  make(chan job, queueSize), ctx: ctx, cancel: cancel,
	}
	c.wg.Add(1)
	go c.worker()
	return c, nil
}

func validHeaderValue(s string) bool {
	if s == "" || strings.TrimSpace(s) != s {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return len(s) <= 512
}

// Enqueue performs the payload construction and a non-blocking bounded-queue
// send. It never blocks the caller. A full queue drops the notification and
// logs only a cumulative count (no token, device id or content).
func (c *Client) Enqueue(deviceID, deviceToken string, n Notification) bool {
	if deviceID == "" || deviceToken == "" {
		return false
	}
	payload, err := BuildPayload(n)
	if err != nil {
		c.logger.Printf("payload rejected: %v", err)
		return false
	}
	j := job{
		deviceID: deviceID, deviceToken: deviceToken,
		payload: payload, collapseID: CollapseID(n),
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return false
	}
	select {
	case c.queue <- j:
		c.mu.Unlock()
		return true
	default:
		c.mu.Unlock()
		n := c.dropped.Add(1)
		c.logger.Printf("queue full; dropped=%d", n)
		return false
	}
}

// Dropped reports how many enqueues were discarded because the queue was full.
func (c *Client) Dropped() uint64 { return c.dropped.Load() }

func (c *Client) worker() {
	defer c.wg.Done()
	for j := range c.queue {
		if c.ctx.Err() != nil {
			continue
		}
		c.deliver(j)
	}
}

func (c *Client) deliver(j job) {
	providerToken, err := c.tokens.token()
	if err != nil {
		c.logger.Printf("provider token unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(c.ctx, c.timeout)
	defer cancel()
	url := c.endpoint + "/3/device/" + url.PathEscape(j.deviceToken)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(j.payload))
	if err != nil {
		c.logger.Printf("delivery request build failed")
		return
	}
	req.Header.Set("authorization", "bearer "+providerToken)
	req.Header.Set("content-type", "application/json")
	req.Header.Set("apns-topic", c.topic)
	req.Header.Set("apns-push-type", "alert")
	req.Header.Set("apns-priority", "10")
	req.Header.Set("apns-collapse-id", j.collapseID)

	resp, err := c.http.Do(req)
	if err != nil {
		// Never log the raw URL/error: it includes the device token path.
		c.logger.Printf("delivery failed: transport error")
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode == http.StatusOK {
		return
	}
	var answer struct {
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(body, &answer)
	reason := answer.Reason
	if resp.StatusCode == http.StatusGone ||
		(resp.StatusCode == http.StatusBadRequest &&
			(strings.EqualFold(reason, "BadDeviceToken") || strings.EqualFold(reason, "Unregistered"))) {
		c.invalidate(j.deviceID)
	}
	c.logger.Printf("delivery failed: status=%d reason=%q", resp.StatusCode, reason)
}

func (c *Client) invalidate(deviceID string) {
	if c.invalid == nil {
		return
	}
	defer func() { _ = recover() }()
	c.invalid(deviceID)
}

// Close stops accepting work, drains the queue with a short bound, cancels
// in-flight requests and waits for the worker. It is idempotent.
func (c *Client) Close() {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		close(c.queue)
		c.mu.Unlock()

		done := make(chan struct{})
		go func() {
			c.wg.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(c.timeout):
			c.cancel()
			<-done
		}
		c.cancel()
		c.transport.CloseIdleConnections()
	})
}

// --- provider token (ES256 JWT) ------------------------------------------------

type tokenSource struct {
	mu       sync.Mutex
	key      *ecdsa.PrivateKey
	keyID    string
	teamID   string
	now      func() time.Time
	cached   string
	cachedAt time.Time
}

// token returns the cached APNs provider token, refreshing it only every 45
// minutes.
func (s *tokenSource) token() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if s.cached != "" && !now.Before(s.cachedAt) && now.Sub(s.cachedAt) < providerTokenLifetime {
		return s.cached, nil
	}
	tok, err := signProviderToken(s.key, s.keyID, s.teamID, now.Unix())
	if err != nil {
		return "", err
	}
	s.cached = tok
	s.cachedAt = now
	return tok, nil
}

// signProviderToken signs the ES256 JWS. The ECDSA signature is the fixed
// 64-byte JWS form R || S (each left-padded to 32 bytes), never ASN.1 DER.
func signProviderToken(key *ecdsa.PrivateKey, keyID, teamID string, iat int64) (string, error) {
	header, err := json.Marshal(struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
		Typ string `json:"typ"`
	}{Alg: "ES256", Kid: keyID, Typ: "JWT"})
	if err != nil {
		return "", err
	}
	claims, err := json.Marshal(struct {
		Iss string `json:"iss"`
		Iat int64  `json:"iat"`
	}{Iss: teamID, Iat: iat})
	if err != nil {
		return "", err
	}
	signingInput := base64.RawURLEncoding.EncodeToString(header) + "." +
		base64.RawURLEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(signingInput))
	r, s, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		return "", fmt.Errorf("apns: sign provider token: %w", err)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func parsePrivateKey(keyPEM []byte) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode(keyPEM)
	if block == nil {
		return nil, errors.New("apns: key is not PEM encoded")
	}
	var parsed any
	var err error
	if parsed, err = x509.ParsePKCS8PrivateKey(block.Bytes); err != nil {
		if ecKey, ecErr := x509.ParseECPrivateKey(block.Bytes); ecErr == nil {
			parsed = ecKey
			err = nil
		} else {
			return nil, errors.New("apns: key is not a valid PKCS#8 or EC private key")
		}
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("apns: key is not an ECDSA private key")
	}
	if key.Curve != elliptic.P256() {
		return nil, errors.New("apns: key must use the P-256 curve for ES256")
	}
	return key, nil
}
