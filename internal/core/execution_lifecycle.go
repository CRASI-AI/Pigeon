// Non-engine execution lifecycle (B8), progress/done/failed reporting (B10),
// and artifact persistence (B11).
//
// Pure structural move from internal/core/gates.go (Wave 7c): behavior, SQL,
// error codes, and lock usage are unchanged.
//
// updateDispatchOperationTx, finishExecutionSessionTx, and
// storeExecutionMessageDoneTx are the *Tx helpers owned by this file; each
// requires the caller's single h.st.Write transaction.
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
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

// --- Non-engine execution reporting ---------------------------------------

func executionActorID(missionID, slot string) string {
	actor := "runner:" + slot + ":" + missionID
	if len(actor) <= 128 {
		return actor
	}
	sum := sha256.Sum256([]byte(missionID))
	return "runner:" + slot + ":" + hex.EncodeToString(sum[:12])
}

func validateExecutionScope(ctx context.Context, q *store.Queries, missionID, runID string) (store.ControlState, store.Mission, error) {
	ctrl, err := q.GetControl(ctx)
	if err != nil {
		return store.ControlState{}, store.Mission{}, protocol.E(protocol.CodeUnavailable, "control state unavailable")
	}
	if ctrl.Stopped {
		return store.ControlState{}, store.Mission{}, protocol.E(protocol.CodeStopped, "hub is stopped")
	}
	m, err := q.GetMission(ctx, missionID)
	if errors.Is(err, store.ErrNotFound) {
		return store.ControlState{}, store.Mission{}, protocol.E(protocol.CodeNotFound, "mission not found")
	}
	if err != nil {
		return store.ControlState{}, store.Mission{}, err
	}
	if m.State == "archived" {
		return store.ControlState{}, store.Mission{}, protocol.E(protocol.CodeDenied, "mission is archived")
	}
	if runID != "" {
		run, re := q.GetRun(ctx, runID)
		if errors.Is(re, store.ErrNotFound) || (re == nil && run.MissionID != missionID) {
			return store.ControlState{}, store.Mission{}, protocol.E(protocol.CodeNotFound, "run not found for mission")
		}
		if re != nil {
			return store.ControlState{}, store.Mission{}, re
		}
	}
	return ctrl, m, nil
}

