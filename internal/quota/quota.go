// Package quota contains Pigeon's zero-dependency, read-only quota Providers.
// It is deliberately isolated from the message, ledger and workspace domain:
// nothing here imports internal/core, internal/store, internal/api or the MCP
// proxy. All Providers return a cached snapshot and never block callers.
package quota

import (
	"context"

	"pigeon/internal/protocol"
)

// Provider is the frozen single-method surface. Implementations must honour
// ctx deadlines and must never persist or log credentials.
type Provider interface {
	Snapshot(ctx context.Context) protocol.QuotaSnapshot
}

// EmptyProvider is a safe placeholder used when no native source is wired.
// It always reports unconfigured and never fabricates a balance.
type EmptyProvider struct {
	ProviderName string
	Note         string
}

func (p EmptyProvider) Snapshot(context.Context) protocol.QuotaSnapshot {
	name := p.ProviderName
	if name == "" {
		name = "empty"
	}
	note := p.Note
	if note == "" {
		note = "no native quota source is configured"
	}
	return protocol.QuotaSnapshot{
		Provider: name, Status: protocol.QuotaStatusUnconfigured,
		Windows: []protocol.QuotaWindow{}, Source: "unconfigured", Note: note,
	}
}

func (EmptyProvider) unconfigured() bool { return true }
