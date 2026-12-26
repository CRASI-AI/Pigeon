package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

func roleInt(v int) *int    { return &v }
func roleBool(v bool) *bool { return &v }

func roleEventsOfKind(t *testing.T, st *store.Store, kind string) []store.Event {
	t.Helper()
	var out []store.Event
	if err := st.Read(context.Background(), func(q *store.Queries) error {
		events, err := q.ListEvents(context.Background(), 0, 1000)
		if err != nil {
			return err
		}
		for _, event := range events {
			if event.Kind == kind {
				out = append(out, event)
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("list %s events: %v", kind, err)
	}
	return out
}

func TestRoleCommandLifecycleEventsAndSnapshot(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	dev, _ := pairTestDevice(t, e, "workstation", "macos")

	snap, err := e.h.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if snap.Roles == nil || len(snap.Roles) != 0 {
		t.Fatalf("initial snapshot roles = %#v, want non-nil empty slice", snap.Roles)
	}
	initialSessions := len(snap.Sessions)
	if initialSessions == 0 {
		t.Fatal("test environment has no active session")
	}

	create := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "role_upsert_1", Action: protocol.CommandUpsertRole,
		ExpectedRev: 0, Slot: "alpha", DisplayName: " 甲角色 \n",
		Description: "  检查质量  ", ColorToken: " PINK ", ProviderKind: "provider-a",
		SortOrder: roleInt(4), Enabled: roleBool(true),
	}
	resp, err := e.h.HandleDeviceCommand(ctx, dev.ID, create)
	if err != nil {
		t.Fatalf("upsert create: %v", err)
	}
	if resp.Status != protocol.StatusOK || resp.Replay || resp.EventSeq == 0 {
		t.Fatalf("upsert create response = %+v", resp)
	}
	var created protocol.RoleProfile
	if err := json.Unmarshal(resp.Result, &created); err != nil {
		t.Fatalf("decode role result: %v (%s)", err, resp.Result)
	}
	if created.Slot != "alpha" || created.DisplayName != "甲角色" || created.Description != "检查质量" {
		t.Fatalf("created role = %+v", created)
	}
	if created.ColorToken != "pink" || created.ProviderKind != "provider-a" ||
		created.SortOrder != 4 || !created.Enabled || created.Rev != 1 {
		t.Fatalf("created role fields = %+v", created)
	}
	if created.CreatedAt == "" || created.UpdatedAt == "" {
		t.Fatalf("created role has no timestamps: %+v", created)
	}

	upserts := roleEventsOfKind(t, e.st, "role.upserted")
	if len(upserts) != 1 {
		t.Fatalf("role.upserted event count = %d, want 1", len(upserts))
	}
	ev := upserts[0]
	if ev.Seq != resp.EventSeq || ev.EntityRef != "alpha" || ev.EntityRev != 1 {
		t.Fatalf("role.upserted event = %+v, response event seq = %d", ev, resp.EventSeq)
	}
	var projected protocol.RoleProfile
	if err := json.Unmarshal([]byte(ev.ProjectionJSON), &projected); err != nil {
		t.Fatalf("decode role projection: %v", err)
	}
	if projected != created {
		t.Fatalf("role projection = %+v, want %+v", projected, created)
	}

	snap, err = e.h.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot after upsert: %v", err)
	}
	if len(snap.Roles) != 1 || snap.Roles[0] != created {
		t.Fatalf("snapshot roles = %+v, want %+v", snap.Roles, created)
	}

	// The identical msg_id replays the original receipt and does not write
	// another event.
	replayed, err := e.h.HandleDeviceCommand(ctx, dev.ID, create)
	if err != nil || !replayed.Replay || string(replayed.Result) != string(resp.Result) {
		t.Fatalf("role upsert replay = %+v err=%v", replayed, err)
	}
	if got := len(roleEventsOfKind(t, e.st, "role.upserted")); got != 1 {
		t.Fatalf("replay added an event; count = %d", got)
	}

	staleCreate := create
	staleCreate.MsgID = "role_upsert_stale_create"
	staleCreate.DisplayName = "另一个"
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, staleCreate); err == nil {
		t.Fatal("upsert with expected_rev 0 for an existing slot was accepted")
	} else {
		requireProtocolCode(t, err, protocol.CodeStaleRev)
	}

	update := create
	update.MsgID = "role_upsert_2"
	update.ExpectedRev = 1
	update.DisplayName = "乙角色"
	update.Description = ""
	update.ColorToken = "green"
	update.ProviderKind = ""
	update.SortOrder = roleInt(7)
	update.Enabled = roleBool(false)
	updatedResp, err := e.h.HandleDeviceCommand(ctx, dev.ID, update)
	if err != nil {
		t.Fatalf("upsert update: %v", err)
	}
	var updated protocol.RoleProfile
	if err := json.Unmarshal(updatedResp.Result, &updated); err != nil {
		t.Fatalf("decode updated role: %v", err)
	}
	if updated.Rev != 2 || updated.DisplayName != "乙角色" || updated.Description != "" ||
		updated.ColorToken != "green" || updated.ProviderKind != "" ||
		updated.SortOrder != 7 || updated.Enabled {
		t.Fatalf("updated role = %+v", updated)
	}
	upserts = roleEventsOfKind(t, e.st, "role.upserted")
	if len(upserts) != 2 || upserts[1].EntityRev != 2 || upserts[1].EntityRef != "alpha" {
		t.Fatalf("second role.upserted event = %+v", upserts)
	}

	conflict := update
	conflict.DisplayName = "不同内容"
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, conflict); err == nil {
		t.Fatal("same msg_id with different role payload was accepted")
	} else {
		requireProtocolCode(t, err, protocol.CodeIDConflict)
	}

	deleteStale := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "role_delete_stale", Action: protocol.CommandDeleteRole,
		ExpectedRev: 1, Slot: "alpha",
	}
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, deleteStale); err == nil {
		t.Fatal("stale delete was accepted")
	} else {
		requireProtocolCode(t, err, protocol.CodeStaleRev)
	}

	remove := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "role_delete_1", Action: protocol.CommandDeleteRole,
		ExpectedRev: 2, Slot: "alpha",
	}
	removeResp, err := e.h.HandleDeviceCommand(ctx, dev.ID, remove)
	if err != nil {
		t.Fatalf("delete role: %v", err)
	}
	if removeResp.Status != protocol.StatusOK || removeResp.EventSeq == 0 {
		t.Fatalf("delete response = %+v", removeResp)
	}
	deleted := roleEventsOfKind(t, e.st, "role.deleted")
	if len(deleted) != 1 {
		t.Fatalf("role.deleted event count = %d, want 1", len(deleted))
	}
	if deleted[0].EntityRef != "alpha" || deleted[0].EntityRev != 3 || deleted[0].Seq != removeResp.EventSeq {
		t.Fatalf("role.deleted event = %+v", deleted[0])
	}
	var deleteProjection map[string]any
	if err := json.Unmarshal([]byte(deleted[0].ProjectionJSON), &deleteProjection); err != nil {
		t.Fatalf("decode delete projection: %v", err)
	}
	if deleteProjection["deleted"] != true {
		t.Fatalf("delete projection = %v", deleteProjection)
	}

	snap, err = e.h.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot after delete: %v", err)
	}
	if snap.Roles == nil || len(snap.Roles) != 0 {
		t.Fatalf("snapshot roles after delete = %#v", snap.Roles)
	}
	if len(snap.Sessions) != initialSessions {
		t.Fatalf("deleting a role changed sessions: %d -> %d", initialSessions, len(snap.Sessions))
	}
	if len(snap.Missions) == 0 {
		t.Fatal("deleting a role removed missions")
	}

	// Deleting a role is replayable after the row is gone.
	replayedDelete, err := e.h.HandleDeviceCommand(ctx, dev.ID, remove)
	if err != nil || !replayedDelete.Replay || string(replayedDelete.Result) != string(removeResp.Result) {
		t.Fatalf("delete replay = %+v err=%v", replayedDelete, err)
	}

	recreate := create
	recreate.MsgID = "role_upsert_3"
	recreate.ExpectedRev = 0
	recreate.DisplayName = "重建"
	recreatedResp, err := e.h.HandleDeviceCommand(ctx, dev.ID, recreate)
	if err != nil {
		t.Fatalf("recreate role: %v", err)
	}
	var recreated protocol.RoleProfile
	if err := json.Unmarshal(recreatedResp.Result, &recreated); err != nil {
		t.Fatalf("decode recreated role: %v", err)
	}
	if recreated.Rev != 1 {
		t.Fatalf("recreated slot rev = %d, want 1", recreated.Rev)
	}
}

