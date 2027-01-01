package core

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

const (
	maxObservedReplyBytes          = 128 << 10
	observedReplyHeader            = "【外部会话同步】\n"
	observedReplyArtifactName      = "external-reply.md"
	observedReplyArtifactNote      = "\n…全文见只读产物卡"
	observedReplyOversizeNote      = "\n…全文过长，未能生成只读产物卡"
	localDispatchOversizeNote      = "\n…输出过长，未能生成只读产物卡"
	observedOperationKind          = "observer.report"
	observedWatermarkOperationKind = "observer.watermark"
	observedOperationPrincipal     = "observer"
	observedDedupeMinPrefixBytes   = 256
)

// ObservedSessionBinding is the neutral read model of one active, mounted
// native session. ProviderKind and WorkspacePrimaryPath are copied from their
// owning tables without interpretation; the composition layer decides which
// read-only observer can serve the provider.
type ObservedSessionBinding struct {
	MissionID            string
	WorkspaceKey         string
	Slot                 string
	SessionID            string
	NativeRef            string
	State                string
	ProviderKind         string
	WorkspacePrimaryPath string
	// SessionRev is the session revision the read model was built from. An
	// observed publication pins this revision so a stale snapshot cannot
	// overwrite a newer session state.
	SessionRev int64
}

// ObservedTurnReportInput is one completed external turn to publish into a
// mission chat. Summary is the complete reply body; Watermark is the durable
// provider-side turn identity used for cross-restart idempotency.
type ObservedTurnReportInput struct {
	MissionID string
	SessionID string
	Slot      string
	NativeRef string
	Watermark string
	Summary   string
	// SilentPush suppresses the lock-screen push hook while still persisting
	// the chat message and broadcasting the realtime event.
	SilentPush bool
	// FinalState is the session state committed in the same transaction as the
	// reply. Empty defaults to "idle"; only "idle" and "running" are accepted.
	FinalState string
	// ExpectedSessionRev, when positive, requires the session revision read
	// inside the write transaction to equal it. A mismatch returns false
	// without writing the message, events, operation row or session state.
	ExpectedSessionRev int64
}

// ObservedWatermarkInput identifies an external turn watermark already
// represented by a committed local dispatch. Recording it is metadata-only:
// it suppresses later observer publication without creating chat content.
type ObservedWatermarkInput struct {
	MissionID string
	SessionID string
	Slot      string
	NativeRef string
	Watermark string
}

func (h *Hub) ListObservedSessionBindings(ctx context.Context) ([]ObservedSessionBinding, error) {
	out := make([]ObservedSessionBinding, 0)
	err := h.st.Read(ctx, func(q *store.Queries) error {
		missions, err := q.ListMissions(ctx)
		if err != nil {
			return err
		}
		for _, mission := range missions {
			if mission.State == "archived" {
				continue
			}
			sessions, err := q.ListSessionsByMission(ctx, mission.ID)
			if err != nil {
				return err
			}
			providerKinds := make(map[string]string)
			primaryPath := ""
			workspaceLoaded := false
			for _, sess := range sessions {
				if !sess.Active || strings.TrimSpace(sess.NativeRef) == "" ||
					!protocol.ValidNativeSessionRef(sess.NativeRef) {
					continue
				}
				kind, ok := providerKinds[sess.Slot]
				if !ok {
					role, roleErr := q.GetRole(ctx, sess.Slot)
					if roleErr == nil {
						kind = role.ProviderKind
					} else if !errors.Is(roleErr, store.ErrNotFound) {
						return roleErr
					}
					providerKinds[sess.Slot] = kind
				}
				if !workspaceLoaded {
					binding, bindingErr := q.GetWorkspaceBinding(ctx, mission.WorkspaceKey)
					if bindingErr == nil {
						primaryPath = binding.PrimaryPath
					} else if !errors.Is(bindingErr, store.ErrNotFound) {
						return bindingErr
					}
					workspaceLoaded = true
				}
				out = append(out, ObservedSessionBinding{
					MissionID: mission.ID, WorkspaceKey: mission.WorkspaceKey,
					Slot: sess.Slot, SessionID: sess.ID, NativeRef: sess.NativeRef,
					State: sess.State, SessionRev: sess.Rev,
					ProviderKind: kind, WorkspacePrimaryPath: primaryPath,
				})
			}
		}
		return nil
	})
	if err != nil {
		return nil, protocol.E(protocol.CodeUnavailable, "observed session bindings unavailable")
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].MissionID != out[j].MissionID {
			return out[i].MissionID < out[j].MissionID
		}
		if out[i].Slot != out[j].Slot {
			return out[i].Slot < out[j].Slot
		}
		return out[i].SessionID < out[j].SessionID
	})
	return out, nil
}

