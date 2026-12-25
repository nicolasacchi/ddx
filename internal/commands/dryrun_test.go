package commands

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// recordingTransport answers every request with an empty JSON object and logs it.
type recordingTransport struct {
	mu   sync.Mutex
	reqs []string
}

func (rt *recordingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	rt.mu.Lock()
	rt.reqs = append(rt.reqs, r.Method+" "+r.URL.Path)
	rt.mu.Unlock()
	return &http.Response{
		StatusCode: 200,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"data":[]}`)),
		Request:    r,
	}, nil
}

// isStateChanging classifies a recorded request independently of the client's
// own notion of "write": non-GET methods are writes unless the path is a known
// read-only search/aggregate/query endpoint.
func isStateChanging(req string) bool {
	method, path, _ := strings.Cut(req, " ")
	switch method {
	case "GET", "HEAD", "OPTIONS":
		return false
	case "POST":
		for _, ro := range []string{"/search", "/aggregate", "/query/timeseries", "/query/scalar", "/product-analytics/analytics/", "/api/v1/profiler/", "/api/unstable/profiles"} {
			if strings.Contains(path, ro) {
				return false
			}
		}
	}
	return true
}

func leafCommands(c *cobra.Command, out *[]*cobra.Command) {
	if len(c.Commands()) == 0 {
		*out = append(*out, c)
		return
	}
	for _, sub := range c.Commands() {
		leafCommands(sub, out)
	}
}

// resetFlags restores every flag of c and its subcommands to its default so
// state does not leak between cobra executions in one process.
func resetFlags(c *cobra.Command) {
	c.Flags().VisitAll(func(f *pflag.Flag) {
		if r, ok := f.Value.(interface{ Replace([]string) error }); ok {
			// pflag prints a slice default as "[a,b]".
			var def []string
			if s := strings.Trim(f.DefValue, "[]"); s != "" {
				def = strings.Split(s, ",")
			}
			_ = r.Replace(def)
			// Replace leaves pflag's private "changed" set, and the next --flag would
			// then add to the default instead of replacing it.
			if changed := reflect.ValueOf(f.Value).Elem().FieldByName("changed"); changed.IsValid() {
				*(*bool)(changed.Addr().UnsafePointer()) = false
			}
		} else {
			_ = f.Value.Set(f.DefValue)
		}
		f.Changed = false
	})
	for _, sub := range c.Commands() {
		resetFlags(sub)
	}
}

// TestDryRunSendsNoStateChangingRequest walks the whole command tree with
// --dry-run against a recording transport and fails if any state-changing
// request goes out.
func TestDryRunSendsNoStateChangingRequest(t *testing.T) {
	rt := &recordingTransport{}
	origTransport := http.DefaultTransport
	http.DefaultTransport = rt
	t.Cleanup(func() { http.DefaultTransport = origTransport })
	t.Setenv("DD_API_KEY", "test-api")
	t.Setenv("DD_APP_KEY", "test-app")
	t.Setenv("DD_SITE", "datadoghq.eu")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	// Command output is irrelevant here; keep the test log readable.
	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	origStdout := os.Stdout
	os.Stdout = devnull
	t.Cleanup(func() { os.Stdout = origStdout; devnull.Close() })

	var leaves []*cobra.Command
	leafCommands(rootCmd, &leaves)
	if len(leaves) < 100 {
		t.Fatalf("command tree looks truncated: %d leaves", len(leaves))
	}

	// Plausible values for flags that commands parse (JSON, enums, ids).
	flagValues := func(c *cobra.Command) []string {
		var args []string
		c.Flags().VisitAll(func(f *pflag.Flag) {
			if _, req := f.Annotations[cobra.BashCompOneRequiredFlag]; !req {
				return
			}
			v := "1"
			switch {
			case strings.Contains(f.Name, "json") || f.Name == "cells" || f.Name == "body":
				v = `[]`
			case f.Name == "name" || f.Name == "title" || f.Name == "id":
				v = "x"
			}
			args = append(args, "--"+f.Name+"="+v)
		})
		return args
	}

	for _, leaf := range leaves {
		path := strings.Fields(leaf.CommandPath())[1:]
		if len(path) == 0 {
			continue
		}
		t.Run(strings.Join(path, " "), func(t *testing.T) {
			resetFlags(rootCmd)
			yesFlag, dryRunFlag = false, false
			before := len(rt.reqs)

			// Try 0..2 positional args until cobra's arg validation passes.
			for n := 0; n <= 2; n++ {
				args := append([]string{}, path...)
				for i := 0; i < n; i++ {
					args = append(args, "x")
				}
				args = append(args, flagValues(leaf)...)
				args = append(args, "--dry-run", "--yes", "--json")
				var out bytes.Buffer
				rootCmd.SetOut(&out)
				rootCmd.SetErr(&out)
				rootCmd.SetArgs(args)
				resetFlags(rootCmd)
				if leaf.Args != nil && leaf.Args(leaf, args[len(path):len(path)+n]) != nil {
					continue
				}
				_ = Execute() // validation failures are fine; we only police requests
				break
			}

			for _, req := range rt.reqs[before:] {
				if isStateChanging(req) {
					t.Errorf("--dry-run sent a state-changing request: %s", req)
				}
			}
		})
	}
	rootCmd.SetArgs(nil)
	resetFlags(rootCmd)
	yesFlag, dryRunFlag = false, false
}

// TestDryRunNotebooksAndUnmuteReachClient proves the formerly ungated verbs
// are intercepted by the client chokepoint (and not just failing validation).
func TestDryRunNotebooksAndUnmuteReachClient(t *testing.T) {
	rt := &recordingTransport{}
	origTransport := http.DefaultTransport
	http.DefaultTransport = rt
	t.Cleanup(func() { http.DefaultTransport = origTransport })
	t.Setenv("DD_API_KEY", "test-api")
	t.Setenv("DD_APP_KEY", "test-app")
	t.Setenv("HOME", t.TempDir())

	cases := [][]string{
		{"monitors", "unmute", "42"},
		{"notebooks", "create", "--name", "n", "--cells", `[{"type":"markdown","data":"# hi"}]`},
		{"notebooks", "edit", "7", "--cells", `[]`},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			resetFlags(rootCmd)
			var out bytes.Buffer
			rootCmd.SetOut(&out)
			rootCmd.SetArgs(append(args, "--dry-run"))
			if err := Execute(); err != nil {
				t.Fatalf("dry-run must exit 0, got %v", err)
			}
			for _, req := range rt.reqs {
				if isStateChanging(req) {
					t.Fatalf("sent %s", req)
				}
			}
		})
	}
	resetFlags(rootCmd)
	rootCmd.SetArgs(nil)
}

func TestNotebooksEditReplaceRequiresYes(t *testing.T) {
	rt := &recordingTransport{}
	origTransport := http.DefaultTransport
	http.DefaultTransport = rt
	t.Cleanup(func() { http.DefaultTransport = origTransport })
	t.Setenv("DD_API_KEY", "test-api")
	t.Setenv("DD_APP_KEY", "test-app")
	t.Setenv("HOME", t.TempDir())

	resetFlags(rootCmd)
	rootCmd.SetArgs([]string{"notebooks", "edit", "7", "--cells", `[]`})
	err := Execute()
	if err == nil || !strings.Contains(err.Error(), "requires confirmation") {
		t.Fatalf("want confirmation error, got %v", err)
	}
	if len(rt.reqs) != 0 {
		t.Fatalf("requests sent without --yes: %v", rt.reqs)
	}
	resetFlags(rootCmd)
	rootCmd.SetArgs(nil)
}

// notebookTransport answers GET with a notebook that has one cell, so
// 'notebooks edit --append' gets past the fetch and the merge and reaches the
// PUT. recordingTransport's {"data":[]} fails the parse first, so the tree walk
// never exercises the --append write.
type notebookTransport struct{ recordingTransport }

func (nt *notebookTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	nt.mu.Lock()
	nt.reqs = append(nt.reqs, r.Method+" "+r.URL.Path)
	nt.mu.Unlock()
	body := `{"data":{"id":7,"type":"notebooks","attributes":{"name":"n","time":{"live_span":"1h"},"cells":[{"type":"notebook_cells","attributes":{"definition":{"type":"markdown","text":"old"}}}]}}}`
	return &http.Response{
		StatusCode: 200,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    r,
	}, nil
}

// TestDryRunNotebooksEditAppendSendsNoPut covers the path that wrote in v0.3.1:
// 'notebooks edit --append --dry-run' fetches the notebook (a read, allowed),
// merges the cells and must stop at the client instead of sending the PUT.
func TestDryRunNotebooksEditAppendSendsNoPut(t *testing.T) {
	nt := &notebookTransport{}
	origTransport := http.DefaultTransport
	http.DefaultTransport = nt
	t.Cleanup(func() { http.DefaultTransport = origTransport })
	t.Setenv("DD_API_KEY", "test-api")
	t.Setenv("DD_APP_KEY", "test-app")
	t.Setenv("HOME", t.TempDir())

	// The client prints the dry-run notice on os.Stdout; capture it.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	origStdout := os.Stdout
	os.Stdout = w
	t.Cleanup(func() { os.Stdout = origStdout })

	resetFlags(rootCmd)
	var out bytes.Buffer
	rootCmd.SetOut(&out)
	rootCmd.SetArgs([]string{"notebooks", "edit", "7", "--append",
		"--cells", `[{"type":"notebook_cells","attributes":{"definition":{"type":"markdown","text":"new"}}}]`,
		"--dry-run"})
	execErr := Execute()
	w.Close()
	os.Stdout = origStdout
	printed, _ := io.ReadAll(r)
	resetFlags(rootCmd)
	rootCmd.SetArgs(nil)

	if execErr != nil {
		t.Fatalf("dry-run must exit 0, got %v", execErr)
	}
	if len(nt.reqs) != 1 || nt.reqs[0] != "GET /api/v1/notebooks/7" {
		t.Fatalf("want only the notebook GET, got %v", nt.reqs)
	}
	got := string(printed)
	if !strings.Contains(got, "would send PUT") || !strings.Contains(got, `"old"`) || !strings.Contains(got, `"new"`) {
		t.Fatalf("dry-run should describe the PUT with the merged cells, got %q", got)
	}
}
