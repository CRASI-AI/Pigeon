package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"pigeon/internal/adapter"
	"pigeon/internal/api"
	"pigeon/internal/apns"
	"pigeon/internal/core"
	"pigeon/internal/discovery"
	"pigeon/internal/engine"
	pigeonmcp "pigeon/internal/mcp"
	"pigeon/internal/observer"
	"pigeon/internal/protocol"
	"pigeon/internal/quota"
	"pigeon/internal/store"
	"pigeon/internal/telemetry"
	"pigeon/internal/uds"
	udsclient "pigeon/internal/uds/client"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

const noProxyValue = "localhost,127.0.0.1,::1,*.local"

const mainUsage = `pigeond — Pigeon Phase 1a Wave 2 local Hub

Usage:
  pigeond serve --data-dir <dir> [--http-addr <loopback-or-private-ip:port>]
      Start the single-instance Hub (SQLite WAL + private UDS at <dir>/pigeond.sock).
      HTTP/WS sync API is OFF unless --http-addr is given; wildcard binds are rejected.
      Optional APNs lock-screen hints: --apns-key-file <p8> --apns-key-id <id>
      --apns-team-id <team> --apns-topic <bundle-id> [--apns-env sandbox|production]
      [--apns-proxy <url>] [--apns-preview none|summary]. Without --apns-key-file
      APNs is silently off. Preview defaults to none and may be enabled locally
      via <data-dir>/apns-preview.mode containing summary.
  pigeond mcp --socket <path>
      Start the stateless stdio MCP server. Capability token is read from PIGEON_TOKEN.
  pigeond admin <command> --socket <path> [flags]
      Commands: create-mission, create-run, attach-observe, pair, devices,
      revoke-device, delete-device, prune-revoked-devices, update-device-apns,
      decide, stop, rearm, report, reload.
      Run "pigeond admin help" for flags.

Commands:
  serve   Start pigeond, its SQLite kernel, recovery scan and 0700/0600 UDS service.
  mcp     Expose exactly report, ask_human, gate_wait, handoff over stdio JSON-RPC.
  admin   Local-only Wave 1 smoke operations over the private UDS.
  help    Show this message.

Environment:
  PIGEON_TOKEN   Capability token read by "pigeond mcp" (never logged or persisted).
  Every spawned child gets NO_PROXY pinned to localhost,127.0.0.1,::1,*.local;
  all local traffic uses the Unix socket and never an HTTP proxy. The optional
  agy proxy is injected only into that child's environment slice.
`

const adminUsage = `pigeond admin — local-only operations over the private UDS / Hub database

Usage:
  pigeond admin create-mission --socket <path> --title <title> --workspace-key <key> [--template-ref <ref>]
  pigeond admin create-run --socket <path> --mission-id <id> [--policy-ref <ref>] [--scope-ref <ref>] [--baseline-ref <ref>] [--limits '<json>']
  pigeond admin attach-observe --socket <path> --mission-id <id> --run-id <id> --slot <slot> [--actor-id <id>] [--native-ref <ref>] [--binding-ref <ref>] [--ttl-seconds <n>]
  pigeond admin pair --socket <path> [--ttl-seconds <n>] [--name <name>] [--platform macos|ios]
      Print a one-time pairing code (<=180s TTL) and its expiry; the code is never logged.
  pigeond admin devices --socket <path>
      List paired devices without token material.
  pigeond admin revoke-device --socket <path> --device-id <id>
      Revoke one device; its active WebSocket is dropped promptly.
  pigeond admin delete-device --socket <path> --device-id <id>
      Delete one already-revoked device row; active devices are rejected.
  pigeond admin prune-revoked-devices --socket <path>
      Delete all revoked device rows while keeping active devices.
  pigeond admin update-device-apns --socket <path> --device-id <id> --apns-token <token>
      Store/clear the APNs token (no push is sent in Wave 2).
  pigeond admin decide --socket <path> --gate-id <id> --expected-rev <n> --subject <sha256> --decision approve|reject [--msg-id <id>] [--reply-text <text>] [--selected-option <text>] [--decider-id <id>]
  pigeond admin stop --socket <path> [--reason <text>]
  pigeond admin rearm --socket <path> --epoch <current-epoch>
  pigeond admin report --socket <path> [--mission-id <id> | --workspace-key <key>] [--slot executor] [--status done|progress|failed] [--summary <text> | --summary-file <path>]
      --mission-id wins over --workspace-key; --summary-file - reads the report body from stdin.
  pigeond admin reload --socket <path>
      Drain in-flight executions and exit cleanly so LaunchAgent KeepAlive restarts the upgraded binary.
  pigeond admin help

All commands print {"ok":true,"result":...} on stdout. A business rejection prints
{"ok":false,"error":{...}} on stderr and exits 1. Tokens are returned only by
attach-observe (capability token) and pair completion (device bearer token); the
Hub stores only SHA-256 digests. Device commands are authenticated over HTTP.
`

var errReported = errors.New("error already reported")

func main() {
	// Process-level loopback fallback. Child processes and individual
	// transports still receive their own env slice / Proxy function and never
	// rely on this mutation.
	_ = os.Setenv("NO_PROXY", noProxyValue)
	_ = os.Setenv("no_proxy", noProxyValue)
	if err := run(os.Args[1:]); err != nil {
		if !errors.Is(err, errReported) {
			fmt.Fprintln(os.Stderr, "pigeond:", err)
		}
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, mainUsage)
		return nil
	}
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Print(mainUsage)
		return nil
	case "serve":
		return runServe(args[1:])
	case "mcp":
		return runMCP(args[1:])
	case "admin":
		return runAdmin(args[1:])
	default:
		fmt.Fprint(os.Stderr, mainUsage)
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func newFlagSet(name, usage string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	return fs
}

