package core

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

func seedPushMetadataRoles(t *testing.T, e *testEnv) {
	t.Helper()
	err := e.h.EnsureDefaultRoles(context.Background(), []protocol.RoleProfile{
		{Slot: "executor", DisplayName: "执行官", ColorToken: "orange", Enabled: true, SortOrder: 0},
		{Slot: "reviewer", DisplayName: "评审", ColorToken: "purple", Enabled: true, SortOrder: 1},
	})
	if err != nil {
		t.Fatalf("EnsureDefaultRoles: %v", err)
	}
}

func insertPushMetadataGate(t *testing.T, e *testEnv, id, kind, ownerSession, payload string) {
	t.Helper()
	now := time.Now().UTC().UnixMilli()
	err := e.st.Write(context.Background(), func(q *store.Queries) error {
		return q.InsertGate(context.Background(), store.Gate{
			ID: id, MissionID: e.mission.ID, RunID: e.run.ID,
			OwnerSession: ownerSession, Kind: kind, IntentKey: "meta:" + id,
			SubjectHash: "meta-subject-" + id, PayloadJSON: payload,
			State: "pending_human", Rev: 1, CreatedAt: now, UpdatedAt: now,
		})
	})
	if err != nil {
		t.Fatalf("insert gate %s: %v", id, err)
	}
}

func insertPushMetadataMessage(t *testing.T, e *testEnv, id, kind, sessionID, authorID, opID, body string) {
	t.Helper()
	err := e.st.Write(context.Background(), func(q *store.Queries) error {
		return q.InsertMessage(context.Background(), store.Message{
			ID: id, MissionID: e.mission.ID, SessionID: sessionID, AuthorID: authorID,
			Kind: kind, BodyJSON: body, OpID: opID, CreatedAt: time.Now().UTC().UnixMilli(),
		})
	})
	if err != nil {
		t.Fatalf("insert message %s: %v", id, err)
	}
}

func assertPushMetadataRedacted(t *testing.T, meta protocol.PushMetadata, secrets ...string) {
	t.Helper()
	raw, err := json.Marshal(meta)
	if err != nil {
		t.Fatalf("marshal push metadata: %v", err)
	}
	for _, secret := range secrets {
		if strings.Contains(string(raw), secret) {
			t.Errorf("push metadata leaked %q: %s", secret, raw)
		}
	}
}

