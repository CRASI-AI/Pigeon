package adapter

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"pigeon/internal/engine"
	"pigeon/internal/protocol"
)

const (
	defaultCatalogTTL        = 5 * time.Minute
	defaultCatalogCmdTimeout = 15 * time.Second
	maxCatalogOutputBytes    = 2 << 20
	maxCatalogConfigBytes    = 4 << 20
)

// CatalogOptions configures the read-only model catalog. Paths are injectable
// so tests never touch a real user configuration.
type CatalogOptions struct {
	AgyBin            string
	AgyProxyURL       string
	CodexCachePath    string
	MiniMaxConfigPath string
	TTL               time.Duration
	CommandTimeout    time.Duration
	Now               func() time.Time
}

// CatalogProvider scans the four local engine catalogs without modifying any
// configuration file. Results are cached in memory for a short TTL; scans are
// serialized separately from the Hub/control plane and bounded by a timeout.
type CatalogProvider struct {
	options CatalogOptions
	now     func() time.Time

	mu         sync.RWMutex
	cached     protocol.EngineCatalog
	expiresAt  time.Time
	refreshSeq uint64
	refreshMu  sync.Mutex

	// runAgyModels is replaceable by focused tests; production invokes the
	// read-only `agy models` command with an isolated child environment.
	runAgyModels func(ctx context.Context, bin, proxyURL string) ([]byte, error)
}

func NewCatalogProvider(opts CatalogOptions) *CatalogProvider {
	if opts.TTL <= 0 {
		opts.TTL = defaultCatalogTTL
	}
	if opts.CommandTimeout <= 0 {
		opts.CommandTimeout = defaultCatalogCmdTimeout
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	p := &CatalogProvider{options: opts, now: now}
	p.runAgyModels = p.defaultAgyModels
	return p
}

// Warm starts one bounded background scan so the first authenticated catalog
// request normally hits a ready in-memory cache. It never delays Hub startup
// or holds any control-plane lock.
func (p *CatalogProvider) Warm(ctx context.Context) {
	if p == nil {
		return
	}
	go func() { _ = p.Catalog(ctx, false) }()
}

func (p *CatalogProvider) catalogOptions() CatalogOptions {
	if p == nil {
		return CatalogOptions{TTL: defaultCatalogTTL, CommandTimeout: defaultCatalogCmdTimeout}
	}
	opts := p.options
	if opts.TTL <= 0 {
		opts.TTL = defaultCatalogTTL
	}
	if opts.CommandTimeout <= 0 {
		opts.CommandTimeout = defaultCatalogCmdTimeout
	}
	if strings.TrimSpace(opts.AgyBin) == "" {
		opts.AgyBin = "agy"
	}
	if strings.TrimSpace(opts.CodexCachePath) == "" {
		opts.CodexCachePath = defaultCodexModelsCachePath()
	}
	if strings.TrimSpace(opts.MiniMaxConfigPath) == "" {
		opts.MiniMaxConfigPath = defaultMiniMaxConfigPath()
	}
	return opts
}

func (p *CatalogProvider) currentTime() time.Time {
	if p != nil && p.now != nil {
		return p.now()
	}
	return time.Now()
}

func defaultCodexModelsCachePath() string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".codex", "models_cache.json")
}

func defaultMiniMaxConfigPath() string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".minimax", "config.yaml")
}

// Catalog returns the current four-engine catalog. A warm cache is returned
// immediately unless refresh is requested. Refreshes are single-flight and
// bounded by CommandTimeout so a slow CLI can never stall control-plane work.
func (p *CatalogProvider) Catalog(ctx context.Context, refresh bool) protocol.EngineCatalog {
	if p == nil {
		return protocol.EngineCatalog{V: protocol.Version, GeneratedAt: time.Now().UTC().Format(time.RFC3339), Engines: []protocol.EngineCatalogEntry{}}
	}
	now := p.currentTime()
	p.mu.RLock()
	cached, hasCached, expiresAt, seq := p.cached, !p.expiresAt.IsZero(), p.expiresAt, p.refreshSeq
	p.mu.RUnlock()
	if hasCached && !refresh && now.Before(expiresAt) {
		return cloneCatalog(cached)
	}

	p.refreshMu.Lock()
	defer p.refreshMu.Unlock()
	p.mu.RLock()
	cached, hasCached, expiresAt, currentSeq := p.cached, !p.expiresAt.IsZero(), p.expiresAt, p.refreshSeq
	p.mu.RUnlock()
	// If another caller refreshed while this caller waited for the lock, reuse
	// that result instead of immediately launching a duplicate CLI scan.
	if hasCached && ((!refresh && p.currentTime().Before(expiresAt)) || (refresh && currentSeq != seq)) {
		return cloneCatalog(cached)
	}
	next := p.scan(ctx)
	p.mu.Lock()
	p.cached = next
	p.expiresAt = p.currentTime().Add(p.catalogOptions().TTL)
	p.refreshSeq++
	p.mu.Unlock()
	return cloneCatalog(next)
}

