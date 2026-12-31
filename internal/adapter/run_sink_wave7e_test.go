package adapter

import (
	"strings"
	"testing"

	"pigeon/internal/protocol"
)

func newWave7eRunSink(t *testing.T) (*runSink, *fakeHub) {
	t.Helper()
	hub := newFakeHub(baseBinding(t))
	sink := &runSink{
		hub:     hub,
		job:     baseJob("readonly"),
		session: protocol.ExecutionSession{SessionID: "ses_wave7e", TurnID: "trn_wave7e"},
		handle:  &runHandle{},
	}
	return sink, hub
}

// Wave 7e: run_sink captures the original summary before chat truncation and
// reports Truncated exactly when that original summary exceeds the 128 KiB
// chat limit. The existing artifact/truncation behavior stays intact.
func TestRunSinkOnDoneMarksTruncatedOnlyAboveChatLimit(t *testing.T) {
	cases := []struct {
		name          string
		summary       string
		wantTruncated bool
	}{
		{
			name:          "medium reply under limit",
			summary:       strings.Repeat("这是一段中等长度的执行答复。", 300),
			wantTruncated: false,
		},
		{
			name:          "exactly at limit",
			summary:       strings.Repeat("a", maxChatSummaryBytes),
			wantTruncated: false,
		},
		{
			name:          "one byte over limit",
			summary:       strings.Repeat("a", maxChatSummaryBytes+1),
			wantTruncated: true,
		},
		{
			name:          "long reply far over limit",
			summary:       strings.Repeat("完整执行答复", 8000),
			wantTruncated: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := len([]byte(tc.summary)) > maxChatSummaryBytes; got != tc.wantTruncated {
				t.Fatalf("test fixture bytes = %d, truncated expectation %v disagrees with limit %d",
					len([]byte(tc.summary)), tc.wantTruncated, maxChatSummaryBytes)
			}
			sink, hub := newWave7eRunSink(t)
			sink.OnDone(tc.summary)
			hub.mu.Lock()
			defer hub.mu.Unlock()
			if len(hub.done) != 1 {
				t.Fatalf("done reports = %+v, want exactly 1", hub.done)
			}
			report := hub.done[0]
			if report.Truncated != tc.wantTruncated {
				t.Errorf("RunDoneReport.Truncated = %v, want %v", report.Truncated, tc.wantTruncated)
			}
			if tc.wantTruncated {
				if !strings.Contains(report.Summary, "全文见只读产物卡") {
					t.Errorf("long summary missing artifact note: %q", report.Summary)
				}
				if len([]byte(report.Summary)) > maxChatSummaryBytes {
					t.Errorf("long summary bytes = %d, want <= %d",
						len([]byte(report.Summary)), maxChatSummaryBytes)
				}
				if len(report.ArtifactIDs) != 1 || len(hub.artifacts) != 1 {
					t.Errorf("artifact ids/stored = %v / %d, want 1 / 1",
						report.ArtifactIDs, len(hub.artifacts))
				} else if string(hub.artifacts[0].Data) != tc.summary ||
					hub.artifacts[0].Name != executionOutputArtifactName ||
					hub.artifacts[0].MediaType != "text/markdown" {
					t.Errorf("stored long-output artifact = %+v", hub.artifacts[0])
				}
			} else {
				if report.Summary != tc.summary {
					t.Errorf("inline summary was altered: bytes=%d want=%d",
						len([]byte(report.Summary)), len([]byte(tc.summary)))
				}
				if len(report.ArtifactIDs) != 0 || len(hub.artifacts) != 0 {
					t.Errorf("inline reply artifacts = ids:%+v stored:%+v, want none",
						report.ArtifactIDs, hub.artifacts)
				}
			}
		})
	}
}

func TestRunSinkOnFailedDoesNotEmitDoneReport(t *testing.T) {
	sink, hub := newWave7eRunSink(t)
	sink.OnFailed("E_RUN", "boom")
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if len(hub.failed) != 1 || hub.failed[0].Code != "E_RUN" || hub.failed[0].Message != "boom" {
		t.Fatalf("failed reports = %+v, want one E_RUN/boom report", hub.failed)
	}
	if len(hub.done) != 0 {
		t.Fatalf("OnFailed emitted done reports: %+v", hub.done)
	}
}