func TestPushEventMetadataExtractsGateKindsAndRoles(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	seedPushMetadataRoles(t, e)

	gateCases := []struct {
		id       string
		kind     string
		payload  string
		wantKind string
		wantRole string
	}{
		{
			id: "gate_meta_risk", kind: "risk",
			payload:  `{"kind":"risk","question":"SECRET_QUESTION","reason":"SECRET_REASON","proposal_ref":"SECRET_REF","target_slot":"reviewer"}`,
			wantKind: "risk", wantRole: "执行官",
		},
		{
			id: "gate_meta_handoff", kind: "handoff",
			payload:  `{"question":"SECRET_QUESTION","reason":"SECRET_REASON","prompt":"SECRET_PROMPT","target_slot":"reviewer"}`,
			wantKind: "handoff", wantRole: "执行官",
		},
		{
			id: "gate_meta_plan", kind: "plan",
			payload:  `{"question":"SECRET_QUESTION","options":["SECRET_OPTION"]}`,
			wantKind: "plan", wantRole: "执行官",
		},
		{
			id: "gate_meta_scope", kind: "scope_change",
			payload:  `{"question":"SECRET_QUESTION","reason":"SECRET_REASON"}`,
			wantKind: "scope_change", wantRole: "执行官",
		},
		{
			id: "gate_meta_question", kind: "question",
			payload:  `{"question":"SECRET_QUESTION","options":["SECRET_OPTION"]}`,
			wantKind: "question", wantRole: "执行官",
		},
	}
	for _, tc := range gateCases {
		insertPushMetadataGate(t, e, tc.id, tc.kind, e.attach.SessionID, tc.payload)
		meta := e.h.PushEventMetadata(ctx, protocol.EventView{
			MissionID: e.mission.ID, Kind: "gate.created", EntityRef: tc.id, EntityRev: 1,
		})
		if meta.MissionTitle != "Wave 1 test" || meta.WorkspaceKey != "repo:test" {
			t.Errorf("%s mission metadata = %+v", tc.kind, meta)
		}
		if meta.RoleName != tc.wantRole {
			t.Errorf("%s role name = %q, want %q", tc.kind, meta.RoleName, tc.wantRole)
		}
		if meta.GateKind != tc.wantKind {
			t.Errorf("%s gate kind = %q, want %q", tc.kind, meta.GateKind, tc.wantKind)
		}
		if meta.OutcomeStatus != "" || meta.ArtifactCount != 0 {
			t.Errorf("%s unexpected report metadata = %+v", tc.kind, meta)
		}
		if tc.kind == "handoff" {
			if meta.TargetRoleName != "评审" {
				t.Errorf("handoff target role name = %q, want 评审", meta.TargetRoleName)
			}
		} else if meta.TargetRoleName != "" {
			t.Errorf("%s target role name = %q, want empty", tc.kind, meta.TargetRoleName)
		}
		assertPushMetadataRedacted(
			t, meta, "SECRET_QUESTION", "SECRET_REASON", "SECRET_REF",
			"SECRET_PROMPT", "SECRET_OPTION",
		)
	}

	insertPushMetadataGate(t, e, "gate_meta_handoff_missing_target", "handoff", e.attach.SessionID,
		`{"question":"SECRET_QUESTION","target_slot":""}`)
	meta := e.h.PushEventMetadata(ctx, protocol.EventView{
		MissionID: e.mission.ID, Kind: "gate.created", EntityRef: "gate_meta_handoff_missing_target",
	})
	if meta.GateKind != "handoff" || meta.TargetRoleName != "" || meta.RoleName != "执行官" {
		t.Fatalf("handoff without target metadata = %+v", meta)
	}

	insertPushMetadataGate(t, e, "gate_meta_no_session", "question", "",
		`{"question":"SECRET_QUESTION"}`)
	meta = e.h.PushEventMetadata(ctx, protocol.EventView{
		MissionID: e.mission.ID, Kind: "gate.created", EntityRef: "gate_meta_no_session",
	})
	if meta.GateKind != "question" || meta.RoleName != "" || meta.TargetRoleName != "" {
		t.Fatalf("question gate without owner session metadata = %+v", meta)
	}
}

