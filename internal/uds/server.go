package uds

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"pigeon/internal/core"
	"pigeon/internal/protocol"
)

// Local admin operation names. They are reachable only through the 0600 UDS.
const (
	AdminCreateMission = "create-mission"
	AdminCreateRun     = "create-run"
	AdminAttachObserve = "attach-observe"
	AdminDecide        = "decide"
	AdminStop          = "stop"
	AdminRearm         = "rearm"
	AdminControl       = "control"
	AdminReport        = "report"
	AdminReload        = "reload"
)

const (
	maxRPCBody   = 2 << 20
	maxAdminBody = 1 << 20
)

// AdminResponse aliases the shared wire envelope in protocol.
type AdminResponse = protocol.AdminResponse

type Server struct {
	hub        *core.Hub
	ln         net.Listener
	httpSrv    *http.Server
	lock       *InstanceLock
	dataDir    string
	socketPath string
	logger     *log.Logger
	mu         sync.Mutex
	reload     func(context.Context) (any, error)
	closeOnce  sync.Once
	closeErr   error
}

// Listen prepares the private data directory, takes the single-instance lock,
// removes only a stale socket, binds a Unix listener, and tightens the socket
// mode to 0600. It never opens a TCP listener.
func Listen(dataDir string, hub *core.Hub, logger *log.Logger) (*Server, error) {
	if hub == nil {
		return nil, errors.New("uds: nil hub")
	}
	abs, err := PrepareDataDir(dataDir)
	if err != nil {
		return nil, err
	}
	lock, err := AcquireInstanceLock(abs)
	if err != nil {
		return nil, err
	}
	return ListenWithLock(abs, lock, hub, logger)
}

// ListenWithLock binds the UDS after the caller has already acquired the
// instance lock. Serve uses this order so a second process can never open or
// migrate SQLite before proving it is the sole Hub.
func ListenWithLock(dataDir string, lock *InstanceLock, hub *core.Hub, logger *log.Logger) (*Server, error) {
	if hub == nil || lock == nil {
		return nil, errors.New("uds: nil hub or lock")
	}
	abs := dataDir
	sock := filepath.Join(abs, SocketName)
	if st, ler := os.Lstat(sock); ler == nil {
		if st.Mode()&os.ModeSocket == 0 {
			_ = lock.Close()
			return nil, errors.New("uds: refusing to remove a non-socket at the socket path")
		}
		if rerr := os.Remove(sock); rerr != nil {
			_ = lock.Close()
			return nil, fmt.Errorf("uds: remove stale socket: %w", rerr)
		}
	} else if !errors.Is(ler, os.ErrNotExist) {
		_ = lock.Close()
		return nil, fmt.Errorf("uds: inspect socket path: %w", ler)
	}

	oldMask := syscall.Umask(0o077)
	ln, err := net.Listen("unix", sock)
	syscall.Umask(oldMask)
	if err != nil {
		_ = lock.Close()
		return nil, fmt.Errorf("uds: listen: %w", err)
	}
	if err := os.Chmod(sock, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(sock)
		_ = lock.Close()
		return nil, fmt.Errorf("uds: secure socket: %w", err)
	}
	s := &Server{
		hub: hub, ln: ln, lock: lock, dataDir: abs, socketPath: sock, logger: logger,
	}
	s.httpSrv = &http.Server{
		Handler:           http.HandlerFunc(s.handleHTTP),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	return s, nil
}

func (s *Server) SocketPath() string { return s.socketPath }
func (s *Server) DataDir() string    { return s.dataDir }

// SetReloadHandler installs the local-only graceful reload callback. It is
// reachable only through the private 0600 UDS admin endpoint.
func (s *Server) SetReloadHandler(fn func(context.Context) (any, error)) {
	s.mu.Lock()
	s.reload = fn
	s.mu.Unlock()
}

// Serve blocks until Shutdown closes the server. It always releases the
// listener, socket path, and single-instance lock on return.
func (s *Server) Serve() error {
	err := s.httpSrv.Serve(s.ln)
	_ = s.Close()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Shutdown stops accepting new requests, waits for active handlers (including
// bounded gate waits) until ctx expires, then performs idempotent cleanup.
func (s *Server) Shutdown(ctx context.Context) error {
	err := s.httpSrv.Shutdown(ctx)
	if err != nil {
		_ = s.httpSrv.Close()
	}
	_ = s.Close()
	return err
}

func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		_ = s.httpSrv.Close()
		_ = s.ln.Close()
		if st, err := os.Lstat(s.socketPath); err == nil && st.Mode()&os.ModeSocket != 0 {
			_ = os.Remove(s.socketPath)
		}
		s.closeErr = s.lock.Close()
	})
	return s.closeErr
}

