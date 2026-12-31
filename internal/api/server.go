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
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"pigeon/internal/core"
	"pigeon/internal/discovery"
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

// ExternalSessionSyncer performs an immediate read-only observation sync for
// one mission (or one slot). The observer package implements it; the API only
// knows this narrow neutral surface.
type ExternalSessionSyncer interface {
	SyncMissionNow(ctx context.Context, missionID string, onlySlot string) (int, error)
}

// SessionHistoryReader is the optional read-only native-session history
// surface. The observer implements it; older test doubles that only implement
// ExternalSessionSyncer keep working unchanged.
type SessionHistoryReader interface {
	SessionHistory(ctx context.Context, missionID, slot string, limit int) (protocol.SessionHistoryList, error)
}

// EngineCatalogProvider is the read-only catalog surface consumed by the
// authenticated /v0/engines/catalog route.
type EngineCatalogProvider interface {
	Catalog(ctx context.Context, refresh bool) protocol.EngineCatalog
}

// Options tunes the optional sync API. Zero values select safe defaults.
type Options struct {
	Quota        *quota.Aggregator
	Telemetry    *telemetry.Aggregator
	Discovery    *discovery.Scanner
	Catalog      EngineCatalogProvider
	Observer     ExternalSessionSyncer
	ExternalSync ExternalSessionSyncer
	History      SessionHistoryReader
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
	hub          *core.Hub
	quota        *quota.Aggregator
	telemetry    *telemetry.Aggregator
	discovery    *discovery.Scanner
	catalog      EngineCatalogProvider
	externalSync ExternalSessionSyncer
	history      SessionHistoryReader
	logger       *log.Logger
	ln           net.Listener
	httpSrv      *http.Server
	heartbeat    time.Duration
	pollEvery    time.Duration
	ctx          context.Context
	cancel       context.CancelFunc
	wg           sync.WaitGroup
	closeOnce    sync.Once
	closeErr     error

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
	externalSync := opts.Observer
	if externalSync == nil {
		externalSync = opts.ExternalSync
	}
	history := opts.History
	if history == nil {
		if reader, ok := opts.Observer.(SessionHistoryReader); ok {
			history = reader
		} else if reader, ok := opts.ExternalSync.(SessionHistoryReader); ok {
			history = reader
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{
		hub: hub, quota: opts.Quota, telemetry: opts.Telemetry, discovery: opts.Discovery,
		catalog:      opts.Catalog,
		externalSync: externalSync, history: history, logger: opts.Logger, ln: ln,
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
	mux.HandleFunc("GET /v0/missions/{id}/telemetry", s.authed(s.handleMissionTelemetry))
	mux.HandleFunc("POST /v0/missions/{id}/sync-external", s.authed(s.handleMissionSyncExternal))
	mux.HandleFunc("GET /v0/missions/{id}/sessions/{slot}/history", s.authed(s.handleMissionSessionHistory))
	mux.HandleFunc("GET /v0/workspaces/{key}/sessions", s.authed(s.handleWorkspaceSessions))
	mux.HandleFunc("GET /v0/discovery/projects", s.authed(s.handleDiscoveredProjects))
	mux.HandleFunc("GET /v0/engines/catalog", s.authed(s.handleEngineCatalog))
	mux.HandleFunc("GET /v0/artifacts/{id}", s.authed(s.handleArtifact))
	mux.HandleFunc("GET /v0/artifacts/{id}/raw", s.authed(s.handleArtifactRaw))
	mux.HandleFunc("GET /v0/missions/{id}/files", s.authed(s.handleMissionFile))
	mux.HandleFunc("POST /v0/missions/{id}/attachments", s.authed(s.handleMissionAttachmentUpload))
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

// missionSessionRef keeps only a short, path-free reference. It is the only
// native-session identifier allowed to leave this endpoint.
func missionSessionRef(nativeRef string) string {
	value := strings.TrimSpace(nativeRef)
	if value == "" {
		return ""
	}
	if i := strings.LastIndexAny(value, `/\`); i >= 0 {
		value = value[i+1:]
	}
	value = strings.TrimSuffix(value, ".jsonl")
	value = strings.TrimSuffix(value, ".zstd")
	value = strings.TrimPrefix(value, "session-")
	if runes := []rune(value); len(runes) > 12 {
		value = string(runes[:12])
	}
	return value
}

// handleMissionTelemetry reads only the active sessions of the requested
// mission. Each item is sampled through SnapshotForSession for that exact
// native session reference. It never consults the global Snapshot() cache, so
// one mission can never display another mission's (or a stale global) session.
func (s *Server) handleMissionTelemetry(w http.ResponseWriter, r *http.Request, _ protocol.DeviceView) {
	missionID := r.PathValue("id")
	active, err := s.hub.ListMissionActiveSessions(r.Context(), missionID)
	if err != nil {
		writeProtocolError(w, err)
		return
	}
	generatedAt := time.Now().UTC().Format(time.RFC3339)
	out := protocol.MissionTelemetryList{
		V: protocol.Version, MissionID: missionID, GeneratedAt: generatedAt,
		Telemetry: make([]protocol.SessionTelemetry, 0, len(active)),
	}
	for _, session := range active {
		item := protocol.SessionTelemetry{
			Slot: session.Slot, SessionID: session.SessionID,
			Provider: session.ProviderKind, NativeRef: missionSessionRef(session.NativeRef),
			Status: protocol.TelemetryStatusUnavailable, HealthTier: protocol.HealthTierUnknown,
			Source: session.ProviderKind, SampledAt: generatedAt,
		}
		switch {
		case strings.TrimSpace(session.NativeRef) == "":
			item.Note = "该会话尚未产出本地会话引用"
		case strings.TrimSpace(session.ProviderKind) == "":
			item.Note = "该席位尚未绑定可采集本地遥测的引擎"
		case s.telemetry == nil:
			item.Note = "本地遥测采集器不可用"
		default:
			snapshot, ok := s.telemetry.SnapshotForSession(r.Context(), session.ProviderKind, session.NativeRef)
			if !ok {
				item.Note = "本地遥测暂不支持该引擎的会话读取"
				break
			}
			item = snapshot
			item.Slot = session.Slot
			item.SessionID = session.SessionID
			item.NativeRef = missionSessionRef(session.NativeRef)
			if item.Provider == "" {
				item.Provider = session.ProviderKind
			}
			if item.SampledAt == "" {
				item.SampledAt = generatedAt
			}
			if item.Status != protocol.TelemetryStatusOK && item.Status != protocol.TelemetryStatusStale {
				item.Status = protocol.TelemetryStatusUnavailable
				item.HealthTier = protocol.HealthTierUnknown
				item.HealthReason = ""
				if item.Note == "" {
					item.Note = "暂未读取到该会话的本地上下文日志"
				}
			}
		}
		out.Telemetry = append(out.Telemetry, item)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleMissionSessionHistory(w http.ResponseWriter, r *http.Request, _ protocol.DeviceView) {
	missionID := strings.TrimSpace(r.PathValue("id"))
	slot := strings.TrimSpace(r.PathValue("slot"))
	if !protocol.IsSafeRef(missionID, 128) {
		writeProtocolError(w, protocol.E(protocol.CodeInvalidArgument, "mission_id is invalid"))
		return
	}
	if !protocol.ValidSlot(slot) {
		writeProtocolError(w, protocol.E(protocol.CodeInvalidArgument, "slot is invalid"))
		return
	}
	limit := 0
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			writeProtocolError(w, protocol.E(protocol.CodeInvalidArgument, "limit must be an integer"))
			return
		}
		limit = n
	}
	if s.history == nil {
		writeJSON(w, http.StatusOK, protocol.SessionHistoryList{
			V: protocol.Version, MissionID: missionID, Slot: slot,
			GeneratedAt: time.Now().UTC().Format(time.RFC3339),
			Note:        "会话历史读取暂不可用", Items: []protocol.SessionHistoryItem{},
		})
		return
	}
	list, err := s.history.SessionHistory(r.Context(), missionID, slot, limit)
	if err != nil {
		writeProtocolError(w, err)
		return
	}
	if list.V == "" {
		list.V = protocol.Version
	}
	if list.MissionID == "" {
		list.MissionID = missionID
	}
	if list.Slot == "" {
		list.Slot = slot
	}
	if list.GeneratedAt == "" {
		list.GeneratedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if list.Items == nil {
		list.Items = []protocol.SessionHistoryItem{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleWorkspaceSessions(w http.ResponseWriter, r *http.Request, _ protocol.DeviceView) {
	key := r.PathValue("key")
	binding, err := s.hub.GetWorkspaceBinding(r.Context(), key)
	if err != nil {
		writeProtocolError(w, err)
		return
	}
	out := protocol.WorkspaceSessionList{
		V: protocol.Version, WorkspaceKey: key,
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Sessions:    make([]protocol.WorkspaceSessionRef, 0),
	}
	if s.discovery != nil {
		discovered, discoverErr := s.discovery.Discover(r.Context(), binding)
		if discoverErr == nil {
			out = discovered
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDiscoveredProjects(w http.ResponseWriter, r *http.Request, _ protocol.DeviceView) {
	out := protocol.DiscoveredProjectList{
		V: protocol.Version, GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Projects: []protocol.DiscoveredProject{},
	}
	if s.discovery == nil {
		writeJSON(w, http.StatusOK, out)
		return
	}
	bindings, err := s.hub.ListWorkspaceBindings(r.Context())
	if err != nil {
		writeProtocolError(w, err)
		return
	}
	projects, err := s.discovery.DiscoverProjects(r.Context(), bindings)
	if err != nil {
		writeProtocolError(w, err)
		return
	}
	if projects != nil {
		out.Projects = projects
	}
	writeJSON(w, http.StatusOK, out)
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

// handleMissionFile serves one read-only text preview from the mission's
// bound workspace roots. All path validation, credential filtering and byte
// caps live in core so every caller shares the same safety boundary.
func (s *Server) handleMissionFile(w http.ResponseWriter, r *http.Request, _ protocol.DeviceView) {
	pathValue := r.URL.Query().Get("path")
	if strings.TrimSpace(pathValue) == "" {
		writeProtocolError(w, protocol.E(protocol.CodeInvalidArgument, "path is required"))
		return
	}
	startLine, endLine := 0, 0
	if raw := strings.TrimSpace(r.URL.Query().Get("start_line")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			writeProtocolError(w, protocol.E(protocol.CodeInvalidArgument, "start_line must be an integer"))
			return
		}
		startLine = n
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("end_line")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			writeProtocolError(w, protocol.E(protocol.CodeInvalidArgument, "end_line must be an integer"))
			return
		}
		endLine = n
	}
	preview, err := s.hub.ReadWorkspaceFile(
		r.Context(), r.PathValue("id"), pathValue, startLine, endLine,
	)
	if err != nil {
		writeProtocolError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (s *Server) handleEngineCatalog(w http.ResponseWriter, r *http.Request, _ protocol.DeviceView) {
	refresh := false
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("refresh"))) {
	case "1", "true", "yes":
		refresh = true
	}
	if s.catalog == nil {
		writeJSON(w, http.StatusOK, protocol.EngineCatalog{
			V: protocol.Version, GeneratedAt: time.Now().UTC().Format(time.RFC3339),
			Engines: []protocol.EngineCatalogEntry{},
		})
		return
	}
	writeJSON(w, http.StatusOK, s.catalog.Catalog(r.Context(), refresh))
}

func (s *Server) handleMissionAttachmentUpload(w http.ResponseWriter, r *http.Request, _ protocol.DeviceView) {
	rawContentType := strings.TrimSpace(r.Header.Get("Content-Type"))
	if rawContentType == "" {
		writeProtocolError(w, protocol.E(protocol.CodeInvalidArgument, "Content-Type must be an allowed image media type"))
		return
	}
	mediaType, _, err := mime.ParseMediaType(rawContentType)
	if err != nil {
		writeProtocolError(w, protocol.E(protocol.CodeInvalidArgument, "Content-Type is invalid"))
		return
	}
	body := http.MaxBytesReader(w, r.Body, core.MaxMissionImageBytes+1)
	data, err := io.ReadAll(body)
	if err != nil {
		writeProtocolError(w, protocol.E(protocol.CodeArtifactTooLarge, "image upload is unreadable or exceeds 10 MiB"))
		return
	}
	uploaded, err := s.hub.UploadMissionImage(r.Context(), r.PathValue("id"), mediaType, data)
	if err != nil {
		writeProtocolError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, uploaded)
}

func (s *Server) handleArtifactRaw(w http.ResponseWriter, r *http.Request, _ protocol.DeviceView) {
	mediaType, data, err := s.hub.ReadImageArtifact(r.Context(), r.PathValue("id"))
	if err != nil {
		writeProtocolError(w, err)
		return
	}
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleQuotas(w http.ResponseWriter, _ *http.Request, _ protocol.DeviceView) {
	out := protocol.QuotaList{V: protocol.Version, GeneratedAt: time.Now().UTC().Format(time.RFC3339), Quotas: []protocol.QuotaSnapshot{}}
	if s.quota != nil {
		out.Quotas = s.quota.Snapshot()
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleTelemetry(w http.ResponseWriter, r *http.Request, _ protocol.DeviceView) {
	workspaceKey := strings.TrimSpace(r.URL.Query().Get("workspace_key"))
	generatedAt := time.Now().UTC().Format(time.RFC3339)
	if workspaceKey == "" {
		out := protocol.TelemetryList{
			V: protocol.Version, GeneratedAt: generatedAt,
			Telemetry: []protocol.SessionTelemetry{},
		}
		if s.telemetry != nil {
			out.Telemetry = s.telemetry.Snapshot()
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	if !protocol.ValidWorkspaceKey(workspaceKey) {
		writeProtocolError(w, protocol.E(protocol.CodeInvalidArgument, "workspace_key is invalid"))
		return
	}
	out := protocol.ScopedTelemetryList{
		V: protocol.Version, GeneratedAt: generatedAt, Scope: protocol.TelemetryScopeGlobal,
		WorkspaceKey: workspaceKey, Telemetry: []protocol.SessionTelemetry{},
	}
	if s.telemetry != nil {
		out.Telemetry = s.telemetry.Snapshot()
	}
	binding, err := s.hub.GetWorkspaceBinding(r.Context(), workspaceKey)
	if err != nil {
		var pe *protocol.Error
		if errors.As(err, &pe) && pe.Code == protocol.CodeNotFound {
			out.FallbackReason = "workspace_not_found"
		} else {
			out.FallbackReason = "workspace_unavailable"
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	if s.discovery == nil {
		out.FallbackReason = "discovery_unavailable"
		writeJSON(w, http.StatusOK, out)
		return
	}
	list, err := s.discovery.Discover(r.Context(), binding)
	if err != nil {
		out.FallbackReason = "discovery_unavailable"
		writeJSON(w, http.StatusOK, out)
		return
	}
	if s.telemetry != nil {
		for _, ref := range list.Sessions {
			snapshot, ok := s.telemetry.SnapshotForSession(r.Context(), ref.Provider, ref.SessionID)
			if !ok || (snapshot.Status != protocol.TelemetryStatusOK && snapshot.Status != protocol.TelemetryStatusStale) {
				continue
			}
			out.Scope = protocol.TelemetryScopeWorkspace
			out.FallbackReason = ""
			out.Telemetry = []protocol.SessionTelemetry{snapshot}
			writeJSON(w, http.StatusOK, out)
			return
		}
	}
	out.FallbackReason = "no_workspace_session_telemetry"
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
	if s.externalSync != nil && cmd.Action == protocol.CommandBindSession &&
		resp.Status == protocol.StatusOK {
		missionID, slot := cmd.MissionID, cmd.Slot
		go func() {
			bgCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			_, _ = s.externalSync.SyncMissionNow(bgCtx, missionID, slot)
			s.broadcast()
		}()
	}
}

// handleMissionSyncExternal lets a paired client immediately pull the latest
// completed external reply of every bound role without waiting for the poll.
func (s *Server) handleMissionSyncExternal(w http.ResponseWriter, r *http.Request, _ protocol.DeviceView) {
	missionID := strings.TrimSpace(r.PathValue("id"))
	if !protocol.IsSafeRef(missionID, 128) {
		writeProtocolError(w, protocol.E(protocol.CodeInvalidArgument, "mission_id is invalid"))
		return
	}
	synced := 0
	if s.externalSync != nil {
		n, err := s.externalSync.SyncMissionNow(r.Context(), missionID, "")
		if err != nil {
			writeProtocolError(w, err)
			return
		}
		synced = n
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "synced": synced})
	s.broadcast()
}

func (s *Server) handleStop(w http.ResponseWriter, r *http.Request, device protocol.DeviceView) {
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
	// Stop is idempotent per (device, msg_id): a retried request after Rearm
	// returns the original receipt instead of stopping the new generation.
	ctrl, err := s.hub.StopCommand(r.Context(), device.ID, req.MsgID, req.Reason)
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
