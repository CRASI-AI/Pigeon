package main

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"pigeon/internal/engine"
	"pigeon/internal/protocol"
	"pigeon/internal/quota"
	"pigeon/internal/telemetry"
)

func testRole(slot, kind string, order int, enabled bool) protocol.RoleProfile {
	return protocol.RoleProfile{
		Slot: slot, DisplayName: slot, ColorToken: "indigo",
		ProviderKind: kind, SortOrder: order, Enabled: enabled, Rev: 1,
	}
}

var engineAliasCases = []struct {
	name      string
	kind      string
	canonical string
}{
	{"agy canonical", "agy", "agy"},
	{"antigravity alias", "antigravity", "agy"},
	{"antigravity mixed case", "AntiGravity", "agy"},
	{"antigravity padded", "  ANTIGRAVITY  ", "agy"},
	{"codex canonical", "codex", "codex"},
	{"codex padded", " Codex ", "codex"},
	{"dsh canonical", "dsh", "dsh"},
	{"dsf alias", "dsf", "dsh"},
	{"dsf uppercase", "DSF", "dsh"},
	{"deepseek alias", "deepseek", "dsh"},
	{"deepseek-flash alias", "deepseek-flash", "dsh"},
	{"deepseek-flash padded", " DeepSeek-Flash ", "dsh"},
	{"mcode canonical", "mcode", "mcode"},
	{"m4 alias", "m4", "mcode"},
	{"m4 uppercase", "M4", "mcode"},
	{"minimax alias", "minimax", "mcode"},
	{"minimax-code alias", "minimax-code", "mcode"},
	{"minimax-code padded", " MiniMax-Code ", "mcode"},
}

var quotaProviderTypes = map[string]reflect.Type{
	"agy":   reflect.TypeOf((*quota.AgyProvider)(nil)),
	"codex": reflect.TypeOf((*quota.CodexProvider)(nil)),
	"dsh":   reflect.TypeOf((*quota.DeepSeekProvider)(nil)),
	"mcode": reflect.TypeOf((*quota.MiniMaxProvider)(nil)),
}

var telemetryProviderTypes = map[string]reflect.Type{
	"agy":   reflect.TypeOf((*telemetry.AgyProvider)(nil)),
	"codex": reflect.TypeOf((*telemetry.CodexProvider)(nil)),
	"dsh":   reflect.TypeOf((*telemetry.DSHProvider)(nil)),
	"mcode": reflect.TypeOf((*telemetry.MCodeProvider)(nil)),
}

func TestBuildQuotaEntriesFromRolesResolvesAliasesToConcreteProviders(t *testing.T) {
	for _, tc := range engineAliasCases {
		t.Run(tc.name, func(t *testing.T) {
			entries := buildQuotaEntriesFromRoles(
				[]protocol.RoleProfile{testRole("executor", tc.kind, 0, true)},
				"http://proxy.invalid:7890", t.TempDir(),
			)
			if len(entries) != 1 {
				t.Fatalf("entries = %+v, want 1", entries)
			}
			entry := entries[0]
			if entry.Slot != "executor" {
				t.Errorf("slot = %q, want executor", entry.Slot)
			}
			if entry.ProviderName != tc.canonical {
				t.Errorf("ProviderName for %q = %q, want canonical %q", tc.kind, entry.ProviderName, tc.canonical)
			}
			if got, want := reflect.TypeOf(entry.Provider), quotaProviderTypes[tc.canonical]; got != want {
				t.Errorf("provider type for %q = %v, want concrete %v", tc.kind, got, want)
			}
		})
	}
}

func TestBuildTelemetryEntriesFromRolesResolvesAliasesToConcreteProviders(t *testing.T) {
	for _, tc := range engineAliasCases {
		t.Run(tc.name, func(t *testing.T) {
			entries := buildTelemetryEntriesFromRoles(
				[]protocol.RoleProfile{testRole("executor", tc.kind, 0, true)},
				t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir(),
			)
			if len(entries) != 1 {
				t.Fatalf("entries = %+v, want 1", entries)
			}
			entry := entries[0]
			if entry.Slot != "executor" {
				t.Errorf("slot = %q, want executor", entry.Slot)
			}
			if entry.ProviderName != tc.canonical {
				t.Errorf("ProviderName for %q = %q, want canonical %q", tc.kind, entry.ProviderName, tc.canonical)
			}
			if got, want := reflect.TypeOf(entry.Provider), telemetryProviderTypes[tc.canonical]; got != want {
				t.Errorf("provider type for %q = %v, want concrete %v", tc.kind, got, want)
			}
		})
	}
}

