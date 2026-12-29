package quota

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"pigeon/internal/protocol"
)

const (
	defaultDeepSeekEndpoint  = "https://api.deepseek.com/user/balance"
	defaultDeepSeekTimeout   = 8 * time.Second
	defaultDeepSeekSource    = "deepseek-api"
	defaultDeepSeekProvider  = "deepseek"
	deepSeekCredentialsStart = ".dsh"
	deepSeekCredentialsName  = ".credentials.yaml"
)

// DeepSeekOptions configures the read-only official balance Provider.
type DeepSeekOptions struct {
	CredentialsFile string
	Endpoint        string
	Timeout         time.Duration
	HTTPClient      protocol.QuotaHTTPClient
}

// DeepSeekProvider reads the local DSH credential reference and asks
// DeepSeek's official balance endpoint for the account's current funds. It
// never writes credentials, logs secrets or falls back to magpie.
type DeepSeekProvider struct {
	credentialsFile string
	endpoint        string
	timeout         time.Duration
	httpClient      protocol.QuotaHTTPClient
}

func NewDeepSeekProvider(opts DeepSeekOptions) *DeepSeekProvider {
	endpoint := strings.TrimSpace(opts.Endpoint)
	if endpoint == "" {
		endpoint = defaultDeepSeekEndpoint
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultDeepSeekTimeout
	}
	return &DeepSeekProvider{
		credentialsFile: strings.TrimSpace(opts.CredentialsFile),
		endpoint:        endpoint,
		timeout:         timeout,
		httpClient:      opts.HTTPClient,
	}
}

func (p *DeepSeekProvider) Snapshot(ctx context.Context) protocol.QuotaSnapshot {
	base := protocol.QuotaSnapshot{
		Provider: defaultDeepSeekProvider, Status: protocol.QuotaStatusUnavailable,
		Windows: []protocol.QuotaWindow{}, Source: defaultDeepSeekSource,
		SampledAt: time.Now().UTC().Format(time.RFC3339),
	}
	path := p.credentialsFile
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			base.Status = protocol.QuotaStatusUnconfigured
			base.Note = "deepseek credentials are not configured"
			return base
		}
		path = filepath.Join(home, deepSeekCredentialsStart, deepSeekCredentialsName)
	} else {
		path = expandHomePath(path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			base.Status = protocol.QuotaStatusUnconfigured
			base.Note = "deepseek credentials are not configured"
			return base
		}
		base.Note = "deepseek credentials file is unavailable"
		return base
	}
	apiKey, ok := deepSeekAPIKey(data)
	if !ok {
		base.Status = protocol.QuotaStatusUnconfigured
		base.Note = "deepseek credentials are not configured"
		return base
	}

	cctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	var payload deepSeekBalanceResponse
	status, err := protocol.FetchQuotaJSON(cctx, p.httpClient, p.endpoint, apiKey, &payload)
	if err != nil {
		switch {
		case errors.Is(cctx.Err(), context.DeadlineExceeded), errors.Is(err, context.DeadlineExceeded):
			base.Note = "deepseek balance request timed out"
		case errors.Is(err, protocol.ErrQuotaInvalidJSON):
			base.Note = "deepseek balance response was not valid JSON"
		default:
			base.Note = "deepseek balance request failed"
		}
		return base
	}
	if status < 200 || status >= 300 {
		base.Note = "deepseek balance request failed with HTTP " + strconv.Itoa(status)
		return base
	}
	amount, currency, ok := deepSeekBalance(payload)
	if !ok {
		base.Note = "deepseek balance response contained no valid balance information"
		return base
	}
	base.Status = protocol.QuotaStatusOK
	base.Balance = &amount
	base.Currency = currency
	return base
}

type deepSeekBalanceResponse struct {
	IsAvailable  *bool                  `json:"is_available"`
	BalanceInfos []deepSeekBalanceEntry `json:"balance_infos"`
}

type deepSeekBalanceEntry struct {
	Currency     string          `json:"currency"`
	TotalBalance json.RawMessage `json:"total_balance"`
}