func runServe(args []string) error {
	fs := newFlagSet("pigeond serve", `Usage: pigeond serve --data-dir <dir> [--http-addr <host:port>]

Starts one local Hub: instance lock, SQLite WAL kernel, crash recovery scan,
and private Unix-domain socket at <dir>/pigeond.sock (directory 0700, socket
0600). State, including stopped=true after a Kill, survives restart.

The HTTP/WebSocket sync API is disabled unless --http-addr is supplied. That
address must be loopback or an explicit private unicast IP (RFC1918, Tailscale
100.64.0.0/10, or IPv6 ULA); wildcard 0.0.0.0, :: and empty-host binds are
rejected before any socket is opened. --agy-proxy and --codex-sessions-dir are
optional native quota source settings. The quota cache is refreshed in the
background and never blocks the control plane. Read-only local telemetry path
overrides: --agy-brain-dir, --dsh-sessions-dir, --mcode-sessions-dir and
--mcode-config-file (Codex reuses --codex-sessions-dir).
External execution binary overrides: --codex-bin, --agy-bin, --dsh-bin and
--mcode-bin.
`)
	dataDir := fs.String("data-dir", "", "private Hub data directory (required)")
	httpAddr := fs.String("http-addr", "", "optional loopback/private unicast HTTP+WS address; empty disables HTTP")
	agyProxy := fs.String("agy-proxy", "", "optional proxy URL injected only into agy quota and execution child processes")
	codexSessionsDir := fs.String("codex-sessions-dir", "", "optional Codex rollout sessions root for read-only quota scan (default ~/.codex/sessions)")
	agyBrainDir := fs.String("agy-brain-dir", "", "optional Antigravity brain root for read-only local telemetry (default ~/.gemini/antigravity[/-cli]/brain)")
	dshSessionsDir := fs.String("dsh-sessions-dir", "", "optional DSF session root for read-only local telemetry (default ~/.dsh/sessions)")
	mcodeSessionsDir := fs.String("mcode-sessions-dir", "", "optional MiniMax Code session root for read-only local telemetry (default ~/.minimax/v2/sessions)")
	mcodeConfigFile := fs.String("mcode-config-file", "", "optional MiniMax Code config file for context window lookup (default ~/.minimax/config.yaml)")
	apnsKeyFile := fs.String("apns-key-file", "", "optional path to an Apple APNs .p8 auth key; empty silently disables push")
	apnsKeyID := fs.String("apns-key-id", "", "APNs key id paired with --apns-key-file")
	apnsTeamID := fs.String("apns-team-id", "", "Apple Developer team id paired with --apns-key-file")
	apnsTopic := fs.String("apns-topic", "", "APNs topic (the app bundle id) paired with --apns-key-file")
	apnsEnv := fs.String("apns-env", "sandbox", "APNs environment: sandbox or production")
	apnsProxy := fs.String("apns-proxy", "", "optional proxy URL set only on the APNs http.Transport.Proxy")
	apnsPreview := fs.String("apns-preview", "", "optional APNs lock-screen preview mode: none or summary (default none, or summary from <data-dir>/apns-preview.mode)")
	codexBin := fs.String("codex-bin", "", "optional Codex CLI executable override for external execution (default: codex on PATH)")
	agyBin := fs.String("agy-bin", "", "optional Antigravity CLI executable override for external execution (default: agy on PATH)")
	dshBin := fs.String("dsh-bin", "", "optional DSF/DSH CLI executable override for external execution (default: dsh on PATH)")
	mcodeBin := fs.String("mcode-bin", "", "optional MiniMax Code CLI executable override for external execution (default: mcode on PATH, then a home-directory fallback)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 || *dataDir == "" {
		fs.Usage()
		return errors.New("serve requires --data-dir and no positional arguments")
	}
	if *httpAddr != "" {
		if err := api.ValidateBindAddr(*httpAddr); err != nil {
			return fmt.Errorf("refusing --http-addr: %w", err)
		}
	}
	apnsEnvValue := strings.ToLower(strings.TrimSpace(*apnsEnv))
	if apnsEnvValue == "" {
		apnsEnvValue = "sandbox"
	}
	var apnsKeyPEM []byte
	if *apnsKeyFile != "" {
		if strings.TrimSpace(*apnsKeyID) == "" || strings.TrimSpace(*apnsTeamID) == "" || strings.TrimSpace(*apnsTopic) == "" {
			return errors.New("--apns-key-file requires --apns-key-id, --apns-team-id and --apns-topic")
		}
		if apnsEnvValue != "sandbox" && apnsEnvValue != "production" {
			return errors.New("--apns-env must be sandbox or production")
		}
		keyBytes, readErr := os.ReadFile(*apnsKeyFile)
		if readErr != nil {
			return fmt.Errorf("read --apns-key-file: %w", readErr)
		}
		apnsKeyPEM = keyBytes
	}
	abs, err := uds.PrepareDataDir(*dataDir)
	if err != nil {
		return err
	}
	apnsPreviewValue, err := resolveAPNSPreviewMode(*apnsPreview, abs)
	if err != nil {
		return err
	}
	// The instance lock must be won before the SQLite file is opened. A losing
	// second process never migrates or runs recovery against the same DB.
	lock, err := uds.AcquireInstanceLock(abs)
	if err != nil {
		return err
	}
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(abs, "pigeond.db"))
	if err != nil {
		_ = lock.Close()
		return err
	}
	hub, err := core.NewHub(st, core.Options{})
	if err != nil {
		_ = st.Close()
		_ = lock.Close()
		return err
	}
	if err := hub.EnsureDefaultRoles(ctx, defaultRoleSeeds()); err != nil {
		_ = st.Close()
		_ = lock.Close()
		return fmt.Errorf("seed default roles: %w", err)
	}
	recovery, err := hub.Recover(ctx)
	if err != nil {
		_ = st.Close()
		_ = lock.Close()
		return fmt.Errorf("startup recovery failed: %w", err)
	}
	logger := log.New(os.Stderr, "pigeond: ", log.LstdFlags|log.LUTC)
	unclean, err := uds.UncleanPreviousRun(abs)
	if err != nil {
		_ = st.Close()
		_ = lock.Close()
		return err
	}
	if unclean {
		// Baseline fail-closed rule: a serve process that vanished without its
		// clean-shutdown marker must make the next boot persist Stop before it
		// can accept any new work. Rearm then requires this newly read epoch.
		if _, err := hub.Stop(ctx, "startup: previous serve exited without clean shutdown"); err != nil {
			_ = st.Close()
			_ = lock.Close()
			return fmt.Errorf("freeze after unclean previous run: %w", err)
		}
		logger.Printf("unclean previous run detected; persisted stopped=true and advanced epoch")
	}
	removeMarker, err := uds.MarkRunning(abs)
	if err != nil {
		_ = st.Close()
		_ = lock.Close()
		return err
	}
	defer func() {
		if err := removeMarker(); err != nil {
			logger.Printf("running marker cleanup: %v", err)
		}
	}()
	scanner := discovery.NewScanner(discovery.Options{
		CodexSessionsDir: *codexSessionsDir,
		DSHSessionsDir:   *dshSessionsDir,
	})
	runnerManager := adapter.NewManager(hub, adapter.ManagerOptions{
		AgyProxyURL: strings.TrimSpace(*agyProxy),
	})
	runnerManager.Register(adapter.NewCodexRunner(*codexBin))
	runnerManager.Register(adapter.NewDSHRunner(*dshBin))
	runnerManager.Register(adapter.NewMCodeRunner(*mcodeBin))
	catalogProvider := adapter.NewCatalogProvider(adapter.CatalogOptions{
		AgyBin:            *agyBin,
		AgyProxyURL:       strings.TrimSpace(*agyProxy),
		MiniMaxConfigPath: *mcodeConfigFile,
	})
	agyRunner := adapter.NewAgyRunner(*agyBin)
	agyRunner.ResolveModel = catalogProvider.ResolveAgyModelVariant
	runnerManager.Register(agyRunner)
	catalogProvider.Warm(ctx)
	if !runnerManager.Attach() {
		_ = st.Close()
		_ = lock.Close()
		return errors.New("compose runner manager: Hub did not accept execution hooks")
	}
	defer runnerManager.CancelAll()
	obsCtx, obsCancel := context.WithCancel(context.Background())
	obs := observer.New(hub, runnerManager, observer.Options{Logger: logger})
	runnerManager.SetDispatchFinishedHook(obs.OnDispatchFinished)
	obs.Start(obsCtx)
	stopObserver := func() {
		obsCancel()
		obs.Wait()
	}
	defer stopObserver()
	reloadCtx, triggerReload := context.WithCancel(context.Background())
	defer triggerReload()
	srv, err := uds.ListenWithLock(abs, lock, hub, logger)
	if err != nil {
		_ = st.Close()
		return err
	}
	srv.SetReloadHandler(func(context.Context) (any, error) {
		active, already := runnerManager.RequestDrain(func() {
			time.Sleep(400 * time.Millisecond)
			triggerReload()
		})
		return protocol.AdminReloadResult{
			Scheduled: true, AlreadyScheduled: already, ActiveRuns: active,
		}, nil
	})
	ctrl, _ := hub.ControlState(ctx)
	logger.Printf("serving socket=%s db=%s epoch=%d stopped=%v recovered=%+v", srv.SocketPath(), st.Path(), ctrl.Epoch, ctrl.Stopped, recovery)

	var (
		apiSrv    *api.Server
		apiDone   chan struct{}
		quotaStop context.CancelFunc
	)
	if *httpAddr != "" {
		qctx, qcancel := context.WithCancel(context.Background())
		quotaStop = qcancel
		roles, roleErr := hub.ListRoles(ctx)
		if roleErr != nil {
			qcancel()
			_ = srv.Close()
			_ = st.Close()
			return fmt.Errorf("load roles for quota: %w", roleErr)
		}
		agg := quota.NewAggregator(
			buildQuotaEntriesFromRoles(roles, *agyProxy, *codexSessionsDir),
			quota.AggregatorOptions{},
		)
		agg.Start(qctx)
		telAgg := telemetry.NewAggregator(
			buildTelemetryEntriesFromRoles(roles, *agyBrainDir, *codexSessionsDir, *dshSessionsDir, *mcodeSessionsDir, *mcodeConfigFile),
			telemetry.AggregatorOptions{},
		)
		telAgg.Start(qctx)
		hub.SetRolesChangedHook(func() {
			current, err := hub.ListRoles(context.Background())
			if err != nil {
				logger.Printf("reload roles for quota: %v", err)
				return
			}
			agg.Reconfigure(buildQuotaEntriesFromRoles(current, *agyProxy, *codexSessionsDir))
			telAgg.Reconfigure(buildTelemetryEntriesFromRoles(current, *agyBrainDir, *codexSessionsDir, *dshSessionsDir, *mcodeSessionsDir, *mcodeConfigFile))
		})
		apiSrv, err = api.Listen(*httpAddr, hub, api.Options{
			Quota: agg, Telemetry: telAgg, Discovery: scanner, Catalog: catalogProvider,
			Observer: obs, Logger: logger,
		})
		if err != nil {
			qcancel()
			_ = srv.Close()
			_ = st.Close()
			return fmt.Errorf("start HTTP API: %w", err)
		}
		apiDone = make(chan struct{})
		go func() {
			defer close(apiDone)
			if err := apiSrv.Serve(); err != nil {
				logger.Printf("http api: %v", err)
			}
		}()
		logger.Printf("http api listening on %s", apiSrv.Addr())
	}

	// APNs stays silently disabled unless --apns-key-file is present. The
	// client owns its own proxy-scoped transport and never mutates the process
	// environment. The hook receives only neutral event summaries.
	var apnsClient *apns.Client
	if *apnsKeyFile != "" {
		client, aerr := apns.NewClient(apns.Config{
			KeyPEM: apnsKeyPEM, KeyID: strings.TrimSpace(*apnsKeyID),
			TeamID: strings.TrimSpace(*apnsTeamID), Topic: strings.TrimSpace(*apnsTopic),
			Environment: apnsEnvValue, ProxyURL: strings.TrimSpace(*apnsProxy),
			Logger: logger,
			OnInvalidToken: func(deviceID string) {
				clearCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if _, err := hub.UpdateDeviceAPNS(clearCtx, deviceID, ""); err != nil {
					logger.Printf("apns invalid-token clear failed")
				}
			},
		})
		if aerr != nil {
			if quotaStop != nil {
				quotaStop()
			}
			if apiSrv != nil {
				_ = apiSrv.Close()
			}
			_ = srv.Close()
			_ = st.Close()
			return fmt.Errorf("configure APNs push: %w", aerr)
		}
		apnsClient = client
		hub.SetPushEventHook(func(ev protocol.EventView) {
			dispatchAPNSPushEvent(hub, client, logger, ev, apnsPreviewValue)
		})
		logger.Printf("apns push enabled (env=%s preview=%s)", apnsEnvValue, apnsPreviewValue)
	}

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		select {
		case <-sigCtx.Done():
		case <-reloadCtx.Done():
		}
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		if apiSrv != nil {
			if err := apiSrv.Shutdown(shutdownCtx); err != nil {
				logger.Printf("http api shutdown: %v", err)
			}
		}
		if err := srv.Shutdown(shutdownCtx); err != nil {
			logger.Printf("shutdown: %v", err)
		}
	}()
	serveErr := srv.Serve()
	stop()
	<-shutdownDone
	if apiDone != nil {
		<-apiDone
	}
	if quotaStop != nil {
		quotaStop()
	}
	stopObserver()
	if apnsClient != nil {
		apnsClient.Close()
	}
	_ = st.Close()
	if err := removeMarker(); err != nil {
		logger.Printf("running marker cleanup: %v", err)
	}
	if serveErr != nil {
		return serveErr
	}
	return nil
}

