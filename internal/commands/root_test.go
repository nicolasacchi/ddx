package commands

import (
	"bytes"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"
)

// captureTransport answers every request with a canned JSON body and records
// method, host, path, raw query and request body.
type captureTransport struct {
	mu     sync.Mutex
	reqs   []capturedRequest
	status int
	body   string
	// respond, when set, overrides status/body per request.
	respond func(r *http.Request) (status int, body string)
}

// capturedRequest is one recorded request. Path is the decoded path,
// EscapedPath the path as sent on the wire.
type capturedRequest struct {
	Method, Host, Path, Query, Body string
	EscapedPath                     string
}

func (ct *captureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body)
	}
	ct.mu.Lock()
	ct.reqs = append(ct.reqs, capturedRequest{r.Method, r.URL.Host, r.URL.Path, r.URL.RawQuery, string(body), r.URL.EscapedPath()})
	ct.mu.Unlock()
	status, respBody := ct.status, ct.body
	if ct.respond != nil {
		status, respBody = ct.respond(r)
	}
	if status == 0 {
		status = 200
	}
	if respBody == "" {
		respBody = `{"data":[]}`
		if r.URL.Path == "/api/v1/monitor" {
			respBody = `[]`
		}
	}
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(respBody)),
		Request:    r,
	}, nil
}

// runCLI executes ddx in-process against a captureTransport with env
// credentials and an isolated, empty HOME. See runCLIWithEnv.
func runCLI(t *testing.T, ct *captureTransport, args ...string) (string, error) {
	t.Helper()
	t.Setenv("DD_API_KEY", "test-api")
	t.Setenv("DD_APP_KEY", "test-app")
	t.Setenv("DD_SITE", "")
	t.Setenv("HOME", t.TempDir())
	return runCLIWithEnv(t, ct, args...)
}

// runCLIWithEnv executes ddx in-process against a captureTransport, leaving
// HOME and the DD_* env to the caller (tests of credential resolution). It
// returns what the command wrote to cobra's out/err writers and the Execute
// error. os.Stdout is sent to /dev/null so printData output does not pollute
// the test log.
func runCLIWithEnv(t *testing.T, ct *captureTransport, args ...string) (string, error) {
	t.Helper()
	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { devnull.Close() })
	return runCLIInto(t, ct, devnull, args...)
}

// runCLIStdout is runCLI for tests about what a command prints: it returns the
// data written to os.Stdout (printData output) instead of discarding it.
func runCLIStdout(t *testing.T, ct *captureTransport, args ...string) (stdout string, err error) {
	t.Helper()
	t.Setenv("DD_API_KEY", "test-api")
	t.Setenv("DD_APP_KEY", "test-app")
	t.Setenv("DD_SITE", "")
	t.Setenv("HOME", t.TempDir())
	f, ferr := os.CreateTemp(t.TempDir(), "stdout")
	if ferr != nil {
		t.Fatal(ferr)
	}
	defer f.Close()
	_, err = runCLIInto(t, ct, f, args...)
	b, rerr := os.ReadFile(f.Name())
	if rerr != nil {
		t.Fatal(rerr)
	}
	return string(b), err
}

// runCLIInto runs the command with os.Stdout replaced by stdout for the
// duration of the call.
func runCLIInto(t *testing.T, ct *captureTransport, stdout *os.File, args ...string) (string, error) {
	t.Helper()
	origTransport := http.DefaultTransport
	http.DefaultTransport = ct
	t.Cleanup(func() { http.DefaultTransport = origTransport })
	t.Setenv("XDG_STATE_HOME", t.TempDir())

	origStdout := os.Stdout
	os.Stdout = stdout
	defer func() { os.Stdout = origStdout }()

	resetFlags(rootCmd)
	yesFlag, dryRunFlag = false, false
	var out bytes.Buffer
	rootCmd.SetOut(&out)
	rootCmd.SetErr(&out)
	rootCmd.SetArgs(args)
	t.Cleanup(func() {
		resetFlags(rootCmd)
		yesFlag, dryRunFlag = false, false
		rootCmd.SetArgs(nil)
		rootCmd.SetOut(nil)
		rootCmd.SetErr(nil)
	})
	execErr := Execute()
	return out.String(), execErr
}

