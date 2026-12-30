package core

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

func insertWave5OMessage(t *testing.T, env *testEnv, id, author, kind, body string, at int64) {
	t.Helper()
	if err := env.st.Write(context.Background(), func(q *store.Queries) error {
		return q.InsertMessage(context.Background(), store.Message{
			ID: id, MissionID: env.mission.ID, AuthorID: author, Kind: kind,
			BodyJSON: body, OpID: "op_" + id, CreatedAt: at,
		})
	}); err != nil {
		t.Fatalf("insert message %s: %v", id, err)
	}
}

func TestRecentSiblingContextFiltersProgressOwnMessagesAndPreservesOrder(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	ctx := context.Background()
	if err := env.h.EnsureDefaultRoles(ctx, []protocol.RoleProfile{
		{Slot: "observer", DisplayName: "观察者", ColorToken: "blue", Enabled: true},
		{Slot: "builder", DisplayName: "施工者", ColorToken: "green", Enabled: true},
	}); err != nil {
		t.Fatalf("seed roles: %v", err)
	}
	insertWave5OMessage(t, env, "msg_own_done", "builder", "report.done",
		`{"kind":"done","outcome":"自己的旧结论"}`, 100)
	insertWave5OMessage(t, env, "msg_progress", "observer", "report.progress",
		`{"kind":"progress","phase":"执行","text":"过程噪音"}`, 110)
	insertWave5OMessage(t, env, "msg_external", "observer", "report.done",
		`{"kind":"done","outcome":"【外部会话同步】\n观察结论：编号从 5 开始"}`, 120)
	insertWave5OMessage(t, env, "msg_human", "device:human", "chat.human",
		`{"text":"人工决策：保留旧接口兼容"}`, 130)
	insertWave5OMessage(t, env, "msg_unknown", "reviewer-x", "report.done",
		`{"kind":"done","outcome":"未登记角色的结论"}`, 140)
	insertWave5OMessage(t, env, "msg_own_chat", "builder", "chat.human",
		`{"text":"自己的群聊"}`, 150)

	got, err := env.h.RecentSiblingContext(ctx, env.mission.ID, "builder")
	if err != nil {
		t.Fatalf("RecentSiblingContext: %v", err)
	}
	for _, present := range []string{
		"观察者：", "【外部会话同步】", "观察结论：编号从 5 开始",
		"用户：人工决策：保留旧接口兼容", "reviewer-x：", "未登记角色的结论",
	} {
		if !strings.Contains(got, present) {
			t.Fatalf("sibling context missing %q: %q", present, got)
		}
	}
	for _, absent := range []string{"自己的旧结论", "过程噪音", "自己的群聊", "device:human"} {
		if strings.Contains(got, absent) {
			t.Fatalf("sibling context leaked %q: %q", absent, got)
		}
	}
	first := strings.Index(got, "观察者：")
	second := strings.Index(got, "用户：")
	third := strings.Index(got, "reviewer-x：")
	if first < 0 || second < 0 || third < 0 || !(first < second && second < third) {
		t.Fatalf("sibling context is not chronological: %q", got)
	}

	emptyEnv := newTestEnv(t, nil, nil)
	insertWave5OMessage(t, emptyEnv, "msg_only_own", "builder", "report.done",
		`{"kind":"done","outcome":"只有自己"}`, 100)
	empty, err := emptyEnv.h.RecentSiblingContext(ctx, emptyEnv.mission.ID, "builder")
	if err != nil {
		t.Fatalf("RecentSiblingContext empty: %v", err)
	}
	if empty != "" {
		t.Fatalf("no sibling context = %q, want empty", empty)
	}
}

