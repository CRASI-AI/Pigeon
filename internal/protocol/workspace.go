package protocol

// EngineModelOption is one read-only model choice reported by an execution
// engine catalog. IDs are opaque neutral strings; core never interprets them.
type EngineModelOption struct {
	ID            string   `json:"id"`
	DisplayName   string   `json:"display_name"`
	DefaultEffort string   `json:"default_effort,omitempty"`
	Efforts       []string `json:"efforts,omitempty"`
}

// EngineCatalogEntry describes one engine's read-only model and reasoning
// capabilities. Providers scan their own local catalogs; the control plane
// relays the result without adding any provider-specific names.
type EngineCatalogEntry struct {
	Provider       string              `json:"provider"`
	SupportsModel  bool                `json:"supports_model"`
	SupportsEffort bool                `json:"supports_effort"`
	SupportsImages bool                `json:"supports_images"`
	DefaultEfforts []string            `json:"default_efforts,omitempty"`
	Models         []EngineModelOption `json:"models"`
	Note           string              `json:"note,omitempty"`
}

// EngineCatalog is the authenticated read response for
// GET /v0/engines/catalog.
type EngineCatalog struct {
	V           string               `json:"v"`
	GeneratedAt string               `json:"generated_at"`
	Engines     []EngineCatalogEntry `json:"engines"`
}

// UploadedAttachment is the receipt returned by the authenticated image
// upload endpoint. It is deliberately metadata-only and never contains bytes
// or host paths.
type UploadedAttachment struct {
	ID        string `json:"id"`
	MediaType string `json:"media_type"`
	Bytes     int64  `json:"bytes"`
	Digest    string `json:"digest"`
}

// ImageAttachment is the in-memory image passed from the Hub to the adapter
// manager. Data is never serialized or logged.
type ImageAttachment struct {
	ID        string `json:"-"`
	MediaType string `json:"-"`
	Digest    string `json:"-"`
	Bytes     int64  `json:"-"`
	Data      []byte `json:"-"`
}

// WorkspaceBinding is the authenticated control-plane view of one local
// project binding. Paths and provider hints are persisted only in the local
// Hub SQLite database and are never part of a push notification payload.
type WorkspaceBinding struct {
	WorkspaceKey      string            `json:"workspace_key"`
	PrimaryPath       string            `json:"primary_path"`
	ExtraPaths        []string          `json:"extra_paths"`
	ProviderHints     map[string]string `json:"provider_hints"`
	DefaultPermission string            `json:"default_permission"`
	Rev               int64             `json:"rev"`
	CreatedAt         string            `json:"created_at"`
	UpdatedAt         string            `json:"updated_at"`
}

// WorkspaceFilePreview is the authenticated, read-only preview of one regular
// text file inside a mission's bound workspace roots. RelativePath is always
// relative to the matched root, so no host parent path is disclosed. Content
// is bounded by the Hub's workspace preview ceiling.
type WorkspaceFilePreview struct {
	V              string `json:"v"`
	MissionID      string `json:"mission_id"`
	WorkspaceKey   string `json:"workspace_key"`
	DisplayName    string `json:"display_name"`
	RelativePath   string `json:"relative_path"`
	Kind           string `json:"kind"`
	Language       string `json:"language"`
	Content        string `json:"content"`
	TotalLines     int    `json:"total_lines"`
	HighlightStart int    `json:"highlight_start,omitempty"`
	HighlightEnd   int    `json:"highlight_end,omitempty"`
	Bytes          int64  `json:"bytes"`
	Truncated      bool   `json:"truncated"`
	ModifiedAt     string `json:"modified_at"`
}

const (
	WorkspacePermissionReadOnly  = "readonly"
	WorkspacePermissionWorkspace = "workspace"
)

const (
	HandoffSessionResume = "resume"
	HandoffSessionNew    = "new"

	HandoffPermissionReadOnly     = "readonly"
	HandoffPermissionWorkspace    = "workspace"
	HandoffPermissionElevatedOnce = "elevated_once"

	// MaxHandoffPromptBytes bounds a cross-role dispatch proposal prompt. It
	// matches the regular dispatch prompt ceiling so a proposal can never
	// smuggle an oversized instruction through the approval card.
	MaxHandoffPromptBytes = 32 << 10
)

// HandoffDispatchProposal is the neutral, engine-agnostic description of one
// proposed cross-role dispatch. It is created by an executor reply, an MCP
// handoff call, or a composition adapter and must always pass through human
// approval before a DispatchJob is created. SessionMode and PermissionTier
// have safe defaults (resume/readonly) on the Hub side.
type HandoffDispatchProposal struct {
	MissionID       string `json:"mission_id"`
	RunID           string `json:"run_id,omitempty"`
	SourceSessionID string `json:"source_session_id,omitempty"`
	SourceSlot      string `json:"source_slot,omitempty"`
	TargetSlot      string `json:"target_slot"`
	SessionMode     string `json:"session_mode,omitempty"`
	NativeSessionID string `json:"native_session_id,omitempty"`
	PermissionTier  string `json:"permission_tier,omitempty"`
	Prompt          string `json:"prompt"`
	Title           string `json:"title,omitempty"`
}