func TestGlobalFlagValidationRejectsBeforeAnyRequest(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"inverted window", []string{"logs", "search", "--from", "1h", "--to", "2h"}, "--from is after --to"},
		{"inverted absolute window", []string{"logs", "search", "--from", "2026-12-02", "--to", "2026-12-01"}, "--from is after --to (2026-12-02T00:00:00Z > 2026-12-01T00:00:00Z)"},
		{"empty window", []string{"logs", "search", "--from", "now"}, "the time window is empty"},
		{"empty absolute window", []string{"rum", "events", "--from", "1700000000", "--to", "1700000000"}, "same instant (2023-11-14T22:13:20Z)"},
		{"future from with default to", []string{"events", "list", "--from", "now+1h"}, "--from is after --to"},
		{"unparseable from", []string{"logs", "search", "--from", "yesterday"}, `--from: cannot parse time "yesterday"`},
		{"unparseable to", []string{"logs", "search", "--to", "soon"}, `--to: cannot parse time "soon"`},
		{"unparseable from on a command that ignores time", []string{"monitors", "list", "--from", "garbage"}, "--from: cannot parse time"},
		{"negative limit", []string{"logs", "search", "--limit", "-1"}, "--limit must be 0 or greater, got -1"},
		{"negative limit on a nested command", []string{"error-tracking", "issues", "search", "--limit", "-5"}, "--limit must be 0 or greater"},
		{"inverted window on a write", []string{"metrics", "submit", "--metric", "m", "--value", "1", "--yes", "--from", "1h", "--to", "2h"}, "--from is after --to"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ct := &captureTransport{}
			_, err := runCLI(t, ct, tc.args...)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("want error containing %q, got %v", tc.wantErr, err)
			}
			if len(ct.reqs) != 0 {
				t.Fatalf("a request was sent despite invalid global flags: %+v", ct.reqs)
			}
		})
	}
}

func TestGlobalFlagValidationAcceptsValidRanges(t *testing.T) {
	cases := [][]string{
		{"logs", "search"},
		{"logs", "search", "--from", "2h", "--to", "1h"},
		{"logs", "search", "--from", "0"},
		{"logs", "search", "--from", "2026-12-01", "--to", "2026-12-02"},
		{"logs", "search", "--from", "now-1h30m", "--to", "now"},
		{"logs", "search", "--from", "1h", "--to", "now+1h"},
		{"logs", "search", "--limit", "0"},
		{"logs", "search", "--limit", "1000"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			ct := &captureTransport{}
			if _, err := runCLI(t, ct, args...); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(ct.reqs) != 1 || ct.reqs[0].Path != "/api/v2/logs/events/search" {
				t.Fatalf("want exactly one logs search request, got %+v", ct.reqs)
			}
		})
	}
}

// --from 0 is the epoch, not "now" (which made the window empty).
func TestFromZeroIsEpoch(t *testing.T) {
	ct := &captureTransport{}
	if _, err := runCLI(t, ct, "logs", "search", "--from", "0", "--to", "1700000000"); err != nil {
		t.Fatal(err)
	}
	if len(ct.reqs) != 1 {
		t.Fatalf("want one request, got %d", len(ct.reqs))
	}
	body := ct.reqs[0].Body
	if !strings.Contains(body, `"from":"0"`) || !strings.Contains(body, `"to":"1700000000000"`) {
		t.Fatalf("unexpected window in body: %s", body)
	}
}