// SyncObservedSessionState mirrors a provider-derived running/idle transition
// onto the currently mounted session. It is a no-op while the Hub is stopped,
// for archived missions, for stale mounts and for unchanged states.
func (h *Hub) SyncObservedSessionState(ctx context.Context, missionID, sessionID, slot, newState string) error {
	if newState != "idle" && newState != "running" {
		return protocol.E(protocol.CodeInvalidArgument, "observed session state is invalid")
	}
	if !protocol.IsSafeRef(missionID, 128) || !protocol.IsSafeRef(sessionID, 128) ||
		!protocol.ValidSlot(slot) {
		return protocol.E(protocol.CodeInvalidArgument, "observed session identity is invalid")
	}
	changed := false
	err := h.st.Write(ctx, func(q *store.Queries) error {
		ctrl, err := q.GetControl(ctx)
		if err != nil {
			return protocol.E(protocol.CodeUnavailable, "control state unavailable")
		}
		if ctrl.Stopped {
			return nil
		}
		m, err := q.GetMission(ctx, missionID)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if m.State == "archived" {
			return nil
		}
		sess, err := q.GetSession(ctx, sessionID)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if sess.MissionID != missionID || sess.Slot != slot || !sess.Active ||
			!protocol.ValidNativeSessionRef(sess.NativeRef) {
			return nil
		}
		// A non-empty ActiveTurnID means a local execution turn currently owns
		// this session. The check lives inside the write transaction so a local
		// dispatch that starts after the observer's gate check cannot have its
		// running state overwritten by an external observation.
		if sess.ActiveTurnID != "" {
			return nil
		}
		if sess.State == newState {
			return nil
		}
		sessions, err := q.ListSessionsByMission(ctx, missionID)
		if err != nil {
			return err
		}
		for _, other := range sessions {
			if other.Active && other.Slot == slot && other.ID != sess.ID {
				return nil
			}
		}
		now := h.nowMS()
		sess.State = newState
		sess.Rev++
		sess.UpdatedAt = now
		if err := q.SaveSession(ctx, sess); err != nil {
			return err
		}
		if err := q.AppendEvent(ctx, &store.Event{
			MissionID: missionID, Kind: "session.updated", EntityRef: sess.ID, EntityRev: sess.Rev,
			ProjectionJSON: string(marshalRaw(map[string]any{
				"session_id": sess.ID, "state": sess.State, "rev": sess.Rev,
			})), At: now,
		}); err != nil {
			return err
		}
		changed = true
		return nil
	})
	if err != nil {
		return err
	}
	if changed {
		h.notify.Broadcast()
	}
	return nil
}

func observedTurnOpID(missionID, slot, nativeRef, watermark string) string {
	return "obs:" + observedTurnRequestHash(missionID, slot, nativeRef, watermark)[:24]
}

func observedTurnRequestHash(missionID, slot, nativeRef, watermark string) string {
	return protocol.SHA256Hex([]byte(missionID + "|" + slot + "|" + nativeRef + "|" + watermark))
}

func observedReplyBody(summary string) string {
	if strings.HasPrefix(summary, observedReplyHeader) {
		return summary
	}
	return observedReplyHeader + summary
}

