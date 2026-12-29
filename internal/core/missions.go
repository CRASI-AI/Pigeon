package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

// MissionDeletedView is both the command receipt result and the
// mission.deleted event projection. It carries identity only: no host path or
// artifact content ever leaves the Hub through lifecycle events.
type MissionDeletedView struct {
	MissionID string `json:"mission_id"`
	Rev       int64  `json:"rev"`
	Deleted   bool   `json:"deleted"`
}

// commandRenameMission updates only the display title of one active mission.
// It reuses the unified command idempotency namespace and the mission.rev
// optimistic lock; archived missions are rejected as a business error.
func (h *Hub) commandRenameMission(ctx context.Context, deviceID string, cmd protocol.DeviceCommand) (protocol.CommandResponse, error) {
	hash, pe := commandRequestHash(cmd)
	if pe != nil {
		return protocol.CommandResponse{}, pe
	}
	principal := "device:" + deviceID
	var out protocol.CommandResponse
	err := h.st.Write(ctx, func(q *store.Queries) error {
		ctrl, err := q.GetControl(ctx)
		if err != nil {
			return protocol.E(protocol.CodeUnavailable, "control state unavailable")
		}
		if ctrl.Stopped {
			return protocol.E(protocol.CodeStopped, "hub is stopped")
		}
		if r, ok, pe := h.commandReplayTx(ctx, q, principal, cmd, hash); pe != nil {
			return pe
		} else if ok {
			out = r
			return nil
		}
		m, err := q.GetMission(ctx, cmd.MissionID)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.E(protocol.CodeNotFound, "mission not found")
		}
		if err != nil {
			return err
		}
		if m.State == "archived" {
			return protocol.E(protocol.CodeDenied, "mission is archived")
		}
		if m.Rev != cmd.ExpectedRev {
			return protocol.E(protocol.CodeStaleRev, "mission revision is stale")
		}
		title := strings.TrimSpace(cmd.Title)
		if title == "" || !protocol.IsSafeRef(title, 256) {
			return protocol.E(protocol.CodeInvalidArgument, "title is required and must be safe")
		}
		now := h.nowMS()
		m.Title = title
		m.Rev++
		m.UpdatedAt = now
		if err := q.SaveMission(ctx, m); err != nil {
			return err
		}
		evt := &store.Event{
			MissionID: m.ID, Kind: "mission.updated", EntityRef: m.ID, EntityRev: m.Rev,
			ProjectionJSON: string(marshalRaw(missionView(m))), At: now,
		}
		if err := q.AppendEvent(ctx, evt); err != nil {
			return err
		}
		resp := commandOK(cmd, missionView(m), evt.Seq, false)
		if err := h.insertCommandOpTx(ctx, q, principal, cmd, hash, ctrl.Epoch, resp, now); err != nil {
			return err
		}
		out = resp
		return nil
	})
	if err != nil {
		return protocol.CommandResponse{}, err
	}
	h.notify.Broadcast()
	return out, nil
}

// commandArchiveMission marks a mission archived. The mission row, pending
// approvals, active sessions and leases change in one transaction; the
// in-memory capability tokens are revoked only after that transaction commits.
func (h *Hub) commandArchiveMission(ctx context.Context, deviceID string, cmd protocol.DeviceCommand) (protocol.CommandResponse, error) {
	hash, pe := commandRequestHash(cmd)
	if pe != nil {
		return protocol.CommandResponse{}, pe
	}
	principal := "device:" + deviceID
	var out protocol.CommandResponse
	err := h.st.Write(ctx, func(q *store.Queries) error {
		ctrl, err := q.GetControl(ctx)
		if err != nil {
			return protocol.E(protocol.CodeUnavailable, "control state unavailable")
		}
		if ctrl.Stopped {
			return protocol.E(protocol.CodeStopped, "hub is stopped")
		}
		if r, ok, pe := h.commandReplayTx(ctx, q, principal, cmd, hash); pe != nil {
			return pe
		} else if ok {
			out = r
			return nil
		}
		m, err := q.GetMission(ctx, cmd.MissionID)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.E(protocol.CodeNotFound, "mission not found")
		}
		if err != nil {
			return err
		}
		if m.Rev != cmd.ExpectedRev {
			return protocol.E(protocol.CodeStaleRev, "mission revision is stale")
		}
		now := h.nowMS()
		if m.State == "archived" {
			seq, err := q.EventSeqForEntityRev(ctx, "mission.archived", m.ID, m.Rev)
			if err != nil {
				return err
			}
			resp := commandOK(cmd, missionView(m), seq, false)
			if err := h.insertCommandOpTx(ctx, q, principal, cmd, hash, ctrl.Epoch, resp, now); err != nil {
				return err
			}
			out = resp
			return nil
		}
		view, seq, err := h.archiveMissionTx(ctx, q, m, now)
		if err != nil {
			return err
		}
		resp := commandOK(cmd, view, seq, false)
		if err := h.insertCommandOpTx(ctx, q, principal, cmd, hash, ctrl.Epoch, resp, now); err != nil {
			return err
		}
		out = resp
		return nil
	})
	if err != nil {
		return protocol.CommandResponse{}, err
	}
	h.tokens.RevokeMission(cmd.MissionID)
	h.notify.Broadcast()
	return out, nil
}