func cloneCatalog(in protocol.EngineCatalog) protocol.EngineCatalog {
	out := in
	out.Engines = make([]protocol.EngineCatalogEntry, len(in.Engines))
	for i, engine := range in.Engines {
		out.Engines[i] = engine
		out.Engines[i].DefaultEfforts = cloneStringsPreserveNil(engine.DefaultEfforts)
		out.Engines[i].Models = make([]protocol.EngineModelOption, len(engine.Models))
		for j, model := range engine.Models {
			out.Engines[i].Models[j] = model
			out.Engines[i].Models[j].Efforts = cloneStringsPreserveNil(model.Efforts)
		}
	}
	return out
}

func cloneStringsPreserveNil(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

// catalogEntryFor builds the static, capability-bearing part of one catalog
// entry from the engine registry. Scanners only fill in efforts, models and
// Notes, so the JSON protocol shape stays unchanged while provider IDs and
// feature flags have a single source of truth.
func catalogEntryFor(id string) protocol.EngineCatalogEntry {
	spec, ok := engine.Lookup(id)
	if !ok {
		spec.ID = strings.TrimSpace(id)
	}
	return protocol.EngineCatalogEntry{
		Provider:       spec.ID,
		SupportsModel:  spec.SupportsModel,
		SupportsEffort: spec.SupportsEffort,
		SupportsImages: spec.SupportsImages,
		Models:         []protocol.EngineModelOption{},
	}
}

// capabilitiesFromSpec derives the adapter transport capabilities from the
// same static engine spec so runner implementations cannot silently drift
// from the registry.
func capabilitiesFromSpec(spec engine.Spec) Capabilities {
	return Capabilities{
		SupportsResume:     spec.SupportsResume,
		SupportsStreamJSON: spec.SupportsStreamJSON,
		SupportsAddDir:     spec.SupportsAddDir,
	}
}

func (p *CatalogProvider) scan(ctx context.Context) protocol.EngineCatalog {
	opts := p.catalogOptions()
	if ctx == nil {
		ctx = context.Background()
	}
	specs := engine.All()
	engines := make([]protocol.EngineCatalogEntry, 0, len(specs))
	for _, spec := range specs {
		switch spec.ID {
		case "agy":
			engines = append(engines, p.scanAgy(ctx, opts))
		case "codex":
			engines = append(engines, scanCodex(opts.CodexCachePath))
		case "dsh":
			entry := catalogEntryFor(spec.ID)
			entry.Note = "沿用 DSF headless 默认配置"
			engines = append(engines, entry)
		case "mcode":
			engines = append(engines, scanMCode(opts.MiniMaxConfigPath))
		}
	}
	return protocol.EngineCatalog{
		V:           protocol.Version,
		GeneratedAt: p.currentTime().UTC().Format(time.RFC3339),
		Engines:     engines,
	}
}

func (p *CatalogProvider) scanAgy(ctx context.Context, opts CatalogOptions) protocol.EngineCatalogEntry {
	entry := catalogEntryFor("agy")
	entry.DefaultEfforts = []string{"none", "low", "medium", "high", "xhigh", "max"}
	run := p.runAgyModels
	if run == nil {
		run = p.defaultAgyModels
	}
	timeoutCtx, cancel := context.WithTimeout(ctx, opts.CommandTimeout)
	defer cancel()
	raw, err := run(timeoutCtx, opts.AgyBin, opts.AgyProxyURL)
	if err != nil {
		entry.Note = "无法读取 Antigravity 模型列表，将沿用 CLI 默认模型"
		return entry
	}
	entry.Models = parseAgyModels(raw)
	if len(entry.Models) == 0 {
		entry.Note = "Antigravity 模型列表为空，将沿用 CLI 默认模型"
	}
	return entry
}

func (p *CatalogProvider) defaultAgyModels(ctx context.Context, bin, proxyURL string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, bin, "models")
	cmd.Env = childEnvironment(true, proxyURL)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		return err
	}
	cmd.WaitDelay = time.Second
	var stdout limitedWriter
	stdout.buf.Grow(16 << 10)
	stdout.max = maxCatalogOutputBytes
	cmd.Stdout = &stdout
	cmd.Stderr = &limitedWriter{max: 16 << 10}
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return append([]byte(nil), stdout.buf.Bytes()...), nil
}

