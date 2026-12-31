package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	pigeonmcp "pigeon/internal/mcp"
	udsclient "pigeon/internal/uds/client"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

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
