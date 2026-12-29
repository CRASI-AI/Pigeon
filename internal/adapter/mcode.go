package adapter

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const mcodeReadOnlySystemPrompt = "只读模式：不得创建、修改、删除或移动任何文件，不得执行会改变文件或系统状态的写命令（包括安装依赖、构建、提交、推送等）。只允许读取、搜索和分析；若任务需要写操作，请直接说明当前为只读模式。"

// MCodeRunner executes the MiniMax Code CLI in a dedicated process group.
type MCodeRunner struct {
	Bin string
}

func NewMCodeRunner(bin string) *MCodeRunner {
	return &MCodeRunner{Bin: strings.TrimSpace(bin)}
}

func (r *MCodeRunner) ProviderKind() string { return "mcode" }

func (r *MCodeRunner) Capabilities() Capabilities {
	return Capabilities{SupportsResume: true, SupportsStreamJSON: true, SupportsAddDir: false}
}

func (r *MCodeRunner) binary() string {
	if strings.TrimSpace(r.Bin) != "" {
		return strings.TrimSpace(r.Bin)
	}
	if path, err := exec.LookPath("mcode"); err == nil && strings.TrimSpace(path) != "" {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "mcode"
	}
	return filepath.Join(home, ".minimax-code", "bin", "mcode")
}

// Arguments builds the verified exec invocation. The prompt travels over stdin
// after "--input -" so it never reaches argv or flag parsing.
func (r *MCodeRunner) Arguments(spec DispatchSpec) ([]string, error) {
	if strings.TrimSpace(spec.Prompt) == "" {
		return nil, errors.New("prompt is required")
	}
	permission, ok := validPermissionTier(string(spec.Permission))
	if !ok {
		return nil, fmt.Errorf("unsupported permission tier %q", spec.Permission)
	}
	if strings.TrimSpace(spec.PrimaryPath) == "" {
		return nil, errors.New("primary workspace path is required")
	}
	args := []string{"exec", "--output-format", "stream-json", "--cwd", spec.PrimaryPath}
	switch permission {
	case PermissionReadOnly:
		// The installed CLI has no hard read-only preset. smart is its most
		// conservative exec policy (auto); "off" bypasses permission checks and
		// is never used. The appended system instruction narrows the task to
		// read-only behaviour.
		args = append(args, "--permission", "smart", "--append-system-prompt", mcodeReadOnlySystemPrompt)
	case PermissionWorkspace:
		args = append(args, "--permission", "smart")
	case PermissionElevatedOnce:
		args = append(args, "--permission", "full")
	}
	if model := strings.TrimSpace(spec.Model); model != "" {
		args = append(args, "--model", model)
	}
	if effort := strings.TrimSpace(spec.ReasoningEffort); effort != "" {
		args = append(args, "--effort", effort)
	}
	for _, path := range spec.AttachmentPaths {
		if trimmed := strings.TrimSpace(path); trimmed != "" {
			args = append(args, "--file", trimmed)
		}
	}
	if spec.NativeSessionID != "" {
		args = append(args, "--session", spec.NativeSessionID)
	}
	// mcode exec exposes no add-dir equivalent; Additional roots are
	// intentionally not forwarded.
	args = append(args, "--input", "-")
	return args, nil
}

