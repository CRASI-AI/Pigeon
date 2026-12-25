package quota

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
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
	codexTailChunk   = 1 << 20
	codexMaxScan     = 8 << 20
	codexMaxFiles    = 24
	codexWindow7Days = 10080
	codexWindow5h    = 300
)

// CodexOptions configures the zero-network rollout JSONL scanner.
type CodexOptions struct {
	Dir     string
	MaxTail int64
}

// CodexProvider reads the newest event_msg/token_count.rate_limits record from
// local Codex rollout JSONL files. It opens files read-only: no network, no
// credentials, no writes.
type CodexProvider struct {
	dir     string
	maxTail int64
}

func NewCodexProvider(opts CodexOptions) *CodexProvider {
	maxTail := opts.MaxTail
	if maxTail <= 0 || maxTail > codexMaxScan {
		maxTail = codexMaxScan
	}
	return &CodexProvider{dir: opts.Dir, maxTail: maxTail}
}

func (p *CodexProvider) Snapshot(ctx context.Context) protocol.QuotaSnapshot {
	base := protocol.QuotaSnapshot{
		Provider: "codex", Status: protocol.QuotaStatusUnavailable,
		Windows: []protocol.QuotaWindow{}, Source: "codex rollout event_msg/token_count.rate_limits",
		SampledAt: time.Now().UTC().Format(time.RFC3339),
	}
	if ctx.Err() != nil {
		base.Note = "codex rollout scan timed out"
		return base
	}
	if strings.TrimSpace(p.dir) == "" {
		base.Note = "codex sessions directory is not configured"
		return base
	}
	files, err := codexRolloutFiles(p.dir)
	if err != nil {
		base.Note = "codex sessions directory is unavailable"
		return base
	}
	if len(files) > codexMaxFiles {
		files = files[:codexMaxFiles]
	}
	for _, path := range files {
		if ctx.Err() != nil {
			base.Note = "codex rollout scan timed out"
			return base
		}
		rl, err := latestRateLimits(path, p.maxTail)
		if err != nil || rl == nil {
			continue
		}
		windows := codexWindows(rl)
		if len(windows) == 0 {
			continue
		}
		base.Status = protocol.QuotaStatusOK
		base.Windows = windows
		return base
	}
	base.Note = "no codex rate_limits were found"
	return base
}

func codexRolloutFiles(dir string) ([]string, error) {
	type candidate struct {
		path string
		mod  time.Time
	}
	var candidates []candidate
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			if path == dir {
				return err
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if !strings.HasPrefix(name, "rollout-") || !strings.HasSuffix(name, ".jsonl") {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil || !info.Mode().IsRegular() {
			return nil
		}
		candidates = append(candidates, candidate{path: path, mod: info.ModTime()})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].mod.Equal(candidates[j].mod) {
			return candidates[i].path > candidates[j].path
		}
		return candidates[i].mod.After(candidates[j].mod)
	})
	out := make([]string, 0, len(candidates))
	for _, c := range candidates {
		out = append(out, c.path)
	}
	return out, nil
}

type codexRateLimitWindow struct {
	UsedPercent   *float64        `json:"used_percent"`
	WindowMinutes *int64          `json:"window_minutes"`
	ResetsAt      json.RawMessage `json:"resets_at"`
}

type codexRateLimits struct {
	LimitID   string                `json:"limit_id"`
	Primary   *codexRateLimitWindow `json:"primary"`
	Secondary *codexRateLimitWindow `json:"secondary"`
	PlanType  string                `json:"plan_type"`
}

type codexTokenCountLine struct {
	Type    string `json:"type"`
	Payload struct {
		Type       string           `json:"type"`
		RateLimits *codexRateLimits `json:"rate_limits"`
		Info       struct {
			RateLimits *codexRateLimits `json:"rate_limits"`
		} `json:"info"`
	} `json:"payload"`
	RateLimits *codexRateLimits `json:"rate_limits"`
}

func (l *codexTokenCountLine) rateLimits() *codexRateLimits {
	if l.Type != "event_msg" || l.Payload.Type != "token_count" {
		return nil
	}
	if l.Payload.RateLimits != nil {
		return l.Payload.RateLimits
	}
	if l.Payload.Info.RateLimits != nil {
		return l.Payload.Info.RateLimits
	}
	return l.RateLimits
}

// latestRateLimits scans a rollout from the tail backwards. Partial trailing
// lines (an append in progress) simply fail JSON parsing and are skipped.
func latestRateLimits(path string, maxScan int64) (*codexRateLimits, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := info.Size()
	end := size
	scanned := int64(0)
	for end > 0 && scanned < maxScan {
		chunk := int64(codexTailChunk)
		if chunk > end {
			chunk = end
		}
		start := end - chunk
		buf := make([]byte, chunk)
		if _, err := f.ReadAt(buf, start); err != nil && err != io.EOF {
			return nil, err
		}
		scanned += chunk
		lines := bytes.Split(buf, []byte("\n"))
		if start > 0 && len(lines) > 0 {
			// The first line may begin mid-record; drop it.
			lines = lines[1:]
		}
		for i := len(lines) - 1; i >= 0; i-- {
			line := bytes.TrimSpace(lines[i])
			if len(line) == 0 {
				continue
			}
			var rec codexTokenCountLine
			if err := json.Unmarshal(line, &rec); err != nil {
				continue
			}
			if rl := rec.rateLimits(); rl != nil {
				return rl, nil
			}
		}
		end = start
	}
	return nil, nil
}

func codexWindows(rl *codexRateLimits) []protocol.QuotaWindow {
	out := make([]protocol.QuotaWindow, 0, 2)
	add := func(w *codexRateLimitWindow) {
		if w == nil || w.UsedPercent == nil {
			return
		}
		remaining := 100 - *w.UsedPercent
		if remaining < 0 {
			remaining = 0
		}
		if remaining > 100 {
			remaining = 100
		}
		name := "window"
		if w.WindowMinutes != nil {
			switch {
			case *w.WindowMinutes >= codexWindow7Days:
				name = "weekly"
			case *w.WindowMinutes == codexWindow5h:
				name = "5h"
			default:
				name = fmt.Sprintf("window_%d", *w.WindowMinutes)
			}
		}
		out = append(out, protocol.QuotaWindow{
			Name: name, ID: rl.LimitID, Group: rl.PlanType,
			RemainingPercent: math.Round(remaining*100) / 100,
			ResetsAt:         codexResetAt(w.ResetsAt),
		})
	}
	add(rl.Primary)
	add(rl.Secondary)
	return out
}

func codexResetAt(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var n float64
	if err := json.Unmarshal(raw, &n); err == nil && n > 0 {
		sec := int64(n)
		return time.Unix(sec, 0).UTC().Format(time.RFC3339)
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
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
	return ""
}