func updateDispatchOperationTx(ctx context.Context, q *store.Queries, operationID, state string, result any, now int64) error {
	if operationID == "" {
		return nil
	}
	op, err := q.GetOperationByID(ctx, operationID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	op.State = state
	op.Rev++
	op.UpdatedAt = now
	if result != nil {
		op.ResultJSON = string(marshalRaw(result))
	}
	return q.SaveOperation(ctx, op)
}

func finishExecutionSessionTx(ctx context.Context, q *store.Queries, sessionID, state string, now int64) (store.Session, bool, error) {
	if sessionID == "" {
		return store.Session{}, false, nil
	}
	sess, err := q.GetSession(ctx, sessionID)
	if errors.Is(err, store.ErrNotFound) {
		return store.Session{}, false, nil
	}
	if err != nil {
		return store.Session{}, false, err
	}
	if state == "" {
		state = "idle"
	}
	sess.ActiveTurnID = ""
	sess.State = state
	sess.Rev++
	sess.UpdatedAt = now
	if err := q.SaveSession(ctx, sess); err != nil {
		return store.Session{}, false, err
	}
	return sess, true, nil
}

// BeginExecution creates or reactivates one session generation for a
// background job and marks it running.
func (h *Hub) BeginExecution(ctx context.Context, job protocol.DispatchJob) (protocol.ExecutionSession, error) {
	if !protocol.IsSafeRef(job.MissionID, 128) || !protocol.IsSafeRef(job.RunID, 128) ||
		!localSlotRE.MatchString(job.Slot) || !protocol.ValidWorkspaceKey(job.WorkspaceKey) {
		return protocol.ExecutionSession{}, protocol.E(protocol.CodeInvalidArgument, "execution job identity is invalid")
	}
	if job.NativeSessionID != "" && !protocol.IsSafeRef(job.NativeSessionID, 256) {
		return protocol.ExecutionSession{}, protocol.E(protocol.CodeInvalidArgument, "native session reference is invalid")
	}
	actor := executionActorID(job.MissionID, job.Slot)
	var out protocol.ExecutionSession
	err := h.st.Write(ctx, func(q *store.Queries) error {
		ctrl, m, err := validateExecutionScope(ctx, q, job.MissionID, job.RunID)
		if err != nil {
			return err
		}
		if strings.TrimSpace(job.OperationID) == "" {
			return protocol.E(protocol.CodeInvalidArgument, "execution job operation id is required")
		}
		op, opErr := q.GetOperationByID(ctx, job.OperationID)
		if errors.Is(opErr, store.ErrNotFound) {
			return protocol.E(protocol.CodeStaleEpoch, "dispatch operation is not available")
		}
		if opErr != nil {
			return opErr
		}
		// A delayed dispatch hook may run after Stop/Rearm. Only the original
		// persisted operation's epoch can authorize execution; a fresh
		// operation on the same run (for example an elevated retry) stays legal.
		if op.Epoch != ctrl.Epoch {
			return protocol.E(protocol.CodeStaleEpoch, "dispatch operation epoch is stale")
		}
		if _, err := q.GetWorkspaceBinding(ctx, job.WorkspaceKey); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return protocol.E(protocol.CodeInvalidArgument, "workspace binding is not configured")
			}
			return err
		}
		turnID, err := idOrError("trn")
		if err != nil {
			return err
		}
		now := h.nowMS()
		permission := strings.ToLower(strings.TrimSpace(job.Permission))
		if permission == "workspace" || permission == "elevated_once" {
			lease, leaseErr := q.GetLease(ctx, job.WorkspaceKey)
			if leaseErr != nil && !errors.Is(leaseErr, store.ErrNotFound) {
				return leaseErr
			}
			if leaseErr == nil && lease.State == "active" && lease.ExpiresAt > now {
				return protocol.E(protocol.CodeLeaseBusy, "workspace already has a live writer")
			}
		}
		if err := q.DeactivateSlotSessions(ctx, m.ID, job.Slot, now); err != nil {
			return err
		}
		var sess store.Session
		if job.NativeSessionID != "" {
			existing, ge := q.GetSessionByActorNative(ctx, actor, job.NativeSessionID)
			if ge == nil {
				sess = existing
				sess.Active = true
				sess.ActorID = actor
				sess.BindingRef = job.WorkspaceKey
				sess.State = "running"
				sess.RunID = job.RunID
				sess.ActiveTurnID = turnID
				sess.Rev++
				sess.UpdatedAt = now
				if err := q.SaveSession(ctx, sess); err != nil {
					return err
				}
			} else if !errors.Is(ge, store.ErrNotFound) {
				return ge
			}
		}
		if sess.ID == "" {
			generation, err := q.NextSessionGeneration(ctx, m.ID, job.Slot)
			if err != nil {
				return err
			}
			sessionID, err := idOrError("ses")
			if err != nil {
				return err
			}
			sess = store.Session{
				ID: sessionID, MissionID: m.ID, Slot: job.Slot, Generation: generation,
				Active: true, ActorID: actor, BindingRef: job.WorkspaceKey,
				NativeRef: job.NativeSessionID, State: "running", RunID: job.RunID,
				ActiveTurnID: turnID, Rev: 1, UpdatedAt: now,
			}
			if err := q.InsertSession(ctx, sess); err != nil {
				return err
			}
		}
		if err := q.AppendEvent(ctx, &store.Event{
			MissionID: m.ID, Kind: "session.attached", EntityRef: sess.ID, EntityRev: sess.Rev,
			OpID: job.OperationID,
			ProjectionJSON: string(marshalRaw(map[string]any{
				"session_id": sess.ID, "mission_id": m.ID, "slot": job.Slot,
				"generation": sess.Generation, "turn_id": turnID, "run_id": job.RunID,
				"state": "running",
			})), At: now,
		}); err != nil {
			return err
		}
		if err := updateDispatchOperationTx(ctx, q, job.OperationID, "running",
			map[string]any{"state": "running", "run_id": job.RunID, "session_id": sess.ID}, now); err != nil {
			return err
		}
		out = protocol.ExecutionSession{
			SessionID: sess.ID, TurnID: turnID, Generation: sess.Generation,
			ActorID: actor, RunID: job.RunID,
		}
		return nil
	})
	if err != nil {
		return protocol.ExecutionSession{}, err
	}
	h.notify.Broadcast()
	return out, nil
}

