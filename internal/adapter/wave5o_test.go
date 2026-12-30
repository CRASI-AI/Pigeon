package adapter

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"pigeon/internal/protocol"
)

type wave5oHub struct {
	*fakeHub

	waveMu sync.Mutex

	siblingSummary string
	siblingErr     error
	siblingCalls   int

	running      protocol.RunningWorkspaceSession
	runningFound bool
	runningErr   error
	runningCalls int

	escalations []protocol.ElevatedRetryProposal
}

func (h *wave5oHub) RecentSiblingContext(_ context.Context, _, _ string) (string, error) {
	h.waveMu.Lock()
	defer h.waveMu.Unlock()
	h.siblingCalls++
	return h.siblingSummary, h.siblingErr
}

func (h *wave5oHub) FindRunningWorkspaceSession(_ context.Context, _, _, _ string) (protocol.RunningWorkspaceSession, bool, error) {
	h.waveMu.Lock()
	defer h.waveMu.Unlock()
	h.runningCalls++
	return h.running, h.runningFound, h.runningErr
}

func (h *wave5oHub) ProposeElevatedRetryGate(_ context.Context, req protocol.ElevatedRetryProposal) (string, error) {
	h.waveMu.Lock()
	h.escalations = append(h.escalations, req)
	h.waveMu.Unlock()
	return "gate_wave5o", nil
}

func TestManagerInjectsSiblingContextWithoutPollutingJobPrompt(t *testing.T) {
	workspace := t.TempDir()
	base := newFakeHub(protocol.WorkspaceBinding{
		WorkspaceKey: "repo:test", PrimaryPath: workspace,
	})
	hub := &wave5oHub{
		fakeHub:        base,
		siblingSummary: "乙角色：外部会话已确认接口\n\n丙角色：编号从 5 开始",
	}
	manager := NewManager(hub, ManagerOptions{ProgressEvery: time.Hour})
	specCh := make(chan DispatchSpec, 1)
	manager.Register(&funcRunner{kind: "engine-a", run: func(_ context.Context, spec DispatchSpec, _ EventSink) (RunOutcome, error) {
		specCh <- spec
		return RunOutcome{}, errors.New("operation not permitted")
	}})
	job := baseJob("workspace")
	job.Prompt = "请完成登录修复"
	manager.HandleDispatch(job)
	var spec DispatchSpec
	select {
	case spec = <-specCh:
	case <-time.After(2 * time.Second):
		t.Fatal("runner did not receive dispatch spec")
	}
	wantPrompt := siblingContextHeader +
		"乙角色：外部会话已确认接口\n\n丙角色：编号从 5 开始" +
		currentInstructionHeader + "请完成登录修复"
	if spec.Prompt != wantPrompt {
		t.Fatalf("runner prompt = %q, want %q", spec.Prompt, wantPrompt)
	}

	waitForAdapter(t, 3*time.Second, "sandbox escalation proposal", func() bool {
		hub.waveMu.Lock()
		defer hub.waveMu.Unlock()
		return len(hub.escalations) == 1
	})
	hub.waveMu.Lock()
	proposal := hub.escalations[0]
	hub.waveMu.Unlock()
	if proposal.Prompt != job.Prompt {
		t.Fatalf("escalation proposal prompt = %q, want original %q", proposal.Prompt, job.Prompt)
	}
	if strings.Contains(proposal.Prompt, siblingContextHeader) ||
		strings.Contains(proposal.Prompt, currentInstructionHeader) {
		t.Fatalf("escalation proposal was polluted with sibling context: %q", proposal.Prompt)
	}
	waitForAdapter(t, 2*time.Second, "failure cleanup", func() bool {
		return !manager.HasActiveDispatch(job.MissionID, job.Slot)
	})
}

