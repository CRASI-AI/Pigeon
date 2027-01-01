// Lock-order contract (package adapter):
//   - Manager.mu guards runners, runs, draining, onDrained,
//     dispatchFinishedHook and workspaceSessionRefresher.
//   - runHandle.mu guards failCode, failDetail and nativeRef.
//   - runSink.mu guards sink-local state.
//   - Never nest these locks; hold at most one at a time.
//   - Never hold any of these locks across a Hub call.
//   - runSink's s.mu is released before any Hub or handle call.

package adapter

import (
	"context"
	"time"

	"pigeon/internal/protocol"
)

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
