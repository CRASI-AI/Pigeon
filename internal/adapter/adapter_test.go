package adapter

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"pigeon/internal/protocol"
)

func writeExecutable(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestScanCodexDefaultEffortsOrderAndFallback(t *testing.T) {
	dir := t.TempDir()
	cachePath := filepath.Join(dir, "models_cache.json")
	cache := `{
  "models": [
    {"slug":"m1","display_name":"M1","visibility":"list",
     "supported_reasoning_levels":[{"effort":"high"},{"effort":"minimal"},{"effort":"xhigh"}]},
    {"slug":"m2","display_name":"M2","visibility":"list",
     "supported_reasoning_levels":[{"effort":"max"},{"effort":"low"},{"effort":"high"}]},
    {"slug":"hidden","display_name":"Hidden","visibility":"hide",
     "supported_reasoning_levels":[{"effort":"medium"}]}
  ]
}`
	if err := os.WriteFile(cachePath, []byte(cache), 0o600); err != nil {
		t.Fatal(err)
	}
	got := scanCodex(cachePath)
	want := []string{"minimal", "low", "high", "xhigh", "max"}
	if strings.Join(got.DefaultEfforts, ",") != strings.Join(want, ",") {
		t.Fatalf("scanCodex DefaultEfforts = %v, want %v", got.DefaultEfforts, want)
	}

	emptyEffortsPath := filepath.Join(dir, "empty_efforts.json")
	if err := os.WriteFile(emptyEffortsPath, []byte(`{"models":[{"slug":"plain","supported_reasoning_levels":[]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	fallback := []string{"low", "medium", "high", "xhigh"}
	for name, path := range map[string]string{
		"missing":     filepath.Join(dir, "missing.json"),
		"malformed":   filepath.Join(dir, "malformed.json"),
		"no-levels":   emptyEffortsPath,
		"empty-cache": filepath.Join(dir, "empty_cache.json"),
	} {
		if name == "malformed" {
			if err := os.WriteFile(path, []byte(`{"models":[`), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if name == "empty-cache" {
			if err := os.WriteFile(path, []byte(`{"models":[]}`), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		entry := scanCodex(path)
		if strings.Join(entry.DefaultEfforts, ",") != strings.Join(fallback, ",") {
			t.Fatalf("%s DefaultEfforts = %v, want fallback %v", name, entry.DefaultEfforts, fallback)
		}
		if !entry.SupportsEffort {
			t.Fatalf("%s should keep SupportsEffort=true", name)
		}
	}
}

func writeAgyConversationFixture(t *testing.T, root, id string) {
	t.Helper()
	dir := filepath.Join(root, "conversations")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, id+".db"), []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
}

type recordingSink struct {
	mu       sync.Mutex
	refs     []string
	progress []string
	done     []string
	failures []string
}

func (s *recordingSink) OnSessionRef(nativeID string) {
	s.mu.Lock()
	s.refs = append(s.refs, nativeID)
	s.mu.Unlock()
}

func (s *recordingSink) OnProgress(summary string) {
	s.mu.Lock()
	s.progress = append(s.progress, summary)
	s.mu.Unlock()
}

func (s *recordingSink) OnArtifact(name, mediaType string, data []byte) {}

func (s *recordingSink) OnDone(summary string) {
	s.mu.Lock()
	s.done = append(s.done, summary)
	s.mu.Unlock()
}

func (s *recordingSink) OnFailed(code, message string) {
	s.mu.Lock()
	s.failures = append(s.failures, code+":"+message)
	s.mu.Unlock()
}

func (s *recordingSink) counts() (refs, progress, done, failures int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.refs), len(s.progress), len(s.done), len(s.failures)
}

func TestCodexArgumentsRespectVerifiedExecResumeSurface(t *testing.T) {
	runner := NewCodexRunner("codex")
	baseDir := t.TempDir()
	primary := filepath.Join(baseDir, "work")
	extra := filepath.Join(baseDir, "extra")
	spec := DispatchSpec{
		PrimaryPath: primary, ExtraPaths: []string{extra},
		Permission: PermissionReadOnly, Prompt: "inspect the repository",
	}
	args, err := runner.Arguments(spec)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	for _, needle := range []string{"exec --json", "-C " + primary, "--add-dir " + extra, "-s read-only", "inspect the repository"} {
		if !strings.Contains(joined, needle) {
			t.Fatalf("new codex args missing %q: %v", needle, args)
		}
	}
	if strings.Contains(joined, "--dangerously-bypass-approvals-and-sandbox") {
		t.Fatalf("readonly codex args unexpectedly bypass sandbox: %v", args)
	}

	workspaceSpec := spec
	workspaceSpec.Permission = PermissionWorkspace
	args, _ = runner.Arguments(workspaceSpec)
	if !strings.Contains(strings.Join(args, " "), "-s workspace-write") {
		t.Fatalf("workspace codex args = %v", args)
	}

	elevated := spec
	elevated.Permission = PermissionElevatedOnce
	args, _ = runner.Arguments(elevated)
	joined = strings.Join(args, " ")
	if !strings.Contains(joined, "--dangerously-bypass-approvals-and-sandbox") || strings.Contains(joined, "-s read-only") {
		t.Fatalf("elevated codex args = %v", args)
	}

	resume := elevated
	resume.NativeSessionID = "thread-123"
	args, _ = runner.Arguments(resume)
	joined = strings.Join(args, " ")
	if !strings.Contains(joined, "exec resume --json --dangerously-bypass-approvals-and-sandbox thread-123") {
		t.Fatalf("resume codex args = %v", args)
	}
	for _, unsupported := range []string{"-C", "-s", "--add-dir", primary, extra} {
		if strings.Contains(" "+joined+" ", " "+unsupported+" ") {
			t.Fatalf("resume passed unsupported flag %q: %v", unsupported, args)
		}
		if unsupported == primary || unsupported == extra {
			if strings.Contains(joined, unsupported) {
				t.Fatalf("resume leaked primary/add-dir path %q: %v", unsupported, args)
			}
		}
	}
	if args[len(args)-1] != "inspect the repository" {
		t.Fatalf("resume prompt is not last: %v", args)
	}
}

func TestRunnerArgumentsMapModelEffortAndImageFlags(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "work")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	attDir := filepath.Join(base, "attachments")
	imageOne := filepath.Join(attDir, "attachment-1.png")
	imageTwo := filepath.Join(attDir, "attachment-2.jpg")

	codex := NewCodexRunner("codex")
	newSpec := DispatchSpec{
		PrimaryPath: workspace, Permission: PermissionReadOnly, Prompt: "inspect",
		Model: "model-codex", ReasoningEffort: "xhigh",
		AttachmentPaths: []string{imageOne, imageTwo}, AttachmentDir: attDir,
	}
	newArgs, err := codex.Arguments(newSpec)
	if err != nil {
		t.Fatal(err)
	}
	newJoined := strings.Join(newArgs, " ")
	for _, needle := range []string{
		"-m model-codex", "--effort xhigh", "-i " + imageOne, "-i " + imageTwo,
	} {
		if !strings.Contains(newJoined, needle) {
			t.Fatalf("new codex args missing %q: %v", needle, newArgs)
		}
	}
	if newArgs[len(newArgs)-1] != "inspect" {
		t.Fatalf("new codex prompt should stay last: %v", newArgs)
	}
	resumeSpec := newSpec
	resumeSpec.NativeSessionID = "thread-123"
	resumeArgs, err := codex.Arguments(resumeSpec)
	if err != nil {
		t.Fatal(err)
	}
	resumeJoined := strings.Join(resumeArgs, " ")
	for _, needle := range []string{
		"exec resume --json", "-m model-codex", "--effort xhigh", imageOne, imageTwo,
		"请使用文件读取工具直接查看并结合回答",
	} {
		if !strings.Contains(resumeJoined, needle) {
			t.Fatalf("resume codex args missing %q: %v", needle, resumeArgs)
		}
	}
	for _, arg := range resumeArgs {
		if arg == "-i" || arg == "--image" {
			t.Fatalf("resume codex args should describe image paths in prompt, not -i: %v", resumeArgs)
		}
	}
	if resumeArgs[len(resumeArgs)-1] == "inspect" || !strings.Contains(resumeArgs[len(resumeArgs)-1], imageTwo) {
		t.Fatalf("resume codex prompt should contain image paths: %v", resumeArgs)
	}

	agy := NewAgyRunner("agy")
	agy.CLIStoreDir = t.TempDir()
	agyArgs, err := agy.Arguments(newSpec)
	if err != nil {
		t.Fatal(err)
	}
	agyJoined := strings.Join(agyArgs, " ")
	for _, needle := range []string{
		"--model model-codex", "--effort xhigh", "--add-dir " + attDir,
	} {
		if !strings.Contains(agyJoined, needle) {
			t.Fatalf("agy args missing %q: %v", needle, agyArgs)
		}
	}
	printArg := agyArgs[len(agyArgs)-1]
	if !strings.Contains(printArg, "用户附带了以下本地图片文件，请使用文件读取工具直接查看并结合回答：") ||
		!strings.Contains(printArg, imageOne) || !strings.Contains(printArg, imageTwo) {
		t.Fatalf("agy prompt missing image instructions: %q", printArg)
	}

	mcode := NewMCodeRunner("mcode")
	mcodeArgs, err := mcode.Arguments(newSpec)
	if err != nil {
		t.Fatal(err)
	}
	mcodeJoined := strings.Join(mcodeArgs, " ")
	for _, needle := range []string{
		"--model model-codex", "--effort xhigh", "--file " + imageOne, "--file " + imageTwo,
	} {
		if !strings.Contains(mcodeJoined, needle) {
			t.Fatalf("mcode args missing %q: %v", needle, mcodeArgs)
		}
	}

	dshScript := writeExecutable(t, base, "fake-dsh-attachments", `#!/bin/sh
printf '%s\n' "$@" > args.txt
cat > stdin.txt
printf '%s\n' '{"type":"final","sessionId":"session-images","reason":{"kind":"completed"},"text":"ok"}'
`)
	dsh := NewDSHRunner(dshScript)
	dshSpec := newSpec
	dshSpec.Model = "ignored-model"
	dshSpec.ReasoningEffort = "ignored-effort"
	dshSpec.Permission = PermissionWorkspace
	dshArgs, err := dsh.Arguments(dshSpec)
	if err != nil {
		t.Fatal(err)
	}
	dshJoined := strings.Join(dshArgs, " ")
	if strings.Contains(dshJoined, "ignored-model") || strings.Contains(dshJoined, "ignored-effort") {
		t.Fatalf("dsh must ignore unsupported model/effort: %v", dshArgs)
	}
	if !strings.Contains(dshJoined, "--add-dir "+attDir) {
		t.Fatalf("dsh workspace args missing attachment dir: %v", dshArgs)
	}
	dshSpec.Permission = PermissionElevatedOnce
	elevatedArgs, err := dsh.Arguments(dshSpec)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(elevatedArgs, " "), "--add-dir "+attDir) {
		t.Fatalf("dsh elevated args missing attachment dir: %v", elevatedArgs)
	}
	dshSpec.Permission = PermissionReadOnly
	readonlyArgs, err := dsh.Arguments(dshSpec)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(readonlyArgs, " "), "--add-dir "+attDir) {
		t.Fatalf("dsh readonly args unexpectedly passed attachment dir: %v", readonlyArgs)
	}
	dshSpec.Permission = PermissionWorkspace
	sink := &recordingSink{}
	if _, err := dsh.Run(context.Background(), dshSpec, sink); err != nil {
		t.Fatalf("dsh attachment run: %v", err)
	}
	stdin := readTestFile(t, filepath.Join(workspace, "stdin.txt"))
	if !strings.Contains(stdin, "用户附带了以下本地图片文件") ||
		!strings.Contains(stdin, imageOne) || !strings.Contains(stdin, imageTwo) {
		t.Fatalf("dsh stdin missing image instructions: %q", stdin)
	}
}

func TestAgyArgumentsMapPermissionTierAndOptionalFlags(t *testing.T) {
	runner := NewAgyRunner("agy")
	runner.CLIStoreDir = t.TempDir()
	writeAgyConversationFixture(t, runner.CLIStoreDir, "conv-42")
	baseDir := t.TempDir()
	primary := filepath.Join(baseDir, "work")
	extra := filepath.Join(baseDir, "extra")
	base := DispatchSpec{
		PrimaryPath: primary, ExtraPaths: []string{extra},
		ProviderHints: map[string]string{"agy": "project-alpha"},
		Prompt:        "inspect", NativeSessionID: "conv-42",
	}
	cases := []struct {
		permission PermissionTier
		want       []string
		absent     []string
		readOnly   bool
	}{
		{PermissionReadOnly, []string{"--mode auto", "--sandbox", "--conversation conv-42", "--add-dir " + extra}, []string{"--project", "--mode plan"}, true},
		{PermissionWorkspace, []string{"--mode auto", "--sandbox"}, []string{"--project", "--mode accept-edits"}, false},
		{PermissionElevatedOnce, []string{"--mode auto"}, []string{"--sandbox", "--dangerously-skip-permissions", "--project"}, false},
	}
	for _, tc := range cases {
		spec := base
		spec.Permission = tc.permission
		args, err := runner.Arguments(spec)
		if err != nil {
			t.Fatal(err)
		}
		joined := strings.Join(args, " ")
		if !strings.HasPrefix(joined, "--output-format stream-json --no-server") {
			t.Fatalf("agy base args = %v", args)
		}
		outputFormat := indexOfArg(args, "--output-format")
		streamJSON := indexOfArg(args, "stream-json")
		printIndex := findPrintArgIndex(args)
		if outputFormat < 0 || streamJSON != outputFormat+1 || printIndex < 0 || outputFormat >= printIndex {
			t.Fatalf("%s: --output-format stream-json must precede --print=<prompt>: %v", tc.permission, args)
		}
		for _, needle := range tc.want {
			if !strings.Contains(joined, needle) {
				t.Fatalf("%s: agy args missing %q: %v", tc.permission, needle, args)
			}
		}
		for _, needle := range tc.absent {
			if strings.Contains(joined, needle) {
				t.Fatalf("%s: agy args unexpectedly include %q: %v", tc.permission, needle, args)
			}
		}
		printArg := args[len(args)-1]
		if !strings.HasPrefix(printArg, "--print=") || !strings.HasSuffix(printArg, "inspect") {
			t.Fatalf("%s: --print=<prompt> is not last: %v", tc.permission, args)
		}
		if tc.readOnly {
			if !strings.HasPrefix(printArg, "--print="+agyReadOnlyConstraintPrefix) {
				t.Fatalf("%s: read-only prompt prefix missing: %q", tc.permission, printArg)
			}
			for _, needle := range []string{"禁止修改", "创建", "删除", "只读"} {
				if !strings.Contains(printArg, needle) {
					t.Fatalf("%s: read-only prompt prefix missing %q: %q", tc.permission, needle, printArg)
				}
			}
		} else if printArg != "--print=inspect" {
			t.Fatalf("%s: unexpected prompt wrapper: %q", tc.permission, printArg)
		}
		for _, arg := range args {
			if arg == "--print" {
				t.Fatalf("%s: agy args contain bare --print: %v", tc.permission, args)
			}
		}
	}
}

func TestAgyArgumentsResolveModelVariantsWithoutConflictingEffort(t *testing.T) {
	provider := newAgyModelsCatalogProvider(t)
	cases := []struct {
		name       string
		model      string
		effort     string
		wantModel  string
		wantEffort string
	}{
		{"base plus effort", "gemini-4-neon", "xhigh", "gemini-4-neon-xhigh", ""},
		{"base default", "gemini-4-neon", "", "gemini-4-neon-high", ""},
		{"old variant plus effort", "gemini-4-neon-high", "xhigh", "gemini-4-neon-xhigh", ""},
		{"independent model", "gemini-pro-orchestrator-neon", "high", "gemini-pro-orchestrator-neon", ""},
		{"empty model", "", "high", "", "high"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runner := NewAgyRunner("agy")
			runner.CLIStoreDir = t.TempDir()
			runner.ResolveModel = provider.ResolveAgyModelVariant
			args, err := runner.Arguments(DispatchSpec{
				PrimaryPath: t.TempDir(), Permission: PermissionWorkspace,
				Prompt: "inspect", Model: tc.model, ReasoningEffort: tc.effort,
			})
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantModel == "" {
				if indexOfArg(args, "--model") >= 0 {
					t.Fatalf("empty model should not pass --model: %v", args)
				}
			} else if index := indexOfArg(args, "--model"); index < 0 ||
				index+1 >= len(args) || args[index+1] != tc.wantModel {
				t.Fatalf("resolved agy model %q missing: %v", tc.wantModel, args)
			}
			if tc.wantEffort == "" {
				if indexOfArg(args, "--effort") >= 0 {
					t.Fatalf("resolved agy variant must not pass --effort: %v", args)
				}
			} else if index := indexOfArg(args, "--effort"); index < 0 ||
				index+1 >= len(args) || args[index+1] != tc.wantEffort {
				t.Fatalf("resolved agy effort %q missing: %v", tc.wantEffort, args)
			}
		})
	}

	fallback := NewAgyRunner("agy")
	fallback.CLIStoreDir = t.TempDir()
	args, err := fallback.Arguments(DispatchSpec{
		PrimaryPath: t.TempDir(), Permission: PermissionWorkspace,
		Prompt: "inspect", Model: "gemini-4-neon-high", ReasoningEffort: "xhigh",
	})
	if err != nil {
		t.Fatal(err)
	}
	if index := indexOfArg(args, "--model"); index < 0 || index+1 >= len(args) ||
		args[index+1] != "gemini-4-neon-xhigh" {
		t.Fatalf("fallback suffix normalization missing: %v", args)
	}
	if indexOfArg(args, "--effort") >= 0 {
		t.Fatalf("fallback normalized model must not pass --effort: %v", args)
	}
}

func TestAgyArgumentsKeepConversationExclusiveOfProjectAndAttachFlagLikePrompts(t *testing.T) {
	runner := NewAgyRunner("agy")
	runner.CLIStoreDir = t.TempDir()
	writeAgyConversationFixture(t, runner.CLIStoreDir, "conv-42")
	base := DispatchSpec{
		PrimaryPath:     t.TempDir(),
		Permission:      PermissionReadOnly,
		ProviderHints:   map[string]string{"agy": "project-alpha"},
		NativeSessionID: "conv-42",
		Prompt:          "-inspect the repository",
	}

	resume, err := runner.Arguments(base)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(resume, " ")
	if !strings.Contains(joined, "--conversation conv-42") {
		t.Fatalf("resume agy args missing conversation: %v", resume)
	}
	if strings.Contains(joined, "--project") {
		t.Fatalf("resume agy args unexpectedly include --project: %v", resume)
	}
	resumePrint := findPrintArgIndex(resume)
	if indexOfArg(resume, "--conversation") < 0 ||
		resumePrint < 0 || indexOfArg(resume, "--conversation") >= resumePrint {
		t.Fatalf("resume conversation must precede --print=<prompt>: %v", resume)
	}
	if got := resume[len(resume)-1]; !strings.HasPrefix(got, "--print="+agyReadOnlyConstraintPrefix) ||
		!strings.HasSuffix(got, "-inspect the repository") {
		t.Fatalf("flag-like prompt must stay attached to --print with read-only prefix: %v", resume)
	}
	for _, arg := range resume {
		if arg == "--print" {
			t.Fatalf("resume agy args contain bare --print: %v", resume)
		}
	}

	fresh := base
	fresh.NativeSessionID = ""
	args, err := runner.Arguments(fresh)
	if err != nil {
		t.Fatal(err)
	}
	joined = strings.Join(args, " ")
	if !strings.Contains(joined, "--project project-alpha") {
		t.Fatalf("new agy session must pass the project hint: %v", args)
	}
	if strings.Contains(joined, "--conversation") {
		t.Fatalf("new agy session unexpectedly passes --conversation: %v", args)
	}
	if got := args[len(args)-1]; !strings.HasPrefix(got, "--print="+agyReadOnlyConstraintPrefix) ||
		!strings.HasSuffix(got, "-inspect the repository") {
		t.Fatalf("new agy session must end with attached --print=<prompt>: %v", args)
	}
}

func indexOfArg(args []string, target string) int {
	for index, arg := range args {
		if arg == target {
			return index
		}
	}
	return -1
}

func findPrintArgIndex(args []string) int {
	for index, arg := range args {
		if strings.HasPrefix(arg, "--print=") {
			return index
		}
	}
	return -1
}

func TestChildEnvironmentPinsNoProxyAndScopesAgyProxy(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://parent.invalid:1")
	t.Setenv("HTTPS_PROXY", "http://parent.invalid:2")
	t.Setenv("NO_PROXY", "parent.invalid")
	beforeHTTP := os.Getenv("HTTP_PROXY")
	beforeNoProxy := os.Getenv("NO_PROXY")

	codexEnv := environmentMap(childEnvironment(false, "http://child.invalid:9"))
	if codexEnv["NO_PROXY"] != noProxyValue || codexEnv["no_proxy"] != noProxyValue {
		t.Fatalf("codex NO_PROXY = %q/%q", codexEnv["NO_PROXY"], codexEnv["no_proxy"])
	}
	if codexEnv["HTTP_PROXY"] != beforeHTTP {
		t.Fatalf("codex env unexpectedly replaced HTTP_PROXY: %q", codexEnv["HTTP_PROXY"])
	}
	agyEnv := environmentMap(childEnvironment(true, "http://child.invalid:9"))
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
		if agyEnv[key] != "http://child.invalid:9" {
			t.Fatalf("agy %s = %q", key, agyEnv[key])
		}
	}
	if agyEnv["NO_PROXY"] != noProxyValue || agyEnv["no_proxy"] != noProxyValue {
		t.Fatalf("agy NO_PROXY = %q/%q", agyEnv["NO_PROXY"], agyEnv["no_proxy"])
	}
	if os.Getenv("HTTP_PROXY") != beforeHTTP || os.Getenv("NO_PROXY") != beforeNoProxy {
		t.Fatal("child environment construction mutated the parent process environment")
	}
}

func TestCodexFakeCLIStreamsSessionProgressAndFinalAnswer(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	script := writeExecutable(t, base, "fake-codex", `#!/bin/sh
printf '%s\n' '{"type":"thread.started","thread_id":"thr_fake_123"}'
printf '%s\n' '{"type":"item.updated","item":{"type":"agent_message","text":"working on it"}}'
printf '%s\n' '{"type":"item.completed","item":{"type":"agent_message","text":"final answer"}}'
`)
	runner := NewCodexRunner(script)
	sink := &recordingSink{}
	outcome, err := runner.Run(context.Background(), DispatchSpec{
		PrimaryPath: workspace, Permission: PermissionReadOnly, Prompt: "do the task",
	}, sink)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.SessionID != "thr_fake_123" || outcome.Summary != "final answer" {
		t.Fatalf("outcome = %+v", outcome)
	}
	refs, progress, done, failures := sink.counts()
	if refs != 1 || progress < 2 || done != 1 || failures != 0 {
		t.Fatalf("sink counts refs=%d progress=%d done=%d failures=%d", refs, progress, done, failures)
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if sink.done[0] != "final answer" {
		t.Fatalf("done = %v", sink.done)
	}
}

func TestCodexRecoveredReconnectReportsDone(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	script := writeExecutable(t, base, "fake-codex-reconnect", `#!/bin/sh
printf '%s\n' '{"type":"thread.started","thread_id":"thr_reconnect_123"}'
printf '%s\n' '{"type":"error","message":"Reconnecting... 1/5"}'
printf '%s\n' '{"type":"item.completed","item":{"type":"agent_message","text":"recovered answer"}}'
printf '%s\n' '{"type":"turn.completed"}'
`)
	runner := NewCodexRunner(script)
	sink := &recordingSink{}
	outcome, err := runner.Run(context.Background(), DispatchSpec{
		PrimaryPath: workspace, Permission: PermissionReadOnly, Prompt: "do the task",
	}, sink)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.SessionID != "thr_reconnect_123" || outcome.Summary != "recovered answer" {
		t.Fatalf("outcome = %+v", outcome)
	}
	_, _, done, failures := sink.counts()
	if done != 1 || failures != 0 {
		t.Fatalf("sink counts done=%d failures=%d", done, failures)
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if len(sink.done) != 1 || sink.done[0] != "recovered answer" {
		t.Fatalf("done = %v", sink.done)
	}
	if len(sink.failures) != 0 {
		t.Fatalf("failures = %v", sink.failures)
	}
}

func TestAgyFakeCLIStreamsConversationAndReceivesScopedProxy(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	script := writeExecutable(t, base, "fake-agy", `#!/bin/sh
seen_print=0
for arg in "$@"; do
  if [ "$arg" = "--print" ]; then
    echo "bare --print is not accepted" >&2
    exit 64
  fi
  case "$arg" in
    --print=*) seen_print=1 ;;
  esac
done
if [ "$seen_print" -ne 1 ]; then
  echo "missing attached --print=<prompt>" >&2
  exit 65
fi
printf '%s\n' "$HTTP_PROXY" > proxy.txt
printf '%s\n' "$NO_PROXY" > noproxy.txt
printf '%s\n' "$@" > args.txt
printf '%s\n' '{"type":"conversation.started","conversation_id":"conv_fake_9"}'
printf '%s\n' '{"type":"assistant","text":"scanning"}'
printf '%s\n' '{"type":"result","conversation_id":"conv_fake_9","result":"all done"}'
`)
	runner := NewAgyRunner(script)
	sink := &recordingSink{}
	outcome, err := runner.Run(context.Background(), DispatchSpec{
		PrimaryPath: workspace, Permission: PermissionReadOnly, Prompt: "inspect",
		ProxyURL: "http://127.0.0.1:7777",
	}, sink)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.SessionID != "conv_fake_9" || outcome.Summary != "all done" {
		t.Fatalf("outcome = %+v", outcome)
	}
	refs, progress, done, failures := sink.counts()
	if refs != 1 || progress < 1 || done != 1 || failures != 0 {
		t.Fatalf("sink counts refs=%d progress=%d done=%d failures=%d", refs, progress, done, failures)
	}
	if got := strings.TrimSpace(readTestFile(t, filepath.Join(workspace, "proxy.txt"))); got != "http://127.0.0.1:7777" {
		t.Fatalf("agy child HTTP_PROXY = %q", got)
	}
	if got := strings.TrimSpace(readTestFile(t, filepath.Join(workspace, "noproxy.txt"))); got != noProxyValue {
		t.Fatalf("agy child NO_PROXY = %q", got)
	}
	args := strings.Split(strings.TrimRight(readTestFile(t, filepath.Join(workspace, "args.txt")), "\n"), "\n")
	if len(args) < 7 {
		t.Fatalf("agy child args too short: %q", args)
	}
	wantHead := []string{
		"--output-format", "stream-json", "--no-server",
		"--mode", "auto", "--sandbox",
	}
	if strings.Join(args[:6], "\x00") != strings.Join(wantHead, "\x00") {
		t.Fatalf("agy child args head = %q, want %q", args[:6], wantHead)
	}
	if got := strings.Join(args[6:], "\n"); got != "--print="+agyReadOnlyConstraintPrefix+"inspect" {
		t.Fatalf("agy child prompt arg = %q", got)
	}
}

func TestAgyRealStreamJSONParsesTextResponseAndConversationID(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(base, "agy-cli")
	writeAgyConversationFixture(t, store, "conv-cli-real")
	script := writeExecutable(t, base, "fake-agy-real-stream", `#!/bin/sh
printf '%s\n' "$@" > args.txt
printf '%s\n' '{"event":"init","conversation_id":"conv-cli-real","init":{"cwd":"/tmp"}}'
printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"conv-cli-real","step_index":0,"state":"DONE","step_type":"user_input"}}'
printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"conv-cli-real","step_index":1,"state":"ACTIVE","step_type":"agent_response","text_delta":"只读测试"}}'
printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"conv-cli-real","step_index":1,"state":"ACTIVE","step_type":"agent_response","text_delta":"通过。"}}'
printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"conv-cli-real","step_index":1,"state":"DONE","step_type":"agent_response","text_delta":"\n"}}'
printf '%s\n' '{"event":"result","result":{"conversation_id":"conv-cli-real","status":"SUCCESS","response":"只读测试通过。\n"}}'
`)
	runner := NewAgyRunner(script)
	runner.CLIStoreDir = store
	sink := &recordingSink{}
	outcome, err := runner.Run(context.Background(), DispatchSpec{
		PrimaryPath: workspace, Permission: PermissionReadOnly, Prompt: "只读测试",
		NativeSessionID: "conv-cli-real",
	}, sink)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.SessionID != "conv-cli-real" || outcome.Summary != "只读测试通过。" {
		t.Fatalf("outcome = %+v", outcome)
	}
	refs, progress, done, failures := sink.counts()
	if refs != 1 || progress < 1 || done != 1 || failures != 0 {
		t.Fatalf("sink counts refs=%d progress=%d done=%d failures=%d", refs, progress, done, failures)
	}
	sink.mu.Lock()
	for _, line := range sink.progress {
		if line == agyDesktopFallbackNotice {
			t.Fatalf("CLI session unexpectedly fell back: %v", sink.progress)
		}
	}
	sink.mu.Unlock()
	args := strings.Join(strings.Fields(readTestFile(t, filepath.Join(workspace, "args.txt"))), " ")
	if !strings.Contains(args, "--conversation conv-cli-real") {
		t.Fatalf("CLI conversation was not resumed: %s", args)
	}
}

func TestAgyDesktopSessionFallsBackToFreshCLIAndReportsNewConversation(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(base, "agy-cli")
	if err := os.MkdirAll(store, 0o700); err != nil {
		t.Fatal(err)
	}
	script := writeExecutable(t, base, "fake-agy-fallback", `#!/bin/sh
