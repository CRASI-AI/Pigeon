package adapter

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"pigeon/internal/protocol"
)

type workspaceRefreshCall struct {
	missionID string
	slot      string
}

// workspaceRefreshRecorder is a thread-safe fake observer refresher. When
// markIdle is set it removes only the refreshed seat from the fake Hub's
// running list, simulating an external session that has since finished.
type workspaceRefreshRecorder struct {
	hub      *wave5oHub
	markIdle bool

	mu    sync.Mutex
	calls []workspaceRefreshCall
}

func (r *workspaceRefreshRecorder) RefreshBindingNow(_ context.Context, missionID, slot string) error {
	r.mu.Lock()
	r.calls = append(r.calls, workspaceRefreshCall{missionID: missionID, slot: slot})
	markIdle := r.markIdle
	r.mu.Unlock()
	if !markIdle || r.hub == nil {
		return nil
	}
	r.hub.waveMu.Lock()
	remaining := make([]protocol.RunningWorkspaceSession, 0, len(r.hub.running))
	for _, running := range r.hub.running {
		if running.MissionID == missionID && running.Slot == slot {
			continue
		}
		remaining = append(remaining, running)
	}
	r.hub.running = remaining
	r.hub.waveMu.Unlock()
	return nil
}

func (r *workspaceRefreshRecorder) snapshot() []workspaceRefreshCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]workspaceRefreshCall(nil), r.calls...)
}

func TestManagerWriteDispatchRefreshesStaleWorkspaceSessionsBeforeLease(t *testing.T) {
	for _, permission := range []string{"workspace", "elevated_once"} {
		t.Run(permission, func(t *testing.T) {
			workspace := t.TempDir()
			base := newFakeHub(protocol.WorkspaceBinding{
				WorkspaceKey: "repo:test", PrimaryPath: workspace,
			})
			hub := &wave5oHub{
				fakeHub: base,
				running: []protocol.RunningWorkspaceSession{
					{
						MissionID: "mis_stale_a", MissionTitle: "陈旧议题甲", Slot: "alpha",
						DisplayName: "甲角色", SessionID: "ses_stale_a", State: "running",
					},
					{
						MissionID: "mis_stale_b", MissionTitle: "陈旧议题乙", Slot: "beta",
						DisplayName: "乙角色", SessionID: "ses_stale_b", State: "running",
					},
				},
			}
			manager := NewManager(hub, ManagerOptions{ProgressEvery: time.Hour})
			runnerRan := make(chan DispatchSpec, 1)
			manager.Register(&funcRunner{kind: "engine-a", run: func(_ context.Context, spec DispatchSpec, _ EventSink) (RunOutcome, error) {
				runnerRan <- spec
				return RunOutcome{Summary: "写任务完成"}, nil
			}})
			refresher := &workspaceRefreshRecorder{hub: hub, markIdle: true}
			manager.SetWorkspaceSessionRefresher(refresher)

			job := baseJob(permission)
			manager.HandleDispatch(job)
			waitForAdapter(t, 3*time.Second, "write completion after stale running refresh", func() bool {
				base.mu.Lock()
				defer base.mu.Unlock()
				return len(base.done)+len(base.failed) > 0
			})

			base.mu.Lock()
			done := append([]protocol.RunDoneReport(nil), base.done...)
			failed := append([]protocol.RunFailedReport(nil), base.failed...)
			acquireCalls := base.acquireCalls
			base.mu.Unlock()
			if len(failed) != 0 || len(done) != 1 {
				t.Fatalf("write completion = done %+v, failed %+v; want one done and no failure", done, failed)
			}
			if done[0].RunID != job.RunID || done[0].OperationID != job.OperationID ||
				done[0].Summary != "写任务完成" {
				t.Fatalf("done report = %+v, want completed write run %s", done[0], job.RunID)
			}
			if acquireCalls != 1 {
				t.Fatalf("lease acquisition calls = %d, want 1", acquireCalls)
			}
			select {
			case <-runnerRan:
			default:
				t.Fatal("write runner did not start after stale running sessions were refreshed")
			}

			hub.waveMu.Lock()
			runningCalls := hub.runningCalls
			remaining := append([]protocol.RunningWorkspaceSession(nil), hub.running...)
			hub.waveMu.Unlock()
			if runningCalls != 2 {
				t.Fatalf("ListRunningWorkspaceSessions calls = %d, want 2 (initial + one recheck)", runningCalls)
			}
			if len(remaining) != 0 {
				t.Fatalf("fake hub still has running sessions after refresh: %+v", remaining)
			}
			calls := refresher.snapshot()
			if len(calls) != 2 ||
				calls[0] != (workspaceRefreshCall{missionID: "mis_stale_a", slot: "alpha"}) ||
				calls[1] != (workspaceRefreshCall{missionID: "mis_stale_b", slot: "beta"}) {
				t.Fatalf("refresh calls = %+v, want each non-managed candidate exactly once", calls)
			}
			waitForAdapter(t, 2*time.Second, "write run cleanup", func() bool {
				return !manager.HasActiveDispatch(job.MissionID, job.Slot)
			})
		})
	}
}

