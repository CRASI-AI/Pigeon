package core

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

const (
	roleDisplayNameLimit = 64
	roleDescriptionLimit = 240
)

var (
	roleSlotPattern   = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,63}$`)
	roleEnginePattern = regexp.MustCompile(`^[a-z0-9._-]{1,32}$`)
)

var roleColorTokens = map[string]struct{}{
	"indigo": {}, "purple": {}, "orange": {}, "teal": {}, "blue": {}, "pink": {}, "green": {},
}

// RoleProfile is the protocol projection used by role commands and startup
// seeding. It stays an alias so the domain layer has one shared shape.
type RoleProfile = protocol.RoleProfile

type roleFields struct {
	DisplayName            string
	Description            string
	ColorToken             string
	ProviderKind           string
	DefaultModel           string
	DefaultReasoningEffort string
	DefaultPermission      string
	DefaultSessionMode     string
}

func normalizedRoleFields(cmd protocol.DeviceCommand) (roleFields, *protocol.Error) {
	if !roleSlotPattern.MatchString(cmd.Slot) {
		return roleFields{}, protocol.E(protocol.CodeInvalidArgument, "slot must match ^[a-z][a-z0-9._-]{0,63}$")
	}
	name := strings.TrimSpace(cmd.DisplayName)
	if name == "" || utf8.RuneCountInString(name) > roleDisplayNameLimit {
		return roleFields{}, protocol.E(protocol.CodeInvalidArgument, "display_name must be non-empty and at most 64 characters")
	}
	description := strings.TrimSpace(cmd.Description)
	if utf8.RuneCountInString(description) > roleDescriptionLimit {
		return roleFields{}, protocol.E(protocol.CodeInvalidArgument, "description must be at most 240 characters")
	}
	color := strings.ToLower(strings.TrimSpace(cmd.ColorToken))
	if color == "" {
		color = "blue"
	}
	if _, ok := roleColorTokens[color]; !ok {
		return roleFields{}, protocol.E(protocol.CodeInvalidArgument,
			"color_token must be one of indigo, purple, orange, teal, blue, pink, green")
	}
	engine := strings.TrimSpace(cmd.ProviderKind)
	if engine != "" && !roleEnginePattern.MatchString(engine) {
		return roleFields{}, protocol.E(protocol.CodeInvalidArgument,
			"provider_kind must be empty or match ^[a-z0-9._-]{1,32}$")
	}
	model := strings.TrimSpace(cmd.DefaultModel)
	if model != "" && !protocol.IsSafeRef(model, 256) {
		return roleFields{}, protocol.E(protocol.CodeInvalidArgument,
			"default_model must be empty or a safe reference of at most 256 bytes")
	}
	effort := strings.TrimSpace(cmd.DefaultReasoningEffort)
	if effort != "" && !protocol.IsSafeRef(effort, 64) {
		return roleFields{}, protocol.E(protocol.CodeInvalidArgument,
			"default_reasoning_effort must be empty or a safe reference of at most 64 bytes")
	}
	permission := strings.ToLower(strings.TrimSpace(cmd.DefaultPermission))
	switch permission {
	case "", "readonly", "workspace", "elevated_once":
	default:
		return roleFields{}, protocol.E(protocol.CodeInvalidArgument,
			"default_permission must be empty, readonly, workspace, or elevated_once")
	}
	sessionMode := strings.ToLower(strings.TrimSpace(cmd.DefaultSessionMode))
	switch sessionMode {
	case "", "resume", "new":
	default:
		return roleFields{}, protocol.E(protocol.CodeInvalidArgument,
			"default_session_mode must be empty, resume, or new")
	}
	return roleFields{
		DisplayName: name, Description: description, ColorToken: color, ProviderKind: engine,
		DefaultModel: model, DefaultReasoningEffort: effort, DefaultPermission: permission,
		DefaultSessionMode: sessionMode,
	}, nil
}

func roleProfileView(r store.RoleProfile) protocol.RoleProfile {
	return protocol.RoleProfile{
		Slot: r.Slot, DisplayName: r.DisplayName, Description: r.Description,
		ColorToken: r.ColorToken, ProviderKind: r.ProviderKind, SortOrder: r.SortOrder,
		DefaultModel: r.DefaultModel, DefaultReasoningEffort: r.DefaultReasoningEffort,
		DefaultPermission:  r.DefaultPermission,
		DefaultSessionMode: r.DefaultSessionMode,
		Enabled:            r.Enabled, Rev: r.Rev,
		CreatedAt: nowRFC(r.CreatedAt), UpdatedAt: nowRFC(r.UpdatedAt),
	}
}

// ListRoles returns the durable role table in display order.
func (h *Hub) ListRoles(ctx context.Context) ([]protocol.RoleProfile, error) {
	var rows []store.RoleProfile
	err := h.st.Read(ctx, func(q *store.Queries) error {
		var err error
		rows, err = q.ListRoles(ctx)
		return err
	})
	if err != nil {
		return nil, protocol.E(protocol.CodeUnavailable, "roles unavailable")
	}
	out := make([]protocol.RoleProfile, 0, len(rows))
	for _, row := range rows {
		out = append(out, roleProfileView(row))
	}
	return out, nil
}

func (h *Hub) commandUpsertRole(ctx context.Context, deviceID string, cmd protocol.DeviceCommand) (protocol.CommandResponse, error) {
	hash, pe := commandRequestHash(cmd)
	if pe != nil {
		return protocol.CommandResponse{}, pe
	}
	principal := "device:" + deviceID
	var out protocol.CommandResponse
	changed := false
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
		fields, pe := normalizedRoleFields(cmd)
		if pe != nil {
			return pe
		}
		current, err := q.GetRole(ctx, cmd.Slot)
		exists := err == nil
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		now := h.nowMS()
		var row store.RoleProfile
		if exists {
			if cmd.ExpectedRev != current.Rev {
				return protocol.E(protocol.CodeStaleRev, "role revision is stale")
			}
			row = current
			row.DisplayName = fields.DisplayName
			row.Description = fields.Description
			row.ColorToken = fields.ColorToken
			row.ProviderKind = fields.ProviderKind
			row.DefaultModel = fields.DefaultModel
			row.DefaultReasoningEffort = fields.DefaultReasoningEffort
			row.DefaultPermission = fields.DefaultPermission
			row.DefaultSessionMode = fields.DefaultSessionMode
			if cmd.SortOrder != nil {
				row.SortOrder = *cmd.SortOrder
			}
			if cmd.Enabled != nil {
				row.Enabled = *cmd.Enabled
			}
			row.Rev = current.Rev + 1
			row.UpdatedAt = now
			if err := q.UpdateRole(ctx, row); err != nil {
				return err
			}
		} else {
			if cmd.ExpectedRev != 0 {
				return protocol.E(protocol.CodeStaleRev, "creating a role requires expected_rev 0")
			}
			sortOrder := 0
			if cmd.SortOrder != nil {
				sortOrder = *cmd.SortOrder
			}
			enabled := true
			if cmd.Enabled != nil {
				enabled = *cmd.Enabled
			}
			row = store.RoleProfile{
				Slot: cmd.Slot, DisplayName: fields.DisplayName, Description: fields.Description,
				ColorToken: fields.ColorToken, ProviderKind: fields.ProviderKind,
				DefaultModel: fields.DefaultModel, DefaultReasoningEffort: fields.DefaultReasoningEffort,
				DefaultPermission:  fields.DefaultPermission,
				DefaultSessionMode: fields.DefaultSessionMode,
				SortOrder:          sortOrder, Enabled: enabled, Rev: 1, CreatedAt: now, UpdatedAt: now,
			}
			if err := q.InsertRole(ctx, row); err != nil {
				return err
			}
		}
		view := roleProfileView(row)
		evt := &store.Event{
			Kind: "role.upserted", EntityRef: row.Slot, EntityRev: row.Rev,
			ProjectionJSON: string(marshalRaw(view)), At: now,
		}
		if err := q.AppendEvent(ctx, evt); err != nil {
			return err
		}
		resp := commandOK(cmd, view, evt.Seq, false)
		if err := h.insertCommandOpTx(ctx, q, principal, cmd, hash, ctrl.Epoch, resp, now); err != nil {
			return err
		}
		out = resp
		changed = true
		return nil
	})
	if err != nil {
		return protocol.CommandResponse{}, err
	}
	if changed {
		h.notify.Broadcast()
		h.fireRolesChanged()
	}
	return out, nil
}

func (h *Hub) commandDeleteRole(ctx context.Context, deviceID string, cmd protocol.DeviceCommand) (protocol.CommandResponse, error) {
	hash, pe := commandRequestHash(cmd)
	if pe != nil {
		return protocol.CommandResponse{}, pe
	}
	principal := "device:" + deviceID
	var out protocol.CommandResponse
	changed := false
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
		if !roleSlotPattern.MatchString(cmd.Slot) {
			return protocol.E(protocol.CodeInvalidArgument, "slot must match ^[a-z][a-z0-9._-]{0,63}$")
		}
		current, err := q.GetRole(ctx, cmd.Slot)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.E(protocol.CodeNotFound, "role not found")
		}
		if err != nil {
			return err
		}
		if cmd.ExpectedRev != current.Rev {
			return protocol.E(protocol.CodeStaleRev, "role revision is stale")
		}
		if err := q.DeleteRole(ctx, cmd.Slot); err != nil {
			return err
		}
		now := h.nowMS()
		nextRev := current.Rev + 1
		evt := &store.Event{
			Kind: "role.deleted", EntityRef: cmd.Slot, EntityRev: nextRev,
			ProjectionJSON: string(marshalRaw(map[string]any{
				"slot": cmd.Slot, "rev": nextRev, "deleted": true,
			})), At: now,
		}
		if err := q.AppendEvent(ctx, evt); err != nil {
			return err
		}
		resp := commandOK(cmd, map[string]any{
			"slot": cmd.Slot, "rev": nextRev, "deleted": true,
		}, evt.Seq, false)
		if err := h.insertCommandOpTx(ctx, q, principal, cmd, hash, ctrl.Epoch, resp, now); err != nil {
			return err
		}
		out = resp
		changed = true
		return nil
	})
	if err != nil {
		return protocol.CommandResponse{}, err
	}
	if changed {
		h.notify.Broadcast()
		h.fireRolesChanged()
	}
	return out, nil
}

// EnsureDefaultRoles inserts the supplied starter profiles exactly once. An
// empty table is not enough: any historical role event means the operator has
// already managed the list, so startup must not resurrect deleted presets.
func (h *Hub) EnsureDefaultRoles(ctx context.Context, seeds []RoleProfile) error {
	if len(seeds) == 0 {
		return nil
	}
	prepared := make([]store.RoleProfile, 0, len(seeds))
	seen := make(map[string]struct{}, len(seeds))
	for _, seed := range seeds {
		fields, pe := normalizedRoleFields(protocol.DeviceCommand{
			Slot: seed.Slot, DisplayName: seed.DisplayName, Description: seed.Description,
			ColorToken: seed.ColorToken, ProviderKind: seed.ProviderKind,
			DefaultModel: seed.DefaultModel, DefaultReasoningEffort: seed.DefaultReasoningEffort,
			DefaultPermission:  seed.DefaultPermission,
			DefaultSessionMode: seed.DefaultSessionMode,
		})
		if pe != nil {
			return pe
		}
		if _, ok := seen[seed.Slot]; ok {
			return protocol.E(protocol.CodeInvalidArgument, "duplicate role seed slot")
		}
		seen[seed.Slot] = struct{}{}
		prepared = append(prepared, store.RoleProfile{
			Slot: seed.Slot, DisplayName: fields.DisplayName, Description: fields.Description,
			ColorToken: fields.ColorToken, ProviderKind: fields.ProviderKind,
			DefaultModel: fields.DefaultModel, DefaultReasoningEffort: fields.DefaultReasoningEffort,
			DefaultPermission:  fields.DefaultPermission,
			DefaultSessionMode: fields.DefaultSessionMode,
			SortOrder:          seed.SortOrder, Enabled: seed.Enabled, Rev: 1,
		})
	}

	changed := false
	err := h.st.Write(ctx, func(q *store.Queries) error {
		count, err := q.CountRoles(ctx)
		if err != nil {
			return err
		}
		if count != 0 {
			return nil
		}
		history, err := q.HasRoleHistory(ctx)
		if err != nil {
			return err
		}
		if history {
			return nil
		}
		now := h.nowMS()
		for i := range prepared {
			row := prepared[i]
			row.CreatedAt = now
			row.UpdatedAt = now
			if err := q.InsertRole(ctx, row); err != nil {
				return err
			}
			view := roleProfileView(row)
			evt := &store.Event{
				Kind: "role.upserted", EntityRef: row.Slot, EntityRev: row.Rev,
				ProjectionJSON: string(marshalRaw(view)), At: now,
			}
			if err := q.AppendEvent(ctx, evt); err != nil {
				return err
			}
		}
		changed = true
		return nil
	})
	if err != nil {
		return err
	}
	if changed {
		h.notify.Broadcast()
		h.fireRolesChanged()
	}
	return nil
}
