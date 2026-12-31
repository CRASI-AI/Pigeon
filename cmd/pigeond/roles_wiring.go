package main

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"pigeon/internal/engine"
	"pigeon/internal/protocol"
	"pigeon/internal/quota"
	"pigeon/internal/telemetry"
)

// defaultRoleSeeds is the first-run preset written only when the durable role
// table and its event history are both empty.
func defaultRoleSeeds() []protocol.RoleProfile {
	return []protocol.RoleProfile{
		{
			Slot: "orchestrator", DisplayName: "大脑",
			Description: "拆解目标、分派任务并整合结果",
			ColorToken:  "indigo", ProviderKind: "agy", SortOrder: 0, Enabled: true, Rev: 1,
		},
		{
			Slot: "reviewer", DisplayName: "评审",
			Description: "检查方案、证据与实现质量",
			ColorToken:  "purple", ProviderKind: "codex", SortOrder: 1, Enabled: true, Rev: 1,
		},
		{
			Slot: "executor", DisplayName: "执行官",
			Description: "推进实现、验证改动并交付结果",
			ColorToken:  "orange", ProviderKind: "dsh", SortOrder: 2, Enabled: true, Rev: 1,
		},
		{
			Slot: "mapper", DisplayName: "测绘",
			Description: "梳理代码与现场信息，划定改动范围",
			ColorToken:  "teal", ProviderKind: "mcode", SortOrder: 3, Enabled: true, Rev: 1,
		},
	}
}

// quotaProviderForSpec returns the native quota provider declared by spec. It
// returns nil when the engine does not advertise CanQuota or when the
// capability is declared but no provider is integrated yet; callers must
// degrade to an explicit EmptyProvider instead of constructing a provider for
// an unsupported engine or passing nil into the aggregator.
func quotaProviderForSpec(spec engine.Spec, agyProxy, codexSessionsDir string) quota.Provider {
	if !spec.CanQuota {
		return nil
	}
	switch spec.ID {
	case "agy":
		return quota.NewAgyProvider(quota.AgyOptions{Proxy: agyProxy})
	case "codex":
		return quota.NewCodexProvider(quota.CodexOptions{Dir: codexSessionsDir})
	case "dsh":
		return quota.NewDeepSeekProvider(quota.DeepSeekOptions{})
	case "mcode":
		return quota.NewMiniMaxProvider(quota.MiniMaxOptions{})
	default:
		return nil
	}
}

// quotaProviderOrPlaceholder guarantees a non-nil provider for a known engine:
// unsupported capabilities and unintegrated branches both fall back to an
// honest EmptyProvider with a distinct note.
func quotaProviderOrPlaceholder(spec engine.Spec, agyProxy, codexSessionsDir string) quota.Provider {
	if provider := quotaProviderForSpec(spec, agyProxy, codexSessionsDir); provider != nil {
		return provider
	}
	note := "native quota source for this engine is not integrated yet"
	if !spec.CanQuota {
		note = "this engine does not support quota reporting"
	}
	return quota.EmptyProvider{ProviderName: spec.ID, Note: note}
}

// telemetryProviderForSpec returns the local telemetry reader declared by
// spec. It returns nil when the engine does not advertise CanTelemetry or when
// the capability is declared but no reader is integrated yet; callers must
// degrade to an explicit EmptyProvider instead of a nil provider.
func telemetryProviderForSpec(spec engine.Spec, agyBrainDir, codexSessionsDir, dshSessionsDir, mcodeSessionsDir, mcodeConfigFile string) telemetry.Provider {
	if !spec.CanTelemetry {
		return nil
	}
	switch spec.ID {
	case "agy":
		return telemetry.NewAgyProvider(telemetry.AgyOptions{Dir: agyBrainDir})
	case "codex":
		return telemetry.NewCodexProvider(telemetry.CodexOptions{Dir: codexSessionsDir})
	case "dsh":
		return telemetry.NewDSHProvider(telemetry.DSHOptions{Dir: dshSessionsDir})
	case "mcode":
		return telemetry.NewMCodeProvider(telemetry.MCodeOptions{
			Dir: mcodeSessionsDir, ConfigFile: mcodeConfigFile,
		})
	default:
		return nil
	}
}

