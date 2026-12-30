package protocol

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

// Snapshot is the single-read-transaction view consumed by both SwiftUI
// clients. It intentionally carries only control-plane identity: no bearer
// tokens, token hashes, host paths or quota balances.
type Snapshot struct {
	V                 string             `json:"v"`
	StreamID          string             `json:"stream_id"`
	HighWater         int64              `json:"high_water"`
	GeneratedAt       string             `json:"generated_at"`
	Control           SnapshotControl    `json:"control"`
	Missions          []MissionSnapshot  `json:"missions"`
	Sessions          []SessionSnapshot  `json:"sessions"`
	Gates             []GateSnapshot     `json:"gates"`
	Roles             []RoleProfile      `json:"roles,omitempty"`
	WorkspaceBindings []WorkspaceBinding `json:"workspace_bindings"`
}

type SnapshotControl struct {
	StreamID string `json:"stream_id"`
	Epoch    int64  `json:"epoch"`
	Stopped  bool   `json:"stopped"`
	Rev      int64  `json:"rev"`
}

// RoleProfile is one customizable seat definition. Timestamps are RFC3339
// strings like the rest of the client-visible protocol.
type RoleProfile struct {
	Slot                   string `json:"slot"`
	DisplayName            string `json:"display_name"`
	Description            string `json:"description,omitempty"`
	ColorToken             string `json:"color_token"`
	ProviderKind           string `json:"provider_kind,omitempty"`
	DefaultModel           string `json:"default_model,omitempty"`
	DefaultReasoningEffort string `json:"default_reasoning_effort,omitempty"`
	DefaultPermission      string `json:"default_permission,omitempty"`
	DefaultSessionMode     string `json:"default_session_mode,omitempty"`
	SortOrder              int    `json:"sort_order"`
	Enabled                bool   `json:"enabled"`
	Rev                    int64  `json:"rev"`
	CreatedAt              string `json:"created_at"`
	UpdatedAt              string `json:"updated_at"`
}

type MissionSnapshot struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	WorkspaceKey string `json:"workspace_key"`
	TemplateRef  string `json:"template_ref"`
	LedgerRev    int64  `json:"ledger_rev"`
	State        string `json:"state"`
	Rev          int64  `json:"rev"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`
}

type SessionSnapshot struct {
	ID           string `json:"id"`
	MissionID    string `json:"mission_id"`
	Slot         string `json:"slot"`
	Generation   int64  `json:"generation"`
	Active       bool   `json:"active"`
	ActorID      string `json:"actor_id"`
	State        string `json:"state"`
	RunID        string `json:"run_id,omitempty"`
	ActiveTurnID string `json:"active_turn_id,omitempty"`
	NativeRef    string `json:"native_ref,omitempty"`
	Rev          int64  `json:"rev"`
	UpdatedAt    string `json:"updated_at"`
}

// GateSnapshot mirrors the core GateView card state plus its mission binding.
type GateSnapshot struct {
	GateID         string   `json:"gate_id"`
	MissionID      string   `json:"mission_id"`
	RunID          string   `json:"run_id,omitempty"`
	Kind           string   `json:"kind"`
	State          string   `json:"state"`
	Rev            int64    `json:"rev"`
	Blocked        bool     `json:"blocked"`
	Subject        string   `json:"subject"`
	ExpiresAt      string   `json:"expires_at,omitempty"`
	Question       string   `json:"question,omitempty"`
	Options        []string `json:"options,omitempty"`
	ProposalRef    string   `json:"proposal_ref,omitempty"`
	Reason         string   `json:"reason,omitempty"`
	Decision       string   `json:"decision,omitempty"`
	ReplyText      string   `json:"reply_text"`
	SelectedOption string   `json:"selected_option"`
	DeciderID      string   `json:"decider_id,omitempty"`
	DecidedAt      string   `json:"decided_at,omitempty"`
}

// EventView is one row of the global, monotonically sequenced event log.
type EventView struct {
	Seq        int64           `json:"seq"`
	MissionID  string          `json:"mission_id,omitempty"`
	Kind       string          `json:"kind"`
	EntityRef  string          `json:"entity_ref"`
	EntityRev  int64           `json:"entity_rev"`
	OpID       string          `json:"op_id,omitempty"`
	Projection json.RawMessage `json:"projection,omitempty"`
	At         string          `json:"at"`
}

