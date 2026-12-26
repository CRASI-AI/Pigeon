// Package archguard contains mechanical anti-bloat boundary tests for Wave 1.
// These tests parse the real Go AST and go.mod, rather than relying on comments.
package archguard

import (
	"bufio"
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"

	"pigeon/internal/protocol"
)

type parsedFile struct {
	path string
	src  []byte
	f    *ast.File
	fset *token.FileSet
}

func rootDir(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	// internal/archguard/archguard_test.go -> repository root
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func loadGoFiles(t *testing.T, root, subdir string, recursive, includeTests bool) []parsedFile {
	t.Helper()
	base := filepath.Join(root, subdir)
	var paths []string
	err := filepath.WalkDir(base, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != base && !recursive {
				return filepath.SkipDir
			}
			if path != base && (d.Name() == ".git" || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		if !includeTests && strings.HasSuffix(path, "_test.go") {
			return nil
		}
		paths = append(paths, path)
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", base, err)
	}
	sort.Strings(paths)
	out := make([]parsedFile, 0, len(paths))
	for _, path := range paths {
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		rel, _ := filepath.Rel(root, path)
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, rel, src, parser.ParseComments)
		if err != nil {
			t.Fatalf("parse %s: %v", rel, err)
		}
		out = append(out, parsedFile{path: rel, src: src, f: f, fset: fset})
	}
	return out
}

func importPath(imp *ast.ImportSpec) string {
	p, _ := strconv.Unquote(imp.Path.Value)
	return p
}

func isStdlib(path string) bool {
	first := strings.SplitN(path, "/", 2)[0]
	return !strings.Contains(first, ".")
}

// INV-1: core must not import a named Harness/model, an adapter, quota,
// telemetry, or the MCP package. This is enforced by parsing every core file
// and scanning identifiers, strings, and comments for the banned coupling set.
func TestCoreHasNoHarnessModelCoupling(t *testing.T) {
	root := rootDir(t)
	core := loadGoFiles(t, root, "internal/core", false, true)
	if len(core) < 10 {
		t.Fatalf("expected core source + tests, found only %d Go files", len(core))
	}
	forbiddenNames := regexp.MustCompile(`(?i)(^|[^a-z0-9])(neon|astra|m4|dsf|codex|agy|minimax|magpie)([^a-z0-9]|$)`)
	allowedInternal := map[string]bool{
		"pigeon/internal/protocol": true,
		"pigeon/internal/store":    true,
	}
	allowedExternal := map[string]bool{"golang.org/x/sys/unix": true}
	for _, f := range core {
		if m := forbiddenNames.Find(f.src); m != nil {
			t.Errorf("%s contains a forbidden model/Harness coupling token %q", f.path, m)
		}
		for _, imp := range f.f.Imports {
			p := importPath(imp)
			lower := strings.ToLower(p)
			if strings.Contains(lower, "mcp") || strings.Contains(lower, "adapter") ||
				strings.Contains(lower, "quota") || strings.Contains(lower, "telemetry") ||
				strings.Contains(lower, "harness") {
				t.Errorf("%s imports coupling package %q", f.path, p)
				continue
			}
			if strings.HasPrefix(p, "pigeon/") {
				if !allowedInternal[p] {
					t.Errorf("%s imports forbidden internal package %q", f.path, p)
				}
				continue
			}
			if isStdlib(p) {
				switch p {
				case "database/sql", "net", "net/http", "os/exec":
					t.Errorf("%s imports transport/storage primitive %q instead of its domain boundary", f.path, p)
				}
				continue
			}
			if !allowedExternal[p] {
				t.Errorf("%s imports unapproved external package %q", f.path, p)
			}
		}
	}
}

// Check exactly the approved direct dependency surface, and reject common
// heavyweight / cgo / duplicate SQLite / network-stack additions.
func TestDependencySurfaceIsMinimal(t *testing.T) {
	root := rootDir(t)
	b, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(bytes.NewReader(b))
	inRequire := false
	var direct, all []string
	goVersion := ""
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "go ") {
			goVersion = strings.TrimSpace(strings.TrimPrefix(line, "go "))
		}
		if strings.HasPrefix(line, "require (") {
			inRequire = true
			continue
		}
		if inRequire && line == ")" {
			inRequire = false
			continue
		}
		fields := strings.Fields(line)
		isReqLine := false
		if inRequire {
			isReqLine = true
		} else if strings.HasPrefix(line, "require ") {
			isReqLine = true
			fields = strings.Fields(strings.TrimPrefix(line, "require "))
		}
		if !isReqLine || len(fields) < 2 {
			continue
		}
		mod := strings.Trim(fields[0], "\"")
		all = append(all, mod)
		if !strings.Contains(line, "// indirect") {
			direct = append(direct, mod)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	sort.Strings(direct)
	wantDirect := []string{
		"github.com/coder/websocket",
		"github.com/modelcontextprotocol/go-sdk",
		"golang.org/x/sys",
		"modernc.org/sqlite",
	}
	if strings.Join(direct, ",") != strings.Join(wantDirect, ",") {
		t.Fatalf("direct dependencies = %v, want exactly %v", direct, wantDirect)
	}
	if goVersion == "" {
		t.Fatal("go.mod has no go directive")
	}
	if strings.HasPrefix(goVersion, "1.") {
		minor := strings.Split(goVersion, ".")[1]
		n, _ := strconv.Atoi(minor)
		if n < 24 {
			t.Fatalf("go directive %q is older than the Go 1.24+ baseline", goVersion)
		}
	}
	for _, mod := range all {
		l := strings.ToLower(mod)
		for _, bad := range []string{
			"mattn/go-sqlite3", "redis", "kafka", "quota", "harness",
			"magpie", "minimax", "codex",
		} {
			if strings.Contains(l, bad) {
				t.Errorf("go.mod includes bloat/forbidden module %q (matched %q)", mod, bad)
			}
		}
	}
	if len(all) > 40 {
		t.Fatalf("go.mod dependency closure grew to %d modules; review bloat guard", len(all))
	}
}

// Stateless MCP boundary: strict import allowlist, no SQLite/core/HTTP server,
// no os.Stdout/fmt, one loop over protocol.ToolNames, and transitive deps clear
// of store/core/sqlite.
func TestMCPIsStatelessAndDoesNotWriteLogsToStdout(t *testing.T) {
	root := rootDir(t)
	mcpFiles := loadGoFiles(t, root, "internal/mcp", false, false)
	if len(mcpFiles) == 0 {
		t.Fatal("no non-test internal/mcp Go files found")
	}
	allowedImports := map[string]bool{
		"context": true, "encoding/json": true, "log": true,
		"github.com/modelcontextprotocol/go-sdk/mcp": true,
		"pigeon/internal/protocol":                   true,
		"pigeon/internal/uds/client":                 true,
	}
	addToolCalls := 0
	for _, f := range mcpFiles {
		for _, imp := range f.f.Imports {
			p := importPath(imp)
			if !allowedImports[p] {
				t.Errorf("%s imports %q; internal/mcp has a strict stateless import allowlist", f.path, p)
			}
		}
		if bytes.Contains(f.src, []byte("os.Stdout")) || bytes.Contains(f.src, []byte("fmt.Print")) {
			t.Errorf("%s writes to stdout", f.path)
		}
		ast.Inspect(f.f, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "AddTool" {
				addToolCalls++
			}
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			// Reject package-level log.Print*; only the explicitly constructed
			// stderr logger (a variable, not identifier "log") may be used.
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == "log" && strings.HasPrefix(sel.Sel.Name, "Print") {
				t.Errorf("%s uses package-level log.%s (default logger); logs must use the stderr logger", f.path, sel.Sel.Name)
			}
			if sel.Sel.Name == "Command" || sel.Sel.Name == "Listen" || sel.Sel.Name == "Open" {
				if id, ok := sel.X.(*ast.Ident); ok && (id.Name == "exec" || id.Name == "net" || id.Name == "sql") {
					t.Errorf("%s calls %s.%s; MCP proxy must not start a Hub, listen, or open SQLite", f.path, id.Name, sel.Sel.Name)
				}
			}
			return true
		})
	}
	if addToolCalls != 1 {
		t.Fatalf("internal/mcp has %d AddTool selector sites, want exactly one loop over the 4 canonical tool names", addToolCalls)
	}
	if !bytes.Contains(mcpFiles[0].src, []byte("protocol.ToolNames")) {
		// The loop might live in a different file after refactor; check all.
		found := false
		for _, f := range mcpFiles {
			if bytes.Contains(f.src, []byte("range protocol.ToolNames")) {
				found = true
			}
		}
		if !found {
			t.Fatal("internal/mcp does not register via protocol.ToolNames")
		}
	}

	// Canonical tool list is closed: exactly the four Wave 1 tools.
	wantTools := []string{"report", "ask_human", "gate_wait", "handoff"}
	gotTools := append([]string(nil), protocol.ToolNames...)
	if strings.Join(gotTools, ",") != strings.Join(wantTools, ",") {
		t.Fatalf("canonical tools = %v, want exactly %v", gotTools, wantTools)
	}

	// Mechanical transitive dependency proof: importing internal/mcp must not
	// pull internal/core, internal/store, internal/uds server, or SQLite/database/sql.
	cmd := exec.Command("go", "list", "-deps", "./internal/mcp")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps ./internal/mcp: %v\n%s", err, out)
	}
	for _, dep := range strings.Fields(string(out)) {
		switch {
		case dep == "database/sql" || strings.HasPrefix(dep, "database/sql/"),
			dep == "pigeon/internal/core" || strings.HasPrefix(dep, "pigeon/internal/core/"),
			dep == "pigeon/internal/store" || strings.HasPrefix(dep, "pigeon/internal/store/"),
			dep == "pigeon/internal/api" || strings.HasPrefix(dep, "pigeon/internal/api/"),
			dep == "pigeon/internal/quota" || strings.HasPrefix(dep, "pigeon/internal/quota/"),
			dep == "pigeon/internal/uds",
			dep == "github.com/coder/websocket" || strings.HasPrefix(dep, "github.com/coder/websocket/"),
			dep == "modernc.org/sqlite" || strings.HasPrefix(dep, "modernc.org/sqlite/"):
			t.Errorf("internal/mcp transitively depends on stateful package %q", dep)
		}
	}
}