func (s *Server) handleHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	switch {
	case r.URL.Path == "/v0/health" && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "v": protocol.Version})
	case r.URL.Path == "/v0/rpc":
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		s.handleRPC(w, r)
	case strings.HasPrefix(r.URL.Path, "/v0/admin/"):
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		s.handleAdmin(w, r, strings.TrimPrefix(r.URL.Path, "/v0/admin/"))
	default:
		http.NotFound(w, r)
	}
}

func readBody(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, error) {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	return io.ReadAll(r.Body)
}

func bearerToken(header string) string {
	const prefix = "Bearer "
	if !strings.HasPrefix(header, prefix) {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(header, prefix))
}

func (s *Server) handleRPC(w http.ResponseWriter, r *http.Request) {
	body, err := readBody(w, r, maxRPCBody)
	if err != nil {
		writeJSON(w, http.StatusOK, protocol.NewErrorReceipt("", "", protocol.CodeInvalidArgument, "request body is unreadable or too large", false))
		return
	}
	var rpc protocol.RPCRequest
	if pe := protocol.StrictDecode(body, &rpc); pe != nil {
		writeJSON(w, http.StatusOK, protocol.NewErrorReceipt("", "", pe.Code, pe.Message, pe.Retryable))
		return
	}
	if !protocol.ValidTool(rpc.Tool) || len(rpc.Arguments) == 0 {
		writeJSON(w, http.StatusOK, protocol.NewErrorReceipt("", "", protocol.CodeInvalidArgument, "tool and arguments are required", false))
		return
	}
	receipt := s.hub.Call(r.Context(), bearerToken(r.Header.Get("Authorization")), rpc.Tool, rpc.Arguments)
	writeJSON(w, http.StatusOK, receipt)
}

func decodeAdminBody(body []byte, dst any) *protocol.Error {
	if len(bytes.TrimSpace(body)) == 0 {
		body = []byte("{}")
	}
	return protocol.StrictDecode(body, dst)
}

func adminError(err error) *protocol.Error {
	var pe *protocol.Error
	if errors.As(err, &pe) {
		return pe
	}
	return protocol.E(protocol.CodeInternal, "local admin operation failed")
}

func (s *Server) adminErrorResponse(w http.ResponseWriter, op string, err error) {
	pe := adminError(err)
	if pe.Code == protocol.CodeInternal && s.logger != nil {
		s.logger.Printf("admin %s: %v", op, err)
	}
	writeJSON(w, http.StatusOK, AdminResponse{OK: false, Error: pe})
}

func (s *Server) adminOK(w http.ResponseWriter, result any) {
	b, err := json.Marshal(result)
	if err != nil {
		s.adminErrorResponse(w, "encode", err)
		return
	}
	writeJSON(w, http.StatusOK, AdminResponse{OK: true, Result: b})
}