type EventsBatch struct {
	V         string      `json:"v"`
	StreamID  string      `json:"stream_id"`
	After     int64       `json:"after"`
	HighWater int64       `json:"high_water"`
	HasMore   bool        `json:"has_more"`
	Events    []EventView `json:"events"`
}

// PushMetadata is the neutral, bounded structured summary used to render a
// lock-screen notification. By default it carries only identity and
// classification fields: never chat text, questions, options, reasons, paths,
// error details, balances or tokens. Preview is an optional, explicitly
// requested raw candidate (bounded by the core layer and force-sanitized by
// internal/apns) used only when the local summary preview mode is enabled.
type PushMetadata struct {
	MissionTitle   string `json:"mission_title,omitempty"`
	WorkspaceKey   string `json:"workspace_key,omitempty"`
	RoleName       string `json:"role_name,omitempty"`
	TargetRoleName string `json:"target_role_name,omitempty"`
	GateKind       string `json:"gate_kind,omitempty"`
	OutcomeStatus  string `json:"outcome_status,omitempty"`
	ArtifactCount  int    `json:"artifact_count,omitempty"`
	Preview        string `json:"preview,omitempty"`
}

// ArtifactPreview is a bounded, read-only text view of an immutable object.
type ArtifactPreview struct {
	V             string `json:"v"`
	ArtifactID    string `json:"artifact_id"`
	MissionID     string `json:"mission_id"`
	MediaType     string `json:"media_type"`
	Digest        string `json:"sha256"`
	Bytes         int64  `json:"bytes"`
	Preview       string `json:"preview"`
	PreviewBytes  int    `json:"preview_bytes"`
	PreviewSHA256 string `json:"preview_sha256"`
	Truncated     bool   `json:"truncated"`
}

// MessageView is the client-safe projection of a chat message.
type MessageView struct {
	ID        string          `json:"id"`
	MissionID string          `json:"mission_id"`
	RunID     string          `json:"run_id,omitempty"`
	SessionID string          `json:"session_id,omitempty"`
	TurnID    string          `json:"turn_id,omitempty"`
	AuthorID  string          `json:"author_id"`
	Kind      string          `json:"kind"`
	Body      json.RawMessage `json:"body"`
	EntityRef string          `json:"entity_ref,omitempty"`
	ReplyTo   string          `json:"reply_to,omitempty"`
	OpID      string          `json:"op_id,omitempty"`
	CreatedAt string          `json:"created_at"`
}

// MessageList is the bounded, read-only mission chat-history response used by
// the native clients' initial hydration path. Messages are the newest limit
// entries for the mission in chronological order; has_more reports whether an
// older message exists beyond that window. high_water is the global event
// cursor captured in the same read transaction.
type MessageList struct {
	V         string        `json:"v"`
	StreamID  string        `json:"stream_id"`
	MissionID string        `json:"mission_id"`
	Limit     int           `json:"limit"`
	HighWater int64         `json:"high_water"`
	HasMore   bool          `json:"has_more"`
	Messages  []MessageView `json:"messages"`
}

// DeviceView never contains the bearer token or its digest.
type DeviceView struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Platform   string `json:"platform"`
	APNSToken  string `json:"apns_token,omitempty"`
	RevokedAt  string `json:"revoked_at,omitempty"`
	LastSeenAt string `json:"last_seen_at,omitempty"`
	Active     bool   `json:"active"`
}

// Pairing is returned once by the local admin command. Only its SHA-256
// digest is persisted; the plaintext code is never logged.
type Pairing struct {
	Code       string `json:"code"`
	ExpiresAt  string `json:"expires_at"`
	TTLSeconds int64  `json:"ttl_seconds"`
}

