package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

const (
	defaultArtifactPreviewBytes = 256 << 10
	maxArtifactPreviewBytes     = 1 << 20
	maxPostMessageBytes         = 32 << 10
)

var artifactIDRE = regexp.MustCompile(`^art_[0-9a-f]{32}$`)

// Snapshot returns the whole client-visible control plane from one SQLite read
// transaction: stream id, high water, control state, missions, active sessions
// and open gates all agree on the same point in time.
func (h *Hub) Snapshot(ctx context.Context) (protocol.Snapshot, error) {
	var out protocol.Snapshot
	err := h.st.Read(ctx, func(q *store.Queries) error {
		data, err := q.Snapshot(ctx)
		if err != nil {
			return err
		}
		out = protocol.Snapshot{
			V: protocol.Version, StreamID: data.Control.StreamID, HighWater: data.HighWater,
			GeneratedAt: nowRFC(h.nowMS()),
			Control: protocol.SnapshotControl{
				StreamID: data.Control.StreamID, Epoch: data.Control.Epoch,
				Stopped: data.Control.Stopped, Rev: data.Control.Rev,
			},
			Missions:          make([]protocol.MissionSnapshot, 0, len(data.Missions)),
			Sessions:          make([]protocol.SessionSnapshot, 0, len(data.Sessions)),
			Gates:             make([]protocol.GateSnapshot, 0, len(data.Gates)),
			Roles:             make([]protocol.RoleProfile, 0, len(data.Roles)),
			WorkspaceBindings: make([]protocol.WorkspaceBinding, 0),
		}
		for _, m := range data.Missions {
			out.Missions = append(out.Missions, protocol.MissionSnapshot{
				ID: m.ID, Title: m.Title, WorkspaceKey: m.WorkspaceKey, TemplateRef: m.TemplateRef,
				LedgerRev: m.LedgerRev, State: m.State, Rev: m.Rev,
				CreatedAt: nowRFC(m.CreatedAt), UpdatedAt: nowRFC(m.UpdatedAt),
			})
		}
		for _, s := range data.Sessions {
			out.Sessions = append(out.Sessions, sessionSnapshotView(s))
		}
		for _, g := range data.Gates {
			out.Gates = append(out.Gates, gateSnapshot(g))
		}
		for _, role := range data.Roles {
			out.Roles = append(out.Roles, roleProfileView(role))
		}
		bindings, err := q.ListWorkspaceBindings(ctx)
		if err != nil {
			return err
		}
		for _, binding := range bindings {
			view, pe := workspaceBindingView(binding)
			if pe != nil {
				return pe
			}
			out.WorkspaceBindings = append(out.WorkspaceBindings, view)
		}
		return nil
	})
	if err != nil {
		return protocol.Snapshot{}, protocol.E(protocol.CodeUnavailable, "snapshot unavailable")
	}
	return out, nil
}

// sessionSnapshotView is the single client-visible projection of a session.
// NativeRef is a redacted, path-free provider session reference; the command
// boundary rejects any value containing a path separator before it is stored.
// Legacy rows written by other paths are omitted if they are not safe refs.
func sessionSnapshotView(s store.Session) protocol.SessionSnapshot {
	nativeRef := ""
	if protocol.ValidNativeSessionRef(s.NativeRef) {
		nativeRef = s.NativeRef
	}
	return protocol.SessionSnapshot{
		ID: s.ID, MissionID: s.MissionID, Slot: s.Slot, Generation: s.Generation,
		Active: s.Active, ActorID: s.ActorID, State: s.State, RunID: s.RunID,
		ActiveTurnID: s.ActiveTurnID, NativeRef: nativeRef, Rev: s.Rev,
		UpdatedAt: nowRFC(s.UpdatedAt),
	}
}

func gateSnapshot(g store.Gate) protocol.GateSnapshot {
	v := gateView(g)
	return protocol.GateSnapshot{
		GateID: v.GateID, MissionID: g.MissionID, RunID: g.RunID, Kind: v.Kind, State: v.State,
		Rev: v.Rev, Blocked: v.Blocked, Subject: v.Subject, ExpiresAt: v.ExpiresAt,
		Question: v.Question, Options: v.Options, ProposalRef: v.ProposalRef, Reason: v.Reason,
		Decision: v.Decision, ReplyText: v.ReplyText, SelectedOption: v.SelectedOption,
		DeciderID: v.DeciderID, DecidedAt: v.DecidedAt,
	}
}