printf '%s\n' "$@" > args.txt
printf '%s\n' '{"event":"init","conversation_id":"conv-new-cli","init":{"cwd":"/tmp"}}'
printf '%s\n' '{"event":"result","result":{"conversation_id":"conv-new-cli","status":"SUCCESS","response":"新的 CLI 回复"}}'
`)
	runner := NewAgyRunner(script)
	runner.CLIStoreDir = store
	runner.DesktopBrainDir = filepath.Join(base, "no-desktop-brain")
	args, err := runner.Arguments(DispatchSpec{
		PrimaryPath: workspace, Permission: PermissionReadOnly, Prompt: "inspect",
		ProviderHints:   map[string]string{"agy": "project-alpha"},
		NativeSessionID: "desktop-only-id",
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(args, " "), "--conversation") ||
		!strings.Contains(strings.Join(args, " "), "--project project-alpha") {
		t.Fatalf("desktop conversation reached CLI args: %v", args)
	}
	sink := &recordingSink{}
	outcome, err := runner.Run(context.Background(), DispatchSpec{
		PrimaryPath: workspace, Permission: PermissionReadOnly, Prompt: "inspect",
		ProviderHints:   map[string]string{"agy": "project-alpha"},
		NativeSessionID: "desktop-only-id",
	}, sink)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.SessionID != "conv-new-cli" || outcome.Summary != "新的 CLI 回复" {
		t.Fatalf("outcome = %+v", outcome)
	}
	refs, _, done, failures := sink.counts()
	if refs != 1 || done != 1 || failures != 0 {
		t.Fatalf("sink counts refs=%d done=%d failures=%d", refs, done, failures)
	}
	sink.mu.Lock()
	if len(sink.progress) == 0 || sink.progress[0] != agyDesktopFallbackNotice {
		t.Fatalf("desktop fallback progress = %v", sink.progress)
	}
	if sink.refs[0] != "conv-new-cli" {
		t.Fatalf("new conversation ref = %v", sink.refs)
	}
	sink.mu.Unlock()
	recorded := readTestFile(t, filepath.Join(workspace, "args.txt"))
	if strings.Contains(recorded, "desktop-only-id") || strings.Contains(recorded, "--conversation") {
		t.Fatalf("desktop ID was forwarded to agy: %s", recorded)
	}
}

func TestAgyStepUpdateErrorsNeverReportDone(t *testing.T) {
	cases := []struct {
		name       string
		scriptBody string
		wantCode   string
		wantDetail string
	}{
		{
			name: "permission check failed",
			scriptBody: `printf '%s\n' '{"event":"init","conversation_id":"conv-step-error"}'
printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"conv-step-error","step_index":1,"state":"ERROR","step_type":"tool","error":{"message":"permission check failed"}}}'
`,
			wantCode:   "PERMISSION_DENIED",
			wantDetail: "permission check failed",
		},
		{
			name: "user denied permission",
			scriptBody: `printf '%s\n' '{"event":"init","conversation_id":"conv-step-denied"}'
printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"conv-step-denied","step_index":1,"state":"CANCELED","step_type":"tool","message":"user denied permission"}}'
`,
			wantCode:   "PERMISSION_DENIED",
			wantDetail: "user denied permission",
		},
		{
			name: "tool_info output permission check failed",
			scriptBody: `printf '%s\n' '{"event":"init","conversation_id":"conv-tool-info"}'
printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"conv-tool-info","step_index":1,"state":"ERROR","step_type":"tool","tool_info":{"output":"permission check failed: sandbox blocked the command"}}}'
`,
			wantCode:   "PERMISSION_DENIED",
			wantDetail: "permission check failed",
		},
		{
			name: "permission detail survives a later generic step error",
			scriptBody: `printf '%s\n' '{"event":"init","conversation_id":"conv-step-permission-first"}'
printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"conv-step-permission-first","step_index":1,"state":"ERROR","step_type":"tool","error":{"message":"permission check failed"}}}'
printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"conv-step-permission-first","step_index":2,"state":"CANCELED","step_type":"tool","message":"tool aborted"}}'
`,
			wantCode:   "PERMISSION_DENIED",
			wantDetail: "permission check failed",
		},
		{
			name: "tool step error",
			scriptBody: `printf '%s\n' '{"event":"init","conversation_id":"conv-step-tool"}'
printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"conv-step-tool","step_index":1,"state":"ERROR","step_type":"tool","detail":"tool execution failed"}}'
`,
			wantCode:   "RUN_FAILED",
			wantDetail: "tool execution failed",
		},
		{
			name: "empty response",
			scriptBody: `printf '%s\n' '{"event":"init","conversation_id":"conv-empty"}'
printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"conv-empty","step_index":0,"state":"DONE","step_type":"user_input"}}'
`,
			wantCode:   "EMPTY_RESPONSE",
			wantDetail: "Antigravity 未返回有效答复",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			workspace := filepath.Join(base, "workspace")
			if err := os.MkdirAll(workspace, 0o700); err != nil {
				t.Fatal(err)
			}
			script := writeExecutable(t, base, "fake-agy-error", "#!/bin/sh\n"+tc.scriptBody)
			runner := NewAgyRunner(script)
			runner.CLIStoreDir = filepath.Join(base, "agy-cli")
			runner.DesktopBrainDir = filepath.Join(base, "no-desktop-brain")
			sink := &recordingSink{}
			outcome, err := runner.Run(context.Background(), DispatchSpec{
				PrimaryPath: workspace, Permission: PermissionReadOnly, Prompt: "检查",
			}, sink)
			if err == nil {
				t.Fatal("Run returned nil error for failed step/empty response")
			}
			if outcome.Summary != "" {
				t.Fatalf("outcome summary = %q, want empty on failure", outcome.Summary)
			}
			_, _, done, failures := sink.counts()
			if done != 0 {
				t.Fatalf("OnDone was invoked on failure: %v", sink.done)
			}
			if failures != 1 {
				t.Fatalf("failures = %v", sink.failures)
			}
			sink.mu.Lock()
			failure := sink.failures[0]
			sink.mu.Unlock()
			if !strings.HasPrefix(failure, tc.wantCode+":") ||
				!strings.Contains(failure, tc.wantDetail) {
				t.Fatalf("failure = %q, want code %s detail %q", failure, tc.wantCode, tc.wantDetail)
			}
		})
	}
}

func TestAgyRecoverableStepErrorsStillDeliverCompleteReply(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	script := writeExecutable(t, base, "fake-agy-self-heal", `#!/bin/sh
printf '%s\n' '{"event":"init","conversation_id":"conv-self-heal"}'
printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"conv-self-heal","step_index":1,"state":"ERROR","step_type":"tool","error":{"message":"permission check failed"}}}'
printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"conv-self-heal","step_index":2,"state":"CANCELED","step_type":"tool","tool_info":{"output":"user denied permission"}}}'
printf '%s\n' '{"event":"result","result":{"conversation_id":"conv-self-heal","status":"SUCCESS","response":"自愈后的完整回复"}}'
`)
	runner := NewAgyRunner(script)
	runner.CLIStoreDir = filepath.Join(base, "agy-cli")
	runner.DesktopBrainDir = filepath.Join(base, "no-desktop-brain")
	sink := &recordingSink{}
	outcome, err := runner.Run(context.Background(), DispatchSpec{
		PrimaryPath: workspace, Permission: PermissionReadOnly, Prompt: "检查",
	}, sink)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.Summary != "自愈后的完整回复" {
		t.Fatalf("outcome summary = %q", outcome.Summary)
	}
	_, _, done, failures := sink.counts()
	if done != 1 || failures != 0 {
		t.Fatalf("sink counts done=%d failures=%d, want done=1 failures=0", done, failures)
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if len(sink.done) != 1 || sink.done[0] != "自愈后的完整回复" {
		t.Fatalf("OnDone = %v, want complete self-healed reply", sink.done)
	}
}

func TestAgyStreamingDeltasCoalesceProgressAndDeliverFullDone(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	script := writeExecutable(t, base, "fake-agy-deltas", `#!/bin/sh
printf '%s\n' '{"event":"init","conversation_id":"conv-deltas"}'
i=0
while [ "$i" -lt 30 ]; do
  printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"conv-deltas","step_index":1,"state":"ACTIVE","step_type":"agent_response","text_delta":"片段"}}'
  i=$((i+1))
done
printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"conv-deltas","step_index":1,"state":"DONE","step_type":"agent_response","text_delta":"\n"}}'
`)
	runner := NewAgyRunner(script)
	runner.CLIStoreDir = filepath.Join(base, "agy-cli")
	runner.DesktopBrainDir = filepath.Join(base, "no-desktop-brain")
	sink := &recordingSink{}
	want := strings.Repeat("片段", 30)
	outcome, err := runner.Run(context.Background(), DispatchSpec{
		PrimaryPath: workspace, Permission: PermissionReadOnly, Prompt: "流式",
	}, sink)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if strings.TrimSpace(outcome.Summary) != want {
		t.Fatalf("outcome summary length = %d, want %d", len(outcome.Summary), len(want))
	}
	_, progress, done, failures := sink.counts()
	if progress != 1 {
		t.Fatalf("streaming deltas produced %d progress events, want 1 throttled stage", progress)
	}
	if done != 1 || failures != 0 {
		t.Fatalf("sink counts done=%d failures=%d", done, failures)
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if sink.progress[0] == "片段" || strings.Contains(sink.progress[0], "片段") {
		t.Fatalf("progress leaked raw delta chunk: %q", sink.progress[0])
	}
	if sink.done[0] != want {
		t.Fatalf("done = %q, want full streamed answer", sink.done[0])
	}
}

func TestAgyRepeatedDeltasEmitSingleStageNotice(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	script := writeExecutable(t, base, "fake-agy-slow-deltas", `#!/bin/sh
printf '%s\n' '{"event":"init","conversation_id":"conv-slow-deltas"}'
printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"conv-slow-deltas","step_index":1,"state":"ACTIVE","step_type":"agent_response","text_delta":"片段一"}}'
sleep 2
printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"conv-slow-deltas","step_index":1,"state":"ACTIVE","step_type":"agent_response","text_delta":"片段二"}}'
printf '%s\n' '{"event":"result","result":{"conversation_id":"conv-slow-deltas","status":"SUCCESS","response":"片段一片段二"}}'
`)
	runner := NewAgyRunner(script)
	runner.CLIStoreDir = filepath.Join(base, "agy-cli")
	runner.DesktopBrainDir = filepath.Join(base, "no-desktop-brain")
	sink := &recordingSink{}
	outcome, err := runner.Run(context.Background(), DispatchSpec{
		PrimaryPath: workspace, Permission: PermissionReadOnly, Prompt: "流式去重",
	}, sink)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.Summary != "片段一片段二" {
		t.Fatalf("outcome summary = %q", outcome.Summary)
	}
	_, progress, done, failures := sink.counts()
	if progress != 1 {
		t.Fatalf("repeated deltas across throttle windows emitted %d progress events, want 1", progress)
	}
	if done != 1 || failures != 0 {
		t.Fatalf("sink counts done=%d failures=%d", done, failures)
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if sink.progress[0] != "Antigravity 正在生成答复…" {
		t.Fatalf("stage progress = %q", sink.progress[0])
	}
}

func TestAgyDesktopFallbackPrependsRecentTranscriptContextAndDegradesCleanly(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(base, "agy-cli")
	if err := os.MkdirAll(store, 0o700); err != nil {
		t.Fatal(err)
	}
	brainRoot := filepath.Join(base, "desktop-brain")
	const nativeRef = "desktop-context-session"
	transcript := filepath.Join(brainRoot, nativeRef, ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(transcript), 0o700); err != nil {
		t.Fatal(err)
	}
	var lines []string
	for i := 0; i < 6; i++ {
		user := "<USER_REQUEST> 用户指令" + strconv.Itoa(i) + " </USER_REQUEST>\n<ADDITIONAL_METADATA>元数据" + strconv.Itoa(i) + "</ADDITIONAL_METADATA>\n<USER_SETTINGS_CHANGE>设置变更" + strconv.Itoa(i) + "</USER_SETTINGS_CHANGE>"
		assistant := "助手回复" + strconv.Itoa(i)
		lines = append(lines,
			`{"type":"USER_INPUT","source":"USER","content":`+strconv.Quote(user)+`}`,
			// Real desktop transcripts emit intermediate tool-only planner
			// records with no content before the final reply.
			`{"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","thinking":"tool selection"}`,
			`{"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","content":`+strconv.Quote(assistant)+`,"truncated_fields":["content"]}`,
		)
	}
	if err := os.WriteFile(transcript, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	script := writeExecutable(t, base, "fake-agy-context", `#!/bin/sh
for arg in "$@"; do
  case "$arg" in
    --print=*) printf '%s' "$arg" > prompt.txt ;;
  esac