// archiveMissionTx is the transaction body for archiving. It must only be
// called from inside one store.Write transaction.
func (h *Hub) archiveMissionTx(ctx context.Context, q *store.Queries, m store.Mission, now int64) (MissionView, int64, error) {
	m.State = "archived"
	m.Rev++
	m.UpdatedAt = now
	if err := q.SaveMission(ctx, m); err != nil {
		return MissionView{}, 0, err
	}
	gates, err := q.InvalidatePendingGatesByMission(ctx, m.ID, now)
	if err != nil {
		return MissionView{}, 0, err
	}
	for _, g := range gates {
		if err := q.AppendEvent(ctx, &store.Event{
			MissionID: m.ID, Kind: "gate.changed", EntityRef: g.ID, EntityRev: g.Rev,
			ProjectionJSON: string(marshalRaw(gateView(g))), At: now,
		}); err != nil {
			return MissionView{}, 0, err
		}
	}
	if _, err := q.EndMissionSessions(ctx, m.ID, now); err != nil {
		return MissionView{}, 0, err
	}
	if _, err := q.ReleaseMissionLeases(ctx, m.ID); err != nil {
		return MissionView{}, 0, err
	}
	evt := &store.Event{
		MissionID: m.ID, Kind: "mission.archived", EntityRef: m.ID, EntityRev: m.Rev,
		ProjectionJSON: string(marshalRaw(missionView(m))), At: now,
	}
	if err := q.AppendEvent(ctx, evt); err != nil {
		return MissionView{}, 0, err
	}
	return missionView(m), evt.Seq, nil
}

// commandDeleteMission permanently removes a mission and all rows that belong
// to it. Global events and idempotency receipts survive, and only artifact
// objects referenced exclusively by this mission are removed after commit.
func (h *Hub) commandDeleteMission(ctx context.Context, deviceID string, cmd protocol.DeviceCommand) (protocol.CommandResponse, error) {
	hash, pe := commandRequestHash(cmd)
	if pe != nil {
		return protocol.CommandResponse{}, pe
	}
	principal := "device:" + deviceID
	var out protocol.CommandResponse
	var objectKeys []string
	err := h.st.Write(ctx, func(q *store.Queries) error {
		ctrl, err := q.GetControl(ctx)
		if err != nil {
			return protocol.E(protocol.CodeUnavailable, "control state unavailable")
		}
		if ctrl.Stopped {
			return protocol.E(protocol.CodeStopped, "hub is stopped")
		}
		if r, ok, pe := h.commandReplayTx(ctx, q, principal, cmd, hash); pe != nil {
			return pe
		} else if ok {
			out = r
			return nil
		}
		m, err := q.GetMission(ctx, cmd.MissionID)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.E(protocol.CodeNotFound, "mission not found")
		}
		if err != nil {
			return err
		}
		if m.Rev != cmd.ExpectedRev {
			return protocol.E(protocol.CodeStaleRev, "mission revision is stale")
		}
		now := h.nowMS()
		view, seq, keys, err := h.deleteMissionTx(ctx, q, m, now)
		if err != nil {
			return err
		}
		resp := commandOK(cmd, view, seq, false)
		if err := h.insertCommandOpTx(ctx, q, principal, cmd, hash, ctrl.Epoch, resp, now); err != nil {
			return err
		}
		objectKeys = keys
		out = resp
		return nil
	})
	if err != nil {
		return protocol.CommandResponse{}, err
	}
	h.tokens.RevokeMission(cmd.MissionID)
	h.removeMissionObjects(objectKeys)
	h.notify.Broadcast()
	return out, nil
}

// deleteMissionTx is the transaction body for permanent deletion. It must
// only be called from inside one store.Write transaction. The returned object
// keys are candidates for post-commit removal: only those referenced solely by
// this mission are returned.
func (h *Hub) deleteMissionTx(ctx context.Context, q *store.Queries, m store.Mission, now int64) (MissionDeletedView, int64, []string, error) {
	if _, err := q.ReleaseMissionLeases(ctx, m.ID); err != nil {
		return MissionDeletedView{}, 0, nil, err
	}
	keys, err := q.ListExclusiveArtifactObjectKeysByMission(ctx, m.ID)
	if err != nil {
		return MissionDeletedView{}, 0, nil, err
	}
	if err := q.DeleteMissionCascade(ctx, m.ID); err != nil {
		return MissionDeletedView{}, 0, nil, err
	}
	rev := m.Rev + 1
	view := MissionDeletedView{MissionID: m.ID, Rev: rev, Deleted: true}
	evt := &store.Event{
		MissionID: m.ID, Kind: "mission.deleted", EntityRef: m.ID, EntityRev: rev,
		ProjectionJSON: string(marshalRaw(view)), At: now,
	}
	if err := q.AppendEvent(ctx, evt); err != nil {
		return MissionDeletedView{}, 0, nil, err
	}
	return view, evt.Seq, keys, nil
}

// removeMissionObjects best-effort removes object files whose keys were
// collected as exclusively owned. A key is accepted only when it is a single
// path component and the resolved candidate is strictly inside ObjectsDir; any
// other value is ignored so a malformed record can never delete a file outside
// the Hub's private object store.
func (h *Hub) removeMissionObjects(keys []string) {
	root, err := filepath.Abs(h.opts.ObjectsDir)
	if err != nil {
		return
	}
	root = filepath.Clean(root)
	for _, key := range keys {
		if key == "" || key == "." || key == ".." || strings.ContainsAny(key, `/\`) {
			continue
		}
		candidate := filepath.Join(root, key)
		rel, err := filepath.Rel(root, candidate)
		if err != nil || rel == "." || rel == ".." || filepath.IsAbs(rel) ||
			strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		if info, err := os.Lstat(candidate); err == nil {
			if !info.Mode().IsRegular() {
				continue
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			continue
		}
		_ = os.Remove(candidate)
	}
}