// HighWater returns the current global event sequence.
func (h *Hub) HighWater(ctx context.Context) (int64, error) {
	var n int64
	err := h.st.Read(ctx, func(q *store.Queries) error {
		var e error
		n, e = q.HighWater(ctx)
		return e
	})
	if err != nil {
		return 0, protocol.E(protocol.CodeUnavailable, "event high water unavailable")
	}
	return n, nil
}

// EventsAfter is the cursor-paginated event replay API. Reading the page and
// its high-water mark in one transaction prevents torn pages.
func (h *Hub) EventsAfter(ctx context.Context, after int64, limit int) (protocol.EventsBatch, error) {
	if after < 0 {
		return protocol.EventsBatch{}, protocol.E(protocol.CodeInvalidArgument, "after must be non-negative")
	}
	if limit <= 0 {
		limit = 200
	}
	if limit > 1000 {
		limit = 1000
	}
	var out protocol.EventsBatch
	err := h.st.Read(ctx, func(q *store.Queries) error {
		ctrl, err := q.GetControl(ctx)
		if err != nil {
			return err
		}
		events, hw, more, err := q.EventsAfterPage(ctx, after, limit)
		if err != nil {
			return err
		}
		out = protocol.EventsBatch{
			V: protocol.Version, StreamID: ctrl.StreamID, After: after, HighWater: hw,
			HasMore: more, Events: make([]protocol.EventView, 0, len(events)),
		}
		for _, e := range events {
			proj := json.RawMessage(e.ProjectionJSON)
			if !json.Valid(proj) {
				proj = json.RawMessage(`{}`)
			}
			out.Events = append(out.Events, protocol.EventView{
				Seq: e.Seq, MissionID: e.MissionID, Kind: e.Kind, EntityRef: e.EntityRef,
				EntityRev: e.EntityRev, OpID: e.OpID, Projection: proj, At: nowRFC(e.At),
			})
		}
		return nil
	})
	if err != nil {
		return protocol.EventsBatch{}, protocol.E(protocol.CodeUnavailable, "events unavailable")
	}
	return out, nil
}

func previewableMediaType(mediaType string) bool {
	mt := strings.ToLower(strings.TrimSpace(mediaType))
	if semi := strings.IndexByte(mt, ';'); semi >= 0 {
		mt = strings.TrimSpace(mt[:semi])
	}
	switch mt {
	case "application/json", "application/x-diff", "application/diff":
		return true
	}
	return strings.HasPrefix(mt, "text/")
}

