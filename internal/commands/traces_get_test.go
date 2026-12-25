package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/nicolasacchi/ddx/internal/client"
)

// traceBackend serves a trace of n spans, one in ten of service "db" and the
// others of "web": the span search in pages with a cursor, the aggregation with
// aggStatus, and the first inTrace spans from the trace endpoint with traceStatus.
func traceBackend(n, inTrace, aggStatus, traceStatus int, truncated bool, aggMeta string) *captureTransport {
	service := func(i int) string {
		if i%10 == 0 {
			return "db"
		}
		return "web"
	}
	return &captureTransport{respond: func(r *http.Request) (int, string) {
		if strings.HasPrefix(r.URL.Path, "/api/v2/trace/") {
			if traceStatus != 200 {
				return traceStatus, `{"errors":["no"]}`
			}
			spans := make([]string, inTrace)
			for i := range spans {
				spans[i] = fmt.Sprintf(`{"spanID":%d,"service":%q}`, i+1, service(i))
			}
			return 200, fmt.Sprintf(`{"data":{"attributes":{"is_truncated":%v,"spans":[%s]}}}`, truncated, strings.Join(spans, ","))
		}
		if strings.HasSuffix(r.URL.Path, "/aggregate") {
			if aggStatus != 200 {
				return aggStatus, `{"errors":["no"]}`
			}
			if n == 0 {
				return 200, `{"data":[]}`
			}
			db := (n + 9) / 10
			row := `{"attributes":{"by":{"service":%q},"compute":{"c0":%d}}}`
			return 200, fmt.Sprintf(`{"data":[`+row+`,`+row+`],"meta":%s}`, "db", db, "web", n-db, aggMeta)
		}
		body, _ := r.GetBody()
		raw, _ := io.ReadAll(body)
		var req struct {
			Data struct {
				Attributes struct {
					Page struct {
						Limit  int
						Cursor string
					}
				}
			}
		}
		_ = json.Unmarshal(raw, &req)
		page := req.Data.Attributes.Page
		start := 0
		_, _ = fmt.Sscanf(page.Cursor, "at-%d", &start)
		end := min(start+page.Limit, n)
		var rows []string
		for i := start; i < end; i++ {
			rows = append(rows, fmt.Sprintf(`{"id":"s%d","attributes":{"service":%q,"start":9007199254740993}}`, i, service(i)))
		}
		after := ""
		if end < n {
			after = fmt.Sprintf("at-%d", end)
		}
		return 200, fmt.Sprintf(`{"data":[%s],"meta":{"page":{"after":%q}}}`, strings.Join(rows, ","), after)
	}}
}

func TestTracesGet(t *testing.T) {
	const partial = "newest spans of this trace were read and there may be more"
	entry := []string{"--service-entry-only"}
	path := []string{"--include-path", "service:db", "--limit", "0"}
	for _, tc := range []struct {
		name        string
		spans       int
		inTrace     int // spans that the trace endpoint returns
		aggStatus   int
		traceStatus int
		truncated   bool
		aggMeta     string
		args        []string
		rows        int
		counts      string // service=span_count, for --service-entry-only
		requests    int
		note        string // "" = no warning
	}{
		{"small trace", 199, 0, 200, 200, false, "{}", []string{"--limit", "0"}, 199, "", 1, ""},
		{"exactly one page", 200, 0, 200, 200, false, "{}", []string{"--limit", "0"}, 200, "", 1, ""},
		{"large trace", 1000, 0, 200, 200, false, "{}", []string{"--limit", "0"}, 200, "", 1, "only the 200 " + partial},
		{"large trace, quiet", 1000, 0, 200, 200, false, "{}", []string{"--limit", "0", "-q"}, 200, "", 1, ""},
		{"services", 1000, 1000, 200, 200, false, "{}", entry, 2, "web=900 db=100", 2, ""},
		{"services, trace endpoint short without a sign", 1000, 800, 200, 200, false, "{}", entry, 2, "web=900 db=100", 2, ""},
		{"services, not every span indexed", 100, 1000, 200, 200, false, "{}", entry, 2, "web=900 db=100", 2, ""},
		{"services, not every span indexed, truncated", 100, 1000, 200, 200, true, "{}", entry, 2, "web=900 db=100", 2, "Datadog truncated the trace"},
		{"services of a very large trace", 20000, 14000, 200, 200, false, "{}", entry, 2, "web=18000 db=2000", 1, ""},
		{"services, timeout", 20000, 14000, 200, 200, false, `{"status":"timeout"}`, entry, 2, "web=18000 db=2000", 1, "can be partial: the query timed out"},
		{"services, API warning", 1000, 800, 200, 200, false, `{"warnings":[{"title":"T","detail":"D"}]}`, entry, 2, "web=900 db=100", 2, "can be partial: T D"},
		{"services, no trace endpoint", 100, 0, 200, 404, false, "{}", entry, 2, "web=90 db=10", 2, "the trace endpoint could not be read"},
		{"services, no aggregation", 1000, 1000, 400, 200, false, "{}", entry, 2, "web=900 db=100", 2, "the indexed spans could not be counted"},
		{"services of an unknown trace", 0, 0, 200, 404, false, "{}", entry, 0, "", 2, "could not be read"},
		{"filter", 1000, 0, 200, 200, false, "{}", path, 100, "", 1, ""},
		{"filter over several pages", 12000, 0, 200, 200, false, "{}", path, 1200, "", 3, ""},
		{"filter over all pages exactly", 20000, 0, 200, 200, false, "{}", path, 2000, "", 4, ""},
		{"filter over too many pages", 21000, 0, 200, 200, false, "{}", path, 2000, "", 4, "only the 20000 " + partial},
		{"filter without a match", 10, 0, 200, 200, false, "{}", []string{"--include-path", "service:nope"}, 0, "", 1, ""},
		{"filter and services", 1000, 0, 200, 200, false, "{}", append(entry, path...), 1, "db=100", 1, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ct := traceBackend(tc.spans, tc.inTrace, tc.aggStatus, tc.traceStatus, tc.truncated, tc.aggMeta)
			stdout, _, err := runTracesGet(t, ct, tc.args...)
			if err != nil {
				t.Fatal(err)
			}
			rows := jsonRows(t, stdout)
			if rows == nil || len(rows) != tc.rows || len(ct.reqs) != tc.requests {
				t.Errorf("%d rows (nil: %v) with %d requests, want %d with %d", len(rows), rows == nil, len(ct.reqs), tc.rows, tc.requests)
			}
			if tc.counts != "" {
				var got []string
				for _, r := range rows {
					got = append(got, fmt.Sprintf("%v=%v", r["service"], r["span_count"]))
				}
				if strings.Join(got, " ") != tc.counts {
					t.Errorf("counts = %v, want %s", got, tc.counts)
				}
			} else if len(rows) > 0 && !strings.Contains(stdout, "9007199254740993") {
				t.Errorf("the spans were changed: %.200s", stdout)
			}
			// The notes go to cobra's stderr, which this helper returns apart.
			notes := tracesGetNotes(t, traceBackend(tc.spans, tc.inTrace, tc.aggStatus, tc.traceStatus, tc.truncated, tc.aggMeta), tc.args...)
			warned := strings.Contains(notes, "warning")
			if warned != (tc.note != "") || !strings.Contains(notes, tc.note) {
				t.Errorf("notes = %q, want %q", notes, tc.note)
			}
		})
	}
}