// Wave 2 admits exactly one TCP/WebSocket surface: internal/api. The UDS
// server may still listen only on "unix"; every other package stays
// listener-free. The API route literals must all be present.
func TestWave2NetworkBoundaryIsConfinedToAPI(t *testing.T) {
	root := rootDir(t)
	files := loadGoFiles(t, root, ".", true, false)
	routeLiterals := []string{
		"/v0/snapshot", "/v0/events", "/v0/events/ws", "/v0/artifacts/",
		"/v0/quotas", "/v0/commands", "/v0/stop", "/v0/pair/complete",
		"/v0/missions/{id}/messages",
	}
	foundRoutes := map[string]bool{}
	apiPrefix := filepath.ToSlash(filepath.Join("internal", "api")) + "/"
	for _, f := range files {
		inAPI := strings.HasPrefix(filepath.ToSlash(f.path), apiPrefix)
		for _, imp := range f.f.Imports {
			p := strings.ToLower(importPath(imp))
			if strings.Contains(p, "websocket") && !inAPI {
				t.Errorf("%s imports WebSocket package %q outside internal/api", f.path, p)
			}
		}
		ast.Inspect(f.f, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
					if id, ok := sel.X.(*ast.Ident); ok && id.Name == "net" && (sel.Sel.Name == "Listen" || sel.Sel.Name == "ListenPacket") {
						if !inAPI {
							if len(call.Args) == 0 {
								t.Errorf("%s calls net.%s without literal unix network", f.path, sel.Sel.Name)
							} else if lit, ok := call.Args[0].(*ast.BasicLit); !ok || lit.Kind != token.STRING {
								t.Errorf("%s calls net.%s with a non-literal network outside internal/api", f.path, sel.Sel.Name)
							} else if netName, _ := strconv.Unquote(lit.Value); netName != "unix" {
								t.Errorf("%s listens on %q; only internal/api may bind TCP", f.path, netName)
							}
						}
					}
					if sel.Sel.Name == "ListenAndServe" || sel.Sel.Name == "ListenAndServeTLS" {
						if !inAPI {
							t.Errorf("%s calls %s outside internal/api", f.path, sel.Sel.Name)
						}
					}
				}
			}
			if inAPI {
				if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
					s, _ := strconv.Unquote(lit.Value)
					for _, r := range routeLiterals {
						if strings.Contains(s, r) {
							foundRoutes[r] = true
						}
					}
				}
			}
			return true
		})
	}
	for _, r := range routeLiterals {
		if !foundRoutes[r] {
			t.Errorf("internal/api is missing the %q route surface", r)
		}
	}
	apiSrc := sourceOf(t, root, "internal/api")
	for _, needle := range []string{"ValidateBindAddr", "IsUnspecified", "authed", "handleWS", "handleStop", "handlePairComplete"} {
		if !strings.Contains(apiSrc, needle) {
			t.Errorf("internal/api is missing expected Wave 2 guard/selector %q", needle)
		}
	}
	mainSrc := mustReadFile(t, root, "cmd/pigeond/main.go")
	for _, needle := range []string{`"http-addr"`, `"agy-proxy"`, `"codex-sessions-dir"`, "api.ValidateBindAddr", "quota.EmptyProvider"} {
		if !strings.Contains(mainSrc, needle) {
			t.Errorf("cmd/pigeond/main.go is missing Wave 2 flag/wiring %q", needle)
		}
	}
	if !strings.Contains(mainSrc, `fs.String("http-addr", "",`) {
		t.Error("--http-addr must default to empty (HTTP/WS off by default)")
	}
	// Every /v0/* route except the one-time pair completion must be wrapped by
	// the device auth middleware.
	routeRE := regexp.MustCompile(`mux\.HandleFunc\("([^"]+)",\s*([^\n]+)\)`)
	apiServerSrc := mustReadFile(t, root, "internal/api/server.go")
	routes := routeRE.FindAllStringSubmatch(apiServerSrc, -1)
	if len(routes) < 9 {
		t.Errorf("found %d API routes, want the full Wave 2 surface", len(routes))
	}
	for _, m := range routes {
		path, handler := m[1], m[2]
		if strings.HasSuffix(path, "/v0/pair/complete") {
			if strings.Contains(handler, "authed") {
				t.Errorf("pair completion must be the only unauthenticated /v0 route")
			}
			continue
		}
		if !strings.Contains(handler, "s.authed(") {
			t.Errorf("route %q is not wrapped by the device auth middleware", path)
		}
	}
	// Wave 3a adds exactly one read-only route; it must stay inside authed.
	if !strings.Contains(apiServerSrc, `mux.HandleFunc("GET /v0/missions/{id}/messages", s.authed(s.handleMissionMessages))`) {
		t.Error("GET /v0/missions/{id}/messages must be registered inside s.authed(...)")
	}
}

