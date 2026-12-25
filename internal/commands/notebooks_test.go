package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nicolasacchi/ddx/internal/client"
)

func TestMergeNotebookCells(t *testing.T) {
	existing := json.RawMessage(`[{"id":"a"},{"id":"b"}]`)
	added := json.RawMessage(`[{"id":"c"}]`)
	got, err := mergeNotebookCells(existing, added)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `[{"id":"a"},{"id":"b"},{"id":"c"}]` {
		t.Fatalf("merged = %s", got)
	}

	// A notebook with no cells yet is fine.
	for _, empty := range []json.RawMessage{nil, json.RawMessage(`null`)} {
		got, err := mergeNotebookCells(empty, added)
		if err != nil || string(got) != `[{"id":"c"}]` {
			t.Fatalf("empty existing: %s, %v", got, err)
		}
	}
}

func TestMergeNotebookCellsErrorsInsteadOfWipingCells(t *testing.T) {
	// Malformed existing cells must not be treated as empty (the PUT would wipe them).
	if _, err := mergeNotebookCells(json.RawMessage(`{"not":"an array"}`), json.RawMessage(`[{"id":"c"}]`)); err == nil {
		t.Fatal("expected error for malformed existing cells")
	}
	// A non-array --cells with --append is an error, not a silent no-op.
	if _, err := mergeNotebookCells(json.RawMessage(`[{"id":"a"}]`), json.RawMessage(`{"id":"c"}`)); err == nil {
		t.Fatal("expected error for non-array --cells")
	}
}

func TestExtractWithMetaTruncationHint(t *testing.T) {
	full := json.RawMessage(`{"data":[{"a":1},{"a":2}],"meta":{"page":{"after":"cursor"}}}`)
	cases := []struct {
		name, cmd string
		raw       json.RawMessage
		limit     int
		want      string // substring; "" means no output at all
	}{
		{"full page with cursor (logs)", "logs", full, 2, `logs: showing 2, more results exist; raise --limit or use "logs aggregate" for counts`},
		{"full page with cursor (rum)", "rum", full, 2, `"rum aggregate"`},
		{"no aggregate sibling", "spans", full, 2, "spans: showing 2, more results exist; raise --limit\n"},
		{"fewer rows than limit", "logs", full, 5, ""},
		{"no cursor", "logs", json.RawMessage(`{"data":[{"a":1},{"a":2}]}`), 2, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			out := extractWithMetaTo(&buf, tc.raw, tc.cmd, tc.limit, false)
			if !strings.HasPrefix(string(out), "[") {
				t.Fatalf("data not unwrapped: %s", out)
			}
			if tc.want == "" {
				if buf.Len() != 0 {
					t.Fatalf("unexpected stderr: %q", buf.String())
				}
				return
			}
			if !strings.Contains(buf.String(), tc.want) {
				t.Fatalf("stderr = %q, want substring %q", buf.String(), tc.want)
			}
		})
	}
}

// --quiet hides both the total line and the "more results exist" note.
func TestExtractWithMetaQuiet(t *testing.T) {
	raw := json.RawMessage(`{"data":[{"a":1},{"a":2}],"meta":{"page":{"total_count":40,"after":"cursor"}}}`)

	var loud bytes.Buffer
	extractWithMetaTo(&loud, raw, "logs", 2, false)
	if !strings.Contains(loud.String(), "logs: 40 total results") || !strings.Contains(loud.String(), "more results exist") {
		t.Fatalf("without --quiet want total and truncation lines, got %q", loud.String())
	}

	var quiet bytes.Buffer
	out := extractWithMetaTo(&quiet, raw, "logs", 2, true)
	if quiet.Len() != 0 {
		t.Fatalf("--quiet must print no note, got %q", quiet.String())
	}
	if string(out) != `[{"a":1},{"a":2}]` {
		t.Fatalf("data not unwrapped: %s", out)
	}

	// total_filtered_count is the fallback total.
	var filtered bytes.Buffer
	extractWithMetaTo(&filtered, json.RawMessage(`{"data":[],"meta":{"page":{"total_filtered_count":7}}}`), "monitors", 50, false)
	if !strings.Contains(filtered.String(), "monitors: 7 total results") {
		t.Fatalf("want the filtered total, got %q", filtered.String())
	}

	// Input that is not a {"data": ...} envelope is passed through untouched.
	var none bytes.Buffer
	if got := extractWithMetaTo(&none, json.RawMessage(`[1,2]`), "x", 2, false); string(got) != `[1,2]` || none.Len() != 0 {
		t.Fatalf("pass-through failed: %s / %q", got, none.String())
	}
}