func TestManagerSiblingContextComposesWithDesktopFallback(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	brainRoot := filepath.Join(base, "brain")
	ref := "desktop-ref-wave5o"
	transcript := filepath.Join(brainRoot, ref, ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(transcript), 0o700); err != nil {
		t.Fatal(err)
	}
	lines := strings.Join([]string{
		`{"type":"USER_INPUT","content":` + strconv.Quote("桌面历史问题") + `}`,
		`{"type":"PLANNER_RESPONSE","status":"DONE","content":` + strconv.Quote("桌面历史回复") + `}`,
	}, "\n") + "\n"
	if err := os.WriteFile(transcript, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	script := writeExecutable(t, base, "fake-desktop-compose", `#!/bin/sh
for arg in "$@"; do
  case "$arg" in
    --print=*) printf '%s' "$arg" > prompt.txt ;;
  esac
done
printf '%s\n' '{"event":"init","conversation_id":"conv-compose"}'
printf '%s\n' '{"event":"result","result":{"conversation_id":"conv-compose","status":"SUCCESS","response":"完成"}}'
`)
	runner := NewAgyRunner(script)
	runner.CLIStoreDir = filepath.Join(base, "cli-store")
	runner.DesktopBrainDir = brainRoot
	siblingPrompt := siblingContextHeader + "乙角色：同议题结论" +
		currentInstructionHeader + "当前新指令"
	sink := &recordingSink{}
	if _, err := runner.Run(context.Background(), DispatchSpec{
		PrimaryPath: workspace, Permission: PermissionReadOnly, Prompt: siblingPrompt,
		NativeSessionID: ref,
	}, sink); err != nil {
		t.Fatalf("Run: %v", err)
	}
	recorded := readTestFile(t, filepath.Join(workspace, "prompt.txt"))
	for _, needle := range []string{
		agyDesktopContextHeader, "桌面历史问题", "桌面历史回复",
		siblingContextHeader, "乙角色：同议题结论",
		currentInstructionHeader + "当前新指令",
	} {
		if !strings.Contains(recorded, needle) {
			t.Fatalf("composed prompt missing %q: %q", needle, recorded)
		}
	}
}

func TestManagerBlocksWriteDispatchWhenWorkspaceSessionRunning(t *testing.T) {
	for _, permission := range []string{"workspace", "elevated_once"} {
		t.Run(permission, func(t *testing.T) {
			workspace := t.TempDir()
			base := newFakeHub(protocol.WorkspaceBinding{
				WorkspaceKey: "repo:test", PrimaryPath: workspace,
			})
			hub := &wave5oHub{
				fakeHub: base,
				running: protocol.RunningWorkspaceSession{
					MissionID: "mis_observer", MissionTitle: "观察任务",
					Slot: "observer", DisplayName: "观察者", SessionID: "ses_observer", State: "running",
				},
				runningFound: true,
			}
			manager := NewManager(hub, ManagerOptions{ProgressEvery: time.Hour})
			runnerCalled := false
			manager.Register(&funcRunner{kind: "engine-a", run: func(context.Context, DispatchSpec, EventSink) (RunOutcome, error) {
				runnerCalled = true
				return RunOutcome{Summary: "ok"}, nil
			}})
			job := baseJob(permission)
			manager.HandleDispatch(job)
			waitForAdapter(t, 2*time.Second, "running workspace rejection", func() bool {
				base.mu.Lock()
				defer base.mu.Unlock()
				return len(base.failed) == 1
			})
			base.mu.Lock()
			failed := base.failed[0]
			acquireCalls := base.acquireCalls
			base.mu.Unlock()
			if runnerCalled {
				t.Fatal("runner started despite running workspace session")
			}
			if acquireCalls != 0 {
				t.Fatalf("lease acquisition calls = %d, want 0", acquireCalls)
			}
			if failed.Code != protocol.CodeLeaseBusy ||
				!strings.Contains(failed.Message, "观察者") ||
				!strings.Contains(failed.Message, "该工作区运行") ||
				!strings.Contains(failed.Message, "空闲") {
				t.Fatalf("running workspace failure = %+v", failed)
			}
			if strings.Contains(failed.Message, workspace) {
				t.Fatalf("failure leaked workspace path: %q", failed.Message)
			}
			hub.waveMu.Lock()
			runningCalls := hub.runningCalls
			hub.waveMu.Unlock()
			if runningCalls == 0 {
				t.Fatal("write dispatch did not consult running workspace session finder")
			}
		})
	}
}

func TestManagerAllowsReadOnlyDispatchWhileWorkspaceSessionRunning(t *testing.T) {
	workspace := t.TempDir()
	base := newFakeHub(protocol.WorkspaceBinding{
		WorkspaceKey: "repo:test", PrimaryPath: workspace,
	})
	hub := &wave5oHub{
		fakeHub: base,
		running: protocol.RunningWorkspaceSession{
			MissionID: "mis_observer", Slot: "observer", DisplayName: "观察者", State: "running",
		},
		runningFound: true,
	}
	manager := NewManager(hub, ManagerOptions{ProgressEvery: time.Hour})
	manager.Register(&funcRunner{kind: "engine-a", run: func(context.Context, DispatchSpec, EventSink) (RunOutcome, error) {
		return RunOutcome{Summary: "只读检查完成"}, nil
	}})
	manager.HandleDispatch(baseJob("readonly"))
	waitForAdapter(t, 2*time.Second, "readonly completion", func() bool {
		base.mu.Lock()
		defer base.mu.Unlock()
		return len(base.done) == 1 && len(base.failed) == 0
	})
	hub.waveMu.Lock()
	runningCalls := hub.runningCalls
	hub.waveMu.Unlock()
	if runningCalls != 0 {
		t.Fatalf("readonly dispatch consulted running workspace finder %d times, want 0", runningCalls)
	}
}
