package commands

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
)

// runCLIStreams is runCLIStdout that also returns what was written to
// os.Stderr, where the notes about a result go.
func runCLIStreams(t *testing.T, ct *captureTransport, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	f, ferr := os.CreateTemp(t.TempDir(), "stderr")
	if ferr != nil {
		t.Fatal(ferr)
	}
	defer f.Close()
	orig := os.Stderr
	os.Stderr = f
	defer func() { os.Stderr = orig }()
	stdout, err = runCLIStdout(t, ct, args...)
	b, rerr := os.ReadFile(f.Name())
	if rerr != nil {
		t.Fatal(rerr)
	}
	return stdout, string(b), err
}

func jsonRows(t *testing.T, stdout string) []map[string]any {
	t.Helper()
	var rows []map[string]any
	if err := json.Unmarshal([]byte(stdout), &rows); err != nil {
		t.Fatalf("stdout is not a JSON array: %v\n%s", err, stdout)
	}
	return rows
}

// numbered builds n JSON objects from a format with one %d.
func numbered(n int, format string) string {
	rows := make([]string, n)
	for i := range rows {
		rows[i] = fmt.Sprintf(format, i)
	}
	return "[" + strings.Join(rows, ",") + "]"
}

// Verbs whose rows get added up. The default --limit must not cut them.
var summedVerbs = []struct {
	name string
	args []string
	body func(n int) string
}{
	{"usage hourly", []string{"usage", "hourly", "--families", "logs"}, v2Rows},
	{"usage estimated", []string{"usage", "estimated"}, v2Rows},
	{"usage historical", []string{"usage", "historical", "--month", "2026-01"}, v2Rows},
	{"usage projected", []string{"usage", "projected"}, v2Rows},
	{"usage billing-dimensions", []string{"usage", "billing-dimensions"}, v2Rows},
	{"usage billable", []string{"usage", "billable"}, v1Rows},
	{"usage top-metrics", []string{"usage", "top-metrics"}, v1Rows},
	{"usage logs-by-index", []string{"usage", "logs-by-index"}, v1Rows},
	{"cost attribution", []string{"cost", "attribution", "--month", "2026-01"}, v2Rows},
}

func v2Rows(n int) string {
	return `{"data":` + numbered(n, `{"id":"row-%d","type":"t","attributes":{"value":1}}`) + `}`
}

func v1Rows(n int) string { return `{"usage":` + numbered(n, `{"row":%d,"value":1}`) + `}` }

func TestSummedVerbsPrintEveryRow(t *testing.T) {
	const total = 130
	for _, v := range summedVerbs {
		// An agent caller has a row cap of its own; it must not apply either.
		for _, agent := range []string{"", "1"} {
			t.Run(v.name+" agent="+agent, func(t *testing.T) {
				t.Setenv("CLAUDECODE", agent)
				stdout, stderr, err := runCLIStreams(t, &captureTransport{body: v.body(total)}, append(v.args, "-q")...)
				if err != nil {
					t.Fatal(err)
				}
				if got := len(jsonRows(t, stdout)); got != total {
					t.Errorf("printed %d rows of %d (stderr: %q)", got, total, stderr)
				}
				if stderr != "" {
					t.Errorf("a complete result needs no note with -q, got %q", stderr)
				}
			})
		}
		t.Run(v.name+" --limit 0", func(t *testing.T) {
			stdout, _, err := runCLIStreams(t, &captureTransport{body: v.body(total)}, append(v.args, "--limit", "0")...)
			if err != nil {
				t.Fatal(err)
			}
			if got := len(jsonRows(t, stdout)); got != total {
				t.Errorf("printed %d rows of %d", got, total)
			}
		})
		// The note must survive -q: without it a partial sum looks like a total.
		t.Run(v.name+" --limit 5", func(t *testing.T) {
			stdout, stderr, err := runCLIStreams(t, &captureTransport{body: v.body(total)}, append(v.args, "--limit", "5", "-q")...)
			if err != nil {
				t.Fatal(err)
			}
			if got := len(jsonRows(t, stdout)); got != 5 {
				t.Errorf("printed %d rows, want 5", got)
			}
			if !strings.Contains(stderr, v.name+": --limit 5 cut the result to 5 of 130 rows") {
				t.Errorf("the cut is not stated: %q", stderr)
			}
		})
		for name, body := range map[string]string{
			"empty": v.body(0),
			"null":  `{"data":null,"usage":null}`,
		} {
			t.Run(v.name+" "+name, func(t *testing.T) {
				stdout, _, err := runCLIStreams(t, &captureTransport{body: body}, v.args...)
				if err != nil {
					t.Fatal(err)
				}
				if strings.TrimSpace(stdout) != "[]" {
					t.Errorf("want [], got %q", stdout)
				}
			})
		}
	}
}

