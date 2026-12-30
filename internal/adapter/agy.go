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
	"time"
)

// AgyRunner executes the Antigravity CLI with zero writes to its global
// configuration. The optional proxy is injected only into this child's cmd.Env.
type AgyRunner struct {
	Bin string
	// CLIStoreDir overrides the default Antigravity CLI conversation store.
	// Production leaves it empty; tests point it at a private fixture so no
	// real host conversation store is consulted.
	CLIStoreDir string
	// DesktopBrainDir overrides the default desktop Antigravity brain root.
	// It is only ever read from; tests point it at a private fixture instead
	// of the host's real desktop store.
	DesktopBrainDir string
	// ResolveModel maps a catalog model plus effort to one exact CLI variant.
	// The optional hook keeps tests and older callers on suffix normalization.
	ResolveModel func(ctx context.Context, model, effort string) (string, string)
}

const (
	agyDesktopFallbackNotice      = "当前挂载的是桌面端只读会话，已自动开启可续接的 CLI 会话执行本次指令"
	agyReadOnlyConstraintPrefix   = "只读约束：禁止修改、创建、删除文件或执行任何写操作；仅允许只读检查与只读命令。\n\n"
	agyDesktopContextHeader       = "【已关联桌面会话的近期上下文摘要（只读衔接）】\n"
	agyDesktopCurrentPromptHeader = "\n【当前新指令】\n"
	agyDesktopMaxContextBytes     = 3000
	agyDesktopMaxRoundBytes       = 700
	agyDesktopMaxRounds           = 4
	agyProgressMinInterval        = 1500 * time.Millisecond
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
	args, _, err := r.prepare(context.Background(), spec)
	return args, err
}

func (r *AgyRunner) prepare(ctx context.Context, spec DispatchSpec) ([]string, agyResumeFallback, error) {
	resumeID, fallback := r.resolveResume(spec.NativeSessionID)
	if fallback == agyResumeDesktopOnly {
		if summary := r.desktopContextSummary(spec.NativeSessionID); summary != "" {
			original := strings.TrimSpace(spec.Prompt)
			if original != "" {
				if strings.HasPrefix(original, siblingContextHeader) &&
					strings.Contains(original, currentInstructionHeader) {
					spec.Prompt = agyDesktopContextHeader + summary + "\n\n" + original
				} else {
					spec.Prompt = agyDesktopContextHeader + summary + agyDesktopCurrentPromptHeader + original
				}
			}
		}
	}
	args, err := r.arguments(ctx, spec, resumeID)
	return args, fallback, err
}

