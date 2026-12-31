package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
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
