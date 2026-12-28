package protocol

import (
	"encoding/json"
	"regexp"
	"strings"
)

var (
	digestRE    = regexp.MustCompile(`^[0-9a-f]{64}$`)
	mediaTypeRE = regexp.MustCompile(`^[a-z0-9][a-z0-9!#$&^_.+-]{0,63}/[a-z0-9][a-z0-9!#$&^_.+-]{0,63}$`)
	slotRE      = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,63}$`)
	// Workspace keys travel in an authenticated URL path segment. Restricting
	// the grammar keeps route parsing unambiguous and also accepts the legacy
	// "repo:name" style used by existing missions.
	workspaceKeyRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
)

// ValidSlot reports whether s is a safe capability-slot identifier. The
// grammar is shared by command handlers and handoff proposals.
func ValidSlot(s string) bool { return slotRE.MatchString(s) }

// ValidWorkspaceKey reports whether s is a safe workspace binding key.
func ValidWorkspaceKey(s string) bool { return workspaceKeyRE.MatchString(s) }

// ValidNativeSessionRef reports whether s can be mounted as a control-plane
// native session reference. It must be a non-empty safe reference without path
// separators so no filesystem path can ever leave the Hub through snapshots,
// receipts or events.
func ValidNativeSessionRef(s string) bool {
	return s != "" && IsSafeRef(s, 256) && !strings.ContainsAny(s, `/\`)
}

// ValidWorkspacePermission reports whether permission is one of the two
// persisted default tiers. elevated_once is deliberately never a default.
func ValidWorkspacePermission(permission string) bool {
	return permission == WorkspacePermissionReadOnly || permission == WorkspacePermissionWorkspace
}

func validText(s string, maxBytes int) bool {
	return strings.TrimSpace(s) != "" && len(s) <= maxBytes
}

func validDigest(s string) bool { return digestRE.MatchString(s) }

func validUniqueRefs(ids []string, min, max int) bool {
	if len(ids) < min || len(ids) > max {
		return false
	}
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if !IsSafeRef(id, 128) {
			return false
		}
		if _, ok := seen[id]; ok {
			return false
		}
		seen[id] = struct{}{}
	}
	return true
}

func waitValue(p *int64, def int64) (int64, *Error) {
	v := def
	if p != nil {
		v = *p
	}
	if v < 0 || v > 20000 {
		return 0, E(CodeInvalidArgument, "wait_ms must be between 0 and 20000")
	}
	return v, nil
}

func bodyObject(data []byte) (map[string]any, *Error) {
	v, e := ParseStrictJSON(data)
	if e != nil {
		return nil, e
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, E(CodeInvalidArgument, "body must be a JSON object")
	}
	return m, nil
}

func bodyKind(m map[string]any) (string, *Error) {
	v, ok := m["kind"]
	if !ok {
		return "", E(CodeInvalidArgument, "body.kind is required")
	}
	s, ok := v.(string)
	if !ok || !IsSafeRef(s, 64) {
		return "", E(CodeInvalidArgument, "body.kind must be a short string")
	}
	return s, nil
}

// DecodeRequest rigorously parses one tool call. The returned Hash covers the
// canonical tool wrapper, including all arguments and the protocol version
// carried inside the envelope.
func DecodeRequest(tool string, raw []byte) (*Request, *Error) {
	if !ValidTool(tool) {
		return nil, E(CodeUnsupported, "unsupported tool")
	}
	generic, e := ParseStrictJSON(raw)
	if e != nil {
		return nil, e
	}
	gm, ok := generic.(map[string]any)
	if !ok {
		return nil, E(CodeInvalidArgument, "arguments must be a JSON object")
	}
	// Envelope.Body is raw on purpose; duplicate checking has already covered
	// the whole document, and the body is decoded separately below.
	var env Envelope
	if e := StrictDecode(raw, &env); e != nil {
		return nil, e
	}
	if e := validateEnvelope(&env); e != nil {
		return nil, e
	}
	bodyMap, e := bodyObject(env.Body)
	if e != nil {
		return nil, e
	}
	kind := ""
	if tool == ToolReport || tool == ToolAskHuman {
		var ke *Error
		kind, ke = bodyKind(bodyMap)
		if ke != nil {
			return nil, ke
		}
	}
	req := &Request{Envelope: env, Tool: tool}

	switch tool {
	case ToolReport:
		switch kind {
		case "progress":
			var b ReportProgress
			if e := StrictDecode(env.Body, &b); e != nil {
				return nil, e
			}
			if !IsSafeRef(b.Phase, 80) || !validText(b.Text, 32*1024) {
				return nil, E(CodeInvalidArgument, "progress requires a valid phase and bounded non-empty text")
			}
			req.Body = &b
		case "artifact":
			var b ReportArtifact
			if e := StrictDecode(env.Body, &b); e != nil {
				return nil, e
			}
			if !IsSafeRef(b.StagedPath, 4096) || !validDigest(b.Digest) || !mediaTypeRE.MatchString(b.MediaType) {
				return nil, E(CodeInvalidArgument, "artifact requires staged_path, a lowercase sha256 digest, and a valid media_type")
			}
			if b.Size != nil && *b.Size < 0 {
				return nil, E(CodeInvalidArgument, "artifact size cannot be negative")
			}
			req.Body = &b
		case "ready":
			var b ReportReady
			if e := StrictDecode(env.Body, &b); e != nil {
				return nil, e
			}
			if !validDigest(b.PackDigest) || !IsSafeRef(b.ScopeRef, 256) || !IsSafeRef(b.NextRef, 256) {
				return nil, E(CodeInvalidArgument, "ready requires pack_digest, scope_ref, and next_ref")
			}
			req.Body = &b
		case "done":
			var b ReportDone
			if e := StrictDecode(env.Body, &b); e != nil {
				return nil, e
			}
			if !IsSafeRef(b.Outcome, 200) || !validUniqueRefs(b.ArtifactIDs, 0, 64) {
				return nil, E(CodeInvalidArgument, "done requires outcome and unique artifact_ids")
			}
			req.Body = &b
		default:
			return nil, E(CodeUnsupported, "unsupported report kind")
		}
	case ToolAskHuman:
		switch kind {
		case "question", "plan", "scope_change", "risk":
		default:
			return nil, E(CodeUnsupported, "unsupported ask_human kind")
		}
		var b AskHuman
		if e := StrictDecode(env.Body, &b); e != nil {
			return nil, e
		}
		if !validText(b.Question, 16*1024) {
			return nil, E(CodeInvalidArgument, "question must be non-empty and bounded")
		}
		if len(b.Options) > 20 {
			return nil, E(CodeInvalidArgument, "too many options")
		}
		seenOptions := map[string]struct{}{}
		for _, opt := range b.Options {
			trimmed := strings.TrimSpace(opt)
			if trimmed == "" || len(opt) > 200 {
				return nil, E(CodeInvalidArgument, "options must be short non-empty strings")
			}
			if _, dup := seenOptions[trimmed]; dup {
				return nil, E(CodeInvalidArgument, "options must be unique")
			}
			seenOptions[trimmed] = struct{}{}
		}
		if b.Kind != "question" && !IsSafeRef(b.ProposalRef, 256) {
			return nil, E(CodeInvalidArgument, "proposal_ref is required for plan, scope_change, and risk")
		}
		if b.ProposalRef != "" && !IsSafeRef(b.ProposalRef, 256) {
			return nil, E(CodeInvalidArgument, "proposal_ref is invalid")
		}
		if b.Reason != "" && !validText(b.Reason, 8*1024) {
			return nil, E(CodeInvalidArgument, "reason is too long")
		}
		if _, e := waitValue(b.WaitMS, 20000); e != nil {
			return nil, e
		}
		req.Body = &b
	case ToolGateWait:
		var b GateWait
		if e := StrictDecode(env.Body, &b); e != nil {
			return nil, e
		}
		if !IsSafeRef(b.GateID, 128) {
			return nil, E(CodeInvalidArgument, "gate_id is required")
		}
		if _, e := waitValue(b.WaitMS, 0); e != nil {
			return nil, e
		}
		req.Body = &b
	case ToolHandoff:
		var b Handoff
		if e := StrictDecode(env.Body, &b); e != nil {
			return nil, e
		}
		if !slotRE.MatchString(b.TargetSlot) || !IsSafeRef(b.ObjectiveRef, 256) || !IsSafeRef(b.AcceptanceRef, 256) {
			return nil, E(CodeInvalidArgument, "handoff requires valid target_slot, objective_ref, and acceptance_ref")
		}
		if b.SessionMode != "new" && b.SessionMode != "resume" {
			return nil, E(CodeInvalidArgument, "session_mode must be new or resume")
		}
		if len(b.Prompt) > MaxHandoffPromptBytes {
			return nil, E(CodeInvalidArgument, "handoff prompt is too long")
		}
		switch strings.ToLower(strings.TrimSpace(b.PermissionTier)) {
		case "", HandoffPermissionReadOnly, HandoffPermissionWorkspace, HandoffPermissionElevatedOnce:
		default:
			return nil, E(CodeInvalidArgument, "permission_tier must be readonly, workspace, or elevated_once")
		}
		if b.NativeRef != "" && !ValidNativeSessionRef(b.NativeRef) {
			return nil, E(CodeInvalidArgument, "native_ref is invalid")
		}
		promptMode := strings.TrimSpace(b.Prompt) != ""
		if promptMode {
			// A prompt-based proposal still accepts attached evidence, but
			// evidence is no longer mandatory. The legacy artifact-only
			// Wave 1 contract keeps its stricter requirement below.
			if !validUniqueRefs(b.ArtifactIDs, 0, 64) {
				return nil, E(CodeInvalidArgument, "handoff artifact_ids must be unique safe references")
			}
		} else if !validUniqueRefs(b.ArtifactIDs, 1, 64) {
			return nil, E(CodeInvalidArgument, "handoff requires prompt or one or more unique artifact_ids")
		}
		req.Body = &b
	}

	hash, e := RequestHash(tool, gm)
	if e != nil {
		return nil, e
	}
	req.Hash = hash
	return req, nil
}

func validateEnvelope(env *Envelope) *Error {
	if env.V != Version {
		return E(CodeUnsupported, "unsupported protocol version")
	}
	if !IsSafeRef(env.MsgID, 128) || !IsSafeRef(env.MissionID, 128) ||
		!IsSafeRef(env.RunID, 128) || !IsSafeRef(env.SessionID, 128) ||
		!IsSafeRef(env.TurnID, 128) || !IsSafeRef(env.CausedBy, 128) {
		return E(CodeInvalidArgument, "envelope identifiers must be non-empty short references")
	}
	if env.Generation <= 0 {
		return E(CodeInvalidArgument, "generation must be positive")
	}
	if len(env.Body) == 0 {
		return E(CodeInvalidArgument, "body is required")
	}
	// Body must be a JSON object. Reuse the already-validated parser so a
	// duplicate key in body is reported with the duplicate-key code.
	if _, e := bodyObject(env.Body); e != nil {
		return e
	}
	return nil
}

// UnmarshalReceipt decodes a persisted receipt. It is kept here so tests and
// storage code use one definition of the wire shape.
func UnmarshalReceipt(data []byte) (Receipt, error) {
	var r Receipt
	err := json.Unmarshal(data, &r)
	return r, err
}