// ElevatedRetryProposal is the neutral, engine-agnostic description of one
// sandbox-blocked execution that should continue with a one-shot elevation
// after human approval. The Hub persists the approval card and never starts an
// executor until the gate is consumed.
type ElevatedRetryProposal struct {
	MissionID       string   `json:"mission_id"`
	RunID           string   `json:"run_id,omitempty"`
	OperationID     string   `json:"operation_id"`
	Slot            string   `json:"slot"`
	ProviderKind    string   `json:"provider_kind,omitempty"`
	WorkspaceKey    string   `json:"workspace_key,omitempty"`
	Prompt          string   `json:"prompt"`
	NativeSessionID string   `json:"native_session_id,omitempty"`
	ObjectiveRef    string   `json:"objective_ref,omitempty"`
	Model           string   `json:"model,omitempty"`
	ReasoningEffort string   `json:"reasoning_effort,omitempty"`
	AttachmentIDs   []string `json:"attachment_ids,omitempty"`
	Reason          string   `json:"reason,omitempty"`
}

// WorkspaceSessionRef is one redacted local session reference discovered for
// a bound workspace. Title never contains a host path or transcript content.
type WorkspaceSessionRef struct {
	Provider  string `json:"provider"`
	SessionID string `json:"session_id"`
	ShortRef  string `json:"short_ref"`
	Title     string `json:"title"`
	UpdatedAt string `json:"updated_at"`
	Source    string `json:"source"`
	Resumable bool   `json:"resumable"`
	Origin    string `json:"origin,omitempty"`
}

// WorkspaceSessionList is the authenticated read response for
// GET /v0/workspaces/{key}/sessions.
type WorkspaceSessionList struct {
	V            string                `json:"v"`
	WorkspaceKey string                `json:"workspace_key"`
	GeneratedAt  string                `json:"generated_at"`
	Sessions     []WorkspaceSessionRef `json:"sessions"`
}