func (r *AgyRunner) arguments(ctx context.Context, spec DispatchSpec, resumeID string) ([]string, error) {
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
	if len(spec.AttachmentPaths) > 0 {
		prompt = dispatchPromptWithImages(
			prompt, spec.AttachmentPaths,
			"用户附带了以下本地图片文件，请使用文件读取工具直接查看并结合回答：",
		)
	}
	args := []string{"--output-format", "stream-json", "--no-server"}
	switch permission {
	case PermissionReadOnly:
		args = append(args, "--mode", "auto", "--sandbox")
		prompt = agyReadOnlyConstraintPrefix + prompt
	case PermissionWorkspace:
		args = append(args, "--mode", "auto", "--sandbox")
	case PermissionElevatedOnce:
		args = append(args, "--mode", "auto")
	}
	model := strings.TrimSpace(spec.Model)
	effort := strings.TrimSpace(spec.ReasoningEffort)
	if r.ResolveModel != nil {
		model, effort = r.ResolveModel(ctx, model, effort)
	} else {
		model, effort = normalizeAgyModelEffort(model, effort)
	}
	model = strings.TrimSpace(model)
	effort = strings.TrimSpace(effort)
	if model != "" {
		args = append(args, "--model", model)
	}
	if effort != "" {
		args = append(args, "--effort", effort)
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
	if dir := strings.TrimSpace(spec.AttachmentDir); dir != "" {
		args = append(args, "--add-dir", dir)
	}
	// --print takes a string value. Attaching it with "=" keeps prompts that
	// begin with "-" from being parsed as flags and prevents a bare --print
	// from swallowing an option that follows it.
	args = append(args, "--print="+prompt)
	return args, nil
}

func dispatchPromptWithImages(prompt string, paths []string, intro string) string {
	filtered := make([]string, 0, len(paths))
	for _, path := range paths {
		if trimmed := strings.TrimSpace(path); trimmed != "" {
			filtered = append(filtered, trimmed)
		}
	}
	if len(filtered) == 0 {
		return prompt
	}
	base := strings.TrimSpace(prompt)
	if base == "" {
		base = "请查看附图"
	}
	return base + "\n\n" + intro + "\n" + strings.Join(filtered, "\n")
}

func (r *AgyRunner) Run(ctx context.Context, spec DispatchSpec, sink EventSink) (RunOutcome, error) {
	outcome := RunOutcome{}
	args, fallback, err := r.prepare(ctx, spec)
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
	stepErrorMessage := ""
	permissionDenied := false
	permissionMessage := ""
	lastProgressAt := time.Time{}
	lastProgressText := ""
	emitProgress := func(text string) {
		text = strings.TrimSpace(text)
		if text == "" || text == lastProgressText {
			return
		}
		now := time.Now()
		if !lastProgressAt.IsZero() && now.Sub(lastProgressAt) < agyProgressMinInterval {
			return
		}
		lastProgressAt = now
		lastProgressText = text
		sink.OnProgress(text)
	}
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
		if problem := agyStepUpdateProblem(object, eventType); problem != nil {
			if problem.permissionDenied {
				permissionDenied = true
				if problem.message != "" {
					permissionMessage = problem.message
				}
			}
			if problem.message != "" {
				stepErrorMessage = problem.message
			} else {
				stepErrorMessage = "Antigravity 步骤执行失败"
			}
			continue
		}
		if agyFailureEvent(eventType) {
			if message := agyFailureMessage(object); message != "" {
				failureMessage = message
				if agyIsPermissionDenied(message) {
					permissionDenied = true
					permissionMessage = message
				}
			}
			continue
		}
		if eventType == "result" && agyResultFailed(object) {
			if message := agyResultFailureMessage(object); message != "" {
				failureMessage = message
			} else {
				failureMessage = "Antigravity 执行失败"
			}
			if agyIsPermissionDenied(failureMessage) {
				permissionDenied = true
				permissionMessage = failureMessage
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
			// Coalesce fine-grained text deltas into a throttled stage notice;
			// the complete answer is delivered once via OnDone.
			emitProgress("Antigravity 正在生成答复…")
		} else {
			lastAssistant = text
			emitProgress(text)
		}
	}
	scanErr := scanner.Err()
	_ = proc.stdout.Close()
	waitErr := proc.Wait()
	summary := strings.TrimSpace(finalAnswer)
	if summary == "" {
		summary = strings.TrimSpace(streamed.String())
	}
	if summary == "" {
		summary = strings.TrimSpace(lastAssistant)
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
	if summary == "" {
		if permissionDenied {
			detail := strings.TrimSpace(permissionMessage)
			if detail == "" {
				detail = strings.TrimSpace(stepErrorMessage)
			}
			if detail == "" {
				detail = strings.TrimSpace(failureMessage)
			}
			if detail == "" {
				detail = "Antigravity 权限检查未通过，已拒绝执行"
			}
			sink.OnFailed("PERMISSION_DENIED", detail)
			return outcome, errors.New(detail)
		}
		if stepErrorMessage != "" {
			sink.OnFailed("RUN_FAILED", stepErrorMessage)
			return outcome, errors.New(stepErrorMessage)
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
		message := "Antigravity 未返回有效答复"
		sink.OnFailed("EMPTY_RESPONSE", message)
		return outcome, errors.New(message)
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

func (r *AgyRunner) desktopBrainDir() string {
	if value := strings.TrimSpace(r.DesktopBrainDir); value != "" {
		return value
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".gemini", "antigravity", "brain")
}

type agyDesktopRound struct {
	user      string
	assistant string
}

type agyDesktopTranscriptRecord struct {
	Type    string `json:"type"`
	Source  string `json:"source"`
	Status  string `json:"status"`
	Content string `json:"content"`
}

// desktopContextSummary reads the desktop session's read-only transcript and
// returns a bounded summary of the most recent completed rounds. Any missing
// or unreadable transcript degrades to an empty summary.
func (r *AgyRunner) desktopContextSummary(rawID string) string {
	id := strings.TrimSpace(rawID)
	if !validAgyConversationID(id) {
		return ""
	}
	root := r.desktopBrainDir()
	if root == "" {
		return ""
	}
	path := filepath.Join(root, id, ".system_generated", "logs", "transcript.jsonl")
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	rounds := make([]agyDesktopRound, 0, agyDesktopMaxRounds+1)
	current := agyDesktopRound{}
	flush := func() {
		if current.user != "" && current.assistant != "" {
			rounds = append(rounds, current)
		}
		current = agyDesktopRound{}
	}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), maxJSONLineBytes)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var record agyDesktopTranscriptRecord
		if json.Unmarshal([]byte(line), &record) != nil {
			continue
		}
		kind := strings.ToUpper(strings.TrimSpace(record.Type))
		switch {
		case kind == "USER_INPUT" || strings.EqualFold(strings.TrimSpace(record.Source), "USER_INPUT"):
			text := cleanAgyDesktopText(record.Content)
			if text == "" {
				continue
			}
			if current.user != "" || current.assistant != "" {
				flush()
			}
			current.user = text
		case kind == "PLANNER_RESPONSE" && strings.EqualFold(strings.TrimSpace(record.Status), "DONE"):
			text := cleanAgyDesktopText(record.Content)
			if text == "" {
				continue
			}
			current.assistant = text
		}
	}
	flush()
	if len(rounds) == 0 {
		return ""
	}
	if len(rounds) > agyDesktopMaxRounds {
		rounds = rounds[len(rounds)-agyDesktopMaxRounds:]
	}
	blocks := make([]string, 0, len(rounds))
	used := 0
	for i := len(rounds) - 1; i >= 0 && len(blocks) < agyDesktopMaxRounds; i-- {
		block := formatAgyDesktopRound(rounds[i])
		separator := 0
		if len(blocks) > 0 {
			separator = 2
		}
		if used+separator+len(block) > agyDesktopMaxContextBytes {
			remaining := agyDesktopMaxContextBytes - used - separator
			if remaining > 0 {
				blocks = append(blocks, truncateUTF8Bytes(block, remaining))
			} else if len(blocks) == 0 {
				blocks = append(blocks, truncateUTF8Bytes(block, agyDesktopMaxContextBytes))
			}
			break
		}
		blocks = append(blocks, block)
		used += separator + len(block)
	}
	for left, right := 0, len(blocks)-1; left < right; left, right = left+1, right-1 {
		blocks[left], blocks[right] = blocks[right], blocks[left]
	}
	return strings.Join(blocks, "\n\n")
}

func formatAgyDesktopRound(round agyDesktopRound) string {
	const userLabel = "用户："
	const assistantLabel = "\n助手："
	budget := agyDesktopMaxRoundBytes - len(userLabel) - len(assistantLabel)
	if budget < 2 {
		return ""
	}
	user := truncateUTF8Bytes(strings.TrimSpace(round.user), budget/3)
	assistant := truncateUTF8Bytes(
		strings.TrimSpace(round.assistant), budget-len(user),
	)
	block := userLabel + user + assistantLabel + assistant
	return truncateUTF8Bytes(block, agyDesktopMaxRoundBytes)
}

func cleanAgyDesktopText(raw string) string {
	value := stripAgyDesktopBlock(raw, "ADDITIONAL_METADATA")
	value = stripAgyDesktopBlock(value, "USER_SETTINGS_CHANGE")
	replacer := strings.NewReplacer(
		"<USER_REQUEST>", "", "</USER_REQUEST>", "",
		"<ADDITIONAL_METADATA>", "", "</ADDITIONAL_METADATA>", "",
		"<USER_SETTINGS_CHANGE>", "", "</USER_SETTINGS_CHANGE>", "",
	)
	value = stripAgyTruncatedMarkers(replacer.Replace(value))
	return strings.TrimSpace(value)
}

func stripAgyTruncatedMarkers(value string) string {
	for {
		start := strings.Index(value, "<truncated")
		if start < 0 {
			break
		}
		rest := value[start:]
		end := strings.Index(rest, ">")
		if end < 0 {
			value = value[:start]
			break
		}
		value = value[:start] + rest[end+1:]
	}
	return strings.ReplaceAll(value, "</truncated>", "")
}

func stripAgyDesktopBlock(value, tag string) string {
	open := "<" + tag + ">"
	closeTag := "</" + tag + ">"
	for {
		start := strings.Index(value, open)
		if start < 0 {
			return value
		}
		rest := value[start+len(open):]
		end := strings.Index(rest, closeTag)
		if end < 0 {
			return value[:start]
		}
		value = value[:start] + rest[end+len(closeTag):]
	}
}

func agyIsPermissionDenied(text string) bool {
	lower := strings.ToLower(text)
	if lower == "" {
		return false
	}
	for _, needle := range []string{
		"permission check failed", "user denied permission",
		"permission denied", "permission_denied", "denied permission",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return strings.Contains(lower, "permission") &&
		(strings.Contains(lower, "denied") || strings.Contains(lower, "failed"))
}

type agyStepProblem struct {
	message          string
	permissionDenied bool
}

func agyStepUpdateProblem(object map[string]json.RawMessage, eventType string) *agyStepProblem {
	if eventType != "step_update" {
		return nil
	}
	update := objectMap(object, "step_update")
	if update == nil {
		if nested := objectMap(object, "step"); nested != nil {
			update = nested
		} else {
			update = object
		}
	}
	state := strings.ToUpper(strings.TrimSpace(objectString(update, "state")))
	switch state {
	case "ERROR", "CANCELED", "CANCELLED", "FAILED":
	default:
		return nil
	}
	details := make([]string, 0, 8)
	appendDetail := func(raw json.RawMessage) {
		if text := agyStepDetailText(raw); text != "" {
			details = append(details, text)
		}
	}
	for _, key := range []string{
		"error_message", "errorMessage", "message", "error", "reason",
		"detail", "details", "description",
	} {
		if raw, ok := update[key]; ok {
			appendDetail(raw)
		}
	}
	if toolInfo := objectMap(update, "tool_info"); toolInfo != nil {
		for _, key := range []string{"output", "error", "message"} {
			if raw, ok := toolInfo[key]; ok {
				appendDetail(raw)
			}
		}
	} else if raw, ok := update["tool_info"]; ok {
		appendDetail(raw)
	}
	detail := ""
	permission := false
	for _, candidate := range details {
		if agyIsPermissionDenied(candidate) {
			detail = candidate
			permission = true
			break
		}
	}
	if detail == "" && len(details) > 0 {
		detail = details[0]
	}
	if detail == "" {
		if permission {
			detail = "Antigravity 权限检查未通过，已拒绝执行"
		} else {
			detail = "Antigravity 步骤执行失败：" + state
		}
	}
	return &agyStepProblem{message: detail, permissionDenied: permission}
}

func agyStepDetailText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	if text := agyValueText(raw); text != "" {
		return text
	}
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	parts := make([]string, 0, 2)
	var walk func(any)
	walk = func(item any) {
		switch typed := item.(type) {
		case string:
			if trimmed := strings.TrimSpace(typed); trimmed != "" {
				parts = append(parts, trimmed)
			}
		case []any:
			for _, child := range typed {
				walk(child)
			}
		case map[string]any:
			for _, key := range []string{
				"message", "error", "reason", "detail", "details",
				"description", "text", "error_message",
			} {
				if child, ok := typed[key]; ok {
					walk(child)
				}
			}
		}
	}
	walk(value)
	return strings.Join(parts, " ")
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
