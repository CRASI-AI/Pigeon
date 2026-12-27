// Package api is the Wave 2 dual-end (macOS + iOS) HTTP/WebSocket control
// plane. It authenticates paired devices with bearer tokens, serves a
// one-read Snapshot, cursor-paginated events, bounded artifact previews and a
// non-blocking quota cache. It never exposes a wildcard bind address.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"pigeon/internal/core"
	"pigeon/internal/protocol"
	"pigeon/internal/quota"
	"pigeon/internal/telemetry"
)

const (
	defaultHeartbeat    = 15 * time.Second
	defaultPollInterval = 100 * time.Millisecond
	defaultRevokeSweep  = 100 * time.Millisecond
	maxCommandBody      = 1 << 20
	maxStopBody         = 64 << 10
	maxPairCompleteBody = 16 << 10
	maxAPNSTokenBody    = 16 << 10
)

var tailscaleCGNAT = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

// Options tunes the optional sync API. Zero values select safe defaults.
type Options struct {
	Quota        *quota.Aggregator
	Telemetry    *telemetry.Aggregator
	Logger       *log.Logger
	Heartbeat    time.Duration
	PollInterval time.Duration
}

// ValidateBindAddr enforces the "default off, loopback or explicit private
// unicast only" rule. Wildcard, public, multicast and link-local addresses are
// rejected before any listener is created.
func ValidateBindAddr(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return errors.New("http addr must be a host:port pair")
	}
	if host == "" {
		return errors.New("wildcard listen addresses are rejected; specify a loopback or private unicast IP")
	}
	if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		return errors.New("http addr must have a numeric port")
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	if ip == nil {
		return errors.New("http addr host must be loopback or a private unicast IP")
	}
	if ip.IsUnspecified() {
		return errors.New("wildcard listen addresses are rejected; specify a loopback or private unicast IP")
	}
	if ip.IsLoopback() {
		return nil
	}
	if ip.IsMulticast() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return errors.New("multicast and link-local listen addresses are rejected")
	}
	if ip.IsPrivate() {
		return nil
	}
	if v4 := ip.To4(); v4 != nil && tailscaleCGNAT.Contains(v4) {
		return nil
	}
	return errors.New("only loopback or explicit private unicast listen addresses are allowed")
}

type wsConn struct {
	conn     *websocket.Conn
	deviceID string
	once     sync.Once
}

func (c *wsConn) closeNow() {
	c.once.Do(func() { _ = c.conn.CloseNow() })
}

// Server wraps the TCP listener and the live WebSocket connection registry.
type Server struct {
	hub       *core.Hub
	quota     *quota.Aggregator
	telemetry *telemetry.Aggregator
	logger    *log.Logger
	ln        net.Listener
	httpSrv   *http.Server
	heartbeat time.Duration
	pollEvery time.Duration
	ctx       context.Context
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	closeOnce sync.Once
	closeErr  error

	connMu sync.Mutex
	conns  map[string]map[*wsConn]struct{}

	wakeMu sync.Mutex
	wakeCh chan struct{}
}

// Listen validates the address, binds it, wires the Hub revocation hook and
// starts the event high-water poller. No HTTP socket is opened by callers that
// never invoke Listen (the default-off promise in cmd/pigeond).
func Listen(addr string, hub *core.Hub, opts Options) (*Server, error) {
	if err := ValidateBindAddr(addr); err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	heartbeat := opts.Heartbeat
	if heartbeat <= 0 {
		heartbeat = defaultHeartbeat
	}
	pollEvery := opts.PollInterval
	if pollEvery <= 0 {
		pollEvery = defaultPollInterval
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{
		hub: hub, quota: opts.Quota, telemetry: opts.Telemetry, logger: opts.Logger, ln: ln,
		heartbeat: heartbeat, pollEvery: pollEvery, ctx: ctx, cancel: cancel,
		conns: make(map[string]map[*wsConn]struct{}), wakeCh: make(chan struct{}),
	}
	s.httpSrv = &http.Server{
		Handler:           s.routes(),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	hub.SetDeviceRevokedHandler(s.kickDevice)
	s.wg.Add(1)
	go s.pollLoop(ctx)
	return s, nil
}

func (s *Server) Addr() string { return s.ln.Addr().String() }

func (s *Server) Serve() error {
	err := s.httpSrv.Serve(s.ln)
	_ = s.Close()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (s *Server) Shutdown(ctx context.Context) error {
	err := s.httpSrv.Shutdown(ctx)
	_ = s.Close()
	return err
}

func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		s.cancel()
		s.closeAllConns()
		_ = s.httpSrv.Close()
		_ = s.ln.Close()
		s.wg.Wait()
		s.closeErr = nil
	})
	return s.closeErr
}

