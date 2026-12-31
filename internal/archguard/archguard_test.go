// Package archguard contains mechanical anti-bloat boundary tests for Wave 1.
// These tests parse the real Go AST and go.mod, rather than relying on comments.
package archguard

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"fmt"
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
	// The local module path has no dot in its first segment, so the old dot
	// heuristic misclassified pigeon/... imports as standard library. That
	// silently weakened every leaf-package import allowlist.
	if first == "pigeon" {
		return false
	}
	return !strings.Contains(first, ".")
}

// importAlias returns the local identifier under which an import is bound.
func importAlias(imp *ast.ImportSpec) string {
	if imp.Name != nil {
		return imp.Name.Name
	}
	p := importPath(imp)
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[i+1:]
	}
	return p
}

// syntheticGoFile parses an in-memory Go source file so negative tests can feed
// the same pure boundary checkers that guard the real tree.
func syntheticGoFile(t *testing.T, path, src string) parsedFile {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, parser.ParseComments)
	if err != nil {
		t.Fatalf("parse synthetic %s: %v", path, err)
	}
	return parsedFile{path: filepath.ToSlash(path), src: []byte(src), f: f, fset: fset}
}

func requireViolation(t *testing.T, label string, violations []string, needle string) {
	t.Helper()
	if len(violations) == 0 {
		t.Errorf("%s: expected a boundary violation, got none", label)
		return
	}
	if needle == "" {
		return
	}
	for _, v := range violations {
		if strings.Contains(v, needle) {
			return
		}
	}
	t.Errorf("%s: violations %v do not mention %q", label, violations, needle)
}

func requireNoViolations(t *testing.T, label string, violations []string) {
	t.Helper()
	for _, v := range violations {
		t.Errorf("%s: unexpected violation: %s", label, v)
	}
}

// harnessModelTokenRE is the INV-1 named-engine/model token ban for the
// engine-neutral core and store packages. It covers historical names, the four
// canonical engine IDs and every registry alias.
var harnessModelTokenRE = regexp.MustCompile(`(?i)(^|[^a-z0-9])(neon|astra|m4|dsf|codex|agy|minimax|magpie|antigravity|deepseek|dsh|mcode)([^a-z0-9]|$)`)

// checkHarnessModelTokens is the reusable INV-1 named-engine token ban shared
// by the engine-neutral core and store packages.
func checkHarnessModelTokens(files []parsedFile) []string {
	var violations []string
	for _, f := range files {
		if m := harnessModelTokenRE.Find(f.src); m != nil {
			violations = append(violations, fmt.Sprintf("%s contains a forbidden model/Harness coupling token %q", f.path, m))
		}
	}
	return violations
}

// checkCoreIsolation is the reusable INV-1 core boundary check. Core may only
// depend on protocol, store, stdlib and the approved unix helper; it must stay
// free of named engines, adapters, quota, telemetry, MCP and push transport.
func checkCoreIsolation(files []parsedFile) []string {
	violations := checkHarnessModelTokens(files)
	allowedInternal := map[string]bool{
		"pigeon/internal/protocol": true,
		"pigeon/internal/store":    true,
	}
	allowedExternal := map[string]bool{"golang.org/x/sys/unix": true}
	for _, f := range files {
		for _, imp := range f.f.Imports {
			p := importPath(imp)
			lower := strings.ToLower(p)
			if strings.Contains(lower, "mcp") || strings.Contains(lower, "adapter") ||
				strings.Contains(lower, "quota") || strings.Contains(lower, "telemetry") ||
				strings.Contains(lower, "harness") {
				violations = append(violations, fmt.Sprintf("%s imports coupling package %q", f.path, p))
				continue
			}
			if strings.HasPrefix(p, "pigeon/") {
				if !allowedInternal[p] {
					violations = append(violations, fmt.Sprintf("%s imports forbidden internal package %q", f.path, p))
				}
				continue
			}
			if isStdlib(p) {
				switch p {
				case "database/sql", "net", "net/http", "os/exec":
					violations = append(violations, fmt.Sprintf("%s imports transport/storage primitive %q instead of its domain boundary", f.path, p))
				}
				continue
			}
			if !allowedExternal[p] {
				violations = append(violations, fmt.Sprintf("%s imports unapproved external package %q", f.path, p))
			}
		}
	}
	return violations
}

// checkProtocolIsolation is the reusable protocol boundary check: the shared
// protocol package must stay pure data/parsing and engine-neutral, so it never
// imports transport or storage primitives nor the engine registry.
func checkProtocolIsolation(files []parsedFile) []string {
	var violations []string
	for _, f := range files {
		for _, imp := range f.f.Imports {
			p := importPath(imp)
			if p == "pigeon/internal/engine" {
				violations = append(violations, fmt.Sprintf("%s imports forbidden INV-1 engine package %q", f.path, p))
				continue
			}
			switch {
			case p == "net", p == "net/http", strings.HasPrefix(p, "net/http/"),
				p == "os/exec", p == "database/sql":
				violations = append(violations, fmt.Sprintf("%s imports forbidden protocol transport/storage package %q", f.path, p))
			}
		}
	}
	return violations
}

// checkObserverIsolation is the reusable read-only observer import guard. The
// observer may read provider state through core/protocol/store, the engine
// registry, SQLite and stdlib, but it must never reach executors, quota,
// telemetry, MCP, the HTTP API, APNs or raw networking.
func checkObserverIsolation(files []parsedFile) []string {
	var violations []string
	allowedInternal := map[string]bool{
		"pigeon/internal/core":     true,
		"pigeon/internal/engine":   true, // Wave 7b: engine is a zero-dependency leaf
		"pigeon/internal/protocol": true,
		"pigeon/internal/store":    true,
	}
	for _, f := range files {
		for _, imp := range f.f.Imports {
			p := importPath(imp)
			switch {
			case strings.HasPrefix(p, "pigeon/"):
				if !allowedInternal[p] {
					violations = append(violations, fmt.Sprintf("%s imports forbidden observer dependency %q", f.path, p))
				}
			case p == "net", p == "net/http", strings.HasPrefix(p, "net/http/"):
				violations = append(violations, fmt.Sprintf("%s imports forbidden observer network package %q", f.path, p))
			case p == "modernc.org/sqlite":
				// allowed: read-only observation of provider SQLite stores
			case isStdlib(p):
				// allowed: stdlib, including os/exec for zstd decompression
			default:
				violations = append(violations, fmt.Sprintf("%s imports unapproved observer external package %q", f.path, p))
			}
		}
	}
	return violations
}

const observerImmutableSQLiteDSN = "mode=ro&immutable=1"

// observerExprEnv holds the local assignments and named results of one
// function so the immutable-SQLite check can follow a DSN built from constants
// or intermediate variables.
type observerExprEnv struct {
	local        map[string][]ast.Expr
	namedResults []string
}

func buildObserverExprEnv(fd *ast.FuncDecl) *observerExprEnv {
	env := &observerExprEnv{local: map[string][]ast.Expr{}}
	if fd.Type != nil && fd.Type.Results != nil {
		for _, field := range fd.Type.Results.List {
			for _, name := range field.Names {
				env.namedResults = append(env.namedResults, name.Name)
			}
		}
	}
	if fd.Body == nil {
		return env
	}
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.AssignStmt:
			if len(x.Lhs) == len(x.Rhs) {
				for i, lhs := range x.Lhs {
					if id, ok := lhs.(*ast.Ident); ok && id.Name != "_" {
						env.local[id.Name] = append(env.local[id.Name], x.Rhs[i])
					}
				}
			}
		case *ast.DeclStmt:
			gd, ok := x.Decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.VAR {
				return true
			}
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, name := range vs.Names {
					if i < len(vs.Values) {
						env.local[name.Name] = append(env.local[name.Name], vs.Values[i])
					}
				}
			}
		}
		return true
	})
	return env
}

type observerSQLiteAnalyzer struct {
	packageDefs map[string][]ast.Expr
	funcs       map[string]*ast.FuncDecl
}

func newObserverSQLiteAnalyzer(files []parsedFile) *observerSQLiteAnalyzer {
	a := &observerSQLiteAnalyzer{
		packageDefs: map[string][]ast.Expr{},
		funcs:       map[string]*ast.FuncDecl{},
	}
	for _, f := range files {
		if strings.HasSuffix(filepath.ToSlash(f.path), "_test.go") {
			continue
		}
		for _, decl := range f.f.Decls {
			switch d := decl.(type) {
			case *ast.GenDecl:
				if d.Tok != token.CONST && d.Tok != token.VAR {
					continue
				}
				for _, spec := range d.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for i, name := range vs.Names {
						if i < len(vs.Values) {
							a.packageDefs[name.Name] = append(a.packageDefs[name.Name], vs.Values[i])
						}
					}
				}
			case *ast.FuncDecl:
				if d.Body != nil {
					a.funcs[d.Name.Name] = d
				}
			}
		}
	}
	return a
}