// cobra runs only the nearest PersistentPreRun(E): a subcommand defining its
// own would silently skip validateGlobalFlags for its whole subtree.
func TestNoSubcommandOverridesGlobalValidation(t *testing.T) {
	if rootCmd.PersistentPreRunE == nil {
		t.Fatal("rootCmd.PersistentPreRunE must be set (global flag validation)")
	}
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if c != rootCmd && (c.PersistentPreRun != nil || c.PersistentPreRunE != nil) {
			t.Errorf("%q defines PersistentPreRun(E); cobra will skip the root's global flag validation — call validateGlobalFlags() from it or move the logic to PreRunE", c.CommandPath())
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(rootCmd)
}

func TestBuildExplorerURL(t *testing.T) {
	cases := []struct {
		base, explorer, query string
		want                  string
	}{
		{"https://app.datadoghq.eu", "logs", "status:error service:web", "https://app.datadoghq.eu/logs?query=status%3Aerror+service%3Aweb&from_ts=1000000&to_ts=2000000"},
		{"https://app.datadoghq.com", "rum", "@type:error", "https://app.datadoghq.com/rum/explorer?query=%40type%3Aerror&from_ts=1000000&to_ts=2000000"},
		{"https://app.us5.datadoghq.com", "traces", "trace_id:1", "https://app.us5.datadoghq.com/apm/traces?query=trace_id%3A1&start=1000000&end=2000000"},
		{"https://app.datadoghq.eu", "unknown", "x", "https://app.datadoghq.eu"},
	}
	for _, tc := range cases {
		if got := buildExplorerURL(tc.base, tc.explorer, tc.query, 1000, 2000); got != tc.want {
			t.Errorf("buildExplorerURL(%q, %q) =\n  %s\nwant\n  %s", tc.base, tc.explorer, got, tc.want)
		}
	}
}

// The --verbose explorer link must follow the resolved site (flag, project or
// env), not only the DD_SITE env var.
func TestExplorerLinkFollowsResolvedSite(t *testing.T) {
	writeConfig := func(t *testing.T) {
		t.Helper()
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("DD_API_KEY", "")
		t.Setenv("DD_APP_KEY", "")
		t.Setenv("DD_SITE", "")
		dir := filepath.Join(home, ".config", "ddx")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		cfg := "default_project = \"eu\"\n" +
			"[projects.eu]\napi_key = \"a\"\napp_key = \"b\"\nsite = \"datadoghq.eu\"\n" +
			"[projects.us]\napi_key = \"c\"\napp_key = \"d\"\nsite = \"datadoghq.com\"\n"
		if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// --verbose makes the client log requests to the real stderr; silence it.
	quietStderr := func(t *testing.T) {
		t.Helper()
		devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		orig := os.Stderr
		os.Stderr = devnull
		t.Cleanup(func() { os.Stderr = orig; devnull.Close() })
	}

	cases := []struct {
		name     string
		args     []string
		wantHost string
		wantLink string
	}{
		{"default project", []string{"logs", "search", "--query", "x", "-v"}, "api.datadoghq.eu", "Explorer: https://app.datadoghq.eu/logs?query=x"},
		{"explicit project", []string{"logs", "search", "--query", "x", "-v", "--project", "us"}, "api.datadoghq.com", "Explorer: https://app.datadoghq.com/logs?query=x"},
		{"site flag", []string{"logs", "search", "--query", "x", "-v", "--site", "us3.datadoghq.com"}, "api.us3.datadoghq.com", "Explorer: https://app.us3.datadoghq.com/logs?query=x"},
		{"rum events", []string{"rum", "events", "--query", "x", "-v", "--project", "us"}, "api.datadoghq.com", "Explorer: https://app.datadoghq.com/rum/explorer?query=x"},
		{"traces search", []string{"traces", "search", "--query", "x", "-v", "--project", "us"}, "api.datadoghq.com", "Explorer: https://app.datadoghq.com/apm/traces?query=x"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			writeConfig(t)
			quietStderr(t)
			ct := &captureTransport{}
			out, err := runCLIWithEnv(t, ct, tc.args...)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(ct.reqs) == 0 || ct.reqs[0].Host != tc.wantHost {
				t.Fatalf("want request to %s, got %+v", tc.wantHost, ct.reqs)
			}
			if !strings.Contains(out, tc.wantLink) {
				t.Fatalf("want explorer link %q in output, got:\n%s", tc.wantLink, out)
			}
		})
	}
}

// End-to-end: an explicit --project must win over ambient DD_* env keys, and a
// bad --project must fail before any request.
func TestProjectFlagEndToEnd(t *testing.T) {
	setup := func(t *testing.T) {
		t.Helper()
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("DD_API_KEY", "env-api")
		t.Setenv("DD_APP_KEY", "env-app")
		t.Setenv("DD_SITE", "datadoghq.eu")
		dir := filepath.Join(home, ".config", "ddx")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		cfg := "[projects.us]\napi_key = \"c\"\napp_key = \"d\"\nsite = \"datadoghq.com\"\n"
		if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("explicit project beats env", func(t *testing.T) {
		setup(t)
		ct := &captureTransport{}
		if _, err := runCLIWithEnv(t, ct, "monitors", "list", "--project", "us"); err != nil {
			t.Fatal(err)
		}
		if len(ct.reqs) != 1 || ct.reqs[0].Host != "api.datadoghq.com" {
			t.Fatalf("want one request to api.datadoghq.com, got %+v", ct.reqs)
		}
	})
	t.Run("no project uses env", func(t *testing.T) {
		setup(t)
		ct := &captureTransport{}
		if _, err := runCLIWithEnv(t, ct, "monitors", "list"); err != nil {
			t.Fatal(err)
		}
		if len(ct.reqs) != 1 || ct.reqs[0].Host != "api.datadoghq.eu" {
			t.Fatalf("want one request to api.datadoghq.eu, got %+v", ct.reqs)
		}
	})
	t.Run("unknown project fails before any request", func(t *testing.T) {
		setup(t)
		ct := &captureTransport{}
		_, err := runCLIWithEnv(t, ct, "monitors", "mute", "1", "--yes", "--project", "nope")
		if err == nil || !strings.Contains(err.Error(), `project "nope" not found in config (available: us)`) {
			t.Fatalf("want project-not-found error, got %v", err)
		}
		if len(ct.reqs) != 0 {
			t.Fatalf("request sent with an unknown project: %+v", ct.reqs)
		}
	})
}

// Millisecond timestamps are computed, not built by appending "000" to the
// seconds (which turned epoch 0 into "0000").
func TestMillisecondTimestampsInSearchRequests(t *testing.T) {
	cases := []struct {
		name string
		args []string
		// want is matched against the request body, or the decoded query
		// string for GET requests.
		want []string
	}{
		{"logs search", []string{"logs", "search"}, []string{`"from":"0"`, `"to":"1700000000000"`}},
		{"rum events", []string{"rum", "events"}, []string{`"from":"0"`, `"to":"1700000000000"`}},
		{"rum aggregate", []string{"rum", "aggregate"}, []string{`"from":"0"`, `"to":"1700000000000"`}},
		{"rum sessions", []string{"rum", "sessions"}, []string{"filter[from]=0&", "filter[to]=1700000000000"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ct := &captureTransport{}
			if _, err := runCLI(t, ct, append(tc.args, "--from", "0", "--to", "1700000000")...); err != nil {
				t.Fatal(err)
			}
			if len(ct.reqs) != 1 {
				t.Fatalf("want one request, got %+v", ct.reqs)
			}
			query, _ := url.QueryUnescape(ct.reqs[0].Query)
			haystack := ct.reqs[0].Body + " " + query + "&"
			for _, w := range tc.want {
				if !strings.Contains(haystack, w) {
					t.Errorf("want %q in request, got body=%s query=%s", w, ct.reqs[0].Body, query)
				}
			}
		})
	}
}
