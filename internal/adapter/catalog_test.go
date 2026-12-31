package adapter

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pigeon/internal/engine"
	"pigeon/internal/protocol"
)

const agyModelsFixture = `gemini-4-neon-high	Gemini Neon (High)
gemini-4-neon-xhigh	Gemini Neon (XHigh)
gemini-4-neon-medium	Gemini Neon (Medium)
gemini-4-neon-low	Gemini Neon (Low)
gemini-4-carbon-medium	Gemini Carbon (Medium)
gemini-4-carbon-high	Gemini Carbon (High)
gemini-4-carbon-low	Gemini Carbon (Low)
gemini-helium-high	Gemini Helium (High)
gemini-helium-xhigh	Gemini Helium (XHigh)
gemini-helium-medium	Gemini Helium (Medium)
gemini-helium-low	Gemini Helium (Low)
gemini-4-hydrogen-high	Gemini Hydrogen (High)
gemini-4-hydrogen-xhigh	Gemini Hydrogen (XHigh)
gemini-4-hydrogen-medium	Gemini Hydrogen (Medium)
gemini-4-hydrogen-low	Gemini Hydrogen (Low)
gemini-pro-orchestrator-neon	Orchestrator (Neon)
gemini-pro-orchestrator	Orchestrator (Carbon)
claude-opus-5-5-low	Claude Opus 5.5 (Low)
claude-opus-5-5-medium	Claude Opus 5.5 (Medium)
claude-opus-5-5-high	Claude Opus 5.5 (High)
claude-sonnet-5-5-low	Claude Sonnet 5.5 (Low)
claude-sonnet-5-5-medium	Claude Sonnet 5.5 (Medium)
claude-sonnet-5-5-high	Claude Sonnet 5.5 (High)
`

func newAgyModelsCatalogProvider(t *testing.T) *CatalogProvider {
	t.Helper()
	base := t.TempDir()
	provider := NewCatalogProvider(CatalogOptions{
		AgyBin:            "agy",
		CodexCachePath:    filepath.Join(base, "missing-codex.json"),
		MiniMaxConfigPath: filepath.Join(base, "missing-minimax.yaml"),
	})
	provider.runAgyModels = func(context.Context, string, string) ([]byte, error) {
		return []byte(agyModelsFixture), nil
	}
	_ = provider.Catalog(context.Background(), false)
	return provider
}

