// Package apns implements Pigeon's privacy-preserving Apple Push Notification
// service sender. It uses only the Go standard library: an ES256 provider JWT
// is signed from an APNs .p8 P-256 key, cached for 45 minutes, and used for
// HTTP/2 delivery to APNs.
//
// The notification payload carries only a neutral kind, a mission id, an
// optional gate id and a three-part alert rendered from structurally bounded
// metadata fields. By default (preview mode none) chat text, gate
// questions/options/reasons/replies, report bodies, error details, balances
// and file paths are structurally impossible to pass to BuildPayload. When the
// local operator opts into preview mode summary, the optional Preview field
// holds a bounded raw candidate that sanitizePushPreview force-redacts before
// it can become the alert body; the zero-body baseline remains the default.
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
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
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
	maxMissionTitleRunes   = 36
	maxWorkspaceKeyRunes   = 24
	maxRoleNameRunes       = 16
	maxTargetRoleNameRunes = 16
	maxPreviewRunes        = 80
	maxPayloadBytes        = 4096
	maxCollapseIDBytes     = 64
	deliveryRetryDelay     = 500 * time.Millisecond

	sandboxEndpoint    = "https://api.sandbox.push.apple.com"
	productionEndpoint = "https://api.push.apple.com"
)

// Notification is the complete, structurally redacted input to the payload
// builder. It carries only the neutral identity and classification fields plus
// the optional Preview candidate, which is force-sanitized and bounded before
// rendering. There is no field for structured questions, options, reasons,
// reply metadata, paths, balances or tokens. Adding a field here is a privacy
// red-line regression unless it is explicitly sanitized and tested.
type Notification struct {
	Kind           string
	MissionID      string
	MissionTitle   string
	WorkspaceKey   string
	GateID         string
	GateKind       string
	RoleName       string
	TargetRoleName string
	OutcomeStatus  string
	ArtifactCount  int
	EventSeq       int64
	Preview        string
}

type alertPayload struct {
	Title    string `json:"title"`
	Subtitle string `json:"subtitle,omitempty"`
	Body     string `json:"body"`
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

// sanitizePushText removes control characters and line breaks (all whitespace
// is collapsed to single spaces) and truncates by rune, not byte.
func sanitizePushText(value string, maxRunes int) string {
	clean := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return ' '
		}
		return r
	}, value)
	clean = strings.Join(strings.Fields(clean), " ")
	runes := []rune(clean)
	if len(runes) > maxRunes {
		runes = runes[:maxRunes]
	}
	return strings.TrimSpace(string(runes))
}

func sanitizeMissionTitle(title string) string {
	return sanitizePushText(title, maxMissionTitleRunes)
}

func alertTitle(n Notification) string {
	roleName := sanitizePushText(n.RoleName, maxRoleNameRunes)
	if roleName == "" {
		roleName = "Pigeon"
	}
	switch n.Kind {
	case "report.done":
		switch n.OutcomeStatus {
		case "failed":
			return roleName + " · 执行失败"
		case "external_sync":
			return roleName + " · 有新回复"
		default:
			return roleName + " · 任务已完成"
		}
	case "report.ready":
		return roleName + " · 报告已就绪"
	case "gate.created":
		switch n.GateKind {
		case "risk":
			return roleName + " · 请求单次提权"
		case "handoff":
			target := sanitizePushText(n.TargetRoleName, maxTargetRoleNameRunes)
			if target != "" {
				return roleName + " · 提议转派给" + target
			}
			return roleName + " · 提议跨角色转派"
		case "plan":
			return roleName + " · 计划待确认"
		case "scope_change":
			return roleName + " · 范围变更待确认"
		default:
			return roleName + " · 等待你拍板"
		}
	case "control.stopped":
		return "Pigeon · 已全局急停"
	default:
		return "Pigeon · 新动态"
	}
}

func alertSubtitle(n Notification) string {
	missionTitle := sanitizeMissionTitle(n.MissionTitle)
	workspaceKey := sanitizePushText(n.WorkspaceKey, maxWorkspaceKeyRunes)
	if workspaceKey != "" && missionTitle != "" && workspaceKey != missionTitle {
		return workspaceKey + " · " + missionTitle
	}
	return missionTitle
}

