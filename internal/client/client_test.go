package client

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// newRetryClient returns a client against srv whose retry sleeps are recorded
// instead of waited.
func newRetryClient(srv *httptest.Server, slept *[]time.Duration) *Client {
	c := New("k", "a", "datadoghq.eu", false)
	c.SetBaseURL(srv.URL)
	c.SetBackoffSleep(func(_ context.Context, d time.Duration) error {
		*slept = append(*slept, d)
		return nil
	})
	return c
}

func TestRetryRule5xx(t *testing.T) {
	cases := []struct {
		name      string
		call      func(c *Client) error
		wantCalls int32
	}{
		{"GET retried", func(c *Client) error { _, err := c.Get(context.Background(), "x", nil); return err }, int32(MaxRetries + 1)},
		{"PUT retried", func(c *Client) error { _, err := c.Put(context.Background(), "x", map[string]any{}); return err }, int32(MaxRetries + 1)},
		{"DELETE retried", func(c *Client) error { return c.Delete(context.Background(), "x") }, int32(MaxRetries + 1)},
		{"read-only POST retried", func(c *Client) error { _, err := c.PostRead(context.Background(), "x", map[string]any{}); return err }, int32(MaxRetries + 1)},
		{"write POST not retried", func(c *Client) error { _, err := c.Post(context.Background(), "x", map[string]any{}); return err }, 1},
		{"PATCH not retried", func(c *Client) error { _, err := c.Patch(context.Background(), "x", map[string]any{}); return err }, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(http.StatusBadGateway)
			}))
			defer srv.Close()
			var slept []time.Duration
			if err := tc.call(newRetryClient(srv, &slept)); err == nil {
				t.Fatal("expected an error")
			}
			if calls.Load() != tc.wantCalls {
				t.Fatalf("calls = %d, want %d", calls.Load(), tc.wantCalls)
			}
		})
	}
}

func TestRetryRuleTransportError(t *testing.T) {
	cases := []struct {
		name      string
		call      func(c *Client) error
		wantCalls int32
	}{
		{"GET retried", func(c *Client) error { _, err := c.Get(context.Background(), "x", nil); return err }, int32(MaxRetries + 1)},
		{"read-only POST retried", func(c *Client) error { _, err := c.PostRead(context.Background(), "x", nil); return err }, int32(MaxRetries + 1)},
		{"write POST not retried", func(c *Client) error { _, err := c.Post(context.Background(), "x", nil); return err }, 1},
		{"PATCH not retried", func(c *Client) error { _, err := c.Patch(context.Background(), "x", nil); return err }, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			// Hijack and drop the connection: a transport error after the request arrived.
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				conn, _, _ := w.(http.Hijacker).Hijack()
				conn.Close()
			}))
			defer srv.Close()
			var slept []time.Duration
			if err := tc.call(newRetryClient(srv, &slept)); err == nil {
				t.Fatal("expected an error")
			}
			if calls.Load() != tc.wantCalls {
				t.Fatalf("calls = %d, want %d", calls.Load(), tc.wantCalls)
			}
		})
	}
}

func TestRetry429AnyMethodAndRetryAfterCap(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "3600")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	var slept []time.Duration
	// A write POST must still be retried on 429 (the request was refused).
	if _, err := newRetryClient(srv, &slept).Post(context.Background(), "x", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2", calls.Load())
	}
	if len(slept) != 1 || slept[0] != MaxRetryAfter {
		t.Fatalf("Retry-After wait = %v, want capped at %s", slept, MaxRetryAfter)
	}
}