func writeCatalogFixture(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCatalogReadsFourEnginesAndRefreshesCache(t *testing.T) {
	base := t.TempDir()
	agyFixture := writeCatalogFixture(t, base, "agy-models.txt", "model-alpha\tModel Alpha\nmodel-beta\tModel Beta\n")
	agyScript := filepath.Join(base, "fake-agy")
	script := "#!/bin/sh\n" +
		"if [ \"$HTTP_PROXY\" != \"http://proxy.invalid:7890\" ]; then exit 9; fi\n" +
		"cat '" + strings.ReplaceAll(agyFixture, "'", "'\\''") + "'\n"
	if err := os.WriteFile(agyScript, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	codexPath := writeCatalogFixture(t, base, "models_cache.json", `{
  "models": [
    {"slug":"listed","display_name":"Listed Model","visibility":"list","default_reasoning_level":"high",
     "supported_reasoning_levels":[{"effort":"low"},{"effort":"high"},{"effort":"high"}]},
    {"slug":"hidden","display_name":"Hidden Model","visibility":"hide","default_reasoning_level":"low",
     "supported_reasoning_levels":[{"effort":"low"}]},
    {"slug":"unlabeled","display_name":"","default_reasoning_level":"medium",
     "supported_reasoning_levels":[]}
  ]
}`)
	minimaxPath := writeCatalogFixture(t, base, "config.yaml", `logLevel: info
provider:
  vendor-a:
    name: Vendor A
    options:
      apiKey: do-not-leak
    models:
      Model-One:
        name: One
        options:
          nested:
            - ignored
      Model-Two:
        name: "Two"
`)
	clock := time.Unix(1_800_000_000, 0).UTC()
	provider := NewCatalogProvider(CatalogOptions{
		AgyBin: agyScript, AgyProxyURL: "http://proxy.invalid:7890",
		CodexCachePath: codexPath, MiniMaxConfigPath: minimaxPath,
		TTL: time.Minute, Now: func() time.Time { return clock },
	})
	catalog := provider.Catalog(context.Background(), false)
	if catalog.V != protocol.Version || catalog.GeneratedAt != clock.Format(time.RFC3339) || len(catalog.Engines) != 4 {
		t.Fatalf("catalog envelope = %+v", catalog)
	}
	byProvider := make(map[string]protocol.EngineCatalogEntry)
	for _, entry := range catalog.Engines {
		byProvider[entry.Provider] = entry
	}
	agy := byProvider["agy"]
	if !agy.SupportsModel || !agy.SupportsEffort || !agy.SupportsImages ||
		len(agy.Models) != 2 || agy.Models[0].ID != "model-alpha" ||
		agy.Models[0].DisplayName != "Model Alpha" || len(agy.DefaultEfforts) != 6 {
		t.Fatalf("agy catalog = %+v", agy)
	}
	codex := byProvider["codex"]
	if !codex.SupportsModel || !codex.SupportsEffort || !codex.SupportsImages || len(codex.Models) != 2 {
		t.Fatalf("codex catalog = %+v", codex)
	}
	if codex.Models[0].ID != "listed" || codex.Models[0].DefaultEffort != "high" ||
		strings.Join(codex.Models[0].Efforts, ",") != "low,high" {
		t.Fatalf("codex listed model = %+v", codex.Models[0])
	}
	if codex.Models[1].ID != "unlabeled" || codex.Models[1].DisplayName != "unlabeled" {
		t.Fatalf("codex visibility fallback model = %+v", codex.Models[1])
	}
	mcode := byProvider["mcode"]
	if !mcode.SupportsModel || !mcode.SupportsEffort || !mcode.SupportsImages ||
		strings.Join(mcode.DefaultEfforts, ",") != "low,medium,high,max" ||
		len(mcode.Models) != 2 || mcode.Models[0].ID != "vendor-a/Model-One" ||
		mcode.Models[0].DisplayName != "One" || mcode.Models[1].ID != "vendor-a/Model-Two" ||
		mcode.Models[1].DisplayName != "Two" {
		t.Fatalf("mcode catalog = %+v", mcode)
	}
	dsh := byProvider["dsh"]
	if dsh.SupportsModel || dsh.SupportsEffort || !dsh.SupportsImages ||
		len(dsh.Models) != 0 || dsh.Note != "沿用 DSF headless 默认配置" {
		t.Fatalf("dsh catalog = %+v", dsh)
	}
	if raw, _ := os.ReadFile(codexPath); strings.Contains(string(raw), "hidden") {
		// The source file still contains hidden; catalog must not expose it.
		for _, model := range codex.Models {
			if model.ID == "hidden" {
				t.Fatal("hidden codex model leaked into catalog")
			}
		}
	}
	if strings.Contains(strings.Join([]string{agy.Note, codex.Note, mcode.Note, dsh.Note}, " "), "do-not-leak") {
		t.Fatal("MiniMax config secret leaked into catalog")
	}

	// Within the TTL a cache hit must not execute the CLI again.
	if err := os.WriteFile(agyFixture, []byte("model-gamma\tModel Gamma\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cached := provider.Catalog(context.Background(), false)
	for _, entry := range cached.Engines {
		if entry.Provider == "agy" && (len(entry.Models) != 2 || entry.Models[0].ID != "model-alpha") {
			t.Fatalf("cached agy catalog unexpectedly refreshed: %+v", entry)
		}
	}
	// refresh=1 bypasses the TTL immediately.
	refreshed := provider.Catalog(context.Background(), true)
	for _, entry := range refreshed.Engines {
		if entry.Provider == "agy" && (len(entry.Models) != 1 || entry.Models[0].ID != "model-gamma") {
			t.Fatalf("forced refresh agy catalog = %+v", entry)
		}
	}
	// Clock advance past TTL refreshes naturally.
	clock = clock.Add(2 * time.Minute)
	expired := provider.Catalog(context.Background(), false)
	for _, entry := range expired.Engines {
		if entry.Provider == "agy" && entry.Models[0].ID != "model-gamma" {
			t.Fatalf("expired agy catalog = %+v", entry)
		}
	}
}

func TestCatalogDegradesWhenLocalSourcesAreMissing(t *testing.T) {
	provider := NewCatalogProvider(CatalogOptions{
		AgyBin:            filepath.Join(t.TempDir(), "missing-agy"),
		CodexCachePath:    filepath.Join(t.TempDir(), "missing-cache.json"),
		MiniMaxConfigPath: filepath.Join(t.TempDir(), "missing-config.yaml"),
		CommandTimeout:    200 * time.Millisecond,
	})
	catalog := provider.Catalog(context.Background(), false)
	if len(catalog.Engines) != 4 {
		t.Fatalf("engines = %+v", catalog.Engines)
	}
	for _, entry := range catalog.Engines {
		if entry.Provider == "dsh" {
			if entry.Note != "沿用 DSF headless 默认配置" || len(entry.Models) != 0 {
				t.Fatalf("dsh fallback = %+v", entry)
			}
			continue
		}
		if entry.Note == "" || entry.Models == nil || len(entry.Models) != 0 {
			t.Fatalf("%s missing-source fallback = %+v", entry.Provider, entry)
		}
	}
}

func TestCatalogRejectsOversizedAndMalformedConfigFiles(t *testing.T) {
	base := t.TempDir()
	malformed := writeCatalogFixture(t, base, "models_cache.json", `{"models":[`)
	emptyConfig := writeCatalogFixture(t, base, "config.yaml", "provider:\n  vendor:\n    models: {}\n")
	provider := NewCatalogProvider(CatalogOptions{
		AgyBin: filepath.Join(base, "missing"), CodexCachePath: malformed,
		MiniMaxConfigPath: emptyConfig, CommandTimeout: 100 * time.Millisecond,
	})
	catalog := provider.Catalog(context.Background(), false)
	for _, entry := range catalog.Engines {
		switch entry.Provider {
		case "codex":
			if len(entry.Models) != 0 || entry.Note == "" {
				t.Fatalf("malformed codex catalog = %+v", entry)
			}
		case "mcode":
			if len(entry.Models) != 0 || entry.Note == "" {
				t.Fatalf("empty minimax catalog = %+v", entry)
			}
		}
	}
}

func TestParseAgyModelsMergesReasoningVariants(t *testing.T) {
	models := parseAgyModels([]byte(agyModelsFixture))
	if len(models) != 8 {
		t.Fatalf("merged agy models = %d: %+v", len(models), models)
	}
	byID := make(map[string]protocol.EngineModelOption, len(models))
	for _, model := range models {
		byID[model.ID] = model
	}
	checks := []struct {
		id          string
		display     string
		defaultVal  string
		efforts     string
		noEffortSet bool
	}{
		{"gemini-4-neon", "Gemini Neon", "high", "low,medium,high,xhigh", false},
		{"gemini-4-carbon", "Gemini Carbon", "medium", "low,medium,high", false},
		{"gemini-helium", "Gemini Helium", "high", "low,medium,high,xhigh", false},
		{"gemini-4-hydrogen", "Gemini Hydrogen", "high", "low,medium,high,xhigh", false},
		{"claude-opus-5-5", "Claude Opus 5.5", "low", "low,medium,high", false},
		{"claude-sonnet-5-5", "Claude Sonnet 5.5", "low", "low,medium,high", false},
		{"gemini-pro-orchestrator-neon", "Orchestrator (Neon)", "", "", true},
		{"gemini-pro-orchestrator", "Orchestrator (Carbon)", "", "", true},
	}
	for _, check := range checks {
		model, ok := byID[check.id]
		if !ok {
			t.Fatalf("missing merged agy model %q", check.id)
		}
		if model.DisplayName != check.display || model.DefaultEffort != check.defaultVal ||
			strings.Join(model.Efforts, ",") != check.efforts {
			t.Fatalf("agy model %q = %+v", check.id, model)
		}
		if check.noEffortSet && (model.Efforts == nil || len(model.Efforts) != 0) {
			t.Fatalf("independent agy model %q must expose non-nil empty efforts: %#v", check.id, model.Efforts)
		}
	}

	provider := newAgyModelsCatalogProvider(t)
	catalog := provider.Catalog(context.Background(), false)
	for _, entry := range catalog.Engines {
		if entry.Provider != "agy" {
			continue
		}
		for _, model := range entry.Models {
			if model.ID == "gemini-pro-orchestrator-neon" &&
				(model.Efforts == nil || len(model.Efforts) != 0) {
				t.Fatalf("catalog clone lost explicit empty efforts: %#v", model.Efforts)
			}
		}
	}
}

func TestResolveAgyModelVariantCombinations(t *testing.T) {
	provider := newAgyModelsCatalogProvider(t)
	cases := []struct {
		name       string
		model      string
		effort     string
		wantModel  string
		wantEffort string
	}{
		{"base plus requested effort", "gemini-4-neon", "xhigh", "gemini-4-neon-xhigh", ""},
		{"base plus default effort", "gemini-4-neon", "", "gemini-4-neon-high", ""},
		{"old suffixed variant plus new effort", "gemini-4-neon-high", "xhigh", "gemini-4-neon-xhigh", ""},
		{"independent model ignores effort", "gemini-pro-orchestrator-neon", "high", "gemini-pro-orchestrator-neon", ""},
		{"empty model keeps effort", "", "medium", "", "medium"},
		{"unsupported effort falls back to family default", "gemini-4-carbon", "max", "gemini-4-carbon-medium", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			model, effort := provider.ResolveAgyModelVariant(
				context.Background(), tc.model, tc.effort,
			)
			if model != tc.wantModel || effort != tc.wantEffort {
				t.Fatalf("ResolveAgyModelVariant(%q, %q) = (%q, %q), want (%q, %q)",
					tc.model, tc.effort, model, effort, tc.wantModel, tc.wantEffort)
			}
		})
	}

	offline := NewCatalogProvider(CatalogOptions{})
	model, effort := offline.ResolveAgyModelVariant(
		context.Background(), "gemini-4-neon-high", "xhigh",
	)
	if model != "gemini-4-neon-xhigh" || effort != "" {
		t.Fatalf("offline suffix normalization = (%q, %q)", model, effort)
	}
}

func TestCatalogOrderAndFlagsDeriveFromEngineRegistry(t *testing.T) {
	provider := NewCatalogProvider(CatalogOptions{
		AgyBin:            filepath.Join(t.TempDir(), "missing-agy"),
		CodexCachePath:    filepath.Join(t.TempDir(), "missing-cache.json"),
		MiniMaxConfigPath: filepath.Join(t.TempDir(), "missing-config.yaml"),
		CommandTimeout:    100 * time.Millisecond,
	})
	catalog := provider.Catalog(context.Background(), false)
	specs := engine.All()
	if len(catalog.Engines) != len(specs) {
		t.Fatalf("catalog has %d engines, registry has %d", len(catalog.Engines), len(specs))
	}
	for i, spec := range specs {
		entry := catalog.Engines[i]
		if entry.Provider != spec.ID {
			t.Errorf("catalog order[%d] = %q, want %q from registry", i, entry.Provider, spec.ID)
		}
		if entry.SupportsModel != spec.SupportsModel ||
			entry.SupportsEffort != spec.SupportsEffort ||
			entry.SupportsImages != spec.SupportsImages {
			t.Errorf("%s catalog flags = model:%v effort:%v images:%v, want registry model:%v effort:%v images:%v",
				spec.ID, entry.SupportsModel, entry.SupportsEffort, entry.SupportsImages,
				spec.SupportsModel, spec.SupportsEffort, spec.SupportsImages)
		}
	}
}

func TestRunnerCapabilitiesMatchEngineRegistry(t *testing.T) {
	runners := []Runner{
		NewAgyRunner(""),
		NewCodexRunner(""),
		NewDSHRunner(""),
		NewMCodeRunner(""),
	}
	seen := make(map[string]struct{}, len(runners))
	for _, runner := range runners {
		kind := runner.ProviderKind()
		spec, ok := engine.Lookup(kind)
		if !ok {
			t.Fatalf("runner %T reports unknown provider kind %q", runner, kind)
		}
		if spec.ID != kind {
			t.Errorf("runner %T reports non-canonical provider kind %q, want %q", runner, kind, spec.ID)
		}
		if got, want := runner.Capabilities(), capabilitiesFromSpec(spec); got != want {
			t.Errorf("%s runner capabilities = %+v, want static registry capabilities %+v", spec.ID, got, want)
		}
		seen[spec.ID] = struct{}{}
	}
	for _, spec := range engine.All() {
		if _, ok := seen[spec.ID]; !ok {
			t.Errorf("no runner verified for registry engine %q", spec.ID)
		}
	}
}