// ArtifactPreview reads an immutable Hub-owned object and returns a bounded
// text preview. It verifies the full-object SHA-256, reports the preview's own
// digest and truncation flag, and never echoes a host path.
func (h *Hub) ArtifactPreview(ctx context.Context, id string, maxBytes int) (protocol.ArtifactPreview, error) {
	if !artifactIDRE.MatchString(id) {
		return protocol.ArtifactPreview{}, protocol.E(protocol.CodeInvalidArgument, "artifact id is invalid")
	}
	if maxBytes <= 0 {
		maxBytes = defaultArtifactPreviewBytes
	}
	if maxBytes > maxArtifactPreviewBytes {
		maxBytes = maxArtifactPreviewBytes
	}
	var a store.Artifact
	err := h.st.Read(ctx, func(q *store.Queries) error {
		var e error
		a, e = q.GetArtifact(ctx, id)
		return e
	})
	if errors.Is(err, store.ErrNotFound) {
		return protocol.ArtifactPreview{}, protocol.E(protocol.CodeNotFound, "artifact not found")
	}
	if err != nil {
		return protocol.ArtifactPreview{}, protocol.E(protocol.CodeUnavailable, "artifact metadata unavailable")
	}
	if !previewableMediaType(a.MediaType) {
		return protocol.ArtifactPreview{}, protocol.E(protocol.CodeInvalidArgument, "artifact media type is not a text preview type")
	}
	if !isHexDigest(a.ObjectKey) {
		return protocol.ArtifactPreview{}, protocol.E(protocol.CodeArtifactUnavailable, "artifact object is unavailable")
	}
	objectPath := filepath.Join(h.opts.ObjectsDir, a.ObjectKey)
	info, statErr := os.Lstat(objectPath)
	if statErr != nil || !info.Mode().IsRegular() {
		return protocol.ArtifactPreview{}, protocol.E(protocol.CodeArtifactUnavailable, "artifact object is unavailable")
	}
	f, openErr := os.Open(objectPath)
	if openErr != nil {
		return protocol.ArtifactPreview{}, protocol.E(protocol.CodeArtifactUnavailable, "artifact object is unavailable")
	}
	defer f.Close()
	limit := h.opts.MaxArtifactBytes
	if limit <= 0 {
		limit = defaultMaxArtifactBytes
	}
	if a.Bytes < 0 || a.Bytes > limit {
		return protocol.ArtifactPreview{}, protocol.E(protocol.CodeArtifactUnavailable, "artifact object is unavailable")
	}
	data, readErr := io.ReadAll(io.LimitReader(f, limit+1))
	if readErr != nil || int64(len(data)) > limit {
		return protocol.ArtifactPreview{}, protocol.E(protocol.CodeArtifactUnavailable, "artifact object is unavailable")
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != a.Digest {
		return protocol.ArtifactPreview{}, protocol.E(protocol.CodeArtifactUnavailable, "artifact integrity check failed")
	}
	truncated := len(data) > maxBytes
	raw := data
	if truncated {
		raw = data[:maxBytes]
		for len(raw) > 0 {
			r, size := utf8.DecodeLastRune(raw)
			if r == utf8.RuneError && size == 1 {
				raw = raw[:len(raw)-1]
				continue
			}
			break
		}
	}
	preview := string(raw)
	if !utf8.ValidString(preview) {
		preview = strings.ToValidUTF8(preview, "\uFFFD")
	}
	previewSum := sha256.Sum256([]byte(preview))
	return protocol.ArtifactPreview{
		V: protocol.Version, ArtifactID: a.ID, MissionID: a.MissionID, MediaType: a.MediaType,
		Digest: a.Digest, Bytes: a.Bytes, Preview: preview, PreviewBytes: len(preview),
		PreviewSHA256: hex.EncodeToString(previewSum[:]), Truncated: truncated,
	}, nil
}

// clientSafeMessageBody is the only projection applied by the message-list
// read path. Artifact reports record the pre-copy staging path in their
// request body; paired clients never need that host-local path, so it is
// removed before the body leaves the Hub. Everything else is returned as the
// already-frozen message JSON.
func clientSafeMessageBody(raw string) json.RawMessage {
	body := json.RawMessage(raw)
	if !json.Valid(body) {
		return json.RawMessage(`{}`)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err == nil && obj != nil {
		delete(obj, "staged_path")
		// report.done always carries an artifact list. Go's JSON encoder
		// renders a nil slice as null, which the client's [String] field
		// cannot decode; normalize it so the completed outcome is visible.
		if raw, ok := obj["artifact_ids"]; ok && strings.TrimSpace(string(raw)) == "null" {
			obj["artifact_ids"] = json.RawMessage(`[]`)
		}
		if cleaned, err := json.Marshal(obj); err == nil {
			return cleaned
		}
	}
	return append(json.RawMessage(nil), body...)
}

func messageView(m store.Message) protocol.MessageView {
	return protocol.MessageView{
		ID: m.ID, MissionID: m.MissionID, RunID: m.RunID, SessionID: m.SessionID,
		TurnID: m.TurnID, AuthorID: m.AuthorID, Kind: m.Kind,
		Body: clientSafeMessageBody(m.BodyJSON), EntityRef: m.EntityRef,
		ReplyTo: m.ReplyTo, OpID: m.OpID, CreatedAt: nowRFC(m.CreatedAt),
	}
}

// ListMissionMessages is the bounded, read-only chat-history endpoint behind
// GET /v0/missions/{id}/messages. The newest limit messages (1..500, default
// 100) are returned in chronological order; a mission that does not exist is
// NOT_FOUND. The event cursor is captured in the same read transaction so a
// client can follow GET /v0/events?after=<cursor> without a torn window.
func (h *Hub) ListMissionMessages(ctx context.Context, missionID string, limit int) (protocol.MessageList, error) {
	if limit == 0 {
		limit = 100
	}
	if limit < 1 || limit > 500 {
		return protocol.MessageList{}, protocol.E(protocol.CodeInvalidArgument, "limit must be between 1 and 500")
	}
	if !protocol.IsSafeRef(missionID, 128) {
		return protocol.MessageList{}, protocol.E(protocol.CodeInvalidArgument, "mission_id is invalid")
	}
	out := protocol.MessageList{
		V: protocol.Version, MissionID: missionID, Limit: limit,
		Messages: make([]protocol.MessageView, 0),
	}
	err := h.st.Read(ctx, func(q *store.Queries) error {
		if _, err := q.GetMission(ctx, missionID); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return protocol.E(protocol.CodeNotFound, "mission not found")
			}
			return err
		}
		ctrl, err := q.GetControl(ctx)
		if err != nil {
			return err
		}
		var msgs []store.Message
		if limit < 500 {
			probe, err := q.ListMessagesByMissionLimit(ctx, missionID, limit+1)
			if err != nil {
				return err
			}
			if len(probe) > limit {
				out.HasMore = true
				probe = probe[len(probe)-limit:]
			}
			msgs = probe
		} else {
			msgs, err = q.ListMessagesByMissionLimit(ctx, missionID, limit)
			if err != nil {
				return err
			}
			// The store DAO caps its window at 500, so only at the boundary do
			// we consult the complete list to report has_more exactly.
			all, err := q.ListMessagesByMission(ctx, missionID)
			if err != nil {
				return err
			}
			out.HasMore = len(all) > limit
		}
		hw, err := q.HighWater(ctx)
		if err != nil {
			return err
		}
		out.StreamID = ctrl.StreamID
		out.HighWater = hw
		var gatesByID map[string]store.Gate
		for _, m := range msgs {
			view := messageView(m)
			if m.Kind == "gate.card" && m.EntityRef != "" {
				if gatesByID == nil {
					gates, err := q.ListGatesByMission(ctx, missionID)
					if err != nil {
						return err
					}
					gatesByID = make(map[string]store.Gate, len(gates))
					for _, g := range gates {
						gatesByID[g.ID] = g
					}
				}
				// gate.card bodies are immutable historical snapshots. Project
				// the current gate row into the response instead of rewriting
				// the messages table, so a cold-start client cannot resurrect
				// a closed gate with its creation-time pending view.
				if g, ok := gatesByID[m.EntityRef]; ok {
					view.Body = marshalRaw(gateView(g))
				}
			}
			out.Messages = append(out.Messages, view)
		}
		return nil
	})
	if err != nil {
		var pe *protocol.Error
		if errors.As(err, &pe) {
			return protocol.MessageList{}, pe
		}
		return protocol.MessageList{}, protocol.E(protocol.CodeUnavailable, "message history unavailable")
	}
	return out, nil
}

