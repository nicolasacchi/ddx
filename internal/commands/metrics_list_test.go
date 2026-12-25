package commands

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/nicolasacchi/ddx/internal/client"
)

func TestMatchesMetricName(t *testing.T) {
	cases := []struct {
		name, filter string
		want         bool
	}{
		{"system.cpu.user", "", true},
		{"system.cpu.user", "CPU", true},
		{"App.HTTP.count", "http", true},
		{"system.cpu.user", "mem", false},
		{"system.cpu.user", "system.*", true},
		{"system.cpu.user", "cpu*", false},
		{"system.cpu.user", "*cpu*", true},
		{"system.cpu.user", "system.*.user", true},
		{"system.cpu.user", "*.USER", true},
		{"ab", "ab*b", false},
	}
	for _, tc := range cases {
		if got := matchesMetricName(tc.name, tc.filter); got != tc.want {
			t.Errorf("matchesMetricName(%q, %q) = %v, want %v", tc.name, tc.filter, got, tc.want)
		}
	}
}

// The name filter must see every page before --limit cuts the matches, and
// must never be sent to the API, which rejects filter[metric].
func TestMetricsListNameFilter(t *testing.T) {
	respond := func(r *http.Request) (int, string) {
		if r.URL.Query().Get("page[cursor]") == "" {
			return 200, `{"data":[{"id":"app.jobs"},{"id":"system.cpu.idle"}],"meta":{"pagination":{"next_cursor":"p2"}}}`
		}
		return 200, `{"data":[{"id":"System.CPU.user"},{"id":"system.mem.used"}],"meta":{"pagination":{"next_cursor":null}}}`
	}
	cases := []struct {
		name     string
		args     []string
		want     []string
		wantReqs int
	}{
		{"all pages", []string{"--name-filter", "system.cpu"}, []string{"system.cpu.idle", "System.CPU.user"}, 2},
		{"--query alias", []string{"--query", "mem"}, []string{"system.mem.used"}, 2},
		{"limit applies to the matches", []string{"--name-filter", "system", "--limit", "1"}, []string{"system.cpu.idle"}, 2},
		{"no match is an empty array", []string{"--name-filter", "nope"}, []string{}, 2},
		{"no filter stops at the limit", []string{"--limit", "2"}, []string{"app.jobs", "system.cpu.idle"}, 1},
		{"limit 0 reads every page", []string{"--limit", "0"}, []string{"app.jobs", "system.cpu.idle", "System.CPU.user", "system.mem.used"}, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ct := &captureTransport{respond: respond}
			out, err := runCLIStdout(t, ct, append([]string{"metrics", "list"}, tc.args...)...)
			if err != nil {
				t.Fatal(err)
			}
			var items []struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal([]byte(out), &items); err != nil || items == nil {
				t.Fatalf("stdout is not a JSON array: %v\n%s", err, out)
			}
			got := []string{}
			for _, it := range items {
				got = append(got, it.ID)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
			if len(ct.reqs) != tc.wantReqs {
				t.Errorf("want %d request(s), got %+v", tc.wantReqs, ct.reqs)
			}
			for _, r := range ct.reqs {
				if q, _ := url.QueryUnescape(r.Query); strings.Contains(q, "filter[metric") {
					t.Errorf("the name filter was sent to the API: %s", q)
				}
			}
		})
	}
}

// A list cut at --limit must say so: 50 names read as the complete list.
func TestMetricsListSaysThatMoreExist(t *testing.T) {
	page := func(n int, cursor string) string {
		return `{"data":` + numbered(n, `{"id":"app.m%d"}`) + `,"meta":{"pagination":{"next_cursor":` + cursor + `}}}`
	}
	const more, matches = "more exist; raise --limit (0 = all) or use --name-filter", "matches; raise --limit"
	for _, tc := range []struct {
		name, body string
		args       []string
		want       string // "" = no note
	}{
		{"next page", page(50, `"p2"`), nil, "metrics: showing 50, " + more},
		{"next page, explicit limit", page(2, `"p2"`), []string{"--limit", "2"}, "metrics: showing 2, " + more},
		{"more rows than asked", page(3, `null`), []string{"--limit", "2"}, "metrics: showing 2, " + more},
		{"the last page ends at the limit", page(50, `null`), nil, ""},
		{"short list", page(3, `null`), nil, ""},
		{"quiet", page(50, `"p2"`), []string{"-q"}, ""},
		{"every metric", page(3, `null`), []string{"--limit", "0"}, ""},
		{"name filter", page(3, `null`), []string{"--name-filter", "app", "--limit", "2"}, "metrics: showing 2 of 3 " + matches},
		{"name filter, all shown", page(2, `null`), []string{"--name-filter", "app", "--limit", "2"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, stderr, err := runCLIStreams(t, &captureTransport{body: tc.body}, append([]string{"metrics", "list"}, tc.args...)...)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" && strings.Contains(stderr, "showing") || !strings.Contains(stderr, tc.want) {
				t.Errorf("stderr = %q, want %q", stderr, tc.want)
			}
		})
	}
}

// The API counts one hour when it gets no window, and hides the metrics that
// report less often. Every page must ask for the same window.
func TestMetricsListWindow(t *testing.T) {
	const toWarning = "warning: --to is ignored"
	cases := []struct {
		name string
		args []string
		want int64
		warn bool
	}{
		{"one day by default", nil, 86400, false},
		{"--from", []string{"--from", "4h"}, 4 * 3600, false},
		{"--to now", []string{"--from", "2d", "--to", "now"}, 2 * 86400, false},
		{"the API's maximum", []string{"--from", "60d"}, 60 * 86400, false},
		{"the window always ends now", []string{"--from", "2d", "--to", "1d"}, 2 * 86400, true},
		{"--to alone", []string{"--to", "30m", "-q"}, 86400, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ct := &captureTransport{respond: func(r *http.Request) (int, string) {
				if r.URL.Query().Get("page[cursor]") == "" {
					return 200, `{"data":[{"id":"a"}],"meta":{"pagination":{"next_cursor":"p2"}}}`
				}
				return 200, `{"data":[{"id":"b"}]}`
			}}
			_, stderr, err := runCLIStreams(t, ct, append([]string{"metrics", "list", "--limit", "0"}, tc.args...)...)
			if err != nil {
				t.Fatal(err)
			}
			if len(ct.reqs) != 2 {
				t.Fatalf("want 2 requests, got %+v", ct.reqs)
			}
			for _, r := range ct.reqs {
				q, _ := url.ParseQuery(r.Query)
				got, _ := strconv.ParseInt(q.Get("window[seconds]"), 10, 64)
				if d := tc.want - got; d < 0 || d > 5 { // the clock may tick
					t.Errorf("window[seconds] = %d, want %d", got, tc.want)
				}
			}
			if strings.Contains(stderr, toWarning) != tc.warn {
				t.Errorf("warning wanted: %v, stderr: %q", tc.warn, stderr)
			}
		})
	}

	for _, args := range [][]string{{"--from", "61d"}, {"--from", "now+1h", "--to", "now+2h"}} {
		ct := &captureTransport{}
		_, err := runCLI(t, ct, append([]string{"metrics", "list"}, args...)...)
		var apiErr *client.APIError
		if !errors.As(err, &apiErr) || apiErr.ExitCode() != 3 || len(ct.reqs) != 0 {
			t.Errorf("%v: want exit 3 and no request, got %v, %+v", args, err, ct.reqs)
		}
	}
}
