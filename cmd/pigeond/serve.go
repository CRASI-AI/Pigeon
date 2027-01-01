package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"pigeon/internal/adapter"
	"pigeon/internal/api"
	"pigeon/internal/apns"
	"pigeon/internal/core"
	"pigeon/internal/discovery"
	"pigeon/internal/observer"
	"pigeon/internal/protocol"
	"pigeon/internal/quota"
	"pigeon/internal/store"
	"pigeon/internal/telemetry"
	"pigeon/internal/uds"
)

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
	runnerManager.SetWorkspaceSessionRefresher(obs)
	obs.Start(obsCtx)
	stopObserver := func() {
		obsCancel()
		obs.Wait()
	}
	defer stopObserver()
	// Both admin reload and signal-driven exit request the same in-flight drain
	// through this coordinator. Reload keeps the 400ms response grace; the
	// signal path drains without adding delay before transport shutdown.
	shutdownCoord := newShutdownCoordinator(runnerManager, 400*time.Millisecond)
	srv, err := uds.ListenWithLock(abs, lock, hub, logger)
	if err != nil {
		_ = st.Close()
		return err
	}
	srv.SetReloadHandler(func(context.Context) (any, error) {
		active, already := shutdownCoord.RequestReload()
		return protocol.AdminReloadResult{
			Scheduled: true, AlreadyScheduled: already, ActiveRuns: active,
		}, nil
	})
	ctrl, _ := hub.ControlState(ctx)
	logger.Printf("serving socket=%s db=%s epoch=%d stopped=%v recovered=%+v", srv.SocketPath(), st.Path(), ctrl.Epoch, ctrl.Stopped, recovery)

	var (
		apiSrv      *api.Server
		apiDone     chan struct{}
		quotaStop   context.CancelFunc
		roleRefresh *roleRefreshCoalescer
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
		roleRefresh = newRoleRefreshCoalescer(func() {
			current, err := hub.ListRoles(context.Background())
			if err != nil {
				logger.Printf("reload roles for quota: %v", err)
				return
			}
			agg.Reconfigure(buildQuotaEntriesFromRoles(current, *agyProxy, *codexSessionsDir))
			telAgg.Reconfigure(buildTelemetryEntriesFromRoles(current, *agyBrainDir, *codexSessionsDir, *dshSessionsDir, *mcodeSessionsDir, *mcodeConfigFile))
		})
		// The Hub fires role-change hooks from per-trigger goroutines. Trigger
		// only records work and returns immediately; the coalescer serializes
		// rebuilds so a slow callback cannot overwrite newer roles, and a burst
		// of upsert_role/delete_role events collapses to one follow-up pass.
		hub.SetRolesChangedHook(func() { roleRefresh.Trigger() })
		apiSrv, err = api.Listen(*httpAddr, hub, api.Options{
			Quota: agg, Telemetry: telAgg, Discovery: scanner, Catalog: catalogProvider,
			Observer: obs, Logger: logger,
		})
		if err != nil {
			roleRefresh.Close()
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
			if roleRefresh != nil {
				roleRefresh.Close()
			}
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
		runShutdown(sigCtx, shutdownCoord, func(shutdownCtx context.Context) {
			if apiSrv != nil {
				if err := apiSrv.Shutdown(shutdownCtx); err != nil {
					logger.Printf("http api shutdown: %v", err)
				}
			}
			if err := srv.Shutdown(shutdownCtx); err != nil {
				logger.Printf("shutdown: %v", err)
			}
		})
	}()
	serveErr := srv.Serve()
	// An early Serve return must still unblock the shutdown goroutine: stop
	// cancels sigCtx, which routes the exit through the same drain path.
	stop()
	<-shutdownDone
	if apiDone != nil {
		<-apiDone
	}
	if roleRefresh != nil {
		roleRefresh.Close()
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
