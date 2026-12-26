package quota

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"pigeon/internal/protocol"
)

const noProxyBaseline = "localhost,127.0.0.1,::1,*.local"

// ExecRunner is injectable for pure offline tests. Implementations receive a
// prepared child environment; they must not mutate the parent process env.
type ExecRunner func(ctx context.Context, name string, args []string, env []string) ([]byte, error)

// AgyOptions configures the native `agy usage --json` Provider.
type AgyOptions struct {
	Proxy   string
	Command string
	Args    []string
	Runner  ExecRunner
}

// AgyProvider reads the Antigravity CLI's native structured usage buckets. It
// never calls magpie and never reads credentials.
type AgyProvider struct {
	proxy   string
	command string
	args    []string
	runner  ExecRunner
}

func NewAgyProvider(opts AgyOptions) *AgyProvider {
	cmd := opts.Command
	if cmd == "" {
		cmd = "agy"
	}
	args := opts.Args
	if len(args) == 0 {
		args = []string{"usage", "--json"}
	}
	runner := opts.Runner
	if runner == nil {
		runner = defaultExecRunner
	}
	return &AgyProvider{proxy: opts.Proxy, command: cmd, args: append([]string(nil), args...), runner: runner}
}

func defaultExecRunner(ctx context.Context, name string, args []string, env []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if env != nil {
		cmd.Env = env
	}
	return cmd.Output()
}

// agyChildEnv builds an environment slice for the child process only. It
// copies the parent environment and never calls os.Setenv, so no other
// goroutine's proxy view changes.
func agyChildEnv(proxy string) []string {
	if proxy == "" {
		return nil
	}
	parent := os.Environ()
	out := make([]string, 0, len(parent)+8)
	hasNoProxy := false
	for _, kv := range parent {
		key, value, ok := strings.Cut(kv, "=")
		if !ok {
			out = append(out, kv)
			continue
		}
		upper := strings.ToUpper(key)
		switch upper {
		case "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY":
			continue
		case "NO_PROXY":
			hasNoProxy = true
			out = append(out, key+"="+mergeNoProxy(value))
			continue
		}
		out = append(out, kv)
	}
	if !hasNoProxy {
		out = append(out, "NO_PROXY="+noProxyBaseline)
	}
	out = append(out,
		"HTTP_PROXY="+proxy, "HTTPS_PROXY="+proxy, "ALL_PROXY="+proxy,
		"http_proxy="+proxy, "https_proxy="+proxy, "all_proxy="+proxy,
	)
	return out
}

func mergeNoProxy(existing string) string {
	seen := make(map[string]bool)
	parts := make([]string, 0, 6)
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[strings.ToLower(s)] {
			return
		}
		seen[strings.ToLower(s)] = true
		parts = append(parts, s)
	}
	for _, p := range strings.Split(existing, ",") {
		add(p)
	}
	for _, p := range strings.Split(noProxyBaseline, ",") {
		add(p)
	}
	return strings.Join(parts, ",")
}

type agyBucket struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Window            string   `json:"window"`
	RemainingFraction *float64 `json:"remaining_fraction"`
	UsedFraction      *float64 `json:"used_fraction"`
	RemainingPercent  *float64 `json:"remaining_percent"`
	UsedPercent       *float64 `json:"used_percent"`
	ResetTime         string   `json:"reset_time"`
	ResetsAt          string   `json:"resets_at"`
}

type agyGroup struct {
	Name    string      `json:"name"`
	Title   string      `json:"title"`
	Buckets []agyBucket `json:"buckets"`
}

type agyData struct {
	Groups []agyGroup `json:"groups"`
}

type agyEnvelope struct {
	Status   *string `json:"status"`
	Response string  `json:"response"`
	Command  struct {
		Data agyData `json:"data"`
	} `json:"command"`
	Data   agyData    `json:"data"`
	Groups []agyGroup `json:"groups"`
}

