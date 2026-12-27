package protocol

// Read-only local telemetry: per-slot context health, explicit compaction
// counts and token usage. These values are sampled in the background and are
// never used to switch sessions automatically.

const (
	TelemetryStatusOK           = "ok"
	TelemetryStatusStale        = "stale"
	TelemetryStatusUnavailable  = "unavailable"
	TelemetryStatusUnconfigured = "unconfigured"
)

const (
	HealthTierHealthy     = "healthy"
	HealthTierAttention   = "attention"
	HealthTierRecommended = "recommended"
	HealthTierUnknown     = "unknown"
)

// EvaluateTelemetryHealth combines explicit compaction counts with the
// observed context occupancy. It only returns a hint; callers must never act
// on it by switching or restarting a session.
func EvaluateTelemetryHealth(status string, compactionCount int, contextUsedPercent *float64) (tier string, reason string) {
	if status != TelemetryStatusOK && status != TelemetryStatusStale {
		return HealthTierUnknown, ""
	}
	if compactionCount >= 2 || (contextUsedPercent != nil && *contextUsedPercent >= 80.0) {
		return HealthTierRecommended, "建议新建续接会话：已压缩至少 2 次或上下文占用达到 80%（仅提醒，不会自动切换）"
	}
	if compactionCount == 1 || (contextUsedPercent != nil && *contextUsedPercent >= 60.0) {
		return HealthTierAttention, "注意上下文健康度：已发生 1 次压缩或上下文占用达到 60%"
	}
	return HealthTierHealthy, "上下文健康度状态良好，可以继续当前会话"
}

// SessionTelemetry is the read-only per-slot view served by GET /v0/telemetry.
// NativeRef is a short, redacted session reference and never a filesystem
// path. ContextUsedPercent stays nil whenever no reliable context window was
// recorded; a synthetic percentage is never invented.
type SessionTelemetry struct {
	Slot                  string   `json:"slot"`
	SessionID             string   `json:"session_id,omitempty"`
	Provider              string   `json:"provider"`
	Status                string   `json:"status"`
	NativeRef             string   `json:"native_ref,omitempty"`
	InputTokens           int64    `json:"input_tokens"`
	OutputTokens          int64    `json:"output_tokens"`
	CacheReadTokens       int64    `json:"cache_read_tokens,omitempty"`
	TotalTokens           int64    `json:"total_tokens"`
	ContextUsedTokens     int64    `json:"context_used_tokens"`
	ContextWindow         int64    `json:"context_window,omitempty"`
	ContextUsedPercent    *float64 `json:"context_used_percent,omitempty"`
	CompactionCount       int      `json:"compaction_count"`
	LastCompactedAt       string   `json:"last_compacted_at,omitempty"`
	HealthTier            string   `json:"health_tier"`
	HealthReason          string   `json:"health_reason,omitempty"`
	ActiveSessionsScanned int      `json:"active_sessions_scanned"`
	SampledAt             string   `json:"sampled_at,omitempty"`
	ExpiresAt             string   `json:"expires_at,omitempty"`
	Source                string   `json:"source"`
	Note                  string   `json:"note,omitempty"`
}

// TelemetryList is the frozen envelope returned by GET /v0/telemetry.
type TelemetryList struct {
	V           string             `json:"v"`
	GeneratedAt string             `json:"generated_at"`
	Telemetry   []SessionTelemetry `json:"telemetry"`
}

// MissionTelemetryList is the read-only per-mission envelope returned by
// GET /v0/missions/{id}/telemetry. Every item belongs to one currently active
// session of that exact mission; there is no global or cross-mission fallback.
type MissionTelemetryList struct {
	V           string             `json:"v"`
	MissionID   string             `json:"mission_id"`
	GeneratedAt string             `json:"generated_at"`
	Telemetry   []SessionTelemetry `json:"telemetry"`
}
