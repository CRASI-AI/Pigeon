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
		var provider quota.Provider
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
		switch spec.ID {
		case "agy":
			provider = quota.NewAgyProvider(quota.AgyOptions{Proxy: agyProxy})
		case "codex":
			provider = quota.NewCodexProvider(quota.CodexOptions{Dir: codexSessionsDir})
		case "dsh":
			provider = quota.NewDeepSeekProvider(quota.DeepSeekOptions{})
		case "mcode":
			provider = quota.NewMiniMaxProvider(quota.MiniMaxOptions{})
		}
		entries = append(entries, quota.Entry{Slot: role.Slot, ProviderName: spec.ID, Provider: provider})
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
		var provider telemetry.Provider
		providerName := kind
		spec, known := engine.Lookup(kind)
		if !known {
			provider = telemetry.EmptyProvider{
				ProviderName: kind,
				Note:         "local telemetry source for this engine is not integrated yet",
			}
			entries = append(entries, telemetry.Entry{Slot: role.Slot, ProviderName: providerName, Provider: provider})
			continue
		}
		providerName = spec.ID
		switch spec.ID {
		case "agy":
			provider = telemetry.NewAgyProvider(telemetry.AgyOptions{Dir: agyBrainDir})
		case "codex":
			provider = telemetry.NewCodexProvider(telemetry.CodexOptions{Dir: codexSessionsDir})
		case "dsh":
			provider = telemetry.NewDSHProvider(telemetry.DSHOptions{Dir: dshSessionsDir})
		case "mcode":
			provider = telemetry.NewMCodeProvider(telemetry.MCodeOptions{
				Dir: mcodeSessionsDir, ConfigFile: mcodeConfigFile,
			})
		}
		entries = append(entries, telemetry.Entry{Slot: role.Slot, ProviderName: providerName, Provider: provider})
	}
	return entries
}