func TestPushEventMetadataExtractsReportOutcomesWithoutBodyLeak(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	seedPushMetadataRoles(t, e)

	insertPushMetadataMessage(
		t, e, "msg_meta_done", "report.done", e.attach.SessionID, "actor-test", "op_meta_done",
		`{"kind":"done","outcome":"SECRET_DONE_OUTCOME","artifact_ids":["art_1","art_2","art_3"]}`,
	)
	insertPushMetadataMessage(
		t, e, "msg_meta_failed", "report.done", "", "reviewer", "op_meta_failed",
		`{"kind":"done","outcome":"执行失败：SECRET_FAILURE_OUTCOME","artifact_ids":[]}`,
	)
	insertPushMetadataMessage(
		t, e, "msg_meta_status_failed", "report.done", "", "executor", "op_meta_status_failed",
		`{"kind":"done","status":"failed","outcome":"SECRET_STATUS_OUTCOME"}`,
	)
	insertPushMetadataMessage(
		t, e, "msg_meta_external", "report.done", e.attach.SessionID, "executor", "op_meta_external",
		`{"kind":"done","outcome":"【外部会话同步】\nSECRET_EXTERNAL_REPLY","artifact_ids":["art_9"]}`,
	)
	insertPushMetadataMessage(
		t, e, "msg_meta_sync_marker", "report.done", "", "reviewer", "op_meta_sync_marker",
		`{"kind":"done","external_sync":true,"outcome":"SECRET_SYNC_MARKER","artifact_ids":[]}`,
	)
	insertPushMetadataMessage(
		t, e, "msg_meta_not_external", "report.done", "", "executor", "op_meta_not_external",
		`{"kind":"done","external_sync":false,"outcome":"SECRET_NORMAL_DONE","artifact_ids":[]}`,
	)
	insertPushMetadataMessage(
		t, e, "msg_meta_ready", "report.ready", e.attach.SessionID, "executor", "op_meta_ready",
		`{"kind":"ready","next_ref":"SECRET_READY_BODY"}`,
	)
	insertPushMetadataMessage(
		t, e, "msg_meta_ghost", "report.ready", "", "ghost-slot", "op_meta_ghost",
		`{"kind":"ready"}`,
	)

	cases := []struct {
		name          string
		ev            protocol.EventView
		wantRole      string
		wantOutcome   string
		wantArtifacts int
		secrets       []string
	}{
		{
			name: "done with artifacts",
			ev: protocol.EventView{
				MissionID: e.mission.ID, Kind: "report.done", EntityRef: "msg_meta_done",
			},
			wantRole: "执行官", wantOutcome: "done", wantArtifacts: 3,
			secrets: []string{"SECRET_DONE_OUTCOME"},
		},
		{
			name: "failed matched by op id",
			ev: protocol.EventView{
				MissionID: e.mission.ID, Kind: "report.done", OpID: "op_meta_failed",
			},
			wantRole: "评审", wantOutcome: "failed", wantArtifacts: 0,
			secrets: []string{"SECRET_FAILURE_OUTCOME", "执行失败"},
		},
		{
			name: "failed by status field",
			ev: protocol.EventView{
				MissionID: e.mission.ID, Kind: "report.done", EntityRef: "msg_meta_status_failed",
			},
			wantRole: "执行官", wantOutcome: "failed", wantArtifacts: 0,
			secrets: []string{"SECRET_STATUS_OUTCOME"},
		},
		{
			name: "external sync by header marker",
			ev: protocol.EventView{
				MissionID: e.mission.ID, Kind: "report.done", EntityRef: "msg_meta_external",
			},
			wantRole: "执行官", wantOutcome: "external_sync", wantArtifacts: 1,
			secrets: []string{"SECRET_EXTERNAL_REPLY", "外部会话同步"},
		},
		{
			name: "external sync by field marker",
			ev: protocol.EventView{
				MissionID: e.mission.ID, Kind: "report.done", EntityRef: "msg_meta_sync_marker",
			},
			wantRole: "评审", wantOutcome: "external_sync", wantArtifacts: 0,
			secrets: []string{"SECRET_SYNC_MARKER"},
		},
		{
			name: "false external sync flag stays done",
			ev: protocol.EventView{
				MissionID: e.mission.ID, Kind: "report.done", EntityRef: "msg_meta_not_external",
			},
			wantRole: "执行官", wantOutcome: "done", wantArtifacts: 0,
			secrets: []string{"SECRET_NORMAL_DONE"},
		},
		{
			name: "report ready keeps neutral role only",
			ev: protocol.EventView{
				MissionID: e.mission.ID, Kind: "report.ready", EntityRef: "msg_meta_ready",
			},
			wantRole: "执行官", wantOutcome: "", wantArtifacts: 0,
			secrets: []string{"SECRET_READY_BODY"},
		},
		{
			name: "unknown role profile stays empty",
			ev: protocol.EventView{
				MissionID: e.mission.ID, Kind: "report.ready", EntityRef: "msg_meta_ghost",
			},
			wantRole: "", wantOutcome: "", wantArtifacts: 0,
			secrets: []string{"ghost-slot"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			meta := e.h.PushEventMetadata(ctx, tc.ev)
			if meta.MissionTitle != "Wave 1 test" || meta.WorkspaceKey != "repo:test" {
				t.Errorf("mission metadata = %+v", meta)
			}
			if meta.RoleName != tc.wantRole {
				t.Errorf("role name = %q, want %q", meta.RoleName, tc.wantRole)
			}
			if meta.OutcomeStatus != tc.wantOutcome {
				t.Errorf("outcome status = %q, want %q", meta.OutcomeStatus, tc.wantOutcome)
			}
			if meta.ArtifactCount != tc.wantArtifacts {
				t.Errorf("artifact count = %d, want %d", meta.ArtifactCount, tc.wantArtifacts)
			}
			if meta.GateKind != "" || meta.TargetRoleName != "" {
				t.Errorf("report event leaked gate metadata: %+v", meta)
			}
			assertPushMetadataRedacted(t, meta, tc.secrets...)
		})
	}
}
