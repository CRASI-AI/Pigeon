// Package engine is the single source of truth for Pigeon's four execution
// engines. Every capability and alias Pigeon exposes for agy, codex, dsh and
// mcode lives in one static table so adapter, discovery, telemetry, observer
// and cmd/pigeond cannot drift from each other.
//
// It is a zero-dependency leaf: only the Go standard library may be imported
// here. It must never import any pigeon/... package so every layer can depend
// on it without creating an import cycle.
package engine

import "strings"

// Spec describes one canonical engine and every capability Pigeon exposes for
// it. Go and Swift registries mirror these fields one-to-one.
type Spec struct {
	ID                 string
	Aliases            []string
	DisplayName        string
	ToolName           string
	HintKeys           []string
	CanExecute         bool
	CanQuota           bool
	CanTelemetry       bool
	CanDiscover        bool
	CanObserve         bool
	SupportsModel      bool
	SupportsEffort     bool
	SupportsImages     bool
	SupportsResume     bool
	SupportsStreamJSON bool
	SupportsAddDir     bool
}

// registry is the frozen canonical matrix. Order is load-bearing: catalog
// output, role seeds and any enumerated engine list follow agy, codex, dsh,
// mcode.
var registry = [...]Spec{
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

// Normalize trims whitespace and lowercases raw. Known canonical IDs and
// aliases collapse to their canonical ID; an unknown value is returned as the
// normalized raw string, and an empty value stays "".
func Normalize(raw string) string {
	value := normalizeKey(raw)
	if value == "" {
		return ""
	}
	for index := range registry {
		spec := &registry[index]
		if value == spec.ID {
			return spec.ID
		}
		for _, alias := range spec.Aliases {
			if value == alias {
				return spec.ID
			}
		}
	}
	return value
}

// Lookup resolves raw the same way Normalize does and returns a defensive copy
// of the matching Spec. Unknown and empty inputs return the zero Spec and
// false; no capability boolean is ever true for an unknown engine.
func Lookup(raw string) (Spec, bool) {
	value := normalizeKey(raw)
	if value == "" {
		return Spec{}, false
	}
	for index := range registry {
		spec := &registry[index]
		if value == spec.ID {
			return cloneSpec(*spec), true
		}
		for _, alias := range spec.Aliases {
			if value == alias {
				return cloneSpec(*spec), true
			}
		}
	}
	return Spec{}, false
}

// All returns the four canonical specs in deterministic order: agy, codex,
// dsh, mcode. Both the slice and the nested slices are defensive copies, so a
// caller can never mutate the registry.
func All() []Spec {
	out := make([]Spec, len(registry))
	for index := range registry {
		out[index] = cloneSpec(registry[index])
	}
	return out
}

func normalizeKey(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

func cloneSpec(in Spec) Spec {
	out := in
	out.Aliases = cloneStrings(in.Aliases)
	out.HintKeys = cloneStrings(in.HintKeys)
	return out
}

func cloneStrings(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}