func TestManagerWriteDispatchRejectsStillRunningWorkspaceSession(t *testing.T) {
	const (
		legacyDetail = "角色「阻塞角色」正在该工作区运行，请待其空闲后再派发写任务"
		titleDetail  = "角色「阻塞角色」（议题「阻塞议题」）正在该工作区运行，请待其空闲或解绑后再派发写任务"
	)
	cases := []struct {
		name    string
		running protocol.RunningWorkspaceSession
		want    string
	}{
		{
			name: "cross mission with title names both role and mission",
			running: protocol.RunningWorkspaceSession{
				MissionID: "mis_other", MissionTitle: "  阻塞议题  ", Slot: "other_slot",
				DisplayName: "  阻塞角色  ", SessionID: "ses_other", State: "running",
			},
			want: titleDetail,
		},
		{
			name: "same mission keeps legacy detail",
			running: protocol.RunningWorkspaceSession{
				MissionID: "mis_test", MissionTitle: "本议题", Slot: "other_slot",
				DisplayName: "阻塞角色", SessionID: "ses_same_mission", State: "running",
			},
			want: legacyDetail,
		},
		{
			name: "cross mission without title keeps legacy detail",
			running: protocol.RunningWorkspaceSession{
				MissionID: "mis_other", MissionTitle: "   ", Slot: "other_slot",
				DisplayName: "阻塞角色", SessionID: "ses_no_title", State: "running",
			},
			want: legacyDetail,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			workspace := t.TempDir()
			base := newFakeHub(protocol.WorkspaceBinding{
				WorkspaceKey: "repo:test", PrimaryPath: workspace,
			})
			hub := &wave5oHub{
				fakeHub: base,
				running: []protocol.RunningWorkspaceSession{tc.running},
			}
			manager := NewManager(hub, ManagerOptions{ProgressEvery: time.Hour})
			runnerCalled := make(chan struct{}, 1)
			manager.Register(&funcRunner{kind: "engine-a", run: func(context.Context, DispatchSpec, EventSink) (RunOutcome, error) {
				runnerCalled <- struct{}{}
				return RunOutcome{Summary: "不应执行"}, nil
			}})
			refresher := &workspaceRefreshRecorder{hub: hub}
			manager.SetWorkspaceSessionRefresher(refresher)

			job := baseJob("workspace")
			manager.HandleDispatch(job)
			waitForAdapter(t, 2*time.Second, "running workspace rejection", func() bool {
				base.mu.Lock()
				defer base.mu.Unlock()
				return len(base.failed) > 0
			})
			base.mu.Lock()
			failed := append([]protocol.RunFailedReport(nil), base.failed...)
			done := len(base.done)
			acquireCalls := base.acquireCalls
			base.mu.Unlock()
			if len(failed) != 1 || done != 0 {
				t.Fatalf("write dispatch = failed %+v, done %d; want one failure and no done", failed, done)
			}
			if failed[0].Code != protocol.CodeLeaseBusy || failed[0].Message != tc.want {
				t.Fatalf("failure = %+v, want code %s and message %q", failed[0], protocol.CodeLeaseBusy, tc.want)
			}
			if strings.Contains(failed[0].Message, workspace) {
				t.Fatalf("failure leaked workspace path: %q", failed[0].Message)
			}
			if acquireCalls != 0 {
				t.Fatalf("lease acquisition calls = %d, want 0", acquireCalls)
			}
			select {
			case <-runnerCalled:
				t.Fatal("runner started despite still-running workspace session")
			default:
			}

			hub.waveMu.Lock()
			runningCalls := hub.runningCalls
			hub.waveMu.Unlock()
			if runningCalls != 2 {
				t.Fatalf("ListRunningWorkspaceSessions calls = %d, want 2 (initial + one recheck)", runningCalls)
			}
			calls := refresher.snapshot()
			if len(calls) != 1 || calls[0] != (workspaceRefreshCall{
				missionID: tc.running.MissionID, slot: tc.running.Slot,
			}) {
				t.Fatalf("refresh calls = %+v, want exactly one for the blocking seat", calls)
			}
			waitForAdapter(t, 2*time.Second, "rejected dispatch cleanup", func() bool {
				return !manager.HasActiveDispatch(job.MissionID, job.Slot)
			})
		})
	}
}