func (s *Server) pollLoop(ctx context.Context) {
	defer s.wg.Done()
	last, err := s.hub.HighWater(ctx)
	if err != nil {
		last = -1
	}
	ticker := time.NewTicker(s.pollEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			hw, err := s.hub.HighWater(ctx)
			if err != nil {
				continue
			}
			if hw != last {
				last = hw
				s.broadcast()
			}
		}
	}
}

func (s *Server) wakeChan() <-chan struct{} {
	s.wakeMu.Lock()
	defer s.wakeMu.Unlock()
	return s.wakeCh
}

func (s *Server) broadcast() {
	s.wakeMu.Lock()
	close(s.wakeCh)
	s.wakeCh = make(chan struct{})
	s.wakeMu.Unlock()
}

func (s *Server) addConn(c *wsConn) {
	s.connMu.Lock()
	defer s.connMu.Unlock()
	set := s.conns[c.deviceID]
	if set == nil {
		set = make(map[*wsConn]struct{})
		s.conns[c.deviceID] = set
	}
	set[c] = struct{}{}
}

func (s *Server) removeConn(c *wsConn) {
	s.connMu.Lock()
	defer s.connMu.Unlock()
	if set := s.conns[c.deviceID]; set != nil {
		delete(set, c)
		if len(set) == 0 {
			delete(s.conns, c.deviceID)
		}
	}
}

func (s *Server) connectionCount(deviceID string) int {
	s.connMu.Lock()
	defer s.connMu.Unlock()
	return len(s.conns[deviceID])
}

func (s *Server) kickDevice(deviceID string) {
	s.connMu.Lock()
	conns := make([]*wsConn, 0, len(s.conns[deviceID]))
	for c := range s.conns[deviceID] {
		conns = append(conns, c)
	}
	s.connMu.Unlock()
	for _, c := range conns {
		c.closeNow()
	}
}

func (s *Server) closeAllConns() {
	s.connMu.Lock()
	var all []*wsConn
	for _, set := range s.conns {
		for c := range set {
			all = append(all, c)
		}
	}
	s.connMu.Unlock()
	for _, c := range all {
		c.closeNow()
	}
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v0/snapshot", s.authed(s.handleSnapshot))
	mux.HandleFunc("GET /v0/events", s.authed(s.handleEvents))
	mux.HandleFunc("GET /v0/events/ws", s.authed(s.handleWS))
	mux.HandleFunc("GET /v0/missions/{id}/messages", s.authed(s.handleMissionMessages))
	mux.HandleFunc("GET /v0/artifacts/{id}", s.authed(s.handleArtifact))
	mux.HandleFunc("GET /v0/quotas", s.authed(s.handleQuotas))
	mux.HandleFunc("GET /v0/telemetry", s.authed(s.handleTelemetry))
	mux.HandleFunc("POST /v0/commands", s.authed(s.handleCommands))
	mux.HandleFunc("POST /v0/devices/apns", s.authed(s.handleDeviceAPNS))
	mux.HandleFunc("POST /v0/stop", s.authed(s.handleStop))
	mux.HandleFunc("POST /v0/pair/complete", s.handlePairComplete)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	})
}

type authedHandler func(w http.ResponseWriter, r *http.Request, device protocol.DeviceView)

func (s *Server) authed(next authedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		device, err := s.authenticate(r)
		if err != nil {
			writeProtocolError(w, err)
			return
		}
		next(w, r, device)
	}
}