// RecordObservedWatermarkConsumed durably marks one external turn watermark as
// consumed by a committed local dispatch. The operation id and principal are
// byte-identical to PublishObservedTurnReport so either path deduplicates the
// other across manual sync and process restarts. It writes no messages, events,
// session state or push notifications.
func (h *Hub) RecordObservedWatermarkConsumed(ctx context.Context, in ObservedWatermarkInput) error {
	if !protocol.IsSafeRef(in.MissionID, 128) || !protocol.IsSafeRef(in.SessionID, 128) ||
		!protocol.ValidSlot(in.Slot) || !protocol.ValidNativeSessionRef(in.NativeRef) ||
		!protocol.IsSafeRef(in.Watermark, 512) {
		return protocol.E(protocol.CodeInvalidArgument, "observed watermark identity is invalid")
	}
	opID := observedTurnOpID(in.MissionID, in.Slot, in.NativeRef, in.Watermark)
	return h.st.Write(ctx, func(q *store.Queries) error {
		if _, err := q.GetOperationByID(ctx, opID); err == nil {
			return nil
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if _, err := q.GetOperationByMsg(ctx, observedOperationPrincipal, opID); err == nil {
			return nil
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		ctrl, err := q.GetControl(ctx)
		if err != nil {
			return protocol.E(protocol.CodeUnavailable, "control state unavailable")
		}
		now := h.nowMS()
		return q.InsertOperation(ctx, observedWatermarkOperation(in, opID, ctrl.Epoch, now))
	})
}

func observedWatermarkOperation(in ObservedWatermarkInput, opID string, epoch, now int64) store.Operation {
	return store.Operation{
		ID: opID, PrincipalID: observedOperationPrincipal, MsgID: opID,
		RequestHash: observedTurnRequestHash(in.MissionID, in.Slot, in.NativeRef, in.Watermark),
		Kind:        observedWatermarkOperationKind, SessionID: in.SessionID, Epoch: epoch,
		PayloadJSON: string(marshalRaw(map[string]any{
			"mission_id": in.MissionID, "slot": in.Slot,
			"native_ref": in.NativeRef, "watermark": in.Watermark,
		})),
		ResultJSON: string(marshalRaw(map[string]any{
			"consumed": true, "session_id": in.SessionID,
		})),
		State: "completed", NativeRef: in.NativeRef, Rev: 1, CreatedAt: now, UpdatedAt: now,
	}
}

func normalizeObservedReportBody(body string) string {
	body = strings.TrimSpace(body)
	marker := strings.TrimSpace(observedReplyHeader)
	if strings.HasPrefix(body, marker) {
		body = strings.TrimSpace(strings.TrimPrefix(body, marker))
	}
	return body
}

// observedTruncatedBodyPrefix removes the known chat-limit suffixes so the
// surviving body can be compared with the complete provider reply that was
// truncated before local publication.
func observedTruncatedBodyPrefix(body string) (string, bool) {
	normalized := normalizeObservedReportBody(body)
	for _, note := range []string{
		observedReplyArtifactNote, observedReplyOversizeNote, localDispatchOversizeNote,
	} {
		marker := strings.TrimSpace(note)
		if strings.HasSuffix(normalized, marker) {
			return strings.TrimSpace(strings.TrimSuffix(normalized, marker)), true
		}
	}
	return normalized, false
}

func observedReportMatchesLocalDispatch(body protocol.ReportDone, summary string) bool {
	stored := normalizeObservedReportBody(body.Outcome)
	incoming := normalizeObservedReportBody(summary)
	if stored == "" || incoming == "" {
		return false
	}
	if stored == incoming {
		return true
	}
	effective, suffixTruncated := observedTruncatedBodyPrefix(body.Outcome)
	if !body.Truncated && !suffixTruncated {
		return false
	}
	if len([]byte(effective)) < observedDedupeMinPrefixBytes ||
		len([]byte(incoming)) < observedDedupeMinPrefixBytes {
		return false
	}
	if len(effective) <= len(incoming) {
		return strings.HasPrefix(incoming, effective)
	}
	return strings.HasPrefix(effective, incoming)
}

func observedReportIsLocalDispatch(msg store.Message, body protocol.ReportDone) bool {
	if strings.HasPrefix(msg.OpID, "obs:") {
		return false
	}
	origin := strings.TrimSpace(body.Origin)
	return origin == "" || origin == "local_dispatch"
}

// observedLocalDispatchDuplicateTx checks only the newest report.done for the
// mission session. Legacy rows without origin qualify, while external sync rows
// (obs:) and other origins never trigger body deduplication.
func observedLocalDispatchDuplicateTx(ctx context.Context, q *store.Queries, missionID, sessionID, summary string) (bool, error) {
	msg, err := q.GetLatestReportDoneMessage(ctx, missionID, sessionID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var body protocol.ReportDone
	if err := json.Unmarshal([]byte(msg.BodyJSON), &body); err != nil {
		return false, nil
	}
	if !observedReportIsLocalDispatch(msg, body) {
		return false, nil
	}
	return observedReportMatchesLocalDispatch(body, summary), nil
}

// PublishObservedTurnReport commits one completed external reply into a
// mission chat using the ordinary report.done message contract. Durable
// operation rows keyed by the deterministic turn identity make publication
// idempotent across process restarts. Oversized replies are stored as an
// immutable markdown artifact and the chat message carries only a bounded
// preview plus artifact_ids.
func (h *Hub) PublishObservedTurnReport(ctx context.Context, in ObservedTurnReportInput) (bool, error) {
	if !protocol.IsSafeRef(in.MissionID, 128) || !protocol.IsSafeRef(in.SessionID, 128) ||
		!protocol.ValidSlot(in.Slot) || !protocol.ValidNativeSessionRef(in.NativeRef) ||
		!protocol.IsSafeRef(in.Watermark, 512) {
		return false, protocol.E(protocol.CodeInvalidArgument, "observed report identity is invalid")
	}
	finalState := "idle"
	switch in.FinalState {
	case "", "idle":
	case "running":
		finalState = "running"
	default:
		return false, protocol.E(protocol.CodeInvalidArgument, "observed report final state is invalid")
	}
	summary := strings.TrimSpace(in.Summary)
	if summary == "" {
		return false, protocol.E(protocol.CodeInvalidArgument, "observed report summary is required")
	}
	outcome := observedReplyBody(summary)
	opID := observedTurnOpID(in.MissionID, in.Slot, in.NativeRef, in.Watermark)

	// Read-only precheck avoids creating a content-addressed object for a
	// stopped Hub, an archived mission, a stale mount or a duplicate turn.
	// The write transaction below repeats every check authoritatively.
	allowed, localDuplicate, err := h.observedPublishPrecheck(ctx, in, opID, summary)
	if err != nil {
		return false, err
	}
	if !allowed {
		return false, nil
	}

	// The 128 KiB threshold applies to the reply body itself. The compact
	// prefix is added afterward and never turns a short reply into an artifact.
	artifactEligible := len([]byte(summary)) > maxObservedReplyBytes
	artifactFilePrepared := artifactEligible && !localDuplicate &&
		int64(len(outcome)) <= h.opts.MaxArtifactBytes
	if artifactFilePrepared {
		digest := protocol.SHA256Hex([]byte(outcome))
		if err := h.writeImmutableArtifact(digest, []byte(outcome)); err != nil {
			return false, err
		}
	}

	var (
		published bool
		pushEvent *protocol.EventView
	)
	err = h.st.Write(ctx, func(q *store.Queries) error {
		ctrl, err := q.GetControl(ctx)
		if err != nil {
			return protocol.E(protocol.CodeUnavailable, "control state unavailable")
		}
		if ctrl.Stopped {
			return nil
		}
		if _, err := q.GetOperationByID(ctx, opID); err == nil {
			return nil
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if _, err := q.GetOperationByMsg(ctx, observedOperationPrincipal, opID); err == nil {
			return nil
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		m, err := q.GetMission(ctx, in.MissionID)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if m.State == "archived" {
			return nil
		}
		sess, err := q.GetSession(ctx, in.SessionID)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if !sess.Active || sess.MissionID != in.MissionID || sess.Slot != in.Slot ||
			sess.NativeRef != in.NativeRef {
			return nil
		}
		// Re-check local turn ownership authoritatively inside the write
		// transaction: observing an external reply must never publish into, or
		// clear the active turn of, a session owned by a local dispatch.
		if sess.ActiveTurnID != "" {
			return nil
		}
		// The binding revision observed before the write pins the session
		// state the caller reasoned about. A newer revision means another
		// committed transition raced this snapshot; reject without consuming
		// the watermark so a later pass can retry with fresh state.
		if in.ExpectedSessionRev > 0 && sess.Rev != in.ExpectedSessionRev {
			return nil
		}
		duplicate, err := observedLocalDispatchDuplicateTx(ctx, q, in.MissionID, in.SessionID, summary)
		if err != nil {
			return err
		}
		now := h.nowMS()
		if duplicate {
			return q.InsertOperation(ctx, observedWatermarkOperation(ObservedWatermarkInput{
				MissionID: in.MissionID, SessionID: in.SessionID, Slot: in.Slot,
				NativeRef: in.NativeRef, Watermark: in.Watermark,
			}, opID, ctrl.Epoch, now))
		}
		artifactIDs := make([]string, 0, 1)
		resolvedArtifactID := ""
		if artifactEligible && int64(len(outcome)) <= h.opts.MaxArtifactBytes {
			digest := protocol.SHA256Hex([]byte(outcome))
			existing, findErr := q.FindArtifactByDigest(ctx, m.ID, digest)
			switch {
			case findErr == nil:
				if existing.Bytes != int64(len(outcome)) {
					return protocol.E(protocol.CodeArtifactSizeMismatch, "existing artifact size disagrees")
				}
				resolvedArtifactID = existing.ID
			case errors.Is(findErr, store.ErrNotFound):
				if !artifactFilePrepared {
					// The precheck skipped the object write because the latest
					// local report matched, but a concurrent message superseded
					// it before this authoritative check. Leave the watermark
					// unconsumed so a later pass can prepare the object and
					// publish normally instead of referencing a missing file.
					return nil
				}
				id, idErr := idOrError("art")
				if idErr != nil {
					return idErr
				}
				if err := q.InsertArtifact(ctx, store.Artifact{
					ID: id, MissionID: m.ID, Digest: digest, Bytes: int64(len(outcome)),
					MediaType: "text/markdown", ObjectKey: digest,
					SourcePath: observedReplyArtifactName, CreatedAt: now,
				}); err != nil {
					return err
				}
				resolvedArtifactID = id
			default:
				return findErr
			}
			artifactIDs = append(artifactIDs, resolvedArtifactID)
		}
		messageOutcome := outcome
		switch {
		case resolvedArtifactID != "":
			note := observedReplyArtifactNote
			messageOutcome = truncatedUTF8(outcome, maxObservedReplyBytes-len([]byte(note))) + note
		case artifactEligible:
			note := observedReplyOversizeNote
			messageOutcome = truncatedUTF8(outcome, maxObservedReplyBytes-len([]byte(note))) + note
		}
		msgID, err := idOrError("msg")
		if err != nil {
			return err
		}
		if err := q.InsertMessage(ctx, store.Message{
			ID: msgID, MissionID: m.ID, SessionID: in.SessionID, AuthorID: in.Slot,
			Kind: "report.done",
			BodyJSON: string(marshalRaw(protocol.ReportDone{
				Kind: "done", Outcome: messageOutcome, ArtifactIDs: artifactIDs,
				OutcomeStatus: "done", Origin: "external_sync", Truncated: artifactEligible,
			})),
			OpID: opID, CreatedAt: now,
		}); err != nil {
			return err
		}
		evt := &store.Event{
			MissionID: m.ID, Kind: "message.appended", EntityRef: msgID, EntityRev: 1, OpID: opID,
			ProjectionJSON: string(marshalRaw(map[string]any{
				"message_id": msgID, "kind": "report.done",
			})), At: now,
		}
		if err := q.AppendEvent(ctx, evt); err != nil {
			return err
		}
		// The final state is committed in the same transaction as the reply,
		// message, events and operation row: one session.updated event carries
		// the final state and no transient idle state is ever exposed.
		sess.State = finalState
		sess.ActiveTurnID = ""
		sess.Rev++
		sess.UpdatedAt = now
		if err := q.SaveSession(ctx, sess); err != nil {
			return err
		}
		if err := q.AppendEvent(ctx, &store.Event{
			MissionID: m.ID, Kind: "session.updated", EntityRef: sess.ID, EntityRev: sess.Rev,
			ProjectionJSON: string(marshalRaw(map[string]any{
				"session_id": sess.ID, "state": sess.State, "rev": sess.Rev,
			})), At: now,
		}); err != nil {
			return err
		}
		if err := q.InsertOperation(ctx, store.Operation{
			ID: opID, PrincipalID: observedOperationPrincipal, MsgID: opID,
			RequestHash: observedTurnRequestHash(in.MissionID, in.Slot, in.NativeRef, in.Watermark),
			Kind:        observedOperationKind, SessionID: in.SessionID, Epoch: ctrl.Epoch,
			PayloadJSON: string(marshalRaw(map[string]any{
				"mission_id": in.MissionID, "slot": in.Slot,
				"native_ref": in.NativeRef, "watermark": in.Watermark,
			})),
			ResultJSON: string(marshalRaw(map[string]any{
				"message_id": msgID, "artifact_ids": artifactIDs, "session_id": sess.ID,
			})),
			State: "completed", NativeRef: in.NativeRef, Rev: 1, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return err
		}
		pushEvent = &protocol.EventView{
			Seq: evt.Seq, MissionID: m.ID, Kind: "report.done",
			EntityRef: evt.EntityRef, EntityRev: evt.EntityRev, OpID: evt.OpID, At: nowRFC(now),
		}
		published = true
		return nil
	})
	if err != nil {
		return false, err
	}
	if !published {
		return false, nil
	}
	h.notify.Broadcast()
	if pushEvent != nil && !in.SilentPush {
		h.firePushEvent(*pushEvent)
	}
	return true, nil
}

func (h *Hub) observedPublishPrecheck(ctx context.Context, in ObservedTurnReportInput, opID, summary string) (bool, bool, error) {
	allowed := false
	localDuplicate := false
	err := h.st.Read(ctx, func(q *store.Queries) error {
		ctrl, err := q.GetControl(ctx)
		if err != nil {
			return protocol.E(protocol.CodeUnavailable, "control state unavailable")
		}
		if ctrl.Stopped {
			return nil
		}
		if _, err := q.GetOperationByID(ctx, opID); err == nil {
			return nil
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if _, err := q.GetOperationByMsg(ctx, observedOperationPrincipal, opID); err == nil {
			return nil
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		m, err := q.GetMission(ctx, in.MissionID)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if m.State == "archived" {
			return nil
		}
		sess, err := q.GetSession(ctx, in.SessionID)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if !sess.Active || sess.MissionID != in.MissionID || sess.Slot != in.Slot ||
			sess.NativeRef != in.NativeRef || sess.ActiveTurnID != "" {
			return nil
		}
		if in.ExpectedSessionRev > 0 && sess.Rev != in.ExpectedSessionRev {
			return nil
		}
		duplicate, err := observedLocalDispatchDuplicateTx(ctx, q, in.MissionID, in.SessionID, summary)
		if err != nil {
			return err
		}
		allowed = true
		localDuplicate = duplicate
		return nil
	})
	if err != nil {
		return false, false, err
	}
	return allowed, localDuplicate, nil
}