func (s *Server) handleAdmin(w http.ResponseWriter, r *http.Request, op string) {
	body, err := readBody(w, r, maxAdminBody)
	if err != nil {
		writeJSON(w, http.StatusOK, AdminResponse{OK: false, Error: protocol.E(protocol.CodeInvalidArgument, "request body is unreadable or too large")})
		return
	}
	switch op {
	case AdminCreateMission:
		var in core.CreateMissionInput
		if pe := decodeAdminBody(body, &in); pe != nil {
			writeJSON(w, http.StatusOK, AdminResponse{OK: false, Error: pe})
			return
		}
		out, err := s.hub.CreateMission(r.Context(), in)
		if err != nil {
			s.adminErrorResponse(w, op, err)
			return
		}
		s.adminOK(w, out)
	case AdminCreateRun:
		var in core.CreateRunInput
		if pe := decodeAdminBody(body, &in); pe != nil {
			writeJSON(w, http.StatusOK, AdminResponse{OK: false, Error: pe})
			return
		}
		out, err := s.hub.CreateRun(r.Context(), in)
		if err != nil {
			s.adminErrorResponse(w, op, err)
			return
		}
		s.adminOK(w, out)
	case AdminAttachObserve:
		var in core.AttachObserveInput
		if pe := decodeAdminBody(body, &in); pe != nil {
			writeJSON(w, http.StatusOK, AdminResponse{OK: false, Error: pe})
			return
		}
		out, err := s.hub.AttachObserve(r.Context(), in)
		if err != nil {
			s.adminErrorResponse(w, op, err)
			return
		}
		s.adminOK(w, out)
	case AdminDecide:
		var in core.DecideInput
		if pe := decodeAdminBody(body, &in); pe != nil {
			writeJSON(w, http.StatusOK, AdminResponse{OK: false, Error: pe})
			return
		}
		out, err := s.hub.Decide(r.Context(), in)
		if err != nil {
			s.adminErrorResponse(w, op, err)
			return
		}
		s.adminOK(w, out)
	case AdminStop:
		var in struct {
			Reason string `json:"reason,omitempty"`
		}
		if pe := decodeAdminBody(body, &in); pe != nil {
			writeJSON(w, http.StatusOK, AdminResponse{OK: false, Error: pe})
			return
		}
		out, err := s.hub.Stop(r.Context(), in.Reason)
		if err != nil {
			s.adminErrorResponse(w, op, err)
			return
		}
		s.adminOK(w, out)
	case AdminRearm:
		var in struct {
			ExpectedEpoch int64 `json:"expected_epoch"`
		}
		if pe := decodeAdminBody(body, &in); pe != nil {
			writeJSON(w, http.StatusOK, AdminResponse{OK: false, Error: pe})
			return
		}
		out, err := s.hub.Rearm(r.Context(), in.ExpectedEpoch)
		if err != nil {
			s.adminErrorResponse(w, op, err)
			return
		}
		s.adminOK(w, out)
	case AdminControl:
		var in struct{}
		if pe := decodeAdminBody(body, &in); pe != nil {
			writeJSON(w, http.StatusOK, AdminResponse{OK: false, Error: pe})
			return
		}
		out, err := s.hub.ControlState(r.Context())
		if err != nil {
			s.adminErrorResponse(w, op, err)
			return
		}
		s.adminOK(w, out)
	case AdminReport:
		var in core.AdminReportInput
		if pe := decodeAdminBody(body, &in); pe != nil {
			writeJSON(w, http.StatusOK, AdminResponse{OK: false, Error: pe})
			return
		}
		out, err := s.hub.AdminReport(r.Context(), in)
		if err != nil {
			s.adminErrorResponse(w, op, err)
			return
		}
		s.adminOK(w, out)
	case AdminReload:
		var in struct{}
		if pe := decodeAdminBody(body, &in); pe != nil {
			writeJSON(w, http.StatusOK, AdminResponse{OK: false, Error: pe})
			return
		}
		s.mu.Lock()
		fn := s.reload
		s.mu.Unlock()
		if fn == nil {
			s.adminErrorResponse(w, op, protocol.E(protocol.CodeUnavailable, "reload is not configured"))
			return
		}
		out, err := fn(r.Context())
		if err != nil {
			s.adminErrorResponse(w, op, err)
			return
		}
		s.adminOK(w, out)
	default:
		http.NotFound(w, r)
	}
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