func TestBuildQuotaEntriesFromRolesKeepsUnknownEnginesHonest(t *testing.T) {
	entries := buildQuotaEntriesFromRoles(
		[]protocol.RoleProfile{testRole("executor", "custom-engine", 0, true)},
		"", "",
	)
	if len(entries) != 1 {
		t.Fatalf("entries = %+v, want 1", entries)
	}
	entry := entries[0]
	if entry.ProviderName != "custom-engine" {
		t.Errorf("ProviderName = %q, want custom-engine", entry.ProviderName)
	}
	empty, ok := entry.Provider.(quota.EmptyProvider)
	if !ok {
		t.Fatalf("provider type = %T, want quota.EmptyProvider", entry.Provider)
	}
	if empty.ProviderName != "custom-engine" || strings.TrimSpace(empty.Note) == "" {
		t.Errorf("unknown quota placeholder = %+v", empty)
	}
	snapshot := empty.Snapshot(context.Background())
	if snapshot.Status != protocol.QuotaStatusUnconfigured || snapshot.Provider != "custom-engine" {
		t.Errorf("unknown quota snapshot = %+v, want unconfigured custom-engine", snapshot)
	}
}

func TestBuildTelemetryEntriesFromRolesKeepsUnknownEnginesHonest(t *testing.T) {
	entries := buildTelemetryEntriesFromRoles(
		[]protocol.RoleProfile{testRole("executor", "custom-engine", 0, true)},
		"", "", "", "", "",
	)
	if len(entries) != 1 {
		t.Fatalf("entries = %+v, want 1", entries)
	}
	entry := entries[0]
	if entry.ProviderName != "custom-engine" {
		t.Errorf("ProviderName = %q, want custom-engine", entry.ProviderName)
	}
	empty, ok := entry.Provider.(telemetry.EmptyProvider)
	if !ok {
		t.Fatalf("provider type = %T, want telemetry.EmptyProvider", entry.Provider)
	}
	if empty.ProviderName != "custom-engine" || strings.TrimSpace(empty.Note) == "" {
		t.Errorf("unknown telemetry placeholder = %+v", empty)
	}
	snapshot := empty.Snapshot(context.Background())
	if snapshot.Status != protocol.TelemetryStatusUnconfigured || snapshot.Provider != "custom-engine" {
		t.Errorf("unknown telemetry snapshot = %+v, want unconfigured custom-engine", snapshot)
	}
}

func TestBuildEntriesSkipDisabledEmptyAndNoneRoles(t *testing.T) {
	roles := []protocol.RoleProfile{
		testRole("disabled-agy", "agy", 0, false),
		testRole("disabled-unknown", "custom-engine", 1, false),
		testRole("empty", "", 2, true),
		testRole("blank", "   ", 3, true),
		testRole("none-lower", "none", 4, true),
		testRole("none-upper", " NONE ", 5, true),
		testRole("enabled", " deepseek-flash ", 6, true),
	}
	quotaEntries := buildQuotaEntriesFromRoles(roles, "", "")
	if len(quotaEntries) != 1 {
		t.Fatalf("quota entries = %+v, want only the enabled role", quotaEntries)
	}
	if quotaEntries[0].Slot != "enabled" || quotaEntries[0].ProviderName != "dsh" {
		t.Errorf("quota entry = %+v, want enabled/dsh", quotaEntries[0])
	}
	if _, ok := quotaEntries[0].Provider.(*quota.DeepSeekProvider); !ok {
		t.Errorf("quota provider type = %T, want *quota.DeepSeekProvider", quotaEntries[0].Provider)
	}

	telemetryEntries := buildTelemetryEntriesFromRoles(roles, "", "", "", "", "")
	if len(telemetryEntries) != 1 {
		t.Fatalf("telemetry entries = %+v, want only the enabled role", telemetryEntries)
	}
	if telemetryEntries[0].Slot != "enabled" || telemetryEntries[0].ProviderName != "dsh" {
		t.Errorf("telemetry entry = %+v, want enabled/dsh", telemetryEntries[0])
	}
	if _, ok := telemetryEntries[0].Provider.(*telemetry.DSHProvider); !ok {
		t.Errorf("telemetry provider type = %T, want *telemetry.DSHProvider", telemetryEntries[0].Provider)
	}
}