done
printf '%s\n' '{"event":"init","conversation_id":"conv-new-context"}'
printf '%s\n' '{"event":"result","result":{"conversation_id":"conv-new-context","status":"SUCCESS","response":"已衔接上下文"}}'
`)
	runner := NewAgyRunner(script)
	runner.CLIStoreDir = store
	runner.DesktopBrainDir = brainRoot
	sink := &recordingSink{}
	outcome, err := runner.Run(context.Background(), DispatchSpec{
		PrimaryPath: workspace, Permission: PermissionReadOnly, Prompt: "当前新指令",
		ProviderHints: map[string]string{"agy": "project-alpha"}, NativeSessionID: nativeRef,
	}, sink)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.SessionID != "conv-new-context" || outcome.Summary != "已衔接上下文" {
		t.Fatalf("outcome = %+v", outcome)
	}
	recorded := readTestFile(t, filepath.Join(workspace, "prompt.txt"))
	if !strings.Contains(recorded, agyDesktopContextHeader) ||
		!strings.Contains(recorded, agyDesktopCurrentPromptHeader+"当前新指令") {
		t.Fatalf("desktop context block missing from prompt: %q", recorded)
	}
	if !strings.Contains(recorded, "用户指令5") || !strings.Contains(recorded, "助手回复5") ||
		!strings.Contains(recorded, "用户指令2") || !strings.Contains(recorded, "助手回复2") {
		t.Fatalf("recent four rounds missing from prompt: %q", recorded)
	}
	for _, absent := range []string{
		"用户指令0", "用户指令1", "助手回复0", "助手回复1", "元数据", "设置变更",
		"<USER_REQUEST>", "<ADDITIONAL_METADATA>", "<USER_SETTINGS_CHANGE>",
	} {
		if strings.Contains(recorded, absent) {
			t.Fatalf("desktop context leaked %q: %q", absent, recorded)
		}
	}
	if strings.Contains(recorded, "--conversation") || strings.Contains(recorded, nativeRef) {
		t.Fatalf("desktop session id leaked into CLI args: %q", recorded)
	}

	// Overlong transcripts are bounded to 3000 bytes inside the context block.
	longRef := "desktop-context-long"
	longTranscript := filepath.Join(brainRoot, longRef, ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(longTranscript), 0o700); err != nil {
		t.Fatal(err)
	}
	huge := strings.Repeat("很长的上下文", 800)
	longLines := strings.Join([]string{
		`{"type":"USER_INPUT","content":` + strconv.Quote("旧问题") + `}`,
		`{"type":"PLANNER_RESPONSE","status":"DONE","content":` + strconv.Quote("旧回答") + `}`,
		`{"type":"USER_INPUT","content":` + strconv.Quote("最新问题") + `}`,
		`{"type":"PLANNER_RESPONSE","status":"DONE","content":` + strconv.Quote(huge) + `}`,
	}, "\n") + "\n"
	if err := os.WriteFile(longTranscript, []byte(longLines), 0o600); err != nil {
		t.Fatal(err)
	}
	args, err := runner.Arguments(DispatchSpec{
		PrimaryPath: workspace, Permission: PermissionReadOnly, Prompt: "当前新指令",
		NativeSessionID: longRef,
	})
	if err != nil {
		t.Fatal(err)
	}
	promptArg := args[len(args)-1]
	start := strings.Index(promptArg, agyDesktopContextHeader)
	end := strings.Index(promptArg, agyDesktopCurrentPromptHeader)
	if start < 0 || end < 0 || end <= start {
		t.Fatalf("long desktop context markers missing: %q", promptArg)
	}
	summary := promptArg[start+len(agyDesktopContextHeader) : end]
	if len([]byte(summary)) > agyDesktopMaxContextBytes || len([]byte(summary)) == 0 {
		t.Fatalf("desktop context summary bytes = %d, want 1..%d", len([]byte(summary)), agyDesktopMaxContextBytes)
	}

	// Four long rounds each keep their own share instead of letting the most
	// recent round consume the entire 3000-byte context budget.
	fourRef := "desktop-context-four-long"
	fourTranscript := filepath.Join(brainRoot, fourRef, ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(fourTranscript), 0o700); err != nil {
		t.Fatal(err)
	}
	fourLines := make([]string, 0, 8)
	for i := 1; i <= 4; i++ {
		user := "第" + strconv.Itoa(i) + "轮用户提问" + strings.Repeat("问", 1500)
		assistant := "第" + strconv.Itoa(i) + "轮助手回复" + strings.Repeat("答", 1500)
		if i == 2 {
			assistant += "<truncated 999 bytes>"
		}
		fourLines = append(fourLines,
			`{"type":"USER_INPUT","content":`+strconv.Quote(user)+`}`,
			`{"type":"PLANNER_RESPONSE","status":"DONE","content":`+strconv.Quote(assistant)+`}`,
		)
	}
	if err := os.WriteFile(fourTranscript, []byte(strings.Join(fourLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fourArgs, err := runner.Arguments(DispatchSpec{
		PrimaryPath: workspace, Permission: PermissionReadOnly, Prompt: "当前新指令",
		NativeSessionID: fourRef,
	})
	if err != nil {
		t.Fatal(err)
	}
	fourPrompt := fourArgs[len(fourArgs)-1]
	start = strings.Index(fourPrompt, agyDesktopContextHeader)
	end = strings.Index(fourPrompt, agyDesktopCurrentPromptHeader)
	if start < 0 || end < 0 || end <= start {
		t.Fatalf("four-round context markers missing: %q", fourPrompt)
	}
	fourSummary := fourPrompt[start+len(agyDesktopContextHeader) : end]
	if len([]byte(fourSummary)) > agyDesktopMaxContextBytes {
		t.Fatalf("four-round context bytes = %d, want <=%d", len([]byte(fourSummary)), agyDesktopMaxContextBytes)
	}
	fourBlocks := strings.Split(fourSummary, "\n\n")
	if len(fourBlocks) != 4 {
		t.Fatalf("four-round context blocks = %d, want 4: %q", len(fourBlocks), fourSummary)
	}
	for index, block := range fourBlocks {
		round := index + 1
		if len([]byte(block)) > agyDesktopMaxRoundBytes {
			t.Fatalf("round %d block bytes = %d, want <=%d", round, len([]byte(block)), agyDesktopMaxRoundBytes)
		}
		for _, marker := range []string{
			"第" + strconv.Itoa(round) + "轮用户提问",
			"第" + strconv.Itoa(round) + "轮助手回复",
		} {
			if !strings.Contains(block, marker) {
				t.Fatalf("round %d missing %q: %q", round, marker, block)
			}
		}
	}
	for _, absent := range []string{"<truncated", "</truncated>"} {
		if strings.Contains(fourSummary, absent) {
			t.Fatalf("four-round context leaked %q: %q", absent, fourSummary)
		}
	}

	// Missing transcript degrades gracefully to the original prompt.
	missingRunner := NewAgyRunner(script)
	missingRunner.CLIStoreDir = store
	missingRunner.DesktopBrainDir = filepath.Join(base, "missing-brain")
	missingArgs, err := missingRunner.Arguments(DispatchSpec{
		PrimaryPath: workspace, Permission: PermissionReadOnly, Prompt: "当前新指令",
		NativeSessionID: "desktop-missing",
	})
	if err != nil {
		t.Fatal(err)
	}
	missingPrompt := missingArgs[len(missingArgs)-1]
	if strings.Contains(missingPrompt, agyDesktopContextHeader) ||
		!strings.HasSuffix(missingPrompt, "当前新指令") {
		t.Fatalf("missing transcript fallback prompt = %q", missingPrompt)
	}
}

func TestDSHArgumentsMapPermissionTierResumeAndAddDir(t *testing.T) {
	runner := NewDSHRunner("")
	if runner.ProviderKind() != "dsh" {
		t.Fatalf("provider kind = %q", runner.ProviderKind())
	}
	caps := runner.Capabilities()
	if !caps.SupportsResume || !caps.SupportsStreamJSON || !caps.SupportsAddDir {
		t.Fatalf("dsh capabilities = %+v", caps)
	}
	if runner.binary() != "dsh" {
		t.Fatalf("default dsh binary = %q", runner.binary())
	}

	baseDir := t.TempDir()
	primary := filepath.Join(baseDir, "work")
	extraA := filepath.Join(baseDir, "extra-a")
	extraB := filepath.Join(baseDir, "extra-b")
	base := DispatchSpec{
		PrimaryPath: primary,
		ExtraPaths:  []string{extraA, "", "   ", extraB},
		Prompt:      "-inspect the repository",
	}
	cases := []struct {
		permission PermissionTier
		want       []string
		absent     []string
	}{
		{
			PermissionReadOnly,
			[]string{"--profile headless --json", "--permission-mode read-only --approval-policy never"},
			[]string{"--add-dir", extraA, extraB, "workspace-write", "danger-full-access"},
		},
		{
			PermissionWorkspace,
			[]string{
				"--permission-mode workspace-write --approval-policy never",
				"--add-dir " + extraA,
				"--add-dir " + extraB,
			},
			[]string{"read-only", "danger-full-access"},
		},
		{
			PermissionElevatedOnce,
			[]string{"--permission-mode danger-full-access --approval-policy never"},
			[]string{"--add-dir", extraA, extraB, "workspace-write", "read-only"},
		},
	}
	for _, tc := range cases {
		spec := base
		spec.Permission = tc.permission
		args, err := runner.Arguments(spec)
		if err != nil {
			t.Fatalf("%s: Arguments: %v", tc.permission, err)
		}
		if len(args) < 2 || args[len(args)-1] != "-" {
			t.Fatalf("%s: trailing stdin marker missing: %v", tc.permission, args)
		}
		joined := strings.Join(args, " ")
		if !strings.HasPrefix(joined, "--profile headless --json ") {
			t.Fatalf("%s: fixed headless prefix missing: %v", tc.permission, args)
		}
		if strings.Contains(joined, "-inspect the repository") {
			t.Fatalf("%s: prompt leaked into argv: %v", tc.permission, args)
		}
		for _, needle := range tc.want {
			if !strings.Contains(joined, needle) {
				t.Fatalf("%s: dsh args missing %q: %v", tc.permission, needle, args)
			}
		}
		for _, needle := range tc.absent {
			if strings.Contains(joined, needle) {
				t.Fatalf("%s: dsh args unexpectedly include %q: %v", tc.permission, needle, args)
			}
		}
	}

	resume := base
	resume.Permission = PermissionWorkspace
	resume.NativeSessionID = "session-prev-123"
	args, err := runner.Arguments(resume)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(args, " "), "--session-id session-prev-123") {
		t.Fatalf("resume dsh args missing session id: %v", args)
	}
	if indexOfArg(args, "--session-id") > indexOfArg(args, "-") {
		t.Fatalf("session id must precede stdin marker: %v", args)
	}

	invalid := []DispatchSpec{
		{PrimaryPath: primary, Permission: PermissionReadOnly, Prompt: "   "},
		{PrimaryPath: primary, Permission: "full", Prompt: "task"},
		{PrimaryPath: "   ", Permission: PermissionReadOnly, Prompt: "task"},
	}
	for _, spec := range invalid {
		if _, err := runner.Arguments(spec); err == nil {
			t.Fatalf("invalid dsh spec accepted: %+v", spec)
		}
	}
}

func TestMCodeArgumentsMapPermissionTierResumeAndNoAddDir(t *testing.T) {
	runner := NewMCodeRunner("")
	if runner.ProviderKind() != "mcode" {
		t.Fatalf("provider kind = %q", runner.ProviderKind())
	}
	caps := runner.Capabilities()
	if !caps.SupportsResume || !caps.SupportsStreamJSON || caps.SupportsAddDir {
		t.Fatalf("mcode capabilities = %+v", caps)
	}

	baseDir := t.TempDir()
	primary := filepath.Join(baseDir, "work")
	extra := filepath.Join(baseDir, "extra")
	base := DispatchSpec{
		PrimaryPath: primary,
		ExtraPaths:  []string{extra},
		Prompt:      "-inspect the repository",
	}
	cases := []struct {
		permission PermissionTier
		want       []string
		absent     []string
	}{
		{
			PermissionReadOnly,
			[]string{"--permission smart --append-system-prompt " + mcodeReadOnlySystemPrompt},
			[]string{"--permission full", "--permission off", "--add-dir", extra},
		},
		{
			PermissionWorkspace,
			[]string{"--permission smart"},
			[]string{"--append-system-prompt", "--permission full", "--permission off", "--add-dir", extra},
		},
		{
			PermissionElevatedOnce,
			[]string{"--permission full"},
			[]string{"--permission smart", "--permission off", "--append-system-prompt", "--add-dir", extra},
		},
	}
	for _, tc := range cases {
		spec := base
		spec.Permission = tc.permission
		args, err := runner.Arguments(spec)
		if err != nil {
			t.Fatalf("%s: Arguments: %v", tc.permission, err)
		}
		joined := strings.Join(args, " ")
		if !strings.HasPrefix(joined, "exec --output-format stream-json --cwd "+primary) {
			t.Fatalf("%s: fixed exec prefix missing: %v", tc.permission, args)
		}
		if len(args) < 2 || args[len(args)-2] != "--input" || args[len(args)-1] != "-" {
			t.Fatalf("%s: trailing --input - missing: %v", tc.permission, args)
		}
		if strings.Contains(joined, "-inspect the repository") {
			t.Fatalf("%s: prompt leaked into argv: %v", tc.permission, args)
		}
		for _, needle := range tc.want {
			if !strings.Contains(joined, needle) {
				t.Fatalf("%s: mcode args missing %q: %v", tc.permission, needle, args)
			}
		}
		for _, needle := range tc.absent {
			if strings.Contains(joined, needle) {
				t.Fatalf("%s: mcode args unexpectedly include %q: %v", tc.permission, needle, args)
			}
		}
	}

	resume := base
	resume.Permission = PermissionReadOnly
	resume.NativeSessionID = "mvs-prev-456"
	args, err := runner.Arguments(resume)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "--session mvs-prev-456") ||
		!strings.Contains(joined, "--append-system-prompt "+mcodeReadOnlySystemPrompt) {
		t.Fatalf("resume mcode args missing session or readonly guard: %v", args)
	}
	if indexOfArg(args, "--session") > indexOfArg(args, "--input") {
		t.Fatalf("session must precede --input: %v", args)
	}
	if strings.Contains(joined, "--permission off") {
		t.Fatalf("mcode must never use the permission-off policy: %v", args)
	}

	invalid := []DispatchSpec{
		{PrimaryPath: primary, Permission: PermissionReadOnly, Prompt: "   "},
		{PrimaryPath: primary, Permission: "bypass", Prompt: "task"},
		{PrimaryPath: "   ", Permission: PermissionReadOnly, Prompt: "task"},
	}
	for _, spec := range invalid {
		if _, err := runner.Arguments(spec); err == nil {
			t.Fatalf("invalid mcode spec accepted: %+v", spec)
		}
	}
}

func TestMCodeBinaryResolutionUsesPathThenDynamicHomeFallback(t *testing.T) {
	base := t.TempDir()
	pathDir := filepath.Join(base, "path-bin")
	if err := os.MkdirAll(pathDir, 0o700); err != nil {
		t.Fatal(err)
	}
	pathBinary := writeExecutable(t, pathDir, "mcode", "#!/bin/sh\nexit 0\n")
	t.Setenv("PATH", pathDir)
	if got := NewMCodeRunner("").binary(); got != pathBinary {
		t.Fatalf("mcode PATH lookup = %q, want %q", got, pathBinary)
	}

	emptyPath := filepath.Join(base, "empty-bin")
	if err := os.MkdirAll(emptyPath, 0o700); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", emptyPath)
	t.Setenv("HOME", home)
	wantFallback := filepath.Join(home, ".minimax-code", "bin", "mcode")
	if got := NewMCodeRunner("").binary(); got != wantFallback {
		t.Fatalf("mcode home fallback = %q, want %q", got, wantFallback)
	}
	if got := NewMCodeRunner(pathBinary).binary(); got != pathBinary {
		t.Fatalf("explicit mcode binary override = %q", got)
	}
}

func TestDSHFakeCLIStreamsSessionProgressAndFinalAnswer(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	script := writeExecutable(t, base, "fake-dsh", `#!/bin/sh
pwd -P > cwd.txt
cat > stdin.txt
printf '%s\n' "$@" > args.txt
printf '%s\n' '{"type":"session","sessionId":"session-prev-dsh","cwd":"."}'
printf '%s\n' '{"type":"status","phase":"turn_start","turn":1}'
printf '%s\n' '{"type":"thinking","text":"internal reasoning should never leak"}'
printf '%s\n' '{"type":"text","text":"working on the task"}'
printf '%s\n' '{"type":"text","text":"final answer from dsh"}'
printf '%s\n' '{"type":"status","phase":"turn_end","turn":1,"reason":{"kind":"completed"}}'
printf '%s\n' '{"type":"final","sessionId":"session-prev-dsh","reason":{"kind":"completed"},"text":"working on the task\nfinal answer from dsh"}'
`)
	runner := NewDSHRunner(script)
	prompt := "-flag-like prompt from stdin"
	sink := &recordingSink{}
	outcome, err := runner.Run(context.Background(), DispatchSpec{
		PrimaryPath: workspace, Permission: PermissionReadOnly, Prompt: prompt,
		NativeSessionID: "session-prev-dsh",
	}, sink)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.SessionID != "session-prev-dsh" ||
		outcome.Summary != "working on the task\nfinal answer from dsh" {
		t.Fatalf("outcome = %+v", outcome)
	}
	if got := readTestFile(t, filepath.Join(workspace, "stdin.txt")); got != prompt {
		t.Fatalf("dsh stdin = %q, want %q", got, prompt)
	}
	resolvedWorkspace, resolveErr := filepath.EvalSymlinks(workspace)
	if resolveErr != nil {
		t.Fatal(resolveErr)
	}
	if got := strings.TrimSpace(readTestFile(t, filepath.Join(workspace, "cwd.txt"))); got != resolvedWorkspace {
		t.Fatalf("dsh cwd = %q, want %q", got, resolvedWorkspace)
	}
	argLines := strings.Split(strings.TrimRight(readTestFile(t, filepath.Join(workspace, "args.txt")), "\n"), "\n")
	if len(argLines) == 0 || argLines[len(argLines)-1] != "-" {
		t.Fatalf("dsh argv missing trailing stdin marker: %v", argLines)
	}
	joined := strings.Join(argLines, " ")
	for _, needle := range []string{
		"--profile headless", "--json", "--permission-mode read-only --approval-policy never",
		"--session-id session-prev-dsh",
	} {
		if !strings.Contains(joined, needle) {
			t.Fatalf("dsh argv missing %q: %v", needle, argLines)
		}
	}
	if strings.Contains(joined, prompt) {
		t.Fatalf("dsh prompt leaked into argv: %v", argLines)
	}
	refs, progress, done, failures := sink.counts()
	if refs != 1 || progress < 2 || done != 1 || failures != 0 {
		t.Fatalf("sink counts refs=%d progress=%d done=%d failures=%d", refs, progress, done, failures)
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	for _, line := range sink.progress {
		if strings.Contains(line, "internal reasoning") {
			t.Fatalf("dsh thinking leaked into progress: %q", line)
		}
	}
	if len(sink.done) != 1 || sink.done[0] != outcome.Summary {
		t.Fatalf("done = %v", sink.done)
	}
}

func TestDSHFinalErrorReportsRunFailed(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	script := writeExecutable(t, base, "fake-dsh-fail", `#!/bin/sh
printf '%s\n' '{"type":"session","sessionId":"session-fail-dsh"}'
printf '%s\n' '{"type":"status","phase":"turn_end","turn":1,"reason":{"kind":"error","error":{"message":"provider offline","code":"UNAVAILABLE"}}}'
printf '%s\n' '{"type":"final","sessionId":"session-fail-dsh","reason":{"kind":"error","error":{"message":"provider offline","code":"UNAVAILABLE"}},"text":""}'
exit 1
`)
	runner := NewDSHRunner(script)
	sink := &recordingSink{}
	outcome, err := runner.Run(context.Background(), DispatchSpec{
		PrimaryPath: workspace, Permission: PermissionReadOnly, Prompt: "task",
	}, sink)
	if err == nil {
		t.Fatal("expected dsh failure")
	}
	if outcome.SessionID != "session-fail-dsh" {
		t.Fatalf("dsh failure outcome = %+v", outcome)
	}
	_, _, done, failures := sink.counts()
	if done != 0 || failures != 1 {
		t.Fatalf("sink counts done=%d failures=%d", done, failures)
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if !strings.HasPrefix(sink.failures[0], "RUN_FAILED:") ||
		!strings.Contains(sink.failures[0], "provider offline") {
		t.Fatalf("dsh failure = %v", sink.failures)
	}
}

func TestDSHTransientErrorThenCompletedReportsDone(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	script := writeExecutable(t, base, "fake-dsh-reconnect", `#!/bin/sh
printf '%s\n' '{"type":"session","sessionId":"session-retry-dsh"}'
printf '%s\n' '{"type":"error","message":"Reconnecting... 1/5"}'
printf '%s\n' '{"type":"text","text":"recovered answer"}'
printf '%s\n' '{"type":"final","sessionId":"session-retry-dsh","reason":{"kind":"completed"},"text":"recovered answer"}'
`)
	runner := NewDSHRunner(script)
	sink := &recordingSink{}
	outcome, err := runner.Run(context.Background(), DispatchSpec{
		PrimaryPath: workspace, Permission: PermissionReadOnly, Prompt: "task",
	}, sink)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.Summary != "recovered answer" {
		t.Fatalf("outcome = %+v", outcome)
	}
	_, _, done, failures := sink.counts()
	if done != 1 || failures != 0 {
		t.Fatalf("sink counts done=%d failures=%d", done, failures)
	}
}

func TestMCodeFakeCLIStreamsSessionProgressAndFinalAnswer(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	script := writeExecutable(t, base, "fake-mcode", `#!/bin/sh
pwd -P > cwd.txt
cat > stdin.txt
printf '%s\n' "$@" > args.txt
printf '%s\n' '{"schemaVersion":1,"sequence":1,"runId":"exec_fake","turnId":"turn_fake","type":"exec.started"}'
printf '%s\n' '{"schemaVersion":1,"sequence":2,"sessionId":"mvs_fake_session","type":"session.started"}'
printf '%s\n' '{"schemaVersion":1,"sequence":3,"sessionId":"mvs_fake_session","type":"turn.started"}'
printf '%s\n' '{"schemaVersion":1,"sequence":4,"sessionId":"mvs_fake_session","type":"item.started","item":{"id":"r1","type":"reasoning","contentDelta":"private reasoning"}}'
printf '%s\n' '{"schemaVersion":1,"sequence":5,"sessionId":"mvs_fake_session","type":"item.started","item":{"id":"m1","type":"agent_message","contentDelta":"working"}}'
printf '%s\n' '{"schemaVersion":1,"sequence":6,"sessionId":"mvs_fake_session","type":"item.updated","item":{"id":"m1","type":"agent_message","contentDelta":" on it"}}'
printf '%s\n' '{"schemaVersion":1,"sequence":7,"sessionId":"mvs_fake_session","type":"item.completed","item":{"id":"m1","type":"agent_message","content":"final answer from mcode"}}'
printf '%s\n' '{"schemaVersion":1,"sequence":8,"sessionId":"mvs_fake_session","type":"turn.completed"}'
printf '%s\n' '{"schemaVersion":1,"sequence":9,"sessionId":"mvs_fake_session","type":"exec.completed","result":{"type":"exec.result","sessionId":"mvs_fake_session","status":"succeeded","output":"final answer from mcode"}}'
`)
	runner := NewMCodeRunner(script)
	prompt := "-flag-like prompt from stdin"
	sink := &recordingSink{}
	outcome, err := runner.Run(context.Background(), DispatchSpec{
		PrimaryPath: workspace, Permission: PermissionReadOnly, Prompt: prompt,
		NativeSessionID: "mvs-prev-session",
	}, sink)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.SessionID != "mvs_fake_session" || outcome.Summary != "final answer from mcode" {
		t.Fatalf("outcome = %+v", outcome)
	}
	if got := readTestFile(t, filepath.Join(workspace, "stdin.txt")); got != prompt {
		t.Fatalf("mcode stdin = %q, want %q", got, prompt)
	}
	resolvedWorkspace, resolveErr := filepath.EvalSymlinks(workspace)
	if resolveErr != nil {
		t.Fatal(resolveErr)
	}
	if got := strings.TrimSpace(readTestFile(t, filepath.Join(workspace, "cwd.txt"))); got != resolvedWorkspace {
		t.Fatalf("mcode cwd = %q, want %q", got, resolvedWorkspace)
	}
	argLines := strings.Split(strings.TrimRight(readTestFile(t, filepath.Join(workspace, "args.txt")), "\n"), "\n")
	if len(argLines) < 2 || argLines[len(argLines)-2] != "--input" || argLines[len(argLines)-1] != "-" {
		t.Fatalf("mcode argv missing trailing --input -: %v", argLines)
	}
	joined := strings.Join(argLines, " ")
	for _, needle := range []string{
		"exec --output-format stream-json --cwd " + workspace,
		"--permission smart --append-system-prompt " + mcodeReadOnlySystemPrompt,
		"--session mvs-prev-session",
	} {
		if !strings.Contains(joined, needle) {
			t.Fatalf("mcode argv missing %q: %v", needle, argLines)
		}
	}
	if strings.Contains(joined, prompt) || strings.Contains(joined, "--add-dir") {
		t.Fatalf("mcode argv leaked prompt or add-dir: %v", argLines)
	}
	refs, progress, done, failures := sink.counts()
	if refs != 1 || progress < 3 || done != 1 || failures != 0 {
		t.Fatalf("sink counts refs=%d progress=%d done=%d failures=%d", refs, progress, done, failures)
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	for _, line := range sink.progress {
		if strings.Contains(line, "private reasoning") {
			t.Fatalf("mcode reasoning leaked into progress: %q", line)
		}
	}
	if len(sink.done) != 1 || sink.done[0] != outcome.Summary {
		t.Fatalf("done = %v", sink.done)
	}
}

func TestMCodeFailureEventReportsRunFailed(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	script := writeExecutable(t, base, "fake-mcode-fail", `#!/bin/sh
printf '%s\n' '{"schemaVersion":1,"sequence":1,"type":"exec.started"}'
printf '%s\n' '{"schemaVersion":1,"sequence":2,"sessionId":"mvs_fail_session","type":"session.started"}'
printf '%s\n' '{"schemaVersion":1,"sequence":3,"sessionId":"mvs_fail_session","type":"item.completed","item":{"id":"m1","type":"agent_message","content":"partial answer"}}'
printf '%s\n' '{"schemaVersion":1,"sequence":4,"sessionId":"mvs_fail_session","type":"turn.failed","status":"failed","error":{"message":"provider unavailable","code":"UNAVAILABLE"}}'
printf '%s\n' '{"schemaVersion":1,"sequence":5,"sessionId":"mvs_fail_session","type":"exec.completed","result":{"type":"exec.result","sessionId":"mvs_fail_session","status":"failed","output":"","error":{"message":"provider unavailable","code":"UNAVAILABLE"}}}'
exit 1
`)
	runner := NewMCodeRunner(script)
	sink := &recordingSink{}
	outcome, err := runner.Run(context.Background(), DispatchSpec{
		PrimaryPath: workspace, Permission: PermissionReadOnly, Prompt: "task",
	}, sink)
	if err == nil {
		t.Fatal("expected mcode failure")
	}
	if outcome.SessionID != "mvs_fail_session" {
		t.Fatalf("mcode failure outcome = %+v", outcome)
	}
	_, _, done, failures := sink.counts()
	if done != 0 || failures != 1 {
		t.Fatalf("sink counts done=%d failures=%d", done, failures)
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if !strings.HasPrefix(sink.failures[0], "RUN_FAILED:") ||
		!strings.Contains(sink.failures[0], "provider unavailable") {
		t.Fatalf("mcode failure = %v", sink.failures)
	}
}

func TestDSHAndMCodeProcessGroupTerminationKillsChildren(t *testing.T) {
	cases := []struct {
		name      string
		newRunner func(string) Runner
	}{
		{name: "dsh", newRunner: func(script string) Runner { return NewDSHRunner(script) }},
		{name: "mcode", newRunner: func(script string) Runner { return NewMCodeRunner(script) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			workspace := filepath.Join(base, "workspace")
			if err := os.MkdirAll(workspace, 0o700); err != nil {
				t.Fatal(err)
			}
			script := writeExecutable(t, base, "fake-"+tc.name+"-group", `#!/bin/sh