// SetExecutionSessionNativeRef persists the native session identifier emitted
// by an external runner so a later dispatch can resume it.
func (h *Hub) SetExecutionSessionNativeRef(ctx context.Context, sessionID, nativeRef string) error {
	if !protocol.IsSafeRef(sessionID, 128) || !protocol.IsSafeRef(nativeRef, 256) {
		return protocol.E(protocol.CodeInvalidArgument, "session_id and native_ref are required")
	}
	err := h.st.Write(ctx, func(q *store.Queries) error {
		sess, err := q.GetSession(ctx, sessionID)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.E(protocol.CodeNotFound, "session not found")
		}
		if err != nil {
			return err
		}
		if sess.NativeRef == nativeRef {
			return nil
		}
		if other, oe := q.GetSessionByActorNative(ctx, sess.ActorID, nativeRef); oe == nil && other.ID != sess.ID {
			return protocol.E(protocol.CodeIDConflict, "native session reference is already attached")
		} else if oe != nil && !errors.Is(oe, store.ErrNotFound) {
			return oe
		}
		now := h.nowMS()
		sess.NativeRef = nativeRef
		sess.Rev++
		sess.UpdatedAt = now
		if err := q.SaveSession(ctx, sess); err != nil {
			return err
		}
		return q.AppendEvent(ctx, &store.Event{
			MissionID: sess.MissionID, Kind: "session.updated", EntityRef: sess.ID, EntityRev: sess.Rev,
			ProjectionJSON: string(marshalRaw(map[string]any{
				"session_id": sess.ID, "state": sess.State, "rev": sess.Rev,
			})), At: now,
		})
	})
	if err != nil {
		return err
	}
	h.notify.Broadcast()
	return nil
}

// FinishExecution releases the active logical turn while keeping the session
// row available as a resumable, idle generation.
func (h *Hub) FinishExecution(ctx context.Context, finish protocol.ExecutionFinish) error {
	if !protocol.IsSafeRef(finish.SessionID, 128) {
		return protocol.E(protocol.CodeInvalidArgument, "session_id is invalid")
	}
	err := h.st.Write(ctx, func(q *store.Queries) error {
		now := h.nowMS()
		sess, ok, err := finishExecutionSessionTx(ctx, q, finish.SessionID, finish.State, now)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		return q.AppendEvent(ctx, &store.Event{
			MissionID: sess.MissionID, Kind: "session.updated", EntityRef: sess.ID, EntityRev: sess.Rev,
			ProjectionJSON: string(marshalRaw(map[string]any{
				"session_id": sess.ID, "state": sess.State, "rev": sess.Rev,
			})), At: now,
		})
	})
	if err == nil {
		h.notify.Broadcast()
	}
	return err
}

// --- Progress, done and failed reports (B10) -------------------------------