func TestDefaultRoleSeedsUseCanonicalEngineIDs(t *testing.T) {
	seeds := defaultRoleSeeds()
	want := []struct {
		slot    string
		display string
		kind    string
	}{
		{"orchestrator", "大脑", "agy"},
		{"reviewer", "评审", "codex"},
		{"executor", "执行官", "dsh"},
		{"mapper", "测绘", "mcode"},
	}
	if len(seeds) != len(want) {
		t.Fatalf("defaultRoleSeeds() = %+v, want %d seeds", seeds, len(want))
	}
	for i, expected := range want {
		seed := seeds[i]
		if seed.Slot != expected.slot || seed.DisplayName != expected.display {
			t.Errorf("seed[%d] slot/display = %q/%q, want %q/%q",
				i, seed.Slot, seed.DisplayName, expected.slot, expected.display)
		}
		if seed.ProviderKind != expected.kind {
			t.Errorf("seed[%d] provider kind = %q, want canonical %q", i, seed.ProviderKind, expected.kind)
		}
		if !seed.Enabled || seed.Rev != 1 {
			t.Errorf("seed[%d] enabled/rev = %v/%d, want true/1", i, seed.Enabled, seed.Rev)
		}
		spec, ok := engine.Lookup(seed.ProviderKind)
		if !ok || spec.ID != seed.ProviderKind {
			t.Errorf("seed[%d] provider kind %q is not a canonical engine ID", i, seed.ProviderKind)
		}
	}

	quotaEntries := buildQuotaEntriesFromRoles(seeds, "", "")
	telemetryEntries := buildTelemetryEntriesFromRoles(seeds, "", "", "", "", "")
	if len(quotaEntries) != 4 || len(telemetryEntries) != 4 {
		t.Fatalf("seed entries = quota:%d telemetry:%d, want 4/4", len(quotaEntries), len(telemetryEntries))
	}
	for i, expected := range want {
		if quotaEntries[i].Slot != expected.slot || quotaEntries[i].ProviderName != expected.kind {
			t.Errorf("quota seed[%d] = %+v, want %s/%s", i, quotaEntries[i], expected.slot, expected.kind)
		}
		if got, wantType := reflect.TypeOf(quotaEntries[i].Provider), quotaProviderTypes[expected.kind]; got != wantType {
			t.Errorf("quota seed[%d] provider type = %v, want %v", i, got, wantType)
		}
		if telemetryEntries[i].Slot != expected.slot || telemetryEntries[i].ProviderName != expected.kind {
			t.Errorf("telemetry seed[%d] = %+v, want %s/%s", i, telemetryEntries[i], expected.slot, expected.kind)
		}
		if got, wantType := reflect.TypeOf(telemetryEntries[i].Provider), telemetryProviderTypes[expected.kind]; got != wantType {
			t.Errorf("telemetry seed[%d] provider type = %v, want %v", i, got, wantType)
		}
	}
}

// --- Wave 7f-1 P1-11: providers follow engine.Spec capability declarations ---

