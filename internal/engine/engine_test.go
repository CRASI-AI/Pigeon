package engine_test

import (
	"go/build"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"pigeon/internal/engine"
)

// expectedMatrix is the frozen Wave 7b contract matrix. Go and Swift must stay
// field-for-field identical to this table.
func expectedMatrix() []engine.Spec {
	return []engine.Spec{
		{
			ID:                 "agy",
			Aliases:            []string{"antigravity"},
			DisplayName:        "Antigravity",
			ToolName:           "Antigravity CLI",
			HintKeys:           []string{"agy", "antigravity"},
			CanExecute:         true,
			CanQuota:           true,
			CanTelemetry:       true,
			CanDiscover:        true,
			CanObserve:         true,
			SupportsModel:      true,
			SupportsEffort:     true,
			SupportsImages:     true,
			SupportsResume:     true,
			SupportsStreamJSON: true,
			SupportsAddDir:     true,
		},
		{
			ID:                 "codex",
			Aliases:            nil,
			DisplayName:        "Codex",
			ToolName:           "Codex CLI",
			HintKeys:           []string{"codex"},
			CanExecute:         true,
			CanQuota:           true,
			CanTelemetry:       true,
			CanDiscover:        true,
			CanObserve:         true,
			SupportsModel:      true,
			SupportsEffort:     true,
			SupportsImages:     true,
			SupportsResume:     true,
			SupportsStreamJSON: true,
			SupportsAddDir:     true,
		},
		{
			ID:                 "dsh",
			Aliases:            []string{"dsf", "deepseek", "deepseek-flash"},
			DisplayName:        "DSF",
			ToolName:           "DSF (dsh)",
			HintKeys:           []string{"dsh", "dsf", "deepseek", "deepseek-flash"},
			CanExecute:         true,
			CanQuota:           true,
			CanTelemetry:       true,
			CanDiscover:        true,
			CanObserve:         true,
			SupportsModel:      false,
			SupportsEffort:     false,
			SupportsImages:     true,
			SupportsResume:     true,
			SupportsStreamJSON: true,
			SupportsAddDir:     true,
		},
		{
			ID:                 "mcode",
			Aliases:            []string{"m4", "minimax", "minimax-code"},
			DisplayName:        "MiniMax",
			ToolName:           "MiniMax (mcode)",
			HintKeys:           []string{"mcode", "m4", "minimax", "minimax-code"},
			CanExecute:         true,
			CanQuota:           true,
			CanTelemetry:       true,
			CanDiscover:        true,
			CanObserve:         true,
			SupportsModel:      true,
			SupportsEffort:     true,
			SupportsImages:     true,
			SupportsResume:     true,
			SupportsStreamJSON: true,
			SupportsAddDir:     false,
		},
	}
}

func specsByID(t *testing.T) map[string]engine.Spec {
	t.Helper()
	byID := make(map[string]engine.Spec)
	for _, spec := range expectedMatrix() {
		byID[spec.ID] = spec
	}
	return byID
}

func TestCanonicalEngineMatrix(t *testing.T) {
	all := engine.All()
	want := expectedMatrix()
	if len(all) != 4 {
		t.Fatalf("All() returned %d specs, want 4", len(all))
	}
	wantOrder := []string{"agy", "codex", "dsh", "mcode"}
	for i, id := range wantOrder {
		if all[i].ID != id {
			t.Fatalf("All()[%d].ID = %q, want %q (order %v)", i, all[i].ID, id, wantOrder)
		}
	}
	if !reflect.DeepEqual(all, want) {
		for i := range want {
			if !reflect.DeepEqual(all[i], want[i]) {
				t.Errorf("spec[%d] mismatch:\n got %#v\nwant %#v", i, all[i], want[i])
			}
		}
		t.FailNow()
	}
	// The four engines are the only canonical IDs and all capability gates
	// stay on for every one of them.
	for _, spec := range all {
		if !spec.CanExecute || !spec.CanQuota || !spec.CanTelemetry ||
			!spec.CanDiscover || !spec.CanObserve {
			t.Errorf("%s capability gates = %+v, want all true", spec.ID, spec)
		}
	}
}

func TestNormalizeAndLookupAliasesCaseAndWhitespace(t *testing.T) {
	byID := specsByID(t)
	cases := []struct {
		raw       string
		wantNorm  string
		wantKnown bool
	}{
		{"agy", "agy", true},
		{"codex", "codex", true},
		{"dsh", "dsh", true},
		{"mcode", "mcode", true},
		{"antigravity", "agy", true},
		{"dsf", "dsh", true},
		{"deepseek", "dsh", true},
		{"deepseek-flash", "dsh", true},
		{"m4", "mcode", true},
		{"minimax", "mcode", true},
		{"minimax-code", "mcode", true},
		{"  agY  ", "agy", true},
		{"ANTIGRAVITY", "agy", true},
		{"\tCodex\n", "codex", true},
		{" DeepSeek ", "dsh", true},
		{" DeepSeek-Flash ", "dsh", true},
		{"M4", "mcode", true},
		{" MiniMax ", "mcode", true},
		{" MiniMax-Code ", "mcode", true},
		{"DSF", "dsh", true},
		{"", "", false},
		{"   ", "", false},
		{"unknown-engine", "unknown-engine", false},
		{"  DeepSeek-Coder  ", "deepseek-coder", false},
		{"  GPT-4  ", "gpt-4", false},
	}
	for _, tc := range cases {
		t.Run("raw="+tc.raw, func(t *testing.T) {
			if got := engine.Normalize(tc.raw); got != tc.wantNorm {
				t.Errorf("Normalize(%q) = %q, want %q", tc.raw, got, tc.wantNorm)
			}
			spec, ok := engine.Lookup(tc.raw)
			if ok != tc.wantKnown {
				t.Fatalf("Lookup(%q) ok = %v, want %v", tc.raw, ok, tc.wantKnown)
			}
			if !tc.wantKnown {
				if !reflect.DeepEqual(spec, engine.Spec{}) {
					t.Errorf("Lookup(%q) unknown spec = %#v, want zero Spec", tc.raw, spec)
				}
				return
			}
			if want := byID[tc.wantNorm]; !reflect.DeepEqual(spec, want) {
				t.Errorf("Lookup(%q) = %#v, want %#v", tc.raw, spec, want)
			}
		})
	}
}

