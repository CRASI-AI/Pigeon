package core

import (
	"encoding/json"

	"pigeon/internal/protocol"
)

const (
	defaultMaxDepth    int64 = 4
	defaultMaxHandoffs int64 = 8
	defaultMaxTurns    int64 = 24
	defaultMaxActiveMS int64 = 30 * 60 * 1000
)

// RunLimits is the root budget. Transfer, refresh, or a new session never
// resets these counters. Wave 1 persists active_ms for future telemetry but
// does not infer "effective" time from wall-clock idle time.
type RunLimits struct {
	MaxDepth    int64 `json:"max_depth"`
	MaxHandoffs int64 `json:"max_handoffs"`
	MaxTurns    int64 `json:"max_turns"`
	MaxActiveMS int64 `json:"max_active_ms"`
}

// LimitsInput allows create_run to tighten, never loosen, the hard defaults.
type LimitsInput struct {
	MaxDepth    *int64 `json:"max_depth,omitempty"`
	MaxHandoffs *int64 `json:"max_handoffs,omitempty"`
	MaxTurns    *int64 `json:"max_turns,omitempty"`
	MaxActiveMS *int64 `json:"max_active_ms,omitempty"`
}

func defaultRunLimits() RunLimits {
	return RunLimits{
		MaxDepth:    defaultMaxDepth,
		MaxHandoffs: defaultMaxHandoffs,
		MaxTurns:    defaultMaxTurns,
		MaxActiveMS: defaultMaxActiveMS,
	}
}

func resolveLimits(in *LimitsInput) (RunLimits, *protocol.Error) {
	out := defaultRunLimits()
	if in == nil {
		return out, nil
	}
	check := func(name string, v *int64, hard int64) (int64, *protocol.Error) {
		if v == nil {
			return hard, nil
		}
		if *v < 0 || *v > hard {
			return 0, protocol.E(protocol.CodeInvalidArgument, name+" can only tighten the hard root budget")
		}
		return *v, nil
	}
	var e *protocol.Error
	if out.MaxDepth, e = check("max_depth", in.MaxDepth, defaultMaxDepth); e != nil {
		return out, e
	}
	if out.MaxHandoffs, e = check("max_handoffs", in.MaxHandoffs, defaultMaxHandoffs); e != nil {
		return out, e
	}
	if out.MaxTurns, e = check("max_turns", in.MaxTurns, defaultMaxTurns); e != nil {
		return out, e
	}
	if out.MaxActiveMS, e = check("max_active_ms", in.MaxActiveMS, defaultMaxActiveMS); e != nil {
		return out, e
	}
	return out, nil
}

func encodeLimits(l RunLimits) string {
	b, _ := json.Marshal(l)
	return string(b)
}

func parseLimits(s string) (RunLimits, error) {
	var l RunLimits
	err := json.Unmarshal([]byte(s), &l)
	return l, err
}