func TestRoleCommandValidationAndDefaults(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	dev, _ := pairTestDevice(t, e, "workstation", "macos")

	base := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "role_validation_base", Action: protocol.CommandUpsertRole,
		ExpectedRev: 0, Slot: "beta", DisplayName: "测试官",
	}
	cases := []struct {
		name   string
		mutate func(*protocol.DeviceCommand)
	}{
		{"bad slot", func(c *protocol.DeviceCommand) { c.Slot = "Bad Slot" }},
		{"slot too long", func(c *protocol.DeviceCommand) { c.Slot = strings.Repeat("a", 65) }},
		{"empty display name", func(c *protocol.DeviceCommand) { c.DisplayName = " \t\n" }},
		{"display name too long", func(c *protocol.DeviceCommand) { c.DisplayName = strings.Repeat("界", 65) }},
		{"description too long", func(c *protocol.DeviceCommand) { c.Description = strings.Repeat("x", 241) }},
		{"color not allowed", func(c *protocol.DeviceCommand) { c.ColorToken = "red" }},
		{"engine invalid", func(c *protocol.DeviceCommand) { c.ProviderKind = "Bad Kind" }},
		{"engine too long", func(c *protocol.DeviceCommand) { c.ProviderKind = strings.Repeat("a", 33) }},
	}
	for i, tc := range cases {
		cmd := base
		cmd.MsgID = fmt.Sprintf("role_validation_%d", i)
		tc.mutate(&cmd)
		if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, cmd); err == nil {
			t.Fatalf("%s: invalid role command was accepted", tc.name)
		} else {
			requireProtocolCode(t, err, protocol.CodeInvalidArgument)
		}
	}

	// Empty color and optional fields use the documented defaults.
	created, err := e.h.HandleDeviceCommand(ctx, dev.ID, base)
	if err != nil {
		t.Fatalf("valid role with defaults: %v", err)
	}
	var role protocol.RoleProfile
	if err := json.Unmarshal(created.Result, &role); err != nil {
		t.Fatalf("decode role: %v", err)
	}
	if role.ColorToken != "blue" || role.ProviderKind != "" || role.SortOrder != 0 || !role.Enabled {
		t.Fatalf("defaulted role = %+v", role)
	}

	boundary := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "role_validation_boundary", Action: protocol.CommandUpsertRole,
		ExpectedRev: 0, Slot: strings.Repeat("b", 64), DisplayName: strings.Repeat("界", 64),
		Description: strings.Repeat("x", 240), ColorToken: "indigo",
	}
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, boundary); err != nil {
		t.Fatalf("valid boundary-length role: %v", err)
	}

	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
		V: protocol.Version, MsgID: "role_delete_missing", Action: protocol.CommandDeleteRole,
		ExpectedRev: 0, Slot: "missing",
	}); err == nil {
		t.Fatal("deleting a missing role was accepted")
	} else {
		requireProtocolCode(t, err, protocol.CodeNotFound)
	}
}