func TestProviderForSpecRespectsCapabilityTable(t *testing.T) {
	quotaCases := []struct {
		name string
		spec engine.Spec
		want reflect.Type
	}{
		{"capability false wins over integrated branch", engine.Spec{ID: "agy", CanQuota: true}, quotaProviderTypes["agy"]},
		{"capability false for agy", engine.Spec{ID: "agy", CanQuota: false}, nil},
		{"capability false for codex", engine.Spec{ID: "codex", CanQuota: false}, nil},
		{"capability true for codex", engine.Spec{ID: "codex", CanQuota: true}, quotaProviderTypes["codex"]},
		{"capability true for dsh", engine.Spec{ID: "dsh", CanQuota: true}, quotaProviderTypes["dsh"]},
		{"capability true for mcode", engine.Spec{ID: "mcode", CanQuota: true}, quotaProviderTypes["mcode"]},
		{"declared capability without switch branch", engine.Spec{ID: "future", CanQuota: true}, nil},
	}
	for _, tc := range quotaCases {
		t.Run("quota/"+tc.name, func(t *testing.T) {
			got := quotaProviderForSpec(tc.spec, "http://proxy.invalid:7890", t.TempDir())
			if tc.want == nil {
				if got != nil {
					t.Fatalf("quotaProviderForSpec(%+v) = %T, want nil", tc.spec, got)
				}
				return
			}
			if got == nil {
				t.Fatalf("quotaProviderForSpec(%+v) = nil, want %v", tc.spec, tc.want)
			}
			if reflect.TypeOf(got) != tc.want {
				t.Fatalf("quotaProviderForSpec(%+v) = %T, want %v", tc.spec, got, tc.want)
			}
		})
	}

	telemetryCases := []struct {
		name string
		spec engine.Spec
		want reflect.Type
	}{
		{"capability true for agy", engine.Spec{ID: "agy", CanTelemetry: true}, telemetryProviderTypes["agy"]},
		{"capability false for agy", engine.Spec{ID: "agy", CanTelemetry: false}, nil},
		{"capability false for codex", engine.Spec{ID: "codex", CanTelemetry: false}, nil},
		{"capability true for codex", engine.Spec{ID: "codex", CanTelemetry: true}, telemetryProviderTypes["codex"]},
		{"capability true for dsh", engine.Spec{ID: "dsh", CanTelemetry: true}, telemetryProviderTypes["dsh"]},
		{"capability true for mcode", engine.Spec{ID: "mcode", CanTelemetry: true}, telemetryProviderTypes["mcode"]},
		{"declared capability without switch branch", engine.Spec{ID: "future", CanTelemetry: true}, nil},
	}
	for _, tc := range telemetryCases {
		t.Run("telemetry/"+tc.name, func(t *testing.T) {
			got := telemetryProviderForSpec(tc.spec,
				t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir())
			if tc.want == nil {
				if got != nil {
					t.Fatalf("telemetryProviderForSpec(%+v) = %T, want nil", tc.spec, got)
				}
				return
			}
			if got == nil {
				t.Fatalf("telemetryProviderForSpec(%+v) = nil, want %v", tc.spec, tc.want)
			}
			if reflect.TypeOf(got) != tc.want {
				t.Fatalf("telemetryProviderForSpec(%+v) = %T, want %v", tc.spec, got, tc.want)
			}
		})
	}
}

func TestProviderOrPlaceholderNeverReturnsNilProvider(t *testing.T) {
	unsupportedQuota := quotaProviderOrPlaceholder(engine.Spec{ID: "agy", CanQuota: false}, "", "")
	emptyQuota, ok := unsupportedQuota.(quota.EmptyProvider)
	if !ok {
		t.Fatalf("unsupported quota placeholder = %T, want quota.EmptyProvider", unsupportedQuota)
	}
	if emptyQuota.ProviderName != "agy" || !strings.Contains(emptyQuota.Note, "does not support") {
		t.Errorf("unsupported quota placeholder = %+v, want note explaining the capability is unsupported", emptyQuota)
	}
	snapshot := emptyQuota.Snapshot(context.Background())
	if snapshot.Status != protocol.QuotaStatusUnconfigured || snapshot.Provider != "agy" {
		t.Errorf("unsupported quota snapshot = %+v, want unconfigured agy", snapshot)
	}

	unintegratedQuota := quotaProviderOrPlaceholder(engine.Spec{ID: "future", CanQuota: true}, "", "")
	emptyQuota, ok = unintegratedQuota.(quota.EmptyProvider)
	if !ok {
		t.Fatalf("unintegrated quota placeholder = %T, want quota.EmptyProvider", unintegratedQuota)
	}
	if emptyQuota.ProviderName != "future" || !strings.Contains(emptyQuota.Note, "not integrated") {
		t.Errorf("unintegrated quota placeholder = %+v, want not-integrated note", emptyQuota)
	}

	unsupportedTelemetry := telemetryProviderOrPlaceholder(
		engine.Spec{ID: "codex", CanTelemetry: false}, "", "", "", "", "")
	emptyTelemetry, ok := unsupportedTelemetry.(telemetry.EmptyProvider)
	if !ok {
		t.Fatalf("unsupported telemetry placeholder = %T, want telemetry.EmptyProvider", unsupportedTelemetry)
	}
	if emptyTelemetry.ProviderName != "codex" || !strings.Contains(emptyTelemetry.Note, "does not support") {
		t.Errorf("unsupported telemetry placeholder = %+v, want note explaining the capability is unsupported", emptyTelemetry)
	}
	telemetrySnapshot := emptyTelemetry.Snapshot(context.Background())
	if telemetrySnapshot.Status != protocol.TelemetryStatusUnconfigured || telemetrySnapshot.Provider != "codex" {
		t.Errorf("unsupported telemetry snapshot = %+v, want unconfigured codex", telemetrySnapshot)
	}

	unintegratedTelemetry := telemetryProviderOrPlaceholder(
		engine.Spec{ID: "future", CanTelemetry: true}, "", "", "", "", "")
	emptyTelemetry, ok = unintegratedTelemetry.(telemetry.EmptyProvider)
	if !ok {
		t.Fatalf("unintegrated telemetry placeholder = %T, want telemetry.EmptyProvider", unintegratedTelemetry)
	}
	if emptyTelemetry.ProviderName != "future" || !strings.Contains(emptyTelemetry.Note, "not integrated") {
		t.Errorf("unintegrated telemetry placeholder = %+v, want not-integrated note", emptyTelemetry)
	}
}