sleep 30 &
child=$!
echo "$child" > child.pid
wait "$child"
`)
			runner := tc.newRunner(script)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := runner.Run(ctx, DispatchSpec{
					PrimaryPath: workspace, Permission: PermissionReadOnly, Prompt: "wait",
				}, &recordingSink{})
				done <- err
			}()
			pidPath := filepath.Join(workspace, "child.pid")
			waitForAdapter(t, 3*time.Second, "fake child pid file", func() bool {
				_, err := os.Stat(pidPath)
				return err == nil
			})
			pidText := strings.TrimSpace(readTestFile(t, pidPath))
			childPID, err := strconv.Atoi(pidText)
			if err != nil || childPID <= 0 {
				t.Fatalf("invalid child pid %q", pidText)
			}
			start := time.Now()
			cancel()
			select {
			case runErr := <-done:
				if runErr == nil {
					t.Fatal("cancelled run returned nil error")
				}
			case <-time.After(4 * time.Second):
				t.Fatal("cancelled runner did not return after process-group SIGTERM")
			}
			if time.Since(start) > 4*time.Second {
				t.Fatal("process-group termination exceeded the immediate cancel budget")
			}
			waitForAdapter(t, 2*time.Second, "background child exit", func() bool {
				return errors.Is(syscall.Kill(childPID, 0), syscall.ESRCH)
			})
		})
	}
}

func TestManagerResolvesDSFAndM4AliasesToNewRunners(t *testing.T) {
	hub := newFakeHub(baseBinding(t))
	manager := NewManager(hub, ManagerOptions{})
	dsh := NewDSHRunner("dsh")
	mcode := NewMCodeRunner("mcode")
	manager.Register(dsh)
	manager.Register(mcode)
	for _, tc := range []struct {
		kind   string
		runner Runner
	}{
		{"dsh", dsh}, {"dsf", dsh}, {"mcode", mcode}, {"m4", mcode},
	} {
		got, ok := manager.runner(tc.kind)
		if !ok || got != tc.runner {
			t.Fatalf("manager runner %q = %v, ok=%v", tc.kind, got, ok)
		}
	}
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestProcessGroupTerminationKillsShellAndChild(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	script := writeExecutable(t, base, "fake-codex-group", `#!/bin/sh
echo '{"type":"thread.started","thread_id":"thr_kill"}'
sleep 30 &
child=$!
echo "$child" > child.pid
wait "$child"
`)
	runner := NewCodexRunner(script)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := runner.Run(ctx, DispatchSpec{
			PrimaryPath: workspace, Permission: PermissionReadOnly, Prompt: "wait",
		}, &recordingSink{})
		done <- err
	}()
	pidPath := filepath.Join(workspace, "child.pid")
	waitForAdapter(t, 3*time.Second, "fake child pid file", func() bool {
		_, err := os.Stat(pidPath)
		return err == nil
	})
	pidText := strings.TrimSpace(readTestFile(t, pidPath))
	childPID, err := strconv.Atoi(pidText)
	if err != nil || childPID <= 0 {
		t.Fatalf("invalid child pid %q", pidText)
	}
	start := time.Now()
	cancel()
	select {
	case runErr := <-done:
		if runErr == nil {
			t.Fatal("cancelled run returned nil error")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("cancelled runner did not return after process-group SIGTERM")
	}
	if time.Since(start) > 4*time.Second {
		t.Fatal("process-group termination exceeded the immediate cancel budget")
	}
	waitForAdapter(t, 2*time.Second, "background child exit", func() bool {
		return errors.Is(syscall.Kill(childPID, 0), syscall.ESRCH)
	})
}

func TestProcessGroupFallsBackToSIGKILLAfterFiveSeconds(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	script := writeExecutable(t, base, "fake-agy-stubborn", `#!/bin/sh
trap '' TERM
echo '{"type":"conversation.started","conversation_id":"conv_kill"}'
( trap '' TERM; exec sleep 30 ) &
child=$!
echo "$child" > child.pid
wait "$child"
`)
	runner := NewAgyRunner(script)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := runner.Run(ctx, DispatchSpec{
			PrimaryPath: workspace, Permission: PermissionReadOnly, Prompt: "wait",
		}, &recordingSink{})
		done <- err
	}()
	pidPath := filepath.Join(workspace, "child.pid")
	waitForAdapter(t, 3*time.Second, "stubborn child pid file", func() bool {
		_, err := os.Stat(pidPath)
		return err == nil
	})
	pidText := strings.TrimSpace(readTestFile(t, pidPath))
	childPID, err := strconv.Atoi(pidText)
	if err != nil || childPID <= 0 {
		t.Fatalf("invalid child pid %q", pidText)
	}
	start := time.Now()
	cancel()
	select {
	case <-done:
	case <-time.After(9 * time.Second):
		t.Fatal("stubborn runner did not finish after SIGKILL fallback")
	}
	elapsed := time.Since(start)
	if elapsed < 4500*time.Millisecond || elapsed > 8*time.Second {
		t.Fatalf("SIGKILL fallback elapsed=%v, want about 5s", elapsed)
	}
	waitForAdapter(t, 2*time.Second, "stubborn child exit", func() bool {
		return errors.Is(syscall.Kill(childPID, 0), syscall.ESRCH)
	})
}

func waitForAdapter(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// --- Manager tests ---------------------------------------------------------

type fakeHub struct {
	mu sync.Mutex

	binding protocol.WorkspaceBinding

	acquireErr error
	acquireFn  func() (protocol.WorkspaceLease, error)
	renewErr   error
	renewFn    func(ctx context.Context, workspaceKey, sessionID, turnID string, expectedFence int64) (protocol.WorkspaceLease, error)
	doneErr    error
	failErr    error
	proposeErr error

	sessionEpoch    int64
	sessionEpochSet bool

	acquireCalls    int
	renewCalls      int
	renewFences     []int64
	releaseCalls    int
	releaseFences   []int64
	progress        []protocol.RunProgressReport
	done            []protocol.RunDoneReport
	failed          []protocol.RunFailedReport
	artifacts       []protocol.RunArtifactInput
	nativeRefs      []string
	finished        []protocol.ExecutionFinish
	proposals       []protocol.HandoffDispatchProposal
	attachments     []protocol.ImageAttachment
	attachmentErr   error
	attachmentCalls int

	dispatchHook     func(protocol.DispatchJob)
	stopHook         func(int64)
	missionEndedHook func(string)
}

func newFakeHub(binding protocol.WorkspaceBinding) *fakeHub {
	return &fakeHub{binding: binding}
}

func (h *fakeHub) GetWorkspaceBinding(context.Context, string) (protocol.WorkspaceBinding, error) {
	return h.binding, nil
}
func (h *fakeHub) BeginExecution(_ context.Context, job protocol.DispatchJob) (protocol.ExecutionSession, error) {
	epoch := job.Epoch
	if h.sessionEpochSet {
		epoch = h.sessionEpoch
	}
	return protocol.ExecutionSession{
		SessionID: "ses_fake", TurnID: "trn_fake", Generation: 1, Epoch: epoch,
		ActorID: "runner:fake", RunID: job.RunID,
	}, nil
}
func (h *fakeHub) SetExecutionSessionNativeRef(_ context.Context, _, nativeRef string) error {
	h.mu.Lock()
	h.nativeRefs = append(h.nativeRefs, nativeRef)
	h.mu.Unlock()
	return nil
}
func (h *fakeHub) FinishExecution(_ context.Context, finish protocol.ExecutionFinish) error {
	h.mu.Lock()
	h.finished = append(h.finished, finish)
	h.mu.Unlock()
	return nil
}
func (h *fakeHub) AcquireWorkspaceLease(_ context.Context, workspaceKey, sessionID, turnID string, _ int64) (protocol.WorkspaceLease, error) {
	h.mu.Lock()
	h.acquireCalls++
	err := h.acquireErr
	fn := h.acquireFn
	h.mu.Unlock()
	if fn != nil {
		return fn()
	}
	if err != nil {
		return protocol.WorkspaceLease{}, err
	}
	return protocol.WorkspaceLease{
		WorkspaceKey: workspaceKey, Fence: 7, OwnerSession: sessionID,
		TurnID: turnID, State: "active", Rev: 1,
	}, nil
}
func (h *fakeHub) ReleaseWorkspaceLease(_ context.Context, _ string, _ string, _ string, fence int64) error {
	h.mu.Lock()
	h.releaseCalls++
	h.releaseFences = append(h.releaseFences, fence)
	h.mu.Unlock()
	return nil
}
func (h *fakeHub) RenewWorkspaceLease(ctx context.Context, workspaceKey, sessionID, turnID string, expectedFence int64, _ int64) (protocol.WorkspaceLease, error) {
	h.mu.Lock()
	h.renewCalls++
	h.renewFences = append(h.renewFences, expectedFence)
	err := h.renewErr
	fn := h.renewFn
	calls := h.renewCalls
	h.mu.Unlock()
	if fn != nil {
		return fn(ctx, workspaceKey, sessionID, turnID, expectedFence)
	}
	if err != nil {
		return protocol.WorkspaceLease{}, err
	}
	return protocol.WorkspaceLease{
		WorkspaceKey: workspaceKey, Fence: expectedFence, OwnerSession: sessionID,
		TurnID: turnID, State: "active", Rev: int64(calls),
	}, nil
}
func (h *fakeHub) ReportExecutionProgress(_ context.Context, report protocol.RunProgressReport) error {
	h.mu.Lock()
	h.progress = append(h.progress, report)
	h.mu.Unlock()
	return nil
}
func (h *fakeHub) ReportExecutionDone(_ context.Context, report protocol.RunDoneReport) error {
	h.mu.Lock()
	h.done = append(h.done, report)
	err := h.doneErr
	h.mu.Unlock()
	return err
}
func (h *fakeHub) ReportExecutionFailed(_ context.Context, report protocol.RunFailedReport) error {
	h.mu.Lock()
	h.failed = append(h.failed, report)
	err := h.failErr
	h.mu.Unlock()
	return err
}
func (h *fakeHub) StoreExecutionArtifact(_ context.Context, in protocol.RunArtifactInput) (string, error) {
	h.mu.Lock()
	h.artifacts = append(h.artifacts, in)
	id := "art_" + strconv.Itoa(len(h.artifacts))
	h.mu.Unlock()
	return id, nil
}
func (h *fakeHub) ProposeHandoffDispatch(_ context.Context, proposal protocol.HandoffDispatchProposal) (string, error) {
	h.mu.Lock()
	h.proposals = append(h.proposals, proposal)
	err := h.proposeErr
	h.mu.Unlock()
	if err != nil {
		return "", err
	}
	return "gate_fake", nil
}
func (h *fakeHub) ResolveAttachmentArtifacts(_ context.Context, missionID string, ids []string) ([]protocol.ImageAttachment, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.attachmentCalls++
	if missionID != "mis_test" || len(ids) != len(h.attachments) {
		return nil, protocol.E(protocol.CodeInvalidArgument, "attachment request mismatch")
	}
	if h.attachmentErr != nil {
		return nil, h.attachmentErr
	}
	return append([]protocol.ImageAttachment(nil), h.attachments...), nil
}
func (h *fakeHub) SetDispatchHook(fn func(protocol.DispatchJob)) { h.dispatchHook = fn }
func (h *fakeHub) SetStopHook(fn func(int64))                    { h.stopHook = fn }
func (h *fakeHub) SetMissionEndedHook(fn func(string))           { h.missionEndedHook = fn }

type leaseAwareHub struct {
	mu sync.Mutex

	binding protocol.WorkspaceBinding

	sessions      map[string]bool
	activeBySlot  map[string]string
	sessionTurn   map[string]string
	leaseState    string
	leaseOwner    string
	leaseTurn     string
	leaseFence    int64
	beginCalls    int
	acquireCalls  int
	renewals      int
	releaseCalls  int
	staleFailures int

	progress       []protocol.RunProgressReport
	progressLeased []bool
	done           []protocol.RunDoneReport
	failed         []protocol.RunFailedReport
	finished       []protocol.ExecutionFinish
	nativeRefs     []string
	artifacts      []protocol.RunArtifactInput
	proposals      []protocol.HandoffDispatchProposal
}

func newLeaseAwareHub(binding protocol.WorkspaceBinding) *leaseAwareHub {
	return &leaseAwareHub{
		binding: binding, sessions: map[string]bool{}, activeBySlot: map[string]string{},
		sessionTurn: map[string]string{},
	}
}

func (h *leaseAwareHub) GetWorkspaceBinding(context.Context, string) (protocol.WorkspaceBinding, error) {
	return h.binding, nil
}

func (h *leaseAwareHub) BeginExecution(_ context.Context, job protocol.DispatchJob) (protocol.ExecutionSession, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.beginCalls++
	slotKey := job.MissionID + "\x00" + job.Slot
	if old := h.activeBySlot[slotKey]; old != "" {
		h.sessions[old] = false
	}
	sessionID := "ses_" + job.RunID
	turnID := "trn_" + job.RunID
	h.sessions[sessionID] = true
	h.sessionTurn[sessionID] = turnID
	h.activeBySlot[slotKey] = sessionID
	return protocol.ExecutionSession{
		SessionID: sessionID, TurnID: turnID, Generation: int64(h.beginCalls),
		ActorID: "runner:" + job.Slot, RunID: job.RunID,
	}, nil
}

func (h *leaseAwareHub) SetExecutionSessionNativeRef(_ context.Context, _, nativeRef string) error {
	h.mu.Lock()
	h.nativeRefs = append(h.nativeRefs, nativeRef)
	h.mu.Unlock()
	return nil
}

func (h *leaseAwareHub) FinishExecution(_ context.Context, finish protocol.ExecutionFinish) error {
	h.mu.Lock()
	h.finished = append(h.finished, finish)
	h.mu.Unlock()
	return nil
}

func (h *leaseAwareHub) AcquireWorkspaceLease(_ context.Context, workspaceKey, sessionID, turnID string, _ int64) (protocol.WorkspaceLease, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.acquireCalls++
	if !h.sessions[sessionID] {
		h.staleFailures++
		return protocol.WorkspaceLease{}, protocol.E(protocol.CodeStaleGeneration, "session is not active")
	}
	if h.leaseState == "active" {
		if h.leaseOwner == sessionID && h.leaseTurn == turnID {
			h.renewals++
			return protocol.WorkspaceLease{
				WorkspaceKey: workspaceKey, Fence: h.leaseFence, OwnerSession: sessionID,
				TurnID: turnID, State: "active", Rev: int64(h.acquireCalls),
			}, nil
		}
		return protocol.WorkspaceLease{}, protocol.E(protocol.CodeLeaseBusy, "workspace already has a live writer")
	}
	h.leaseFence++
	h.leaseOwner = sessionID
	h.leaseTurn = turnID
	h.leaseState = "active"
	return protocol.WorkspaceLease{
		WorkspaceKey: workspaceKey, Fence: h.leaseFence, OwnerSession: sessionID,
		TurnID: turnID, State: "active", Rev: int64(h.acquireCalls),
	}, nil
}

func (h *leaseAwareHub) RenewWorkspaceLease(_ context.Context, workspaceKey, sessionID, turnID string, expectedFence int64, _ int64) (protocol.WorkspaceLease, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.sessions[sessionID] {
		h.staleFailures++
		return protocol.WorkspaceLease{}, protocol.E(protocol.CodeStaleGeneration, "session is not active")
	}
	if h.leaseState != "active" || h.leaseOwner != sessionID || h.leaseTurn != turnID || h.leaseFence != expectedFence {
		return protocol.WorkspaceLease{}, protocol.E(protocol.CodeLeaseStale, "lease fence or owner is stale")
	}
	h.renewals++
	return protocol.WorkspaceLease{
		WorkspaceKey: workspaceKey, Fence: h.leaseFence, OwnerSession: sessionID,
		TurnID: turnID, State: "active", Rev: int64(h.renewals),
	}, nil
}

func (h *leaseAwareHub) ReleaseWorkspaceLease(_ context.Context, workspaceKey, sessionID, turnID string, fence int64) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.leaseState != "active" || h.leaseOwner != sessionID || h.leaseTurn != turnID || h.leaseFence != fence {
		return protocol.E(protocol.CodeLeaseStale, "lease fence or owner is stale")
	}
	h.leaseState = "released"
	h.releaseCalls++
	return nil
}

func (h *leaseAwareHub) ReportExecutionProgress(_ context.Context, report protocol.RunProgressReport) error {
	h.mu.Lock()
	h.progress = append(h.progress, report)
	h.progressLeased = append(h.progressLeased,
		h.leaseState == "active" && h.leaseOwner == report.SessionID)
	h.mu.Unlock()
	return nil
}

func (h *leaseAwareHub) ReportExecutionDone(_ context.Context, report protocol.RunDoneReport) error {
	h.mu.Lock()
	h.done = append(h.done, report)
	h.mu.Unlock()
	return nil
}

func (h *leaseAwareHub) ReportExecutionFailed(_ context.Context, report protocol.RunFailedReport) error {
	h.mu.Lock()
	h.failed = append(h.failed, report)
	h.mu.Unlock()
	return nil
}

func (h *leaseAwareHub) StoreExecutionArtifact(_ context.Context, in protocol.RunArtifactInput) (string, error) {
	h.mu.Lock()
	h.artifacts = append(h.artifacts, in)
	id := "art_lease_" + strconv.Itoa(len(h.artifacts))
	h.mu.Unlock()
	return id, nil
}

func (h *leaseAwareHub) ProposeHandoffDispatch(_ context.Context, proposal protocol.HandoffDispatchProposal) (string, error) {
	h.mu.Lock()
	h.proposals = append(h.proposals, proposal)
	h.mu.Unlock()
	return "", nil
}

type funcRunner struct {
	kind string
	run  func(ctx context.Context, spec DispatchSpec, sink EventSink) (RunOutcome, error)
}

func (r *funcRunner) ProviderKind() string { return r.kind }
func (r *funcRunner) Capabilities() Capabilities {
	return Capabilities{SupportsResume: true, SupportsStreamJSON: true, SupportsAddDir: true}
}
func (r *funcRunner) Run(ctx context.Context, spec DispatchSpec, sink EventSink) (RunOutcome, error) {
	return r.run(ctx, spec, sink)
}

func baseJob(permission string) protocol.DispatchJob {
	return protocol.DispatchJob{
		MissionID: "mis_test", RunID: "run_test", OperationID: "op_test",
		Slot: "executor", ProviderKind: "engine-a", WorkspaceKey: "repo:test",
		Permission: permission, Prompt: "do the work",
	}
}

func baseBinding(t *testing.T) protocol.WorkspaceBinding {
	t.Helper()
	return protocol.WorkspaceBinding{
		WorkspaceKey: "repo:test", PrimaryPath: t.TempDir(),
		DefaultPermission: protocol.WorkspacePermissionReadOnly,
	}
}

func TestManagerReportsUnsupportedEngineIntoChat(t *testing.T) {
	hub := newFakeHub(baseBinding(t))
	manager := NewManager(hub, ManagerOptions{})
	manager.HandleDispatch(protocol.DispatchJob{
		MissionID: "mis_test", RunID: "run_test", OperationID: "op_wave", Slot: "executor",
		ProviderKind: "dsf", WorkspaceKey: "repo:test", Permission: "readonly", Prompt: "task",
	})
	waitForAdapter(t, 2*time.Second, "unsupported engine failure", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return len(hub.failed) == 1
	})
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if hub.failed[0].Code != "ENGINE_NOT_READY" ||
		!strings.Contains(hub.failed[0].Message, "DSF 执行器尚未接入") ||
		strings.Contains(hub.failed[0].Message, "Wave 4b-2") {
		t.Fatalf("failure report = %+v", hub.failed[0])
	}
}

func TestManagerMaterializesReadOnlyImageDirectoryAndCleansUp(t *testing.T) {
	hub := newFakeHub(baseBinding(t))
	hub.attachments = []protocol.ImageAttachment{
		{ID: "art_one", MediaType: "image/png", Data: []byte("png-bytes")},
		{ID: "art_two", MediaType: "image/jpeg", Data: []byte("jpeg-bytes")},
	}
	manager := NewManager(hub, ManagerOptions{ProgressEvery: time.Hour})
	type observed struct {
		dir, model, effort, stdinPrompt string
		paths                           []string
		contents                        [][]byte
		modes                           []os.FileMode
		dirMode                         os.FileMode
	}
	seen := make(chan observed, 1)
	manager.Register(&funcRunner{kind: "engine-a", run: func(_ context.Context, spec DispatchSpec, _ EventSink) (RunOutcome, error) {
		got := observed{
			dir: spec.AttachmentDir, model: spec.Model, effort: spec.ReasoningEffort,
			stdinPrompt: spec.Prompt, paths: append([]string(nil), spec.AttachmentPaths...),
		}
		if info, err := os.Stat(spec.AttachmentDir); err == nil {
			got.dirMode = info.Mode().Perm()
		}
		for _, path := range spec.AttachmentPaths {
			data, _ := os.ReadFile(path)
			got.contents = append(got.contents, data)
			if info, err := os.Stat(path); err == nil {
				got.modes = append(got.modes, info.Mode().Perm())
			}
		}
		seen <- got
		return RunOutcome{Summary: "done"}, nil
	}})
	job := baseJob("readonly")
	job.Model = "model-a"
	job.ReasoningEffort = "high"
	job.AttachmentIDs = []string{"art_one", "art_two"}
	manager.HandleDispatch(job)
	var got observed
	select {
	case got = <-seen:
	case <-time.After(2 * time.Second):
		t.Fatal("runner did not receive materialized attachments")
	}
	if got.model != "model-a" || got.effort != "high" {
		t.Fatalf("spec model/effort = %q/%q", got.model, got.effort)
	}
	if got.dirMode != 0o700 {
		t.Fatalf("attachment dir mode = %o, want 0700", got.dirMode)
	}
	if len(got.paths) != 2 || !strings.HasSuffix(got.paths[0], ".png") || !strings.HasSuffix(got.paths[1], ".jpg") {
		t.Fatalf("attachment paths = %v", got.paths)
	}
	if filepath.Dir(got.paths[0]) != got.dir || filepath.Dir(got.paths[1]) != got.dir {
		t.Fatalf("attachment paths escaped temp dir: %v in %q", got.paths, got.dir)
	}
	for i := range got.paths {
		if got.modes[i] != 0o400 {
			t.Fatalf("attachment %d mode = %o, want 0400", i, got.modes[i])
		}
	}
	if string(got.contents[0]) != "png-bytes" || string(got.contents[1]) != "jpeg-bytes" {
		t.Fatalf("attachment content altered: %q / %q", got.contents[0], got.contents[1])
	}
	waitForAdapter(t, 2*time.Second, "attachment run cleanup", func() bool {
		_, err := os.Stat(got.dir)
		return !manager.HasActiveDispatch("mis_test", "executor") && os.IsNotExist(err)
	})
	if hub.attachmentCalls != 1 {
		t.Fatalf("attachment resolver calls = %d, want 1", hub.attachmentCalls)
	}
}

func TestManagerRefusesBusyLeaseAndNeverStartsRunner(t *testing.T) {
	workspace := t.TempDir()
	hub := newFakeHub(protocol.WorkspaceBinding{
		WorkspaceKey: "repo:test", PrimaryPath: workspace,
	})
	hub.acquireErr = protocol.E(protocol.CodeLeaseBusy, "workspace already has a live writer")
	manager := NewManager(hub, ManagerOptions{})
	called := false
	manager.Register(&funcRunner{kind: "engine-a", run: func(context.Context, DispatchSpec, EventSink) (RunOutcome, error) {
		called = true
		return RunOutcome{}, nil
	}})
	manager.HandleDispatch(baseJob("workspace"))
	waitForAdapter(t, 2*time.Second, "lease busy failure", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return len(hub.failed) == 1
	})
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if called {
		t.Fatal("runner started despite busy lease")
	}
	if hub.failed[0].Code != protocol.CodeLeaseBusy ||
		!strings.Contains(hub.failed[0].Message, "工作区已有执行中的写任务") {
		t.Fatalf("lease failure = %+v", hub.failed[0])
	}
	if hub.releaseCalls != 0 {
		t.Fatalf("release calls = %d, want 0 when acquisition failed", hub.releaseCalls)
	}
}

func TestManagerAnnouncesStartupProgressBeforeRunner(t *testing.T) {
	workspace := t.TempDir()
	hub := newFakeHub(protocol.WorkspaceBinding{
		WorkspaceKey: "repo:test", PrimaryPath: workspace,
	})
	manager := NewManager(hub, ManagerOptions{ProgressEvery: time.Hour})
	started := make(chan struct{})
	release := make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	manager.Register(&funcRunner{kind: "engine-a", run: func(context.Context, DispatchSpec, EventSink) (RunOutcome, error) {
		close(started)
		<-release
		return RunOutcome{Summary: "ok"}, nil
	}})
	manager.HandleDispatch(baseJob("workspace"))
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("runner did not start")
	}
	hub.mu.Lock()
	if hub.acquireCalls == 0 {
		hub.mu.Unlock()
		t.Fatal("startup progress must follow lease acquisition")
	}
	if len(hub.progress) != 1 || hub.progress[0].Text != "正在思考并处理中…" {
		got := append([]protocol.RunProgressReport(nil), hub.progress...)
		hub.mu.Unlock()
		t.Fatalf("startup progress = %+v", got)
	}
	hub.mu.Unlock()
	close(release)
	waitForAdapter(t, 2*time.Second, "startup run completion", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return len(hub.finished) == 1
	})
}

func TestManagerRejectsConcurrentWritesWithoutTouchingLiveRun(t *testing.T) {
	workspace := t.TempDir()
	hub := newLeaseAwareHub(protocol.WorkspaceBinding{
		WorkspaceKey: "repo:test", PrimaryPath: workspace,
	})
	manager := NewManager(hub, ManagerOptions{
		LeaseTTL: 120 * time.Millisecond, ProgressEvery: time.Hour,
	})
	started := make(chan string, 3)
	release := make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	manager.Register(&funcRunner{kind: "engine-a", run: func(ctx context.Context, spec DispatchSpec, sink EventSink) (RunOutcome, error) {
		started <- spec.RunID
		select {
		case <-release:
			sink.OnDone("任务一完整答复")
			return RunOutcome{Summary: "任务一完整答复"}, nil
		case <-ctx.Done():
			return RunOutcome{}, ctx.Err()
		}
	}})
	job1 := baseJob("workspace")
	job1.RunID, job1.OperationID = "run_1", "op_1"
	manager.HandleDispatch(job1)
	select {
	case runID := <-started:
		if runID != job1.RunID {
			t.Fatalf("started run = %q, want %q", runID, job1.RunID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first write run did not start")
	}
	waitForAdapter(t, 2*time.Second, "first write lease renewals", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return hub.renewals >= 2
	})
	hub.mu.Lock()
	if len(hub.progress) != 1 || hub.progress[0].Text != "正在思考并处理中…" ||
		!hub.progressLeased[0] || hub.progress[0].SessionID != "ses_run_1" {
		progress := append([]protocol.RunProgressReport(nil), hub.progress...)
		leased := append([]bool(nil), hub.progressLeased...)
		hub.mu.Unlock()
		t.Fatalf("startup progress = %+v leased=%v, want one leased startup notice", progress, leased)
	}
	hub.mu.Unlock()

	job2 := baseJob("workspace")
	job2.RunID, job2.OperationID = "run_2", "op_2"
	manager.HandleDispatch(job2)
	waitForAdapter(t, 2*time.Second, "same-slot rejection", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return len(hub.failed) >= 1
	})

	job3 := baseJob("workspace")
	job3.RunID, job3.OperationID, job3.Slot = "run_3", "op_3", "reviewer"
	manager.HandleDispatch(job3)
	waitForAdapter(t, 2*time.Second, "same-workspace rejection", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return len(hub.failed) >= 2
	})

	hub.mu.Lock()
	beginCalls := hub.beginCalls
	firstStillActive := hub.sessions["ses_run_1"]
	staleFailures := hub.staleFailures
	renewals := hub.renewals
	failures := append([]protocol.RunFailedReport(nil), hub.failed...)
	doneBeforeRelease := len(hub.done)
	hub.mu.Unlock()
	if beginCalls != 1 {
		t.Fatalf("BeginExecution calls = %d, want only the live run", beginCalls)
	}
	if !firstStillActive {
		t.Fatal("live write session was deactivated by a rejected concurrent dispatch")
	}
	if staleFailures != 0 {
		t.Fatalf("STALE_GENERATION failures = %d, want 0", staleFailures)
	}
	if renewals < 2 {
		t.Fatalf("lease renewals = %d, want >= 2", renewals)
	}
	if doneBeforeRelease != 0 {
		t.Fatalf("first run finished before its work was released: %+v", doneBeforeRelease)
	}
	byRun := map[string]protocol.RunFailedReport{}
	for _, failure := range failures {
		if failure.Code == protocol.CodeStaleGeneration {
			t.Fatalf("unexpected STALE_GENERATION failure: %+v", failure)
		}
		byRun[failure.RunID] = failure
	}
	if got := byRun["run_2"]; got.Code != protocol.CodeSessionBusy ||
		got.Message != "该角色正在执行上一条任务，请等待完成后再派发" {
		t.Fatalf("same-slot failure = %+v", got)
	}
	if got := byRun["run_3"]; got.Code != protocol.CodeLeaseBusy ||
		got.Message != "工作区已有执行中的写任务，请稍后重试" {
		t.Fatalf("same-workspace failure = %+v", got)
	}

	close(release)
	waitForAdapter(t, 3*time.Second, "first run completion", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return len(hub.done) == 1 && len(hub.finished) == 1 &&
			hub.releaseCalls == 1
	})
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if hub.done[0].RunID != "run_1" || hub.done[0].SessionID != "ses_run_1" ||
		hub.done[0].Summary != "任务一完整答复" {
		t.Fatalf("completed run = %+v", hub.done[0])
	}
	if hub.staleFailures != 0 {
		t.Fatalf("STALE_GENERATION failures = %d after completion, want 0", hub.staleFailures)
	}
	if hub.releaseCalls != 1 {
		t.Fatalf("lease release calls = %d, want 1", hub.releaseCalls)
	}
}

func TestManagerLeasesRenewsReleasesAndWritesLongOutputArtifact(t *testing.T) {
	workspace := t.TempDir()
	hub := newFakeHub(protocol.WorkspaceBinding{
		WorkspaceKey: "repo:test", PrimaryPath: workspace,
	})
	manager := NewManager(hub, ManagerOptions{LeaseTTL: 120 * time.Millisecond, ProgressEvery: time.Hour})
	longSummary := strings.Repeat("完整执行答复", 8000) // >128 KiB
	if len([]byte(longSummary)) <= maxChatSummaryBytes {
		t.Fatalf("test fixture long summary bytes = %d, want > %d", len([]byte(longSummary)), maxChatSummaryBytes)
	}
	manager.Register(&funcRunner{kind: "engine-a", run: func(_ context.Context, _ DispatchSpec, sink EventSink) (RunOutcome, error) {
		sink.OnSessionRef("native-a")
		sink.OnProgress("first progress")
		sink.OnProgress("throttled progress")
		time.Sleep(90 * time.Millisecond)
		sink.OnArtifact("report.txt", "text/plain", []byte("artifact body"))
		sink.OnDone(longSummary)
		return RunOutcome{SessionID: "native-a", Summary: longSummary}, nil
	}})
	manager.HandleDispatch(baseJob("workspace"))
	waitForAdapter(t, 3*time.Second, "manager completion", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return len(hub.done) == 1 && len(hub.finished) == 1
	})
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if len(hub.done) != 1 {
		t.Fatalf("done reports = %+v", hub.done)
	}
	report := hub.done[0]
	if !strings.Contains(report.Summary, "全文见只读产物卡") || len([]byte(report.Summary)) > maxChatSummaryBytes+128 {
		t.Fatalf("long summary was not bounded: %d bytes", len([]byte(report.Summary)))
	}
	if len(report.ArtifactIDs) != 2 {
		t.Fatalf("artifact ids = %v, want explicit + long-output artifacts", report.ArtifactIDs)
	}
	if !report.Truncated {
		t.Fatal("long output run must set RunDoneReport.Truncated")
	}
	if len(hub.artifacts) != 2 || string(hub.artifacts[1].Data) != longSummary ||
		hub.artifacts[1].MediaType != "text/markdown" ||
		hub.artifacts[1].Name != executionOutputArtifactName {
		t.Fatalf("stored artifacts = %+v", hub.artifacts)
	}
	if len(hub.progress) != 2 ||
		hub.progress[0].Text != managerStartupProgressText ||
		hub.progress[1].Text != "first progress" {
		t.Fatalf("startup and throttled progress = %+v", hub.progress)
	}
	if len(hub.nativeRefs) != 1 || hub.nativeRefs[0] != "native-a" {
		t.Fatalf("native refs = %v", hub.nativeRefs)
	}
	if hub.acquireCalls != 1 {
		t.Fatalf("lease was re-acquired instead of renewed: acquire calls = %d, want 1", hub.acquireCalls)
	}
	if hub.renewCalls < 2 {
		t.Fatalf("lease was not renewed through RenewWorkspaceLease: renew calls = %d, want >= 2", hub.renewCalls)
	}
	if hub.releaseCalls != 1 {
		t.Fatalf("release calls = %d, want 1", hub.releaseCalls)
	}
}

func TestManagerInlinesMediumReplyWithoutArtifact(t *testing.T) {
	workspace := t.TempDir()
	hub := newFakeHub(protocol.WorkspaceBinding{
		WorkspaceKey: "repo:test", PrimaryPath: workspace,
	})
	manager := NewManager(hub, ManagerOptions{ProgressEvery: time.Hour})
	mediumSummary := strings.Repeat("这是一段中等长度的执行答复。", 300)
	if len([]byte(mediumSummary)) <= 11<<10 || len([]byte(mediumSummary)) >= maxChatSummaryBytes {
		t.Fatalf("test fixture summary bytes = %d, want ~12 KiB under limit", len([]byte(mediumSummary)))
	}
	manager.Register(&funcRunner{kind: "engine-a", run: func(_ context.Context, _ DispatchSpec, sink EventSink) (RunOutcome, error) {
		sink.OnDone(mediumSummary)
		return RunOutcome{Summary: mediumSummary}, nil
	}})
	manager.HandleDispatch(baseJob("readonly"))
	waitForAdapter(t, 3*time.Second, "medium reply completion", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return len(hub.done) == 1 && len(hub.finished) == 1
	})
	hub.mu.Lock()
	defer hub.mu.Unlock()
	report := hub.done[0]
	if report.Summary != mediumSummary {
		t.Fatalf("medium summary was altered: bytes=%d want=%d",
			len([]byte(report.Summary)), len([]byte(mediumSummary)))
	}
	if len(report.ArtifactIDs) != 0 || len(hub.artifacts) != 0 {
		t.Fatalf("medium reply artifacts = ids:%+v stored:%+v, want none", report.ArtifactIDs, hub.artifacts)
	}
	if report.Truncated {
		t.Fatal("medium reply run must not set RunDoneReport.Truncated")
	}
	if strings.Contains(report.Summary, "全文见只读产物卡") {
		t.Fatal("medium reply was unexpectedly marked as artifact overflow")
	}
}

func TestManagerCancelAllAndMissionCancelStopInFlightRuns(t *testing.T) {
	workspace := t.TempDir()
	hub := newFakeHub(protocol.WorkspaceBinding{
		WorkspaceKey: "repo:test", PrimaryPath: workspace,
	})
	manager := NewManager(hub, ManagerOptions{})
	if !manager.Attach() {
		t.Fatal("Attach should register hooks into the fake Hub")
	}
	if hub.dispatchHook == nil || hub.stopHook == nil || hub.missionEndedHook == nil {
		t.Fatal("Attach did not install all three hooks")
	}
	started := make(chan struct{}, 2)
	cancelled := make(chan string, 2)
	manager.Register(&funcRunner{kind: "engine-a", run: func(ctx context.Context, spec DispatchSpec, _ EventSink) (RunOutcome, error) {
		started <- struct{}{}
		<-ctx.Done()
		cancelled <- spec.RunID
		return RunOutcome{}, ctx.Err()
	}})
	job1 := baseJob("readonly")
	job1.RunID, job1.OperationID = "run_1", "op_1"
	job2 := baseJob("readonly")
	job2.MissionID, job2.RunID, job2.OperationID = "mis_other", "run_2", "op_2"
	manager.HandleDispatch(job1)
	manager.HandleDispatch(job2)
	<-started
	<-started
	manager.CancelMission("mis_test")
	select {
	case got := <-cancelled:
		if got != "run_1" {
			t.Fatalf("mission cancel stopped %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("mission cancel did not stop its run")
	}
	select {
	case got := <-cancelled:
		t.Fatalf("mission cancel unexpectedly stopped %q", got)
	case <-time.After(80 * time.Millisecond):
	}
	manager.CancelAll()
	select {
	case got := <-cancelled:
		if got != "run_2" {
			t.Fatalf("CancelAll stopped %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("CancelAll did not stop remaining run")
	}
}

func TestManagerRequestDrainWithNoActiveRunsTriggersImmediately(t *testing.T) {
	hub := newFakeHub(baseBinding(t))
	manager := NewManager(hub, ManagerOptions{})
	drained := make(chan struct{}, 2)
	active, already := manager.RequestDrain(func() { drained <- struct{}{} })
	if active != 0 || already {
		t.Fatalf("first RequestDrain = (%d, %v), want (0, false)", active, already)
	}
	select {
	case <-drained:
	case <-time.After(2 * time.Second):
		t.Fatal("drain callback did not run when no executions were active")
	}
	active, already = manager.RequestDrain(func() { drained <- struct{}{} })
	if active != 0 || !already {
		t.Fatalf("repeated RequestDrain = (%d, %v), want (0, true)", active, already)
	}
	select {
	case <-drained:
		t.Fatal("repeated RequestDrain triggered the callback twice")
	case <-time.After(80 * time.Millisecond):
	}
}

func TestManagerRequestDrainWaitsForInFlightRunAndRejectsNewDispatch(t *testing.T) {
	hub := newFakeHub(baseBinding(t))
	manager := NewManager(hub, ManagerOptions{ProgressEvery: time.Hour})
	started := make(chan string, 2)
	release := make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	manager.Register(&funcRunner{kind: "engine-a", run: func(_ context.Context, spec DispatchSpec, sink EventSink) (RunOutcome, error) {
		started <- spec.RunID
		<-release
		sink.OnDone("已完成")
		return RunOutcome{Summary: "已完成"}, nil
	}})
	job := baseJob("readonly")
	manager.HandleDispatch(job)
	select {
	case got := <-started:
		if got != job.RunID {
			t.Fatalf("started run = %q, want %q", got, job.RunID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first execution did not start")
	}

	drained := make(chan struct{}, 2)
	active, already := manager.RequestDrain(func() { drained <- struct{}{} })
	if active != 1 || already {
		t.Fatalf("first RequestDrain = (%d, %v), want (1, false)", active, already)
	}
	active, already = manager.RequestDrain(func() { drained <- struct{}{} })
	if active != 1 || !already {
		t.Fatalf("repeated RequestDrain = (%d, %v), want (1, true)", active, already)
	}

	reloadJob := baseJob("readonly")
	reloadJob.RunID, reloadJob.OperationID, reloadJob.Slot = "run_reloading", "op_reloading", "reviewer"
	manager.HandleDispatch(reloadJob)
	waitForAdapter(t, 2*time.Second, "reloading failure report", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return len(hub.failed) == 1
	})
	hub.mu.Lock()
	if hub.failed[0].Code != "RELOADING" ||
		hub.failed[0].Message != "服务正在准备热重启，请几秒后重试" ||
		hub.failed[0].RunID != reloadJob.RunID || hub.failed[0].SessionID != "" {
		hub.mu.Unlock()
		t.Fatalf("reloading failure = %+v", hub.failed[0])
	}
	hub.mu.Unlock()
	select {
	case got := <-started:
		t.Fatalf("runner started during drain for %q", got)
	case <-time.After(80 * time.Millisecond):
	}
	select {
	case <-drained:
		t.Fatal("drain callback fired before the in-flight run finished")
	case <-time.After(80 * time.Millisecond):
	}

	close(release)
	select {
	case <-drained:
	case <-time.After(2 * time.Second):
		t.Fatal("drain callback did not run after the in-flight run completed")
	}
	select {
	case <-drained:
		t.Fatal("drain callback fired more than once")
	case <-time.After(120 * time.Millisecond):
	}
	active, already = manager.RequestDrain(func() { drained <- struct{}{} })
	if active != 0 || !already {
		t.Fatalf("post-drain RequestDrain = (%d, %v), want (0, true)", active, already)
	}
}

func TestProgressThrottleUsesInjectedClock(t *testing.T) {
	workspace := t.TempDir()
	hub := newFakeHub(protocol.WorkspaceBinding{
		WorkspaceKey: "repo:test", PrimaryPath: workspace,
	})
	now := time.Unix(100, 0)
	manager := NewManager(hub, ManagerOptions{ProgressEvery: 1500 * time.Millisecond, Now: func() time.Time { return now }})
	sink := &runSink{
		manager: manager, hub: hub, job: baseJob("readonly"),
		session: protocol.ExecutionSession{SessionID: "ses_fake", TurnID: "trn_fake"},
		handle:  &runHandle{}, progressInterval: 1500 * time.Millisecond,
	}
	sink.OnProgress("first")
	now = now.Add(500 * time.Millisecond)
	sink.OnProgress("too soon")
	now = now.Add(1200 * time.Millisecond)
	sink.OnProgress("first")
	sink.OnProgress("third")
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if len(hub.progress) != 2 || hub.progress[0].Text != "first" || hub.progress[1].Text != "third" {
		t.Fatalf("throttled progress = %+v", hub.progress)
	}
}

func TestDSHRunnerCredentialPatchIsPrivateAndAlwaysRemoved(t *testing.T) {
	const capture = `previous=""