// dispatchAPNSPushEvent is the composition-layer bridge from the core's
// neutral event summaries to APNs. It asks the hub for a narrow read-only
// metadata summary; only when previewMode is summary does it request the
// optional bounded preview candidate, which internal/apns force-sanitizes
// before any display field can enter the payload.
func dispatchAPNSPushEvent(hub *core.Hub, client *apns.Client, logger *log.Logger, ev protocol.EventView, previewMode string) {
	if client == nil {
		return
	}
	switch ev.Kind {
	case "gate.created", "control.stopped", "report.ready", "report.done":
	default:
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	meta := hub.PushEventMetadataWithPreview(ctx, ev, previewMode == "summary")
	gateID := ""
	if ev.Kind == "gate.created" {
		gateID = ev.EntityRef
	}
	devices, err := hub.ListDevices(ctx)
	if err != nil {
		logger.Printf("apns device lookup failed")
		return
	}
	n := apns.Notification{
		Kind: ev.Kind, MissionID: ev.MissionID, MissionTitle: meta.MissionTitle,
		WorkspaceKey: meta.WorkspaceKey, GateID: gateID, GateKind: meta.GateKind,
		RoleName: meta.RoleName, TargetRoleName: meta.TargetRoleName,
		OutcomeStatus: meta.OutcomeStatus, ArtifactCount: meta.ArtifactCount,
		EventSeq: ev.Seq, Preview: meta.Preview,
	}
	for _, device := range devices {
		if !device.Active || device.APNSToken == "" {
			continue
		}
		client.Enqueue(device.ID, device.APNSToken, n)
	}
}

// resolveAPNSPreviewMode picks the APNs lock-screen preview mode. An explicit
// --apns-preview value wins and must be none or summary; otherwise the optional
// private <data-dir>/apns-preview.mode file is read once at startup and only
// summary enables the sanitized preview. Missing or unrecognized file values
// fall back to none, preserving the zero-body baseline by default.
func resolveAPNSPreviewMode(explicit, dataDir string) (string, error) {
	value := strings.ToLower(strings.TrimSpace(explicit))
	if value != "" {
		switch value {
		case "none", "summary":
			return value, nil
		default:
			return "", fmt.Errorf("--apns-preview must be none or summary, got %q", explicit)
		}
	}
	raw, err := os.ReadFile(filepath.Join(dataDir, "apns-preview.mode"))
	if err != nil {
		return "none", nil
	}
	if strings.ToLower(strings.TrimSpace(string(raw))) == "summary" {
		return "summary", nil
	}
	return "none", nil
}

// defaultRoleSeeds is the first-run preset written only when the durable role
// table and its event history are both empty.
func defaultRoleSeeds() []protocol.RoleProfile {
	return []protocol.RoleProfile{
		{
			Slot: "orchestrator", DisplayName: "大脑",
			Description: "拆解目标、分派任务并整合结果",
			ColorToken:  "indigo", ProviderKind: "agy", SortOrder: 0, Enabled: true, Rev: 1,
		},
		{
			Slot: "reviewer", DisplayName: "评审",
			Description: "检查方案、证据与实现质量",
			ColorToken:  "purple", ProviderKind: "codex", SortOrder: 1, Enabled: true, Rev: 1,
		},
		{
			Slot: "executor", DisplayName: "执行官",
			Description: "推进实现、验证改动并交付结果",
			ColorToken:  "orange", ProviderKind: "dsh", SortOrder: 2, Enabled: true, Rev: 1,
		},
		{
			Slot: "mapper", DisplayName: "测绘",
			Description: "梳理代码与现场信息，划定改动范围",
			ColorToken:  "teal", ProviderKind: "mcode", SortOrder: 3, Enabled: true, Rev: 1,
		},
	}
}

// buildQuotaEntriesFromRoles turns the durable role table into bound quota
// cards. Disabled roles and roles without an engine binding are omitted.
// Unknown or not-yet-integrated engines stay visible through the honest
// unconfigured placeholder instead of fabricating a balance.
func buildQuotaEntriesFromRoles(roles []protocol.RoleProfile, agyProxy, codexSessionsDir string) []quota.Entry {
	ordered := append([]protocol.RoleProfile(nil), roles...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].SortOrder != ordered[j].SortOrder {
			return ordered[i].SortOrder < ordered[j].SortOrder
		}
		return ordered[i].Slot < ordered[j].Slot
	})
	if codexSessionsDir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			codexSessionsDir = filepath.Join(home, ".codex", "sessions")
		}
	}
	entries := make([]quota.Entry, 0, len(ordered))
	for _, role := range ordered {
		if !role.Enabled {
			continue
		}
		kind := strings.TrimSpace(role.ProviderKind)
		if kind == "" || strings.EqualFold(kind, "none") {
			continue
		}
		var provider quota.Provider
		spec, known := engine.Lookup(kind)
		if !known {
			entries = append(entries, quota.Entry{
				Slot: role.Slot, ProviderName: kind,
				Provider: quota.EmptyProvider{
					ProviderName: kind,
					Note:         "native quota source for this engine is not integrated yet",
				},
			})
			continue
		}
		switch spec.ID {
		case "agy":
			provider = quota.NewAgyProvider(quota.AgyOptions{Proxy: agyProxy})
		case "codex":
			provider = quota.NewCodexProvider(quota.CodexOptions{Dir: codexSessionsDir})
		case "dsh":
			provider = quota.NewDeepSeekProvider(quota.DeepSeekOptions{})
		case "mcode":
			provider = quota.NewMiniMaxProvider(quota.MiniMaxOptions{})
		}
		entries = append(entries, quota.Entry{Slot: role.Slot, ProviderName: spec.ID, Provider: provider})
	}
	return entries
}