// MissionActiveSession is one active session generation of a mission. It is a
// neutral read-only join over sessions and the role table: ProviderKind is the
// operator-configured engine string and core never interprets its value.
type MissionActiveSession struct {
	SessionID    string
	Slot         string
	NativeRef    string
	State        string
	ProviderKind string
}

// ListMissionActiveSessions returns every active session of one mission with
// the provider_kind bound to its slot. A missing mission is NOT_FOUND. The
// caller (the API composition layer) decides how to sample telemetry; core
// never imports telemetry and never falls back to global session data.
func (h *Hub) ListMissionActiveSessions(ctx context.Context, missionID string) ([]MissionActiveSession, error) {
	if !protocol.IsSafeRef(missionID, 128) {
		return nil, protocol.E(protocol.CodeInvalidArgument, "mission_id is invalid")
	}
	out := make([]MissionActiveSession, 0)
	err := h.st.Read(ctx, func(q *store.Queries) error {
		if _, err := q.GetMission(ctx, missionID); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return protocol.E(protocol.CodeNotFound, "mission not found")
			}
			return err
		}
		sessions, err := q.ListSessionsByMission(ctx, missionID)
		if err != nil {
			return err
		}
		for _, sess := range sessions {
			if !sess.Active {
				continue
			}
			providerKind := ""
			role, roleErr := q.GetRole(ctx, sess.Slot)
			if roleErr == nil {
				providerKind = role.ProviderKind
			} else if !errors.Is(roleErr, store.ErrNotFound) {
				return roleErr
			}
			out = append(out, MissionActiveSession{
				SessionID:    sess.ID,
				Slot:         sess.Slot,
				NativeRef:    sess.NativeRef,
				State:        sess.State,
				ProviderKind: providerKind,
			})
		}
		return nil
	})
	if err != nil {
		var pe *protocol.Error
		if errors.As(err, &pe) {
			return nil, pe
		}
		return nil, protocol.E(protocol.CodeUnavailable, "mission sessions unavailable")
	}
	return out, nil
}

type PostMessageInput struct {
	MissionID   string `json:"mission_id"`
	AuthorID    string `json:"author_id,omitempty"`
	Text        string `json:"text"`
	ExpectedRev int64  `json:"expected_rev"`
}

type PostMessageResult struct {
	Message  protocol.MessageView `json:"message"`
	Rev      int64                `json:"rev"`
	EventSeq int64                `json:"event_seq"`
}