func TestRecentSiblingContextIsBoundedAndUTF8Safe(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	ctx := context.Background()
	if err := env.h.EnsureDefaultRoles(ctx, []protocol.RoleProfile{
		{Slot: "observer", DisplayName: "观察者", ColorToken: "blue", Enabled: true},
	}); err != nil {
		t.Fatalf("seed roles: %v", err)
	}
	insertWave5OMessage(t, env, "msg_long", "observer", "report.done",
		fmt.Sprintf(`{"kind":"done","outcome":"%s"}`, strings.Repeat("界", 500)), 100)
	long, err := env.h.RecentSiblingContext(ctx, env.mission.ID, "builder")
	if err != nil {
		t.Fatalf("RecentSiblingContext long: %v", err)
	}
	if long == "" || len([]byte(long)) > recentSiblingEntryBytes {
		t.Fatalf("long sibling entry bytes = %d, want 1..%d", len([]byte(long)), recentSiblingEntryBytes)
	}
	if !utf8.ValidString(long) {
		t.Fatalf("long sibling entry is not valid UTF-8")
	}
	if !strings.HasPrefix(long, "观察者：") {
		t.Fatalf("long sibling entry lost role label: %q", long)
	}

	recentEnv := newTestEnv(t, nil, nil)
	if err := recentEnv.h.EnsureDefaultRoles(ctx, []protocol.RoleProfile{
		{Slot: "observer", DisplayName: "观察者", ColorToken: "blue", Enabled: true},
	}); err != nil {
		t.Fatalf("seed roles: %v", err)
	}
	for i := 1; i <= 8; i++ {
		body := fmt.Sprintf("条目%d", i)
		insertWave5OMessage(t, recentEnv, fmt.Sprintf("msg_short_%d", i), "observer", "report.done",
			fmt.Sprintf(`{"kind":"done","outcome":"%s"}`, body), int64(100+i))
	}
	recent, err := recentEnv.h.RecentSiblingContext(ctx, recentEnv.mission.ID, "builder")
	if err != nil {
		t.Fatalf("RecentSiblingContext recent: %v", err)
	}
	if len([]byte(recent)) > recentSiblingTotalBytes || !utf8.ValidString(recent) {
		t.Fatalf("recent sibling context bytes=%d valid=%v", len([]byte(recent)), utf8.ValidString(recent))
	}
	for _, absent := range []string{"条目1", "条目2"} {
		if strings.Contains(recent, absent) {
			t.Fatalf("sibling context kept older than last six: %q", recent)
		}
	}
	lastIndex := -1
	for i := 3; i <= 8; i++ {
		index := strings.Index(recent, fmt.Sprintf("条目%d", i))
		if index <= lastIndex {
			t.Fatalf("recent sibling entries out of order or missing at %d: %q", i, recent)
		}
		lastIndex = index
	}

	totalEnv := newTestEnv(t, nil, nil)
	if err := totalEnv.h.EnsureDefaultRoles(ctx, []protocol.RoleProfile{
		{Slot: "observer", DisplayName: "观察者", ColorToken: "blue", Enabled: true},
	}); err != nil {
		t.Fatalf("seed roles: %v", err)
	}
	for i := 1; i <= 6; i++ {
		text := fmt.Sprintf("标记%d：", i) + strings.Repeat("字", 200)
		insertWave5OMessage(t, totalEnv, fmt.Sprintf("msg_total_%d", i), "observer", "report.done",
			fmt.Sprintf(`{"kind":"done","outcome":"%s"}`, text), int64(100+i))
	}
	bounded, err := totalEnv.h.RecentSiblingContext(ctx, totalEnv.mission.ID, "builder")
	if err != nil {
		t.Fatalf("RecentSiblingContext bounded: %v", err)
	}
	if len([]byte(bounded)) > recentSiblingTotalBytes || !utf8.ValidString(bounded) {
		t.Fatalf("bounded sibling context bytes=%d valid=%v", len([]byte(bounded)), utf8.ValidString(bounded))
	}
	if !strings.Contains(bounded, "标记6") {
		t.Fatalf("bounded sibling context dropped newest entry: %q", bounded)
	}
}