func alertBody(n Notification) string {
	if preview := sanitizePushPreview(n.Preview); preview != "" {
		return preview
	}
	artifactCount := n.ArtifactCount
	if artifactCount < 0 {
		artifactCount = 0
	}
	switch n.Kind {
	case "report.done":
		switch n.OutcomeStatus {
		case "external_sync":
			return "已同步一条新回复，点击查看"
		case "failed":
			return "本轮执行未能完成，点击查看失败原因"
		default:
			if artifactCount > 0 {
				return fmt.Sprintf("已完成本轮执行（含 %d 份产物）", artifactCount)
			}
			return "已完成本轮执行，点击查看"
		}
	case "report.ready":
		return "报告已就绪，点击查看"
	case "gate.created":
		switch n.GateKind {
		case "risk":
			return "需要你批准单次提权后继续执行"
		case "handoff":
			return "等待你确认是否跨角色转派"
		case "plan":
			return "点击查看执行计划并拍板"
		default:
			return "点击查看待处理审批"
		}
	case "control.stopped":
		return "所有写任务与待审批门禁已中止"
	default:
		return "打开 Pigeon 查看"
	}
}

var (
	fencedCodeBlockRE  = regexp.MustCompile("(?s)```.*?```")
	markdownLinkRE     = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	urlFragmentRE      = regexp.MustCompile(`(?i)(?:https?|file|wss?)://[^\s<>"',;，。；、）】」』]+`)
	homePathRE         = regexp.MustCompile(`(?:~|/(?:Users|home|private|var|tmp))/[^\s<>"',;，。；、）】」』]*`)
	bearerTokenRE      = regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]+`)
	skTokenRE          = regexp.MustCompile(`(?i)\bsk-[A-Za-z0-9_-]{3,}`)
	githubTokenRE      = regexp.MustCompile(`(?i)\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{3,}`)
	jwtTokenRE         = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+(?:\.[A-Za-z0-9_-]+){0,2}`)
	opaqueTokenRE      = regexp.MustCompile(`\b[A-Za-z0-9_-]{24,}\b`)
	currencyPrefixRE   = regexp.MustCompile(`(?i)(?:\$|¥|￥|€|£)\s*\d[\d,]*(?:\.\d+)?`)
	currencyCodePreRE  = regexp.MustCompile(`(?i)\b(?:cny|usd|rmb|eur|gbp|jpy|hkd)\s*\d[\d,]*(?:\.\d+)?\b`)
	currencyCodePostRE = regexp.MustCompile(`(?i)\d[\d,]*(?:\.\d+)?\s*(?:cny|usd|rmb|eur|gbp|jpy|hkd)\b`)
	linePrefixRE       = regexp.MustCompile(`^\s*(?:#{1,6}\s*|>\s*|[-*]\s+|\d+\.\s+)`)
)