// exprGuaranteesImmutable reports whether a DSN expression is built from the
// immutable read-only suffix, following local variables, package constants and
// same-package helper functions. A plain path or any unresolved identifier
// fails closed.
func (a *observerSQLiteAnalyzer) exprGuaranteesImmutable(e ast.Expr, env *observerExprEnv, visiting map[string]bool) bool {
	if e == nil {
		return false
	}
	switch x := e.(type) {
	case *ast.BasicLit:
		if x.Kind != token.STRING {
			return false
		}
		s, err := strconv.Unquote(x.Value)
		return err == nil && strings.Contains(s, observerImmutableSQLiteDSN)
	case *ast.Ident:
		if x.Name == "_" {
			return false
		}
		if env != nil {
			if rhss, ok := env.local[x.Name]; ok {
				key := fmt.Sprintf("%p:%s", env, x.Name)
				if len(rhss) == 0 || visiting[key] {
					return false
				}
				visiting[key] = true
				defer delete(visiting, key)
				for _, rhs := range rhss {
					if !a.exprGuaranteesImmutable(rhs, env, visiting) {
						return false
					}
				}
				return true
			}
		}
		rhss, ok := a.packageDefs[x.Name]
		if !ok || len(rhss) == 0 {
			return false
		}
		key := "pkg:" + x.Name
		if visiting[key] {
			return false
		}
		visiting[key] = true
		defer delete(visiting, key)
		for _, rhs := range rhss {
			if !a.exprGuaranteesImmutable(rhs, env, visiting) {
				return false
			}
		}
		return true
	case *ast.ParenExpr:
		return a.exprGuaranteesImmutable(x.X, env, visiting)
	case *ast.UnaryExpr:
		return a.exprGuaranteesImmutable(x.X, env, visiting)
	case *ast.StarExpr:
		return a.exprGuaranteesImmutable(x.X, env, visiting)
	case *ast.BinaryExpr:
		return a.exprGuaranteesImmutable(x.X, env, visiting) || a.exprGuaranteesImmutable(x.Y, env, visiting)
	case *ast.CompositeLit:
		for _, elt := range x.Elts {
			if a.exprGuaranteesImmutable(elt, env, visiting) {
				return true
			}
		}
		return false
	case *ast.KeyValueExpr:
		return a.exprGuaranteesImmutable(x.Value, env, visiting)
	case *ast.SelectorExpr:
		// Method/field expressions: only the receiver can carry the suffix.
		return a.exprGuaranteesImmutable(x.X, env, visiting)
	case *ast.CallExpr:
		if id, ok := x.Fun.(*ast.Ident); ok && a.functionReturnsImmutable(id.Name, visiting) {
			return true
		}
		if a.exprGuaranteesImmutable(x.Fun, env, visiting) {
			return true
		}
		for _, arg := range x.Args {
			if a.exprGuaranteesImmutable(arg, env, visiting) {
				return true
			}
		}
		return false
	case *ast.IndexExpr:
		return a.exprGuaranteesImmutable(x.X, env, visiting)
	case *ast.SliceExpr:
		return a.exprGuaranteesImmutable(x.X, env, visiting)
	case *ast.TypeAssertExpr:
		return a.exprGuaranteesImmutable(x.X, env, visiting)
	default:
		return false
	}
}

// functionReturnsImmutable follows same-package helper calls used to build a
// DSN, so moving the DSN assembly into a helper does not weaken the guard.
func (a *observerSQLiteAnalyzer) functionReturnsImmutable(name string, visiting map[string]bool) bool {
	fd, ok := a.funcs[name]
	if !ok || fd.Body == nil {
		return false
	}
	key := "func:" + name
	if visiting[key] {
		return false
	}
	visiting[key] = true
	defer delete(visiting, key)
	env := buildObserverExprEnv(fd)
	found := false
	allReturnsSafe := true
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		if _, ok := n.(*ast.FuncLit); ok {
			return false
		}
		ret, ok := n.(*ast.ReturnStmt)
		if !ok {
			return true
		}
		found = true
		if len(ret.Results) == 0 {
			if len(env.namedResults) == 0 ||
				!a.exprGuaranteesImmutable(ast.NewIdent(env.namedResults[0]), env, visiting) {
				allReturnsSafe = false
			}
			return true
		}
		// Helpers commonly return (dsn, error); the first result is the DSN.
		// Every return path must resolve that result to the immutable suffix.
		if !a.exprGuaranteesImmutable(ret.Results[0], env, visiting) {
			allReturnsSafe = false
		}
		return true
	})
	return found && allReturnsSafe
}

// checkObserverImmutableSQLite audits every production sql.Open call in the
// aggregated observer package. Each DSN must resolve to the read-only
// mode=ro&immutable=1 suffix; any second, non-immutable open anywhere fails,
// and the guard is independent of which observer file owns the helper.
func checkObserverImmutableSQLite(files []parsedFile) []string {
	var violations []string
	analyzer := newObserverSQLiteAnalyzer(files)
	openCount := 0
	checkOpen := func(path string, call *ast.CallExpr, env *observerExprEnv) {
		driverOK := false
		if len(call.Args) >= 1 {
			if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if driver, err := strconv.Unquote(lit.Value); err == nil && driver == "sqlite" {
					driverOK = true
				}
			}
		}
		if !driverOK {
			violations = append(violations, fmt.Sprintf("%s: observer sql.Open must use the literal \"sqlite\" driver", path))
		}
		if len(call.Args) < 2 || !analyzer.exprGuaranteesImmutable(call.Args[1], env, map[string]bool{}) {
			violations = append(violations, fmt.Sprintf("%s: observer sql.Open DSN must use %s", path, observerImmutableSQLiteDSN))
		}
	}
	for _, f := range files {
		if strings.HasSuffix(filepath.ToSlash(f.path), "_test.go") {
			continue
		}
		sqlAliases := map[string]bool{}
		for _, imp := range f.f.Imports {
			if importPath(imp) != "database/sql" {
				continue
			}
			alias := importAlias(imp)
			if alias == "." {
				violations = append(violations, fmt.Sprintf("%s dot-imports database/sql; the read-only SQLite audit requires an explicit sql alias", f.path))
				continue
			}
			if alias != "_" {
				sqlAliases[alias] = true
			}
		}
		findOpens := func(node ast.Node, env *observerExprEnv) {
			if len(sqlAliases) == 0 {
				return
			}
			ast.Inspect(node, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				id, ok := sel.X.(*ast.Ident)
				if !ok || !sqlAliases[id.Name] {
					return true
				}
				if sel.Sel.Name == "OpenDB" {
					openCount++
					violations = append(violations, fmt.Sprintf("%s: observer must use sql.Open with the immutable DSN, not sql.OpenDB", f.path))
					return true
				}
				if sel.Sel.Name != "Open" {
					return true
				}
				openCount++
				checkOpen(f.path, call, env)
				return true
			})
		}
		for _, decl := range f.f.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Body != nil {
					findOpens(d.Body, buildObserverExprEnv(d))
				}
			case *ast.GenDecl:
				if d.Tok != token.VAR {
					continue
				}
				for _, spec := range d.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for _, v := range vs.Values {
						findOpens(v, &observerExprEnv{local: map[string][]ast.Expr{}})
					}
				}
			}
		}
	}
	if openCount == 0 {
		violations = append(violations, "internal/observer production has no sql.Open call to audit; the read-only SQLite guard would be vacuous")
	}
	return violations
}

const quotaHTTPClientFile = "internal/quota/http_client.go"