func TestRoleCommandsRespectGlobalStop(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	dev, _ := pairTestDevice(t, e, "workstation", "macos")
	if _, err := e.h.Stop(ctx, "role stop test"); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	cmd := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "role_stopped_1", Action: protocol.CommandUpsertRole,
		ExpectedRev: 0, Slot: "alpha", DisplayName: "甲",
	}
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, cmd); err == nil {
		t.Fatal("role upsert while stopped was accepted")
	} else {
		requireProtocolCode(t, err, protocol.CodeStopped)
	}
	snap, err := e.h.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(snap.Roles) != 0 {
		t.Fatalf("stopped upsert wrote roles: %+v", snap.Roles)
	}
}

func TestEnsureDefaultRolesSeedsOnceAndNeverResurrects(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	seeds := []protocol.RoleProfile{
		{Slot: "alpha", DisplayName: "甲", ColorToken: "indigo", ProviderKind: "provider-a", SortOrder: 2, Enabled: true},
		{Slot: "beta", DisplayName: "乙", ColorToken: "purple", SortOrder: 1, Enabled: true},
	}
	if err := e.h.EnsureDefaultRoles(ctx, seeds); err != nil {
		t.Fatalf("EnsureDefaultRoles: %v", err)
	}
	if err := e.h.EnsureDefaultRoles(ctx, seeds); err != nil {
		t.Fatalf("second EnsureDefaultRoles: %v", err)
	}
	snap, err := e.h.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(snap.Roles) != 2 {
		t.Fatalf("seeded roles = %+v", snap.Roles)
	}
	if snap.Roles[0].Slot != "beta" || snap.Roles[1].Slot != "alpha" {
		t.Fatalf("seeded roles are not in sort_order order: %+v", snap.Roles)
	}
	for _, role := range snap.Roles {
		if role.Rev != 1 || role.CreatedAt == "" || !role.Enabled {
			t.Fatalf("seeded role = %+v", role)
		}
	}
	if got := len(roleEventsOfKind(t, e.st, "role.upserted")); got != 2 {
		t.Fatalf("seed events = %d, want 2", got)
	}

	dev, _ := pairTestDevice(t, e, "workstation", "macos")
	for i, role := range snap.Roles {
		_, err := e.h.HandleDeviceCommand(ctx, dev.ID, protocol.DeviceCommand{
			V: protocol.Version, MsgID: fmt.Sprintf("role_seed_delete_%d", i),
			Action: protocol.CommandDeleteRole, ExpectedRev: role.Rev, Slot: role.Slot,
		})
		if err != nil {
			t.Fatalf("delete seeded role %s: %v", role.Slot, err)
		}
	}
	snap, err = e.h.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot after delete: %v", err)
	}
	if snap.Roles == nil || len(snap.Roles) != 0 {
		t.Fatalf("roles after deleting seeds = %#v", snap.Roles)
	}

	// The table is empty again, but the event history proves the operator
	// deliberately cleared it. Startup seeding must not resurrect presets.
	if err := e.h.EnsureDefaultRoles(ctx, seeds); err != nil {
		t.Fatalf("EnsureDefaultRoles after deletion: %v", err)
	}
	snap, err = e.h.Snapshot(ctx)
	if err != nil {
		t.Fatalf("final Snapshot: %v", err)
	}
	if len(snap.Roles) != 0 {
		t.Fatalf("EnsureDefaultRoles resurrected deleted roles: %+v", snap.Roles)
	}
}