for arg in "$@"; do
  if [ "$previous" = "--patch" ]; then
    patch="$arg"
    printf '%s' "$patch" > patch-path.txt
    cat "$patch" > patch-content.txt
    ls -l "$patch" | cut -c1-10 > patch-mode.txt
    break
  fi
  previous="$arg"
done
`
	cases := []struct {
		name    string
		script  string
		wantErr bool
	}{
		{
			name: "success",
			script: "#!/bin/sh\n" + capture +
				`printf '%s\n' '{"type":"final","sessionId":"session-patch","reason":{"kind":"completed"},"text":"ok"}'` + "\n",
		},
		{
			name: "failure",
			script: "#!/bin/sh\n" + capture +
				`printf '%s\n' '{"type":"final","sessionId":"session-patch","reason":{"kind":"error","error":{"message":"provider offline","code":"UNAVAILABLE"}},"text":""}'` + "\n" +
				"exit 1\n",
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			workspace := filepath.Join(base, "workspace")
			if err := os.MkdirAll(workspace, 0o700); err != nil {
				t.Fatal(err)
			}
			script := writeExecutable(t, base, "fake-dsh-cred", tc.script)
			runner := NewDSHRunner(script)
			spec := DispatchSpec{
				PrimaryPath: workspace, Permission: PermissionReadOnly, Prompt: "probe credentials",
			}
			args, err := runner.Arguments(spec)
			if err != nil {
				t.Fatalf("Arguments: %v", err)
			}
			jsonAt, patchAt := -1, -1
			for _, arg := range args {
				if arg == "--patch" {
					t.Fatalf("pure Arguments must not depend on a temporary patch: %v", args)
				}
			}
			patched := runner.argumentsWithCredentialPatch(args, "/tmp/pigeon-probe.yml")
			for i, arg := range patched {
				switch arg {
				case "--json":
					jsonAt = i
				case "--patch":
					patchAt = i
				}
			}
			if patchAt < 0 || jsonAt < 0 || patchAt > jsonAt {
				t.Fatalf("--patch must precede the headless app arguments: %v", patched)
			}
			sink := &recordingSink{}
			_, runErr := runner.Run(context.Background(), spec, sink)
			if tc.wantErr && runErr == nil {
				t.Fatal("expected the failing DSF invocation to report an error")
			}
			if !tc.wantErr && runErr != nil {
				t.Fatalf("Run: %v", runErr)
			}
			patchPath := strings.TrimSpace(readTestFile(t, filepath.Join(workspace, "patch-path.txt")))
			if patchPath == "" {
				t.Fatal("fake dsh did not record a --patch argument")
			}
			if baseName := filepath.Base(patchPath); !strings.HasPrefix(baseName, "pigeon-dsh-cred-") ||
				!strings.HasSuffix(baseName, ".yml") {
				t.Fatalf("unexpected patch filename %q", patchPath)
			}
			if got := readTestFile(t, filepath.Join(workspace, "patch-content.txt")); got != dshCredentialPatchYAML {
				t.Fatalf("patch content = %q, want %q", got, dshCredentialPatchYAML)
			}
			got := strings.TrimSpace(readTestFile(t, filepath.Join(workspace, "patch-mode.txt")))
			// macOS ls appends "@"/"+" when the temp file carries extended
			// attributes; the permission triples are the first ten columns.
			if len(got) > 10 {
				got = got[:10]
			}
			if got != "-rw-------" {
				t.Fatalf("patch mode = %q, want private 0600", got)
			}
			if _, statErr := os.Stat(patchPath); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("temporary patch was not removed: path=%q err=%v", patchPath, statErr)
			}
		})
	}
}

func TestExtractDispatchProposalsParsesPigeonFencesWithinBounds(t *testing.T) {
	fence := func(lang, body string) string {
		return "```" + lang + "\n" + body + "\n```"
	}
	text := "先说结论。\n\n" +
		fence("json", `{"target_slot":"wrong","prompt":"must be ignored"}`) + "\n\n" +
		fence("pigeon-dispatch", `{
  "target_slot": "executor",
  "session_mode": "resume",
  "permission_tier": "workspace",
  "title": "施工单",
  "prompt": "修复跨角色派发",
  "native_ref": "session-abc"
}`) + "\n\n" +
		fence("pigeon-dispatch", `{"target_slot":"broken"`) + "\n"
	got := ExtractDispatchProposals(text)
	if len(got) != 1 {
		t.Fatalf("proposals = %+v, want exactly one", got)
	}
	proposal := got[0]
	if proposal.TargetSlot != "executor" || proposal.SessionMode != "resume" ||
		proposal.PermissionTier != "workspace" || proposal.Title != "施工单" ||
		proposal.Prompt != "修复跨角色派发" || proposal.NativeSessionID != "session-abc" {
		t.Fatalf("proposal = %+v", proposal)
	}
	if proposal.MissionID != "" || proposal.RunID != "" || proposal.SourceSlot != "" ||
		proposal.SourceSessionID != "" {
		t.Fatalf("extractor must not invent execution identity: %+v", proposal)
	}

	defaults := ExtractDispatchProposals(fence("PIGEON-DISPATCH", `{"target_slot":"reviewer","prompt":"  inspect  "}`))
	if len(defaults) != 1 {
		t.Fatalf("default proposal = %+v", defaults)
	}
	if defaults[0].SessionMode != protocol.HandoffSessionResume ||
		defaults[0].PermissionTier != protocol.HandoffPermissionReadOnly ||
		defaults[0].Prompt != "inspect" {
		t.Fatalf("defaults = %+v", defaults[0])
	}
	tilde := "~~~pigeon-dispatch\n{\"target_slot\":\"mapper\",\"prompt\":\"map it\"}\n~~~"
	if mapped := ExtractDispatchProposals(tilde); len(mapped) != 1 || mapped[0].TargetSlot != "mapper" {
		t.Fatalf("tilde fence proposal = %+v", mapped)
	}

	invalid := fence("pigeon-dispatch", `{"target_slot":"executor"}`) + "\n" +
		fence("pigeon-dispatch", `not json`) + "\n" +
		fence("pigeon-dispatch", `{"prompt":"missing slot"}`) + "\n" +
		"```pigeon-dispatch\n{\"target_slot\":\"executor\",\"prompt\":\"unterminated\"}\n"
	if got := ExtractDispatchProposals(invalid); len(got) != 0 {
		t.Fatalf("incomplete blocks leaked proposals: %+v", got)
	}

	var many strings.Builder
	for i := 0; i < 5; i++ {
		many.WriteString(fence("pigeon-dispatch",
			`{"target_slot":"executor","prompt":"prompt-`+strconv.Itoa(i)+`"}`))
		many.WriteString("\n")
	}
	bounded := ExtractDispatchProposals(many.String())
	if len(bounded) != maxDispatchProposalsPerReply {
		t.Fatalf("proposal count = %d, want %d", len(bounded), maxDispatchProposalsPerReply)
	}
	for i, proposal := range bounded {
		if want := "prompt-" + strconv.Itoa(i); proposal.Prompt != want {
			t.Fatalf("proposal %d prompt = %q, want %q", i, proposal.Prompt, want)
		}
	}
}

func TestManagerProposesHandoffOnlyAfterSuccessfulDoneReport(t *testing.T) {
	workspace := t.TempDir()
	hub := newFakeHub(protocol.WorkspaceBinding{
		WorkspaceKey: "repo:test", PrimaryPath: workspace,
	})
	block := "```pigeon-dispatch\n" +
		`{"target_slot":"reviewer","session_mode":"new","permission_tier":"readonly","title":"复核","prompt":"请评审这次改动"}` +
		"\n```"
	longSummary := strings.Repeat("长输出内容", 10000) + "\n" + block
	manager := NewManager(hub, ManagerOptions{ProgressEvery: time.Hour})
	manager.Register(&funcRunner{kind: "engine-a", run: func(_ context.Context, _ DispatchSpec, sink EventSink) (RunOutcome, error) {
		sink.OnDone(longSummary)
		return RunOutcome{Summary: longSummary}, nil
	}})
	manager.HandleDispatch(baseJob("readonly"))
	waitForAdapter(t, 3*time.Second, "done report and dispatch proposal", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return len(hub.done) == 1 && len(hub.proposals) == 1
	})
	hub.mu.Lock()
	done := hub.done[0]
	proposal := hub.proposals[0]
	hub.mu.Unlock()
	if !strings.Contains(done.Summary, "全文见只读产物卡") {
		t.Fatalf("long reply was not bounded in chat: %q", done.Summary)
	}
	if proposal.MissionID != "mis_test" || proposal.RunID != "run_test" ||
		proposal.SourceSessionID != "ses_fake" || proposal.SourceSlot != "executor" {
		t.Fatalf("proposal identity = %+v", proposal)
	}
	if proposal.TargetSlot != "reviewer" || proposal.SessionMode != "new" ||
		proposal.PermissionTier != "readonly" || proposal.Prompt != "请评审这次改动" ||
		proposal.Title != "复核" {
		t.Fatalf("proposal fields = %+v", proposal)
	}
}

