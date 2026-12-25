// Package mcp is Pigeon's stateless stdio MCP proxy. It owns no database,
// never starts another Hub, and forwards each raw tool argument envelope over
// the existing private Unix socket. Only MCP protocol bytes go to stdout.
package mcp

import (
	"context"
	"encoding/json"
	"log"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"pigeon/internal/protocol"
	udsclient "pigeon/internal/uds/client"
)

const ImplementationVersion = "0.1.0"

// NewServer registers exactly the four Wave 1 upstream tools on the official
// MCP Go SDK. The provided token is held only in memory and sent only over UDS.
func NewServer(client *udsclient.Client, token string, logger *log.Logger) *sdk.Server {
	s := sdk.NewServer(&sdk.Implementation{
		Name:    "pigeond-mcp",
		Title:   "Pigeon Upside Tools",
		Version: ImplementationVersion,
	}, &sdk.ServerOptions{
		Capabilities: &sdk.ServerCapabilities{Tools: &sdk.ToolCapabilities{}},
		Instructions: "Pigeon Wave 1 upstream tools. Every call is an idempotent business envelope; " +
			"report, ask_human, gate_wait, and handoff forward to the running pigeond serve over its private UDS.",
	})

	descriptions := map[string]string{
		protocol.ToolReport: "Report progress, stage a verified read-only artifact, report ready, or self-report done. " +
			"A self-reported done never closes a human gate.",
		protocol.ToolAskHuman: "Ask a human a question or request a plan/scope_change/risk decision. " +
			"Creates a gate and waits outside SQLite for at most 20s; timeout returns pending, never approval.",
		protocol.ToolGateWait: "Wait up to 20s for the authoritative state/revision/reply of a gate owned by this session. " +
			"A timeout returns pending and is not an error.",
		protocol.ToolHandoff: "Propose a handoff to another capability slot. Returns queued, held, or rejected after " +
			"root-budget, gate, and A-to-B-to-A fold-back checks.",
	}

	annotations := map[string]*sdk.ToolAnnotations{
		protocol.ToolReport:   {ReadOnlyHint: false, IdempotentHint: true, DestructiveHint: boolPtr(false), OpenWorldHint: boolPtr(false), Title: "Report"},
		protocol.ToolAskHuman: {ReadOnlyHint: false, IdempotentHint: true, DestructiveHint: boolPtr(false), OpenWorldHint: boolPtr(false), Title: "Ask Human"},
		protocol.ToolGateWait: {ReadOnlyHint: true, IdempotentHint: true, DestructiveHint: boolPtr(false), OpenWorldHint: boolPtr(false), Title: "Gate Wait"},
		protocol.ToolHandoff:  {ReadOnlyHint: false, IdempotentHint: true, DestructiveHint: boolPtr(false), OpenWorldHint: boolPtr(false), Title: "Handoff Proposal"},
	}

	for _, name := range protocol.ToolNames {
		toolName := name
		s.AddTool(&sdk.Tool{
			Name:        toolName,
			Title:       annotations[toolName].Title,
			Description: descriptions[toolName],
			InputSchema: inputSchema(toolName),
			Annotations: annotations[toolName],
		}, makeHandler(client, token, toolName, logger))
	}
	return s
}

func boolPtr(v bool) *bool { return &v }

func makeHandler(client *udsclient.Client, token, tool string, logger *log.Logger) sdk.ToolHandler {
	return func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		var raw json.RawMessage
		if req != nil && req.Params != nil {
			raw = append(json.RawMessage(nil), req.Params.Arguments...)
		}
		if len(raw) == 0 {
			raw = json.RawMessage(`{}`)
		}
		receipt, err := client.CallTool(ctx, token, tool, raw)
		if err != nil {
			if logger != nil {
				logger.Printf("pigeon mcp: %s upstream unavailable: %v", tool, err)
			}
			receipt = protocol.NewErrorReceipt("", "", protocol.CodeUnavailable, "pigeond is unavailable", true)
		}
		body, merr := json.Marshal(receipt)
		if merr != nil {
			receipt = protocol.NewErrorReceipt("", "", protocol.CodeInternal, "receipt could not be encoded", false)
			body, _ = json.Marshal(receipt)
		}
		return &sdk.CallToolResult{
			Content:           []sdk.Content{&sdk.TextContent{Text: string(body)}},
			StructuredContent: json.RawMessage(body),
			IsError:           protocol.IsErrorStatus(receipt.Status),
		}, nil
	}
}