// SessionHistoryItem is one user/assistant message read from a mounted
// native session store. Content is truncated to a bounded UTF-8 prefix before
// leaving the Hub and is only ever served through the authenticated API.
type SessionHistoryItem struct {
	ID        string `json:"id"`
	Role      string `json:"role"`
	Content   string `json:"content"`
	CreatedAt string `json:"created_at,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	TurnIndex int    `json:"turn_index"`
}

// SessionHistoryList is the authenticated read response for
// GET /v0/missions/{id}/sessions/{slot}/history. Items are chronological and
// bounded to the most recent limit; HasMore reports older omitted items.
type SessionHistoryList struct {
	V           string               `json:"v"`
	MissionID   string               `json:"mission_id"`
	Slot        string               `json:"slot"`
	Provider    string               `json:"provider"`
	NativeRef   string               `json:"native_ref"`
	Title       string               `json:"title,omitempty"`
	GeneratedAt string               `json:"generated_at"`
	HasMore     bool                 `json:"has_more"`
	TotalItems  int                  `json:"total_items"`
	Note        string               `json:"note,omitempty"`
	Items       []SessionHistoryItem `json:"items"`
}

// DiscoveredProject is one existing local project/workspace found by the
// read-only discovery scan. PrimaryPath is returned only over the
// authenticated control-plane API and is never part of a push payload.
type DiscoveredProject struct {
	DisplayName           string            `json:"display_name"`
	SuggestedWorkspaceKey string            `json:"suggested_workspace_key"`
	PrimaryPath           string            `json:"primary_path"`
	Providers             []string          `json:"providers"`
	SessionCount          int               `json:"session_count"`
	LastActiveAt          string            `json:"last_active_at,omitempty"`
	ProviderHints         map[string]string `json:"provider_hints,omitempty"`
	AlreadyBound          bool              `json:"already_bound"`
	BoundWorkspaceKey     string            `json:"bound_workspace_key,omitempty"`
}

// DiscoveredProjectList is the authenticated read response for
// GET /v0/discovery/projects.
type DiscoveredProjectList struct {
	V           string              `json:"v"`
	GeneratedAt string              `json:"generated_at"`
	Projects    []DiscoveredProject `json:"projects"`
}

const (
	TelemetryScopeWorkspace = "workspace"
	TelemetryScopeGlobal    = "global"
)

// ScopedTelemetryList is returned only when GET /v0/telemetry includes
// workspace_key. A workspace with no usable local sample falls back to the
// global telemetry cache and says so explicitly through Scope/FallbackReason.
type ScopedTelemetryList struct {
	V              string             `json:"v"`
	GeneratedAt    string             `json:"generated_at"`
	Scope          string             `json:"scope"`
	WorkspaceKey   string             `json:"workspace_key,omitempty"`
	FallbackReason string             `json:"fallback_reason,omitempty"`
	Telemetry      []SessionTelemetry `json:"telemetry"`
}

// DispatchJob is the neutral composition boundary between the Hub and an
// external execution manager. It deliberately carries no host paths; the
// manager resolves the current workspace binding through the Hub.
type DispatchJob struct {
	MissionID       string   `json:"mission_id"`
	RunID           string   `json:"run_id"`
	OperationID     string   `json:"operation_id"`
	SessionID       string   `json:"session_id,omitempty"`
	Slot            string   `json:"slot"`
	ProviderKind    string   `json:"provider_kind"`
	WorkspaceKey    string   `json:"workspace_key"`
	Permission      string   `json:"permission_tier"`
	Prompt          string   `json:"prompt"`
	NativeSessionID string   `json:"native_ref,omitempty"`
	GateID          string   `json:"gate_id,omitempty"`
	ObjectiveRef    string   `json:"objective_ref,omitempty"`
	Model           string   `json:"model,omitempty"`
	ReasoningEffort string   `json:"reasoning_effort,omitempty"`
	AttachmentIDs   []string `json:"attachment_ids,omitempty"`
	// Epoch is the control epoch under which the dispatch intent was
	// authorized. It lets Stop notifications cancel only the generations the
	// stop actually invalidated.
	Epoch int64 `json:"epoch,omitempty"`
	// WorkspaceScopeDigest pins the execution-relevant workspace binding
	// scope (primary path, extra paths, provider hints) that approval and
	// execution admission were authorized against. Empty for legacy jobs.
	WorkspaceScopeDigest string `json:"workspace_scope_digest,omitempty"`
}

// ExecutionSession is the Hub-owned session generation prepared for one
// background execution.
type ExecutionSession struct {
	SessionID  string `json:"session_id"`
	TurnID     string `json:"turn_id"`
	Generation int64  `json:"generation"`
	ActorID    string `json:"actor_id"`
	RunID      string `json:"run_id"`
	Epoch      int64  `json:"epoch,omitempty"`
}

// ExecutionFinish closes the active logical turn of an execution session.
type ExecutionFinish struct {
	SessionID   string `json:"session_id"`
	OperationID string `json:"operation_id,omitempty"`
	TurnID      string `json:"turn_id,omitempty"`
	State       string `json:"state,omitempty"`
}

// WorkspaceLease is the neutral lease receipt used by the execution manager.
type WorkspaceLease struct {
	WorkspaceKey string `json:"workspace_key"`
	Fence        int64  `json:"fence"`
	OwnerSession string `json:"owner_session"`
	TurnID       string `json:"turn_id"`
	ExpiresAt    string `json:"expires_at"`
	State        string `json:"state"`
	Rev          int64  `json:"rev"`
}

// RunningWorkspaceSession is the neutral, path-free description of one active
// session that is currently running in a bound workspace. It lets the adapter
// refuse a new write dispatch without disclosing host paths or transcript data.
type RunningWorkspaceSession struct {
	MissionID    string `json:"mission_id"`
	MissionTitle string `json:"mission_title,omitempty"`
	Slot         string `json:"slot"`
	DisplayName  string `json:"display_name,omitempty"`
	SessionID    string `json:"session_id,omitempty"`
	State        string `json:"state,omitempty"`
}

// RunProgressReport appends one bounded progress message for an execution.
type RunProgressReport struct {
	MissionID string `json:"mission_id"`
	RunID     string `json:"run_id"`
	SessionID string `json:"session_id,omitempty"`
	AuthorID  string `json:"author_id"`
	Phase     string `json:"phase,omitempty"`
	Text      string `json:"text"`
}

// RunArtifactInput stores adapter-produced bytes as an immutable object. Data
// is in-memory only and is never serialized into a command or event.
type RunArtifactInput struct {
	MissionID string `json:"mission_id"`
	RunID     string `json:"run_id"`
	SessionID string `json:"session_id,omitempty"`
	AuthorID  string `json:"author_id"`
	Name      string `json:"name,omitempty"`
	MediaType string `json:"media_type"`
	Data      []byte `json:"-"`
}

// RunDoneReport commits the final execution summary and optional artifact IDs.
type RunDoneReport struct {
	MissionID   string   `json:"mission_id"`
	RunID       string   `json:"run_id"`
	OperationID string   `json:"operation_id,omitempty"`
	SessionID   string   `json:"session_id,omitempty"`
	TurnID      string   `json:"turn_id,omitempty"`
	AuthorID    string   `json:"author_id"`
	Summary     string   `json:"summary"`
	ArtifactIDs []string `json:"artifact_ids,omitempty"`
	Truncated   bool     `json:"truncated,omitempty"`
}

// RunFailedReport commits a clear failure notice into the group chat.
type RunFailedReport struct {
	MissionID   string `json:"mission_id"`
	RunID       string `json:"run_id"`
	OperationID string `json:"operation_id,omitempty"`
	SessionID   string `json:"session_id,omitempty"`
	TurnID      string `json:"turn_id,omitempty"`
	AuthorID    string `json:"author_id"`
	Code        string `json:"code"`
	Message     string `json:"message"`
}

// AdminReloadResult is the local-only UDS response to a graceful reload
// request. It is never exposed on the remote HTTP API.
type AdminReloadResult struct {
	Scheduled        bool `json:"scheduled"`
	AlreadyScheduled bool `json:"already_scheduled"`
	ActiveRuns       int  `json:"active_runs"`
}
