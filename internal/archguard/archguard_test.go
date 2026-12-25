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
			"mattn/go-sqlite3", "websocket", "redis", "kafka", "quota", "harness",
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
			dep == "pigeon/internal/uds",
			dep == "modernc.org/sqlite" || strings.HasPrefix(dep, "modernc.org/sqlite/"):
			t.Errorf("internal/mcp transitively depends on stateful package %q", dep)
		}
	}
}

// Wave 1 explicitly excludes HTTP/WS dual-end APIs. The only listener may be
// the Unix-domain socket; string literals for TCP/WS endpoints and banned API
// paths must not exist.
func TestWave1HasNoTCPOrWebSocketSurface(t *testing.T) {
	root := rootDir(t)
	files := loadGoFiles(t, root, ".", true, false)
	bannedLiteralParts := []string{"/v0/snapshot", "/v0/events", "/v0/quotas", "/v0/ws"}
	for _, f := range files {
		for _, imp := range f.f.Imports {
			p := strings.ToLower(importPath(imp))
			if strings.Contains(p, "websocket") {
				t.Errorf("%s imports WebSocket package %q in Wave 1", f.path, p)
			}
		}
		ast.Inspect(f.f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if ok {
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
					if id, ok := sel.X.(*ast.Ident); ok && id.Name == "net" && (sel.Sel.Name == "Listen" || sel.Sel.Name == "ListenPacket") {
						if len(call.Args) == 0 {
							t.Errorf("%s calls net.%s without literal unix network", f.path, sel.Sel.Name)
						} else if lit, ok := call.Args[0].(*ast.BasicLit); !ok || lit.Kind != token.STRING {
							t.Errorf("%s calls net.%s with a non-literal network", f.path, sel.Sel.Name)
						} else if netName, _ := strconv.Unquote(lit.Value); netName != "unix" {
							t.Errorf("%s listens on %q; Wave 1 may only bind a Unix socket", f.path, netName)
						}
					}
					if sel.Sel.Name == "ListenAndServe" || sel.Sel.Name == "ListenAndServeTLS" {
						t.Errorf("%s calls %s; Wave 1 must not expose an HTTP listener", f.path, sel.Sel.Name)
					}
				}
			}
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				s, _ := strconv.Unquote(lit.Value)
				for _, bad := range []string{"tcp", "tcp4", "tcp6"} {
					if s == bad {
						t.Errorf("%s has TCP network literal %q in Wave 1", f.path, s)
					}
				}
				for _, part := range bannedLiteralParts {
					if strings.Contains(s, part) {
						t.Errorf("%s contains banned Wave 2/3 API path %q", f.path, s)
					}
				}
			}
			return true
		})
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
