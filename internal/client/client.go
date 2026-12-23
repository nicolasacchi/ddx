package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/nicolasacchi/clicore/redact"
)

const (
	MaxRetries = 3
	Timeout    = 30 * time.Second

	// MaxRetryAfter caps how long a Retry-After header can make us wait.
	MaxRetryAfter = 60 * time.Second
)

// ErrDryRun is returned by the client in --dry-run mode instead of sending a
// state-changing request. The command layer treats it as a clean exit 0.
var ErrDryRun = errors.New("dry-run: request not sent")

type Client struct {
	http       *http.Client
	apiKey     string
	appKey     string
	site       string
	baseURL    string
	verbose    bool
	maxRetries int

	// dryRunOut, when non-nil, switches the client to dry-run: any
	// state-changing request is printed there and never sent.
	dryRunOut io.Writer

	// backoffSleep overrides the retry sleep in rate-limited calls (tests).
	backoffSleep func(ctx context.Context, d time.Duration) error
	// retryNotify, if set, is told about retry waits longer than 2s (the CLI
	// prints a one-line stderr note unless --quiet).
	retryNotify func(d time.Duration, why string)
}

// New creates a Datadog API client. The site parameter determines the base URL
// (e.g., "datadoghq.eu" → "https://api.datadoghq.eu").
func New(apiKey, appKey, site string, verbose bool) *Client {
	if site == "" {
		site = "datadoghq.eu"
	}
	baseURL := siteToBaseURL(site)
	return &Client{
		http:       &http.Client{Timeout: Timeout},
		apiKey:     apiKey,
		appKey:     appKey,
		site:       site,
		baseURL:    baseURL,
		verbose:    verbose,
		maxRetries: MaxRetries,
	}
}

func siteToBaseURL(site string) string {
	if site == "" {
		site = "datadoghq.eu"
	}
	// "datadoghq.eu" → "https://api.datadoghq.eu"
	// "datadoghq.com" → "https://api.datadoghq.com"
	// "us3.datadoghq.com" → "https://api.us3.datadoghq.com"
	if strings.Contains(site, "datadoghq") {
		return "https://api." + site
	}
	return "https://" + site
}

// AppURL returns the base URL of the Datadog web UI for the client's site
// ("datadoghq.com" → "https://app.datadoghq.com"), for deep links. A site
// given as an API host ("api.ddog-gov.com") maps to its "app." sibling.
func (c *Client) AppURL() string {
	site := strings.TrimPrefix(c.site, "api.")
	if strings.HasPrefix(site, "app.") {
		return "https://" + site
	}
	return "https://app." + site
}

// SetDryRun puts the client in dry-run mode: state-changing requests are
// described on w and never sent (Do returns ErrDryRun). Reads still go out.
func (c *Client) SetDryRun(w io.Writer) { c.dryRunOut = w }

// isWrite reports whether a request changes server state. POST is a write
// unless the caller marked it read-only (search/aggregate/query endpoints).
func isWrite(method string, readOnly bool) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	case http.MethodPost:
		return !readOnly
	}
	return true
}

// canRetryTransport reports whether a transport error / 5xx may be retried:
// idempotent methods and read-only POSTs only. A timeout or 502/504 on a
// non-idempotent write can follow a committed write, so it is never re-sent.
func canRetryTransport(method string, readOnly bool) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete, http.MethodOptions:
		return true
	case http.MethodPost:
		return readOnly
	}
	return false
}

// Get performs a GET request and returns the response body as raw JSON.
func (c *Client) Get(ctx context.Context, path string, params url.Values) (json.RawMessage, error) {
	u := c.buildURL(path, params)
	return c.doRequest(ctx, http.MethodGet, u, nil, true)
}

// Post performs a state-changing POST with a JSON body. It is never retried on
// transport errors or 5xx, and is blocked in --dry-run. Read-only POSTs
// (search, aggregate, query) must use PostRead.
func (c *Client) Post(ctx context.Context, path string, body any) (json.RawMessage, error) {
	u := c.buildURL(path, nil)
	return c.doJSON(ctx, http.MethodPost, u, body, false)
}

// PostRead performs a read-only POST (search / aggregate / query endpoints):
// retryable like a GET and allowed under --dry-run.
func (c *Client) PostRead(ctx context.Context, path string, body any) (json.RawMessage, error) {
	u := c.buildURL(path, nil)
	return c.doJSON(ctx, http.MethodPost, u, body, true)
}

