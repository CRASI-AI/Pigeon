package core

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

const recoveryInterruptedOutcome = "服务已重启，上一条在途执行已中断；请核对进度或按需重新派发。"

type RecoveryResult struct {
	ExpiredGates          int `json:"expired_gates"`
	ExpiredLeases         int `json:"expired_leases"`
	TempObjectsRemoved    int `json:"temp_objects_removed"`
	ReconciledSessions    int `json:"reconciled_sessions"`
	ClosedProgressReports int `json:"closed_progress_reports"`
}

// Recover is the startup crash scan. It closes expired gates and leases in
// SQLite (recording events), reconciles interrupted running sessions and
// dangling progress reports, removes leftover .tmp-* object publications, and
// wakes waiters. It never revives tokens or stopped state.
func (h *Hub) Recover(ctx context.Context) (RecoveryResult, error) {
	now := h.nowMS()
	rep, err := h.st.Recover(ctx, now)
	if err != nil {
		return RecoveryResult{}, err
	}
	reconciled, closed, err := h.reconcileRestart(ctx, now)
	if err != nil {
		return RecoveryResult{}, err
	}
	removed, err := h.cleanupTempObjects()
	if err != nil {
		return RecoveryResult{}, err
	}
	h.notify.Broadcast()
	return RecoveryResult{
		ExpiredGates: rep.ExpiredGates, ExpiredLeases: rep.ExpiredLeases,
		TempObjectsRemoved: removed, ReconciledSessions: reconciled,
		ClosedProgressReports: closed,
	}, nil
}

func (h *Hub) reconcileRestart(ctx context.Context, now int64) (int, int, error) {
	reconciled := 0
	closed := 0
	err := h.st.Write(ctx, func(q *store.Queries) error {
		sessions, err := q.ListRunningActiveSessions(ctx)
		if err != nil {
			return err
		}
		for _, sess := range sessions {
			sess.State = "idle"
			sess.ActiveTurnID = ""
			sess.Rev++
			sess.UpdatedAt = now
			if err := q.SaveSession(ctx, sess); err != nil {
				return err
			}
			if err := q.AppendEvent(ctx, &store.Event{
				MissionID: sess.MissionID, Kind: "session.updated", EntityRef: sess.ID, EntityRev: sess.Rev,
				ProjectionJSON: string(marshalRaw(map[string]any{
					"session_id": sess.ID, "state": sess.State, "rev": sess.Rev,
				})), At: now,
			}); err != nil {
				return err
			}
			reconciled++
		}
		missions, err := q.ListMissions(ctx)
		if err != nil {
			return err
		}
		for _, mission := range missions {
			if mission.State == "archived" {
				continue
			}
			messages, err := q.ListMessagesByMissionChronological(ctx, mission.ID)
			if err != nil {
				return err
			}
			if len(messages) == 0 {
				continue
			}
			missionSessions, err := q.ListSessionsByMission(ctx, mission.ID)
			if err != nil {
				return err
			}
			sessionSlots := make(map[string]string, len(missionSessions))
			for _, sess := range missionSessions {
				sessionSlots[sess.ID] = sess.Slot
			}
			pending := make(map[string]store.Message)
			for _, message := range messages {
				key := recoveryRoleKey(message, sessionSlots)
				if key == "" {
					continue
				}
				switch message.Kind {
				case "report.progress":
					pending[key] = message
				case "report.done", "command.dispatch":
					delete(pending, key)
				}
			}
			if len(pending) == 0 {
				continue
			}
			keys := make([]string, 0, len(pending))
			for key := range pending {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			for _, key := range keys {
				progress := pending[key]
				msgID, err := idOrError("msg")
				if err != nil {
					return err
				}
				opID, err := idOrError("op")
				if err != nil {
					return err
				}
				body := protocol.ReportDone{
					Kind: "done", Outcome: recoveryInterruptedOutcome, ArtifactIDs: []string{},
					OutcomeStatus: "interrupted", Origin: "recovery",
				}
				if err := q.InsertMessage(ctx, store.Message{
					ID: msgID, MissionID: mission.ID, RunID: progress.RunID,
					SessionID: progress.SessionID, TurnID: progress.TurnID,
					AuthorID: progress.AuthorID, Kind: "report.done",
					BodyJSON: string(marshalRaw(body)), OpID: opID, CreatedAt: now,
				}); err != nil {
					return err
				}
				if err := q.AppendEvent(ctx, &store.Event{
					MissionID: mission.ID, Kind: "message.appended", EntityRef: msgID, EntityRev: 1,
					OpID: opID, ProjectionJSON: string(marshalRaw(map[string]any{
						"message_id": msgID, "kind": "report.done",
					})), At: now,
				}); err != nil {
					return err
				}
				closed++
			}
		}
		return nil
	})
	return reconciled, closed, err
}

func recoveryRoleKey(message store.Message, sessionSlots map[string]string) string {
	if message.Kind == "command.dispatch" {
		var body struct {
			Slot string `json:"slot"`
		}
		if json.Unmarshal([]byte(message.BodyJSON), &body) == nil {
			if slot := strings.TrimSpace(body.Slot); slot != "" {
				return "slot:" + slot
			}
		}
	}
	if sessionID := strings.TrimSpace(message.SessionID); sessionID != "" {
		if slot := strings.TrimSpace(sessionSlots[sessionID]); slot != "" {
			return "slot:" + slot
		}
		return "session:" + sessionID
	}
	if author := strings.TrimSpace(message.AuthorID); author != "" {
		return "slot:" + author
	}
	return ""
}
