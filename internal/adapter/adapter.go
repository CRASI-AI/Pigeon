// Package adapter contains the unified external-CLI execution boundary. It
// never imports core or storage, never writes Harness global configuration and
// never mutates the process environment. Every child runs in its own process
// group and receives only explicitly constructed environment slices.
package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	noProxyValue = "localhost,127.0.0.1,::1,*.local"
	killGrace    = 5 * time.Second
	maxStderr    = 32 << 10
)

// PermissionTier is the single execution permission vocabulary shared by the
// control plane and every registered runner.
type PermissionTier string

const (
	PermissionReadOnly     PermissionTier = "readonly"
	PermissionWorkspace    PermissionTier = "workspace"
	PermissionElevatedOnce PermissionTier = "elevated_once"
)

func validPermissionTier(raw string) (PermissionTier, bool) {
	switch PermissionTier(strings.ToLower(strings.TrimSpace(raw))) {
	case PermissionReadOnly:
		return PermissionReadOnly, true
	case PermissionWorkspace:
		return PermissionWorkspace, true
	case PermissionElevatedOnce:
		return PermissionElevatedOnce, true
	default:
		return "", false
	}
}

// DispatchSpec is the immutable input handed to one Runner invocation.
type DispatchSpec struct {
	MissionID       string
	RunID           string
	OperationID     string
	SessionID       string
	Slot            string
	ProviderKind    string
	WorkspaceKey    string
	PrimaryPath     string
	ExtraPaths      []string
	ProviderHints   map[string]string
	Permission      PermissionTier
	Prompt          string
	NativeSessionID string
	ProxyURL        string
	Model           string
	ReasoningEffort string
	AttachmentPaths []string
	AttachmentDir   string
}

// Capabilities lets the manager and clients reason about a registered runner
// honestly instead of assuming every CLI supports resume or extra roots.
type Capabilities struct {
	SupportsResume     bool
	SupportsStreamJSON bool
	SupportsAddDir     bool
}

// EventSink is invoked by a Runner while the child is streamed. Implementations
// must tolerate repeated progress and must treat the first terminal callback as
// authoritative.
type EventSink interface {
	OnSessionRef(nativeID string)
	OnProgress(summary string)
	OnArtifact(name, mediaType string, data []byte)
	OnDone(summary string)
	OnFailed(code, message string)
}

// RunOutcome is the short terminal result returned by a Runner.
type RunOutcome struct {
	SessionID string
	Summary   string
}

// Runner is implemented by every concrete external CLI adapter.
type Runner interface {
	ProviderKind() string
	Capabilities() Capabilities
	Run(ctx context.Context, spec DispatchSpec, sink EventSink) (RunOutcome, error)
}

// --- Child environment isolation ------------------------------------------

func environmentMap(entries []string) map[string]string {
	values := make(map[string]string, len(entries))
	for _, entry := range entries {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || key == "" {
			continue
		}
		values[key] = value
	}
	return values
}

func environmentSlice(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		out = append(out, key+"="+values[key])
	}
	return out
}

// childEnvironment always pins NO_PROXY/no_proxy. When scopeProxy is true, the
// proxy is set only from the explicit spec value; an empty value removes any
// inherited proxy keys so the agy opt-in stays deterministic.
func childEnvironment(scopeProxy bool, proxyURL string) []string {
	values := environmentMap(os.Environ())
	values["NO_PROXY"] = noProxyValue
	values["no_proxy"] = noProxyValue
	if scopeProxy {
		for _, key := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy"} {
			delete(values, key)
		}
		if trimmed := strings.TrimSpace(proxyURL); trimmed != "" {
			values["HTTP_PROXY"] = trimmed
			values["HTTPS_PROXY"] = trimmed
			values["http_proxy"] = trimmed
			values["https_proxy"] = trimmed
		}
	}
	return environmentSlice(values)
}

// --- Per-run cancellation and process-group cleanup ------------------------

type runControlKey struct{}

type runControl struct {
	mu        sync.Mutex
	cancel    context.CancelFunc
	terminate func()
	// canceled latches stop() so a startManagedCommand that races with
	// cancellation can never spawn a child after the run was stopped.
	canceled bool
}

func newRunControl(cancel context.CancelFunc) *runControl {
	return &runControl{cancel: cancel}
}

func withRunControl(ctx context.Context, ctrl *runControl) context.Context {
	return context.WithValue(ctx, runControlKey{}, ctrl)
}

func (c *runControl) setTerminate(fn func()) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.terminate = fn
	c.mu.Unlock()
}

func (c *runControl) clearTerminate(fn func()) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.terminate != nil {
		c.terminate = nil
	}
	c.mu.Unlock()
	_ = fn
}

func (c *runControl) stop() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.canceled = true
	cancel := c.cancel
	terminate := c.terminate
	c.terminate = nil
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if terminate != nil {
		terminate()
	}
}

func registerProcessTermination(ctx context.Context, fn func()) {
	ctrl, _ := ctx.Value(runControlKey{}).(*runControl)
	if ctrl != nil {
		ctrl.setTerminate(fn)
	}
}

func clearProcessTermination(ctx context.Context, fn func()) {
	ctrl, _ := ctx.Value(runControlKey{}).(*runControl)
	if ctrl != nil {
		ctrl.clearTerminate(fn)
	}
}