// buildTelemetryEntriesFromRoles turns the durable role table into read-only
// telemetry entries. Aliases resolve to one canonical provider family; an
// unknown engine stays visible through the honest unconfigured placeholder.
// Disabled roles and roles without an engine binding are omitted.
func buildTelemetryEntriesFromRoles(roles []protocol.RoleProfile, agyBrainDir, codexSessionsDir, dshSessionsDir, mcodeSessionsDir, mcodeConfigFile string) []telemetry.Entry {
	ordered := append([]protocol.RoleProfile(nil), roles...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].SortOrder != ordered[j].SortOrder {
			return ordered[i].SortOrder < ordered[j].SortOrder
		}
		return ordered[i].Slot < ordered[j].Slot
	})
	entries := make([]telemetry.Entry, 0, len(ordered))
	for _, role := range ordered {
		if !role.Enabled {
			continue
		}
		kind := strings.TrimSpace(role.ProviderKind)
		if kind == "" || strings.EqualFold(kind, "none") {
			continue
		}
		var provider telemetry.Provider
		providerName := kind
		spec, known := engine.Lookup(kind)
		if !known {
			provider = telemetry.EmptyProvider{
				ProviderName: kind,
				Note:         "local telemetry source for this engine is not integrated yet",
			}
			entries = append(entries, telemetry.Entry{Slot: role.Slot, ProviderName: providerName, Provider: provider})
			continue
		}
		providerName = spec.ID
		switch spec.ID {
		case "agy":
			provider = telemetry.NewAgyProvider(telemetry.AgyOptions{Dir: agyBrainDir})
		case "codex":
			provider = telemetry.NewCodexProvider(telemetry.CodexOptions{Dir: codexSessionsDir})
		case "dsh":
			provider = telemetry.NewDSHProvider(telemetry.DSHOptions{Dir: dshSessionsDir})
		case "mcode":
			provider = telemetry.NewMCodeProvider(telemetry.MCodeOptions{
				Dir: mcodeSessionsDir, ConfigFile: mcodeConfigFile,
			})
		}
		entries = append(entries, telemetry.Entry{Slot: role.Slot, ProviderName: providerName, Provider: provider})
	}
	return entries
}