var agyReasoningEfforts = []string{"none", "low", "medium", "high", "xhigh", "max"}

func agyEffortRank(effort string) int {
	effort = strings.ToLower(strings.TrimSpace(effort))
	for index, candidate := range agyReasoningEfforts {
		if effort == candidate {
			return index
		}
	}
	return len(agyReasoningEfforts)
}

func agyEffortSuffix(id string) (string, string, bool) {
	lower := strings.ToLower(id)
	for _, effort := range agyReasoningEfforts {
		suffix := "-" + effort
		if strings.HasSuffix(lower, suffix) && len(id) > len(suffix) {
			return id[:len(id)-len(suffix)], effort, true
		}
	}
	return "", "", false
}

func agyDisplayVariant(display string) (string, string, bool) {
	trimmed := strings.TrimSpace(display)
	lower := strings.ToLower(trimmed)
	for _, effort := range agyReasoningEfforts {
		suffix := " (" + effort + ")"
		if strings.HasSuffix(lower, suffix) {
			clean := strings.TrimSpace(trimmed[:len(trimmed)-len(suffix)])
			if clean != "" {
				return clean, effort, true
			}
		}
	}
	return "", "", false
}

func appendAgyEffort(efforts []string, effort string) []string {
	for _, existing := range efforts {
		if existing == effort {
			return efforts
		}
	}
	return append(efforts, effort)
}

func parseAgyModels(raw []byte) []protocol.EngineModelOption {
	models := make([]protocol.EngineModelOption, 0)
	modelIndex := make(map[string]int)
	seenRawIDs := make(map[string]struct{})
	for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		id, display, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		id = strings.TrimSpace(id)
		display = strings.TrimSpace(display)
		if id == "" || strings.ContainsAny(id, "\x00\r\n") {
			continue
		}
		if _, exists := seenRawIDs[id]; exists {
			continue
		}
		seenRawIDs[id] = struct{}{}
		if display == "" {
			display = id
		}

		base, suffixEffort, hasSuffix := agyEffortSuffix(id)
		cleanDisplay, displayEffort, hasDisplayEffort := agyDisplayVariant(display)
		if hasSuffix && hasDisplayEffort && suffixEffort == displayEffort {
			if index, exists := modelIndex[base]; exists {
				models[index].Efforts = appendAgyEffort(models[index].Efforts, suffixEffort)
				if models[index].DefaultEffort == "" {
					models[index].DefaultEffort = suffixEffort
					models[index].DisplayName = cleanDisplay
				}
				continue
			}
			modelIndex[base] = len(models)
			models = append(models, protocol.EngineModelOption{
				ID:            base,
				DisplayName:   cleanDisplay,
				DefaultEffort: suffixEffort,
				Efforts:       []string{suffixEffort},
			})
			continue
		}

		if _, exists := modelIndex[id]; exists {
			continue
		}
		modelIndex[id] = len(models)
		models = append(models, protocol.EngineModelOption{
			ID:          id,
			DisplayName: display,
			Efforts:     []string{},
		})
	}
	for index := range models {
		sort.SliceStable(models[index].Efforts, func(i, j int) bool {
			return agyEffortRank(models[index].Efforts[i]) < agyEffortRank(models[index].Efforts[j])
		})
	}
	return models
}

func (p *CatalogProvider) cachedAgyModels() ([]protocol.EngineModelOption, bool) {
	if p == nil {
		return nil, false
	}
	p.mu.RLock()
	cached, hasCached := p.cached, !p.expiresAt.IsZero()
	p.mu.RUnlock()
	if !hasCached {
		return nil, false
	}
	for _, entry := range cached.Engines {
		if entry.Provider == "agy" {
			return entry.Models, true
		}
	}
	return nil, false
}

func agySelectedEffort(option protocol.EngineModelOption, requested string) string {
	requested = strings.ToLower(strings.TrimSpace(requested))
	if requested != "" {
		for _, available := range option.Efforts {
			if strings.EqualFold(available, requested) {
				return available
			}
		}
	}
	fallback := strings.ToLower(strings.TrimSpace(option.DefaultEffort))
	if fallback != "" {
		return fallback
	}
	if len(option.Efforts) > 0 {
		return option.Efforts[0]
	}
	return ""
}

func normalizeAgyModelEffort(model, effort string) (string, string) {
	model = strings.TrimSpace(model)
	effort = strings.TrimSpace(effort)
	if model == "" {
		return "", effort
	}
	if base, _, ok := agyEffortSuffix(model); ok {
		if effort != "" {
			return base + "-" + strings.ToLower(effort), ""
		}
		return model, ""
	}
	return model, effort
}