// PostMessage appends a human chat message with optimistic mission revision
// checking. Device command idempotency lives in the unified command router.
func (h *Hub) PostMessage(ctx context.Context, in PostMessageInput) (PostMessageResult, error) {
	if in.AuthorID == "" {
		in.AuthorID = "local-human"
	}
	var out PostMessageResult
	err := h.st.Write(ctx, func(q *store.Queries) error {
		var pe *protocol.Error
		out, pe = h.postMessageTx(ctx, q, in, h.nowMS())
		if pe != nil {
			return pe
		}
		return nil
	})
	if err != nil {
		return PostMessageResult{}, err
	}
	h.notify.Broadcast()
	return out, nil
}

func (h *Hub) postMessageTx(ctx context.Context, q *store.Queries, in PostMessageInput, now int64) (PostMessageResult, *protocol.Error) {
	if !protocol.IsSafeRef(in.MissionID, 128) {
		return PostMessageResult{}, protocol.E(protocol.CodeInvalidArgument, "mission_id is required")
	}
	if strings.TrimSpace(in.Text) == "" || len(in.Text) > maxPostMessageBytes {
		return PostMessageResult{}, protocol.E(protocol.CodeInvalidArgument, "text is required and bounded")
	}
	if !protocol.IsSafeRef(in.AuthorID, 128) {
		return PostMessageResult{}, protocol.E(protocol.CodeInvalidArgument, "author_id is invalid")
	}
	ctrl, err := q.GetControl(ctx)
	if err != nil {
		return PostMessageResult{}, protocol.E(protocol.CodeUnavailable, "control state unavailable")
	}
	if ctrl.Stopped {
		return PostMessageResult{}, protocol.E(protocol.CodeStopped, "hub is stopped")
	}
	m, err := q.GetMission(ctx, in.MissionID)
	if errors.Is(err, store.ErrNotFound) {
		return PostMessageResult{}, protocol.E(protocol.CodeNotFound, "mission not found")
	}
	if err != nil {
		return PostMessageResult{}, protocol.E(protocol.CodeUnavailable, "mission unavailable")
	}
	if m.State == "archived" {
		return PostMessageResult{}, protocol.E(protocol.CodeDenied, "mission is archived")
	}
	if m.Rev != in.ExpectedRev {
		return PostMessageResult{}, protocol.E(protocol.CodeStaleRev, "mission revision is stale")
	}
	msgID, err := idOrError("msg")
	if err != nil {
		return PostMessageResult{}, protocol.E(protocol.CodeInternal, "message id could not be generated")
	}
	opID, err := idOrError("op")
	if err != nil {
		return PostMessageResult{}, protocol.E(protocol.CodeInternal, "operation id could not be generated")
	}
	body := string(marshalRaw(map[string]any{"text": in.Text}))
	if err := q.InsertMessage(ctx, store.Message{
		ID: msgID, MissionID: m.ID, AuthorID: in.AuthorID, Kind: "chat.human",
		BodyJSON: body, OpID: opID, CreatedAt: now,
	}); err != nil {
		return PostMessageResult{}, protocol.E(protocol.CodeUnavailable, "message could not be stored")
	}
	m.Rev++
	m.UpdatedAt = now
	if err := q.SaveMission(ctx, m); err != nil {
		return PostMessageResult{}, protocol.E(protocol.CodeUnavailable, "mission could not be updated")
	}
	view := protocol.MessageView{
		ID: msgID, MissionID: m.ID, AuthorID: in.AuthorID, Kind: "chat.human",
		Body: json.RawMessage(body), OpID: opID, CreatedAt: nowRFC(now),
	}
	evt := &store.Event{
		MissionID: m.ID, Kind: "message.appended", EntityRef: msgID, EntityRev: 1, OpID: opID,
		ProjectionJSON: string(marshalRaw(map[string]any{"message": view, "mission_rev": m.Rev})), At: now,
	}
	if err := q.AppendEvent(ctx, evt); err != nil {
		return PostMessageResult{}, protocol.E(protocol.CodeUnavailable, "message event could not be stored")
	}
	return PostMessageResult{Message: view, Rev: m.Rev, EventSeq: evt.Seq}, nil
}

// gateDecisionEventSeq returns the newest approval/rejection event sequence
// for an exact gate revision, used to align blocking ask_human receipts.
func (h *Hub) gateDecisionEventSeq(ctx context.Context, g store.Gate) int64 {
	var seq int64
	err := h.st.Read(ctx, func(q *store.Queries) error {
		var e error
		seq, e = q.EventSeqForEntityRev(ctx, "gate.changed", g.ID, g.Rev)
		return e
	})
	if err != nil {
		return 0
	}
	return seq
}