// limitedWriter retains only a bounded stderr prefix for diagnostics.
type limitedWriter struct {
	buf bytes.Buffer
	max int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	original := len(p)
	if w.max <= 0 {
		w.max = maxStderr
	}
	if remaining := w.max - w.buf.Len(); remaining > 0 {
		if len(p) > remaining {
			p = p[:remaining]
		}
		_, _ = w.buf.Write(p)
	}
	return original, nil
}

func (w *limitedWriter) String() string { return strings.TrimSpace(w.buf.String()) }

type managedProcess struct {
	cmd      *exec.Cmd
	pid      int
	ctx      context.Context
	stdout   io.ReadCloser
	stderr   *limitedWriter
	done     chan struct{}
	termOnce sync.Once
	waitOnce sync.Once
	waitErr  error
}

func startManagedCommand(ctx context.Context, cmd *exec.Cmd) (*managedProcess, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr := &limitedWriter{max: maxStderr}
	cmd.Stderr = stderr
	if err := ctx.Err(); err != nil {
		_ = stdout.Close()
		return nil, err
	}
	ctrl, _ := ctx.Value(runControlKey{}).(*runControl)
	var mp *managedProcess
	if ctrl != nil {
		// Single arbitration point: stop() and startManagedCommand serialize
		// on ctrl.mu. Whichever wins is authoritative: a latched stop prevents
		// cmd.Start entirely, while a started child always has its terminate
		// handle visible to a concurrent stop before the lock is released.
		ctrl.mu.Lock()
		if ctrl.canceled || ctx.Err() != nil {
			ctrl.terminate = nil
			ctrl.mu.Unlock()
			_ = stdout.Close()
			return nil, context.Canceled
		}
		if err := cmd.Start(); err != nil {
			ctrl.terminate = nil
			ctrl.mu.Unlock()
			_ = stdout.Close()
			return nil, err
		}
		pid := 0
		if cmd.Process != nil {
			pid = cmd.Process.Pid
		}
		if pid <= 0 {
			ctrl.terminate = nil
			ctrl.mu.Unlock()
			_ = stdout.Close()
			return nil, errors.New("child process did not expose a pid")
		}
		mp = &managedProcess{
			cmd: cmd, pid: pid, ctx: ctx, stdout: stdout, stderr: stderr, done: make(chan struct{}),
		}
		ctrl.terminate = mp.Terminate
		ctrl.mu.Unlock()
	} else {
		if err := cmd.Start(); err != nil {
			_ = stdout.Close()
			return nil, err
		}
		pid := 0
		if cmd.Process != nil {
			pid = cmd.Process.Pid
		}
		if pid <= 0 {
			_ = stdout.Close()
			return nil, errors.New("child process did not expose a pid")
		}
		mp = &managedProcess{
			cmd: cmd, pid: pid, ctx: ctx, stdout: stdout, stderr: stderr, done: make(chan struct{}),
		}
	}
	go func() {
		select {
		case <-ctx.Done():
			mp.Terminate()
		case <-mp.done:
		}
	}()
	return mp, nil
}

// Terminate sends SIGTERM to the child's process group immediately and starts
// a five-second fallback timer that sends SIGKILL if the group is still alive.
func (p *managedProcess) Terminate() {
	if p == nil || p.pid <= 0 {
		return
	}
	p.termOnce.Do(func() {
		_ = syscall.Kill(-p.pid, syscall.SIGTERM)
		go func() {
			timer := time.NewTimer(killGrace)
			defer timer.Stop()
			select {
			case <-p.done:
				return
			case <-timer.C:
				_ = syscall.Kill(-p.pid, syscall.SIGKILL)
			}
		}()
	})
}

func (p *managedProcess) Wait() error {
	p.waitOnce.Do(func() {
		p.waitErr = p.cmd.Wait()
		close(p.done)
		clearProcessTermination(p.ctx, p.Terminate)
	})
	return p.waitErr
}

func (p *managedProcess) stderrSummary() string {
	value := strings.Join(strings.Fields(p.stderr.String()), " ")
	if len(value) > 500 {
		value = value[:500]
	}
	return value
}

func childFailure(err error, stderr string) string {
	if stderr != "" {
		return "子进程失败：" + stderr
	}
	if err == nil {
		return "子进程异常退出"
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return fmt.Sprintf("子进程退出码 %d", exitErr.ExitCode())
	}
	return "子进程启动或等待失败"
}

func truncateRunes(value string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(value)
	if len(runes) <= max {
		return value
	}
	return string(runes[:max]) + "…"
}

func decodeObject(line []byte) (map[string]json.RawMessage, bool) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(line, &object); err != nil || len(object) == 0 {
		return nil, false
	}
	return object, true
}

func objectString(object map[string]json.RawMessage, key string) string {
	raw, ok := object[key]
	if !ok {
		return ""
	}
	var value string
	if json.Unmarshal(raw, &value) == nil {
		return strings.TrimSpace(value)
	}
	return ""
}

func objectMap(object map[string]json.RawMessage, key string) map[string]json.RawMessage {
	raw, ok := object[key]
	if !ok {
		return nil
	}
	var nested map[string]json.RawMessage
	if json.Unmarshal(raw, &nested) != nil {
		return nil
	}
	return nested
}