func TestListRunningWorkspaceSessionsFiltersArchivedIdleAndOwnSlot(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	ctx := context.Background()
	if err := env.h.EnsureDefaultRoles(ctx, []protocol.RoleProfile{
		{Slot: "observer", DisplayName: "观察者", ColorToken: "blue", Enabled: true},
		{Slot: "builder", DisplayName: "施工者", ColorToken: "green", Enabled: true},
	}); err != nil {
		t.Fatalf("seed roles: %v", err)
	}
	sharedKey := "repo:wave5o-shared"
	otherKey := "repo:wave5o-other"
	createMission := func(title, key string) string {
		t.Helper()
		mission, err := env.h.CreateMission(ctx, CreateMissionInput{
			Title: title, WorkspaceKey: key, TemplateRef: "core/0.1",
		})
		if err != nil {
			t.Fatalf("CreateMission %s: %v", title, err)
		}
		return mission.ID
	}
	missionA := createMission("议题甲", sharedKey)
	missionArchived := createMission("归档议题", sharedKey)
	missionOther := createMission("其他工作区", otherKey)
	if err := env.st.Write(ctx, func(q *store.Queries) error {
		m, err := q.GetMission(ctx, missionArchived)
		if err != nil {
			return err
		}
		m.State = "archived"
		return q.SaveMission(ctx, m)
	}); err != nil {
		t.Fatalf("archive mission: %v", err)
	}
	insertSession := func(id, missionID, slot, state string, active bool, at int64) {
		t.Helper()
		if err := env.st.Write(ctx, func(q *store.Queries) error {
			return q.InsertSession(ctx, store.Session{
				ID: id, MissionID: missionID, Slot: slot, Generation: 1, Active: active,
				ActorID: executionActorID(missionID, slot), BindingRef: "bound",
				State: state, Rev: 1, UpdatedAt: at,
			})
		}); err != nil {
			t.Fatalf("insert session %s: %v", id, err)
		}
	}
	insertSession("ses_running_observer", missionA, "observer", "running", true, 100)
	insertSession("ses_idle_builder", missionA, "builder", "idle", true, 101)
	insertSession("ses_archived_running", missionArchived, "builder", "running", true, 102)
	insertSession("ses_other_running", missionOther, "builder", "running", true, 103)

	running, err := env.h.ListRunningWorkspaceSessions(ctx, sharedKey, "mis_current", "builder")
	if err != nil {
		t.Fatalf("ListRunningWorkspaceSessions: %v", err)
	}
	if len(running) != 1 || running[0].MissionID != missionA || running[0].MissionTitle != "议题甲" ||
		running[0].Slot != "observer" || running[0].DisplayName != "观察者" ||
		running[0].SessionID != "ses_running_observer" || running[0].State != "running" {
		t.Fatalf("running workspace sessions = %+v", running)
	}

	excluded, err := env.h.ListRunningWorkspaceSessions(ctx, sharedKey, missionA, "observer")
	if err != nil {
		t.Fatalf("ListRunningWorkspaceSessions excluded: %v", err)
	}
	if len(excluded) != 0 {
		t.Fatalf("excluded own slot was reported as running: %+v", excluded)
	}

	if err := env.st.Write(ctx, func(q *store.Queries) error {
		sess, err := q.GetSession(ctx, "ses_running_observer")
		if err != nil {
			return err
		}
		sess.State = "idle"
		sess.Rev++
		return q.SaveSession(ctx, sess)
	}); err != nil {
		t.Fatalf("mark session idle: %v", err)
	}
	idleResult, err := env.h.ListRunningWorkspaceSessions(ctx, sharedKey, "mis_current", "builder")
	if err != nil {
		t.Fatalf("ListRunningWorkspaceSessions idle: %v", err)
	}
	if len(idleResult) != 0 {
		t.Fatalf("idle/archived/other-workspace sessions were reported as running: %+v", idleResult)
	}
}