// telemetryProviderOrPlaceholder guarantees a non-nil provider for a known
// engine: unsupported capabilities and unintegrated branches both fall back to
// an honest EmptyProvider with a distinct note.
func telemetryProviderOrPlaceholder(spec engine.Spec, agyBrainDir, codexSessionsDir, dshSessionsDir, mcodeSessionsDir, mcodeConfigFile string) telemetry.Provider {
	if provider := telemetryProviderForSpec(spec, agyBrainDir, codexSessionsDir,
		dshSessionsDir, mcodeSessionsDir, mcodeConfigFile); provider != nil {
		return provider
	}
	note := "local telemetry source for this engine is not integrated yet"
	if !spec.CanTelemetry {
		note = "this engine does not support local telemetry"
	}
	return telemetry.EmptyProvider{ProviderName: spec.ID, Note: note}
}

// buildQuotaEntriesFromRoles turns the durable role table into bound quota
// cards. Disabled roles and roles without an engine binding are omitted.
// Unknown or not-yet-integrated engines stay visible through the honest
// unconfigured placeholder instead of fabricating a balance.
func buildQuotaEntriesFromRoles(roles []protocol.RoleProfile, agyProxy, codexSessionsDir string) []quota.Entry {
	ordered := append([]protocol.RoleProfile(nil), roles...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].SortOrder != ordered[j].SortOrder {
			return ordered[i].SortOrder < ordered[j].SortOrder
		}
		return ordered[i].Slot < ordered[j].Slot
	})
	if codexSessionsDir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			codexSessionsDir = filepath.Join(home, ".codex", "sessions")
		}
	}
	entries := make([]quota.Entry, 0, len(ordered))
	for _, role := range ordered {
		if !role.Enabled {
			continue
		}
		kind := strings.TrimSpace(role.ProviderKind)
		if kind == "" || strings.EqualFold(kind, "none") {
			continue
		}
		spec, known := engine.Lookup(kind)
		if !known {
			entries = append(entries, quota.Entry{
				Slot: role.Slot, ProviderName: kind,
				Provider: quota.EmptyProvider{
					ProviderName: kind,
					Note:         "native quota source for this engine is not integrated yet",
				},
			})
			continue
		}
		entries = append(entries, quota.Entry{
			Slot: role.Slot, ProviderName: spec.ID,
			Provider: quotaProviderOrPlaceholder(spec, agyProxy, codexSessionsDir),
		})
	}
	return entries
}

// buildTelemetryEntriesFromRoles turns the durable role table into read-only
// telemetry entries. Aliases resolve to one canonical provider family; an
// unknown engine stays visible through the honest unconfigured placeholder.
// Disabled roles and roles without an engine binding are omitted.
func buildTelemetryEntriesFromRoles(roles []protocol.RoleProfile, agyBrainDir, codexSessionsDir, dshSessionsDir, mcodeSessionsDir, mcodeConfigFile string) []telemetry.Entry {
	ordered := append([]protocol.RoleProfile(nil), roles...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].SortOrder != ordered[j].SortOrder {
			return ordered[i].SortOrder < ordered[j].SortOrder
		}
		return ordered[i].Slot < ordered[j].Slot
	})
	entries := make([]telemetry.Entry, 0, len(ordered))
	for _, role := range ordered {
		if !role.Enabled {
			continue
		}
		kind := strings.TrimSpace(role.ProviderKind)
		if kind == "" || strings.EqualFold(kind, "none") {
			continue
		}
		providerName := kind
		spec, known := engine.Lookup(kind)
		if !known {
			provider := telemetry.EmptyProvider{
				ProviderName: kind,
				Note:         "local telemetry source for this engine is not integrated yet",
			}
			entries = append(entries, telemetry.Entry{Slot: role.Slot, ProviderName: providerName, Provider: provider})
			continue
		}
		providerName = spec.ID
		entries = append(entries, telemetry.Entry{
			Slot: role.Slot, ProviderName: providerName,
			Provider: telemetryProviderOrPlaceholder(spec, agyBrainDir, codexSessionsDir,
				dshSessionsDir, mcodeSessionsDir, mcodeConfigFile),
		})
	}
	return entries
}
