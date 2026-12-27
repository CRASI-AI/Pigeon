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

// AgyRunner executes the Antigravity CLI with zero writes to its global
// configuration. The optional proxy is injected only into this child's cmd.Env.
type AgyRunner struct {
	Bin string
	// CLIStoreDir overrides the default Antigravity CLI conversation store.
	// Production leaves it empty; tests point it at a private fixture so no
	// real host conversation store is consulted.
	CLIStoreDir string
}

const (
	agyDesktopFallbackNotice = "当前挂载的是桌面端只读会话，已自动开启可续接的 CLI 会话执行本次指令"
)

type agyResumeFallback int

const (
	agyResumeAvailable agyResumeFallback = iota
	agyResumeDesktopOnly
)

func NewAgyRunner(bin string) *AgyRunner {
	return &AgyRunner{Bin: strings.TrimSpace(bin)}
}

func (r *AgyRunner) ProviderKind() string { return "agy" }

func (r *AgyRunner) Capabilities() Capabilities {
	return Capabilities{SupportsResume: true, SupportsStreamJSON: true, SupportsAddDir: true}
}

func (r *AgyRunner) binary() string {
	if strings.TrimSpace(r.Bin) != "" {
		return strings.TrimSpace(r.Bin)
	}
	return "agy"
}

// Arguments resolves the requested native reference against the read-only CLI
// store first. A desktop session ID is never forwarded to --conversation;
// doing so makes agy fail with "trajectory not found".
func (r *AgyRunner) Arguments(spec DispatchSpec) ([]string, error) {
	resumeID, _ := r.resolveResume(spec.NativeSessionID)
	return r.arguments(spec, resumeID)
}

func (r *AgyRunner) arguments(spec DispatchSpec, resumeID string) ([]string, error) {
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
	args := []string{"--output-format", "stream-json", "--no-server"}
	switch permission {
	case PermissionReadOnly:
		args = append(args, "--mode", "plan", "--sandbox")
	case PermissionWorkspace:
		args = append(args, "--mode", "accept-edits", "--sandbox")
	case PermissionElevatedOnce:
		args = append(args, "--mode", "auto")
	}
	if resumeID != "" {
		args = append(args, "--conversation", resumeID)
	} else if hint := strings.TrimSpace(spec.ProviderHints["agy"]); hint != "" {
		args = append(args, "--project", hint)
	}
	for _, extra := range spec.ExtraPaths {
		if strings.TrimSpace(extra) != "" {
			args = append(args, "--add-dir", extra)
		}
	}
	// --print takes a string value. Attaching it with "=" keeps prompts that
	// begin with "-" from being parsed as flags and prevents a bare --print
	// from swallowing an option that follows it.
	args = append(args, "--print="+prompt)
	return args, nil
}