func runMCP(args []string) error {
	fs := newFlagSet("pigeond mcp", `Usage: pigeond mcp --socket <path>

Runs the stateless official Go SDK MCP server over newline-delimited stdio
JSON-RPC. Exactly four tools are exposed: report, ask_human, gate_wait, handoff.
The capability token is read from PIGEON_TOKEN and only sent over the UDS.
Only protocol messages are written to stdout; logs go to stderr.
`)
	socket := fs.String("socket", "", "path to pigeond serve socket (required)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 || *socket == "" {
		fs.Usage()
		return errors.New("mcp requires --socket and no positional arguments")
	}
	token := os.Getenv("PIGEON_TOKEN")
	if token == "" {
		return errors.New("PIGEON_TOKEN is required for pigeond mcp")
	}
	logger := log.New(os.Stderr, "pigeond-mcp: ", log.LstdFlags|log.LUTC)
	client := udsclient.NewClient(*socket)
	defer client.CloseIdleConnections()
	server := pigeonmcp.NewServer(client, token, logger)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := server.Run(ctx, &sdk.StdioTransport{}); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

func runAdmin(args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprint(os.Stdout, adminUsage)
		if len(args) == 0 {
			return nil
		}
		return nil
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "create-mission":
		return adminCreateMission(rest)
	case "create-run":
		return adminCreateRun(rest)
	case "attach-observe":
		return adminAttachObserve(rest)
	case "pair":
		return adminPair(rest)
	case "devices":
		return adminDevices(rest)
	case "revoke-device":
		return adminRevokeDevice(rest)
	case "delete-device":
		return adminDeleteDevice(rest)
	case "prune-revoked-devices":
		return adminPruneRevokedDevices(rest)
	case "update-device-apns":
		return adminUpdateDeviceAPNS(rest)
	case "decide":
		return adminDecide(rest)
	case "stop":
		return adminStop(rest)
	case "rearm":
		return adminRearm(rest)
	case "report":
		return adminReport(rest)
	case "reload":
		return adminReload(rest)
	default:
		fmt.Fprint(os.Stderr, adminUsage)
		return fmt.Errorf("unknown admin command %q", sub)
	}
}

