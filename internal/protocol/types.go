// Package protocol defines the frozen Pigeon Wave 1 business envelope and
// wire-level helper types. It has no dependency on storage, transport, or a
// model runtime.
package protocol

import (
	"encoding/json"
	"fmt"
	"strings"
)

const Version = "0.1"

const (
	ToolReport   = "report"
	ToolAskHuman = "ask_human"
	ToolGateWait = "gate_wait"
	ToolHandoff  = "handoff"
)

// ToolNames is the complete Wave 1 upstream MCP surface.
var ToolNames = []string{ToolReport, ToolAskHuman, ToolGateWait, ToolHandoff}

// Stable business error codes. Callers may branch on these; messages are
// intentionally short and non-sensitive.
const (
	CodeInvalidJSON            = "INVALID_JSON"
	CodeDuplicateKey           = "DUPLICATE_KEY"
	CodeInvalidArgument        = "INVALID_ARGUMENT"
	CodeUnsupported            = "UNSUPPORTED"
	CodeUnauthenticated        = "UNAUTHENTICATED"
	CodeTokenExpired           = "TOKEN_EXPIRED"
	CodeStopped                = "STOPPED"
	CodeStaleEpoch             = "STALE_EPOCH"
	CodeStaleGeneration        = "STALE_GENERATION"
	CodeIDConflict             = "ID_CONFLICT"
	CodeStaleRev               = "STALE_REV"
	CodeNotFound               = "NOT_FOUND"
	CodeDenied                 = "DENIED"
	CodeSessionBusy            = "SESSION_BUSY"
	CodeRunInactive            = "RUN_INACTIVE"
	CodeBudgetExceeded         = "BUDGET_EXCEEDED"
	CodeLoopDetected           = "LOOP_DETECTED"
	CodeGateRejected           = "GATE_REJECTED"
	CodeGateNotPending         = "GATE_NOT_PENDING"
	CodeGateExpired            = "GATE_EXPIRED"
	CodeGateInvalidated        = "GATE_INVALIDATED"
	CodeGateAlreadyConsumed    = "GATE_ALREADY_CONSUMED"
	CodeSubjectMismatch        = "SUBJECT_MISMATCH"
	CodeArtifactDigestMismatch = "ARTIFACT_DIGEST_MISMATCH"
	CodeArtifactTooLarge       = "ARTIFACT_TOO_LARGE"
	CodeArtifactPathInvalid    = "ARTIFACT_PATH_INVALID"
	CodeArtifactSymlink        = "ARTIFACT_SYMLINK"
	CodeArtifactSizeMismatch   = "ARTIFACT_SIZE_MISMATCH"
	CodeArtifactUnavailable    = "ARTIFACT_UNAVAILABLE"
	CodeLeaseBusy              = "LEASE_BUSY"
	CodeLeaseStale             = "LEASE_STALE"
	CodeLeaseExpired           = "LEASE_EXPIRED"
	CodeLeaseNotFound          = "LEASE_NOT_FOUND"
	CodeUnavailable            = "UNAVAILABLE"
	CodeInternal               = "INTERNAL"
)

// Error is both the JSON error object carried by a receipt and a Go error for
// business-rule failures inside the engine.
type Error struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func E(code, message string) *Error {
	return &Error{Code: code, Message: message}
}

func ER(code, message string) *Error {
	return &Error{Code: code, Message: message, Retryable: true}
}

const (
	StatusOK       = "ok"
	StatusPending  = "pending"
	StatusQueued   = "queued"
	StatusHeld     = "held"
	StatusRejected = "rejected"
	StatusError    = "error"
)