func (r *AgyRunner) Run(ctx context.Context, spec DispatchSpec, sink EventSink) (RunOutcome, error) {
	outcome := RunOutcome{}
	resumeID, fallback := r.resolveResume(spec.NativeSessionID)
	args, err := r.arguments(spec, resumeID)
	if err != nil {
		sink.OnFailed("INVALID_SPEC", err.Error())
		return outcome, err
	}
	if info, statErr := os.Stat(spec.PrimaryPath); statErr != nil || !info.IsDir() {
		err = errors.New("primary workspace path is not an accessible directory")
		sink.OnFailed("WORKSPACE_UNAVAILABLE", err.Error())
		return outcome, err
	}
	switch fallback {
	case agyResumeDesktopOnly:
		sink.OnProgress(agyDesktopFallbackNotice)
	}
	cmd := exec.Command(r.binary(), args...)
	cmd.Dir = spec.PrimaryPath
	cmd.Env = childEnvironment(true, spec.ProxyURL)
	proc, err := startManagedCommand(ctx, cmd)
	if err != nil {
		sink.OnFailed("SPAWN_FAILED", "无法启动执行子进程")
		return outcome, err
	}
	conversationID := ""
	finalAnswer := ""
	lastAssistant := ""
	var streamed strings.Builder
	failureMessage := ""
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
		if id := agyConversationID(object); id != "" && id != conversationID {
			conversationID = id
			sink.OnSessionRef(id)
		}
		eventType := agyEventType(object)
		if agyFailureEvent(eventType) {
			if message := agyFailureMessage(object); message != "" {
				failureMessage = message
			}
			continue
		}
		if eventType == "result" && agyResultFailed(object) {
			if message := agyResultFailureMessage(object); message != "" {
				failureMessage = message
			} else {
				failureMessage = "Antigravity 执行失败"
			}
			continue
		}
		text := agyEventText(object, eventType)
		if text == "" {
			continue
		}
		if eventType == "result" || eventType == "final" || eventType == "completed" {
			finalAnswer = text
		} else if agyEventIsDelta(object, eventType) {
			streamed.WriteString(text)
		} else {
			lastAssistant = text
		}
		sink.OnProgress(text)
	}
	scanErr := scanner.Err()
	_ = proc.stdout.Close()
	waitErr := proc.Wait()
	summary := finalAnswer
	if summary == "" {
		summary = streamed.String()
	}
	if strings.TrimSpace(summary) == "" {
		summary = lastAssistant
	}
	if strings.TrimSpace(summary) == "" {
		summary = "执行完成（未返回文本答复）"
	}
	outcome.SessionID = conversationID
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
	if failureMessage != "" {
		sink.OnFailed("RUN_FAILED", failureMessage)
		return outcome, errors.New(failureMessage)
	}
	if waitErr != nil {
		message := childFailure(waitErr, proc.stderrSummary())
		sink.OnFailed("PROCESS_FAILED", message)
		return outcome, waitErr
	}
	sink.OnDone(summary)
	return outcome, nil
}

func (r *AgyRunner) cliStoreDir() string {
	if value := strings.TrimSpace(r.CLIStoreDir); value != "" {
		return value
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".gemini", "antigravity-cli")
}

// resolveResume only stats the CLI conversations directory named by the
// caller. A desktop session (or any unknown reference) is not in that store,
// so it is never forwarded to --conversation.
func (r *AgyRunner) resolveResume(rawID string) (string, agyResumeFallback) {
	id := strings.TrimSpace(rawID)
	if id == "" {
		return "", agyResumeAvailable
	}
	if !validAgyConversationID(id) {
		return "", agyResumeDesktopOnly
	}
	root := r.cliStoreDir()
	if root == "" {
		return "", agyResumeDesktopOnly
	}
	conversationFile := filepath.Join(root, "conversations", id+".db")
	if info, err := os.Stat(conversationFile); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
		return id, agyResumeAvailable
	}
	return "", agyResumeDesktopOnly
}

func validAgyConversationID(id string) bool {
	if id == "" || len(id) > 256 {
		return false
	}
	for _, r := range id {
		if r < 0x20 || r == 0x7f || r == '/' || r == '\\' {
			return false
		}
	}
	return true
}

func agyEventType(object map[string]json.RawMessage) string {
	if value := strings.ToLower(objectString(object, "event")); value != "" {
		return value
	}
	return strings.ToLower(objectString(object, "type"))
}

func agyConversationID(object map[string]json.RawMessage) string {
	for _, key := range []string{"conversation_id", "conversationId", "session_id", "thread_id"} {
		if value := objectString(object, key); value != "" {
			return value
		}
	}
	for _, key := range []string{"conversation", "session", "result", "message"} {
		if nested := objectMap(object, key); nested != nil {
			for _, idKey := range []string{"conversation_id", "conversationId", "session_id", "id"} {
				if value := objectString(nested, idKey); value != "" {
					return value
				}
			}
		}
	}
	return ""
}

