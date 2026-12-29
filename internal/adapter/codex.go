package adapter

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

const maxJSONLineBytes = 4 << 20

// CodexRunner executes the Codex CLI in a dedicated process group.
type CodexRunner struct {
	Bin string
}

func NewCodexRunner(bin string) *CodexRunner {
	return &CodexRunner{Bin: strings.TrimSpace(bin)}
}

func (r *CodexRunner) ProviderKind() string { return "codex" }

func (r *CodexRunner) Capabilities() Capabilities {
	return Capabilities{SupportsResume: true, SupportsStreamJSON: true, SupportsAddDir: true}
}

func (r *CodexRunner) binary() string {
	if strings.TrimSpace(r.Bin) != "" {
		return strings.TrimSpace(r.Bin)
	}
	return "codex"
}

// Arguments is exported for tests and for diagnostics that need to verify the
// exact supported flag set without starting a child process.
func (r *CodexRunner) Arguments(spec DispatchSpec) ([]string, error) {
	prompt := strings.TrimSpace(spec.Prompt)
	if prompt == "" {
		return nil, errors.New("prompt is required")
	}
	permission, ok := validPermissionTier(string(spec.Permission))
	if !ok {
		return nil, fmt.Errorf("unsupported permission tier %q", spec.Permission)
	}
	if strings.TrimSpace(spec.PrimaryPath) == "" {
		return nil, errors.New("primary workspace path is required")
	}
	args := []string{"exec"}
	if spec.NativeSessionID != "" {
		// The installed CLI's `exec resume --help` does not accept -C, -s, or
		// --add-dir. Those unsupported flags are deliberately omitted on resume;
		// cmd.Dir below still anchors the process to the primary workspace and
		// the saved thread retains its own settings.
		args = append(args, "resume", "--json")
		if permission == PermissionElevatedOnce {
			args = append(args, "--dangerously-bypass-approvals-and-sandbox")
		}
		if model := strings.TrimSpace(spec.Model); model != "" {
			args = append(args, "-m", model)
		}
		if effort := strings.TrimSpace(spec.ReasoningEffort); effort != "" {
			args = append(args, "--effort", effort)
		}
		if len(spec.AttachmentPaths) > 0 {
			prompt = dispatchPromptWithImages(
				prompt, spec.AttachmentPaths,
				"用户附带了以下本地图片文件，请使用文件读取工具直接查看并结合回答：",
			)
		}
		args = append(args, spec.NativeSessionID, prompt)
		return args, nil
	}
	args = append(args, "--json", "-C", spec.PrimaryPath)
	for _, extra := range spec.ExtraPaths {
		if strings.TrimSpace(extra) != "" {
			args = append(args, "--add-dir", extra)
		}
	}
	switch permission {
	case PermissionReadOnly:
		args = append(args, "-s", "read-only")
	case PermissionWorkspace:
		args = append(args, "-s", "workspace-write")
	case PermissionElevatedOnce:
		args = append(args, "--dangerously-bypass-approvals-and-sandbox")
	}
	if model := strings.TrimSpace(spec.Model); model != "" {
		args = append(args, "-m", model)
	}
	if effort := strings.TrimSpace(spec.ReasoningEffort); effort != "" {
		args = append(args, "--effort", effort)
	}
	for _, path := range spec.AttachmentPaths {
		if trimmed := strings.TrimSpace(path); trimmed != "" {
			args = append(args, "-i", trimmed)
		}
	}
	args = append(args, prompt)
	return args, nil
}