func (p *AgyProvider) Snapshot(ctx context.Context) protocol.QuotaSnapshot {
	base := protocol.QuotaSnapshot{
		Provider: "agy", Status: protocol.QuotaStatusUnavailable,
		Windows: []protocol.QuotaWindow{}, Source: "agy usage --json",
		SampledAt: time.Now().UTC().Format(time.RFC3339),
	}
	if ctx.Err() != nil {
		base.Note = "agy usage timed out"
		return base
	}
	env := agyChildEnv(p.proxy)
	out, err := p.runner(ctx, p.command, p.args, env)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			base.Note = "agy usage timed out"
		} else {
			base.Note = "agy usage failed"
		}
		return base
	}
	var envl agyEnvelope
	if err := json.Unmarshal(out, &envl); err != nil {
		base.Note = "agy usage output was not valid JSON"
		return base
	}
	groups := make([]agyGroup, 0)
	groups = append(groups, envl.Groups...)
	groups = append(groups, envl.Data.Groups...)
	groups = append(groups, envl.Command.Data.Groups...)
	if envl.Status != nil && !strings.EqualFold(strings.TrimSpace(*envl.Status), "SUCCESS") && len(groups) == 0 {
		base.Note = "agy usage reported an unsuccessful status"
		return base
	}
	windows := make([]protocol.QuotaWindow, 0)
	for _, g := range groups {
		groupName := g.Title
		if groupName == "" {
			groupName = g.Name
		}
		for _, b := range g.Buckets {
			remaining, ok := agyRemaining(b)
			if !ok {
				continue
			}
			name := b.Window
			if name == "" {
				name = b.Name
			}
			if name == "" {
				name = b.ID
			}
			reset := b.ResetTime
			if reset == "" {
				reset = b.ResetsAt
			}
			windows = append(windows, protocol.QuotaWindow{
				Name: name, ID: b.ID, Group: groupName,
				RemainingPercent: math.Round(remaining*100) / 100,
				ResetsAt:         normalizeReset(reset),
			})
		}
	}
	if len(windows) == 0 {
		windows = agyResponseWindows(envl.Response)
	}
	if len(windows) == 0 {
		base.Note = "agy usage returned no quota windows"
		return base
	}
	base.Status = protocol.QuotaStatusOK
	base.Windows = windows
	return base
}

// agyResponseWindows parses the text response returned by the real
// `agy usage --json` command. Each non-empty line is a TSV record with a
// group, a label, a percentage and an optional reset time.
func agyResponseWindows(response string) []protocol.QuotaWindow {
	lines := strings.Split(response, "\n")
	windows := make([]protocol.QuotaWindow, 0, len(lines))
	for _, raw := range lines {
		line := strings.TrimSuffix(raw, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) < 3 || len(cols) > 4 {
			continue
		}
		group := strings.TrimSpace(cols[0])
		label := strings.TrimSpace(cols[1])
		pct, ok := agyParsePercent(cols[2])
		if !ok {
			continue
		}
		remaining := pct
		lowerLabel := strings.ToLower(label)
		if strings.Contains(lowerLabel, "used") && !strings.Contains(lowerLabel, "remaining") {
			remaining = 100 - remaining
		}
		remaining = math.Round(agyClampPercent(remaining)*100) / 100
		reset := ""
		if len(cols) == 4 {
			reset = normalizeReset(cols[3])
		}
		windows = append(windows, protocol.QuotaWindow{
			Name:             agyWindowName(label),
			Group:            group,
			RemainingPercent: remaining,
			ResetsAt:         reset,
		})
	}
	return windows
}

func agyWindowName(label string) string {
	label = strings.TrimSpace(label)
	lower := strings.ToLower(label)
	switch {
	case strings.Contains(lower, "weekly"):
		return "weekly"
	case strings.Contains(lower, "five hour"), strings.Contains(lower, "5h"):
		return "5h"
	default:
		return label
	}
}

func agyParsePercent(raw string) (float64, bool) {
	s := strings.ReplaceAll(raw, "%", "")
	s = strings.Join(strings.Fields(s), "")
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

func agyClampPercent(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func agyRemaining(b agyBucket) (float64, bool) {
	switch {
	case b.RemainingFraction != nil:
		return agyClampPercent(*b.RemainingFraction * 100), true
	case b.RemainingPercent != nil:
		return agyClampPercent(*b.RemainingPercent), true
	case b.UsedFraction != nil:
		return agyClampPercent(100 - *b.UsedFraction*100), true
	case b.UsedPercent != nil:
		return agyClampPercent(100 - *b.UsedPercent), true
	default:
		return 0, false
	}
}

func normalizeReset(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC().Format(time.RFC3339)
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
		return time.Unix(n, 0).UTC().Format(time.RFC3339)
	}
	return s
}