func TestManagerSkipsProposalsWhenDoneReportFailsOrProposalIsRejected(t *testing.T) {
	workspace := t.TempDir()
	block := "```pigeon-dispatch\n" +
		`{"target_slot":"reviewer","prompt":"请评审"}` + "\n```"

	t.Run("done report failure", func(t *testing.T) {
		hub := newFakeHub(protocol.WorkspaceBinding{
			WorkspaceKey: "repo:test", PrimaryPath: workspace,
		})
		hub.doneErr = errors.New("done could not be stored")
		manager := NewManager(hub, ManagerOptions{})
		manager.Register(&funcRunner{kind: "engine-a", run: func(_ context.Context, _ DispatchSpec, sink EventSink) (RunOutcome, error) {
			sink.OnDone("reply\n" + block)
			return RunOutcome{Summary: "reply\n" + block}, nil
		}})
		manager.HandleDispatch(baseJob("readonly"))
		waitForAdapter(t, 2*time.Second, "failed done report", func() bool {
			hub.mu.Lock()
			defer hub.mu.Unlock()
			return len(hub.done) == 1
		})
		hub.mu.Lock()
		defer hub.mu.Unlock()
		if len(hub.proposals) != 0 {
			t.Fatalf("proposals were opened after done failure: %+v", hub.proposals)
		}
	})

	t.Run("proposal rejected quietly", func(t *testing.T) {
		hub := newFakeHub(protocol.WorkspaceBinding{
			WorkspaceKey: "repo:test", PrimaryPath: workspace,
		})
		hub.proposeErr = protocol.E(protocol.CodeDenied, "target role is not enabled")
		manager := NewManager(hub, ManagerOptions{})
		manager.Register(&funcRunner{kind: "engine-a", run: func(_ context.Context, _ DispatchSpec, sink EventSink) (RunOutcome, error) {
			sink.OnDone("reply\n" + block)
			return RunOutcome{}, nil
		}})
		manager.HandleDispatch(baseJob("readonly"))
		waitForAdapter(t, 2*time.Second, "done with rejected proposal", func() bool {
			hub.mu.Lock()
			defer hub.mu.Unlock()
			return len(hub.done) == 1 && len(hub.proposals) == 1
		})
		hub.mu.Lock()
		defer hub.mu.Unlock()
		if len(hub.done) != 1 || len(hub.proposals) != 1 {
			t.Fatalf("done=%d proposals=%d", len(hub.done), len(hub.proposals))
		}
	})
}

