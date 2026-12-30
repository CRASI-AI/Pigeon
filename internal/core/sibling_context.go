package core

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

const (
	recentSiblingMessageWindow = 40
	recentSiblingMaxEntries    = 6
	recentSiblingEntryBytes    = 600
	recentSiblingTotalBytes    = 3000
	siblingEntrySeparator      = "\n\n"
)

// RecentSiblingContext returns a bounded, read-only summary of the most recent
// informative messages from other roles in the same mission. It keeps final
// reports (including observer-synced external replies) and human chat context,
// skipping the caller's own messages and progress noise.
func (h *Hub) RecentSiblingContext(ctx context.Context, missionID, excludeSlot string) (string, error) {
	if !protocol.IsSafeRef(missionID, 128) {
		return "", protocol.E(protocol.CodeInvalidArgument, "mission_id is invalid")
	}
	exclude := strings.TrimSpace(excludeSlot)
	var (
		msgs  []store.Message
		names map[string]string
	)
	err := h.st.Read(ctx, func(q *store.Queries) error {
		var readErr error
		msgs, readErr = q.ListMessagesByMissionLimit(ctx, missionID, recentSiblingMessageWindow)
		if readErr != nil {
			return readErr
		}
		roles, roleErr := q.ListRoles(ctx)
		if roleErr != nil {
			return roleErr
		}
		names = make(map[string]string, len(roles))
		for _, role := range roles {
			if name := strings.TrimSpace(role.DisplayName); name != "" {
				names[role.Slot] = name
			}
		}
		return nil
	})
	if err != nil {
		return "", protocol.E(protocol.CodeUnavailable, "sibling context unavailable")
	}
	entries := make([]string, 0, recentSiblingMaxEntries)
	for _, msg := range msgs {
		author := strings.TrimSpace(msg.AuthorID)
		if exclude != "" && author == exclude {
			continue
		}
		body := informativeSiblingBody(msg)
		if body == "" {
			continue
		}
		label := author
		if name := strings.TrimSpace(names[author]); name != "" {
			label = name
		}
		if label == "" {
			label = "未知角色"
		}
		entry := formatSiblingEntry(label, body, recentSiblingEntryBytes)
		if entry == "" {
			continue
		}
		entries = append(entries, entry)
	}
	if len(entries) == 0 {
		return "", nil
	}
	if len(entries) > recentSiblingMaxEntries {
		entries = entries[len(entries)-recentSiblingMaxEntries:]
	}
	selected := make([]string, 0, len(entries))
	used := 0
	for index := len(entries) - 1; index >= 0; index-- {
		entry := entries[index]
		separator := 0
		if len(selected) > 0 {
			separator = len(siblingEntrySeparator)
		}
		if used+separator+len(entry) > recentSiblingTotalBytes {
			if len(selected) == 0 {
				remaining := recentSiblingTotalBytes - used - separator
				if remaining > 0 {
					if clipped := strings.TrimSpace(truncatedUTF8(entry, remaining)); clipped != "" {
						selected = append(selected, clipped)
					}
				}
			}
			break
		}
		selected = append(selected, entry)
		used += separator + len(entry)
	}
	for left, right := 0, len(selected)-1; left < right; left, right = left+1, right-1 {
		selected[left], selected[right] = selected[right], selected[left]
	}
	return strings.Join(selected, siblingEntrySeparator), nil
}

func informativeSiblingBody(msg store.Message) string {
	kind := strings.TrimSpace(msg.Kind)
	if kind != "report.done" && kind != "chat.human" {
		return ""
	}
	var body struct {
		Outcome string `json:"outcome"`
		Text    string `json:"text"`
	}
	if json.Unmarshal([]byte(msg.BodyJSON), &body) != nil {
		return ""
	}
	if kind == "report.done" {
		if text := strings.TrimSpace(body.Outcome); text != "" {
			return text
		}
		return strings.TrimSpace(body.Text)
	}
	if text := strings.TrimSpace(body.Text); text != "" {
		return text
	}
	return strings.TrimSpace(body.Outcome)
}

func formatSiblingEntry(label, body string, maxBytes int) string {
	label = strings.TrimSpace(label)
	body = strings.TrimSpace(body)
	if body == "" || maxBytes <= 0 {
		return ""
	}
	prefix := ""
	if label != "" {
		prefix = label + "："
	}
	budget := maxBytes - len(prefix)
	if budget <= 0 {
		return strings.TrimSpace(truncatedUTF8(prefix, maxBytes))
	}
	if len(body) > budget {
		suffix := "…"
		keep := budget - len(suffix)
		if keep < 0 {
			keep = budget
			suffix = ""
		}
		body = truncatedUTF8(body, keep) + suffix
	}
	return strings.TrimSpace(truncatedUTF8(prefix+body, maxBytes))
}

// FindRunningWorkspaceSession reports one other active session that is running
// in the same workspace. Archived missions, idle sessions and the excluded
// (mission, slot) pair itself are ignored. The returned identity is path-free.
func (h *Hub) FindRunningWorkspaceSession(ctx context.Context, workspaceKey, excludeMissionID, excludeSlot string) (protocol.RunningWorkspaceSession, bool, error) {
	if !protocol.ValidWorkspaceKey(workspaceKey) {
		return protocol.RunningWorkspaceSession{}, false, protocol.E(protocol.CodeInvalidArgument, "workspace_key is invalid")
	}
	excludeMission := strings.TrimSpace(excludeMissionID)
	exclude := strings.TrimSpace(excludeSlot)
	var (
		out   protocol.RunningWorkspaceSession
		found bool
	)
	err := h.st.Read(ctx, func(q *store.Queries) error {
		missions, err := q.ListMissions(ctx)
		if err != nil {
			return err
		}
		for _, mission := range missions {
			if mission.State == "archived" || mission.WorkspaceKey != workspaceKey {
				continue
			}
			sessions, err := q.ListSessionsByMission(ctx, mission.ID)
			if err != nil {
				return err
			}
			for _, sess := range sessions {
				if !sess.Active || sess.State != "running" {
					continue
				}
				slot := strings.TrimSpace(sess.Slot)
				if mission.ID == excludeMission && slot == exclude {
					continue
				}
				display := slot
				role, roleErr := q.GetRole(ctx, sess.Slot)
				if roleErr == nil {
					if name := strings.TrimSpace(role.DisplayName); name != "" {
						display = name
					}
				} else if !errors.Is(roleErr, store.ErrNotFound) {
					return roleErr
				}
				out = protocol.RunningWorkspaceSession{
					MissionID:    mission.ID,
					MissionTitle: strings.TrimSpace(mission.Title),
					Slot:         slot,
					DisplayName:  display,
					SessionID:    sess.ID,
					State:        sess.State,
				}
				found = true
				return nil
			}
		}
		return nil
	})
	if err != nil {
		var pe *protocol.Error
		if errors.As(err, &pe) {
			return protocol.RunningWorkspaceSession{}, false, pe
		}
		return protocol.RunningWorkspaceSession{}, false, protocol.E(protocol.CodeUnavailable, "running workspace session lookup unavailable")
	}
	return out, found, nil
}