func TestTracesGetServicesFailsWhenNothingCanBeRead(t *testing.T) {
	stdout, _, err := runTracesGet(t, traceBackend(10, 10, 403, 403, false, "{}"), "--service-entry-only")
	if err == nil || stdout != "" {
		t.Errorf("want an error and no counts, got %v, %q", err, stdout)
	}
}

func runTracesGet(t *testing.T, ct *captureTransport, args ...string) (string, string, error) {
	t.Helper()
	return runCLIStreams(t, ct, append([]string{"traces", "get", "abc"}, args...)...)
}

func tracesGetNotes(t *testing.T, ct *captureTransport, args ...string) string {
	t.Helper()
	notes, err := runCLI(t, ct, append([]string{"traces", "get", "abc"}, args...)...)
	if err != nil {
		t.Fatal(err)
	}
	return notes
}

func TestTracesGetRefusesAPathWithoutAKey(t *testing.T) {
	for _, path := range []string{"web", ":web", "@:web"} {
		ct := &captureTransport{}
		_, _, err := runTracesGet(t, ct, "--include-path", path)
		var apiErr *client.APIError
		if !errors.As(err, &apiErr) || apiErr.ExitCode() != 3 || len(ct.reqs) != 0 {
			t.Errorf("%q: want exit 3 and no request, got %v, %+v", path, err, ct.reqs)
		}
	}
}

func TestTracesGetIncludePathKeys(t *testing.T) {
	const spans = `{"data":[
		{"id":"a","attributes":{"service":"web","custom":{"service":"inner","http":{"method":"GET","status_code":200},"peer.host":"db1","id":9007199254740993}}},
		{"id":"b","attributes":{"service":"inner","custom":{"http":{"method":"POST","status_code":404},"cached":true}}},
		{"id":"c","attributes":{"service":"web"}}]}`
	const noKey, otherValue = "has a value for the attribute", "spans with another value: "
	for _, tc := range []struct{ path, ids, note string }{
		{"http.method:GET", "a", ""},
		{"@http.method:GET", "a", ""},
		{"custom.http.method:GET", "a", ""},
		{"@http.status_code:404", "b", ""},
		{"cached:true", "b", ""},
		{"peer.host:db1", "a", ""},
		{"id:9007199254740993", "a", ""},
		{"service:inner", "b", ""}, // the field of the span comes first
		{"@service:inner", "a", ""},
		{"service:web", "a c", ""},
		{"http.method:PUT", "", otherValue + "2"},
		{"service:nope", "", otherValue + "3"},
		{"http.verb:GET", "", noKey},
		{"http:GET", "", noKey},
		{"@env:prod", "", noKey},
	} {
		ct := func() *captureTransport { return &captureTransport{body: spans} }
		stdout, _, err := runTracesGet(t, ct(), "--include-path", tc.path)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, row := range jsonRows(t, stdout) {
			ids = append(ids, row["id"].(string))
		}
		if strings.Join(ids, " ") != tc.ids {
			t.Errorf("%s: spans %v, want %q", tc.path, ids, tc.ids)
		}
		notes := tracesGetNotes(t, ct(), "--include-path", tc.path)
		if strings.Contains(notes, "none of the 3 spans") != (tc.note != "") || !strings.Contains(notes, tc.note) {
			t.Errorf("%s: notes = %q, want %q", tc.path, notes, tc.note)
		}
		if notes = tracesGetNotes(t, ct(), "--include-path", tc.path, "-q"); strings.Contains(notes, "none of the") {
			t.Errorf("%s: note with -q: %q", tc.path, notes)
		}
	}
	// A trace without spans has nothing to compare.
	if notes := tracesGetNotes(t, &captureTransport{body: `{"data":[]}`}, "--include-path", "a:b"); strings.Contains(notes, "none of the") {
		t.Errorf("no spans: %q", notes)
	}
}