func adminClient(socket string) (*udsclient.Client, context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	return udsclient.NewClient(socket), ctx, cancel
}

func printAdmin(resp *uds.AdminResponse) error {
	b, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	if !resp.OK {
		fmt.Fprintln(os.Stderr, string(b))
		return errReported
	}
	fmt.Println(string(b))
	return nil
}

func adminCreateMission(args []string) error {
	fs := newFlagSet("pigeond admin create-mission", adminUsage)
	socket := fs.String("socket", "", "pigeond UDS socket (required)")
	title := fs.String("title", "", "mission title (required)")
	workspace := fs.String("workspace-key", "", "workspace key (required)")
	template := fs.String("template-ref", "", "template reference (default core/0.1)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 || *socket == "" {
		return errors.New("create-mission requires --socket")
	}
	client, ctx, cancel := adminClient(*socket)
	defer cancel()
	defer client.CloseIdleConnections()
	resp, err := client.Admin(ctx, uds.AdminCreateMission, core.CreateMissionInput{
		Title: *title, WorkspaceKey: *workspace, TemplateRef: *template,
	})
	if err != nil {
		return err
	}
	return printAdmin(resp)
}

func adminCreateRun(args []string) error {
	fs := newFlagSet("pigeond admin create-run", adminUsage)
	socket := fs.String("socket", "", "pigeond UDS socket (required)")
	mission := fs.String("mission-id", "", "mission id (required)")
	policy := fs.String("policy-ref", "", "policy reference")
	scope := fs.String("scope-ref", "", "scope reference")
	baseline := fs.String("baseline-ref", "", "baseline reference")
	limits := fs.String("limits", "", "optional limits JSON, e.g. {\"max_turns\":2,\"max_handoffs\":2,\"max_depth\":1}")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 || *socket == "" {
		return errors.New("create-run requires --socket")
	}
	in := core.CreateRunInput{MissionID: *mission, PolicyRef: *policy, ScopeRef: *scope, BaselineRef: *baseline}
	if *limits != "" {
		var lim core.LimitsInput
		if pe := protocol.StrictDecode([]byte(*limits), &lim); pe != nil {
			return fmt.Errorf("invalid --limits: %s", pe.Message)
		}
		in.Limits = &lim
	}
	client, ctx, cancel := adminClient(*socket)
	defer cancel()
	defer client.CloseIdleConnections()
	resp, err := client.Admin(ctx, uds.AdminCreateRun, in)
	if err != nil {
		return err
	}
	return printAdmin(resp)
}

