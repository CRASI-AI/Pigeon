package protocol

// Card is the frozen v0.1 common card shape consumed by thin native clients.
// A client renders these typed fields; it must not evaluate arbitrary scripts
// or interpret model-authored instructions as actions.
type Card struct {
	Kind         string       `json:"kind"`
	Title        string       `json:"title"`
	Fields       []CardField  `json:"fields"`
	ArtifactRefs []string     `json:"artifact_refs"`
	Actions      []CardAction `json:"actions"`
	EntityRef    string       `json:"entity_ref"`
	Rev          int64        `json:"rev"`
}

// CardField is an ordered, display-only label/value pair.
type CardField struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// CardAction references only an action registered by the client/Hub. The UI
// never invents custom actions from card content.
type CardAction struct {
	Kind  string `json:"kind"`
	Label string `json:"label"`
}