// checkQuotaBoundary is the reusable quota isolation guard. Quota stays a
// stdlib+protocol leaf; the bounded read-only HTTP client in
// internal/quota/http_client.go is the only place allowed to import net/http,
// and no quota file may construct a server, listen, or use raw net.
func checkQuotaBoundary(files []parsedFile) []string {
	var violations []string
	for _, f := range files {
		rel := filepath.ToSlash(f.path)
		isTest := strings.HasSuffix(rel, "_test.go")
		isHTTPClient := rel == quotaHTTPClientFile
		httpAliases := map[string]bool{}
		netAliases := map[string]bool{}
		for _, imp := range f.f.Imports {
			p := importPath(imp)
			alias := importAlias(imp)
			if strings.HasPrefix(p, "pigeon/") {
				if p != "pigeon/internal/protocol" {
					violations = append(violations, fmt.Sprintf("%s imports forbidden quota dependency %q", f.path, p))
				}
				continue
			}
			if strings.HasPrefix(p, "net/http/") {
				if !isTest {
					violations = append(violations, fmt.Sprintf("%s imports network package %q; only %s may import net/http for the bounded read-only quota client", f.path, p, quotaHTTPClientFile))
				}
				continue
			}
			switch p {
			case "net/http":
				if alias == "." {
					violations = append(violations, fmt.Sprintf("%s dot-imports net/http; quota HTTP use must stay explicitly scoped to the bounded client in %s", f.path, quotaHTTPClientFile))
				}
				httpAliases[alias] = true
				if !isHTTPClient || isTest {
					violations = append(violations, fmt.Sprintf("%s imports network package %q; only production %s may import net/http for the bounded read-only quota client", f.path, p, quotaHTTPClientFile))
				}
				continue
			case "net":
				netAliases[alias] = true
				violations = append(violations, fmt.Sprintf("%s imports raw network package %q; quota may only use the bounded HTTP client in %s", f.path, p, quotaHTTPClientFile))
				continue
			case "database/sql":
				violations = append(violations, fmt.Sprintf("%s imports network/database package %q", f.path, p))
				continue
			}
			if !isStdlib(p) {
				violations = append(violations, fmt.Sprintf("%s imports external package %q; quota is zero-dependency", f.path, p))
			}
		}
		ast.Inspect(f.f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.BasicLit:
				if isTest || x.Kind != token.STRING {
					return true
				}
				s, _ := strconv.Unquote(x.Value)
				low := strings.ToLower(s)
				for _, bad := range []string{"ledger", "messages", "workspace", "pigeon_token", "capability"} {
					if strings.Contains(low, bad) {
						violations = append(violations, fmt.Sprintf("%s has forbidden quota-side domain literal %q", f.path, s))
					}
				}
				if strings.Contains(low, "authorization") && !(isHTTPClient && s == "Authorization") {
					violations = append(violations, fmt.Sprintf("%s has forbidden quota-side domain literal %q", f.path, s))
				}
			case *ast.CallExpr:
				sel, ok := x.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if sel.Sel.Name == "ListenAndServe" || sel.Sel.Name == "ListenAndServeTLS" {
					violations = append(violations, fmt.Sprintf("%s calls %s; quota must never serve", f.path, sel.Sel.Name))
				}
				id, ok := sel.X.(*ast.Ident)
				if !ok {
					return true
				}
				if httpAliases[id.Name] && (sel.Sel.Name == "Serve" || sel.Sel.Name == "ServeTLS") {
					violations = append(violations, fmt.Sprintf("%s calls %s.%s; quota may only use a client", f.path, id.Name, sel.Sel.Name))
				}
				if id.Name == "os" && !isTest && (sel.Sel.Name == "Setenv" || sel.Sel.Name == "Unsetenv") {
					violations = append(violations, fmt.Sprintf("%s mutates the process environment (%s); proxy env must be child-scoped", f.path, sel.Sel.Name))
				}
			case *ast.SelectorExpr:
				id, ok := x.X.(*ast.Ident)
				if !ok {
					return true
				}
				if httpAliases[id.Name] && x.Sel.Name == "Server" {
					violations = append(violations, fmt.Sprintf("%s references %s.%s; quota must never construct an HTTP server", f.path, id.Name, x.Sel.Name))
				}
				if netAliases[id.Name] && (x.Sel.Name == "Listen" || x.Sel.Name == "ListenPacket") {
					violations = append(violations, fmt.Sprintf("%s references %s.%s; quota must never listen", f.path, id.Name, x.Sel.Name))
				}
			}
			return true
		})
	}
	return violations
}

// checkEngineImportIsolation is the explicit INV-1 ban: engine-neutral packages
// (production and tests) may never import the engine registry.
func checkEngineImportIsolation(files []parsedFile) []string {
	var violations []string
	for _, f := range files {
		for _, imp := range f.f.Imports {
			if p := importPath(imp); p == "pigeon/internal/engine" {
				violations = append(violations, fmt.Sprintf("%s imports forbidden INV-1 engine package %q", f.path, p))
			}
		}
	}
	return violations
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
	for _, v := range checkCoreIsolation(core) {
		t.Error(v)
	}
}

// The shared protocol package is pure data/parsing: after the Wave 7b quota
// HTTP move it must have zero transport/storage primitives and zero engine
// coupling, in production and tests.
func TestProtocolBoundaryIsPureAndEngineNeutral(t *testing.T) {
	root := rootDir(t)
	files := loadGoFiles(t, root, "internal/protocol", false, true)
	if len(files) < 2 {
		t.Fatalf("expected protocol source + tests, found only %d Go files", len(files))
	}
	for _, v := range checkProtocolIsolation(files) {
		t.Error(v)
	}
	syncSeen := false
	for _, f := range files {
		if filepath.ToSlash(f.path) != "internal/protocol/sync.go" {
			continue
		}
		syncSeen = true
		imports := 0
		for _, imp := range f.f.Imports {
			imports++
			if p := importPath(imp); p != "encoding/json" {
				t.Errorf("internal/protocol/sync.go imports %q; after the quota HTTP move it may only import encoding/json", p)
			}
		}
		if imports == 0 {
			t.Error("internal/protocol/sync.go has no imports; expected encoding/json")
		}
	}
	if !syncSeen {
		t.Fatal("internal/protocol/sync.go is missing")
	}
	protocolSrc := sourceOf(t, root, "internal/protocol")
	for _, symbol := range []string{
		"FetchQuotaJSON", "QuotaHTTPClient", "QuotaRoundTripper", "QuotaHTTPRequest",
		"QuotaHTTPResponse", "QuotaResponseWriter", "NewQuotaHTTPClient",
		"QuotaDefaultTransport", "ErrQuotaInvalidJSON", "quotaHTTPMaxBody",
	} {
		if strings.Contains(protocolSrc, symbol) {
			t.Errorf("internal/protocol still declares or references moved quota HTTP symbol %q", symbol)
		}
	}
}

// TestObserverBoundaryIsReadOnlyAndIsolated guards the external-session
// observer package as a whole rather than a fixed file path. All observer
// files must stay clear of executor/quota/telemetry/MCP/HTTP/APNs coupling,
// and every production SQLite open path must use the read-only immutable DSN.
// Moving openObservedSQLite to another observer file must not weaken or break
// this guard.
func TestObserverBoundaryIsReadOnlyAndIsolated(t *testing.T) {
	root := rootDir(t)
	files := loadGoFiles(t, root, "internal/observer", false, true)
	if len(files) < 3 {
		t.Fatalf("expected observer production + test files, found %d", len(files))
	}
	for _, v := range checkObserverIsolation(files) {
		t.Error(v)
	}
	for _, v := range checkObserverImmutableSQLite(files) {
		t.Error(v)
	}
}