func adminAttachObserve(args []string) error {
	fs := newFlagSet("pigeond admin attach-observe", adminUsage)
	socket := fs.String("socket", "", "pigeond UDS socket (required)")
	mission := fs.String("mission-id", "", "mission id (required)")
	run := fs.String("run-id", "", "run id (required)")
	slot := fs.String("slot", "", "capability slot (required)")
	actor := fs.String("actor-id", "", "actor/principal id (default local-observer)")
	native := fs.String("native-ref", "", "optional native session reference")
	binding := fs.String("binding-ref", "", "optional binding reference")
	ttlSeconds := fs.Int64("ttl-seconds", 0, "capability token lifetime in seconds (default 300)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 || *socket == "" {
		return errors.New("attach-observe requires --socket")
	}
	client, ctx, cancel := adminClient(*socket)
	defer cancel()
	defer client.CloseIdleConnections()
	resp, err := client.Admin(ctx, uds.AdminAttachObserve, core.AttachObserveInput{
		MissionID: *mission, RunID: *run, Slot: *slot, ActorID: *actor,
		NativeRef: *native, BindingRef: *binding, TTLSeconds: *ttlSeconds,
	})
	if err != nil {
		return err
	}
	return printAdmin(resp)
}

func adminDecide(args []string) error {
	fs := newFlagSet("pigeond admin decide", adminUsage)
	socket := fs.String("socket", "", "pigeond UDS socket (required)")
	gate := fs.String("gate-id", "", "gate id (required)")
	expectedRev := fs.Int64("expected-rev", 0, "gate revision from ask_human or gate_wait (required)")
	subject := fs.String("subject", "", "gate subject hash (required)")
	decision := fs.String("decision", "", "approve or reject (required)")
	replyText := fs.String("reply-text", "", "optional human reply text")
	selected := fs.String("selected-option", "", "optional selected option")
	decider := fs.String("decider-id", "", "local human principal id")
	msgID := fs.String("msg-id", "", "optional idempotency key; retry with the same id returns the original decision")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 || *socket == "" {
		return errors.New("decide requires --socket")
	}
	client, ctx, cancel := adminClient(*socket)
	defer cancel()
	defer client.CloseIdleConnections()
	resp, err := client.Admin(ctx, uds.AdminDecide, core.DecideInput{
		GateID: *gate, ExpectedRev: *expectedRev, Subject: *subject, Decision: *decision,
		ReplyText: *replyText, SelectedOption: *selected, DeciderID: *decider, MsgID: *msgID,
	})
	if err != nil {
		return err
	}
	return printAdmin(resp)
}

func adminStop(args []string) error {
	fs := newFlagSet("pigeond admin stop", adminUsage)
	socket := fs.String("socket", "", "pigeond UDS socket (required)")
	reason := fs.String("reason", "", "optional stop reason (never a secret)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 || *socket == "" {
		return errors.New("stop requires --socket")
	}
	client, ctx, cancel := adminClient(*socket)
	defer cancel()
	defer client.CloseIdleConnections()
	resp, err := client.Admin(ctx, uds.AdminStop, struct {
		Reason string `json:"reason,omitempty"`
	}{Reason: *reason})
	if err != nil {
		return err
	}
	return printAdmin(resp)
}

func adminReload(args []string) error {
	fs := newFlagSet("pigeond admin reload", adminUsage)
	socket := fs.String("socket", "", "pigeond UDS socket (required)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 || *socket == "" {
		return errors.New("reload requires --socket")
	}
	client, ctx, cancel := adminClient(*socket)
	defer cancel()
	defer client.CloseIdleConnections()
	resp, err := client.Admin(ctx, uds.AdminReload, struct{}{})
	if err != nil {
		return err
	}
	return printAdmin(resp)
}

func adminRearm(args []string) error {
	fs := newFlagSet("pigeond admin rearm", adminUsage)
	socket := fs.String("socket", "", "pigeond UDS socket (required)")
	epoch := fs.Int64("epoch", 0, "current epoch returned by stop (required)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 || *socket == "" {
		return errors.New("rearm requires --socket")
	}
	client, ctx, cancel := adminClient(*socket)
	defer cancel()
	defer client.CloseIdleConnections()
	resp, err := client.Admin(ctx, uds.AdminRearm, struct {
		ExpectedEpoch int64 `json:"expected_epoch"`
	}{ExpectedEpoch: *epoch})
	if err != nil {
		return err
	}
	return printAdmin(resp)
}

func adminReport(args []string) error {
	fs := newFlagSet("pigeond admin report", adminUsage)
	socket := fs.String("socket", "", "pigeond UDS socket (required)")
	mission := fs.String("mission-id", "", "mission id (wins when both selectors are given)")
	workspace := fs.String("workspace-key", "", "select the most recently updated active mission for this workspace")
	slot := fs.String("slot", "executor", "authoring role slot (default executor)")
	status := fs.String("status", "done", "done, progress or failed")
	summary := fs.String("summary", "", "report body text")
	summaryFile := fs.String("summary-file", "", "read report body from this file; '-' reads stdin")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 || *socket == "" {
		return errors.New("report requires --socket")
	}
	if *summary != "" && *summaryFile != "" {
		return errors.New("report accepts either --summary or --summary-file, not both")
	}
	summaryText := *summary
	if *summaryFile != "" {
		body, err := readReportSummaryFile(*summaryFile)
		if err != nil {
			return err
		}
		summaryText = body
	}
	if strings.TrimSpace(summaryText) == "" {
		return errors.New("report requires --summary or --summary-file")
	}
	client, ctx, cancel := adminClient(*socket)
	defer cancel()
	defer client.CloseIdleConnections()
	resp, err := client.Report(ctx, core.AdminReportInput{
		MissionID: *mission, WorkspaceKey: *workspace, Slot: *slot,
		Status: *status, Summary: summaryText,
	})
	if err != nil {
		return err
	}
	return printAdmin(resp)
}

