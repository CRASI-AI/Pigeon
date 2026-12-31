package adapter

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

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

type attachmentResolver interface {
	ResolveAttachmentArtifacts(ctx context.Context, missionID string, ids []string) ([]protocol.ImageAttachment, error)
}

// siblingContextProvider is the optional Hub capability that supplies bounded
// recent conclusions from other roles in the same mission. Narrow fake Hubs
// are not required to implement it.
type siblingContextProvider interface {
	RecentSiblingContext(ctx context.Context, missionID, excludeSlot string) (string, error)
}

// runningWorkspaceSessionFinder is the optional Hub capability that detects an
// external session already running in the same workspace. Narrow fake Hubs are
// not required to implement it.
type runningWorkspaceSessionFinder interface {
	ListRunningWorkspaceSessions(ctx context.Context, workspaceKey, excludeMissionID, excludeSlot string) ([]protocol.RunningWorkspaceSession, error)
}

func imageExtension(mediaType string) string {
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/heic":
		return ".heic"
	default:
		return ""
	}
}

func materializeAttachmentDir(items []protocol.ImageAttachment) (string, []string, error) {
	dir, err := os.MkdirTemp("", "pigeon-attachments-*")
	if err != nil {
		return "", nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		_ = os.RemoveAll(dir)
		return "", nil, err
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.RemoveAll(dir)
		}
	}()
	paths := make([]string, 0, len(items))
	for index, item := range items {
		ext := imageExtension(item.MediaType)
		if ext == "" || len(item.Data) == 0 {
			return "", nil, errors.New("invalid image attachment")
		}
		path := filepath.Join(dir, fmt.Sprintf("attachment-%d%s", index+1, ext))
		if err := os.WriteFile(path, item.Data, 0o400); err != nil {
			return "", nil, err
		}
		if err := os.Chmod(path, 0o400); err != nil {
			return "", nil, err
		}
		paths = append(paths, path)
	}
	keep = true
	return dir, paths, nil
}