// sanitizePushPreview force-redacts a raw preview candidate into a single
// bounded lock-screen sentence. It strips the external-sync marker, drops
// fenced code blocks, folds Markdown links to their label, removes Markdown
// markers and sensitive fragments (URLs, absolute/home paths, credentials,
// long opaque tokens and currency amounts), then keeps the first meaningful
// paragraph collapsed onto one line and at most maxPreviewRunes runes long.
func sanitizePushPreview(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	text := strings.ReplaceAll(raw, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = fencedCodeBlockRE.ReplaceAllString(text, " ")
	if idx := strings.Index(text, "```"); idx >= 0 {
		text = text[:idx]
	}
	text = stripLeadingSyncMarker(text)
	for i := 0; i < 3; i++ {
		next := markdownLinkRE.ReplaceAllString(text, "${1}")
		if next == text {
			break
		}
		text = next
	}

	var paragraphs []string
	var current []string
	flush := func() {
		if len(current) > 0 {
			paragraphs = append(paragraphs, strings.Join(current, " "))
			current = nil
		}
	}
	for _, line := range strings.Split(text, "\n") {
		cleaned := sanitizePushPreviewLine(line)
		if cleaned == "" {
			flush()
			continue
		}
		if !hasReadablePreviewContent(cleaned) {
			continue
		}
		current = append(current, cleaned)
	}
	flush()
	if len(paragraphs) == 0 {
		return ""
	}
	return truncatePushPreviewRunes(paragraphs[0])
}

func stripLeadingSyncMarker(text string) string {
	text = strings.TrimSpace(text)
	for strings.HasPrefix(text, "【外部会话同步】") {
		text = strings.TrimSpace(strings.TrimPrefix(text, "【外部会话同步】"))
	}
	return text
}

func sanitizePushPreviewLine(line string) string {
	line = strings.TrimSpace(line)
	for i := 0; i < 4; i++ {
		before := line
		if loc := linePrefixRE.FindStringIndex(line); loc != nil && loc[0] == 0 {
			line = strings.TrimSpace(line[loc[1]:])
		}
		line = strings.ReplaceAll(line, "**", "")
		line = strings.ReplaceAll(line, "__", "")
		line = strings.ReplaceAll(line, "`", "")
		line = strings.TrimSpace(strings.TrimPrefix(line, "【外部会话同步】"))
		if line == before {
			break
		}
	}
	for _, re := range []*regexp.Regexp{
		urlFragmentRE, homePathRE, bearerTokenRE, skTokenRE, githubTokenRE,
		jwtTokenRE, opaqueTokenRE, currencyPrefixRE, currencyCodePreRE, currencyCodePostRE,
	} {
		line = re.ReplaceAllString(line, " ")
	}
	return strings.TrimSpace(strings.Join(strings.Fields(line), " "))
}

func hasReadablePreviewContent(text string) bool {
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

func truncatePushPreviewRunes(text string) string {
	runes := []rune(text)
	if len(runes) <= maxPreviewRunes {
		return text
	}
	cut := maxPreviewRunes - 1
	for cut > 0 && unicode.IsSpace(runes[cut-1]) {
		cut--
	}
	return string(runes[:cut]) + "…"
}

// BuildPayload constructs the lock-screen JSON from the redacted metadata
// fields only. Each display field is sanitized and rune-truncated to its
// structural bound; CollapseID stays derived from identity fields only.
func BuildPayload(n Notification) ([]byte, error) {
	p := pushPayload{
		APS: apsPayload{
			Alert: alertPayload{
				Title:    alertTitle(n),
				Subtitle: alertSubtitle(n),
				Body:     alertBody(n),
			},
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
	input := "pigeon|" + n.Kind + "|" + n.MissionID + "|" + n.GateID
	if !(n.Kind == "gate.created" && n.GateID != "") && n.EventSeq > 0 {
		input += "|" + strconv.FormatInt(n.EventSeq, 10)
	}
	sum := sha256.Sum256([]byte(input))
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
	kind        string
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
	} else {
		// Apple's sandbox endpoint can reset TLS over IPv6 from local
		// networks. Prefer IPv4, then fall back to the standard dual-stack
		// dialer so IPv6-only and local [::1] endpoints still work.
		dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
		transport.DialContext = func(ctx context.Context, _ string, addr string) (net.Conn, error) {
			conn, err := dialer.DialContext(ctx, "tcp4", addr)
			if err == nil {
				return conn, nil
			}
			return dialer.DialContext(ctx, "tcp", addr)
		}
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
		kind: n.Kind, deviceID: deviceID, deviceToken: deviceToken,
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
	buildRequest := func() (*http.Request, error) {
		url := c.endpoint + "/3/device/" + url.PathEscape(j.deviceToken)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(j.payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("authorization", "bearer "+providerToken)
		req.Header.Set("content-type", "application/json")
		req.Header.Set("apns-topic", c.topic)
		req.Header.Set("apns-push-type", "alert")
		req.Header.Set("apns-priority", "10")
		req.Header.Set("apns-collapse-id", j.collapseID)
		return req, nil
	}
	req, err := buildRequest()
	if err != nil {
		c.logger.Printf("delivery request build failed")
		return
	}

	resp, err := c.http.Do(req)
	if err != nil && transportRetryable(err, ctx) {
		c.logger.Printf("delivery failed: transport error; retrying once")
		if !waitForRetry(ctx) {
			c.logger.Printf("delivery failed: transport error")
			return
		}
		req, err = buildRequest()
		if err != nil {
			c.logger.Printf("delivery request build failed")
			return
		}
		resp, err = c.http.Do(req)
	}
	if err != nil {
		// Never log the raw URL/error: it includes the device token path.
		c.logger.Printf("delivery failed: transport error")
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode == http.StatusOK {
		c.logger.Printf("delivered kind=%s", sanitizePushText(j.kind, 64))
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

func transportRetryable(err error, ctx context.Context) bool {
	if err == nil || ctx.Err() != nil {
		return false
	}
	return !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
}

func waitForRetry(ctx context.Context) bool {
	timer := time.NewTimer(deliveryRetryDelay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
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
