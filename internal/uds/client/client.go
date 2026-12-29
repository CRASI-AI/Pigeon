// Package udsclient is the stateless client side of Pigeon's private UDS
// transport. It imports no storage, core, or adapter package.
package udsclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"pigeon/internal/protocol"
)

const maxReplyBody = 8 << 20

// Client talks only over the supplied Unix-domain socket. Transport.Proxy is
// deliberately nil (never environment-derived), so local calls cannot be
// hijacked by HTTP(S)_PROXY.
type Client struct {
	socketPath string
	hc         *http.Client
}

func NewClient(socketPath string) *Client {
	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			d := net.Dialer{Timeout: 5 * time.Second}
			return d.DialContext(ctx, "unix", socketPath)
		},
		DisableCompression:  true,
		MaxIdleConns:        8,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     60 * time.Second,
	}
	return &Client{
		socketPath: socketPath,
		hc:         &http.Client{Transport: tr},
	}
}

func (c *Client) CloseIdleConnections() { c.hc.CloseIdleConnections() }

func (c *Client) do(ctx context.Context, method, path string, body []byte, token string) ([]byte, int, error) {
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://pigeond"+path, rdr)
	if err != nil {
		return nil, 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxReplyBody))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return b, resp.StatusCode, nil
}

// CallTool forwards raw MCP arguments to /v0/rpc. The Hub performs the strict
// duplicate-key/JCS parsing; the proxy does not interpret business payloads.
func (c *Client) CallTool(ctx context.Context, token, tool string, args json.RawMessage) (protocol.Receipt, error) {
	if len(strings.TrimSpace(string(args))) == 0 {
		return protocol.Receipt{}, errors.New("uds: empty tool arguments")
	}
	body, err := json.Marshal(protocol.RPCRequest{Tool: tool, Arguments: args})
	if err != nil {
		return protocol.Receipt{}, err
	}
	out, status, err := c.do(ctx, http.MethodPost, "/v0/rpc", body, token)
	if err != nil {
		return protocol.Receipt{}, fmt.Errorf("uds: call tool: %w", err)
	}
	if status != http.StatusOK {
		return protocol.Receipt{}, fmt.Errorf("uds: unexpected HTTP status %d", status)
	}
	var receipt protocol.Receipt
	if err := json.Unmarshal(out, &receipt); err != nil {
		return protocol.Receipt{}, fmt.Errorf("uds: invalid receipt: %w", err)
	}
	if receipt.V == "" {
		return protocol.Receipt{}, errors.New("uds: receipt is missing protocol version")
	}
	return receipt, nil
}

// Admin invokes one of the local admin operations. Business errors are returned
// in AdminResponse.Error with a nil Go error; only transport failures are error.
func (c *Client) Admin(ctx context.Context, op string, input any) (*protocol.AdminResponse, error) {
	if input == nil {
		input = struct{}{}
	}
	body, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	out, status, err := c.do(ctx, http.MethodPost, "/v0/admin/"+url.PathEscape(op), body, "")
	if err != nil {
		return nil, fmt.Errorf("uds: admin %s: %w", op, err)
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("uds: admin %s: unexpected HTTP status %d", op, status)
	}
	var resp protocol.AdminResponse
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, fmt.Errorf("uds: admin %s: invalid response: %w", op, err)
	}
	return &resp, nil
}

// Report writes one local progress/result report through the private UDS
// report route. The payload is forwarded as-is so this stateless client does
// not import the core domain types.
func (c *Client) Report(ctx context.Context, in any) (*protocol.AdminResponse, error) {
	return c.Admin(ctx, "report", in)
}

func (c *Client) Health(ctx context.Context) error {
	out, status, err := c.do(ctx, http.MethodGet, "/v0/health", nil, "")
	if err != nil {
		return err
	}
	if status != http.StatusOK || !json.Valid(out) {
		return fmt.Errorf("uds: unhealthy response (status %d)", status)
	}
	return nil
}