// HookRegistrar is implemented by core.Hub. Attach is a no-op returning false
// for simpler fake Hubs used by focused adapter tests.
type HookRegistrar interface {
	SetDispatchHook(func(protocol.DispatchJob))
	SetStopHook(func())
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

	dispatchFinishedHook func(missionID, slot, nativeRef string, committed bool)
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
	switch value := strings.ToLower(strings.TrimSpace(kind)); value {
	case "dsf":
		return "dsh"
	case "m4":
		return "mcode"
	case "antigravity":
		return "agy"
	default:
		return value
	}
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
	hooks.SetStopHook(m.CancelAll)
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
	m.mu.Lock()
	handles := make([]*runHandle, 0, len(m.runs))
	for _, handle := range m.runs {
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

func (m *Manager) execute(ctx context.Context, handle *runHandle, job protocol.DispatchJob) {
	// HandleDispatch already validated the permission tier and arbitrated
	// conflicts while registering the placeholder.
	permission, _ := validPermissionTier(job.Permission)
	runner, registered := m.runner(job.ProviderKind)
	if !registered {
		m.reportFailure(job, "", "ENGINE_NOT_READY", unsupportedEngineMessage(job.ProviderKind))
		return
	}
	binding, err := m.hub.GetWorkspaceBinding(ctx, job.WorkspaceKey)
	if err != nil {
		m.reportFailure(job, "", "WORKSPACE_UNBOUND", "工作区尚未绑定目录，请先完成项目工作区绑定")
		return
	}
	if info, statErr := os.Stat(binding.PrimaryPath); statErr != nil || !info.IsDir() {
		m.reportFailure(job, "", "WORKSPACE_UNAVAILABLE", "工作区主目录当前不可访问，请重新核对绑定")
		return
	}
	if permission == PermissionWorkspace || permission == PermissionElevatedOnce {
		if finder, ok := m.hub.(runningWorkspaceSessionFinder); ok {
			runningSessions, findErr := finder.ListRunningWorkspaceSessions(ctx,
				job.WorkspaceKey, job.MissionID, job.Slot)
			if findErr != nil {
				code, detail := protocolFailure(findErr, "WORKSPACE_STATUS_UNAVAILABLE",
					"无法确认工作区是否存在其他运行中的会话，写任务未执行")
				m.reportFailure(job, "", code, detail)
				return
			}
			for _, running := range runningSessions {
				if m.isManagedReadOnly(running.MissionID, running.Slot) {
					continue
				}
				name := strings.TrimSpace(running.DisplayName)
				if name == "" {
					name = strings.TrimSpace(running.Slot)
				}
				if name == "" {
					name = "其他角色"
				}
				m.reportFailure(job, "", protocol.CodeLeaseBusy,
					fmt.Sprintf("角色「%s」正在该工作区运行，请待其空闲后再派发写任务", name))
				return
			}
		}
	}
	var attachmentDir string
	var attachmentPaths []string
	if len(job.AttachmentIDs) > 0 {
		resolver, ok := m.hub.(attachmentResolver)
		if !ok {
			m.reportFailure(job, "", "ATTACHMENT_UNSUPPORTED", "当前执行环境无法读取附图")
			return
		}
		images, resolveErr := resolver.ResolveAttachmentArtifacts(ctx, job.MissionID, job.AttachmentIDs)
		if resolveErr != nil {
			code, detail := protocolFailure(resolveErr, "ATTACHMENT_INVALID", "附图不可用或不属于当前群")
			m.reportFailure(job, "", code, detail)
			return
		}
		var materializeErr error
		attachmentDir, attachmentPaths, materializeErr = materializeAttachmentDir(images)
		if materializeErr != nil {
			m.reportFailure(job, "", "ATTACHMENT_UNAVAILABLE", "无法准备附图文件")
			return
		}
		defer func() { _ = os.RemoveAll(attachmentDir) }()
	}
	execSession, err := m.hub.BeginExecution(ctx, job)
	if err != nil {
		code, detail := protocolFailure(err, "RUN_START_FAILED", "无法创建执行会话")
		m.reportFailure(job, "", code, detail)
		return
	}
	defer func() {
		finishCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = m.hub.FinishExecution(finishCtx, protocol.ExecutionFinish{SessionID: execSession.SessionID})
	}()
	handle.mu.Lock()
	// The execution session is now durable; cancellation callbacks continue to
	// use handle.ctrl and do not need the session id.
	handle.mu.Unlock()
	sink := &runSink{
		manager: m, hub: m.hub, job: job, session: execSession, handle: handle,
		progressInterval: m.options.ProgressEvery,
	}
	defer func() { handle.setReportCommitted(sink.reportCommitted()) }()
	var lease *protocol.WorkspaceLease
	if permission == PermissionWorkspace || permission == PermissionElevatedOnce {
		acquired, acquireErr := m.hub.AcquireWorkspaceLease(ctx, job.WorkspaceKey,
			execSession.SessionID, execSession.TurnID, m.options.LeaseTTL.Milliseconds())
		if acquireErr != nil {
			code, detail := protocolFailure(acquireErr, "LEASE_BUSY", "工作区已有执行中的写任务，请稍后重试")
			if code == protocol.CodeLeaseBusy {
				detail = "工作区已有执行中的写任务，请稍后重试"
			}
			sink.OnFailed(code, detail)
			return
		}
		lease = &acquired
		renewCtx, renewCancel := context.WithCancel(ctx)
		renewDone := make(chan struct{})
		// Stop renewals and wait for the goroutine to exit before releasing
		// with the original fence. Releasing first would race an in-flight
		// renewal and could leak the lease after a fence change.
		defer func() {
			renewCancel()
			<-renewDone
			releaseCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = m.hub.ReleaseWorkspaceLease(releaseCtx, job.WorkspaceKey,
				execSession.SessionID, execSession.TurnID, lease.Fence)
		}()
		interval := m.options.LeaseTTL / 3
		if interval < 20*time.Millisecond {
			interval = 20 * time.Millisecond
		}
		go func() {
			defer close(renewDone)
			m.renewLease(renewCtx, handle, job, execSession, lease.Fence, interval)
		}()
	}
	sink.announceProgress(managerStartupProgressText)
	prompt := job.Prompt
	if provider, ok := m.hub.(siblingContextProvider); ok {
		if summary, summaryErr := provider.RecentSiblingContext(ctx, job.MissionID, job.Slot); summaryErr == nil {
			if trimmed := strings.TrimSpace(summary); trimmed != "" {
				prompt = siblingContextHeader + trimmed + currentInstructionHeader + prompt
			}
		}
	}
	spec := DispatchSpec{
		MissionID: job.MissionID, RunID: job.RunID, OperationID: job.OperationID,
		SessionID: execSession.SessionID, Slot: job.Slot, ProviderKind: job.ProviderKind,
		WorkspaceKey: job.WorkspaceKey, PrimaryPath: binding.PrimaryPath,
		ExtraPaths:    append([]string(nil), binding.ExtraPaths...),
		ProviderHints: cloneHints(binding.ProviderHints), Permission: permission,
		Prompt: prompt, NativeSessionID: job.NativeSessionID,
		ProxyURL: strings.TrimSpace(m.options.AgyProxyURL),
		Model:    strings.TrimSpace(job.Model), ReasoningEffort: strings.TrimSpace(job.ReasoningEffort),
		AttachmentPaths: append([]string(nil), attachmentPaths...), AttachmentDir: attachmentDir,
	}
	outcome, runErr := runSafely(ctx, runner, spec, sink)
	if outcome.SessionID != "" {
		sink.persistSessionRef(outcome.SessionID)
	}
	if !sink.isTerminal() {
		if code, detail := handle.failure(); code != "" {
			sink.OnFailed(code, detail)
		} else if runErr != nil {
			if ctx.Err() != nil {
				sink.OnFailed("CANCELLED", "执行已取消")
			} else {
				sink.OnFailed("RUN_FAILED", summaryFailureMessage(runErr))
			}
		} else {
			summary := strings.TrimSpace(outcome.Summary)
			if summary == "" {
				summary = "执行完成（未返回文本答复）"
			}
			sink.OnDone(summary)
		}
	}
	if sink.terminalReported() {
		if reason, blocked := detectSandboxBlockReason(permission, runErr, sink.terminalSummary()); blocked {
			if proposer, ok := m.hub.(EscalationProposer); ok {
				nativeRef := handle.nativeRefValue()
				if nativeRef == "" {
					nativeRef = job.NativeSessionID
				}
				proposal := protocol.ElevatedRetryProposal{
					MissionID: job.MissionID, RunID: job.RunID, OperationID: job.OperationID,
					Slot: job.Slot, ProviderKind: job.ProviderKind, WorkspaceKey: job.WorkspaceKey,
					Prompt: job.Prompt, NativeSessionID: nativeRef,
					ObjectiveRef: job.ObjectiveRef, Model: job.Model,
					ReasoningEffort: job.ReasoningEffort,
					AttachmentIDs:   append([]string(nil), job.AttachmentIDs...),
					Reason:          reason,
				}
				proposalCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				_, _ = proposer.ProposeElevatedRetryGate(proposalCtx, proposal)
				cancel()
			}
		}
	}
}

func sandboxContainsAny(text string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}

// detectSandboxBlockReason recognizes high-precision filesystem sandbox or
// cross-directory permission denial signals. Elevated runs are never escalated
// again, and ordinary compile errors, failed tests, or syntax errors stay
// untouched. The returned reason is a short, sanitized Chinese explanation.
func detectSandboxBlockReason(permission PermissionTier, runErr error, summary string) (string, bool) {
	if permission != PermissionReadOnly && permission != PermissionWorkspace {
		return "", false
	}
	parts := make([]string, 0, 2)
	if text := strings.TrimSpace(summary); text != "" {
		parts = append(parts, text)
	}
	if runErr != nil {
		if text := strings.TrimSpace(runErr.Error()); text != "" {
			parts = append(parts, text)
		}
	}
	if len(parts) == 0 {
		return "", false
	}
	text := strings.ToLower(strings.Join(parts, "\n"))
	reason := ""
	switch {
	case strings.Contains(text, "read-only file system"):
		reason = "文件系统处于只读状态，写入被拒绝"
	case sandboxContainsAny(text, "outside the workspace", "outside workspace", "超出工作区"):
		reason = "目标路径超出当前工作区，写入被沙箱拦截"
	case strings.Contains(text, "operation not permitted"):
		reason = "系统权限禁止了本次写入或替换操作"
	case strings.Contains(text, "user denied permission") ||
		sandboxContainsAny(text, "权限被拒绝", "拒绝权限"):
		reason = "系统或用户拒绝了当前写入权限"
	case sandboxContainsAny(text, "not allowed to write", "无权写入",
		"无法写入 /applications", "无法写入/applications", "需要单次提权", "需要提权"):
		reason = "当前权限无法写入目标位置，需要单次提权"
	case strings.Contains(text, "permission denied") &&
		sandboxContainsAny(text, "write", "/applications", "sandbox", "install", "replace", "copy"):
		reason = "系统权限或沙箱拒绝了本次写入操作"
	case sandboxContainsAny(text, "文件系统沙箱", "沙箱阻塞", "沙箱限制", "受沙箱"):
		reason = "执行受文件系统沙箱限制，写入被拦截"
	case strings.Contains(text, "sandbox") &&
		sandboxContainsAny(text, "blocked", "denied", "restrict", "prevent", "read-only", "cannot"):
		reason = "执行受文件系统沙箱限制，写入被拦截"
	}
	if reason == "" {
		return "", false
	}
	if utf8.RuneCountInString(reason) > 160 {
		reason = string([]rune(reason)[:160])
	}
	return reason, true
}

// activeConflictLocked reports whether another registered execution conflicts
// with job. Callers must hold m.mu and must call it before registering job's
// own placeholder.
func (m *Manager) activeConflictLocked(currentKey string, job protocol.DispatchJob, permission PermissionTier) (string, string) {
	for key, other := range m.runs {
		if key == currentKey || other == nil {
			continue
		}
		if other.job.MissionID == job.MissionID && other.job.Slot == job.Slot {
			return protocol.CodeSessionBusy, "该角色正在执行上一条任务，请等待完成后再派发"
		}
		if permission != PermissionWorkspace && permission != PermissionElevatedOnce {
			continue
		}
		otherPermission, ok := validPermissionTier(other.job.Permission)
		if !ok || (otherPermission != PermissionWorkspace && otherPermission != PermissionElevatedOnce) {
			continue
		}
		if other.job.WorkspaceKey == job.WorkspaceKey {
			return protocol.CodeLeaseBusy, "工作区已有执行中的写任务，请稍后重试"
		}
	}
	return "", ""
}

func cloneHints(hints map[string]string) map[string]string {
	if len(hints) == 0 {
		return map[string]string{}
	}
	out := make(map[string]string, len(hints))
	for key, value := range hints {
		out[key] = value
	}
	return out
}

func runSafely(ctx context.Context, runner Runner, spec DispatchSpec, sink EventSink) (outcome RunOutcome, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("runner panic: %v", recovered)
			outcome = RunOutcome{}
		}
	}()
	return runner.Run(ctx, spec, sink)
}

