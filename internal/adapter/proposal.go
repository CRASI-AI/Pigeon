package adapter

import (
	"encoding/json"
	"strings"

	"pigeon/internal/protocol"
)

const maxDispatchProposalsPerReply = 3

// dispatchProposalBlock is the JSON shape accepted inside a
// ```pigeon-dispatch fenced block. Unknown keys are ignored so a future
// executor can add explanatory metadata without breaking older readers.
type dispatchProposalBlock struct {
	TargetSlot      string `json:"target_slot"`
	SessionMode     string `json:"session_mode"`
	PermissionTier  string `json:"permission_tier"`
	Title           string `json:"title"`
	Prompt          string `json:"prompt"`
	NativeSessionID string `json:"native_session_id"`
	NativeRef       string `json:"native_ref"`
}

// ExtractDispatchProposals parses up to three pigeon-dispatch fenced JSON
// objects from free-form executor output. It is deliberately forgiving:
// non-dispatch fences, malformed JSON, unterminated blocks and blocks missing
// the required target_slot/prompt are ignored, and no error is ever returned
// to interfere with the normal final-answer path. Semantic permission/session
// validation still happens in the Hub when a proposal is submitted.
func ExtractDispatchProposals(text string) []protocol.HandoffDispatchProposal {
	out := make([]protocol.HandoffDispatchProposal, 0, maxDispatchProposalsPerReply)
	if strings.TrimSpace(text) == "" {
		return out
	}
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	lines := strings.Split(normalized, "\n")
	for i := 0; i < len(lines) && len(out) < maxDispatchProposalsPerReply; {
		fenceChar, fenceLen, language, ok := parseDispatchFenceOpen(lines[i])
		if !ok {
			i++
			continue
		}
		end := i + 1
		for end < len(lines) && !isDispatchFenceClose(lines[end], fenceChar, fenceLen) {
			end++
		}
		if end >= len(lines) {
			// An unterminated fence means the rest of the reply is not a
			// trustworthy block; stop rather than guessing where it ends.
			break
		}
		if strings.EqualFold(language, "pigeon-dispatch") {
			if proposal, ok := parseDispatchProposalBlock(strings.Join(lines[i+1:end], "\n")); ok {
				out = append(out, proposal)
			}
		}
		i = end + 1
	}
	return out
}

func parseDispatchProposalBlock(body string) (protocol.HandoffDispatchProposal, bool) {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" || trimmed[0] != '{' {
		return protocol.HandoffDispatchProposal{}, false
	}
	var block dispatchProposalBlock
	if err := json.Unmarshal([]byte(trimmed), &block); err != nil {
		return protocol.HandoffDispatchProposal{}, false
	}
	targetSlot := strings.TrimSpace(block.TargetSlot)
	prompt := strings.TrimSpace(block.Prompt)
	if targetSlot == "" || prompt == "" {
		return protocol.HandoffDispatchProposal{}, false
	}
	sessionMode := strings.ToLower(strings.TrimSpace(block.SessionMode))
	if sessionMode == "" {
		sessionMode = protocol.HandoffSessionResume
	}
	permission := strings.ToLower(strings.TrimSpace(block.PermissionTier))
	if permission == "" {
		permission = protocol.HandoffPermissionReadOnly
	}
	nativeSessionID := strings.TrimSpace(block.NativeSessionID)
	if nativeSessionID == "" {
		nativeSessionID = strings.TrimSpace(block.NativeRef)
	}
	return protocol.HandoffDispatchProposal{
		TargetSlot:      targetSlot,
		SessionMode:     sessionMode,
		PermissionTier:  permission,
		Title:           strings.TrimSpace(block.Title),
		Prompt:          prompt,
		NativeSessionID: nativeSessionID,
	}, true
}

// parseDispatchFenceOpen recognizes a CommonMark-style fence opener with up
// to three leading spaces. The info string's first token is the language.
func parseDispatchFenceOpen(line string) (byte, int, string, bool) {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	if i >= len(line) {
		return 0, 0, "", false
	}
	fenceChar := line[i]
	if fenceChar != '`' && fenceChar != '~' {
		return 0, 0, "", false
	}
	start := i
	for i < len(line) && line[i] == fenceChar {
		i++
	}
	fenceLen := i - start
	if fenceLen < 3 {
		return 0, 0, "", false
	}
	rest := strings.TrimSpace(line[i:])
	if fenceChar == '`' && strings.Contains(rest, "`") {
		return 0, 0, "", false
	}
	language := rest
	if cut := strings.IndexAny(rest, " \t"); cut >= 0 {
		language = rest[:cut]
	}
	return fenceChar, fenceLen, language, true
}

func isDispatchFenceClose(line string, fenceChar byte, fenceLen int) bool {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	start := i
	for i < len(line) && line[i] == fenceChar {
		i++
	}
	if i-start < fenceLen {
		return false
	}
	return strings.TrimSpace(line[i:]) == ""
}