// ResolveAgyModelVariant maps a catalog base model plus a requested reasoning
// effort to one exact CLI model variant. The CLI rejects combining a suffixed
// model with --effort, so the resolved effort is always consumed here.
func (p *CatalogProvider) ResolveAgyModelVariant(_ context.Context, model, effort string) (string, string) {
	model = strings.TrimSpace(model)
	effort = strings.TrimSpace(effort)
	if model == "" {
		return "", effort
	}
	if models, ok := p.cachedAgyModels(); ok {
		for _, option := range models {
			if option.ID != model {
				continue
			}
			if len(option.Efforts) == 0 {
				return model, ""
			}
			return model + "-" + agySelectedEffort(option, effort), ""
		}
		if base, _, ok := agyEffortSuffix(model); ok {
			for _, option := range models {
				if option.ID != base {
					continue
				}
				if len(option.Efforts) == 0 {
					return base, ""
				}
				selected := agySelectedEffort(option, effort)
				if selected == "" {
					return model, ""
				}
				return base + "-" + selected, ""
			}
		}
	}
	return normalizeAgyModelEffort(model, effort)
}

func readBoundedFile(path string, maxBytes int64) ([]byte, error) {
	if strings.TrimSpace(path) == "" {
		return nil, os.ErrNotExist
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, errors.New("catalog file is too large")
	}
	return data, nil
}

func scanCodex(path string) protocol.EngineCatalogEntry {
	entry := catalogEntryFor("codex")
	entry.DefaultEfforts = []string{"low", "medium", "high", "xhigh"}
	discoveredEfforts := make(map[string]struct{})
	data, err := readBoundedFile(path, maxCatalogConfigBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			entry.Note = "未找到 Codex 本地模型缓存，将沿用 CLI 默认模型"
		} else {
			entry.Note = "无法读取 Codex 本地模型缓存，将沿用 CLI 默认模型"
		}
		return entry
	}
	var cache struct {
		Models []struct {
			Slug                     string `json:"slug"`
			DisplayName              string `json:"display_name"`
			Visibility               string `json:"visibility"`
			DefaultReasoningLevel    string `json:"default_reasoning_level"`
			SupportedReasoningLevels []struct {
				Effort string `json:"effort"`
			} `json:"supported_reasoning_levels"`
		} `json:"models"`
	}
	if err := json.Unmarshal(data, &cache); err != nil {
		entry.Note = "Codex 本地模型缓存无法解析，将沿用 CLI 默认模型"
		return entry
	}
	seen := make(map[string]struct{})
	for _, raw := range cache.Models {
		slug := strings.TrimSpace(raw.Slug)
		if slug == "" {
			continue
		}
		if _, exists := seen[slug]; exists {
			continue
		}
		visibility := strings.ToLower(strings.TrimSpace(raw.Visibility))
		if visibility == "hide" || visibility == "hidden" {
			continue
		}
		seen[slug] = struct{}{}
		display := strings.TrimSpace(raw.DisplayName)
		if display == "" {
			display = slug
		}
		efforts := make([]string, 0, len(raw.SupportedReasoningLevels))
		effortSeen := make(map[string]struct{})
		for _, level := range raw.SupportedReasoningLevels {
			effort := strings.TrimSpace(level.Effort)
			if effort == "" {
				continue
			}
			discoveredEfforts[effort] = struct{}{}
			if _, exists := effortSeen[effort]; exists {
				continue
			}
			effortSeen[effort] = struct{}{}
			efforts = append(efforts, effort)
		}
		entry.Models = append(entry.Models, protocol.EngineModelOption{
			ID: slug, DisplayName: display,
			DefaultEffort: strings.TrimSpace(raw.DefaultReasoningLevel), Efforts: efforts,
		})
	}
	if len(entry.Models) == 0 {
		entry.Note = "Codex 本地模型缓存为空，将沿用 CLI 默认模型"
	}
	ordered := []string{"minimal", "low", "medium", "high", "xhigh", "max"}
	efforts := make([]string, 0, len(ordered))
	for _, level := range ordered {
		if _, ok := discoveredEfforts[level]; ok {
			efforts = append(efforts, level)
		}
	}
	if len(efforts) > 0 {
		entry.DefaultEfforts = efforts
	}
	return entry
}