// Put performs a PUT request with a JSON body.
func (c *Client) Put(ctx context.Context, path string, body any) (json.RawMessage, error) {
	u := c.buildURL(path, nil)
	return c.doJSON(ctx, http.MethodPut, u, body, false)
}

// Patch performs a PATCH request with a JSON body.
func (c *Client) Patch(ctx context.Context, path string, body any) (json.RawMessage, error) {
	u := c.buildURL(path, nil)
	return c.doJSON(ctx, http.MethodPatch, u, body, false)
}

// Delete performs a DELETE request.
func (c *Client) Delete(ctx context.Context, path string) error {
	u := c.buildURL(path, nil)
	_, err := c.doRequest(ctx, http.MethodDelete, u, nil, false)
	return err
}

func (c *Client) buildURL(path string, params url.Values) string {
	if strings.HasPrefix(path, "http") {
		return path
	}
	u := c.baseURL + "/" + strings.TrimLeft(path, "/")
	if len(params) > 0 {
		u += "?" + params.Encode()
	}
	return u
}

func (c *Client) doJSON(ctx context.Context, method, rawURL string, body any, readOnly bool) (json.RawMessage, error) {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(body); err != nil {
		return nil, fmt.Errorf("encode request body: %w", err)
	}
	return c.doRequest(ctx, method, rawURL, &buf, readOnly)
}

func (c *Client) doRequest(ctx context.Context, method, rawURL string, body io.Reader, readOnly bool) (json.RawMessage, error) {
	var bodyBytes []byte
	if body != nil {
		var err error
		bodyBytes, err = io.ReadAll(body)
		if err != nil {
			return nil, fmt.Errorf("read request body: %w", err)
		}
	}

	// The dry-run gate runs before the verbose trace: a "> PUT ..." line under
	// --dry-run -v reads as a request that went out, when none did.
	if c.dryRunOut != nil && isWrite(method, readOnly) {
		// A failed write of the preview has no recovery; the request is not
		// sent either way.
		_, _ = fmt.Fprintf(c.dryRunOut, "--dry-run: would send %s %s, no changes made\n", method, redact.URL(rawURL))
		if b := bytes.TrimSpace(bodyBytes); len(b) > 0 && string(b) != "null" {
			_, _ = fmt.Fprintf(c.dryRunOut, "%s\n", redact.Body(b))
		}
		return nil, ErrDryRun
	}

	if c.verbose {
		fmt.Fprintf(os.Stderr, "> %s %s\n", method, redact.URL(rawURL))
		if len(bodyBytes) > 0 {
			fmt.Fprintf(os.Stderr, "> Body: %s\n", redact.Body(bodyBytes))
		}
	}

	start := time.Now()
	resp, retries, err := c.doWithRetry(ctx, method, rawURL, bodyBytes, canRetryTransport(method, readOnly))
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }() // body is fully read below
	elapsed := time.Since(start)

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}

	if c.verbose {
		fmt.Fprintf(os.Stderr, "< %d %s (%s, %s)\n", resp.StatusCode, http.StatusText(resp.StatusCode), elapsed.Round(time.Millisecond), humanBytes(len(respBody)))
	}

	if resp.StatusCode == http.StatusNoContent {
		return json.RawMessage("{}"), nil
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if c.verbose {
			fmt.Fprintf(os.Stderr, "< Body: %s\n", redact.Body(respBody))
		}
		apiErr := c.parseError(respBody, resp.StatusCode)
		if retries > 0 {
			// Keep the server's own message (parsed above) and say we retried.
			apiErr.Detail += fmt.Sprintf(" (failed after %d retries)", retries)
		}
		return nil, apiErr
	}

	if len(respBody) == 0 {
		return json.RawMessage("{}"), nil
	}

	return json.RawMessage(respBody), nil
}

func (c *Client) setHeaders(req *http.Request) {
	req.Header.Set("DD-API-KEY", c.apiKey)
	req.Header.Set("DD-APPLICATION-KEY", c.appKey)
	req.Header.Set("Accept", "application/json")
	if req.Method == http.MethodPost || req.Method == http.MethodPatch || req.Method == http.MethodPut {
		req.Header.Set("Content-Type", "application/json")
	}
}

