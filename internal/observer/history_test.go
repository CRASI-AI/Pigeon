package observer

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func historyPaths(base string) ProviderPaths {
	return ProviderPaths{
		AgyDatabasePaths: []string{filepath.Join(base, "agy", "conversation_summaries.db")},
		AgyBrainDirs: []string{
			filepath.Join(base, "agy", "brain"),
			filepath.Join(base, "agy-cli", "brain"),
		},
		CodexSessionsDir: filepath.Join(base, "codex", "sessions"),
		DSHSessionsDir:   filepath.Join(base, "dsh", "sessions"),
		MCodeSQLitePath:  filepath.Join(base, "mcode", "runtime-state.sqlite"),
	}
}

func newAgyHistoryFixture(t *testing.T, base, nativeRef string) ProviderPaths {
	t.Helper()
	paths := historyPaths(base)
	// The desktop database is absent on this fixture so selection falls through
	// to the CLI brain directory, mirroring the dual desktop/CLI layout.
	transcript := filepath.Join(
		paths.AgyBrainDirs[1], nativeRef, ".system_generated", "logs", "transcript.jsonl",
	)
	appendJSONLines(t, transcript,
		map[string]any{
			"step_index": 0, "source": "USER_EXPLICIT", "type": "USER_INPUT", "status": "DONE",
			"created_at": "2026-12-29T00:00:01Z",
			"content": "<USER_REQUEST>\n第一问\n</USER_REQUEST>\n" +
				"<ADDITIONAL_METADATA>\n不应输出的元数据\n</ADDITIONAL_METADATA>\n" +
				"<USER_SETTINGS_CHANGE>不应输出的设置</USER_SETTINGS_CHANGE>\n<truncated 12 bytes>",
		},
		map[string]any{
			"step_index": 1, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
			"created_at": "2026-12-29T00:00:02Z", "content": "第一答 **加粗**",
		},
		map[string]any{
			"step_index": 2, "source": "USER_EXPLICIT", "type": "USER_INPUT", "status": "DONE",
			"created_at": "2026-12-29T00:00:03Z",
			"content":    "<USER_REQUEST>第二问</USER_REQUEST>",
		},
		map[string]any{
			"step_index": 3, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
			"created_at": "2026-12-29T00:00:04Z", "content": "截断版本",
			"truncated_fields": []string{"content"},
		},
		map[string]any{
			"step_index": 4, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "RUNNING",
			"created_at": "2026-12-29T00:00:05Z", "content": "尚未完成",
		},
	)
	appendJSONLines(t, filepath.Join(filepath.Dir(transcript), "transcript_full.jsonl"),
		map[string]any{
			"step_index": 3, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
			"created_at": "2026-12-29T00:00:04Z", "content": "完整第二答",
		},
	)
	return paths
}

func newCodexHistoryFixture(t *testing.T, base, nativeRef string) ProviderPaths {
	t.Helper()
	paths := historyPaths(base)
	path := filepath.Join(
		paths.CodexSessionsDir, "2026", "12", "29",
		"rollout-2026-12-29T10-00-00-"+nativeRef+".jsonl",
	)
	appendJSONLines(t, path,
		map[string]any{
			"timestamp": "2026-12-29T00:00:00Z", "type": "session_meta",
			"payload": map[string]any{"id": nativeRef, "session_id": nativeRef},
		},
		map[string]any{
			"timestamp": "2026-12-29T00:00:01Z", "type": "event_msg",
			"payload": map[string]any{"type": "user_message", "message": "第一问"},
		},
		map[string]any{
			"timestamp": "2026-12-29T00:00:01.500Z", "type": "response_item",
			"payload": map[string]any{
				"type": "message", "role": "user", "id": "user_dup",
				"content": []map[string]any{{"type": "input_text", "text": "第一问"}},
			},
		},
		map[string]any{
			"timestamp": "2026-12-29T00:00:02.500Z", "type": "response_item",
			"payload": map[string]any{
				"type": "message", "role": "assistant", "phase": "commentary",
				"id":      "msg_commentary",
				"content": []map[string]any{{"type": "output_text", "text": "过程草稿"}},
			},
		},
		map[string]any{
			"timestamp": "2026-12-29T00:00:03Z", "type": "response_item",
			"payload": map[string]any{
				"type": "message", "role": "assistant", "phase": "final_answer",
				"id":      "msg_answer_1",
				"content": []map[string]any{{"type": "output_text", "text": "第一答"}},
			},
		},
		map[string]any{
			"timestamp": "2026-12-29T00:00:04Z", "type": "event_msg",
			"payload": map[string]any{"type": "user_message", "message": "第二问"},
		},
		map[string]any{
			"timestamp": "2026-12-29T00:00:05Z", "type": "response_item",
			"payload": map[string]any{
				"type": "message", "role": "assistant", "phase": "final_answer",
				"id":      "msg_answer_2",
				"content": []map[string]any{{"type": "output_text", "text": "第二答"}},
			},
		},
		map[string]any{
			"timestamp": "2026-12-29T00:00:06Z", "type": "response_item",
			"payload": map[string]any{
				"type": "message", "role": "user", "id": "user_fallback",
				"content": []map[string]any{{"type": "input_text", "text": "第三问"}},
			},
		},
		map[string]any{
			"timestamp": "2026-12-29T00:00:07Z", "type": "response_item",
			"payload": map[string]any{
				"type": "message", "role": "assistant", "phase": "final_answer",
				"id":      "msg_answer_3",
				"content": []map[string]any{{"type": "output_text", "text": "第三答"}},
			},
		},
	)
	return paths
}

