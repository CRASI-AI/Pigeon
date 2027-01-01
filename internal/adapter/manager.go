// Lock-order contract (package adapter):
//   - Manager.mu guards runners, runs, draining, onDrained and
//     dispatchFinishedHook and workspaceSessionRefresher.
//   - runHandle.mu guards failCode, failDetail and nativeRef.
//   - runSink.mu guards sink-local state.
//   - Never nest these locks; hold at most one at a time.
//   - Never hold any of these locks across a Hub call.
//   - runSink's s.mu is released before any Hub or handle call.

package adapter

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"pigeon/internal/engine"
	"pigeon/internal/protocol"
)

const (
	defaultManagerLeaseTTL      = 30 * time.Second
	defaultManagerProgressEvery = 1500 * time.Millisecond
	defaultReportTimeout        = 10 * time.Second
	maxChatSummaryBytes         = 128 << 10
	executionOutputArtifactName = "execution-output.md"
	managerStartupProgressText  = "正在思考并处理中…"
	siblingContextHeader        = "【同议题其他角色近期动态（只读参考）】\n"
	currentInstructionHeader    = "\n\n【当前新指令】\n"
)

// Hub is the neutral execution bridge implemented structurally by core.Hub.
// Keeping it as an interface prevents an adapter -> core import cycle.
type Hub interface {
	GetWorkspaceBinding(ctx context.Context, key string) (protocol.WorkspaceBinding, error)
	BeginExecution(ctx context.Context, job protocol.DispatchJob) (protocol.ExecutionSession, error)
	SetExecutionSessionNativeRef(ctx context.Context, sessionID, nativeRef string) error
	FinishExecution(ctx context.Context, finish protocol.ExecutionFinish) error
	AcquireWorkspaceLease(ctx context.Context, workspaceKey, sessionID, turnID string, ttlMS int64) (protocol.WorkspaceLease, error)
	RenewWorkspaceLease(ctx context.Context, workspaceKey, sessionID, turnID string, expectedFence int64, ttlMS int64) (protocol.WorkspaceLease, error)
	ReleaseWorkspaceLease(ctx context.Context, workspaceKey, sessionID, turnID string, fence int64) error
	ReportExecutionProgress(ctx context.Context, report protocol.RunProgressReport) error
	ReportExecutionDone(ctx context.Context, report protocol.RunDoneReport) error
	ReportExecutionFailed(ctx context.Context, report protocol.RunFailedReport) error
	StoreExecutionArtifact(ctx context.Context, in protocol.RunArtifactInput) (string, error)
	ProposeHandoffDispatch(ctx context.Context, proposal protocol.HandoffDispatchProposal) (string, error)
}

// EscalationProposer is the optional Hub capability used after a read-only or
// workspace execution is blocked by the sandbox or filesystem permissions.
// Narrow test Hubs are not required to implement it.
type EscalationProposer interface {
	ProposeElevatedRetryGate(ctx context.Context, req protocol.ElevatedRetryProposal) (string, error)
}

// workspaceSessionRefresher is the optional observer capability used to force
// a fresh poll-decision read of an external session before a write dispatch is
// rejected as blocked by a running workspace session. Narrow fakes are not
// required to implement it.
type workspaceSessionRefresher interface {
	RefreshBindingNow(ctx context.Context, missionID, slot string) error
}

// HookRegistrar is implemented by core.Hub. Attach is a no-op returning false
// for simpler fake Hubs used by focused adapter tests.
type HookRegistrar interface {
	SetDispatchHook(func(protocol.DispatchJob))
	SetStopHook(func(int64))
	SetMissionEndedHook(func(string))
}

type ManagerOptions struct {
	LeaseTTL      time.Duration
	ProgressEvery time.Duration
	AgyProxyURL   string
	Now           func() time.Time
}

type runHandle struct {
	job       protocol.DispatchJob
	missionID string
	ctrl      *runControl
	done      chan struct{}

	mu         sync.Mutex
	failCode   string
	failDetail string
	nativeRef  string

	finalCommitted atomic.Bool
	// epoch is the control generation the execution belongs to. It starts as
	// the dispatch epoch and follows the durable ExecutionSession.Epoch once
	// BeginExecution returns. Zero means legacy/unstarted and is treated as
	// cancelable by any non-negative stop boundary.
	epoch atomic.Int64
}

func (h *runHandle) setEpoch(epoch int64) {
	if h == nil {
		return
	}
	h.epoch.Store(epoch)
}

func (h *runHandle) epochValue() int64 {
	if h == nil {
		return 0
	}
	return h.epoch.Load()
}

func (h *runHandle) setFailure(code, detail string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.failCode == "" {
		h.failCode = code
		h.failDetail = detail
	}
}

func (h *runHandle) failure() (string, string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.failCode, h.failDetail
}

func (h *runHandle) setNativeRef(nativeRef string) {
	h.mu.Lock()
	h.nativeRef = nativeRef
	h.mu.Unlock()
}

