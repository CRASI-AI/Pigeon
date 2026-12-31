package quota

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

// QuotaHTTPClient and the narrow transport aliases below are the only surface
// through which native quota providers touch net/http. They keep Providers
// isolated from concrete transport construction and let offline quota fixtures
// use httptest with plain quota types. This file is the sole place in
// internal/quota allowed to import net/http, and it only performs a bounded,
// read-only GET (see FetchQuotaJSON); server construction and listeners are
// out of bounds for the quota package.
type QuotaHTTPClient = *http.Client
type QuotaRoundTripper = http.RoundTripper
type QuotaHTTPRequest = http.Request
type QuotaHTTPResponse = http.Response
type QuotaResponseWriter = http.ResponseWriter

// NewQuotaHTTPClient returns an empty standard library client. Callers may
// set its Transport or Timeout before passing it to a quota Provider.
func NewQuotaHTTPClient() QuotaHTTPClient {
	return &http.Client{}
}

// QuotaDefaultTransport returns the process-wide standard library transport,
// including its environment proxy and connection-pool behavior.
func QuotaDefaultTransport() QuotaRoundTripper {
	return http.DefaultTransport
}

const quotaHTTPMaxBody = 1 << 20

// ErrQuotaInvalidJSON marks a successful HTTP response whose body could not
// be decoded into the provider's expected shape.
var ErrQuotaInvalidJSON = errors.New("quota response was not valid JSON")

// FetchQuotaJSON performs one bounded, read-only JSON GET. The bearer token is
// sent only in the request header and is never copied into returned errors.
// A nil client uses http.DefaultClient; callers bound the request with ctx.
// Non-2xx responses return their status code and a nil error, leaving the
// provider to choose a sanitized diagnostic.
func FetchQuotaJSON(ctx context.Context, client QuotaHTTPClient, endpoint, bearer string, out any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, errors.New("invalid quota endpoint")
	}
	req.Header.Set("Accept", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, errors.New("quota request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return resp.StatusCode, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, quotaHTTPMaxBody+1))
	if err != nil {
		return resp.StatusCode, errors.New("quota response could not be read")
	}
	if len(body) > quotaHTTPMaxBody {
		return resp.StatusCode, errors.New("quota response was too large")
	}
	if err := json.Unmarshal(body, out); err != nil {
		return resp.StatusCode, ErrQuotaInvalidJSON
	}
	return resp.StatusCode, nil
}