func newDSHHistoryFixture(t *testing.T, base, nativeRef string) ProviderPaths {
	t.Helper()
	paths := historyPaths(base)
	path := filepath.Join(
		paths.DSHSessionsDir, "bucket", nativeRef, "session.v4.jsonl.zstd",
	)
	first := time.Date(2026, 12, 29, 0, 0, 1, 0, time.UTC).UnixMilli()
	second := time.Date(2026, 12, 29, 0, 0, 3, 0, time.UTC).UnixMilli()
	appendJSONLines(t, path,
		map[string]any{
			"type": "session/title", "seq": 0,
			"data": map[string]any{"title": "合成会话"},
		},
		map[string]any{
			"type": "user/message", "seq": 1, "time": first,
			"data": map[string]any{
				"role": "user", "source": map[string]any{"kind": "user"},
				"content": []map[string]any{{"type": "text", "text": "第一问"}},
			},
		},
		map[string]any{
			"type": "user/message", "seq": 2, "time": first + 1,
			"data": map[string]any{
				"role": "user", "source": map[string]any{"kind": "user-approval"},
				"content": []map[string]any{{"type": "text", "text": "非人类审批"}},
			},
		},
		map[string]any{
			"type": "user/message", "seq": 3, "time": first + 2,
			"data": map[string]any{
				"role": "user", "source": map[string]any{"kind": "time-context"},
				"content": []map[string]any{{"type": "text", "text": "时间上下文"}},
			},
		},
		map[string]any{
			"type": "assistant/message", "seq": 4, "time": first + 3,
			"data": map[string]any{
				"message": map[string]any{
					"role": "assistant",
					"content": []map[string]any{
						{"type": "reasoning", "text": "隐藏思考"},
						{"type": "tool-call", "name": "noop"},
						{"type": "text", "text": "第一答"},
					},
				},
			},
		},
		map[string]any{
			"type": "user/message", "seq": 5, "time": second,
			"data": map[string]any{
				"role": "user", "source": map[string]any{"kind": "user"},
				"content": []map[string]any{{"type": "text", "text": "第二问"}},
			},
		},
		map[string]any{
			"type": "assistant/message", "seq": 6, "time": second + 1,
			"data": map[string]any{
				"message": map[string]any{
					"role": "assistant",
					"content": []map[string]any{
						{"type": "reasoning", "text": "隐藏思考二"},
						{"type": "text", "text": "第二答"},
					},
				},
			},
		},
	)
	zstdScript := filepath.Join(base, "fake-zstd.sh")
	if err := os.WriteFile(zstdScript, []byte("#!/bin/sh\nshift\nexec cat \"$@\"\n"), 0o700); err != nil {
		t.Fatalf("write fake zstd: %v", err)
	}
	paths.ZstdPath = zstdScript
	return paths
}

type mcodeHistoryRow struct {
	msgID         string
	role          string
	createdAtMS   int64
	content       string
	thinking      string
	finishReason  string
	toolCallCount int
}