func (h *Hub) ReportExecutionProgress(ctx context.Context, report protocol.RunProgressReport) error {
	if !protocol.IsSafeRef(report.MissionID, 128) || !protocol.IsSafeRef(report.RunID, 128) ||
		strings.TrimSpace(report.Text) == "" {
		return protocol.E(protocol.CodeInvalidArgument, "progress report identity and text are required")
	}
	text := truncatedUTF8(strings.TrimSpace(report.Text), 8000)
	phase := strings.TrimSpace(report.Phase)
	if phase == "" {
		phase = "执行"
	}
	author := report.AuthorID
	if author == "" {
		author = "external-runner"
	}
	var event *store.Event
	err := h.st.Write(ctx, func(q *store.Queries) error {
		_, m, err := validateExecutionScope(ctx, q, report.MissionID, report.RunID)
		if err != nil {
			return err
		}
		now := h.nowMS()
		msgID, err := idOrError("msg")
		if err != nil {
			return err
		}
		opID, err := idOrError("op")
		if err != nil {
			return err
		}
		body := map[string]any{"kind": "progress", "phase": phase, "text": text}
		if err := q.InsertMessage(ctx, store.Message{
			ID: msgID, MissionID: m.ID, RunID: report.RunID, SessionID: report.SessionID,
			AuthorID: author, Kind: "report.progress", BodyJSON: string(marshalRaw(body)),
			OpID: opID, CreatedAt: now,
		}); err != nil {
			return err
		}
		evt := &store.Event{
			MissionID: m.ID, Kind: "message.appended", EntityRef: msgID, EntityRev: 1, OpID: opID,
			ProjectionJSON: string(marshalRaw(map[string]any{"message_id": msgID, "kind": "report.progress"})),
			At:             now,
		}
		if err := q.AppendEvent(ctx, evt); err != nil {
			return err
		}
		event = evt
		return nil
	})
	if err != nil {
		return err
	}
	_ = event
	h.notify.Broadcast()
	return nil
}

func (h *Hub) storeExecutionMessageDoneTx(
	ctx context.Context, q *store.Queries, m store.Mission, runID, sessionID, operationID,
	author, outcome string, artifactIDs []string, outcomeStatus, origin string, truncated bool, now int64,
) (*store.Event, error) {
	msgID, err := idOrError("msg")
	if err != nil {
		return nil, err
	}
	opID, err := idOrError("op")
	if err != nil {
		return nil, err
	}
	body := protocol.ReportDone{
		Kind: "done", Outcome: outcome, ArtifactIDs: artifactIDs,
		OutcomeStatus: outcomeStatus, Origin: origin, Truncated: truncated,
	}
	if err := q.InsertMessage(ctx, store.Message{
		ID: msgID, MissionID: m.ID, RunID: runID, SessionID: sessionID, AuthorID: author,
		Kind: "report.done", BodyJSON: string(marshalRaw(body)), OpID: opID, CreatedAt: now,
	}); err != nil {
		return nil, err
	}
	evt := &store.Event{
		MissionID: m.ID, Kind: "message.appended", EntityRef: msgID, EntityRev: 1, OpID: opID,
		ProjectionJSON: string(marshalRaw(map[string]any{"message_id": msgID, "kind": "report.done"})),
		At:             now,
	}
	if err := q.AppendEvent(ctx, evt); err != nil {
		return nil, err
	}
	if _, _, err := finishExecutionSessionTx(ctx, q, sessionID, "idle", now); err != nil {
		return nil, err
	}
	if err := updateDispatchOperationTx(ctx, q, operationID, "completed", map[string]any{
		"state": "completed", "run_id": runID, "summary": truncatedUTF8(outcome, 512),
		"artifact_ids": artifactIDs,
	}, now); err != nil {
		return nil, err
	}
	return evt, nil
}