func readReportSummaryFile(path string) (string, error) {
	var reader io.Reader
	if path == "-" {
		reader = os.Stdin
	} else {
		file, err := os.Open(path)
		if err != nil {
			return "", err
		}
		defer file.Close()
		reader = file
	}
	body, err := io.ReadAll(io.LimitReader(reader, 8001))
	if err != nil {
		return "", err
	}
	if len(body) > 8000 {
		return "", errors.New("report summary exceeds 8000 bytes")
	}
	return string(body), nil
}

// localAdminHub opens the Hub database directly for device administration.
// Pairing codes and revocations are durable there, so the running serve
// process observes them without a second control protocol.
func localAdminHub(socket string) (*core.Hub, func(), error) {
	if socket == "" {
		return nil, nil, errors.New("--socket is required")
	}
	dataDir := filepath.Dir(socket)
	st, err := store.Open(context.Background(), filepath.Join(dataDir, "pigeond.db"))
	if err != nil {
		return nil, nil, err
	}
	hub, err := core.NewHub(st, core.Options{})
	if err != nil {
		_ = st.Close()
		return nil, nil, err
	}
	return hub, func() { _ = st.Close() }, nil
}

func localAdminError(err error) *protocol.Error {
	var pe *protocol.Error
	if errors.As(err, &pe) {
		return pe
	}
	return protocol.E(protocol.CodeInternal, "local admin operation failed")
}

func printLocalAdmin(result any, err error) error {
	if err != nil {
		b, _ := json.Marshal(uds.AdminResponse{OK: false, Error: localAdminError(err)})
		fmt.Fprintln(os.Stderr, string(b))
		return errReported
	}
	rb, merr := json.Marshal(result)
	if merr != nil {
		return merr
	}
	b, merr := json.Marshal(uds.AdminResponse{OK: true, Result: rb})
	if merr != nil {
		return merr
	}
	fmt.Println(string(b))
	return nil
}

func adminPair(args []string) error {
	fs := newFlagSet("pigeond admin pair", adminUsage)
	socket := fs.String("socket", "", "pigeond UDS socket (required; its directory holds the Hub database)")
	ttl := fs.Int64("ttl-seconds", 0, "pairing code lifetime in seconds (default 180, max 180)")
	name := fs.String("name", "", "optional default device name")
	platform := fs.String("platform", "", "optional default platform (macos or ios)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 || *socket == "" {
		return errors.New("pair requires --socket")
	}
	hub, closeHub, err := localAdminHub(*socket)
	if err != nil {
		return err
	}
	defer closeHub()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := hub.CreatePairing(ctx, core.CreatePairingInput{TTLSeconds: *ttl, Name: *name, Platform: *platform})
	return printLocalAdmin(out, err)
}

func adminDevices(args []string) error {
	fs := newFlagSet("pigeond admin devices", adminUsage)
	socket := fs.String("socket", "", "pigeond UDS socket (required)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 || *socket == "" {
		return errors.New("devices requires --socket")
	}
	hub, closeHub, err := localAdminHub(*socket)
	if err != nil {
		return err
	}
	defer closeHub()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := hub.ListDevices(ctx)
	return printLocalAdmin(out, err)
}

func adminRevokeDevice(args []string) error {
	fs := newFlagSet("pigeond admin revoke-device", adminUsage)
	socket := fs.String("socket", "", "pigeond UDS socket (required)")
	deviceID := fs.String("device-id", "", "device id to revoke (required)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 || *socket == "" || *deviceID == "" {
		return errors.New("revoke-device requires --socket and --device-id")
	}
	hub, closeHub, err := localAdminHub(*socket)
	if err != nil {
		return err
	}
	defer closeHub()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := hub.RevokeDevice(ctx, *deviceID)
	return printLocalAdmin(out, err)
}

func adminDeleteDevice(args []string) error {
	fs := newFlagSet("pigeond admin delete-device", adminUsage)
	socket := fs.String("socket", "", "pigeond UDS socket (required)")
	deviceID := fs.String("device-id", "", "already-revoked device id to delete (required)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 || *socket == "" || *deviceID == "" {
		return errors.New("delete-device requires --socket and --device-id")
	}
	hub, closeHub, err := localAdminHub(*socket)
	if err != nil {
		return err
	}
	defer closeHub()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := hub.DeleteRevokedDevice(ctx, *deviceID)
	return printLocalAdmin(out, err)
}

func adminPruneRevokedDevices(args []string) error {
	fs := newFlagSet("pigeond admin prune-revoked-devices", adminUsage)
	socket := fs.String("socket", "", "pigeond UDS socket (required)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 || *socket == "" {
		return errors.New("prune-revoked-devices requires --socket")
	}
	hub, closeHub, err := localAdminHub(*socket)
	if err != nil {
		return err
	}
	defer closeHub()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := hub.PruneRevokedDevices(ctx)
	return printLocalAdmin(out, err)
}

func adminUpdateDeviceAPNS(args []string) error {
	fs := newFlagSet("pigeond admin update-device-apns", adminUsage)
	socket := fs.String("socket", "", "pigeond UDS socket (required)")
	deviceID := fs.String("device-id", "", "device id (required)")
	apnsToken := fs.String("apns-token", "", "APNs token to store; empty clears it (no push is sent in Wave 2)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 || *socket == "" || *deviceID == "" {
		return errors.New("update-device-apns requires --socket and --device-id")
	}
	hub, closeHub, err := localAdminHub(*socket)
	if err != nil {
		return err
	}
	defer closeHub()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := hub.UpdateDeviceAPNS(ctx, *deviceID, *apnsToken)
	return printLocalAdmin(out, err)
}
