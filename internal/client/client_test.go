package client

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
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