func summaryFailureMessage(err error) string {
	if err == nil {
		return "执行失败"
	}
	message := strings.TrimSpace(err.Error())
	if message == "" {
		return "执行失败"
	}
	return truncateRunes(message, 400)
}

func protocolFailure(err error, fallbackCode, fallbackMessage string) (string, string) {
	var pe *protocol.Error
	if errors.As(err, &pe) && pe != nil {
		code := strings.TrimSpace(pe.Code)
		if code == "" {
			code = fallbackCode
		}
		message := strings.TrimSpace(pe.Message)
		if message == "" {
			message = fallbackMessage
		}
		return code, message
	}
	return fallbackCode, fallbackMessage
}

func unsupportedEngineMessage(kind string) string {
	normalized := normalizeProviderKind(kind)
	display := normalized
	switch normalized {
	case "dsh":
		display = "DSF"
	case "mcode":
		display = "MiniMax"
	case "codex":
		display = "Codex"
	case "agy":
		display = "Antigravity"
	case "":
		return "尚未配置执行引擎，请先为角色绑定引擎"
	default:
		display = strings.TrimSpace(kind)
	}
	switch normalized {
	case "dsh", "mcode":
		return fmt.Sprintf("%s 执行器尚未接入：该引擎将在 Wave 4b-2 接入执行器", display)
	default:
		return fmt.Sprintf("%s 执行器尚未接入，请先检查角色引擎配置", display)
	}
}