func newMCodeHistoryFixture(t *testing.T, base, nativeRef string, rows []mcodeHistoryRow) ProviderPaths {
	t.Helper()
	paths := historyPaths(base)
	if err := os.MkdirAll(filepath.Dir(paths.MCodeSQLitePath), 0o700); err != nil {
		t.Fatalf("mkdir mcode: %v", err)
	}
	execFixtureSQL(t, paths.MCodeSQLitePath, `CREATE TABLE local_runtime_sessions (
		session_id TEXT PRIMARY KEY, status TEXT)`)
	execFixtureSQL(t, paths.MCodeSQLitePath, `CREATE TABLE local_runtime_message_rows (
		id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT NOT NULL, msg_id TEXT NOT NULL,
		role TEXT, created_at_ms INTEGER NOT NULL, data_json TEXT NOT NULL)`)
	execFixtureSQL(t, paths.MCodeSQLitePath,
		`INSERT INTO local_runtime_sessions(session_id,status) VALUES (?,?)`, nativeRef, "idle")
	for _, row := range rows {
		payload := map[string]any{
			"msg_id": row.msgID, "role": row.role, "msg_content": row.content,
			"thinking_content": row.thinking, "finish_reason": row.finishReason,
		}
		if row.toolCallCount > 0 {
			calls := make([]map[string]any, 0, row.toolCallCount)
			for index := 0; index < row.toolCallCount; index++ {
				calls = append(calls, map[string]any{"id": "call", "name": "tool"})
			}
			payload["tool_calls"] = calls
		}
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal mcode payload: %v", err)
		}
		execFixtureSQL(t, paths.MCodeSQLitePath,
			`INSERT INTO local_runtime_message_rows(session_id,msg_id,role,created_at_ms,data_json)
			 VALUES (?,?,?,?,?)`,
			nativeRef, row.msgID, row.role, row.createdAtMS, string(raw))
	}
	return paths
}

func historyObserver(t *testing.T, providerKind, nativeRef string, paths ProviderPaths) (*Observer, *observerTestEnv) {
	t.Helper()
	env := newObserverTestEnv(t, providerKind, nativeRef)
	obs := New(env.h, nil, Options{Paths: paths})
	return obs, env
}

func assertHistoryRoles(t *testing.T, got []string, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("roles = %v, want %v", got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("roles = %v, want %v", got, want)
		}
	}
}

func TestSessionHistoryReadsAllFourProvidersChronologically(t *testing.T) {
	const nativeRef = "native-history-1"
	tests := []struct {
		name     string
		provider string
		fixture  func(t *testing.T, base, nativeRef string) ProviderPaths
		want     []string
	}{
		{
			name: "Antigravity", provider: "agy", fixture: newAgyHistoryFixture,
			want: []string{"第一问", "第一答 **加粗**", "第二问", "完整第二答"},
		},
		{
			name: "Codex", provider: "codex", fixture: newCodexHistoryFixture,
			want: []string{"第一问", "第一答", "第二问", "第二答", "第三问", "第三答"},
		},
		{
			name: "DSH", provider: "dsh", fixture: newDSHHistoryFixture,
			want: []string{"第一问", "第一答", "第二问", "第二答"},
		},
		{
			name: "MiniMax", provider: "mcode",
			fixture: func(t *testing.T, base, nativeRef string) ProviderPaths {
				return newMCodeHistoryFixture(t, base, nativeRef, []mcodeHistoryRow{
					{msgID: "u1", role: "user", createdAtMS: 1000, content: "第一问"},
					{msgID: "a1", role: "assistant", createdAtMS: 2000,
						content: "第一答", thinking: "不应输出", finishReason: "stop"},
					{msgID: "a_tool", role: "assistant", createdAtMS: 3000,
						content: "   ", thinking: "隐藏思考", finishReason: "toolUse",
						toolCallCount: 2},
					{msgID: "u2", role: "user", createdAtMS: 4000, content: "第二问"},
					{msgID: "a2", role: "assistant", createdAtMS: 5000,
						content: "第二答", thinking: "不应输出", finishReason: "stop"},
				})
			},
			want: []string{"第一问", "第一答", "第二问", "第二答"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base := t.TempDir()
			paths := tt.fixture(t, base, nativeRef)
			obs, env := historyObserver(t, tt.provider, nativeRef, paths)
			list, err := obs.SessionHistory(context.Background(), env.missionID, testSlot, 20)
			if err != nil {
				t.Fatalf("SessionHistory: %v", err)
			}
			if list.Provider != tt.provider {
				t.Fatalf("provider = %q, want %q", list.Provider, tt.provider)
			}
			if list.NativeRef != nativeRef {
				t.Fatalf("native_ref = %q, want %q", list.NativeRef, nativeRef)
			}
			if list.HasMore || list.TotalItems != len(tt.want) {
				t.Fatalf("has_more=%v total=%d, want false/%d",
					list.HasMore, list.TotalItems, len(tt.want))
			}
			roles := make([]string, 0, len(list.Items))
			contents := make([]string, 0, len(list.Items))
			for index, item := range list.Items {
				roles = append(roles, item.Role)
				contents = append(contents, item.Content)
				if item.TurnIndex != index {
					t.Fatalf("item %d turn_index = %d", index, item.TurnIndex)
				}
				if item.CreatedAt != "" {
					if _, err := time.Parse(time.RFC3339, item.CreatedAt); err != nil {
						t.Fatalf("item %d created_at = %q: %v", index, item.CreatedAt, err)
					}
				}
			}
			for index := range tt.want {
				if contents[index] != tt.want[index] {
					t.Fatalf("item %d content = %q, want %q", index, contents[index], tt.want[index])
				}
			}
			wantRoles := make([]string, len(tt.want))
			for index := range wantRoles {
				if index%2 == 0 {
					wantRoles[index] = "user"
				} else {
					wantRoles[index] = "assistant"
				}
			}
			assertHistoryRoles(t, roles, wantRoles...)
		})
	}
}