// doWithRetry sends the request, retrying per the retry rule. It returns the
// final response — including a still-failing 429/5xx once the retries are
// used up, so the caller can report the server's own error body — and how
// many retries were made.
func (c *Client) doWithRetry(ctx context.Context, method, rawURL string, bodyBytes []byte, retryTransport bool) (*http.Response, int, error) {
	for attempt := 0; ; attempt++ {
		var bodyReader io.Reader
		if len(bodyBytes) > 0 {
			bodyReader = bytes.NewReader(bodyBytes)
		}
		req, err := http.NewRequestWithContext(ctx, method, rawURL, bodyReader)
		if err != nil {
			return nil, attempt, fmt.Errorf("create request: %w", err)
		}
		c.setHeaders(req)

		resp, err := c.http.Do(req)
		if err != nil {
			if !retryTransport || attempt == c.maxRetries {
				if attempt > 0 {
					return nil, attempt, fmt.Errorf("request failed after %d retries: %w", attempt, err)
				}
				return nil, attempt, fmt.Errorf("request failed: %w", err)
			}
			delay := retryDelay(attempt, "")
			if c.verbose {
				fmt.Fprintf(os.Stderr, "! request error, retrying in %s (attempt %d/%d)\n", delay, attempt+1, c.maxRetries)
			}
			if err := c.sleep(ctx, delay); err != nil {
				return nil, attempt, err
			}
			continue
		}

		// 429 is safe to retry for any method (the request was refused); 5xx
		// only when the method is idempotent or a read-only POST.
		retryable := resp.StatusCode == http.StatusTooManyRequests || (resp.StatusCode >= 500 && retryTransport)
		if !retryable || attempt == c.maxRetries {
			return resp, attempt, nil
		}
		_ = resp.Body.Close()
		delay := retryDelay(attempt, retryAfterHeader(resp.Header))
		if c.verbose {
			fmt.Fprintf(os.Stderr, "! %d %s, retrying in %s (attempt %d/%d)\n",
				resp.StatusCode, http.StatusText(resp.StatusCode), delay, attempt+1, c.maxRetries)
		}
		if err := c.sleep(ctx, delay); err != nil {
			return nil, attempt, err
		}
	}
}

// retryAfterHeader returns the server's wait hint in seconds: Retry-After, or
// Datadog's X-RateLimit-Reset (seconds until the rate-limit window resets),
// which is what its 429 responses carry.
func retryAfterHeader(h http.Header) string {
	if v := h.Get("Retry-After"); v != "" {
		return v
	}
	return h.Get("X-RateLimit-Reset")
}

// sleep waits d (or the test override from SetBackoffSleep) honouring ctx.
func (c *Client) sleep(ctx context.Context, d time.Duration) error {
	if c.backoffSleep != nil {
		return c.backoffSleep(ctx, d)
	}
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Client) parseError(body []byte, statusCode int) *APIError {
	apiErr := &APIError{StatusCode: statusCode}

	// Datadog returns errors in multiple formats
	var errResp map[string]any
	if json.Unmarshal(body, &errResp) == nil {
		// v1: {"errors": ["message"]}
		if errs, ok := errResp["errors"].([]any); ok && len(errs) > 0 {
			if msg, ok := errs[0].(string); ok {
				apiErr.Detail = msg
			}
		}
		// v2: {"errors": [{"detail": "..."}]}
		if errs, ok := errResp["errors"].([]any); ok && len(errs) > 0 {
			if obj, ok := errs[0].(map[string]any); ok {
				if d, ok := obj["detail"].(string); ok {
					apiErr.Detail = d
				}
			}
		}
		// {"message": "..."}
		if msg, ok := errResp["message"].(string); ok && apiErr.Detail == "" {
			apiErr.Detail = msg
		}
	}

	if apiErr.Detail == "" {
		switch statusCode {
		case 401:
			apiErr.Detail = "authentication failed — check DD_API_KEY and DD_APP_KEY"
		case 403:
			apiErr.Detail = "forbidden — your App key may lack required scopes"
		case 404:
			apiErr.Detail = "resource not found"
		default:
			apiErr.Detail = http.StatusText(statusCode)
		}
	}

	apiErr.Hint = hintForError(statusCode)
	return apiErr
}

func retryDelay(attempt int, retryAfter string) time.Duration {
	if retryAfter != "" {
		if seconds, err := strconv.Atoi(retryAfter); err == nil && seconds > 0 {
			return min(time.Duration(seconds)*time.Second, MaxRetryAfter)
		}
	}
	base := time.Duration(math.Pow(2, float64(attempt))) * time.Second
	jitter := time.Duration(rand.IntN(500)) * time.Millisecond
	return base + jitter
}

func humanBytes(b int) string {
	if b < 1024 {
		return fmt.Sprintf("%dB", b)
	}
	kb := float64(b) / 1024
	if kb < 1024 {
		return fmt.Sprintf("%.1fKB", kb)
	}
	return fmt.Sprintf("%.1fMB", kb/1024)
}