// cursorPages answers like a next_record_id endpoint: `pages` pages of `size`
// rows, the last without a cursor.
func cursorPages(pages, size int, v1 bool) func(r *http.Request) (int, string) {
	return func(r *http.Request) (int, string) {
		q := r.URL.Query()
		cursor := q.Get("page[next_record_id]") + q.Get("next_record_id")
		page := 1
		if cursor != "" {
			_, _ = fmt.Sscanf(cursor, "p%d", &page)
		}
		next := "null"
		if page < pages {
			next = fmt.Sprintf(`"p%d"`, page+1)
		}
		if v1 {
			return 200, fmt.Sprintf(`{"usage":%s,"metadata":{"pagination":{"next_record_id":%s}}}`,
				numbered(size, fmt.Sprintf(`{"row":"%d-%%d"}`, page)), next)
		}
		return 200, fmt.Sprintf(`{"data":%s,"meta":{"pagination":{"next_record_id":%s}}}`,
			numbered(size, fmt.Sprintf(`{"id":"%d-%%d","attributes":{}}`, page)), next)
	}
}

func TestCursorVerbsReadEveryPage(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		v1   bool
	}{
		{"usage hourly", []string{"usage", "hourly", "--families", "all"}, false},
		{"usage top-metrics", []string{"usage", "top-metrics"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ct := &captureTransport{respond: cursorPages(14, 20, tc.v1)}
			stdout, _, err := runCLIStreams(t, ct, tc.args...)
			if err != nil {
				t.Fatal(err)
			}
			if got := len(jsonRows(t, stdout)); got != 280 || len(ct.reqs) != 14 {
				t.Errorf("got %d rows in %d requests, want 280 in 14", got, len(ct.reqs))
			}
		})
		t.Run(tc.name+" stops at --limit", func(t *testing.T) {
			ct := &captureTransport{respond: cursorPages(14, 20, tc.v1)}
			stdout, stderr, err := runCLIStreams(t, ct, append(tc.args, "--limit", "30")...)
			if err != nil {
				t.Fatal(err)
			}
			if got := len(jsonRows(t, stdout)); got != 30 || len(ct.reqs) != 2 {
				t.Errorf("got %d rows in %d requests, want 30 in 2", got, len(ct.reqs))
			}
			if !strings.Contains(stderr, "--limit 30 cut the result to 30 rows, more exist") {
				t.Errorf("the cut is not stated: %q", stderr)
			}
		})
	}
}

// A page budget that runs out leaves a partial result, which has to be said
// whatever --quiet says.
func TestCursorPageBudgetIsStated(t *testing.T) {
	orig := usagecostHourlyMaxPages
	usagecostHourlyMaxPages = 3
	t.Cleanup(func() { usagecostHourlyMaxPages = orig })
	ct := &captureTransport{respond: cursorPages(5, 2, false)}
	stdout, stderr, err := runCLIStreams(t, ct, "usage", "hourly", "--families", "all", "-q")
	if err != nil {
		t.Fatal(err)
	}
	if got := len(jsonRows(t, stdout)); got != 6 {
		t.Errorf("printed %d rows, want 6", got)
	}
	if !strings.Contains(stderr, "INCOMPLETE") || !strings.Contains(stderr, "--next p4") {
		t.Errorf("the missing pages are not stated: %q", stderr)
	}
}

func TestTopMetricsPageSize(t *testing.T) {
	for want, args := range map[string][]string{
		"limit=5000": {"usage", "top-metrics"},
		"limit=7&":   {"usage", "top-metrics", "--limit", "7"},
	} {
		ct := &captureTransport{body: v1Rows(1)}
		if _, err := runCLI(t, ct, args...); err != nil {
			t.Fatal(err)
		}
		if len(ct.reqs) != 1 || !strings.Contains(ct.reqs[0].Query+"&", want) {
			t.Errorf("%v: want %s in %+v", args, want, ct.reqs)
		}
	}
}

// The hour format the usage help shows, given on the command line.
func TestUsageHourPrecisionWindow(t *testing.T) {
	ct := &captureTransport{}
	if _, err := runCLI(t, ct, "usage", "hourly", "--families", "logs", "--from", "2026-01-05T07", "--to", "2026-01-05T19"); err != nil {
		t.Fatal(err)
	}
	q := ct.reqs[0].Query
	if !strings.Contains(q, "start%5D=2026-01-05T07") || !strings.Contains(q, "end%5D=2026-01-05T19") {
		t.Errorf("window not sent as given: %s", q)
	}
}