func envelopeSchema(body any) map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required": []string{
			"v", "msg_id", "mission_id", "run_id", "session_id", "generation", "turn_id", "caused_by", "body",
		},
		"properties": map[string]any{
			"v":          map[string]any{"type": "string", "const": protocol.Version},
			"msg_id":     map[string]any{"type": "string", "minLength": 1, "maxLength": 128},
			"mission_id": map[string]any{"type": "string", "minLength": 1, "maxLength": 128},
			"run_id":     map[string]any{"type": "string", "minLength": 1, "maxLength": 128},
			"session_id": map[string]any{"type": "string", "minLength": 1, "maxLength": 128},
			"generation": map[string]any{"type": "integer", "minimum": 1},
			"turn_id":    map[string]any{"type": "string", "minLength": 1, "maxLength": 128},
			"caused_by":  map[string]any{"type": "string", "minLength": 1, "maxLength": 128},
			"body":       body,
		},
	}
}

func inputSchema(tool string) map[string]any {
	switch tool {
	case protocol.ToolReport:
		return envelopeSchema(map[string]any{
			"type": "object",
			"oneOf": []any{
				map[string]any{
					"type": "object", "additionalProperties": false, "required": []string{"kind", "phase", "text"},
					"properties": map[string]any{
						"kind":  map[string]any{"const": "progress"},
						"phase": map[string]any{"type": "string", "minLength": 1, "maxLength": 80},
						"text":  map[string]any{"type": "string", "minLength": 1, "maxLength": 32768},
					},
				},
				map[string]any{
					"type": "object", "additionalProperties": false,
					"required": []string{"kind", "staged_path", "digest", "media_type"},
					"properties": map[string]any{
						"kind":        map[string]any{"const": "artifact"},
						"staged_path": map[string]any{"type": "string", "minLength": 1, "maxLength": 4096},
						"digest":      map[string]any{"type": "string", "pattern": "^[0-9a-f]{64}$"},
						"media_type":  map[string]any{"type": "string", "minLength": 3, "maxLength": 127},
						"size":        map[string]any{"type": "integer", "minimum": 0},
					},
				},
				map[string]any{
					"type": "object", "additionalProperties": false,
					"required": []string{"kind", "pack_digest", "scope_ref", "next_ref"},
					"properties": map[string]any{
						"kind":        map[string]any{"const": "ready"},
						"pack_digest": map[string]any{"type": "string", "pattern": "^[0-9a-f]{64}$"},
						"scope_ref":   map[string]any{"type": "string"},
						"next_ref":    map[string]any{"type": "string"},
					},
				},
				map[string]any{
					"type": "object", "additionalProperties": false,
					"required": []string{"kind", "outcome", "artifact_ids"},
					"properties": map[string]any{
						"kind":    map[string]any{"const": "done"},
						"outcome": map[string]any{"type": "string"},
						"artifact_ids": map[string]any{
							"type": "array", "maxItems": 64, "items": map[string]any{"type": "string"},
						},
					},
				},
			},
		})
	case protocol.ToolAskHuman:
		return envelopeSchema(map[string]any{
			"type": "object", "additionalProperties": false, "required": []string{"kind", "question"},
			"properties": map[string]any{
				"kind":     map[string]any{"type": "string", "enum": []string{"question", "plan", "scope_change", "risk"}},
				"question": map[string]any{"type": "string", "minLength": 1, "maxLength": 16384},
				"options": map[string]any{
					"type": "array", "maxItems": 20,
					"items": map[string]any{"type": "string", "minLength": 1, "maxLength": 200},
				},
				"proposal_ref": map[string]any{"type": "string"},
				"reason":       map[string]any{"type": "string"},
				"wait_ms":      map[string]any{"type": "integer", "minimum": 0, "maximum": 20000},
			},
		})
	case protocol.ToolGateWait:
		return envelopeSchema(map[string]any{
			"type": "object", "additionalProperties": false, "required": []string{"gate_id"},
			"properties": map[string]any{
				"gate_id": map[string]any{"type": "string"},
				"wait_ms": map[string]any{"type": "integer", "minimum": 0, "maximum": 20000},
			},
		})
	case protocol.ToolHandoff:
		return envelopeSchema(map[string]any{
			"type": "object", "additionalProperties": false,
			"required": []string{"target_slot", "objective_ref", "artifact_ids", "acceptance_ref", "session_mode"},
			"properties": map[string]any{
				"target_slot":    map[string]any{"type": "string", "pattern": "^[a-z][a-z0-9._-]{0,63}$"},
				"objective_ref":  map[string]any{"type": "string"},
				"artifact_ids":   map[string]any{"type": "array", "minItems": 1, "maxItems": 64, "items": map[string]any{"type": "string"}},
				"acceptance_ref": map[string]any{"type": "string"},
				"session_mode":   map[string]any{"type": "string", "enum": []string{"new", "resume"}},
			},
		})
	default:
		return envelopeSchema(map[string]any{"type": "object"})
	}
}