func (r *CodexRunner) Run(ctx context.Context, spec DispatchSpec, sink EventSink) (RunOutcome, error) {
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
	proc, err := startManagedCommand(ctx, cmd)
	if err != nil {
		sink.OnFailed("SPAWN_FAILED", "无法启动执行子进程")
		return outcome, err
	}
	sessionID := ""
	agentText := ""
	failureMessage := ""
	transientErr := ""
	terminalFailure := false
	turnCompleted := false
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
		if id := codexSessionID(object); id != "" && id != sessionID {
			sessionID = id
			sink.OnSessionRef(id)
		}
		eventType := strings.ToLower(objectString(object, "type"))
		payload := objectMap(object, "payload")
		payloadType := strings.ToLower(objectString(payload, "type"))
		if eventType == "" {
			eventType = payloadType
		}
		if eventType == "turn.completed" || payloadType == "turn.completed" {
			turnCompleted = true
		}
		if msg := objectMap(object, "msg"); msg != nil {
			msgType := strings.ToLower(objectString(msg, "type"))
			if msgType == "agent_message" {
				if text := firstText(msg, "message", "text"); text != "" {
					agentText = text
					sink.OnProgress(text)
				}
			}
		}
		if isFailureEvent(eventType) || isFailureEvent(payloadType) {
			message := codexFailureMessage(object, payload)
			if eventType == "error" && strings.Contains(strings.ToLower(message), "reconnecting") {
				// Codex retries transient stream disconnects in place. Keep the
				// warning for diagnostics but do not treat it as a terminal
				// failure that overrides later completed output.
				transientErr = message
				continue
			}
			terminalFailure = true
			if message != "" {
				failureMessage = message
			}
			continue
		}
		switch eventType {
		case "item.completed", "item.updated", "agent_message", "assistant_message", "response.output_text.delta":
			item := object
			if nested := objectMap(object, "item"); nested != nil {
				item = nested
			} else if payload != nil {
				if nested := objectMap(payload, "item"); nested != nil {
					item = nested
				} else {
					item = payload
				}
			}
			itemType := strings.ToLower(objectString(item, "type"))
			if itemType == "" || itemType == "agent_message" || itemType == "assistant_message" ||
				itemType == "message" || itemType == "text" || itemType == "output_text" {
				if text := firstText(item, "text", "message", "content"); text != "" {
					agentText = text
					sink.OnProgress(text)
				}
			}
		case "result":
			if status := strings.ToLower(objectString(object, "status")); status == "failed" || status == "error" {
				if message := codexFailureMessage(object, payload); message != "" {
					failureMessage = message
				}
			} else if text := firstText(object, "result", "text", "message"); text != "" {
				agentText = text
				sink.OnProgress(text)
			}
		}
	}
	scanErr := scanner.Err()
	_ = proc.stdout.Close()
	waitErr := proc.Wait()
	outcome.SessionID = sessionID
	outcome.Summary = agentText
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
	if failureMessage != "" {
		sink.OnFailed("RUN_FAILED", failureMessage)
		return outcome, errors.New(failureMessage)
	}
	if terminalFailure {
		message := transientErr
		if message == "" {
			message = "Codex 执行失败"
		}
		sink.OnFailed("RUN_FAILED", message)
		return outcome, errors.New(message)
	}
	if waitErr != nil {
		message := childFailure(waitErr, proc.stderrSummary())
		sink.OnFailed("PROCESS_FAILED", message)
		return outcome, waitErr
	}
	if strings.TrimSpace(agentText) == "" {
		if transientErr != "" && !turnCompleted {
			sink.OnFailed("RUN_FAILED", transientErr)
			return outcome, errors.New(transientErr)
		}
		agentText = "执行完成（未返回文本答复）"
		outcome.Summary = agentText
	}
	sink.OnDone(agentText)
	return outcome, nil
}

func isFailureEvent(eventType string) bool {
	switch strings.ToLower(eventType) {
	case "error", "failed", "turn.failed", "thread.failed", "session.failed":
		return true
	default:
		return strings.HasSuffix(strings.ToLower(eventType), ".failed")
	}
}

func codexSessionID(object map[string]json.RawMessage) string {
	for _, key := range []string{"thread_id", "session_id", "conversation_id"} {
		if value := objectString(object, key); value != "" {
			return value
		}
	}
	if thread := objectMap(object, "thread"); thread != nil {
		if value := objectString(thread, "id"); value != "" {
			return value
		}
	}
	eventType := strings.ToLower(objectString(object, "type"))
	if eventType == "thread.started" || eventType == "session.configured" {
		if payload := objectMap(object, "payload"); payload != nil {
			for _, key := range []string{"id", "session_id", "thread_id"} {
				if value := objectString(payload, key); value != "" {
					return value
				}
			}
		}
		if value := objectString(object, "id"); value != "" {
			return value
		}
	}
	return ""
}

func codexFailureMessage(object, payload map[string]json.RawMessage) string {
	for _, container := range []map[string]json.RawMessage{object, payload} {
		if container == nil {
			continue
		}
		for _, key := range []string{"message", "error"} {
			if value := objectString(container, key); value != "" {
				return value
			}
			if nested := objectMap(container, key); nested != nil {
				if value := objectString(nested, "message"); value != "" {
					return value
				}
			}
		}
	}
	return ""
}

func firstText(object map[string]json.RawMessage, keys ...string) string {
	for _, key := range keys {
		raw, ok := object[key]
		if !ok {
			continue
		}
		var value string
		if json.Unmarshal(raw, &value) == nil && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
		var blocks []map[string]json.RawMessage
		if json.Unmarshal(raw, &blocks) == nil {
			parts := make([]string, 0, len(blocks))
			for _, block := range blocks {
				if text := firstText(block, "text", "content"); text != "" {
					parts = append(parts, text)
				}
			}
			if len(parts) > 0 {
				return strings.Join(parts, "\n")
			}
		}
		if nested := objectMap(object, key); nested != nil {
			if text := firstText(nested, "text", "content", "message"); text != "" {
				return text
			}
		}
	}
	return ""
}