func (h *runHandle) nativeRefValue() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.nativeRef
}

// setReportCommitted records whether the run truly committed its final answer
// so the dispatch-finished callback (fired from the goroutine defer) can read
// it without racing the run sink.
func (h *runHandle) setReportCommitted(committed bool) {
	h.finalCommitted.Store(committed)
}

func (h *runHandle) reportCommitted() bool {
	return h.finalCommitted.Load()
}

// Manager owns the runner registry and all active background executions.
type Manager struct {
	hub     Hub
	options ManagerOptions
	now     func() time.Time

	mu      sync.Mutex
	runners map[string]Runner
	runs    map[string]*runHandle

	draining  bool
	onDrained func()

	dispatchFinishedHook      func(missionID, slot, nativeRef string, committed bool)
	workspaceSessionRefresher workspaceSessionRefresher
}

func NewManager(hub Hub, opts ManagerOptions) *Manager {
	if opts.LeaseTTL <= 0 {
		opts.LeaseTTL = defaultManagerLeaseTTL
	}
	if opts.LeaseTTL > 5*time.Minute {
		opts.LeaseTTL = 5 * time.Minute
	}
	if opts.ProgressEvery <= 0 {
		opts.ProgressEvery = defaultManagerProgressEvery
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &Manager{
		hub: hub, options: opts, now: now,
		runners: make(map[string]Runner), runs: make(map[string]*runHandle),
	}
}

func normalizeProviderKind(kind string) string {
	return engine.Normalize(kind)
}

// Register makes one runner available for dispatch. Registering the same
// provider kind replaces the previous runner; in-flight runs keep their own.
func (m *Manager) Register(runner Runner) {
	if runner == nil {
		return
	}
	kind := normalizeProviderKind(runner.ProviderKind())
	if kind == "" {
		return
	}
	m.mu.Lock()
	m.runners[kind] = runner
	m.mu.Unlock()
}

func (m *Manager) runner(kind string) (Runner, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	runner, ok := m.runners[normalizeProviderKind(kind)]
	return runner, ok
}

// Attach installs the manager's neutral callbacks into the Hub. It returns
// false when the supplied Hub does not expose hook registration (useful for
// narrow adapter tests).
func (m *Manager) Attach() bool {
	hooks, ok := m.hub.(HookRegistrar)
	if !ok {
		return false
	}
	hooks.SetDispatchHook(m.HandleDispatch)
	hooks.SetStopHook(m.CancelStoppedEpochs)
	hooks.SetMissionEndedHook(m.CancelMission)
	return true
}

// Bind is an explicit alias for Attach kept for composition readability.
func (m *Manager) Bind() bool { return m.Attach() }

func (m *Manager) activeKey(job protocol.DispatchJob) string {
	if strings.TrimSpace(job.OperationID) != "" {
		return job.OperationID
	}
	return job.MissionID + "/" + job.RunID + "/" + job.Slot
}

// SetDispatchFinishedHook installs an optional completion callback. It runs
// synchronously after the execution's final report attempt and before the run
// disappears from HasActiveDispatch, so a read-only observer can advance its
// watermark without racing the completion window. committed is true only when
// the final answer was actually committed to the mission chat. Passing nil
// removes the hook.
func (m *Manager) SetDispatchFinishedHook(fn func(missionID, slot, nativeRef string, committed bool)) {
	m.mu.Lock()
	m.dispatchFinishedHook = fn
	m.mu.Unlock()
}

// SetWorkspaceSessionRefresher installs the optional synchronous observer
// refresh used by write-dispatch admission. It is set after the observer is
// constructed (the observer itself depends on this manager as its dispatch
// gate). Passing nil removes the refresher and restores the legacy single-list
// admission check.
func (m *Manager) SetWorkspaceSessionRefresher(refresher workspaceSessionRefresher) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.workspaceSessionRefresher = refresher
	m.mu.Unlock()
}

// workspaceRefresher takes the injected refresher under Manager.mu. Callers
// must release the lock before invoking it so the observer can freely list
// bindings and call the Hub without nesting Manager.mu across a Hub call.
func (m *Manager) workspaceRefresher() workspaceSessionRefresher {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	refresher := m.workspaceSessionRefresher
	m.mu.Unlock()
	return refresher
}

// RequestDrain asks the manager to stop accepting new executions and run
// onDrained once all in-flight executions have finished. Repeated calls are
// idempotent and never schedule the callback twice.
func (m *Manager) RequestDrain(onDrained func()) (activeRuns int, alreadyScheduled bool) {
	if onDrained == nil {
		onDrained = func() {}
	}
	m.mu.Lock()
	if m.draining {
		activeRuns = len(m.runs)
		m.mu.Unlock()
		return activeRuns, true
	}
	m.draining = true
	activeRuns = len(m.runs)
	if activeRuns == 0 {
		m.mu.Unlock()
		go onDrained()
		return 0, false
	}
	m.onDrained = onDrained
	m.mu.Unlock()
	return activeRuns, false
}

