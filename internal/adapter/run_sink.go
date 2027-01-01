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
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"pigeon/internal/protocol"
)

const (
	finalReportFailureCode      = "FINAL_REPORT_FAILED"
	maxReportFailureReasonRunes = 200
)

// reportFailureSecretPattern redacts the common credential shapes that an
// underlying persistence error might echo back before the cause is surfaced in
// a chat failure report.
var reportFailureSecretPattern = regexp.MustCompile(
	`(?i)\b(password|passwd|token|secret|api[_-]?key|authorization)\b\s*[:=]\s*(?:bearer\s+)?\S+`,
)

// sanitizedReportReason turns a lower-level persistence error into a short,
// single-line, credential-redacted cause for a failed report message.
func sanitizedReportReason(err error) string {
	if err == nil {
		return "未知原因"
	}
	value := strings.Join(strings.Fields(err.Error()), " ")
	value = reportFailureSecretPattern.ReplaceAllString(value, "${1}=<已脱敏>")
	value = strings.TrimSpace(value)
	if value == "" {
		return "未知原因"
	}
	return truncateRunes(value, maxReportFailureReasonRunes)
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
	doneCtx, doneCancel := context.WithTimeout(context.Background(), defaultReportTimeout)
	err := s.hub.ReportExecutionDone(doneCtx, protocol.RunDoneReport{
		MissionID: s.job.MissionID, RunID: s.job.RunID, OperationID: s.job.OperationID,
		SessionID: s.session.SessionID, TurnID: s.session.TurnID,
		AuthorID: s.authorID(), Summary: summary,
		ArtifactIDs: ids, Truncated: len([]byte(originalSummary)) > maxChatSummaryBytes,
	})
	doneCancel()
	if err != nil {
		// The final answer did not land. Never open proposal cards for an
		// execution whose result the group never received, and never let the
		// terminal state disappear silently: report the failure with the same
		// operation/session/turn identity. If that report is rejected too
		// (stale stop/rearm), no message is committed and the observer can
		// still publish the native reply.
		s.reportFinalFailure(err)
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

// reportFinalFailure persists a failed terminal report after ReportExecutionDone
// itself failed. Only a stored failure report marks the sink terminal-reported.
func (s *runSink) reportFinalFailure(cause error) {
	detail := "最终答复写入失败：" + sanitizedReportReason(cause)
	ctx, cancel := context.WithTimeout(context.Background(), defaultReportTimeout)
	defer cancel()
	if err := s.hub.ReportExecutionFailed(ctx, protocol.RunFailedReport{
		MissionID: s.job.MissionID, RunID: s.job.RunID, OperationID: s.job.OperationID,
		SessionID: s.session.SessionID, TurnID: s.session.TurnID, AuthorID: s.authorID(),
		Code: finalReportFailureCode, Message: truncateRunes(detail, 600),
	}); err == nil {
		s.markTerminalCommitted()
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
		SessionID: s.session.SessionID, TurnID: s.session.TurnID, AuthorID: s.authorID(),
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