func (m *Manager) renewLease(
	ctx context.Context, handle *runHandle, job protocol.DispatchJob,
	session protocol.ExecutionSession, fence int64, interval time.Duration,
) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, err := m.hub.RenewWorkspaceLease(ctx, job.WorkspaceKey,
				session.SessionID, session.TurnID, fence, m.options.LeaseTTL.Milliseconds())
			if err != nil {
				code, detail := protocolFailure(err, "LEASE_LOST", "工作区写租约续约失败，任务已取消")
				if code == protocol.CodeLeaseStale || code == protocol.CodeLeaseExpired ||
					code == protocol.CodeStopped {
					detail = "工作区写租约已失效，任务已取消"
				}
				handle.setFailure(code, detail)
				handle.ctrl.stop()
				return
			}
		}
	}
}

func (m *Manager) reportFailure(job protocol.DispatchJob, sessionID, code, detail string) {
	ctx, cancel := context.WithTimeout(context.Background(), defaultReportTimeout)
	defer cancel()
	_ = m.hub.ReportExecutionFailed(ctx, protocol.RunFailedReport{
		MissionID: job.MissionID, RunID: job.RunID, OperationID: job.OperationID,
		SessionID: sessionID, AuthorID: job.Slot, Code: code, Message: detail,
	})
}