func TestUsagecostReportCountQuiet(t *testing.T) {
	var buf bytes.Buffer
	usagecostReportCountTo(&buf, "usage hourly", 3, false)
	if buf.String() != "usage hourly: 3 records\n" {
		t.Fatalf("got %q", buf.String())
	}
	buf.Reset()
	usagecostReportCountTo(&buf, "usage hourly", 3, true)
	if buf.Len() != 0 {
		t.Fatalf("--quiet must hide the count line, got %q", buf.String())
	}
}

func TestNbReadCells(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "cells.json")
	if err := os.WriteFile(file, []byte(`[{"type":"markdown","data":"# from file"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(dir, "empty.json")
	if err := os.WriteFile(empty, []byte("  \n"), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := nbReadCells(`[{"type":"markdown","data":"inline"}]`, strings.NewReader("ignored"))
	if err != nil || got != `[{"type":"markdown","data":"inline"}]` {
		t.Fatalf("inline: %q, %v", got, err)
	}
	got, err = nbReadCells("@"+file, strings.NewReader("ignored"))
	if err != nil || got != `[{"type":"markdown","data":"# from file"}]` {
		t.Fatalf("@file: %q, %v", got, err)
	}
	got, err = nbReadCells("@-", strings.NewReader(`[{"type":"markdown","data":"# stdin"}]`))
	if err != nil || got != `[{"type":"markdown","data":"# stdin"}]` {
		t.Fatalf("@-: %q, %v", got, err)
	}

	for value, wantErr := range map[string]string{
		"@":                              "missing file name",
		"@" + filepath.Join(dir, "nope"): "read --cells",
		"@" + empty:                      "is empty",
	} {
		if _, err := nbReadCells(value, strings.NewReader("")); err == nil || !strings.Contains(err.Error(), wantErr) {
			t.Errorf("nbReadCells(%q): want error containing %q, got %v", value, wantErr, err)
		}
	}
	if _, err := nbReadCells("@-", strings.NewReader("")); err == nil || !strings.Contains(err.Error(), "is empty") {
		t.Errorf("empty stdin: want 'is empty', got %v", err)
	}
}

// End to end: create and edit read --cells from a file, and the request body
// carries the cells from that file.
func TestNotebooksCellsFromFileEndToEnd(t *testing.T) {
	dir := t.TempDir()
	simple := filepath.Join(dir, "simple.json")
	if err := os.WriteFile(simple, []byte(`[{"type":"markdown","data":"# from file"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	raw := filepath.Join(dir, "raw.json")
	if err := os.WriteFile(raw, []byte(`[{"type":"notebook_cells","attributes":{"definition":{"type":"markdown","text":"raw cell"}}}]`), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("create", func(t *testing.T) {
		ct := &captureTransport{}
		if _, err := runCLI(t, ct, "notebooks", "create", "--name", "n", "--cells", "@"+simple); err != nil {
			t.Fatal(err)
		}
		if len(ct.reqs) != 1 || ct.reqs[0].Method != "POST" || ct.reqs[0].Path != "/api/v1/notebooks" {
			t.Fatalf("want one POST /api/v1/notebooks, got %+v", ct.reqs)
		}
		if !strings.Contains(ct.reqs[0].Body, `"text":"# from file"`) {
			t.Fatalf("cells from the file are missing from the body: %s", ct.reqs[0].Body)
		}
	})
	t.Run("edit replace", func(t *testing.T) {
		ct := &captureTransport{body: storedNotebook}
		if _, err := runCLI(t, ct, "notebooks", "edit", "7", "--cells", "@"+raw, "--yes"); err != nil {
			t.Fatal(err)
		}
		if len(ct.reqs) != 2 || ct.reqs[0].Method != "GET" || ct.reqs[1].Method != "PUT" || ct.reqs[1].Path != "/api/v1/notebooks/7" {
			t.Fatalf("want GET then PUT /api/v1/notebooks/7, got %+v", ct.reqs)
		}
		want := `{"data":{"attributes":{` +
			`"cells":[{"type":"notebook_cells","attributes":{"definition":{"type":"markdown","text":"raw cell"}}}],` +
			storedKept + `},"type":"notebooks"}}`
		if got := strings.TrimSpace(ct.reqs[1].Body); got != want {
			t.Fatalf("body = %s\nwant   %s", got, want)
		}
	})
	t.Run("edit append merges with existing cells", func(t *testing.T) {
		ct := &captureTransport{body: storedNotebook}
		if _, err := runCLI(t, ct, "notebooks", "edit", "7", "--cells", "@"+raw, "--append"); err != nil {
			t.Fatal(err)
		}
		if len(ct.reqs) != 2 || ct.reqs[0].Method != "GET" || ct.reqs[1].Method != "PUT" {
			t.Fatalf("want GET then PUT, got %+v", ct.reqs)
		}
		if !strings.Contains(ct.reqs[1].Body, `"id":"old"`) || !strings.Contains(ct.reqs[1].Body, `"text":"raw cell"`) {
			t.Fatalf("append must keep the old cell and add the new one: %s", ct.reqs[1].Body)
		}
		if !strings.Contains(ct.reqs[1].Body, storedKept) {
			t.Fatalf("append must send the other attributes back: %s", ct.reqs[1].Body)
		}
	})
	t.Run("missing file sends nothing", func(t *testing.T) {
		ct := &captureTransport{}
		_, err := runCLI(t, ct, "notebooks", "create", "--name", "n", "--cells", "@"+filepath.Join(dir, "nope.json"))
		if err == nil || !strings.Contains(err.Error(), "read --cells") {
			t.Fatalf("want a read error, got %v", err)
		}
		if len(ct.reqs) != 0 {
			t.Fatalf("request sent despite unreadable --cells file: %+v", ct.reqs)
		}
	})
}

// storedKept are the attributes of storedNotebook that an edit must send back,
// in the order of a JSON-encoded map after "cells".
const (
	storedKept     = `"metadata":{"type":"report","take_snapshots":false},"name":"Old name","status":"published","template_variables":[{"name":"env"}],"time":{"start":"2026-01-01T00:00:00+00:00","end":"2026-01-02T00:00:00+00:00","live":false}`
	storedNotebook = `{"data":{"id":7,"type":"notebooks","attributes":{"cells":[{"id":"old","type":"notebook_cells"}],"tags":["team:a"],"author":{"name":"x"},"modified":"2026-01-01",` + storedKept + `}}}`
)

func TestNotebooksEditStopsWhenTheNotebookCannotBeRead(t *testing.T) {
	for name, ct := range map[string]*captureTransport{
		"error":         {status: 403, body: `{"errors":["no"]}`},
		"not JSON":      {body: `<html>`},
		"no attributes": {body: `{"data":{}}`},
		"no name":       {body: `{"data":{"attributes":{"cells":[],"time":{"live_span":"1h"}}}}`},
		"no time":       {body: `{"data":{"attributes":{"cells":[],"name":"n"}}}`},
	} {
		for _, mode := range []string{"--yes", "--append"} {
			ct.reqs = nil
			_, err := runCLI(t, ct, "notebooks", "edit", "7", "--cells", "[]", mode)
			if err == nil || len(ct.reqs) != 1 || ct.reqs[0].Method != "GET" {
				t.Errorf("%s %s: want an error after the GET only, got %v, %+v", name, mode, err, ct.reqs)
			}
		}
	}
	for _, cells := range []string{"null", `{"a":1}`, `"x"`} {
		ct := &captureTransport{body: storedNotebook}
		if _, err := runCLI(t, ct, "notebooks", "edit", "7", "--cells", cells, "--yes"); err == nil || len(ct.reqs) != 0 {
			t.Errorf("--cells %s: want an error and no request, got %v, %+v", cells, err, ct.reqs)
		}
	}
}

func TestNotebooksEditWarnsAboutLostTags(t *testing.T) {
	for after, warned := range map[string]bool{`["team:a"]`: false, `[]`: true} {
		ct := &captureTransport{respond: func(r *http.Request) (int, string) {
			if r.Method == "GET" {
				return 200, storedNotebook
			}
			return 200, `{"data":{"attributes":{"tags":` + after + `}}}`
		}}
		out, err := runCLI(t, ct, "notebooks", "edit", "7", "--cells", "[]", "--append")
		if err != nil || strings.Contains(out, `had tags ["team:a"] before`) != warned {
			t.Errorf("tags %s: %v, %q, want warning: %v", after, err, out, warned)
		}
	}
}

func TestNotebooksCreateCells(t *testing.T) {
	cells := `[{"type":"markdown","data":"# T"},{"type":"metric","data":"avg:a{*}","title":"CPU"},{"type":"logs","data":"service:web","title":"Errors"}]`
	ct := &captureTransport{}
	if _, err := runCLI(t, ct, "notebooks", "create", "--name", "n", "--cells", cells, "--time-span", "4h"); err != nil {
		t.Fatal(err)
	}
	want := `{"data":{"attributes":{"cells":[` +
		`{"attributes":{"definition":{"text":"# T","type":"markdown"}},"type":"notebook_cells"},` +
		`{"attributes":{"definition":{"requests":[{"display_type":"line","q":"avg:a{*}"}],"title":"CPU","type":"timeseries"},"graph_size":"m"},"type":"notebook_cells"},` +
		`{"attributes":{"definition":{"requests":[{"formulas":[{"formula":"query0"}],"queries":[{"compute":{"aggregation":"count"},"data_source":"logs","name":"query0","search":{"query":"service:web"}}],"response_format":"timeseries"}],"title":"Errors","type":"timeseries"}},"type":"notebook_cells"}` +
		`],"metadata":{"type":"investigation"},"name":"n","status":"published","time":{"live_span":"4h"}},"type":"notebooks"}}`
	if len(ct.reqs) != 1 || strings.TrimSpace(ct.reqs[0].Body) != want {
		t.Fatalf("requests = %+v\nwant body %s", ct.reqs, want)
	}
	for _, args := range [][]string{
		{"--cells", `[{"type":"markdown","data":"a"},{"type":"table","data":"b"}]`},
		{"--cells", `[{"data":"b"}]`},
		{"--cells", `[{"type":"logs","query":"b"}]`},
		{"--cells", `[{"type":"logs"}]`},
		{"--cells", `[{"type":"metric","data":"b","title":3}]`},
		{"--cells", `[{"type":"markdown","data":"a","title":"b"}]`},
		{"--cells", `[]`, "--time-span", "3h"},
	} {
		ct := &captureTransport{}
		_, err := runCLI(t, ct, append([]string{"notebooks", "create", "--name", "n"}, args...)...)
		var apiErr *client.APIError
		if !errors.As(err, &apiErr) || apiErr.ExitCode() != 3 || len(ct.reqs) != 0 {
			t.Errorf("%v: want exit 3 and no request, got %v, %+v", args, err, ct.reqs)
		}
	}
}
