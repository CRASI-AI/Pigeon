package quota

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"pigeon/internal/protocol"
)

const (
	defaultMiniMaxCNEndpoint     = "https://api.minimaxi.com/v1/api/openplatform/coding_plan/remains"
	defaultMiniMaxGlobalEndpoint = "https://api.minimax.io/v1/api/openplatform/coding_plan/remains"
	defaultMiniMaxTimeout        = 8 * time.Second
	defaultMiniMaxSource         = "minimax-api"
	defaultMiniMaxProvider       = "minimax"
)

// MiniMaxOptions configures the read-only official dual-window Provider.
type MiniMaxOptions struct {
	AuthFile   string
	Endpoint   string
	Timeout    time.Duration
	HTTPClient protocol.QuotaHTTPClient
}

// MiniMaxProvider reads the local MiniMax Code OAuth record and asks the
// official coding-plan endpoint for the current five-hour and weekly windows.
// It never writes the auth file, logs tokens or falls back to magpie.
type MiniMaxProvider struct {
	authFile   string
	endpoint   string
	timeout    time.Duration
	httpClient protocol.QuotaHTTPClient
}

func NewMiniMaxProvider(opts MiniMaxOptions) *MiniMaxProvider {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultMiniMaxTimeout
	}
	return &MiniMaxProvider{
		authFile:   strings.TrimSpace(opts.AuthFile),
		endpoint:   strings.TrimSpace(opts.Endpoint),
		timeout:    timeout,
		httpClient: opts.HTTPClient,
	}
}

func (p *MiniMaxProvider) Snapshot(ctx context.Context) protocol.QuotaSnapshot {
	base := protocol.QuotaSnapshot{
		Provider: defaultMiniMaxProvider, Status: protocol.QuotaStatusUnavailable,
		Windows: []protocol.QuotaWindow{}, Source: defaultMiniMaxSource,
		SampledAt: time.Now().UTC().Format(time.RFC3339),
	}
	path, region := p.resolveAuthFile()
	if path == "" {
		base.Status = protocol.QuotaStatusUnconfigured
		base.Note = "minimax auth token is not configured"
		return base
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			base.Status = protocol.QuotaStatusUnconfigured
			base.Note = "minimax auth token is not configured"
			return base
		}
		base.Note = "minimax auth file is unavailable"
		return base
	}
	accessToken, ok, err := miniMaxAccessToken(data)
	if err != nil {
		base.Note = "minimax auth file was not valid JSON"
		return base
	}
	if !ok {
		base.Status = protocol.QuotaStatusUnconfigured
		base.Note = "minimax auth token is not configured"
		return base
	}
	endpoint := p.endpoint
	if endpoint == "" {
		endpoint = defaultMiniMaxCNEndpoint
		if region == "global" {
			endpoint = defaultMiniMaxGlobalEndpoint
		}
	}

	cctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	var payload miniMaxRemainsResponse
	status, err := protocol.FetchQuotaJSON(cctx, p.httpClient, endpoint, accessToken, &payload)
	if err != nil {
		switch {
		case errors.Is(cctx.Err(), context.DeadlineExceeded), errors.Is(err, context.DeadlineExceeded):
			base.Note = "minimax coding plan request timed out"
		case errors.Is(err, protocol.ErrQuotaInvalidJSON):
			base.Note = "minimax coding plan response was not valid JSON"
		default:
			base.Note = "minimax coding plan request failed"
		}
		return base
	}
	if status < 200 || status >= 300 {
		base.Note = "minimax coding plan request failed with HTTP " + strconv.Itoa(status)
		return base
	}
	if payload.BaseResp == nil || payload.BaseResp.StatusCode == nil {
		base.Note = "minimax response did not include a status code"
		return base
	}
	if code := *payload.BaseResp.StatusCode; code != 0 {
		if code == 1004 {
			base.Note = "minimax login expired; sign in again"
		} else {
			base.Note = "minimax API returned error status " + strconv.FormatInt(code, 10)
		}
		return base
	}
	entry, ok := miniMaxRemains(payload.ModelRemains)
	if !ok {
		base.Note = "minimax response contained no quota windows"
		return base
	}
	windows := make([]protocol.QuotaWindow, 0, 2)
	if remaining, ok := miniMaxRemaining(
		entry.CurrentIntervalRemainingPercent,
		entry.CurrentIntervalTotalCount,
		entry.CurrentIntervalUsageCount,
	); ok {
		windows = append(windows, protocol.QuotaWindow{
			Name: "5h", RemainingPercent: remaining,
			ResetsAt: miniMaxResetAt(entry.EndTime),
		})
	}
	if remaining, ok := miniMaxRemaining(
		entry.CurrentWeeklyRemainingPercent,
		entry.CurrentWeeklyTotalCount,
		entry.CurrentWeeklyUsageCount,
	); ok {
		windows = append(windows, protocol.QuotaWindow{
			Name: "weekly", RemainingPercent: remaining,
			ResetsAt: miniMaxResetAt(entry.WeeklyEndTime),
		})
	}
	if len(windows) == 0 {
		base.Note = "minimax response contained no quota windows"
		return base
	}
	base.Status = protocol.QuotaStatusOK
	base.Windows = windows
	return base
}

