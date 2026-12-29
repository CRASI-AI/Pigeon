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

// DSHRunner executes the DeepSeek Harness CLI in a dedicated process group.
type DSHRunner struct {
	Bin string
}

// dshCredentialPatchYAML enables the local credential store plugin for the
// lifetime of one headless invocation. The installed headless profile ships
// with credentials disabled; reading the existing local credentials file is
// still the standard non-destructive login path, so the patch only flips the
// plugin flag and never writes any global configuration.
const dshCredentialPatchYAML = "- id: credentials\n  disabled: false\n"

func NewDSHRunner(bin string) *DSHRunner {
	return &DSHRunner{Bin: strings.TrimSpace(bin)}
}

func (r *DSHRunner) ProviderKind() string { return "dsh" }

func (r *DSHRunner) Capabilities() Capabilities {
	return Capabilities{SupportsResume: true, SupportsStreamJSON: true, SupportsAddDir: true}
}

func (r *DSHRunner) binary() string {
	if strings.TrimSpace(r.Bin) != "" {
		return strings.TrimSpace(r.Bin)
	}
	return "dsh"
}

// Arguments builds the verified headless invocation. The prompt is deliberately
// never placed in argv: it travels over stdin after the trailing "-", so a
// prompt that starts with "-" cannot be parsed as a flag.
func (r *DSHRunner) Arguments(spec DispatchSpec) ([]string, error) {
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
	args := []string{"--profile", "headless", "--json"}
	switch permission {
	case PermissionReadOnly:
		args = append(args, "--permission-mode", "read-only", "--approval-policy", "never")
	case PermissionWorkspace:
		args = append(args, "--permission-mode", "workspace-write", "--approval-policy", "never")
	case PermissionElevatedOnce:
		args = append(args, "--permission-mode", "danger-full-access", "--approval-policy", "never")
	}
	if spec.NativeSessionID != "" {
		args = append(args, "--session-id", spec.NativeSessionID)
	}
	if permission == PermissionWorkspace {
		// The installed headless CLI documents --add-dir as an additional root
		// under workspace-write only. Read-only and unrestricted modes do not
		// receive it.
		for _, extra := range spec.ExtraPaths {
			if strings.TrimSpace(extra) != "" {
				args = append(args, "--add-dir", extra)
			}
		}
	}
	if (permission == PermissionWorkspace || permission == PermissionElevatedOnce) &&
		strings.TrimSpace(spec.AttachmentDir) != "" {
		args = append(args, "--add-dir", strings.TrimSpace(spec.AttachmentDir))
	}
	args = append(args, "-")
	return args, nil
}

// argumentsWithCredentialPatch attaches the temporary credential overlay as
// a launcher flag before the headless app arguments. dsh parses launcher
// flags such as --patch only before the first app argument (--json); placing
// it after --json makes the headless app reject it as an unknown option.
// Arguments itself stays pure and unchanged so the verified headless argv
// layout remains directly testable.
func (r *DSHRunner) argumentsWithCredentialPatch(args []string, patchPath string) []string {
	if strings.TrimSpace(patchPath) == "" {
		return args
	}
	insertAt := len(args)
	for i, arg := range args {
		if arg == "--json" {
			insertAt = i
			break
		}
	}
	out := make([]string, 0, len(args)+2)
	out = append(out, args[:insertAt]...)
	out = append(out, "--patch", patchPath)
	out = append(out, args[insertAt:]...)
	return out
}

// createDSHCredentialPatch writes the minimal overlay to a private file owned
// by this process. The mode is explicitly 0600 (CreateTemp already uses 0600
// as a birthday protection, but the requirement is part of the safety
// contract). Any failure removes the partially written file before return.
func createDSHCredentialPatch() (string, error) {
	tmp, err := os.CreateTemp("", "pigeon-dsh-cred-*.yml")
	if err != nil {
		return "", err
	}
	path := tmp.Name()
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(path)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if _, err := tmp.WriteString(dshCredentialPatchYAML); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	keep = true
	return path, nil
}