// INV-1: the engine-neutral packages never import the engine registry, in
// production or tests. This is checked directly here in addition to the
// package-specific allowlists above.
func TestINV1EngineNeutralPackagesNeverImportEngine(t *testing.T) {
	root := rootDir(t)
	for _, relDir := range []string{
		"internal/core", "internal/store", "internal/protocol", "internal/mcp", "internal/apns",
	} {
		files := loadGoFiles(t, root, relDir, false, true)
		if len(files) == 0 {
			t.Fatalf("no Go files found under %s", relDir)
		}
		for _, v := range checkEngineImportIsolation(files) {
			t.Error(v)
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
			dep == "pigeon/internal/telemetry" || strings.HasPrefix(dep, "pigeon/internal/telemetry/"),
			dep == "pigeon/internal/adapter" || strings.HasPrefix(dep, "pigeon/internal/adapter/"),
			dep == "pigeon/internal/discovery" || strings.HasPrefix(dep, "pigeon/internal/discovery/"),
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
		"/v0/quotas", "/v0/telemetry", "/v0/commands", "/v0/stop", "/v0/pair/complete",
		"/v0/missions/{id}/messages", "/v0/missions/{id}/telemetry", "/v0/devices/apns",
		"/v0/workspaces/",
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
	for _, needle := range []string{"ValidateBindAddr", "IsUnspecified", "authed", "handleWS", "handleStop", "handlePairComplete", "handleDeviceAPNS", "handleWorkspaceSessions", "handleMissionTelemetry"} {
		if !strings.Contains(apiSrc, needle) {
			t.Errorf("internal/api is missing expected Wave 2 guard/selector %q", needle)
		}
	}
	mainSrc := sourceOf(t, root, "cmd/pigeond")
	for _, needle := range []string{`"http-addr"`, `"agy-proxy"`, `"codex-sessions-dir"`, "api.ValidateBindAddr", "quota.EmptyProvider"} {
		if !strings.Contains(mainSrc, needle) {
			t.Errorf("cmd/pigeond package is missing Wave 2 flag/wiring %q", needle)
		}
	}
	if !strings.Contains(mainSrc, `fs.String("http-addr", "",`) {
		t.Error("--http-addr must default to empty (HTTP/WS off by default)")
	}
	// Every /v0/* route except the one-time pair completion must be wrapped by
	// the device auth middleware.
	routeRE := regexp.MustCompile(`mux\.HandleFunc\("([^"]+)",\s*([^\n]+)\)`)
	apiServerSrc := sourceOf(t, root, "internal/api")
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
	if !strings.Contains(apiServerSrc, `mux.HandleFunc("GET /v0/workspaces/{key}/sessions", s.authed(s.handleWorkspaceSessions))`) {
		t.Error("GET /v0/workspaces/{key}/sessions must be registered inside s.authed(...)")
	}
}

func sourceOf(t *testing.T, root, relDir string) string {
	t.Helper()
	files := loadGoFiles(t, root, relDir, false, false)
	if len(files) == 0 {
		t.Fatalf("no production Go files found under %s", relDir)
	}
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

// swiftDirSource recursively aggregates every .swift file under relDir, so
// Swift invariants survive files being split or moved inside the directory.
func swiftDirSource(t *testing.T, root, relDir string) string {
	t.Helper()
	base := filepath.Join(root, filepath.FromSlash(relDir))
	var paths []string
	err := filepath.WalkDir(base, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != base && (d.Name() == ".build" || d.Name() == ".git" || d.Name() == "DerivedData") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.EqualFold(filepath.Ext(path), ".swift") {
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", base, err)
	}
	if len(paths) == 0 {
		t.Fatalf("no .swift files found under %s", relDir)
	}
	sort.Strings(paths)
	var b strings.Builder
	for _, path := range paths {
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		b.Write(src)
		b.WriteByte('\n')
	}
	return b.String()
}

// swiftViewSurfaceSource aggregates the UI files that declare/extend one of
// viewNames or whose file name contains one of fileNameTokens. It is used for
// per-view forbidden-string checks where a whole-directory aggregate would
// collide with another view's required surface (for example MissionChatView
// legitimately uses contextHealthLabel, which QuotaView must never use).
func swiftViewSurfaceSource(t *testing.T, root, relDir string, viewNames, fileNameTokens []string) string {
	t.Helper()
	base := filepath.Join(root, filepath.FromSlash(relDir))
	quoted := make([]string, 0, len(viewNames))
	for _, name := range viewNames {
		quoted = append(quoted, regexp.QuoteMeta(name))
	}
	declRE := regexp.MustCompile(`\b(?:struct|class|enum|extension)\s+(?:` + strings.Join(quoted, "|") + `)\b`)
	var paths []string
	err := filepath.WalkDir(base, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != base && (d.Name() == ".build" || d.Name() == ".git" || d.Name() == "DerivedData") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.EqualFold(filepath.Ext(path), ".swift") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		matched := false
		baseName := filepath.Base(path)
		for _, token := range fileNameTokens {
			if strings.Contains(baseName, token) {
				matched = true
				break
			}
		}
		if !matched && declRE.Match(src) {
			matched = true
		}
		if matched {
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", base, err)
	}
	if len(paths) == 0 {
		t.Fatalf("no .swift files matched the %v view surface under %s", viewNames, relDir)
	}
	sort.Strings(paths)
	var b strings.Builder
	for _, path := range paths {
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		b.Write(src)
		b.WriteByte('\n')
	}
	return b.String()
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
	for _, v := range checkQuotaBoundary(files) {
		t.Error(v)
	}
	providerMethods := -1
	for _, f := range files {
		if strings.HasSuffix(f.path, "_test.go") {
			continue
		}
		ast.Inspect(f.f, func(n ast.Node) bool {
			switch x := n.(type) {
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
	// The exact Wave 7b quota HTTP helper surface must live in
	// internal/quota/http_client.go and the client must remain a bounded GET.
	httpClientSrc := mustReadFile(t, root, quotaHTTPClientFile)
	for _, needle := range []string{
		"QuotaHTTPClient", "QuotaRoundTripper", "QuotaHTTPRequest", "QuotaHTTPResponse",
		"QuotaResponseWriter", "NewQuotaHTTPClient", "QuotaDefaultTransport",
		"ErrQuotaInvalidJSON", "FetchQuotaJSON", "quotaHTTPMaxBody",
		"http.MethodGet", "io.LimitReader",
	} {
		if !strings.Contains(httpClientSrc, needle) {
			t.Errorf("%s is missing the bounded quota HTTP client surface %q", quotaHTTPClientFile, needle)
		}
	}
}

// The telemetry package is a read-only leaf: stdlib plus protocol only. It
// can never reach quota, the group chat, the ledger or a database, and its
// only Provider method is Snapshot(ctx) called from the background refresh.
func TestTelemetryBoundaryIsReadOnlyAndIsolated(t *testing.T) {
	root := rootDir(t)
	files := loadGoFiles(t, root, "internal/telemetry", false, true)
	if len(files) == 0 {
		t.Fatal("no internal/telemetry files found")
	}
	providerMethods := -1
	for _, f := range files {
		isTest := strings.HasSuffix(f.path, "_test.go")
		for _, imp := range f.f.Imports {
			p := importPath(imp)
			if strings.HasPrefix(p, "pigeon/") {
				switch p {
				case "pigeon/internal/protocol", "pigeon/internal/engine":
				default:
					t.Errorf("%s imports forbidden telemetry dependency %q", f.path, p)
				}
				continue
			}
			if !isStdlib(p) {
				t.Errorf("%s imports external package %q; telemetry is zero-dependency", f.path, p)
			}
			switch p {
			case "net/http", "database/sql":
				t.Errorf("%s imports network/database package %q", f.path, p)
			}
		}
		if isTest {
			continue
		}
		ast.Inspect(f.f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				if sel, ok := x.Fun.(*ast.SelectorExpr); ok {
					if id, ok := sel.X.(*ast.Ident); ok && id.Name == "os" {
						switch sel.Sel.Name {
						case "Setenv", "Unsetenv", "WriteFile":
							t.Errorf("%s calls forbidden read-only telemetry boundary hook %s.%s", f.path, id.Name, sel.Sel.Name)
						}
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
					for _, name := range field.Names {
						if name.Name != "Snapshot" {
							t.Errorf("telemetry.Provider has method %q, want only Snapshot", name.Name)
						}
					}
				}
				providerMethods = n
			}
			return true
		})
	}
	if providerMethods != 1 {
		t.Errorf("telemetry.Provider interface has %d methods, want exactly one Snapshot(ctx)", providerMethods)
	}
	telemetrySrc := sourceOf(t, root, "internal/telemetry")
	for _, needle := range []string{
		"EmptyProvider", "TelemetryStatusUnconfigured", "io.LimitReader",
		`exec.CommandContext(ctx, "zstd", "-dc", path)`, "compaction/end",
		`"compactionSummary"`, "tokensBefore", "contextWindow", "io.Discard",
	} {
		if !strings.Contains(telemetrySrc, needle) {
			t.Errorf("internal/telemetry source missing %q", needle)
		}
	}
	mainSrc := sourceOf(t, root, "cmd/pigeond")
	for _, needle := range []string{
		`"agy-brain-dir"`, `"dsh-sessions-dir"`, `"mcode-sessions-dir"`,
		`"mcode-config-file"`, "buildTelemetryEntriesFromRoles",
		"Telemetry: telAgg", "telAgg.Reconfigure",
	} {
		if !strings.Contains(mainSrc, needle) {
			t.Errorf("cmd/pigeond package is missing telemetry wiring %q", needle)
		}
	}
	apiSrc := sourceOf(t, root, "internal/api")
	if !strings.Contains(apiSrc, `mux.HandleFunc("GET /v0/telemetry", s.authed(s.handleTelemetry))`) {
		t.Error("GET /v0/telemetry must be registered inside s.authed(...)")
	}
	if !strings.Contains(apiSrc, "s.telemetry.Snapshot()") {
		t.Error("GET /v0/telemetry must read the in-memory Aggregator cache")
	}
	if !strings.Contains(apiSrc, `mux.HandleFunc("GET /v0/missions/{id}/telemetry", s.authed(s.handleMissionTelemetry))`) {
		t.Error("GET /v0/missions/{id}/telemetry must be registered inside s.authed(...)")
	}
	handlerStart := strings.Index(apiSrc, "func (s *Server) handleMissionTelemetry")
	if handlerStart < 0 {
		t.Fatal("internal/api package is missing handleMissionTelemetry")
	}
	handlerSrc := apiSrc[handlerStart:]
	if next := strings.Index(handlerSrc[len("func (s *Server) handleMissionTelemetry"):], "\nfunc "); next >= 0 {
		handlerSrc = handlerSrc[:len("func (s *Server) handleMissionTelemetry")+next]
	}
	if !strings.Contains(handlerSrc, "ListMissionActiveSessions") ||
		!strings.Contains(handlerSrc, "SnapshotForSession") {
		t.Error("mission telemetry must enumerate active sessions and sample each exact native session")
	}
	if strings.Contains(handlerSrc, ".Snapshot()") {
		t.Error("mission telemetry must never fall back to the global telemetry cache")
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
	// Wave 3b admits a push entitlement ONLY in the two platform entitlement
	// files, and only the development value. No other apple/ file may declare
	// a push surface (or a background remote-notification mode).
	iosEntitlements := "apple/PigeonApp/Shared/PigeonApp-iOS.entitlements"
	macOSEntitlements := "apple/PigeonApp/Shared/PigeonApp-macOS.entitlements"
	allowedEntitlements := map[string]bool{iosEntitlements: true, macOSEntitlements: true}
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
		rel = filepath.ToSlash(rel)
		if allowedEntitlements[rel] {
			return nil
		}
		for _, needle := range []string{"aps-environment", "com.apple.developer.aps-environment", "remote-notification"} {
			if bytes.Contains(b, []byte(needle)) {
				t.Errorf("%s declares a push surface %q outside the two platform entitlements files", rel, needle)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for rel, wantKey := range map[string]string{
		iosEntitlements: "aps-environment", macOSEntitlements: "com.apple.developer.aps-environment",
	} {
		pairs := plistKeyStringPairs(t, mustReadFile(t, root, rel))
		if len(pairs) != 1 || pairs[wantKey] != "development" {
			t.Errorf("%s keys = %v, want exactly %s=development", rel, pairs, wantKey)
		}
	}
	if !strings.Contains(pkg, "platforms:") {
		t.Error("PigeonKit Package.swift should declare Apple platform minimums")
	}
}

// Guard the hard-won local security properties: NO_PROXY pinning, no proxy use
// in UDS client, O_NOFOLLOW single-handle copy, and read-only object mode.
func TestSecurityMechanismsArePresent(t *testing.T) {
	root := rootDir(t)
	mainSrc := sourceOf(t, root, "cmd/pigeond")
	if !strings.Contains(mainSrc, `noProxyValue = "localhost,127.0.0.1,::1,*.local"`) {
		t.Error("pigeond must pin the explicit NO_PROXY loopback value")
	}
	clientSrc := sourceOf(t, root, "internal/uds/client")
	if !strings.Contains(clientSrc, "Proxy: nil") || strings.Contains(clientSrc, "ProxyFromEnvironment") {
		t.Error("UDS client must explicitly disable HTTP proxy lookup")
	}
	artifactSrc := sourceOf(t, root, "internal/core")
	for _, needle := range []string{"unix.O_NOFOLLOW", "unix.Openat", "sha256.New", "io.LimitReader", "os.Rename", "tmp.Chmod(0o400)"} {
		if !strings.Contains(artifactSrc, needle) {
			t.Errorf("artifact safe-copy mechanism missing: %s", needle)
		}
	}
	// Capability tokens must not be persisted into the schema.
	schemaSrc := sourceOf(t, root, "internal/store")
	if strings.Contains(strings.ToLower(schemaSrc), "capability_token") || strings.Contains(strings.ToLower(schemaSrc), "plaintext_token") {
		t.Error("schema appears to persist plaintext capability tokens; only in-memory hashes are allowed")
	}
}

func plistKeyStringPairs(t *testing.T, src string) map[string]string {
	t.Helper()
	re := regexp.MustCompile(`(?s)<key>\s*([^<]+?)\s*</key>\s*<string>\s*([^<]*?)\s*</string>`)
	pairs := map[string]string{}
	for _, m := range re.FindAllStringSubmatch(src, -1) {
		pairs[strings.TrimSpace(m[1])] = strings.TrimSpace(m[2])
	}
	return pairs
}

// Wave 3b mechanical boundaries: only the two platform entitlement files may
// declare the aps-environment key, both set to development; the target's six
// CODE_SIGN_ENTITLEMENTS settings are exact; go.mod/go.sum stay byte-identical
// to the Wave 3a baseline; no .p8 key is committed; internal/apns remains a
// zero-dependency stdlib leaf that cannot reach SQLite/core/store.
func TestWave3bApplePushEntitlementsAndDependencyBoundaries(t *testing.T) {
	root := rootDir(t)

	// go.mod was not touched: compare both files to the Wave 3a baseline.
	baselines := map[string]string{
		"go.mod": "93fc8f5de4321f6998ee60625f86bf0adbbb127b212d6de8c579269893a34e97",
		"go.sum": "86ccf8866a82c6e17e260083f8fc3678f3e1808043bed92be8ddf3b1d84df7d9",
	}
	for rel, want := range baselines {
		b, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprintf("%x", sha256.Sum256(b)); got != want {
			t.Errorf("%s changed from the zero-new-dependency baseline (sha256 %s)", rel, got)
		}
	}

	// No `.p8` auth key may ever be stored in the repository.
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.EqualFold(filepath.Ext(path), ".p8") {
			rel, _ := filepath.Rel(root, path)
			t.Errorf("repository contains an APNs .p8 key file: %s", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// internal/apns is a stdlib-only leaf: no database/sql, core or store
	// import, directly or transitively, and it never mutates the environment
	// or reads proxy settings from it.
	apnsFiles := loadGoFiles(t, root, "internal/apns", false, true)
	if len(apnsFiles) < 2 {
		t.Fatalf("expected internal/apns production and test files, found %d", len(apnsFiles))
	}
	for _, f := range apnsFiles {
		for _, imp := range f.f.Imports {
			p := importPath(imp)
			switch p {
			case "database/sql", "pigeon/internal/core", "pigeon/internal/store":
				t.Errorf("%s imports forbidden package %q", f.path, p)
			}
			if strings.HasPrefix(p, "pigeon/") {
				t.Errorf("%s imports pigeon package %q; internal/apns must be a stdlib leaf", f.path, p)
			}
			if !isStdlib(p) {
				t.Errorf("%s imports non-stdlib package %q; internal/apns is zero-dependency", f.path, p)
			}
		}
		for _, needle := range []string{"os.Setenv", "os.Unsetenv", "ProxyFromEnvironment"} {
			if bytes.Contains(f.src, []byte(needle)) {
				t.Errorf("%s contains forbidden environment/proxy use %q", f.path, needle)
			}
		}
	}
	cmd := exec.Command("go", "list", "-deps", "./internal/apns")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps ./internal/apns: %v\n%s", err, out)
	}
	for _, dep := range strings.Fields(string(out)) {
		switch dep {
		case "database/sql", "pigeon/internal/core", "pigeon/internal/store":
			t.Errorf("internal/apns transitively depends on forbidden package %q", dep)
		}
		if strings.HasPrefix(dep, "database/sql/") ||
			strings.HasPrefix(dep, "pigeon/internal/core/") ||
			strings.HasPrefix(dep, "pigeon/internal/store/") {
			t.Errorf("internal/apns transitively depends on forbidden package %q", dep)
		}
	}
	for _, f := range loadGoFiles(t, root, "internal/core", false, true) {
		for _, imp := range f.f.Imports {
			if importPath(imp) == "pigeon/internal/apns" {
				t.Errorf("%s imports internal/apns; core must stay push-transport agnostic", f.path)
			}
		}
	}

	// The entitlement declarations are the only push surface: exact key/value,
	// no Team ID or bundle id, and exactly the three CODE_SIGN_ENTITLEMENTS
	// settings on both PigeonApp Debug and Release configurations.
	pbx := mustReadFile(t, root, "apple/PigeonApp/PigeonApp.xcodeproj/project.pbxproj")
	settings := []string{
		"\"CODE_SIGN_ENTITLEMENTS[sdk=iphoneos*]\" = Shared/PigeonApp-iOS.entitlements;",
		"\"CODE_SIGN_ENTITLEMENTS[sdk=iphonesimulator*]\" = Shared/PigeonApp-iOS.entitlements;",
		"\"CODE_SIGN_ENTITLEMENTS[sdk=macosx*]\" = Shared/PigeonApp-macOS.entitlements;",
	}
	for _, setting := range settings {
		if n := strings.Count(pbx, setting); n != 2 {
			t.Errorf("pbxproj %q count = %d, want Debug+Release once each", setting, n)
		}
	}
	lineCount := 0
	entitlementLineRE := regexp.MustCompile(`(?m)^[ \t]*"?CODE_SIGN_ENTITLEMENTS[^\n]*$`)
	for _, line := range entitlementLineRE.FindAllString(pbx, -1) {
		lineCount++
		matched := false
		for _, setting := range settings {
			if strings.TrimSpace(line) == setting {
				matched = true
			}
		}
		if !matched {
			t.Errorf("unexpected CODE_SIGN_ENTITLEMENTS line: %q", line)
		}
	}
	if lineCount != 6 {
		t.Errorf("CODE_SIGN_ENTITLEMENTS line count = %d, want 6", lineCount)
	}
	if regexp.MustCompile(`(?m)^[ \t]*DEVELOPMENT_TEAM[ \t]*=[ \t]*[^;\s]+`).MatchString(pbx) {
		t.Error("pbxproj must not carry a concrete DEVELOPMENT_TEAM")
	}
	if strings.Contains(pbx, "PRODUCT_BUNDLE_IDENTIFIER") {
		t.Error("pbxproj must not hard-code a bundle id; it stays in the neutral xcconfig")
	}

	mainSrc := sourceOf(t, root, "cmd/pigeond")
	for _, needle := range []string{
		`"apns-key-file"`, `"apns-key-id"`, `"apns-team-id"`, `"apns-topic"`,
		`"apns-env"`, `"apns-proxy"`, "SetPushEventHook", "api.sandbox.push.apple.com",
	} {
		if !strings.Contains(mainSrc, needle) && needle != "api.sandbox.push.apple.com" {
			t.Errorf("cmd/pigeond package is missing Wave 3b APNs wiring %q", needle)
		}
	}
	if !strings.Contains(sourceOf(t, root, "internal/apns"), "api.sandbox.push.apple.com") {
		t.Error("internal/apns package is missing the APNs sandbox endpoint")
	}
}

// INV-1 also covers the storage layer. Neither production code nor tests may
// introduce a named engine/model token that would pull provider policy into
// the neutral schema or DAO.
func TestStoreHasNoHarnessModelCoupling(t *testing.T) {
	root := rootDir(t)
	files := loadGoFiles(t, root, "internal/store", false, true)
	if len(files) < 4 {
		t.Fatalf("expected store source + tests, found only %d Go files", len(files))
	}
	for _, v := range checkHarnessModelTokens(files) {
		t.Error(v)
	}
}

// Wave 4b-1 discovery is an isolated read-only leaf. SQLite must be opened via
// the immutable URI and production code may not contain a write path. The
// adapter package is likewise a leaf over protocol + stdlib and must retain
// the process-group termination mechanisms.
func TestWave4b1DiscoveryAndAdapterBoundaries(t *testing.T) {
	root := rootDir(t)
	forbiddenPathTokens := []string{".gemini/", ".codex/", ".dsh/", ".minimax/"}

	discoveryFiles := loadGoFiles(t, root, "internal/discovery", false, false)
	if len(discoveryFiles) == 0 {
		t.Fatal("no non-test internal/discovery Go files found")
	}
	for _, f := range discoveryFiles {
		if bytes.Contains(f.src, []byte("os.Setenv")) || bytes.Contains(f.src, []byte("os.Unsetenv")) {
			t.Errorf("%s mutates the process environment", f.path)
		}
		if bytes.Contains(f.src, []byte("os.WriteFile")) || bytes.Contains(f.src, []byte("os.Create")) ||
			bytes.Contains(f.src, []byte("os.Remove")) || bytes.Contains(f.src, []byte("os.Rename")) ||
			bytes.Contains(f.src, []byte("os.Mkdir")) {
			t.Errorf("%s contains a filesystem write hook", f.path)
		}
		for _, imp := range f.f.Imports {
			p := importPath(imp)
			switch {
			case p == "pigeon/internal/protocol", p == "pigeon/internal/engine":
			case p == "modernc.org/sqlite":
			case isStdlib(p) && p != "net/http" && p != "os/exec":
			default:
				t.Errorf("%s imports forbidden discovery dependency %q", f.path, p)
			}
		}
		for _, forbidden := range []string{`"pigeon/internal/adapter"`, `"pigeon/internal/core"`, `"pigeon/internal/store"`, `"pigeon/internal/telemetry"`} {
			if strings.Contains(string(f.src), forbidden) {
				t.Errorf("%s contains forbidden import literal %s", f.path, forbidden)
			}
		}
		upper := strings.ToUpper(string(f.src))
		for _, writeKeyword := range []string{"INSERT INTO", "UPDATE ", "DELETE FROM", "CREATE TABLE", "DROP TABLE"} {
			if strings.Contains(upper, writeKeyword) {
				t.Errorf("%s contains SQL write keyword %q", f.path, writeKeyword)
			}
		}
	}
	discoverySrc := sourceOf(t, root, "internal/discovery")
	if !strings.Contains(discoverySrc, "mode=ro&immutable=1") {
		t.Error("internal/discovery is missing the immutable SQLite DSN literal")
	}

	adapterFiles := loadGoFiles(t, root, "internal/adapter", false, false)
	if len(adapterFiles) == 0 {
		t.Fatal("no non-test internal/adapter Go files found")
	}
	for _, f := range adapterFiles {
		for _, imp := range f.f.Imports {
			p := importPath(imp)
			if p == "pigeon/internal/protocol" || p == "pigeon/internal/engine" || isStdlib(p) {
				continue
			}
			t.Errorf("%s imports forbidden adapter dependency %q", f.path, p)
		}
		for _, needle := range []string{"os.Setenv", "os.Unsetenv", "ProxyFromEnvironment"} {
			if bytes.Contains(f.src, []byte(needle)) {
				t.Errorf("%s contains forbidden environment hook %q", f.path, needle)
			}
		}
		for _, badPath := range forbiddenPathTokens {
			if bytes.Contains(f.src, []byte(badPath)) {
				t.Errorf("%s references a Harness global config path %q", f.path, badPath)
			}
		}
	}
	adapterSrc := sourceOf(t, root, "internal/adapter")
	for _, needle := range []string{
		"Setpgid: true", "syscall.Kill(-p.pid, syscall.SIGTERM)", "syscall.Kill(-p.pid, syscall.SIGKILL)",
		"killGrace", "5 * time.Second", "noProxyValue", "NO_PROXY",
	} {
		if !strings.Contains(adapterSrc, needle) {
			t.Errorf("internal/adapter is missing required isolation mechanism %q", needle)
		}
	}
	if strings.Contains(adapterSrc, `"pigeon/internal/core"`) || strings.Contains(adapterSrc, `"pigeon/internal/store"`) {
		t.Error("internal/adapter must reach the Hub only through its structural interface")
	}

	mainSrc := sourceOf(t, root, "cmd/pigeond")
	for _, needle := range []string{
		`"codex-bin"`, `"agy-bin"`, `"dsh-bin"`, `"mcode-bin"`, "adapter.NewManager",
		"adapter.NewCodexRunner", "adapter.NewAgyRunner", "adapter.NewDSHRunner",
		"adapter.NewMCodeRunner", "discovery.NewScanner", "runnerManager.Attach()", "Discovery: scanner",
	} {
		if !strings.Contains(mainSrc, needle) {
			t.Errorf("cmd/pigeond package is missing Wave 4b-1 wiring %q", needle)
		}
	}
	// Wave 4b-1.5 restores one narrow process-level loopback fallback in
	// main(): exactly the two NO_PROXY pins and nothing else. Children and
	// transports still own their isolated environment / Proxy function.
	mainStart := strings.Index(mainSrc, "func main() {")
	mainEnd := len(mainSrc)
	if mainStart >= 0 {
		if next := strings.Index(mainSrc[mainStart:], "\nfunc "); next >= 0 {
			mainEnd = mainStart + next
		}
	}
	for _, needle := range []string{
		`_ = os.Setenv("NO_PROXY", noProxyValue)`,
		`_ = os.Setenv("no_proxy", noProxyValue)`,
	} {
		if strings.Count(mainSrc, needle) != 1 {
			t.Errorf("cmd/pigeond package must contain exactly one %q", needle)
		}
		at := strings.Index(mainSrc, needle)
		if mainStart < 0 || at < mainStart || at > mainEnd {
			t.Errorf("cmd/pigeond package NO_PROXY pin %q must live inside main()", needle)
		}
	}
	if strings.Count(mainSrc, "os.Setenv(") != 2 || strings.Contains(mainSrc, "os.Unsetenv") {
		t.Error("cmd/pigeond package may only restore the two process-level NO_PROXY pins")
	}
	apiSrc := sourceOf(t, root, "internal/api")
	if !strings.Contains(apiSrc, `mux.HandleFunc("GET /v0/workspaces/{key}/sessions", s.authed(s.handleWorkspaceSessions))`) {
		t.Error("workspace sessions route is not inside s.authed")
	}
	if !strings.Contains(apiSrc, "SnapshotForSession") {
		t.Error("workspace telemetry scope must use the optional session-level telemetry helper")
	}
}

// Wave 4b-1.5 keeps the two telemetry dimensions apart: the global page is
// cloud subscription quota only, while each mission chat binds every active
// seat capsule to that mission's exact active-session telemetry.
func TestWave4b15MissionTelemetryDimensions(t *testing.T) {
	root := rootDir(t)
	const uiDir = "apple/Packages/PigeonKit/Sources/PigeonKit/UI"
	// Per-view checks are scoped to each view surface (declaration/extension or
	// view-family file name) rather than the whole UI directory, so another UI
	// file cannot mask a lost positive needle or hide a forbidden string. The
	// surfaces still aggregate multiple files, so Wave 7d splits keep working.
	quotaSurfaceSrc := swiftViewSurfaceSource(t, root, uiDir, []string{"QuotaView", "QuotaSlotCard"}, []string{"Quota"})
	rootSurfaceSrc := swiftViewSurfaceSource(t, root, uiDir, []string{"PigeonRootView"}, []string{"PigeonRoot"})
	chatSurfaceSrc := swiftViewSurfaceSource(
		t, root, uiDir,
		[]string{"MissionChatView", "MessageRow", "MissionSessionContextPopover"},
		[]string{"MissionChat", "MessageRow"},
	)
	for _, needle := range []string{
		`.navigationTitle("全局额度")`,
		`Text("云端订阅额度暂未开放")`,
		"store.quotas",
	} {
		if !strings.Contains(quotaSurfaceSrc, needle) {
			t.Errorf("QuotaView is missing the pure global quota surface %q", needle)
		}
	}
	for _, forbidden := range []string{
		"本地上下文与用量", "refreshTelemetry", "store.telemetry", "contextHealthLabel", "compactionSummary",
	} {
		if strings.Contains(quotaSurfaceSrc, forbidden) {
			t.Errorf("QuotaView still mixes local session telemetry %q into the global page", forbidden)
		}
	}
	if !strings.Contains(rootSurfaceSrc, `Label("全局额度", systemImage: "gauge.with.needle")`) {
		t.Error("macOS sidebar must restore the 全局额度 entry")
	}

	for _, needle := range []string{
		"refreshMissionTelemetry(missionID:",
		"missionTelemetry(missionID:",
		"当前会话上下文健康度",
		"暂未采集到该会话的本地上下文日志",
		`压\(telemetry.compactionCount)`,
		`显式压缩 \(telemetry.compactionCount) 次`,
		"contextHealthLabel",
		".popover(",
	} {
		if !strings.Contains(chatSurfaceSrc, needle) {
			t.Errorf("MissionChatView is missing per-session telemetry UI %q", needle)
		}
	}
	for _, forbidden := range []string{
		"refreshWorkspaceTelemetry", "workspaceTelemetryByKey", "store.telemetry(for:",
	} {
		if strings.Contains(chatSurfaceSrc, forbidden) {
			t.Errorf("MissionChatView still reads global/workspace telemetry %q", forbidden)
		}
	}

	transportSrc := swiftDirSource(t, root, "apple/Packages/PigeonKit/Sources/PigeonKit/Transport")
	for _, needle := range []string{
		"func missionTelemetry(missionID: String) async throws -> MissionTelemetryList",
		`"/v0/missions/\(escape(missionID))/telemetry"`,
	} {
		if !strings.Contains(transportSrc, needle) {
			t.Errorf("PigeonHTTPTransport is missing the mission telemetry read %q", needle)
		}
	}
	storeSrc := swiftDirSource(t, root, "apple/Packages/PigeonKit/Sources/PigeonKit/State")
	for _, needle := range []string{
		"@Published public private(set) var missionTelemetryByMission: [String: [SessionTelemetry]] = [:]",
		"public func refreshMissionTelemetry(missionID: String) async",
		"public func missionTelemetry(missionID: String, slot: String) -> SessionTelemetry?",
		"missionTelemetryByMission.removeValue(forKey: deletedID)",
	} {
		if !strings.Contains(storeSrc, needle) {
			t.Errorf("PigeonStore is missing the mission telemetry cache surface %q", needle)
		}
	}
	modelsSrc := swiftDirSource(t, root, "apple/Packages/PigeonKit/Sources/PigeonKit/Models")
	for _, needle := range []string{
		"public struct MissionTelemetryList", `case sessionID = "session_id"`,
	} {
		if !strings.Contains(modelsSrc, needle) {
			t.Errorf("PigeonModels is missing the mission telemetry model %q", needle)
		}
	}
}

func importFixture(t *testing.T, relPath, pkg, importPath string) parsedFile {
	t.Helper()
	return syntheticGoFile(t, relPath, fmt.Sprintf("package %s\n\nimport _ %q\n", pkg, importPath))
}

// isStdlib must not treat the local module path as standard library: the old
// dot heuristic silently allowed pigeon/... imports through leaf allowlists.
func TestIsStdlibClassification(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{"fmt", true},
		{"encoding/json", true},
		{"net/http", true},
		{"database/sql", true},
		{"pigeon", false},
		{"pigeon/internal/adapter", false},
		{"pigeon/internal/engine", false},
		{"golang.org/x/sys/unix", false},
		{"github.com/coder/websocket", false},
		{"modernc.org/sqlite", false},
	}
	for _, c := range cases {
		if got := isStdlib(c.path); got != c.want {
			t.Errorf("isStdlib(%q) = %v, want %v", c.path, got, c.want)
		}
	}
}

// Negative fixtures feed synthetic ASTs to the exact helpers used by the real
// guards, proving each forbidden dependency is actually rejected.
func TestCoreAndProtocolBoundaryCheckersRejectViolations(t *testing.T) {
	for _, c := range []struct {
		name       string
		importPath string
	}{
		{"net/http", "net/http"},
		{"adapter", "pigeon/internal/adapter"},
		{"engine", "pigeon/internal/engine"},
	} {
		files := []parsedFile{importFixture(t, "internal/core/fixture.go", "core", c.importPath)}
		requireViolation(t, "core imports "+c.name, checkCoreIsolation(files), c.importPath)
	}
	for _, p := range []string{"net/http", "net", "os/exec", "database/sql", "pigeon/internal/engine"} {
		files := []parsedFile{importFixture(t, "internal/protocol/fixture.go", "protocol", p)}
		requireViolation(t, "protocol imports "+p, checkProtocolIsolation(files), p)
	}
	// The extended named-engine token ban must catch canonical IDs and aliases.
	for _, token := range []string{"deepseek", "dsh", "mcode", "antigravity"} {
		fixture := syntheticGoFile(t, "internal/core/fixture.go", "package core\n\nvar engineName = \""+token+"\"\n")
		requireViolation(t, "core token "+token, checkHarnessModelTokens([]parsedFile{fixture}), token)
	}
}

func TestObserverBoundaryCheckersRejectViolations(t *testing.T) {
	forced := []string{
		"pigeon/internal/adapter", "pigeon/internal/quota", "pigeon/internal/telemetry",
		"pigeon/internal/mcp", "pigeon/internal/api", "pigeon/internal/apns",
		"net/http", "net",
	}
	for _, p := range forced {
		files := []parsedFile{importFixture(t, "internal/observer/fixture.go", "observer", p)}
		requireViolation(t, "observer imports "+p, checkObserverIsolation(files), p)
	}
	allowed := syntheticGoFile(t, "internal/observer/fixture.go", `package observer

import (
	_ "modernc.org/sqlite"
	_ "net/url"
	_ "os/exec"
	_ "pigeon/internal/core"
	_ "pigeon/internal/engine"
	_ "pigeon/internal/protocol"
	_ "pigeon/internal/store"
)
`)
	requireNoViolations(t, "observer allowed imports", checkObserverIsolation([]parsedFile{allowed}))
}

func TestObserverImmutableSQLiteCheckerRejectsViolations(t *testing.T) {
	// The immutable helper lives in one file and uses a package constant; moving
	// it to another observer file must not break the aggregated check.
	immutableConst := syntheticGoFile(t, "internal/observer/providers.go", `package observer

const observedSQLiteSuffix = "mode=ro&immutable=1"
`)
	immutableOpen := syntheticGoFile(t, "internal/observer/sqlite_open.go", `package observer

import (
	"database/sql"
	"net/url"
	"path/filepath"

	_ "modernc.org/sqlite"
)

func openObservedSQLite(path string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	dsn := (&url.URL{
		Scheme: "file", Path: filepath.ToSlash(abs), RawQuery: observedSQLiteSuffix,
	}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	return db, nil
}
`)
	requireNoViolations(t, "moved immutable open", checkObserverImmutableSQLite([]parsedFile{immutableConst, immutableOpen}))

	// Writable opens in observer tests are fixture setup; only production is
	// audited for immutable read-only DSNs.
	writableTestOpen := syntheticGoFile(t, "internal/observer/observer_test.go", `package observer

import "database/sql"

func openTestDB(path string) (*sql.DB, error) { return sql.Open("sqlite", path) }
`)
	requireNoViolations(t, "observer test writable open", checkObserverImmutableSQLite([]parsedFile{immutableConst, immutableOpen, writableTestOpen}))

	// Wave 7c may extract the DSN assembly into a same-package helper; that must
	// still resolve to the immutable suffix.
	helperProviders := syntheticGoFile(t, "internal/observer/providers.go", `package observer

import (
	"net/url"
	"path/filepath"
)

const observedSQLiteSuffix = "mode=ro&immutable=1"

func observedSQLiteDSN(abs string) string {
	return (&url.URL{Scheme: "file", Path: filepath.ToSlash(abs), RawQuery: observedSQLiteSuffix}).String()
}
`)
	helperOpen := syntheticGoFile(t, "internal/observer/sqlite_open.go", `package observer

import "database/sql"

func openObservedSQLite(path string) (*sql.DB, error) {
	return sql.Open("sqlite", observedSQLiteDSN(path))
}
`)
	requireNoViolations(t, "helper-built immutable DSN", checkObserverImmutableSQLite([]parsedFile{helperProviders, helperOpen}))

	for _, c := range []struct {
		name string
		src  string
	}{
		{"plain path", `package observer

import "database/sql"

func openObservedSQLite(path string) (*sql.DB, error) { return sql.Open("sqlite", path) }
`},
		{"file uri without immutable", `package observer

import "database/sql"

func openObservedSQLite(path string) (*sql.DB, error) {
	return sql.Open("sqlite", "file:"+path+"?mode=ro")
}
`},
	} {
		files := []parsedFile{syntheticGoFile(t, "internal/observer/providers.go", c.src)}
		requireViolation(t, "non-immutable "+c.name, checkObserverImmutableSQLite(files), observerImmutableSQLiteDSN)
	}

	// A second, non-immutable sql.Open anywhere in the production package fails
	// even while the original immutable helper remains present.
	extraBadOpen := syntheticGoFile(t, "internal/observer/extra.go", `package observer

import "database/sql"

func openAnother(path string) (*sql.DB, error) { return sql.Open("sqlite", path) }
`)
	requireViolation(t, "second non-immutable open", checkObserverImmutableSQLite([]parsedFile{immutableConst, immutableOpen, extraBadOpen}), "extra.go")

	mixedReturnHelper := syntheticGoFile(t, "internal/observer/providers.go", `package observer

import (
	"net/url"
	"path/filepath"
)

const observedSQLiteSuffix = "mode=ro&immutable=1"

func observedSQLiteDSN(abs string, safe bool) string {
	if safe {
		return (&url.URL{Scheme: "file", Path: filepath.ToSlash(abs), RawQuery: observedSQLiteSuffix}).String()
	}
	return "file:" + abs + "?mode=ro"
}
`)
	mixedOpen := syntheticGoFile(t, "internal/observer/sqlite_open.go", `package observer

import "database/sql"

func openObservedSQLite(path string) (*sql.DB, error) {
	return sql.Open("sqlite", observedSQLiteDSN(path, true))
}
`)
	requireViolation(t, "mixed-return immutable helper", checkObserverImmutableSQLite([]parsedFile{mixedReturnHelper, mixedOpen}), "mode=ro&immutable=1")

	openDB := syntheticGoFile(t, "internal/observer/sqlite_open.go", `package observer

import (
	"database/sql"
	"database/sql/driver"
)

func openWithConnector(c driver.Connector) *sql.DB { return sql.OpenDB(c) }
`)
	requireViolation(t, "sql.OpenDB", checkObserverImmutableSQLite([]parsedFile{openDB}), "OpenDB")

	dotImport := syntheticGoFile(t, "internal/observer/sqlite_open.go", `package observer

import . "database/sql"

func openObservedSQLite(path string) (*DB, error) { return Open("sqlite", path) }
`)
	requireViolation(t, "dot-imported database/sql", checkObserverImmutableSQLite([]parsedFile{dotImport}), "dot-imports database/sql")

	// The guard must not pass vacuously if the production SQLite open disappears.
	requireViolation(t, "no production sql.Open", checkObserverImmutableSQLite([]parsedFile{immutableConst}), "no sql.Open")
}

func TestQuotaBoundaryCheckerRejectsViolations(t *testing.T) {
	allowedClient := syntheticGoFile(t, quotaHTTPClientFile, `package quota

import (
	"context"
	"io"
	"net/http"
)

func fetch(ctx context.Context, endpoint, bearer string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.ReadAll(io.LimitReader(resp.Body, 16))
	return nil
}
`)
	requireNoViolations(t, "bounded quota HTTP client", checkQuotaBoundary([]parsedFile{allowedClient}))

	for _, c := range []struct {
		name   string
		path   string
		src    string
		needle string
	}{
		{"authorization header outside client", "internal/quota/deepseek.go", `package quota

const header = "Authorization"
`, "Authorization"},
		{"domain literal in client", quotaHTTPClientFile, `package quota

const leak = "pigeon_token"
`, "pigeon_token"},
		{"engine dependency", "internal/quota/deepseek.go", `package quota

import _ "pigeon/internal/engine"
`, "pigeon/internal/engine"},
		{"net/http outside client", "internal/quota/deepseek.go", `package quota

import _ "net/http"
`, "net/http"},
		{"net/http subpackage in production", "internal/quota/deepseek.go", `package quota

import _ "net/http/httptest"
`, "net/http/httptest"},
		{"net/http in tests", "internal/quota/quota_test.go", `package quota

import _ "net/http"
`, "net/http"},
		{"raw net import", "internal/quota/agy.go", `package quota

import _ "net"
`, "net"},
		{"http.Server", quotaHTTPClientFile, `package quota

import "net/http"

var _ = http.Server{}
`, "http.Server"},
		{"dot-imported net/http", quotaHTTPClientFile, `package quota

import . "net/http"

func client() *Client { return &Client{} }
`, "dot-imports net/http"},
		{"http.ListenAndServe", quotaHTTPClientFile, `package quota

import "net/http"

func serve() { _ = http.ListenAndServe(":0", nil) }
`, "ListenAndServe"},
		{"http.ListenAndServeTLS", quotaHTTPClientFile, `package quota

import "net/http"

func serveTLS() { http.ListenAndServeTLS(":0", "", "", nil) }
`, "ListenAndServeTLS"},
		{"server method ListenAndServe", quotaHTTPClientFile, `package quota

import "net/http"

func serveMethod(s *http.Server) error { return s.ListenAndServe() }
`, "ListenAndServe"},
		{"net.Listen", "internal/quota/agy.go", `package quota

import "net"

func listen() { _, _ = net.Listen("tcp", "127.0.0.1:0") }
`, "net.Listen"},
		{"net.ListenPacket", "internal/quota/agy.go", `package quota

import "net"

func listenPacket() { _, _ = net.ListenPacket("udp", "127.0.0.1:0") }
`, "net.ListenPacket"},
	} {
		files := []parsedFile{syntheticGoFile(t, c.path, c.src)}
		requireViolation(t, c.name, checkQuotaBoundary(files), c.needle)
	}
}

func TestINV1EngineImportCheckerRejectsAllNeutralPackages(t *testing.T) {
	for _, relDir := range []string{
		"internal/core", "internal/store", "internal/protocol", "internal/mcp", "internal/apns",
	} {
		fixture := importFixture(t, relDir+"/fixture.go", "fixture", "pigeon/internal/engine")
		requireViolation(t, relDir+" engine import", checkEngineImportIsolation([]parsedFile{fixture}), "pigeon/internal/engine")
	}
}