// --- Per-run sink ----------------------------------------------------------

type runSink struct {
	manager *Manager
	hub     Hub
	job     protocol.DispatchJob
	session protocol.ExecutionSession
	handle  *runHandle

	progressInterval     time.Duration
	mu                   sync.Mutex
	terminal             bool
	terminalText         string
	terminalCommitted    bool
	finalAnswerCommitted bool
	artifactIDs          []string
	lastProgress         time.Time
	lastProgressText     string
	nativeRef            string
}

func (s *runSink) isTerminal() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.terminal
}

func (s *runSink) finishTerminal() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.terminal {
		return false
	}
	s.terminal = true
	return true
}

func (s *runSink) terminalSummary() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.terminalText
}

func (s *runSink) setTerminalText(text string) {
	s.mu.Lock()
	s.terminalText = text
	s.mu.Unlock()
}

func (s *runSink) markTerminalCommitted() {
	s.mu.Lock()
	s.terminalCommitted = true
	s.mu.Unlock()
}

func (s *runSink) markFinalAnswerCommitted() {
	s.mu.Lock()
	s.finalAnswerCommitted = true
	s.mu.Unlock()
}

// terminalReported reports whether any terminal report (final answer or
// failure) was persisted. Escalation detection relies on this so a stored
// failure report can still propose an elevated retry.
func (s *runSink) terminalReported() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.terminalCommitted
}

// reportCommitted reports whether the final answer itself was committed.
func (s *runSink) reportCommitted() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.finalAnswerCommitted
}

func (s *runSink) authorID() string {
	if strings.TrimSpace(s.job.Slot) != "" {
		return s.job.Slot
	}
	return "external-runner"
}

func (s *runSink) persistSessionRef(nativeID string) {
	nativeID = strings.TrimSpace(nativeID)
	if nativeID == "" || len(nativeID) > 256 {
		return
	}
	s.mu.Lock()
	if s.nativeRef == nativeID {
		s.mu.Unlock()
		return
	}
	s.nativeRef = nativeID
	s.mu.Unlock()
	s.handle.setNativeRef(nativeID)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = s.hub.SetExecutionSessionNativeRef(ctx, s.session.SessionID, nativeID)
}

func (s *runSink) OnSessionRef(nativeID string) {
	if s.isTerminal() {
		return
	}
	s.persistSessionRef(nativeID)
}

func (s *runSink) OnProgress(summary string) {
	s.emitProgress(summary, true)
}

func (s *runSink) announceProgress(summary string) {
	s.emitProgress(summary, false)
}

func (s *runSink) emitProgress(summary string, throttle bool) {
	text := strings.TrimSpace(summary)
	if text == "" {
		return
	}
	now := s.manager.now()
	s.mu.Lock()
	if s.terminal {
		s.mu.Unlock()
		return
	}
	if text == s.lastProgressText {
		s.mu.Unlock()
		return
	}
	if throttle && !s.lastProgress.IsZero() && now.Sub(s.lastProgress) < s.progressInterval {
		s.mu.Unlock()
		return
	}
	s.lastProgressText = text
	if throttle {
		s.lastProgress = now
	} else {
		s.lastProgress = time.Time{}
	}
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), defaultReportTimeout)
	defer cancel()
	_ = s.hub.ReportExecutionProgress(ctx, protocol.RunProgressReport{
		MissionID: s.job.MissionID, RunID: s.job.RunID, SessionID: s.session.SessionID,
		AuthorID: s.authorID(), Phase: "执行", Text: truncateRunes(text, 1800),
	})
}

func (s *runSink) OnArtifact(name, mediaType string, data []byte) {
	if len(data) == 0 || s.isTerminal() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), defaultReportTimeout)
	defer cancel()
	id, err := s.hub.StoreExecutionArtifact(ctx, protocol.RunArtifactInput{
		MissionID: s.job.MissionID, RunID: s.job.RunID, SessionID: s.session.SessionID,
		AuthorID: s.authorID(), Name: name, MediaType: mediaType, Data: data,
	})
	if err != nil || id == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.artifactIDs {
		if existing == id {
			return
		}
	}
	s.artifactIDs = append(s.artifactIDs, id)
}

