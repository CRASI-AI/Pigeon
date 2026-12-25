package store

// Row types mirror the Pigeon Wave 1 schema. Timestamps and durations are
// Unix milliseconds / milliseconds respectively. Optional TEXT fields use the
// empty string on read except gates.consumed_op, which is a real NULL because
// it participates in a partial unique index.

type ControlState struct {
	StreamID string
	Epoch    int64
	Stopped  bool
	Rev      int64
}

type Mission struct {
	ID           string
	Title        string
	WorkspaceKey string
	TemplateRef  string
	LedgerRev    int64
	State        string
	Rev          int64
	CreatedAt    int64
	UpdatedAt    int64
}

type LedgerEntry struct {
	MissionID   string
	N           int64
	Kind        string
	ItemKey     string
	BodyJSON    string
	SourceRef   string
	Authority   string
	SupersedesN int64 // 0 means NULL / not a supersession
	ActorID     string
	CreatedAt   int64
}

type Run struct {
	ID          string
	MissionID   string
	PolicyRef   string
	ScopeRef    string
	BaselineRef string
	Epoch       int64
	LimitsJSON  string
	Turns       int64
	Handoffs    int64
	Attempts    int64
	ActiveMS    int64
	State       string
	Rev         int64
	CreatedAt   int64
}

type Session struct {
	ID           string
	MissionID    string
	Slot         string
	Generation   int64
	Active       bool
	ActorID      string
	BindingRef   string
	NativeRef    string
	State        string
	RunID        string
	ActiveTurnID string
	Rev          int64
	UpdatedAt    int64
}

type Message struct {
	ID        string
	MissionID string
	RunID     string
	SessionID string
	TurnID    string
	AuthorID  string
	Kind      string
	BodyJSON  string
	EntityRef string
	ReplyTo   string
	OpID      string
	CreatedAt int64
}

type Artifact struct {
	ID          string
	MissionID   string
	Digest      string
	Bytes       int64
	MediaType   string
	ObjectKey   string
	SourcePath  string
	BaselineRef string
	CreatedAt   int64
}

type Gate struct {
	ID           string
	MissionID    string
	RunID        string
	OwnerSession string
	TurnID       string
	Kind         string
	IntentKey    string
	SubjectHash  string
	PayloadJSON  string
	State        string
	ExpiresAt    int64
	DeciderID    string
	DecisionJSON string
	ConsumedOp   string
	Rev          int64
	CreatedAt    int64
	UpdatedAt    int64
}

type Operation struct {
	ID          string
	PrincipalID string
	MsgID       string
	RequestHash string
	Kind        string
	ParentID    string
	RunID       string
	SessionID   string
	TurnID      string
	Depth       int64
	Epoch       int64
	PayloadJSON string
	ResultJSON  string
	State       string
	Attempt     int64
	NativeRef   string
	Rev         int64
	CreatedAt   int64
	UpdatedAt   int64
}

type Event struct {
	Seq            int64
	MissionID      string
	Kind           string
	EntityRef      string
	EntityRev      int64
	OpID           string
	ProjectionJSON string
	At             int64
}

type Lease struct {
	WorkspaceKey string
	Fence        int64
	OwnerSession string
	TurnID       string
	Epoch        int64
	ExpiresAt    int64
	State        string
	Rev          int64
}

type Device struct {
	ID         string
	Name       string
	Platform   string
	TokenHash  string
	APNSToken  string
	RevokedAt  int64
	LastSeenAt int64
}