func TestManagerWriteDispatchDoesNotRefreshManagedReadOnlySessions(t *testing.T) {
	workspace := t.TempDir()
	base := newFakeHub(protocol.WorkspaceBinding{
		WorkspaceKey: "repo:test", PrimaryPath: workspace,
	})
	hub := &wave5oHub{fakeHub: base}
	manager := NewManager(hub, ManagerOptions{ProgressEvery: time.Hour})
	readonlyStarted := make(chan struct{})
	releaseReadonly := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseReadonly) }) }
	defer release()
	writeRan := make(chan struct{}, 1)
	var startOnce sync.Once
	manager.Register(&funcRunner{kind: "engine-a", run: func(_ context.Context, spec DispatchSpec, _ EventSink) (RunOutcome, error) {
		if spec.Permission == PermissionReadOnly {
			startOnce.Do(func() { close(readonlyStarted) })
			<-releaseReadonly
			return RunOutcome{Summary: "只读检查完成"}, nil
		}
		writeRan <- struct{}{}
		return RunOutcome{Summary: "写任务完成"}, nil
	}})

	readonlyJob := baseJob("readonly")
	readonlyJob.MissionID = "mis_managed"
	readonlyJob.Slot = "observer"
	readonlyJob.RunID = "run_managed_readonly"
	readonlyJob.OperationID = "op_managed_readonly"
	manager.HandleDispatch(readonlyJob)
	select {
	case <-readonlyStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("managed readonly run did not start")
	}

	hub.waveMu.Lock()
	hub.running = []protocol.RunningWorkspaceSession{
		{
			MissionID: "mis_managed", Slot: "observer", DisplayName: "内部只读",
			SessionID: "ses_managed", State: "running",
		},
		{
			MissionID: "mis_stale", MissionTitle: "陈旧议题", Slot: "external",
			DisplayName: "外部观察者", SessionID: "ses_external", State: "running",
		},
	}
	hub.waveMu.Unlock()
	refresher := &workspaceRefreshRecorder{hub: hub, markIdle: true}
	manager.SetWorkspaceSessionRefresher(refresher)

	writeJob := baseJob("workspace")
	writeJob.RunID = "run_write"
	writeJob.OperationID = "op_write"
	manager.HandleDispatch(writeJob)
	select {
	case <-writeRan:
	case <-time.After(2 * time.Second):
		t.Fatal("write dispatch did not proceed after refreshing only the external session")
	}
	waitForAdapter(t, 2*time.Second, "write completion with managed readonly run", func() bool {
		base.mu.Lock()
		defer base.mu.Unlock()
		for _, done := range base.done {
			if done.RunID == writeJob.RunID {
				return len(base.failed) == 0
			}
		}
		return false
	})

	hub.waveMu.Lock()
	runningCalls := hub.runningCalls
	remaining := append([]protocol.RunningWorkspaceSession(nil), hub.running...)
	hub.waveMu.Unlock()
	if runningCalls != 2 {
		t.Fatalf("ListRunningWorkspaceSessions calls = %d, want 2", runningCalls)
	}
	calls := refresher.snapshot()
	if len(calls) != 1 || calls[0] != (workspaceRefreshCall{missionID: "mis_stale", slot: "external"}) {
		t.Fatalf("refresh calls = %+v, want only the non-managed external seat", calls)
	}
	if len(remaining) != 1 || remaining[0].MissionID != "mis_managed" || remaining[0].Slot != "observer" {
		t.Fatalf("remaining running sessions = %+v, want only the managed readonly seat", remaining)
	}
	base.mu.Lock()
	acquireCalls := base.acquireCalls
	failed := append([]protocol.RunFailedReport(nil), base.failed...)
	base.mu.Unlock()
	if len(failed) != 0 {
		t.Fatalf("write dispatch failed with managed readonly run active: %+v", failed)
	}
	if acquireCalls != 1 {
		t.Fatalf("lease acquisition calls = %d, want 1 for the write run", acquireCalls)
	}

	release()
	waitForAdapter(t, 2*time.Second, "run cleanup", func() bool {
		return !manager.HasActiveDispatch(readonlyJob.MissionID, readonlyJob.Slot) &&
			!manager.HasActiveDispatch(writeJob.MissionID, writeJob.Slot)
	})
}