func (p *MiniMaxProvider) resolveAuthFile() (string, string) {
	if p.authFile != "" {
		path := expandHomePath(p.authFile)
		return path, miniMaxRegionForPath(path)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "cn"
	}
	prod := filepath.Join(home, ".minimax", "auth", "prod")
	cn := filepath.Join(prod, "cn", "mcode-public", "auth.json")
	global := filepath.Join(prod, "global", "mcode-public", "auth.json")
	if miniMaxExists(cn) {
		return cn, "cn"
	}
	if miniMaxExists(global) {
		return global, "global"
	}
	return cn, "cn"
}

func miniMaxExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil || !errors.Is(err, os.ErrNotExist)
}

func miniMaxRegionForPath(path string) string {
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if part == "global" {
			return "global"
		}
	}
	return "cn"
}

type miniMaxAuthFile struct {
	Records map[string]miniMaxAuthRecord `json:"records"`
}

type miniMaxAuthRecord struct {
	AccessToken string `json:"accessToken"`
	ExpiresAtMs *int64 `json:"expiresAtMs"`
	Generation  *int64 `json:"generation"`
}

func miniMaxAccessToken(data []byte) (string, bool, error) {
	var auth miniMaxAuthFile
	if err := json.Unmarshal(data, &auth); err != nil {
		return "", false, err
	}
	names := make([]string, 0, len(auth.Records))
	for name := range auth.Records {
		names = append(names, name)
	}
	sort.Strings(names)
	var (
		bestToken   string
		bestExpires int64
		bestGen     int64
		have        bool
	)
	for _, name := range names {
		record := auth.Records[name]
		token := strings.TrimSpace(record.AccessToken)
		if token == "" {
			continue
		}
		var expires, generation int64
		if record.ExpiresAtMs != nil {
			expires = *record.ExpiresAtMs
		}
		if record.Generation != nil {
			generation = *record.Generation
		}
		if !have || expires > bestExpires || (expires == bestExpires && generation > bestGen) {
			bestToken, bestExpires, bestGen, have = token, expires, generation, true
		}
	}
	if !have {
		return "", false, nil
	}
	return bestToken, true, nil
}

type miniMaxRemainsResponse struct {
	ModelRemains []miniMaxModelRemains `json:"model_remains"`
	BaseResp     *miniMaxBaseResp      `json:"base_resp"`
}

type miniMaxBaseResp struct {
	StatusCode *int64 `json:"status_code"`
	StatusMsg  string `json:"status_msg"`
}

type miniMaxModelRemains struct {
	EndTime                         *int64   `json:"end_time"`
	WeeklyEndTime                   *int64   `json:"weekly_end_time"`
	CurrentIntervalTotalCount       *float64 `json:"current_interval_total_count"`
	CurrentIntervalUsageCount       *float64 `json:"current_interval_usage_count"`
	CurrentWeeklyTotalCount         *float64 `json:"current_weekly_total_count"`
	CurrentWeeklyUsageCount         *float64 `json:"current_weekly_usage_count"`
	CurrentIntervalRemainingPercent *float64 `json:"current_interval_remaining_percent"`
	CurrentWeeklyRemainingPercent   *float64 `json:"current_weekly_remaining_percent"`
	ModelName                       string   `json:"model_name"`
}

func miniMaxRemains(entries []miniMaxModelRemains) (miniMaxModelRemains, bool) {
	if len(entries) == 0 {
		return miniMaxModelRemains{}, false
	}
	for _, entry := range entries {
		if strings.EqualFold(strings.TrimSpace(entry.ModelName), "general") {
			return entry, true
		}
	}
	return entries[0], true
}

func miniMaxRemaining(percent, total, used *float64) (float64, bool) {
	if percent != nil && !math.IsNaN(*percent) && !math.IsInf(*percent, 0) {
		return quotaClampPercent(*percent), true
	}
	if total == nil || *total <= 0 || math.IsNaN(*total) || math.IsInf(*total, 0) {
		return 0, false
	}
	usage := 0.0
	if used != nil {
		if math.IsNaN(*used) || math.IsInf(*used, 0) {
			return 0, false
		}
		usage = *used
	}
	return quotaClampPercent((*total - usage) / *total * 100), true
}

func miniMaxResetAt(milliseconds *int64) string {
	if milliseconds == nil || *milliseconds <= 0 {
		return ""
	}
	return time.UnixMilli(*milliseconds).UTC().Format(time.RFC3339)
}
