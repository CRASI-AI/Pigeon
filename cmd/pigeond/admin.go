package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"pigeon/internal/core"
	"pigeon/internal/protocol"
	"pigeon/internal/store"
	"pigeon/internal/uds"
	udsclient "pigeon/internal/uds/client"
)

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