type PairCompleteRequest struct {
	Code     string `json:"code"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
}

type PairCompleteResponse struct {
	V      string     `json:"v"`
	Device DeviceView `json:"device"`
	Token  string     `json:"token"`
}

// UpdateAPNSRequest is the body of POST /v0/devices/apns. It intentionally
// carries no device id: the handler only ever updates the device that
// authenticated the request. An empty apns_token clears the stored token.
type UpdateAPNSRequest struct {
	APNSToken string `json:"apns_token"`
}

// DeviceCommand is the single mutation envelope of POST /v0/commands. Every
// action carries msg_id (idempotency) and expected_rev (optimistic concurrency).
// expected_rev means: create_mission -> 0; post/dispatch -> missions.rev;
// decide -> gates.rev; rearm -> control.rev (with expected_epoch).
type DeviceCommand struct {
	V                          string            `json:"v,omitempty"`
	MsgID                      string            `json:"msg_id"`
	Action                     string            `json:"action"`
	ExpectedRev                int64             `json:"expected_rev"`
	MissionID                  string            `json:"mission_id,omitempty"`
	Title                      string            `json:"title,omitempty"`
	WorkspaceKey               string            `json:"workspace_key,omitempty"`
	TemplateRef                string            `json:"template_ref,omitempty"`
	Text                       string            `json:"text,omitempty"`
	GateID                     string            `json:"gate_id,omitempty"`
	Subject                    string            `json:"subject,omitempty"`
	Decision                   string            `json:"decision,omitempty"`
	ReplyText                  string            `json:"reply_text,omitempty"`
	SelectedOption             string            `json:"selected_option,omitempty"`
	Slot                       string            `json:"slot,omitempty"`
	ObjectiveRef               string            `json:"objective_ref,omitempty"`
	ExpectedEpoch              int64             `json:"expected_epoch,omitempty"`
	DisplayName                string            `json:"display_name,omitempty"`
	Description                string            `json:"description,omitempty"`
	ColorToken                 string            `json:"color_token,omitempty"`
	ProviderKind               string            `json:"provider_kind,omitempty"`
	DefaultModel               string            `json:"default_model,omitempty"`
	DefaultReasoningEffort     string            `json:"default_reasoning_effort,omitempty"`
	DefaultPermission          string            `json:"default_permission,omitempty"`
	DefaultSessionMode         string            `json:"default_session_mode,omitempty"`
	SortOrder                  *int              `json:"sort_order,omitempty"`
	Enabled                    *bool             `json:"enabled,omitempty"`
	PermissionTier             string            `json:"permission_tier,omitempty"`
	NativeRef                  string            `json:"native_ref,omitempty"`
	Model                      string            `json:"model,omitempty"`
	ReasoningEffort            string            `json:"reasoning_effort,omitempty"`
	AttachmentIDs              []string          `json:"attachment_ids,omitempty"`
	WorkspacePrimaryPath       string            `json:"workspace_primary_path,omitempty"`
	WorkspaceExtraPaths        []string          `json:"workspace_extra_paths,omitempty"`
	WorkspaceProviderHints     map[string]string `json:"workspace_provider_hints,omitempty"`
	WorkspaceDefaultPermission string            `json:"workspace_default_permission,omitempty"`
}

const (
	CommandCreateMission   = "create_mission"
	CommandRenameMission   = "rename_mission"
	CommandPost            = "post"
	CommandDispatch        = "dispatch"
	CommandDecide          = "decide"
	CommandRearm           = "rearm"
	CommandArchiveMission  = "archive_mission"
	CommandDeleteMission   = "delete_mission"
	CommandUpsertRole      = "upsert_role"
	CommandDeleteRole      = "delete_role"
	CommandUpsertWorkspace = "upsert_workspace"
	CommandDeleteWorkspace = "delete_workspace"
	CommandBindSession     = "bind_session"
	CommandUnbindSession   = "unbind_session"
)

var CommandActions = []string{
	CommandCreateMission, CommandRenameMission, CommandPost, CommandDispatch, CommandDecide, CommandRearm,
	CommandArchiveMission, CommandDeleteMission,
	CommandUpsertRole, CommandDeleteRole,
	CommandUpsertWorkspace, CommandDeleteWorkspace,
	CommandBindSession, CommandUnbindSession,
}

func ValidCommandAction(action string) bool {
	for _, a := range CommandActions {
		if a == action {
			return true
		}
	}
	return false
}

// CommandResponse is the uniform device-command receipt.
type CommandResponse struct {
	V        string          `json:"v"`
	MsgID    string          `json:"msg_id,omitempty"`
	Status   string          `json:"status"`
	Result   json.RawMessage `json:"result,omitempty"`
	Error    *Error          `json:"error,omitempty"`
	EventSeq int64           `json:"event_seq,omitempty"`
	Replay   bool            `json:"replay,omitempty"`
}

// QuotaWindow is one subscription window. RemainingPercent is always a
// remaining fraction (not a currency balance) so clients cannot confuse the
// two concepts.
type QuotaWindow struct {
	Name             string  `json:"name"`
	ID               string  `json:"id,omitempty"`
	Group            string  `json:"group,omitempty"`
	RemainingPercent float64 `json:"remaining_percent"`
	ResetsAt         string  `json:"resets_at,omitempty"`
}

// QuotaSnapshot is the unified read-only quota shape shared by every native
// Provider. status is one of ok, stale, unavailable or unconfigured.
type QuotaSnapshot struct {
	Slot      string        `json:"slot"`
	Provider  string        `json:"provider"`
	Status    string        `json:"status"`
	Windows   []QuotaWindow `json:"windows"`
	Balance   *float64      `json:"balance,omitempty"`
	Currency  string        `json:"currency,omitempty"`
	SampledAt string        `json:"sampled_at,omitempty"`
	ExpiresAt string        `json:"expires_at,omitempty"`
	Source    string        `json:"source"`
	Note      string        `json:"note,omitempty"`
}

// QuotaHTTPClient and the narrow transport aliases below expose the standard
// library client to native quota providers without making internal/quota
// import net/http directly. The aliases also let offline quota fixtures use
// httptest with plain protocol types.
type QuotaHTTPClient = *http.Client
type QuotaRoundTripper = http.RoundTripper
type QuotaHTTPRequest = http.Request
type QuotaHTTPResponse = http.Response
type QuotaResponseWriter = http.ResponseWriter

// NewQuotaHTTPClient returns an empty standard library client. Callers may
// set its Transport or Timeout before passing it to a quota Provider.
func NewQuotaHTTPClient() QuotaHTTPClient {
	return &http.Client{}
}

// QuotaDefaultTransport returns the process-wide standard library transport,
// including its environment proxy and connection-pool behavior.
func QuotaDefaultTransport() QuotaRoundTripper {
	return http.DefaultTransport
}

const quotaHTTPMaxBody = 1 << 20

// ErrQuotaInvalidJSON marks a successful HTTP response whose body could not
// be decoded into the provider's expected shape.
var ErrQuotaInvalidJSON = errors.New("quota response was not valid JSON")

// FetchQuotaJSON performs one bounded, read-only JSON GET. The bearer token is
// sent only in the request header and is never copied into returned errors.
// A nil client uses http.DefaultClient; callers bound the request with ctx.
// Non-2xx responses return their status code and a nil error, leaving the
// provider to choose a sanitized diagnostic.
func FetchQuotaJSON(ctx context.Context, client QuotaHTTPClient, endpoint, bearer string, out any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, errors.New("invalid quota endpoint")
	}
	req.Header.Set("Accept", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, errors.New("quota request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return resp.StatusCode, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, quotaHTTPMaxBody+1))
	if err != nil {
		return resp.StatusCode, errors.New("quota response could not be read")
	}
	if len(body) > quotaHTTPMaxBody {
		return resp.StatusCode, errors.New("quota response was too large")
	}
	if err := json.Unmarshal(body, out); err != nil {
		return resp.StatusCode, ErrQuotaInvalidJSON
	}
	return resp.StatusCode, nil
}

type QuotaList struct {
	V           string          `json:"v"`
	GeneratedAt string          `json:"generated_at"`
	Quotas      []QuotaSnapshot `json:"quotas"`
}

const (
	QuotaStatusOK           = "ok"
	QuotaStatusStale        = "stale"
	QuotaStatusUnavailable  = "unavailable"
	QuotaStatusUnconfigured = "unconfigured"
)