// HasActiveDispatch reports whether Pigeon currently owns a background
// execution for this mission seat. It is safe for concurrent use.
func (m *Manager) HasActiveDispatch(missionID, slot string) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, handle := range m.runs {
		if handle.job.MissionID == missionID && handle.job.Slot == slot {
			return true
		}
	}
	return false
}

// isManagedReadOnly reports whether the manager currently owns an active
// execution for this mission seat and every such execution is read-only.
func (m *Manager) isManagedReadOnly(missionID, slot string) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	found := false
	for _, handle := range m.runs {
		if handle.job.MissionID != missionID || handle.job.Slot != slot {
			continue
		}
		permission, ok := validPermissionTier(handle.job.Permission)
		if !ok || permission != PermissionReadOnly {
			return false
		}
		found = true
	}
	return found
}

func (m *Manager) fireDispatchFinished(missionID, slot, nativeRef string, committed bool) {
	m.mu.Lock()
	fn := m.dispatchFinishedHook
	m.mu.Unlock()
	if fn == nil {
		return
	}
	defer func() { _ = recover() }()
	fn(missionID, slot, nativeRef, committed)
}

// HandleDispatch starts one background execution. It is safe to install as
// the Hub's dispatch hook; it returns immediately.
func (m *Manager) HandleDispatch(job protocol.DispatchJob) {
	key := m.activeKey(job)
	m.mu.Lock()
	if m.draining {
		m.mu.Unlock()
		m.reportFailure(job, "", "RELOADING", "服务正在准备热重启，请几秒后重试")
		m.fireDispatchFinished(job.MissionID, job.Slot, job.NativeSessionID, false)
		return
	}
	if _, exists := m.runs[key]; exists {
		m.mu.Unlock()
		return
	}
	permission, ok := validPermissionTier(job.Permission)
	if !ok {
		m.mu.Unlock()
		m.reportFailure(job, "", "INVALID_PERMISSION", "权限档位无效，任务未执行")
		m.fireDispatchFinished(job.MissionID, job.Slot, job.NativeSessionID, false)
		return
	}
	// Draining, operation dedupe, conflict detection and placeholder
	// registration all happen in this one critical section. A rejected job is
	// never registered, so two concurrent writers can no longer reject each
	// other after both placeholders became visible.
	if code, detail := m.activeConflictLocked(key, job, permission); code != "" {
		m.mu.Unlock()
		m.reportFailure(job, "", code, detail)
		m.fireDispatchFinished(job.MissionID, job.Slot, job.NativeSessionID, false)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	ctrl := newRunControl(cancel)
	handle := &runHandle{
		job: job, missionID: job.MissionID, ctrl: ctrl, done: make(chan struct{}),
	}
	handle.setEpoch(job.Epoch)
	m.runs[key] = handle
	m.mu.Unlock()
	go func() {
		defer close(handle.done)
		defer func() {
			nativeRef := handle.nativeRefValue()
			if nativeRef == "" {
				nativeRef = job.NativeSessionID
			}
			m.fireDispatchFinished(job.MissionID, job.Slot, nativeRef, handle.reportCommitted())
			m.mu.Lock()
			if m.runs[key] == handle {
				delete(m.runs, key)
			}
			var drained func()
			if m.draining && len(m.runs) == 0 && m.onDrained != nil {
				drained = m.onDrained
				m.onDrained = nil
			}
			m.mu.Unlock()
			if drained != nil {
				go drained()
			}
			cancel()
		}()
		m.execute(withRunControl(ctx, ctrl), handle, job)
	}()
}

func (m *Manager) CancelAll() {
	m.CancelStoppedEpochs(-1)
}

// CancelStoppedEpochs cancels every in-flight run invalidated by a committed
// stop. A negative maxEpoch means the durable stop boundary is unknown
// (fail-closed) and cancels all runs. Runs whose epoch is still zero (not yet
// started or legacy) are treated as old enough to cancel; newer epochs are
// left untouched.
func (m *Manager) CancelStoppedEpochs(maxEpoch int64) {
	if m == nil {
		return
	}
	m.mu.Lock()
	handles := make([]*runHandle, 0, len(m.runs))
	for _, handle := range m.runs {
		if handle == nil {
			continue
		}
		epoch := handle.epochValue()
		if maxEpoch >= 0 && epoch != 0 && epoch > maxEpoch {
			continue
		}
		handles = append(handles, handle)
	}
	m.mu.Unlock()
	for _, handle := range handles {
		handle.ctrl.stop()
	}
}

func (m *Manager) CancelMission(missionID string) {
	if strings.TrimSpace(missionID) == "" {
		return
	}
	m.mu.Lock()
	handles := make([]*runHandle, 0)
	for _, handle := range m.runs {
		if handle.missionID == missionID {
			handles = append(handles, handle)
		}
	}
	m.mu.Unlock()
	for _, handle := range handles {
		handle.ctrl.stop()
	}
}