func sourceOf(t *testing.T, root, relDir string) string {
	t.Helper()
	files := loadGoFiles(t, root, relDir, false, false)
	var b strings.Builder
	for _, f := range files {
		b.Write(f.src)
		b.WriteByte('\n')
	}
	return b.String()
}

func mustReadFile(t *testing.T, root, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The quota package is a read-only leaf: stdlib plus protocol only. It can
// never read the group chat, ledger, workspace or capability-token state,
// and its Provider interface stays a single Snapshot method.
func TestQuotaBoundaryIsReadOnlyAndIsolated(t *testing.T) {
	root := rootDir(t)
	files := loadGoFiles(t, root, "internal/quota", false, true)
	if len(files) == 0 {
		t.Fatal("no internal/quota files found")
	}
	providerMethods := -1
	for _, f := range files {
		for _, imp := range f.f.Imports {
			p := importPath(imp)
			if strings.HasPrefix(p, "pigeon/") {
				if p != "pigeon/internal/protocol" {
					t.Errorf("%s imports forbidden quota dependency %q", f.path, p)
				}
				continue
			}
			if !isStdlib(p) {
				t.Errorf("%s imports external package %q; quota is zero-dependency", f.path, p)
			}
			if p == "net/http" || p == "database/sql" {
				t.Errorf("%s imports network/database package %q", f.path, p)
			}
		}
		if strings.HasSuffix(f.path, "_test.go") {
			continue
		}
		ast.Inspect(f.f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.BasicLit:
				if x.Kind != token.STRING {
					return true
				}
				s, _ := strconv.Unquote(x.Value)
				low := strings.ToLower(s)
				for _, bad := range []string{"ledger", "messages", "workspace", "pigeon_token", "authorization", "capability"} {
					if strings.Contains(low, bad) {
						t.Errorf("%s has forbidden quota-side domain literal %q", f.path, s)
					}
				}
			case *ast.CallExpr:
				if sel, ok := x.Fun.(*ast.SelectorExpr); ok {
					if id, ok := sel.X.(*ast.Ident); ok && id.Name == "os" &&
						(sel.Sel.Name == "Setenv" || sel.Sel.Name == "Unsetenv") {
						t.Errorf("%s mutates the process environment (%s); proxy env must be child-scoped", f.path, sel.Sel.Name)
					}
				}
			case *ast.TypeSpec:
				if x.Name.Name != "Provider" {
					return true
				}
				it, ok := x.Type.(*ast.InterfaceType)
				if !ok || it.Methods == nil {
					return true
				}
				n := 0
				for _, field := range it.Methods.List {
					n += len(field.Names)
				}
				providerMethods = n
			}
			return true
		})
	}
	if providerMethods != 1 {
		t.Errorf("quota.Provider interface has %d methods, want exactly one Snapshot(ctx)", providerMethods)
	}
	quotaSrc := sourceOf(t, root, "internal/quota")
	for _, needle := range []string{"EmptyProvider", "QuotaStatusUnconfigured", "HTTP_PROXY", "NO_PROXY", "codex"} {
		if !strings.Contains(quotaSrc, needle) {
			t.Errorf("internal/quota source missing %q", needle)
		}
	}
}