func (r *MCodeRunner) Run(ctx context.Context, spec DispatchSpec, sink EventSink) (RunOutcome, error) {
	outcome := RunOutcome{}
	args, err := r.Arguments(spec)
	if err != nil {
		sink.OnFailed("INVALID_SPEC", err.Error())
		return outcome, err
	}
	if info, statErr := os.Stat(spec.PrimaryPath); statErr != nil || !info.IsDir() {
		err = errors.New("primary workspace path is not an accessible directory")
		sink.OnFailed("WORKSPACE_UNAVAILABLE", err.Error())
		return outcome, err
	}
	cmd := exec.Command(r.binary(), args...)
	cmd.Dir = spec.PrimaryPath
	cmd.Env = childEnvironment(false, "")
	cmd.Stdin = strings.NewReader(spec.Prompt)
	proc, err := startManagedCommand(ctx, cmd)
	if err != nil {
		sink.OnFailed("SPAWN_FAILED", "无法启动执行子进程")
		return outcome, err
	}
	sessionID := ""
	finalOutput := ""
	lastAgentText := ""
	lastCompletedAgentText := ""
	failureMessage := ""
	observedFailure := ""
	transientErr := ""
	terminalFailure := false
	completedRun := false
	scanner := bufio.NewScanner(proc.stdout)
	scanner.Buffer(make([]byte, 64*1024), maxJSONLineBytes)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		object, ok := decodeObject([]byte(line))
		if !ok {
			continue
		}
		if id := mcodeSessionID(object); id != "" && id != sessionID {
			sessionID = id
			sink.OnSessionRef(id)
		}
		eventType := strings.ToLower(objectString(object, "type"))
		switch eventType {
		case "item.started", "item.updated", "item.completed":
			item := objectMap(object, "item")
			if item == nil || strings.ToLower(objectString(item, "type")) != "agent_message" {
				continue
			}
			if text := firstText(item, "content", "contentDelta", "text"); text != "" {
				lastAgentText = text
				if eventType == "item.completed" {
					lastCompletedAgentText = text
				}
				sink.OnProgress(text)
			}
		case "turn.failed":
			terminalFailure = true
			message := mcodeFailureMessage(object)
			if message == "" {
				if status := objectString(object, "status"); status != "" {
					message = "MiniMax 执行失败：" + status
				}
			}
			if message != "" {
				failureMessage = message
			}
		case "exec.completed":
			result := objectMap(object, "result")
			status := ""
			if result != nil {
				status = strings.ToLower(objectString(result, "status"))
			}
			if status == "" {
				status = strings.ToLower(objectString(object, "status"))
			}
			if status != "" && status != "succeeded" && status != "success" && status != "completed" {
				terminalFailure = true
				message := mcodeFailureMessage(object)
				if message == "" {
					message = "MiniMax 执行失败：" + status
				}
				if failureMessage == "" {
					failureMessage = message
				}
				continue
			}
			completedRun = true
			if output := firstText(result, "output", "text", "message"); output != "" {
				finalOutput = output
			}
		default:
			if isFailureEvent(eventType) {
				message := mcodeFailureMessage(object)
				if message == "" {
					message = "MiniMax 执行失败"
				}
				if strings.Contains(strings.ToLower(message), "reconnect") {
					transientErr = message
				} else if observedFailure == "" {
					observedFailure = message
				}
			}
		}
	}
	scanErr := scanner.Err()
	_ = proc.stdout.Close()
	waitErr := proc.Wait()
	summary := strings.TrimSpace(finalOutput)
	if summary == "" {
		summary = strings.TrimSpace(lastCompletedAgentText)
	}
	if summary == "" {
		summary = strings.TrimSpace(lastAgentText)
	}
	hasAnswer := summary != ""
	if summary == "" {
		summary = "执行完成（未返回文本答复）"
	}
	outcome.SessionID = sessionID
	outcome.Summary = summary
	if scanErr != nil {
		if ctx.Err() != nil {
			sink.OnFailed("CANCELLED", "执行已取消")
			return outcome, ctx.Err()
		}
		sink.OnFailed("STREAM_FAILED", "无法读取执行输出")
		return outcome, scanErr
	}
	if ctx.Err() != nil {
		sink.OnFailed("CANCELLED", "执行已取消")
		return outcome, ctx.Err()
	}
	if terminalFailure || failureMessage != "" {
		if failureMessage == "" {
			failureMessage = "MiniMax 执行失败"
		}
		sink.OnFailed("RUN_FAILED", failureMessage)
		return outcome, errors.New(failureMessage)
	}
	if waitErr != nil {
		message := childFailure(waitErr, proc.stderrSummary())
		sink.OnFailed("PROCESS_FAILED", message)
		return outcome, waitErr
	}
	if !completedRun {
		if observedFailure != "" {
			sink.OnFailed("RUN_FAILED", observedFailure)
			return outcome, errors.New(observedFailure)
		}
		if transientErr != "" && !hasAnswer {
			sink.OnFailed("RUN_FAILED", transientErr)
			return outcome, errors.New(transientErr)
		}
	}
	sink.OnDone(summary)
	return outcome, nil
}

func mcodeSessionID(object map[string]json.RawMessage) string {
	if id := objectString(object, "sessionId"); id != "" {
		return id
	}
	if result := objectMap(object, "result"); result != nil {
		return objectString(result, "sessionId")
	}
	return ""
}

func mcodeFailureMessage(object map[string]json.RawMessage) string {
	containers := []map[string]json.RawMessage{object}
	if result := objectMap(object, "result"); result != nil {
		containers = append(containers, result)
	}
	for _, container := range containers {
		for _, key := range []string{"message", "error", "detail"} {
			if value := objectString(container, key); value != "" {
				return value
			}
			if nested := objectMap(container, key); nested != nil {
				if value := objectString(nested, "message"); value != "" {
					return value
				}
				if value := objectString(nested, "code"); value != "" {
					return value
				}
			}
		}
	}
	return ""
}