// Receipt is the uniform response for every upstream tool call. Result is a
// JSON object encoded as RawMessage so persisted receipts can be returned byte
// for byte on idempotent replay.
type Receipt struct {
	V         string          `json:"v"`
	MsgID     string          `json:"msg_id,omitempty"`
	ReceiptID string          `json:"receipt_id,omitempty"`
	Status    string          `json:"status"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *Error          `json:"error,omitempty"`
	EventSeq  int64           `json:"event_seq,omitempty"`
}

// IsErrorStatus reports whether an MCP tool result should set isError=true.
func IsErrorStatus(status string) bool {
	return status == StatusError || status == StatusRejected
}

func NewReceipt(msgID, receiptID, status string, result any, eventSeq int64) Receipt {
	r := Receipt{V: Version, MsgID: msgID, ReceiptID: receiptID, Status: status, EventSeq: eventSeq}
	if result != nil {
		b, err := json.Marshal(result)
		if err != nil {
			// Internal result types are all JSON-safe; treat an impossible
			// failure as an explicit internal error instead of emitting junk.
			r.Status = StatusError
			r.Result = nil
			r.Error = E(CodeInternal, "result encoding failed")
			return r
		}
		r.Result = b
	}
	return r
}

func NewErrorReceipt(msgID, receiptID, code, message string, retryable bool) Receipt {
	return Receipt{
		V:         Version,
		MsgID:     msgID,
		ReceiptID: receiptID,
		Status:    StatusError,
		Error:     &Error{Code: code, Message: message, Retryable: retryable},
	}
}

// CloneReceipt returns a value copy safe to hand back to a caller.
func CloneReceipt(r Receipt) Receipt {
	c := r
	if len(r.Result) > 0 {
		c.Result = append(json.RawMessage(nil), r.Result...)
	}
	if r.Error != nil {
		e := *r.Error
		c.Error = &e
	}
	return c
}

// Envelope is the single business envelope shared by all four MCP tools.
type Envelope struct {
	V          string          `json:"v"`
	MsgID      string          `json:"msg_id"`
	MissionID  string          `json:"mission_id"`
	RunID      string          `json:"run_id"`
	SessionID  string          `json:"session_id"`
	Generation int64           `json:"generation"`
	TurnID     string          `json:"turn_id"`
	CausedBy   string          `json:"caused_by"`
	Body       json.RawMessage `json:"body"`
}

// Request is a fully parsed tool call.
type Request struct {
	Envelope
	Tool string
	Hash string
	Body any
}

func (r *Request) MsgIDValue() string { return r.MsgID }

type ReportProgress struct {
	Kind  string `json:"kind"`
	Phase string `json:"phase"`
	Text  string `json:"text"`
}

type ReportArtifact struct {
	Kind       string `json:"kind"`
	StagedPath string `json:"staged_path"`
	Digest     string `json:"digest"`
	MediaType  string `json:"media_type"`
	Size       *int64 `json:"size,omitempty"`
}

type ReportReady struct {
	Kind       string `json:"kind"`
	PackDigest string `json:"pack_digest"`
	ScopeRef   string `json:"scope_ref"`
	NextRef    string `json:"next_ref"`
}

type ReportDone struct {
	Kind        string   `json:"kind"`
	Outcome     string   `json:"outcome"`
	ArtifactIDs []string `json:"artifact_ids"`
	// Wave 7e structured report metadata. All three fields are optional so
	// legacy rows decode unchanged and old producers keep their exact body.
	OutcomeStatus string `json:"outcome_status,omitempty"`
	Origin        string `json:"origin,omitempty"`
	Truncated     bool   `json:"truncated,omitempty"`
}

type AskHuman struct {
	Kind        string   `json:"kind"`
	Question    string   `json:"question"`
	Options     []string `json:"options,omitempty"`
	ProposalRef string   `json:"proposal_ref,omitempty"`
	Reason      string   `json:"reason,omitempty"`
	WaitMS      *int64   `json:"wait_ms,omitempty"`
}

type GateWait struct {
	GateID string `json:"gate_id"`
	WaitMS *int64 `json:"wait_ms,omitempty"`
}

type Handoff struct {
	TargetSlot    string   `json:"target_slot"`
	ObjectiveRef  string   `json:"objective_ref"`
	ArtifactIDs   []string `json:"artifact_ids"`
	AcceptanceRef string   `json:"acceptance_ref"`
	SessionMode   string   `json:"session_mode"`
	// Prompt turns the Wave 1 artifact-only handoff into a cross-role
	// dispatch proposal. It is optional so existing callers remain valid.
	Prompt         string `json:"prompt,omitempty"`
	PermissionTier string `json:"permission_tier,omitempty"`
	NativeRef      string `json:"native_ref,omitempty"`
}

// RPCRequest is the UDS-local wrapper around an MCP tool call. Arguments stays
// raw so the Hub, not the MCP proxy, performs strict duplicate-key and JCS
// validation.
type RPCRequest struct {
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
}

// AdminResponse is the local-only UDS admin envelope. It is defined here so
// the stateless UDS client package does not need to import the server/core.
type AdminResponse struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}

func ValidTool(tool string) bool {
	for _, t := range ToolNames {
		if t == tool {
			return true
		}
	}
	return false
}

func IsSafeRef(s string, max int) bool {
	if s == "" || len(s) > max || strings.TrimSpace(s) != s {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}