// Repository redaction gate (architecture baseline §3.2 invariant 0). This
// scanner runs over Wave 2 code, fixtures, templates and evidence. The banned
// username is derived at runtime from the host directory rather than embedded
// in this repository.
func TestWave2RedactionGuard(t *testing.T) {
	root := rootDir(t)
	skip := map[string]bool{
		filepath.ToSlash(filepath.Join("internal", "archguard", "archguard_test.go")): true,
	}
	var files []string
	exts := map[string]bool{
		".go": true, ".md": true, ".yml": true, ".yaml": true, ".json": true, ".txt": true,
		".swift": true, ".xcconfig": true, ".pbxproj": true, ".xcscheme": true, ".plist": true,
		".xcworkspacedata": true, ".strings": true, ".entitlements": true,
	}
	for _, relDir := range []string{"cmd", "internal", "docs/templates", "docs/evidence/wave2", "docs/evidence/wave3a", "apple"} {
		base := filepath.Join(root, filepath.FromSlash(relDir))
		if _, err := os.Stat(base); os.IsNotExist(err) {
			continue
		}
		err := filepath.WalkDir(base, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				switch d.Name() {
				case ".build", "DerivedData", ".swiftpm", "xcuserdata", ".git":
					return filepath.SkipDir
				}
				return nil
			}
			if !exts[strings.ToLower(filepath.Ext(path))] {
				return nil
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			if rel == "apple/Config/LocalSigning.xcconfig" {
				out, err := exec.Command("git", "-C", root, "ls-files", "--", rel).Output()
				if err != nil {
					t.Fatalf("check whether %s is tracked: %v", rel, err)
				}
				if strings.TrimSpace(string(out)) != "" {
					t.Fatalf("redaction guard: %s is tracked by Git; the local signing overlay must remain untracked", rel)
				}
				return nil
			}
			if skip[rel] {
				return nil
			}
			files = append(files, rel)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	home, _ := os.UserHomeDir()
	username := filepath.Base(home)
	userRE := regexp.MustCompile(`(?i)(^|[^A-Za-z0-9])` + regexp.QuoteMeta(username) + `([^A-Za-z0-9]|$)`)
	homePathRE := regexp.MustCompile(`/(Users|home)/[A-Za-z0-9._-]+`)
	winPathRE := regexp.MustCompile(`[A-Za-z]:\\Users\\`)
	hwRE := regexp.MustCompile(`(?i)\b(macbook(pro|air)?|iphone|ipad|imac|macmini|mac)[0-9]{1,2},[0-9]{1,2}\b`)
	moneyRE := regexp.MustCompile(`[$¥￥€]\s?[0-9]`)
	balanceRE := regexp.MustCompile(`(?i)(余额|balance|credit)[^\n]{0,24}\b-?[0-9]+(\.[0-9]+)?\b`)
	emailRE := regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	// A hard-coded 10-character Apple Team ID is disallowed. Match only
	// team-shaped contexts (not arbitrary ten-character log hashes).
	teamIDRE := regexp.MustCompile(`(?i)\b(?:development[ _-]?team|apple[ _-]?team(?:[ _-]?id)?|team[ _-]?id)\b[ \t]*[=:]?[ \t]*["']?[A-Z0-9]{10}\b`)
	teamAssignmentRE := regexp.MustCompile(`(?m)^[ \t]*DEVELOPMENT_TEAM[ \t]*=[ \t]*([A-Z0-9]{10})[ \t]*$`)
	scanned := 0
	sawApple := false
	for _, rel := range files {
		src := mustReadFile(t, root, rel)
		scanned++
		if strings.HasPrefix(rel, "apple/") {
			sawApple = true
		}
		checks := []struct {
			name string
			re   *regexp.Regexp
		}{
			{"absolute home path", homePathRE},
			{"windows home path", winPathRE},
			{"local username", userRE},
			{"email/account handle", emailRE},
			{"hardware model code", hwRE},
			{"currency amount", moneyRE},
			{"concrete balance", balanceRE},
			{"hard-coded Apple team id", teamIDRE},
			{"non-empty DEVELOPMENT_TEAM", teamAssignmentRE},
		}
		for _, c := range checks {
			if c.re != nil && c.re.MatchString(src) {
				t.Errorf("redaction guard: %s contains %s: %q", rel, c.name, c.re.FindString(src))
			}
		}
	}
	if scanned < 20 {
		t.Fatalf("redaction guard scanned only %d files; expected the full Wave 2/3a tree", scanned)
	}
	if !sawApple {
		t.Fatal("redaction guard did not scan the apple/ client tree")
	}
}

// Wave 3a mechanical client redlines: zero third-party Swift packages, no
// push entitlement declared in this wave, neutral bundle/signing placeholders
// and an optional untracked local signing overlay.
func TestWave3aAppleBoundaries(t *testing.T) {
	root := rootDir(t)
	pkg := mustReadFile(t, root, "apple/Packages/PigeonKit/Package.swift")
	if strings.Contains(pkg, ".package(") {
		t.Error("PigeonKit must have zero third-party Swift package dependencies")
	}
	base := mustReadFile(t, root, "apple/Config/Base.xcconfig")
	for _, needle := range []string{
		"DEVELOPMENT_TEAM =", "#include? \"LocalSigning.xcconfig\"",
		"PRODUCT_BUNDLE_IDENTIFIER = com.example.pigeon.app",
	} {
		if !strings.Contains(base, needle) {
			t.Errorf("Base.xcconfig missing neutral signing placeholder %q", needle)
		}
	}
	if regexp.MustCompile(`(?m)^[ \t]*DEVELOPMENT_TEAM[ \t]*=[ \t]*\S`).MatchString(base) {
		t.Error("Base.xcconfig must leave DEVELOPMENT_TEAM empty")
	}
	ignore := mustReadFile(t, root, ".gitignore")
	for _, needle := range []string{"apple/Config/LocalSigning.xcconfig", ".build/", "DerivedData/", "*.xcuserstate"} {
		if !strings.Contains(ignore, needle) {
			t.Errorf(".gitignore missing %q", needle)
		}
	}
	// Scan text files in apple/ for a push capability declaration. Wave 3b
	// owns APNs; Wave 3a must not declare the entitlement or background modes.
	appleExts := map[string]bool{".swift": true, ".xcconfig": true, ".pbxproj": true, ".plist": true, ".entitlements": true}
	err := filepath.WalkDir(filepath.Join(root, "apple"), func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !appleExts[strings.ToLower(filepath.Ext(path))] {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		for _, needle := range []string{"aps-environment", "com.apple.developer.aps-environment", "remote-notification"} {
			if bytes.Contains(b, []byte(needle)) {
				t.Errorf("%s declares Wave 3b push surface %q", rel, needle)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pkg, "platforms:") {
		t.Error("PigeonKit Package.swift should declare Apple platform minimums")
	}
}

// Guard the hard-won local security properties: NO_PROXY pinning, no proxy use
// in UDS client, O_NOFOLLOW single-handle copy, and read-only object mode.
func TestSecurityMechanismsArePresent(t *testing.T) {
	root := rootDir(t)
	read := func(rel string) string {
		b, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	mainSrc := read("cmd/pigeond/main.go")
	if !strings.Contains(mainSrc, `noProxyValue = "localhost,127.0.0.1,::1,*.local"`) {
		t.Error("pigeond must pin the explicit NO_PROXY loopback value")
	}
	clientSrc := read("internal/uds/client/client.go")
	if !strings.Contains(clientSrc, "Proxy: nil") || strings.Contains(clientSrc, "ProxyFromEnvironment") {
		t.Error("UDS client must explicitly disable HTTP proxy lookup")
	}
	artifactSrc := read("internal/core/artifact.go")
	for _, needle := range []string{"unix.O_NOFOLLOW", "unix.Openat", "sha256.New", "io.LimitReader", "os.Rename", "tmp.Chmod(0o400)"} {
		if !strings.Contains(artifactSrc, needle) {
			t.Errorf("artifact safe-copy mechanism missing: %s", needle)
		}
	}
	// Capability tokens must not be persisted into the schema.
	schemaSrc := read("internal/store/schema.go")
	if strings.Contains(strings.ToLower(schemaSrc), "capability_token") || strings.Contains(strings.ToLower(schemaSrc), "plaintext_token") {
		t.Error("schema appears to persist plaintext capability tokens; only in-memory hashes are allowed")
	}
}