func (s *runSink) OnDone(summary string) {
	if !s.finishTerminal() {
		return
	}
	summary = strings.TrimSpace(summary)
	if summary == "" {
		summary = "执行完成（未返回文本答复）"
	}
	originalSummary := summary
	s.mu.Lock()
	ids := append([]string(nil), s.artifactIDs...)
	s.mu.Unlock()
	if len([]byte(summary)) > maxChatSummaryBytes {
		artifactStored := false
		ctx, cancel := context.WithTimeout(context.Background(), defaultReportTimeout)
		id, err := s.hub.StoreExecutionArtifact(ctx, protocol.RunArtifactInput{
			MissionID: s.job.MissionID, RunID: s.job.RunID, SessionID: s.session.SessionID,
			AuthorID: s.authorID(), Name: executionOutputArtifactName,
			MediaType: "text/markdown", Data: []byte(summary),
		})
		cancel()
		if err == nil && id != "" {
			duplicate := false
			for _, existing := range ids {
				if existing == id {
					duplicate = true
					break
				}
			}
			if !duplicate {
				ids = append(ids, id)
			}
			artifactStored = true
		}
		note := "\n…全文见只读产物卡"
		if !artifactStored {
			note = "\n…输出过长，未能生成只读产物卡"
		}
		keep := maxChatSummaryBytes - len([]byte(note))
		if keep < 0 {
			keep = 0
		}
		summary = truncateUTF8Bytes(summary, keep) + note
	}
	s.setTerminalText(originalSummary)
	ctx, cancel := context.WithTimeout(context.Background(), defaultReportTimeout)
	defer cancel()
	if err := s.hub.ReportExecutionDone(ctx, protocol.RunDoneReport{
		MissionID: s.job.MissionID, RunID: s.job.RunID, OperationID: s.job.OperationID,
		SessionID: s.session.SessionID, AuthorID: s.authorID(), Summary: summary,
		ArtifactIDs: ids,
	}); err != nil {
		// The final answer did not land. Never open proposal cards for an
		// execution whose result the group never received.
		return
	}
	s.markTerminalCommitted()
	s.markFinalAnswerCommitted()
	// Extract from the full original answer, not the chat-bounded summary:
	// a long execution can end with a proposal block that would otherwise be
	// cut off by the 128 KiB chat limit.
	for _, proposal := range ExtractDispatchProposals(originalSummary) {
		proposal.MissionID = s.job.MissionID
		proposal.RunID = s.job.RunID
		proposal.SourceSessionID = s.session.SessionID
		proposal.SourceSlot = s.job.Slot
		proposalCtx, proposalCancel := context.WithTimeout(context.Background(), defaultReportTimeout)
		// A rejected proposal must stay quiet and must never undo the final
		// reply that was already committed above.
		_, _ = s.hub.ProposeHandoffDispatch(proposalCtx, proposal)
		proposalCancel()
	}
}

func (s *runSink) OnFailed(code, message string) {
	if !s.finishTerminal() {
		return
	}
	if overrideCode, overrideDetail := s.handle.failure(); overrideCode != "" &&
		(code == "CANCELLED" || code == "" || code == "RUN_FAILED") {
		code, message = overrideCode, overrideDetail
	}
	if strings.TrimSpace(code) == "" {
		code = "RUN_FAILED"
	}
	if strings.TrimSpace(message) == "" {
		message = "执行器未提供具体失败原因"
	}
	s.mu.Lock()
	ids := append([]string(nil), s.artifactIDs...)
	s.mu.Unlock()
	detail := strings.TrimSpace(message)
	if len(ids) > 0 {
		detail += fmt.Sprintf("（已生成 %d 个产物卡）", len(ids))
	}
	s.setTerminalText(detail)
	ctx, cancel := context.WithTimeout(context.Background(), defaultReportTimeout)
	defer cancel()
	if err := s.hub.ReportExecutionFailed(ctx, protocol.RunFailedReport{
		MissionID: s.job.MissionID, RunID: s.job.RunID, OperationID: s.job.OperationID,
		SessionID: s.session.SessionID, AuthorID: s.authorID(),
		Code: code, Message: truncateRunes(detail, 600),
	}); err == nil {
		s.markTerminalCommitted()
	}
}

func truncateUTF8Bytes(value string, max int) string {
	if max <= 0 || len(value) <= max {
		return value
	}
	value = value[:max]
	for len(value) > 0 && !utf8.ValidString(value) {
		value = value[:len(value)-1]
	}
	return value
}