func TestSessionHistoryLimitTruncatesAndSetsHasMore(t *testing.T) {
	const nativeRef = "native-history-limit"
	base := t.TempDir()
	paths := newMCodeHistoryFixture(t, base, nativeRef, []mcodeHistoryRow{
		{msgID: "u1", role: "user", createdAtMS: 1000, content: "第一问"},
		{msgID: "a1", role: "assistant", createdAtMS: 2000, content: "第一答"},
		{msgID: "u2", role: "user", createdAtMS: 3000, content: "第二问"},
		{msgID: "a2", role: "assistant", createdAtMS: 4000, content: "第二答"},
	})
	obs, env := historyObserver(t, "mcode", nativeRef, paths)
	list, err := obs.SessionHistory(context.Background(), env.missionID, testSlot, 2)
	if err != nil {
		t.Fatalf("SessionHistory: %v", err)
	}
	if !list.HasMore || list.TotalItems != 4 || len(list.Items) != 2 {
		t.Fatalf("limit result = %+v", list)
	}
	if list.Items[0].Content != "第二问" || list.Items[1].Content != "第二答" {
		t.Fatalf("newest window = %+v", list.Items)
	}
	if list.Items[0].TurnIndex != 2 || list.Items[1].TurnIndex != 3 {
		t.Fatalf("turn_index = %d,%d; want 2,3",
			list.Items[0].TurnIndex, list.Items[1].TurnIndex)
	}
}

func TestSessionHistoryTruncatesOversizedContent(t *testing.T) {
	const nativeRef = "native-history-large"
	long := strings.Repeat("长", 7000) // 21000 UTF-8 bytes
	base := t.TempDir()
	paths := newMCodeHistoryFixture(t, base, nativeRef, []mcodeHistoryRow{
		{msgID: "u1", role: "user", createdAtMS: 1000, content: long},
		{msgID: "a1", role: "assistant", createdAtMS: 2000, content: "答"},
	})
	obs, env := historyObserver(t, "mcode", nativeRef, paths)
	list, err := obs.SessionHistory(context.Background(), env.missionID, testSlot, 10)
	if err != nil {
		t.Fatalf("SessionHistory: %v", err)
	}
	if len(list.Items) != 2 {
		t.Fatalf("items = %d", len(list.Items))
	}
	if !list.Items[0].Truncated {
		t.Fatal("oversized content was not marked truncated")
	}
	if len(list.Items[0].Content) > maxSessionHistoryContentByte {
		t.Fatalf("content bytes = %d", len(list.Items[0].Content))
	}
	if len(list.Items[0].Content) == 0 || !strings.HasPrefix(long, list.Items[0].Content) {
		t.Fatal("truncated content is not a prefix of the original")
	}
}

func TestSessionHistoryUnboundReturnsEmptyListWithNote(t *testing.T) {
	base := t.TempDir()
	paths := newMCodeHistoryFixture(t, base, "unused", nil)
	obs, env := historyObserver(t, "mcode", "", paths)
	list, err := obs.SessionHistory(context.Background(), env.missionID, testSlot, 40)
	if err != nil {
		t.Fatalf("SessionHistory: %v", err)
	}
	if len(list.Items) != 0 || list.Note == "" {
		t.Fatalf("unbound result = %+v", list)
	}
	if list.Items == nil {
		t.Fatal("items must be an empty array, not null")
	}
}

func TestSessionHistoryValidatesArguments(t *testing.T) {
	obs, env := historyObserver(t, "mcode", "unused", historyPaths(t.TempDir()))
	if _, err := obs.SessionHistory(context.Background(), "bad\nid", testSlot, 40); err == nil {
		t.Fatal("invalid mission id was accepted")
	}
	if _, err := obs.SessionHistory(context.Background(), env.missionID, "Bad Slot", 40); err == nil {
		t.Fatal("invalid slot was accepted")
	}
	// A missing local store is an honest empty list, never a 500-style error.
	list, err := obs.SessionHistory(context.Background(), env.missionID, testSlot, 0)
	if err != nil {
		t.Fatalf("missing store returned error: %v", err)
	}
	if len(list.Items) != 0 || list.Note == "" {
		t.Fatalf("missing store result = %+v", list)
	}
}