func TestRolesChangedHookRunsAfterCommit(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	dev, _ := pairTestDevice(t, e, "workstation", "macos")

	type hookResult struct {
		roles []protocol.RoleProfile
		err   error
	}
	hits := make(chan hookResult, 4)
	e.h.SetRolesChangedHook(func() {
		snap, err := e.h.Snapshot(context.Background())
		hits <- hookResult{roles: snap.Roles, err: err}
	})
	waitHook := func(what string) hookResult {
		t.Helper()
		select {
		case got := <-hits:
			if got.err != nil {
				t.Fatalf("%s hook snapshot: %v", what, got.err)
			}
			return got
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for roles-changed hook after %s", what)
			return hookResult{}
		}
	}

	create := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "role_hook_upsert", Action: protocol.CommandUpsertRole,
		ExpectedRev: 0, Slot: "alpha", DisplayName: "甲", ColorToken: "pink",
		SortOrder: roleInt(1), Enabled: roleBool(true),
	}
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, create); err != nil {
		t.Fatalf("upsert for hook: %v", err)
	}
	got := waitHook("upsert")
	if len(got.roles) != 1 || got.roles[0].Slot != "alpha" {
		t.Fatalf("hook observed roles = %+v, want committed alpha", got.roles)
	}

	remove := protocol.DeviceCommand{
		V: protocol.Version, MsgID: "role_hook_delete", Action: protocol.CommandDeleteRole,
		ExpectedRev: 1, Slot: "alpha",
	}
	if _, err := e.h.HandleDeviceCommand(ctx, dev.ID, remove); err != nil {
		t.Fatalf("delete for hook: %v", err)
	}
	got = waitHook("delete")
	if len(got.roles) != 0 {
		t.Fatalf("hook observed roles after delete = %+v", got.roles)
	}
}