func (r *DSHRunner) Run(ctx context.Context, spec DispatchSpec, sink EventSink) (RunOutcome, error) {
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
	patchPath, err := createDSHCredentialPatch()
	if err != nil {
		sink.OnFailed("SPAWN_FAILED", "无法准备 DSF 临时凭证补丁")
		return outcome, err
	}
	defer func() { _ = os.Remove(patchPath) }()
	args = r.argumentsWithCredentialPatch(args, patchPath)
	cmd := exec.Command(r.binary(), args...)
	cmd.Dir = spec.PrimaryPath
	cmd.Env = childEnvironment(false, "")
	cmd.Stdin = strings.NewReader(dispatchPromptWithImages(
		spec.Prompt, spec.AttachmentPaths,
		"用户附带了以下本地图片文件，请使用文件读取工具直接查看并结合回答：",
	))
	proc, err := startManagedCommand(ctx, cmd)
	if err != nil {
		sink.OnFailed("SPAWN_FAILED", "无法启动执行子进程")
		return outcome, err
	}
	sessionID := ""
	finalAnswer := ""
	lastText := ""
	textParts := make([]string, 0, 2)
	failureMessage := ""
	observedFailure := ""
	transientErr := ""
	terminalFailure := false
	finalCompleted := false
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
		if id := dshSessionID(object); id != "" && id != sessionID {
			sessionID = id
			sink.OnSessionRef(id)
		}
		eventType := strings.ToLower(objectString(object, "type"))
		switch eventType {
		case "text":
			if text := dshText(object); text != "" {
				lastText = text
				textParts = append(textParts, text)
				sink.OnProgress(text)
			}
		case "final":
			if text := dshText(object); text != "" {
				finalAnswer = text
				lastText = text
			}
			reason := objectMap(object, "reason")
			if reason == nil || dshCompletedReason(reason) {
				finalCompleted = true
			} else {
				terminalFailure = true
				failureMessage = dshReasonFailure(reason)
			}
		case "status":
			if strings.EqualFold(objectString(object, "phase"), "turn_end") {
				if reason := objectMap(object, "reason"); reason != nil && !dshCompletedReason(reason) {
					if message := dshReasonFailure(reason); message != "" {
						observedFailure = message
					}
				}
			}
		default:
			if isFailureEvent(eventType) {
				message := dshFailureMessage(object)
				if message == "" {
					message = "DSF 执行失败"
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
	summary := strings.TrimSpace(finalAnswer)
	if summary == "" {
		summary = strings.TrimSpace(lastText)
	}
	if summary == "" && len(textParts) > 0 {
		summary = strings.TrimSpace(strings.Join(textParts, "\n"))
	}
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
	if terminalFailure {
		if failureMessage == "" {
			failureMessage = "DSF 执行失败"
		}
		sink.OnFailed("RUN_FAILED", failureMessage)
		return outcome, errors.New(failureMessage)
	}
	if finalCompleted {
		if waitErr != nil {
			message := childFailure(waitErr, proc.stderrSummary())
			sink.OnFailed("PROCESS_FAILED", message)
			return outcome, waitErr
		}
		sink.OnDone(summary)
		return outcome, nil
	}
	if observedFailure != "" {
		sink.OnFailed("RUN_FAILED", observedFailure)
		return outcome, errors.New(observedFailure)
	}
	if waitErr != nil {
		message := childFailure(waitErr, proc.stderrSummary())
		sink.OnFailed("PROCESS_FAILED", message)
		return outcome, waitErr
	}
	if transientErr != "" && finalAnswer == "" && lastText == "" && len(textParts) == 0 {
		sink.OnFailed("RUN_FAILED", transientErr)
		return outcome, errors.New(transientErr)
	}
	sink.OnDone(summary)
	return outcome, nil
}

func dshSessionID(object map[string]json.RawMessage) string {
	return objectString(object, "sessionId")
}

func dshText(object map[string]json.RawMessage) string {
	return firstText(object, "text")
}

func dshCompletedReason(reason map[string]json.RawMessage) bool {
	switch strings.ToLower(objectString(reason, "kind")) {
	case "", "completed", "success", "succeeded", "done":
		return true
	default:
		return false
	}
}

func dshFailureMessage(object map[string]json.RawMessage) string {
	for _, key := range []string{"message", "error", "detail"} {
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

func dshReasonFailure(reason map[string]json.RawMessage) string {
	if nested := objectMap(reason, "error"); nested != nil {
		if message := objectString(nested, "message"); message != "" {
			return message
		}
		if code := objectString(nested, "code"); code != "" {
			return "DSF 执行失败：" + code
		}
	}
	if message := dshFailureMessage(reason); message != "" {
		return message
	}
	if kind := objectString(reason, "kind"); kind != "" {
		return "DSF 执行失败：" + kind
	}
	return "DSF 执行失败"
}