func (s *Server) authenticate(r *http.Request) (protocol.DeviceView, error) {
	const prefix = "Bearer "
	header := r.Header.Get("Authorization")
	if !strings.HasPrefix(header, prefix) {
		return protocol.DeviceView{}, protocol.E(protocol.CodeUnauthenticated, "a valid device bearer token is required")
	}
	token := strings.TrimSpace(strings.TrimPrefix(header, prefix))
	return s.hub.AuthenticateDevice(r.Context(), token)
}

func statusForProtocolError(pe *protocol.Error) int {
	switch pe.Code {
	case protocol.CodeUnauthenticated, protocol.CodeTokenExpired:
		return http.StatusUnauthorized
	case protocol.CodeNotFound, protocol.CodeLeaseNotFound:
		return http.StatusNotFound
	case protocol.CodeUnavailable:
		return http.StatusServiceUnavailable
	case protocol.CodeInternal:
		return http.StatusInternalServerError
	case protocol.CodeStopped, protocol.CodeStaleRev, protocol.CodeStaleEpoch, protocol.CodeIDConflict,
		protocol.CodeGateExpired, protocol.CodeGateInvalidated, protocol.CodeGateRejected,
		protocol.CodeGateAlreadyConsumed, protocol.CodeGateNotPending, protocol.CodeSubjectMismatch,
		protocol.CodeSessionBusy, protocol.CodeRunInactive, protocol.CodeLeaseBusy, protocol.CodeLeaseStale,
		protocol.CodeLeaseExpired, protocol.CodeBudgetExceeded, protocol.CodeLoopDetected:
		return http.StatusConflict
	default:
		return http.StatusBadRequest
	}
}