func scanMCode(path string) protocol.EngineCatalogEntry {
	entry := catalogEntryFor("mcode")
	entry.DefaultEfforts = []string{"low", "medium", "high", "max"}
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			entry.Note = "未找到 MiniMax 本地模型配置，将沿用 CLI 默认模型"
		} else {
			entry.Note = "无法读取 MiniMax 本地模型配置，将沿用 CLI 默认模型"
		}
		return entry
	}
	entry.Models, err = parseMiniMaxModels(f)
	_ = f.Close()
	if err != nil {
		entry.Models = []protocol.EngineModelOption{}
		entry.Note = "MiniMax 本地模型配置无法解析，将沿用 CLI 默认模型"
		return entry
	}
	if len(entry.Models) == 0 {
		entry.Note = "MiniMax 本地模型配置为空，将沿用 CLI 默认模型"
	}
	return entry
}

type catalogYAMLFrame struct {
	indent int
	key    string
}

func stripYAMLComment(line string) string {
	var quote rune
	escaped := false
	for i, r := range line {
		if escaped {
			escaped = false
			continue
		}
		if quote == '"' && r == '\\' {
			escaped = true
			continue
		}
		if r == '\'' || r == '"' {
			if quote == 0 {
				quote = r
			} else if quote == r {
				quote = 0
			}
			continue
		}
		if r == '#' && quote == 0 && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t') {
			return strings.TrimRight(line[:i], " \t")
		}
	}
	return strings.TrimRight(line, " \t")
}

func unquoteYAMLKey(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) >= 2 {
		if raw[0] == '"' && raw[len(raw)-1] == '"' {
			if value, err := strconvUnquote(raw); err == nil {
				return value
			}
		}
		if raw[0] == '\'' && raw[len(raw)-1] == '\'' {
			return strings.ReplaceAll(raw[1:len(raw)-1], "''", "'")
		}
	}
	return raw
}

func strconvUnquote(raw string) (string, error) {
	var value string
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return "", err
	}
	return value, nil
}

func splitYAMLMapping(line string) (string, string, bool) {
	var quote rune
	escaped := false
	for i, r := range line {
		if escaped {
			escaped = false
			continue
		}
		if quote == '"' && r == '\\' {
			escaped = true
			continue
		}
		if r == '\'' || r == '"' {
			if quote == 0 {
				quote = r
			} else if quote == r {
				quote = 0
			}
			continue
		}
		if r == ':' && quote == 0 {
			key := unquoteYAMLKey(line[:i])
			if key == "" {
				return "", "", false
			}
			value := strings.TrimSpace(line[i+1:])
			value = unquoteYAMLKey(value)
			return key, value, true
		}
	}
	return "", "", false
}

func parseMiniMaxModels(r io.Reader) ([]protocol.EngineModelOption, error) {
	models := make([]protocol.EngineModelOption, 0)
	indexByID := make(map[string]int)
	stack := make([]catalogYAMLFrame, 0, 8)
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 256*1024)
	for scanner.Scan() {
		rawLine := strings.TrimSuffix(scanner.Text(), "\r")
		if strings.ContainsRune(rawLine, '\t') {
			rawLine = strings.ReplaceAll(rawLine, "\t", "  ")
		}
		trimmedLeading := strings.TrimLeft(rawLine, " ")
		if strings.TrimSpace(trimmedLeading) == "" || strings.HasPrefix(strings.TrimSpace(trimmedLeading), "#") {
			continue
		}
		indent := len(rawLine) - len(trimmedLeading)
		line := strings.TrimSpace(stripYAMLComment(trimmedLeading))
		if line == "" || line == "---" || line == "..." {
			continue
		}
		if strings.HasPrefix(line, "- ") || line == "-" {
			continue
		}
		key, value, ok := splitYAMLMapping(line)
		if !ok {
			continue
		}
		for len(stack) > 0 && stack[len(stack)-1].indent >= indent {
			stack = stack[:len(stack)-1]
		}
		inProvider := len(stack) >= 1 && stack[0].key == "provider"
		providerName := ""
		if inProvider && len(stack) >= 2 {
			providerName = stack[1].key
		}
		inModels := inProvider && providerName != "" && len(stack) >= 3 &&
			stack[2].key == "models"
		if inModels && len(stack) == 3 && value == "" {
			id := providerName + "/" + key
			if strings.TrimSpace(id) != "/" {
				if _, exists := indexByID[id]; !exists {
					indexByID[id] = len(models)
					models = append(models, protocol.EngineModelOption{ID: id, DisplayName: key})
				}
			}
		}
		if inModels && len(stack) >= 4 && stack[len(stack)-1].key == stack[3].key &&
			key == "name" && value != "" {
			id := providerName + "/" + stack[3].key
			if idx, exists := indexByID[id]; exists {
				models[idx].DisplayName = value
			}
		}
		if value == "" {
			stack = append(stack, catalogYAMLFrame{indent: indent, key: key})
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return models, nil
}