func deepSeekBalance(resp deepSeekBalanceResponse) (float64, string, bool) {
	var firstAmount float64
	var firstCurrency string
	haveFirst := false
	for _, info := range resp.BalanceInfos {
		amount, ok := deepSeekAmount(info.TotalBalance)
		if !ok {
			continue
		}
		currency := strings.TrimSpace(info.Currency)
		if strings.EqualFold(currency, "CNY") {
			return amount, currency, true
		}
		if !haveFirst {
			firstAmount, firstCurrency, haveFirst = amount, currency, true
		}
	}
	if haveFirst {
		return firstAmount, firstCurrency, true
	}
	return 0, "", false
}

func deepSeekAmount(raw json.RawMessage) (float64, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		amount, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
		if err == nil && !math.IsNaN(amount) && !math.IsInf(amount, 0) {
			return amount, true
		}
		return 0, false
	}
	var amount float64
	if err := json.Unmarshal(raw, &amount); err != nil {
		return 0, false
	}
	if math.IsNaN(amount) || math.IsInf(amount, 0) {
		return 0, false
	}
	return amount, true
}

// deepSeekAPIKey extracts only the top-level refs.DEEPSEEK_API_KEY scalar from
// the YAML file. It tolerates quoted values, surrounding whitespace and
// comments without needing a YAML dependency.
func deepSeekAPIKey(data []byte) (string, bool) {
	lines := strings.Split(string(data), "\n")
	inRefs := false
	for _, raw := range lines {
		line := strings.TrimSuffix(raw, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		if !inRefs {
			if indent == 0 && strings.HasPrefix(trimmed, "refs:") {
				inRefs = true
			}
			continue
		}
		if indent == 0 {
			inRefs = false
			continue
		}
		keyPart, valuePart, ok := strings.Cut(trimmed, ":")
		if !ok {
			continue
		}
		if deepSeekYAMLKey(keyPart) != "DEEPSEEK_API_KEY" {
			continue
		}
		value := deepSeekYAMLValue(valuePart)
		if value == "" {
			return "", false
		}
		return value, true
	}
	return "", false
}

func deepSeekYAMLKey(raw string) string {
	key := strings.TrimSpace(raw)
	if len(key) >= 2 {
		if (key[0] == '"' && key[len(key)-1] == '"') || (key[0] == '\'' && key[len(key)-1] == '\'') {
			return strings.TrimSpace(key[1 : len(key)-1])
		}
	}
	return key
}

func deepSeekYAMLValue(raw string) string {
	value := strings.TrimSpace(raw)
	if value == "" {
		return ""
	}
	switch value[0] {
	case '"':
		end, ok := deepSeekClosingDoubleQuote(value)
		if !ok {
			return ""
		}
		unquoted, err := strconv.Unquote(value[:end+1])
		if err != nil {
			return strings.TrimSpace(value[1:end])
		}
		return strings.TrimSpace(unquoted)
	case '\'':
		end := -1
		for i := 1; i < len(value); i++ {
			if value[i] != '\'' {
				continue
			}
			if i+1 < len(value) && value[i+1] == '\'' {
				i++
				continue
			}
			end = i
			break
		}
		if end < 0 {
			return ""
		}
		return strings.TrimSpace(strings.ReplaceAll(value[1:end], "''", "'"))
	}
	if idx := strings.Index(value, " #"); idx >= 0 {
		value = value[:idx]
	}
	if idx := strings.Index(value, "\t#"); idx >= 0 {
		value = value[:idx]
	}
	value = strings.TrimSpace(value)
	switch strings.ToLower(value) {
	case "null", "~":
		return ""
	}
	return value
}

func deepSeekClosingDoubleQuote(value string) (int, bool) {
	escaped := false
	for i := 1; i < len(value); i++ {
		switch {
		case escaped:
			escaped = false
		case value[i] == '\\':
			escaped = true
		case value[i] == '"':
			return i, true
		}
	}
	return 0, false
}

func expandHomePath(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	if path == "~" {
		return home
	}
	return filepath.Join(home, path[2:])
}

func quotaClampPercent(value float64) float64 {
	if math.IsNaN(value) || value < 0 {
		return 0
	}
	if value > 100 {
		return 100
	}
	return value
}