func TestBuildEntriesNeverPassNilProviderToAggregators(t *testing.T) {
	for _, spec := range engine.All() {
		quotaEntries := buildQuotaEntriesFromRoles(
			[]protocol.RoleProfile{testRole("executor", spec.ID, 0, true)}, "", t.TempDir())
		if len(quotaEntries) != 1 {
			t.Fatalf("quota entries for %s = %+v, want 1", spec.ID, quotaEntries)
		}
		if quotaEntries[0].Provider == nil {
			t.Fatalf("quota provider for %s is nil", spec.ID)
		}
		if _, placeholder := quotaEntries[0].Provider.(quota.EmptyProvider); placeholder {
			t.Errorf("quota provider for supported %s fell back to EmptyProvider", spec.ID)
		}
		telemetryEntries := buildTelemetryEntriesFromRoles(
			[]protocol.RoleProfile{testRole("executor", spec.ID, 0, true)},
			t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir())
		if len(telemetryEntries) != 1 {
			t.Fatalf("telemetry entries for %s = %+v, want 1", spec.ID, telemetryEntries)
		}
		if telemetryEntries[0].Provider == nil {
			t.Fatalf("telemetry provider for %s is nil", spec.ID)
		}
		if _, placeholder := telemetryEntries[0].Provider.(telemetry.EmptyProvider); placeholder {
			t.Errorf("telemetry provider for supported %s fell back to EmptyProvider", spec.ID)
		}
	}

	for _, kind := range []string{"custom-engine", "future-engine"} {
		quotaEntries := buildQuotaEntriesFromRoles(
			[]protocol.RoleProfile{testRole("executor", kind, 0, true)}, "", "")
		if len(quotaEntries) != 1 || quotaEntries[0].Provider == nil {
			t.Fatalf("unknown quota entries for %q = %+v, want non-nil placeholder", kind, quotaEntries)
		}
		if empty, ok := quotaEntries[0].Provider.(quota.EmptyProvider); !ok || empty.ProviderName != kind {
			t.Errorf("unknown quota provider for %q = %#v, want quota.EmptyProvider", kind, quotaEntries[0].Provider)
		}
		telemetryEntries := buildTelemetryEntriesFromRoles(
			[]protocol.RoleProfile{testRole("executor", kind, 0, true)}, "", "", "", "", "")
		if len(telemetryEntries) != 1 || telemetryEntries[0].Provider == nil {
			t.Fatalf("unknown telemetry entries for %q = %+v, want non-nil placeholder", kind, telemetryEntries)
		}
		if empty, ok := telemetryEntries[0].Provider.(telemetry.EmptyProvider); !ok || empty.ProviderName != kind {
			t.Errorf("unknown telemetry provider for %q = %#v, want telemetry.EmptyProvider", kind, telemetryEntries[0].Provider)
		}
	}
}
