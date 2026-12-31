// Execution hooks (B1): committed dispatch, global stop, and mission-ended
// callbacks.
//
// Pure structural move from internal/core/gates.go (Wave 7c): behavior, SQL,
// error codes, and lock usage are unchanged.
//
// The baseline package limits const block stays with this first block unchanged.
//
// Concurrency and transaction contract:
//   - commands.go:99 h.cmdMu serializes the workspace/dispatch/approval command
//     paths; command handlers in this file assume the caller already holds it
//     and never re-acquire it.
//   - Every *Tx helper requires the caller's single h.st.Write transaction; it
//     never starts, commits, or retries a transaction on its own.
//   - No lock or transaction boundary changed during this split.

package core

import (
	"strings"

	"pigeon/internal/protocol"
)

const (
	maxDispatchPromptBytes = 32 << 10
	maxWorkspaceExtraPaths = 32
	maxWorkspaceHints      = 16
	maxExecutionReplyBytes = 128 << 10
	defaultWorkspacePerm   = protocol.WorkspacePermissionReadOnly
)

// DispatchHook receives one committed dispatch job that is ready to leave the
// Hub. StopHook cancels in-flight jobs after a global stop. maxEpoch is the
// highest execution epoch invalidated by that stop; a negative value means the
// stop could not be persisted and every in-flight job must be cancelled
// (fail-closed). MissionEndedHook cancels jobs for one archived or deleted
// mission.
type DispatchHook = func(protocol.DispatchJob)
type StopHook = func(maxEpoch int64)
type MissionEndedHook = func(missionID string)

func (h *Hub) SetDispatchHook(fn DispatchHook) {
	h.dispatchHookMu.Lock()
	h.dispatchHook = fn
	h.dispatchHookMu.Unlock()
}

func (h *Hub) SetStopHook(fn StopHook) {
	h.stopHookMu.Lock()
	h.stopHook = fn
	h.stopHookMu.Unlock()
}

func (h *Hub) SetMissionEndedHook(fn MissionEndedHook) {
	h.missionEndedMu.Lock()
	h.missionEndedHook = fn
	h.missionEndedMu.Unlock()
}

func (h *Hub) hasDispatchHook() bool {
	h.dispatchHookMu.Lock()
	defer h.dispatchHookMu.Unlock()
	return h.dispatchHook != nil
}

func (h *Hub) fireDispatch(job protocol.DispatchJob) {
	if strings.TrimSpace(job.Prompt) == "" {
		return
	}
	h.dispatchHookMu.Lock()
	fn := h.dispatchHook
	h.dispatchHookMu.Unlock()
	if fn == nil {
		return
	}
	go func() {
		defer func() { _ = recover() }()
		fn(job)
	}()
}

func (h *Hub) fireStopHook(maxEpoch int64) {
	h.stopHookMu.Lock()
	fn := h.stopHook
	h.stopHookMu.Unlock()
	if fn == nil {
		return
	}
	defer func() { _ = recover() }()
	fn(maxEpoch)
}

func (h *Hub) fireMissionEnded(missionID string) {
	if missionID == "" {
		return
	}
	h.missionEndedMu.Lock()
	fn := h.missionEndedHook
	h.missionEndedMu.Unlock()
	if fn == nil {
		return
	}
	go func() {
		defer func() { _ = recover() }()
		fn(missionID)
	}()
}
