package commands

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/tidwall/gjson"
)

// pagedEndpoint describes how a fake list endpoint pages.
type pagedEndpoint struct {
	line       string // command
	path       string
	page, size string // parameters
	byOffset   bool
	first      int    // number of the first page
	max        int    // rows of the largest page
	format     string // PAGE is the number of rows of the page
	total      bool   // the response, hence the note, has the total
	all        bool   // the command reads every page, whatever the limit; printData cuts the rows
}

const v2Page = `{"data":%s}`

var pagedEndpoints = []pagedEndpoint{
	{line: "teams list", path: "/api/v2/team", format: `{"data":%s,"meta":{"pagination":{"total":%d}}}`, total: true},
	{line: "on-call teams", path: "/api/v2/team", format: `{"data":%s,"meta":{"pagination":{"total":%d}}}`, total: true},
	{line: "on-call schedules", path: "/api/v2/on-call/schedules", format: `{"data":%s,"meta":{"page":{"total":%d}}}`, total: true},
	{line: "scorecards list", path: "/api/v2/scorecard/scorecards", page: "page[offset]", byOffset: true, format: v2Page},
	{line: "scorecards rules", path: "/api/v2/scorecard/rules", page: "page[offset]", byOffset: true, format: v2Page},
	{line: "service-catalog list", path: "/api/v2/services/definitions", format: v2Page},
	{line: "cases list", path: "/api/v2/cases", first: 1, format: v2Page},
	{line: "users list", path: "/api/v2/users", format: `{"data":%s,"meta":{"page":{"total_filtered_count":%d}}}`, total: true},
	{line: "security rules", path: "/api/v2/security_monitoring/rules", format: `{"data":%s,"meta":{"page":{"total_filtered_count":%d}}}`, total: true},
	{line: "network devices", path: "/api/v2/ndm/devices", max: 500, format: `{"data":%s,"meta":{"page":{"total_filtered_count":%d}}}`, total: true},
	{line: "downtimes list", path: "/api/v2/downtime", page: "page[offset]", size: "page[limit]", byOffset: true, format: `{"data":%s,"meta":{"page":{"total_filtered_count":%d}}}`, total: true},
	{line: "investigations list", path: "/api/v2/bits-ai/investigations", page: "page[offset]", size: "page[limit]", byOffset: true, format: `{"data":%s,"meta":{"page":{"total":%d}}}`, total: true},
	{line: "metrics tag-rules list", path: "/api/v2/metrics/tag-indexing-rules", page: "page[offset]", size: "page[limit]", byOffset: true, max: 1000, format: v2Page},
	{line: "monitors list", path: "/api/v1/monitor", page: "page", size: "page_size", max: 1000, format: `%s`},
	{line: "monitors search", path: "/api/v1/monitor/search", page: "page", size: "per_page", format: `{"monitors":%s,"metadata":{"total_count":%d}}`, total: true},
	{line: "slos list", path: "/api/v1/slo", page: "offset", size: "limit", byOffset: true, max: 1000, format: `{"data":%s,"metadata":{"page":{"total_count":%d,"total_filtered_count":PAGE}}}`, total: true, all: true},
	{line: "synthetics list", path: "/api/v1/synthetics/tests", page: "page_number", size: "page_size", format: `{"tests":%s,"total":%d}`, total: true, all: true},
	{line: "synthetics list", path: "/api/v1/synthetics/tests", page: "page_number", size: "page_size", format: `{"tests":%s,"total":PAGE}`, all: true},
	{line: "dashboards list", path: "/api/v1/dashboard", page: "start", size: "count", byOffset: true, format: `{"dashboards":%s}`, all: true},
	{line: "dashboards search", path: "/api/v1/dashboard", page: "start", size: "count", byOffset: true, format: `{"dashboards":%s}`, all: true},
}