func TestDryRunBlocksWritesOnly(t *testing.T) {
	var methods []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method+" "+r.URL.Path)
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	var out bytes.Buffer
	c := New("k", "a", "datadoghq.eu", false)
	c.SetBaseURL(srv.URL)
	c.SetDryRun(&out)
	ctx := context.Background()

	writes := []func() error{
		func() error { _, err := c.Post(ctx, "w", map[string]any{"a": 1}); return err },
		func() error { _, err := c.Put(ctx, "w", map[string]any{}); return err },
		func() error { _, err := c.Patch(ctx, "w", map[string]any{}); return err },
		func() error { return c.Delete(ctx, "w") },
	}
	for i, w := range writes {
		if err := w(); !errors.Is(err, ErrDryRun) {
			t.Fatalf("write %d: err = %v, want ErrDryRun", i, err)
		}
	}
	if len(methods) != 0 {
		t.Fatalf("dry-run sent requests: %v", methods)
	}
	if !strings.Contains(out.String(), "would send POST") || !strings.Contains(out.String(), `"a":1`) {
		t.Fatalf("dry-run output missing mutation: %q", out.String())
	}

	// Reads keep working, including read-only POSTs.
	if _, err := c.Get(ctx, "r", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.PostRead(ctx, "search", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if len(methods) != 2 {
		t.Fatalf("reads sent = %v, want 2", methods)
	}
}

func TestSiteURLs(t *testing.T) {
	cases := []struct {
		site, wantAPI, wantApp string
	}{
		{"", "https://api.datadoghq.eu", "https://app.datadoghq.eu"},
		{"datadoghq.eu", "https://api.datadoghq.eu", "https://app.datadoghq.eu"},
		{"datadoghq.com", "https://api.datadoghq.com", "https://app.datadoghq.com"},
		{"us3.datadoghq.com", "https://api.us3.datadoghq.com", "https://app.us3.datadoghq.com"},
		{"ap1.datadoghq.com", "https://api.ap1.datadoghq.com", "https://app.ap1.datadoghq.com"},
		// Non-datadoghq sites are given as the API host itself.
		{"api.ddog-gov.com", "https://api.ddog-gov.com", "https://app.ddog-gov.com"},
	}
	for _, tc := range cases {
		c := New("k", "a", tc.site, false)
		if c.baseURL != tc.wantAPI {
			t.Errorf("site %q: API base = %s, want %s", tc.site, c.baseURL, tc.wantAPI)
		}
		if got := c.AppURL(); got != tc.wantApp {
			t.Errorf("site %q: AppURL = %s, want %s", tc.site, got, tc.wantApp)
		}
	}
}

// A request that still fails after the retries must report the server's own
// error message, not just "failed after N retries".
func TestRetriesExhaustedKeepsServerMessage(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		body       string
		call       func(c *Client) error
		wantCalls  int32
		wantDetail string
	}{
		{
			name: "5xx on GET, v1 error body", status: 503, body: `{"errors":["upstream index unavailable"]}`,
			call:      func(c *Client) error { _, err := c.Get(context.Background(), "x", nil); return err },
			wantCalls: int32(MaxRetries + 1), wantDetail: "upstream index unavailable (failed after 3 retries)",
		},
		{
			name: "5xx on read-only POST, v2 error body", status: 500, body: `{"errors":[{"detail":"query window too large"}]}`,
			call:      func(c *Client) error { _, err := c.PostRead(context.Background(), "x", map[string]any{}); return err },
			wantCalls: int32(MaxRetries + 1), wantDetail: "query window too large (failed after 3 retries)",
		},
		{
			name: "429 on a write POST", status: 429, body: `{"errors":["Rate limit of 300 requests in 10 seconds reached"]}`,
			call:      func(c *Client) error { _, err := c.Post(context.Background(), "x", map[string]any{}); return err },
			wantCalls: int32(MaxRetries + 1), wantDetail: "Rate limit of 300 requests in 10 seconds reached (failed after 3 retries)",
		},
		{
			name: "5xx with a non-JSON body falls back to the status text", status: 502, body: "<html>bad gateway</html>",
			call:      func(c *Client) error { _, err := c.Get(context.Background(), "x", nil); return err },
			wantCalls: int32(MaxRetries + 1), wantDetail: "Bad Gateway (failed after 3 retries)",
		},
		{
			name: "5xx on a write POST is not retried and says nothing about retries", status: 500, body: `{"errors":["boom"]}`,
			call:      func(c *Client) error { _, err := c.Post(context.Background(), "x", map[string]any{}); return err },
			wantCalls: 1, wantDetail: "boom",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			var slept []time.Duration
			err := tc.call(newRetryClient(srv, &slept))
			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("want *APIError, got %T %v", err, err)
			}
			if apiErr.StatusCode != tc.status {
				t.Errorf("status = %d, want %d", apiErr.StatusCode, tc.status)
			}
			if apiErr.Detail != tc.wantDetail {
				t.Errorf("detail = %q, want %q", apiErr.Detail, tc.wantDetail)
			}
			if calls.Load() != tc.wantCalls {
				t.Errorf("calls = %d, want %d", calls.Load(), tc.wantCalls)
			}
		})
	}
}