func (h *Hub) ReportExecutionDone(ctx context.Context, report protocol.RunDoneReport) error {
	if !protocol.IsSafeRef(report.MissionID, 128) || !protocol.IsSafeRef(report.RunID, 128) ||
		strings.TrimSpace(report.Summary) == "" {
		return protocol.E(protocol.CodeInvalidArgument, "done report identity and summary are required")
	}
	trimmedSummary := strings.TrimSpace(report.Summary)
	truncated := report.Truncated || len([]byte(trimmedSummary)) > maxExecutionReplyBytes
	summary := truncatedUTF8(trimmedSummary, maxExecutionReplyBytes)
	author := report.AuthorID
	if author == "" {
		author = "external-runner"
	}
	var evt *store.Event
	err := h.st.Write(ctx, func(q *store.Queries) error {
		_, m, err := validateExecutionScope(ctx, q, report.MissionID, report.RunID)
		if err != nil {
			return err
		}
		for _, id := range report.ArtifactIDs {
			artifact, ae := q.GetArtifact(ctx, id)
			if errors.Is(ae, store.ErrNotFound) || (ae == nil && artifact.MissionID != m.ID) {
				return protocol.E(protocol.CodeNotFound, "done references an artifact outside this mission")
			}
			if ae != nil {
				return ae
			}
		}
		now := h.nowMS()
		e, err := h.storeExecutionMessageDoneTx(ctx, q, m, report.RunID, report.SessionID,
			report.OperationID, author, summary, report.ArtifactIDs,
			"done", "local_dispatch", truncated, now)
		if err != nil {
			return err
		}
		evt = e
		return nil
	})
	if err != nil {
		return err
	}
	h.notify.Broadcast()
	if evt != nil {
		h.firePushEvent(neutralEventView(evt.Seq, report.MissionID, "report.done", evt.EntityRef, evt.EntityRev, evt.OpID, h.nowMS()))
	}
	return nil
}

func (h *Hub) ReportExecutionFailed(ctx context.Context, report protocol.RunFailedReport) error {
	if !protocol.IsSafeRef(report.MissionID, 128) || !protocol.IsSafeRef(report.RunID, 128) {
		return protocol.E(protocol.CodeInvalidArgument, "failure report identity is required")
	}
	code := strings.TrimSpace(report.Code)
	if code == "" {
		code = "RUN_FAILED"
	}
	message := summarizeText(report.Message, 600)
	if message == "" {
		message = "执行器未提供具体失败原因"
	}
	outcome := truncatedUTF8("执行失败 ["+code+"]："+message, 4000)
	author := report.AuthorID
	if author == "" {
		author = "external-runner"
	}
	var evt *store.Event
	err := h.st.Write(ctx, func(q *store.Queries) error {
		_, m, err := validateExecutionScope(ctx, q, report.MissionID, report.RunID)
		if err != nil {
			return err
		}
		now := h.nowMS()
		e, err := h.storeExecutionMessageDoneTx(ctx, q, m, report.RunID, report.SessionID,
			report.OperationID, author, outcome, []string{},
			"failed", "local_dispatch", false, now)
		if err != nil {
			return err
		}
		if report.OperationID != "" {
			if err := updateDispatchOperationTx(ctx, q, report.OperationID, "failed", map[string]any{
				"state": "failed", "run_id": report.RunID, "code": code,
			}, now); err != nil {
				return err
			}
		}
		evt = e
		return nil
	})
	if err != nil {
		return err
	}
	h.notify.Broadcast()
	if evt != nil {
		h.firePushEvent(neutralEventView(evt.Seq, report.MissionID, "report.done", evt.EntityRef, evt.EntityRev, evt.OpID, h.nowMS()))
	}
	return nil
}

// --- Execution artifacts (B11) ---------------------------------------------

