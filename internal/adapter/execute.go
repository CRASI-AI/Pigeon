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
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"pigeon/internal/engine"
	"pigeon/internal/protocol"
)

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
			blockingSessions := func(sessions []protocol.RunningWorkspaceSession) []protocol.RunningWorkspaceSession {
				blocking := make([]protocol.RunningWorkspaceSession, 0, len(sessions))
				for _, running := range sessions {
					// Read-only runs owned by this manager never block a write
					// dispatch and must not be handed to the refresh path.
					if m.isManagedReadOnly(running.MissionID, running.Slot) {
						continue
					}
					blocking = append(blocking, running)
				}
				return blocking
			}
			blocking := blockingSessions(runningSessions)
			if len(blocking) > 0 {
				if refresher := m.workspaceRefresher(); refresher != nil {
					// A running row listed by the Hub may be stale after an
					// external session finished. Ask the observer to apply one
					// ordinary poll decision (baseline/dedupe/ownership gates
					// preserved), then re-check the authoritative list once.
					// Refresh errors are best-effort: they never turn the seat
					// idle, so the second list still decides admission.
					for _, running := range blocking {
						_ = refresher.RefreshBindingNow(ctx, running.MissionID, running.Slot)
					}
					runningSessions, findErr = finder.ListRunningWorkspaceSessions(ctx,
						job.WorkspaceKey, job.MissionID, job.Slot)
					if findErr != nil {
						code, detail := protocolFailure(findErr, "WORKSPACE_STATUS_UNAVAILABLE",
							"无法确认工作区是否存在其他运行中的会话，写任务未执行")
						m.reportFailure(job, "", code, detail)
						return
					}
					blocking = blockingSessions(runningSessions)
				}
				if len(blocking) > 0 {
					m.reportFailure(job, "", protocol.CodeLeaseBusy,
						runningWorkspaceSessionBusyDetail(blocking[0], job))
					return
				}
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
	// The durable execution session is authoritative for the control epoch
	// once it exists; legacy Hubs that return zero keep the dispatch epoch.
	if execSession.Epoch != 0 {
		handle.setEpoch(execSession.Epoch)
	}
	defer func() {
		finishCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = m.hub.FinishExecution(finishCtx, protocol.ExecutionFinish{
			SessionID:   execSession.SessionID,
			OperationID: job.OperationID,
			TurnID:      execSession.TurnID,
		})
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
	if normalized == "" {
		return "尚未配置执行引擎，请先为角色绑定引擎"
	}
	display := strings.TrimSpace(kind)
	if spec, ok := engine.Lookup(normalized); ok {
		display = spec.DisplayName
	}
	return fmt.Sprintf("%s 执行器尚未接入，请先检查角色引擎配置", display)
}

func runningWorkspaceSessionBusyDetail(running protocol.RunningWorkspaceSession, job protocol.DispatchJob) string {
	name := strings.TrimSpace(running.DisplayName)
	if name == "" {
		name = strings.TrimSpace(running.Slot)
	}
	if name == "" {
		name = "其他角色"
	}
	if running.MissionID != job.MissionID && strings.TrimSpace(running.MissionTitle) != "" {
		return fmt.Sprintf("角色「%s」（议题「%s」）正在该工作区运行，请待其空闲或解绑后再派发写任务",
			name, strings.TrimSpace(running.MissionTitle))
	}
	return fmt.Sprintf("角色「%s」正在该工作区运行，请待其空闲后再派发写任务", name)
}