func TestDetectSandboxBlockReasonPrecisionAndOneShotGuard(t *testing.T) {
	cases := []struct {
		name       string
		permission PermissionTier
		runErr     error
		summary    string
		want       bool
	}{
		{
			name: "mac replacement blocked by filesystem sandbox", permission: PermissionWorkspace,
			summary: "Mac 端替换仍受文件系统沙箱阻塞", want: true,
		},
		{
			name: "operation not permitted", permission: PermissionWorkspace,
			runErr: errors.New("cp: /Applications/Pigeon.app: Operation not permitted"), want: true,
		},
		{
			name: "read-only file system", permission: PermissionReadOnly,
			summary: "mkdir: Read-only file system", want: true,
		},
		{
			name: "permission denied with write context", permission: PermissionWorkspace,
			runErr: errors.New("permission denied: cannot write replace file"), want: true,
		},
		{
			name: "sandbox denied", permission: PermissionReadOnly,
			summary: "sandbox denied install outside workspace", want: true,
		},
		{
			name: "applications write denied", permission: PermissionWorkspace,
			summary: "无法写入 /Applications/Pigeon.app", want: true,
		},
		{
			name: "explicit single elevation", permission: PermissionWorkspace,
			summary: "当前操作需要单次提权", want: true,
		},
		{
			name: "compile error", permission: PermissionWorkspace,
			runErr: errors.New("main.go:10:2: undefined: foo"), want: false,
		},
		{
			name: "go test failure", permission: PermissionWorkspace,
			summary: "--- FAIL: TestThing (0.00s)\nwant 1 got 2", want: false,
		},
		{
			name: "syntax error", permission: PermissionReadOnly,
			runErr: errors.New("syntax error: unexpected EOF"), want: false,
		},
		{
			name: "permission denied without write context", permission: PermissionWorkspace,
			runErr: errors.New("permission denied"), want: false,
		},
		{
			name: "benign sandbox test output", permission: PermissionWorkspace,
			summary: "sandbox test completed successfully", want: false,
		},
		{
			name: "elevated once never re-escalates", permission: PermissionElevatedOnce,
			runErr: errors.New("operation not permitted: read-only file system"), want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reason, got := detectSandboxBlockReason(tc.permission, tc.runErr, tc.summary)
			if got != tc.want {
				t.Fatalf("detectSandboxBlockReason = (%q, %v), want match=%v", reason, got, tc.want)
			}
			if !got {
				if reason != "" {
					t.Fatalf("non-match returned reason %q", reason)
				}
				return
			}
			if strings.TrimSpace(reason) == "" {
				t.Fatal("matched sandbox reason is empty")
			}
			if utf8.RuneCountInString(reason) > 160 {
				t.Fatalf("sandbox reason too long: %d runes", utf8.RuneCountInString(reason))
			}
			if strings.Contains(reason, "/Applications") || strings.Contains(reason, "\n") {
				t.Fatalf("sandbox reason leaked host detail: %q", reason)
			}
			hasChinese := false
			for _, r := range reason {
				if r >= 0x4e00 && r <= 0x9fff {
					hasChinese = true
					break
				}
			}
			if !hasChinese {
				t.Fatalf("sandbox reason is not Chinese: %q", reason)
			}
		})
	}
}

type escalationFakeHub struct {
	*fakeHub
	proposalMu            sync.Mutex
	escalations           []protocol.ElevatedRetryProposal
	reportedBeforePropose bool
}

func (h *escalationFakeHub) ProposeElevatedRetryGate(_ context.Context, req protocol.ElevatedRetryProposal) (string, error) {
	h.fakeHub.mu.Lock()
	reported := len(h.fakeHub.failed) > 0 || len(h.fakeHub.done) > 0
	h.fakeHub.mu.Unlock()
	h.proposalMu.Lock()
	h.reportedBeforePropose = h.reportedBeforePropose || reported
	h.escalations = append(h.escalations, req)
	h.proposalMu.Unlock()
	return "gate_elevated_retry", nil
}

func TestManagerEscalatesWorkspaceSandboxFailureWithLatestNativeRef(t *testing.T) {
	workspace := t.TempDir()
	baseHub := newFakeHub(protocol.WorkspaceBinding{
		WorkspaceKey: "repo:test", PrimaryPath: workspace,
	})
	hub := &escalationFakeHub{fakeHub: baseHub}
	manager := NewManager(hub, ManagerOptions{ProgressEvery: time.Hour})
	manager.Register(&funcRunner{kind: "engine-a", run: func(context.Context, DispatchSpec, EventSink) (RunOutcome, error) {
		return RunOutcome{SessionID: "native-latest-7788"},
			errors.New("cp: /Applications/Pigeon.app: Operation not permitted")
	}})
	job := baseJob("workspace")
	job.NativeSessionID = "native-old-1122"
	job.Model = "model-a"
	job.ReasoningEffort = "high"
	job.ObjectiveRef = "objective:replace-app"
	manager.HandleDispatch(job)
	waitForAdapter(t, 3*time.Second, "elevated retry proposal", func() bool {
		hub.proposalMu.Lock()
		defer hub.proposalMu.Unlock()
		return len(hub.escalations) == 1
	})
	hub.proposalMu.Lock()
	proposal := hub.escalations[0]
	reportedFirst := hub.reportedBeforePropose
	hub.proposalMu.Unlock()
	if !reportedFirst {
		t.Fatal("retry proposal was opened before the original failure report was committed")
	}
	if proposal.MissionID != job.MissionID || proposal.RunID != job.RunID ||
		proposal.OperationID != job.OperationID || proposal.Slot != job.Slot ||
		proposal.ProviderKind != job.ProviderKind || proposal.WorkspaceKey != job.WorkspaceKey ||
		proposal.Prompt != job.Prompt || proposal.ObjectiveRef != job.ObjectiveRef ||
		proposal.Model != job.Model || proposal.ReasoningEffort != job.ReasoningEffort {
		t.Fatalf("escalation proposal lost job fields: %+v", proposal)
	}
	if proposal.NativeSessionID != "native-latest-7788" {
		t.Fatalf("escalation proposal native ref = %q, want latest persisted ref", proposal.NativeSessionID)
	}
	if !strings.Contains(proposal.Reason, "权限") && !strings.Contains(proposal.Reason, "写入") {
		t.Fatalf("escalation proposal reason = %q", proposal.Reason)
	}
	waitForAdapter(t, 2*time.Second, "sandbox failure cleanup", func() bool {
		baseHub.mu.Lock()
		defer baseHub.mu.Unlock()
		return !manager.HasActiveDispatch(job.MissionID, job.Slot) &&
			len(baseHub.failed) == 1 && len(baseHub.finished) == 1
	})

	// An already elevated run with the same blocker never opens another card.
	elevatedBase := newFakeHub(protocol.WorkspaceBinding{
		WorkspaceKey: "repo:test", PrimaryPath: t.TempDir(),
	})
	elevatedHub := &escalationFakeHub{fakeHub: elevatedBase}
	elevatedManager := NewManager(elevatedHub, ManagerOptions{ProgressEvery: time.Hour})
	elevatedManager.Register(&funcRunner{kind: "engine-a", run: func(context.Context, DispatchSpec, EventSink) (RunOutcome, error) {
		return RunOutcome{}, errors.New("operation not permitted")
	}})
	elevatedManager.HandleDispatch(baseJob("elevated_once"))
	waitForAdapter(t, 2*time.Second, "elevated failure cleanup", func() bool {
		elevatedBase.mu.Lock()
		defer elevatedBase.mu.Unlock()
		return !elevatedManager.HasActiveDispatch("mis_test", "executor") &&
			len(elevatedBase.failed) == 1
	})
	time.Sleep(100 * time.Millisecond)
	elevatedHub.proposalMu.Lock()
	defer elevatedHub.proposalMu.Unlock()
	if len(elevatedHub.escalations) != 0 {
		t.Fatalf("elevated_once run opened another escalation: %+v", elevatedHub.escalations)
	}
}