func TestLookupUnknownHasZeroCapabilityMatrix(t *testing.T) {
	for _, raw := range []string{"", "   ", "unknown", "minimax2", "dsh2"} {
		spec, ok := engine.Lookup(raw)
		if ok {
			t.Fatalf("Lookup(%q) unexpectedly known: %+v", raw, spec)
		}
		if spec.ID != "" || spec.DisplayName != "" || spec.ToolName != "" ||
			len(spec.Aliases) != 0 || len(spec.HintKeys) != 0 {
			t.Errorf("Lookup(%q) unknown metadata is not zero: %+v", raw, spec)
		}
		if spec.CanExecute || spec.CanQuota || spec.CanTelemetry ||
			spec.CanDiscover || spec.CanObserve || spec.SupportsModel ||
			spec.SupportsEffort || spec.SupportsImages || spec.SupportsResume ||
			spec.SupportsStreamJSON || spec.SupportsAddDir {
			t.Errorf("Lookup(%q) unknown capability boolean is true: %+v", raw, spec)
		}
	}
}

func TestAllAndLookupReturnDefensiveCopies(t *testing.T) {
	want := expectedMatrix()
	first := engine.All()
	if len(first) != 4 {
		t.Fatalf("All() returned %d specs, want 4", len(first))
	}
	if len(first[0].Aliases) == 0 || len(first[0].HintKeys) == 0 {
		t.Fatalf("first spec has no alias/hint slices to mutate: %+v", first[0])
	}
	first[0].ID = "mutated"
	first[0].DisplayName = "Mutated"
	first[0].Aliases[0] = "mutated"
	first[0].HintKeys[0] = "mutated"
	first[0].SupportsAddDir = false
	first[1].DisplayName = "Mutated"
	first = append(first[:0], engine.Spec{ID: "replacement"})

	second := engine.All()
	if !reflect.DeepEqual(second, want) {
		t.Fatalf("All() registry mutated by caller:\n got %#v\nwant %#v", second, want)
	}

	spec, ok := engine.Lookup("agy")
	if !ok {
		t.Fatal("Lookup(agy) not found")
	}
	spec.ID = "mutated"
	spec.Aliases[0] = "mutated"
	spec.HintKeys[0] = "mutated"
	again, ok := engine.Lookup("agy")
	if !ok || !reflect.DeepEqual(again, want[0]) {
		t.Fatalf("Lookup(agy) registry mutated by caller: %#v", again)
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Dir(filepath.Dir(filepath.Dir(file)))
}

func parseGoImports(t *testing.T, path string) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	imports := make([]string, 0, len(file.Imports))
	for _, spec := range file.Imports {
		imports = append(imports, strings.Trim(spec.Path.Value, `"`))
	}
	return imports
}

func TestEngineLeafImportsStdlibOnly(t *testing.T) {
	engineDir := filepath.Join(repoRoot(t), "internal", "engine")
	entries, err := os.ReadDir(engineDir)
	if err != nil {
		t.Fatalf("read engine dir: %v", err)
	}
	scanned := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") ||
			strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		scanned++
		path := filepath.Join(engineDir, entry.Name())
		for _, imported := range parseGoImports(t, path) {
			if imported == "C" {
				t.Errorf("%s imports cgo package C; engine must be pure Go", entry.Name())
				continue
			}
			if imported == "pigeon" || strings.HasPrefix(imported, "pigeon/") {
				t.Errorf("%s imports pigeon package %q; engine must be a zero-dependency leaf", entry.Name(), imported)
				continue
			}
			pkg, err := build.Default.Import(imported, engineDir, build.FindOnly)
			if err != nil || !pkg.Goroot {
				t.Errorf("%s imports non-stdlib package %q (err=%v, goroot=%v)", entry.Name(), imported, err, pkg != nil && pkg.Goroot)
			}
		}
	}
	if scanned == 0 {
		t.Fatal("no non-test Go files found in internal/engine")
	}
}

func TestCoreAndStoreDoNotImportEngine(t *testing.T) {
	root := repoRoot(t)
	for _, dir := range []string{"core", "store"} {
		base := filepath.Join(root, "internal", dir)
		scanned := 0
		err := filepath.WalkDir(base, func(path string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() || !strings.HasSuffix(path, ".go") {
				return nil
			}
			scanned++
			for _, imported := range parseGoImports(t, path) {
				if imported == "pigeon/internal/engine" || strings.HasPrefix(imported, "pigeon/internal/engine/") {
					rel, _ := filepath.Rel(root, path)
					t.Errorf("%s imports %q; internal/%s must not depend on internal/engine", rel, imported, dir)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk internal/%s: %v", dir, err)
		}
		if scanned == 0 {
			t.Fatalf("no Go files found under internal/%s", dir)
		}
	}
}