func agyFailureEvent(eventType string) bool {
	value := strings.ToLower(eventType)
	return value == "error" || value == "failed" || strings.HasSuffix(value, ".failed") ||
		strings.Contains(value, "error")
}

func agyFailureMessage(object map[string]json.RawMessage) string {
	for _, key := range []string{"message", "error", "reason", "detail"} {
		if value := objectString(object, key); value != "" {
			return value
		}
		if nested := objectMap(object, key); nested != nil {
			if value := objectString(nested, "message"); value != "" {
				return value
			}
		}
	}
	return ""
}

func agyResultFailed(object map[string]json.RawMessage) bool {
	result := objectMap(object, "result")
	if result == nil {
		return false
	}
	status := strings.ToUpper(strings.TrimSpace(objectString(result, "status")))
	return status != "" && status != "SUCCESS" && status != "OK" && status != "COMPLETED"
}

func agyResultFailureMessage(object map[string]json.RawMessage) string {
	if result := objectMap(object, "result"); result != nil {
		if message := agyFailureMessage(result); message != "" {
			return message
		}
		if status := strings.TrimSpace(objectString(result, "status")); status != "" {
			return "Antigravity 执行失败：" + status
		}
	}
	return ""
}

func agyEventIsDelta(object map[string]json.RawMessage, eventType string) bool {
	if strings.Contains(eventType, "delta") || strings.Contains(eventType, "chunk") {
		return true
	}
	update := objectMap(object, "step_update")
	_, hasTextDelta := update["text_delta"]
	return update != nil && hasTextDelta
}

func agyEventText(object map[string]json.RawMessage, eventType string) string {
	switch eventType {
	case "user", "user_message", "tool", "tool_call", "tool_result", "tool_use", "thinking", "reasoning":
		return ""
	}
	if role := strings.ToLower(objectString(object, "role")); role == "user" || role == "tool" || role == "system" {
		return ""
	}
	if eventType == "result" || eventType == "final" || eventType == "completed" {
		if text := agyValueText(object["result"]); text != "" {
			return text
		}
	}
	if eventType == "step_update" {
		update := objectMap(object, "step_update")
		if update == nil || !strings.EqualFold(objectString(update, "step_type"), "agent_response") {
			return ""
		}
		if raw, ok := update["text_delta"]; ok {
			var text string
			if json.Unmarshal(raw, &text) == nil {
				return text
			}
		}
		for _, key := range []string{"text", "response"} {
			if text := agyValueText(update[key]); text != "" {
				return text
			}
		}
		return ""
	}
	if message := objectMap(object, "message"); message != nil {
		if role := strings.ToLower(objectString(message, "role")); role == "user" || role == "tool" || role == "system" {
			return ""
		}
		if text := agyValueText(object["message"]); text != "" {
			return text
		}
	}
	if delta := objectMap(object, "delta"); delta != nil {
		if text := agyValueText(object["delta"]); text != "" {
			return text
		}
	}
	for _, key := range []string{"text", "delta", "content", "response"} {
		if text := agyValueText(object[key]); text != "" {
			return text
		}
	}
	return ""
}

func agyValueText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var scalar string
	if json.Unmarshal(raw, &scalar) == nil {
		return strings.TrimSpace(scalar)
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) == nil {
		if role := strings.ToLower(objectString(object, "role")); role == "user" || role == "tool" || role == "system" {
			return ""
		}
		if kind := strings.ToLower(objectString(object, "type")); kind == "tool_use" || kind == "tool_result" || kind == "thinking" {
			return ""
		}
		for _, key := range []string{"text", "delta", "content", "message", "result", "response"} {
			if text := agyValueText(object[key]); text != "" {
				return text
			}
		}
		return ""
	}
	var array []json.RawMessage
	if json.Unmarshal(raw, &array) == nil {
		parts := make([]string, 0, len(array))
		for _, item := range array {
			if text := agyValueText(item); text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}