// serve answers like the real endpoint: rows 0..n-1, never more than max per
// page, 10 when no size is given.
func (p pagedEndpoint) serve(t *testing.T, n int) *captureTransport {
	page, size, most := p.page, p.size, p.max
	if page == "" {
		page = "page[number]"
	}
	if size == "" {
		size = "page[size]"
	}
	if most == 0 {
		most = 100
	}
	return &captureTransport{respond: func(r *http.Request) (int, string) {
		if r.URL.Path != p.path {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		q := r.URL.Query()
		per, at := 10, 0
		if v := q.Get(size); v != "" {
			per, _ = strconv.Atoi(v)
		}
		if per > most {
			t.Errorf("asked for %d rows per page, the maximum is %d", per, most)
			per = most
		}
		at, _ = strconv.Atoi(q.Get(page))
		if !p.byOffset {
			if at < p.first {
				return 400, `{"errors":[{"detail":"page number must be > 0"}]}`
			}
			at = (at - p.first) * per
		}
		rows := []string{}
		for i := at; i < min(at+per, n); i++ {
			rows = append(rows, fmt.Sprintf(`{"id":"r%d","attributes":{"n":%d}}`, i, i))
		}
		list := "[" + strings.Join(rows, ",") + "]"
		format := strings.Replace(p.format, "PAGE", strconv.Itoa(len(rows)), 1)
		if p.total {
			return 200, fmt.Sprintf(format, list, n)
		}
		return 200, fmt.Sprintf(format, list)
	}}
}

func listedIDs(t *testing.T, stdout string) []string {
	t.Helper()
	var rows []struct{ ID string }
	if err := json.Unmarshal([]byte(stdout), &rows); err != nil {
		var tests struct{ Tests []struct{ ID string } }
		if json.Unmarshal([]byte(stdout), &tests) != nil {
			t.Fatalf("stdout is not JSON: %v\n%.300s", err, stdout)
		}
		rows = tests.Tests
	}
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	return ids
}

// Every list either gives all rows or says on stderr that it is cut.
func TestListsReadEveryPageOrSayTheyAreCut(t *testing.T) {
	t.Setenv("CLAUDECODE", "")
	for _, p := range pagedEndpoints {
		many := 2*max(p.max, 100) + 30
		for _, tt := range []struct {
			rows  int
			limit string
			want  int
			cut   bool
		}{
			{many, "", 50, true},
			{50, "", 50, false},
			{many, "0", many, false},
			{100, "100", 100, false},
			{230, "150", 150, true},
			{0, "0", 0, false},
		} {
			note := "more results exist"
			if p.all {
				note = "output capped"
			}
			if p.line == "synthetics list" { // prints an object
				tt.want, tt.cut = tt.rows, false
			}
			t.Run(fmt.Sprintf("%s rows %d limit %s", p.line, tt.rows, tt.limit), func(t *testing.T) {
				args := strings.Fields(p.line)
				if tt.limit != "" {
					args = append(args, "--limit", tt.limit)
				}
				stdout, stderr, err := runCLIStreams(t, p.serve(t, tt.rows), args...)
				if err != nil {
					t.Fatal(err)
				}
				ids := listedIDs(t, stdout)
				if len(ids) != tt.want {
					t.Fatalf("%d rows, want %d", len(ids), tt.want)
				}
				for i, id := range ids {
					if id != fmt.Sprintf("r%d", i) {
						t.Fatalf("row %d is %s", i, id)
					}
				}
				if total := gjson.Get(stdout, "total").Int(); p.line == "synthetics list" && total != int64(tt.rows) {
					t.Errorf("total %d, want %d", total, tt.rows)
				}
				if cut := strings.Contains(stderr, note); cut != tt.cut {
					t.Errorf("note = %v, want %v: %q", cut, tt.cut, stderr)
				}
				if want := fmt.Sprintf("showing %d of %d", tt.want, tt.rows); tt.cut && p.total && !p.all && !strings.Contains(stderr, want) {
					t.Errorf("want %q in %q", want, stderr)
				}
			})
		}
	}
	_, stderr, err := runCLIStreams(t, pagedEndpoints[0].serve(t, 230), "teams", "list", "--quiet")
	if err != nil || stderr != "" {
		t.Errorf("--quiet: err %v, stderr %q", err, stderr)
	}
}

// An endpoint that ignores the page gives its rows once, one that never ends is
// reported even with --quiet.
func TestListOfAnEndpointThatDoesNotPage(t *testing.T) {
	same := numbered(150, `{"id":"d%d"}`)
	ct := &captureTransport{body: `{"dashboards":` + same + `}`}
	stdout, _, err := runCLIStreams(t, ct, "dashboards", "list", "--limit", "0")
	if err != nil {
		t.Fatal(err)
	}
	if n := len(listedIDs(t, stdout)); n != 150 || len(ct.reqs) != 2 {
		t.Errorf("%d rows in %d requests, want 150 in 2", n, len(ct.reqs))
	}

	n := 0
	ct = &captureTransport{respond: func(*http.Request) (int, string) {
		n++
		return 200, `{"data":` + numbered(100, fmt.Sprintf(`{"id":"p%d-%%d"}`, n)) + `}`
	}}
	_, stderr, err := runCLIStreams(t, ct, "service-catalog", "list", "--limit", "0", "--quiet")
	if err != nil {
		t.Fatal(err)
	}
	if len(ct.reqs) != maxListPages || !strings.Contains(stderr, "INCOMPLETE") {
		t.Errorf("%d requests, stderr %q", len(ct.reqs), stderr)
	}
}

// --status is filtered by ddx: the limit counts the matches.
func TestMonitorsListStatusLooksAtEveryMonitor(t *testing.T) {
	row := func(i int) string {
		state := "OK"
		if i >= 60 {
			state = "Alert"
		}
		return fmt.Sprintf(`{"id":"r%d","overall_state":%q}`, i, state)
	}
	rows := make([]string, 120)
	for i := range rows {
		rows[i] = row(i)
	}
	ct := &captureTransport{respond: func(r *http.Request) (int, string) {
		size, _ := strconv.Atoi(r.URL.Query().Get("page_size"))
		return 200, "[" + strings.Join(rows[:min(size, len(rows))], ",") + "]"
	}}
	stdout, stderr, err := runCLIStreams(t, ct, "monitors", "list", "--status", "alert")
	if err != nil {
		t.Fatal(err)
	}
	if ids := listedIDs(t, stdout); len(ids) != 50 || ids[0] != "r60" || !strings.Contains(stderr, "showing 50 of 60") {
		t.Errorf("%d rows, stderr %q", len(ids), stderr)
	}
}

func TestTeamLookupsReadEveryPage(t *testing.T) {
	const id = "00000000-0000-0000-0000-00000000000a"
	page := func(q url.Values, n int, format string) string {
		at, _ := strconv.Atoi(q.Get("page[number]"))
		size, _ := strconv.Atoi(q.Get("page[size]"))
		rows := []string{}
		for i := at * size; i < min((at+1)*size, n); i++ {
			rows = append(rows, fmt.Sprintf(format, i, i))
		}
		return "[" + strings.Join(rows, ",") + "]"
	}
	ct := &captureTransport{respond: func(r *http.Request) (int, string) {
		q := r.URL.Query()
		switch r.URL.Path {
		case "/api/v2/team":
			// The team wanted is the last of 131 whose name matches.
			list := page(q, 130, `{"id":"t%d","attributes":{"handle":"web-%d"}}`)
			if q.Get("page[number]") == "1" {
				list = strings.TrimSuffix(list, "]") + `,{"id":"` + id + `","attributes":{"handle":"web"}}]`
			}
			return 200, `{"data":` + list + `}`
		case "/api/v2/team/" + id:
			return 200, `{"data":{"id":"` + id + `","attributes":{"handle":"web"}}}`
		case "/api/v2/team/" + id + "/memberships":
			return 200, `{"data":` + page(q, 25, `{"id":"m%d","attributes":{"position":%d}}`) + `}`
		case "/api/v2/on-call/schedules":
			if got := q.Get("filter[query]"); got != "team.id:"+id {
				t.Errorf("filter[query] = %q", got)
			}
			return 200, `{"data":[]}`
		}
		t.Errorf("unexpected path %s", r.URL.Path)
		return 404, `{}`
	}}
	stdout, _, err := runCLIStreams(t, ct, "teams", "get", "web")
	if err != nil {
		t.Fatal(err)
	}
	var team struct{ Memberships []any }
	if err := json.Unmarshal([]byte(stdout), &team); err != nil || len(team.Memberships) != 25 {
		t.Errorf("%d memberships, want 25 (%v)", len(team.Memberships), err)
	}
	for _, team := range []string{"web", id} {
		if _, err := runCLI(t, ct, "on-call", "schedules", "--team", team); err != nil {
			t.Error(err)
		}
	}
}

func TestScorecardRulesKeepTheScorecardOfEachPage(t *testing.T) {
	ct := &captureTransport{respond: func(r *http.Request) (int, string) {
		at, _ := strconv.Atoi(r.URL.Query().Get("page[offset]"))
		n := 100
		if at > 0 {
			n = 5
		}
		rows := numbered(n, fmt.Sprintf(`{"id":"r%d-%%d","attributes":{},"relationships":{"scorecard":{"data":{"id":"s%d"}}}}`, at, at))
		return 200, fmt.Sprintf(`{"data":%s,"included":[{"id":"s%d","attributes":{"name":"card %d"}}]}`, rows, at, at)
	}}
	stdout, _, err := runCLIStreams(t, ct, "scorecards", "rules", "--limit", "0")
	if err != nil {
		t.Fatal(err)
	}
	rows := jsonRows(t, stdout)
	if len(rows) != 105 {
		t.Fatalf("%d rows", len(rows))
	}
	if card, _ := rows[104]["scorecard"].(map[string]any); card["name"] != "card 100" {
		t.Errorf("scorecard of the last rule: %v", rows[104])
	}
}

func TestCicdSaysWhenEventsAreCut(t *testing.T) {
	for _, verb := range []string{"pipelines", "tests"} {
		for n, want := range map[int]string{50: "raise --limit", 1000: "most one call returns"} {
			ct := &captureTransport{body: `{"data":` + numbered(n, `{"id":"e%d"}`) + `,"meta":{"page":{"after":"c"}}}`}
			_, stderr, err := runCLIStreams(t, ct, "cicd", verb, "--limit", strconv.Itoa(n))
			if err != nil || !strings.Contains(stderr, want) {
				t.Errorf("cicd %s, %d rows: err %v, stderr %q", verb, n, err, stderr)
			}
		}
	}
}

// The profiler does not say whether a full page is the last.
func TestProfileListSaysThePageIsFull(t *testing.T) {
	for limit, want := range map[string]bool{"3": true, "4": false} {
		ct := &captureTransport{body: `{"data":` + numbered(3, `{"id":"p%d","attributes":{}}`) + `}`}
		_, stderr, err := runCLIStreams(t, ct, "profile", "list", "--service", "a", "--limit", limit)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(stderr, "there may be more"); got != want {
			t.Errorf("--limit %s: stderr %q", limit, stderr)
		}
	}
}

// An endpoint that stops before its own total did not give the whole list.
func TestListShorterThanItsTotalIsReported(t *testing.T) {
	for _, tt := range []struct {
		name    string
		ignores bool // every page repeats the first; otherwise the second is empty
		total   int
		want    string
	}{
		{"repeated page", true, 250, "teams: INCOMPLETE: read 100 of 250"},
		{"empty page", false, 250, "teams: INCOMPLETE: read 100 of 250"},
		{"complete", true, 100, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ct := &captureTransport{respond: func(r *http.Request) (int, string) {
				n := 100
				if !tt.ignores && r.URL.Query().Get("page[number]") != "0" {
					n = 0
				}
				return 200, fmt.Sprintf(`{"data":%s,"meta":{"pagination":{"total":%d}}}`, numbered(n, `{"id":"t%d","attributes":{}}`), tt.total)
			}}
			stdout, stderr, err := runCLIStreams(t, ct, "teams", "list", "--limit", "0", "--quiet")
			if err != nil {
				t.Fatal(err)
			}
			if n := len(listedIDs(t, stdout)); n != 100 || strings.TrimSpace(stderr) != tt.want {
				t.Errorf("%d rows, stderr %q, want %q", n, stderr, tt.want)
			}
		})
	}
}