// StoreExecutionArtifact writes runner output bytes into the immutable object
// store and appends a read-only artifact card to the mission chat.
func (h *Hub) StoreExecutionArtifact(ctx context.Context, in protocol.RunArtifactInput) (string, error) {
	if !protocol.IsSafeRef(in.MissionID, 128) || !protocol.IsSafeRef(in.RunID, 128) {
		return "", protocol.E(protocol.CodeInvalidArgument, "artifact identity is invalid")
	}
	if in.MediaType == "" {
		in.MediaType = "text/plain"
	}
	if !strings.HasPrefix(strings.ToLower(in.MediaType), "text/") &&
		!strings.HasPrefix(strings.ToLower(in.MediaType), "application/json") {
		return "", protocol.E(protocol.CodeInvalidArgument, "artifact media type must be text or JSON")
	}
	if int64(len(in.Data)) > h.opts.MaxArtifactBytes {
		return "", protocol.E(protocol.CodeArtifactTooLarge, "artifact exceeds the configured byte limit")
	}
	sum := sha256.Sum256(in.Data)
	digest := hex.EncodeToString(sum[:])
	if err := h.writeImmutableArtifact(digest, in.Data); err != nil {
		return "", err
	}
	author := in.AuthorID
	if author == "" {
		author = "external-runner"
	}
	artifactID := ""
	err := h.st.Write(ctx, func(q *store.Queries) error {
		_, m, err := validateExecutionScope(ctx, q, in.MissionID, in.RunID)
		if err != nil {
			return err
		}
		existing, ae := q.FindArtifactByDigest(ctx, m.ID, digest)
		if ae == nil {
			artifactID = existing.ID
			return nil
		}
		if !errors.Is(ae, store.ErrNotFound) {
			return ae
		}
		now := h.nowMS()
		id, err := idOrError("art")
		if err != nil {
			return err
		}
		if err := q.InsertArtifact(ctx, store.Artifact{
			ID: id, MissionID: m.ID, Digest: digest, Bytes: int64(len(in.Data)),
			MediaType: in.MediaType, ObjectKey: digest, SourcePath: "runner-output",
			CreatedAt: now,
		}); err != nil {
			return err
		}
		msgID, err := idOrError("msg")
		if err != nil {
			return err
		}
		opID, err := idOrError("op")
		if err != nil {
			return err
		}
		body := map[string]any{
			"kind": "artifact", "digest": digest, "media_type": in.MediaType,
			"size": int64(len(in.Data)),
		}
		if err := q.InsertMessage(ctx, store.Message{
			ID: msgID, MissionID: m.ID, RunID: in.RunID, SessionID: in.SessionID,
			AuthorID: author, Kind: "report.artifact", BodyJSON: string(marshalRaw(body)),
			EntityRef: id, OpID: opID, CreatedAt: now,
		}); err != nil {
			return err
		}
		if err := q.AppendEvent(ctx, &store.Event{
			MissionID: m.ID, Kind: "message.appended", EntityRef: msgID, EntityRev: 1, OpID: opID,
			ProjectionJSON: string(marshalRaw(map[string]any{
				"message_id": msgID, "kind": "report.artifact", "artifact_id": id,
			})), At: now,
		}); err != nil {
			return err
		}
		artifactID = id
		return nil
	})
	if err != nil {
		return "", err
	}
	h.notify.Broadcast()
	return artifactID, nil
}

func (h *Hub) writeImmutableArtifact(digest string, data []byte) error {
	tmp, err := os.CreateTemp(h.opts.ObjectsDir, ".tmp-*")
	if err != nil {
		return protocol.E(protocol.CodeArtifactUnavailable, "cannot create artifact staging file")
	}
	tmpPath := tmp.Name()
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return protocol.E(protocol.CodeArtifactUnavailable, "artifact write failed")
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return protocol.E(protocol.CodeArtifactUnavailable, "artifact could not be persisted")
	}
	if err := tmp.Chmod(0o400); err != nil {
		_ = tmp.Close()
		return protocol.E(protocol.CodeArtifactUnavailable, "artifact permissions could not be secured")
	}
	if err := tmp.Close(); err != nil {
		return protocol.E(protocol.CodeArtifactUnavailable, "artifact could not be persisted")
	}
	if err := os.Rename(tmpPath, filepath.Join(h.opts.ObjectsDir, digest)); err != nil {
		return protocol.E(protocol.CodeArtifactUnavailable, "artifact could not be published")
	}
	keep = true
	return nil
}