func writeProtocolError(w http.ResponseWriter, err error) {
	var pe *protocol.Error
	if !errors.As(err, &pe) {
		pe = protocol.E(protocol.CodeInternal, "internal api failure")
	}
	writeJSON(w, statusForProtocolError(pe), protocol.CommandResponse{
		V: protocol.Version, Status: protocol.StatusError, Error: pe,
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		http.Error(w, "encoding error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(b)
	_, _ = w.Write([]byte("\n"))
}

func readLimitedBody(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, error) {
	if r.Body == nil {
		return []byte("{}"), nil
	}
	body := http.MaxBytesReader(w, r.Body, limit)
	return io.ReadAll(body)
}

func (s *Server) handleSnapshot(w http.ResponseWriter, r *http.Request, _ protocol.DeviceView) {
	snap, err := s.hub.Snapshot(r.Context())
	if err != nil {
		writeProtocolError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func parseAfter(r *http.Request) (int64, error) {
	raw := r.URL.Query().Get("after")
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return 0, protocol.E(protocol.CodeInvalidArgument, "after must be a non-negative integer")
	}
	return n, nil
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request, _ protocol.DeviceView) {
	after, err := parseAfter(r)
	if err != nil {
		writeProtocolError(w, err)
		return
	}
	limit := 200
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, e := strconv.Atoi(raw)
		if e != nil || n < 1 || n > 1000 {
			writeProtocolError(w, protocol.E(protocol.CodeInvalidArgument, "limit must be between 1 and 1000"))
			return
		}
		limit = n
	}
	batch, err := s.hub.EventsAfter(r.Context(), after, limit)
	if err != nil {
		writeProtocolError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, batch)
}

func (s *Server) handleMissionMessages(w http.ResponseWriter, r *http.Request, _ protocol.DeviceView) {
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 500 {
			writeProtocolError(w, protocol.E(protocol.CodeInvalidArgument, "limit must be between 1 and 500"))
			return
		}
		limit = n
	}
	list, err := s.hub.ListMissionMessages(r.Context(), r.PathValue("id"), limit)
	if err != nil {
		writeProtocolError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleArtifact(w http.ResponseWriter, r *http.Request, _ protocol.DeviceView) {
	maxBytes := 0
	if raw := r.URL.Query().Get("max_bytes"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			writeProtocolError(w, protocol.E(protocol.CodeInvalidArgument, "max_bytes must be a positive integer"))
			return
		}
		maxBytes = n
	}
	preview, err := s.hub.ArtifactPreview(r.Context(), r.PathValue("id"), maxBytes)
	if err != nil {
		writeProtocolError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (s *Server) handleQuotas(w http.ResponseWriter, _ *http.Request, _ protocol.DeviceView) {
	out := protocol.QuotaList{V: protocol.Version, GeneratedAt: time.Now().UTC().Format(time.RFC3339), Quotas: []protocol.QuotaSnapshot{}}
	if s.quota != nil {
		out.Quotas = s.quota.Snapshot()
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleTelemetry(w http.ResponseWriter, _ *http.Request, _ protocol.DeviceView) {
	out := protocol.TelemetryList{
		V:           protocol.Version,
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Telemetry:   []protocol.SessionTelemetry{},
	}
	if s.telemetry != nil {
		out.Telemetry = s.telemetry.Snapshot()
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCommands(w http.ResponseWriter, r *http.Request, device protocol.DeviceView) {
	body, err := readLimitedBody(w, r, maxCommandBody)
	if err != nil {
		writeProtocolError(w, protocol.E(protocol.CodeInvalidArgument, "request body is unreadable or too large"))
		return
	}
	var cmd protocol.DeviceCommand
	if pe := protocol.StrictDecode(body, &cmd); pe != nil {
		writeProtocolError(w, pe)
		return
	}
	resp, err := s.hub.HandleDeviceCommand(r.Context(), device.ID, cmd)
	if err != nil {
		writeProtocolError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
	s.broadcast()
}

func (s *Server) handleStop(w http.ResponseWriter, r *http.Request, _ protocol.DeviceView) {
	body, err := readLimitedBody(w, r, maxStopBody)
	if err != nil {
		writeProtocolError(w, protocol.E(protocol.CodeInvalidArgument, "request body is unreadable or too large"))
		return
	}
	var req struct {
		Reason string `json:"reason,omitempty"`
		MsgID  string `json:"msg_id,omitempty"`
	}
	if len(strings.TrimSpace(string(body))) > 0 {
		if pe := protocol.StrictDecode(body, &req); pe != nil {
			writeProtocolError(w, pe)
			return
		}
	}
	ctrl, err := s.hub.Stop(r.Context(), req.Reason)
	if err != nil {
		writeProtocolError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"v": protocol.Version, "status": protocol.StatusOK, "stream_id": ctrl.StreamID,
		"epoch": ctrl.Epoch, "stopped": ctrl.Stopped, "rev": ctrl.Rev, "event_seq": ctrl.EventSeq,
	})
	s.broadcast()
}

// handleDeviceAPNS stores or clears the APNs device token for the
// authenticated device only. protocol.UpdateAPNSRequest has no device id
// field, so there is no way to address another device; strict decoding
// rejects any attempt to add one.
func (s *Server) handleDeviceAPNS(w http.ResponseWriter, r *http.Request, device protocol.DeviceView) {
	body, err := readLimitedBody(w, r, maxAPNSTokenBody)
	if err != nil {
		writeProtocolError(w, protocol.E(protocol.CodeInvalidArgument, "request body is unreadable or too large"))
		return
	}
	var req protocol.UpdateAPNSRequest
	if pe := protocol.StrictDecode(body, &req); pe != nil {
		writeProtocolError(w, pe)
		return
	}
	updated, err := s.hub.UpdateDeviceAPNS(r.Context(), device.ID, req.APNSToken)
	if err != nil {
		writeProtocolError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handlePairComplete(w http.ResponseWriter, r *http.Request) {
	body, err := readLimitedBody(w, r, maxPairCompleteBody)
	if err != nil {
		writeProtocolError(w, protocol.E(protocol.CodeInvalidArgument, "request body is unreadable or too large"))
		return
	}
	var req protocol.PairCompleteRequest
	if pe := protocol.StrictDecode(body, &req); pe != nil {
		writeProtocolError(w, pe)
		return
	}
	resp, err := s.hub.CompletePairing(r.Context(), req)
	if err != nil {
		writeProtocolError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
	s.broadcast()
}