// A retry that then succeeds returns the data and no error.
func TestRetryThenSuccess(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	var slept []time.Duration
	data, err := newRetryClient(srv, &slept).Get(context.Background(), "x", nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"ok":true}` || calls.Load() != 3 || len(slept) != 2 {
		t.Fatalf("data=%s calls=%d slept=%v", data, calls.Load(), slept)
	}
}

// Datadog's 429s carry X-RateLimit-Reset (seconds), not Retry-After.
func TestRetry429HonorsXRateLimitReset(t *testing.T) {
	cases := []struct {
		name    string
		headers map[string]string
		want    time.Duration
	}{
		{"X-RateLimit-Reset", map[string]string{"X-RateLimit-Reset": "7"}, 7 * time.Second},
		{"Retry-After wins over X-RateLimit-Reset", map[string]string{"Retry-After": "3", "X-RateLimit-Reset": "7"}, 3 * time.Second},
		{"X-RateLimit-Reset is capped", map[string]string{"X-RateLimit-Reset": "3600"}, MaxRetryAfter},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					for k, v := range tc.headers {
						w.Header().Set(k, v)
					}
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
				_, _ = w.Write([]byte(`{}`))
			}))
			defer srv.Close()
			var slept []time.Duration
			if _, err := newRetryClient(srv, &slept).Get(context.Background(), "x", nil); err != nil {
				t.Fatal(err)
			}
			if len(slept) != 1 || slept[0] != tc.want {
				t.Fatalf("slept = %v, want [%v]", slept, tc.want)
			}
		})
	}
}

// A transport error that survives the retries says how many were made.
func TestTransportErrorAfterRetriesMentionsRetries(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srv.Close() // connection refused from now on
	var slept []time.Duration
	c := newRetryClient(srv, &slept)

	_, err := c.Get(context.Background(), "x", nil)
	if err == nil || !strings.Contains(err.Error(), "request failed after 3 retries") {
		t.Fatalf("GET: want 'request failed after 3 retries', got %v", err)
	}
	_, err = c.Post(context.Background(), "x", map[string]any{})
	if err == nil || !strings.Contains(err.Error(), "request failed:") || strings.Contains(err.Error(), "retries") {
		t.Fatalf("write POST: want a plain 'request failed', got %v", err)
	}
}

// TestDryRunVerboseTracesOnlySentRequests: under --dry-run -v the "> METHOD"
// trace must list only requests that actually go out. A "> PUT" line for a
// blocked write reads as a write that was sent.
func TestDryRunVerboseTracesOnlySentRequests(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	origStderr := os.Stderr
	os.Stderr = w
	t.Cleanup(func() { os.Stderr = origStderr })

	var out bytes.Buffer
	c := New("k", "a", "datadoghq.eu", true)
	c.SetBaseURL(srv.URL)
	c.SetDryRun(&out)
	ctx := context.Background()
	_, getErr := c.Get(ctx, "nb", nil)
	_, putErr := c.Put(ctx, "nb", map[string]any{"a": 1})

	w.Close()
	os.Stderr = origStderr
	trace, _ := io.ReadAll(r)

	if getErr != nil {
		t.Fatalf("read under dry-run: %v", getErr)
	}
	if !errors.Is(putErr, ErrDryRun) {
		t.Fatalf("write under dry-run: err = %v, want ErrDryRun", putErr)
	}
	if !strings.Contains(string(trace), "> GET ") {
		t.Fatalf("verbose trace should show the GET that was sent, got %q", trace)
	}
	if strings.Contains(string(trace), "> PUT ") {
		t.Fatalf("verbose trace shows a PUT that was never sent: %q", trace)
	}
	if !strings.Contains(out.String(), "would send PUT") {
		t.Fatalf("dry-run notice missing: %q", out.String())
	}
}
