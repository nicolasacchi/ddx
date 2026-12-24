package commands

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// wantRequest is one expected request: method, decoded path, and fragments
// that must appear in the decoded query string / the JSON body.
type wantRequest struct {
	method, path string
	query        []string
	body         []string
}

// TestCommandRequests pins the HTTP request each command sends — endpoint,
// query parameters and body — for the command groups that had no tests
// (logs, monitors, metrics, dashboards, security, audit-logs, cases, cicd,
// service-catalog, services, synthetics, tags, users). Every case runs the
// real cobra command in-process against a capturing transport.
func TestCommandRequests(t *testing.T) {
	window := []string{"--from", "0", "--to", "1700000000"}
	cases := []struct {
		name string
		args []string
		want []wantRequest
	}{
		// --- logs ---
		{"logs search", append([]string{"logs", "search", "--query", "status:error", "--limit", "5"}, window...), []wantRequest{{
			method: "POST", path: "/api/v2/logs/events/search",
			body: []string{`"query":"status:error"`, `"from":"0"`, `"to":"1700000000000"`, `"page":{"limit":5}`, `"sort":"-timestamp"`},
		}}},
		{"logs search sort and storage tier", append([]string{"logs", "search", "--query", "x", "--sort", "timestamp", "--storage", "flex"}, window...), []wantRequest{{
			method: "POST", path: "/api/v2/logs/events/search",
			body: []string{`"storage_tier":"flex"`, `"sort":"timestamp"`, `"page":{"limit":50}`},
		}}},
		{"logs aggregate count by facet", append([]string{"logs", "aggregate", "--query", "status:error", "--compute", "count", "--group-by", "service"}, window...), []wantRequest{{
			method: "POST", path: "/api/v2/logs/analytics/aggregate",
			body: []string{`"compute":[{"aggregation":"count"}]`, `"query":"status:error"`, `"from":"1970-01-01T00:00:00Z"`, `"to":"2023-11-14T22:13:20Z"`, `"group_by":[{"facet":"service","limit":50,"sort":{"aggregation":"count","order":"desc","type":"measure"}}]`},
		}}},
		{"logs aggregate sorts by the computed metric", append([]string{"logs", "aggregate", "--compute", "pc95(@duration)", "--group-by", "service"}, window...), []wantRequest{{
			method: "POST", path: "/api/v2/logs/analytics/aggregate",
			body: []string{`"sort":{"aggregation":"pc95","metric":"@duration","order":"desc","type":"measure"}`},
		}}},
		{"logs aggregate lowest first", append([]string{"logs", "aggregate", "--group-by", "service", "--sort", "value"}, window...), []wantRequest{{
			method: "POST", path: "/api/v2/logs/analytics/aggregate",
			body: []string{`"sort":{"aggregation":"count","order":"asc","type":"measure"}`},
		}}},
		{"rum aggregate by name", append([]string{"rum", "aggregate", "--group-by", "@view.name", "--sort", "name"}, window...), []wantRequest{{
			method: "POST", path: "/api/v2/rum/analytics/aggregate",
			body: []string{`"sort":{"order":"asc","type":"alphabetical"}`},
		}}},
		{"logs aggregate metric", append([]string{"logs", "aggregate", "--query", "x", "--compute", "avg(@duration)", "--group-by", "@http.status_code"}, window...), []wantRequest{{
			method: "POST", path: "/api/v2/logs/analytics/aggregate",
			body: []string{`"compute":[{"aggregation":"avg","metric":"@duration"}]`, `"facet":"@http.status_code"`},
		}}},
		{"logs aggregate by a comma list of facets", append([]string{"logs", "aggregate", "--group-by", "service, status", "--limit", "7"}, window...), []wantRequest{{
			method: "POST", path: "/api/v2/logs/analytics/aggregate",
			body: []string{`"group_by":[{"facet":"service","limit":7,"sort":{"aggregation":"count","order":"desc","type":"measure"}},{"facet":"status","limit":7,"sort":{"aggregation":"count","order":"desc","type":"measure"}}]`},
		}}},
		{"logs aggregate by repeated facets", append([]string{"logs", "aggregate", "--group-by", "service", "--group-by", "status"}, window...), []wantRequest{{
			method: "POST", path: "/api/v2/logs/analytics/aggregate",
			body: []string{`"group_by":[{"facet":"service","limit":50,"sort":{"aggregation":"count","order":"desc","type":"measure"}},{"facet":"status","limit":50,"sort":{"aggregation":"count","order":"desc","type":"measure"}}]`},
		}}},
		{"logs aggregate percentile", append([]string{"logs", "aggregate", "--compute", "pc95(@duration)"}, window...), []wantRequest{{
			method: "POST", path: "/api/v2/logs/analytics/aggregate",
			body: []string{`"compute":[{"aggregation":"pc95","metric":"@duration"}]`},
		}}},
		{"rum aggregate by a comma list and a repeated facet", append([]string{"rum", "aggregate", "--group-by", "@session.type,@browser.name", "--group-by", "@os.name", "--limit", "5"}, window...), []wantRequest{{
			method: "POST", path: "/api/v2/rum/analytics/aggregate",
			body: []string{`"group_by":[{"facet":"@session.type","limit":5,"sort":{"aggregation":"count","order":"desc","type":"measure"}},{"facet":"@browser.name","limit":5,"sort":{"aggregation":"count","order":"desc","type":"measure"}},{"facet":"@os.name","limit":5,"sort":{"aggregation":"count","order":"desc","type":"measure"}}]`},
		}}},
		{"network connections default groups", append([]string{"network", "connections"}, window...), []wantRequest{{
			method: "GET", path: "/api/v2/network/connections/aggregate", query: []string{"group_by=client_service,server_service"},
		}}},
		{"network connections repeated groups", append([]string{"network", "connections", "--group-by", "client_team", "--group-by", "server_team,server_service"}, window...), []wantRequest{{
			method: "GET", path: "/api/v2/network/connections/aggregate", query: []string{"group_by=client_team,server_team,server_service"},
		}}},
		{"logs sql", append([]string{"logs", "sql", "SELECT service, COUNT(*) FROM logs WHERE status = 'error' GROUP BY service LIMIT 10"}, window...), []wantRequest{{
			method: "POST", path: "/api/v2/logs/analytics/aggregate",
			body: []string{`"compute":[{"aggregation":"count"}]`, `"query":"status:error"`, `"group_by":[{"facet":"service","limit":10,"sort":{"aggregation":"count","order":"desc","type":"measure"}}]`},
		}}},
		{"logs sql multiple aggregates", append([]string{"logs", "sql", "SELECT service, COUNT(*), AVG(@duration) FROM logs GROUP BY service"}, window...), []wantRequest{{
			method: "POST", path: "/api/v2/logs/analytics/aggregate",
			body: []string{`"compute":[{"aggregation":"count"},{"aggregation":"avg","metric":"@duration"}]`, `"query":"*"`, `"facet":"service"`},
		}}},
		{"logs sql IN and comparison", append([]string{"logs", "sql", "SELECT COUNT(*) FROM logs WHERE service IN ('a','b') AND @code > 400"}, window...), []wantRequest{{
			method: "POST", path: "/api/v2/logs/analytics/aggregate",
			body: []string{`service:(a OR b)`, `@code:>400`},
		}}},

		// --- monitors ---
		{"monitors list", []string{"monitors", "list"}, []wantRequest{{method: "GET", path: "/api/v1/monitor", query: []string{"page_size=51", "page=0"}}}},
		{"monitors list tags and limit", []string{"monitors", "list", "--tags", "env:production", "--limit", "7"}, []wantRequest{{
			method: "GET", path: "/api/v1/monitor", query: []string{"monitor_tags=env:production", "page_size=8"},
		}}},
		{"monitors get", []string{"monitors", "get", "123"}, []wantRequest{{method: "GET", path: "/api/v1/monitor/123"}}},
		{"monitors search", []string{"monitors", "search", "--query", "status:alert", "--sort", "title", "--limit", "9"}, []wantRequest{{
			method: "GET", path: "/api/v1/monitor/search", query: []string{"query=status:alert", "sort=title", "per_page=10"},
		}}},
		{"monitors mute", []string{"monitors", "mute", "123", "--yes"}, []wantRequest{{method: "POST", path: "/api/v1/monitor/123/mute"}}},
		{"monitors unmute", []string{"monitors", "unmute", "123"}, []wantRequest{{method: "POST", path: "/api/v1/monitor/123/unmute"}}},
		{"monitors delete", []string{"monitors", "delete", "123", "--yes"}, []wantRequest{{method: "DELETE", path: "/api/v1/monitor/123"}}},

		// --- metrics ---
		{"metrics query", append([]string{"metrics", "query", "--queries", "avg:system.cpu.user{*}"}, window...), []wantRequest{{
			method: "POST", path: "/api/v2/query/timeseries",
			body: []string{`"type":"timeseries_request"`, `"from":0`, `"to":1700000000000`, `"queries":[{"data_source":"metrics","name":"query0","query":"avg:system.cpu.user{*}"}]`},
		}}},
		{"metrics query --metric shortcut", append([]string{"metrics", "query", "--metric", "system.cpu.user"}, window...), []wantRequest{{
			method: "POST", path: "/api/v2/query/timeseries",
			body: []string{`"query":"avg:system.cpu.user{*}"`},
		}}},
		{"metrics query formulas, comma split and interval", append([]string{"metrics", "query", "--queries", "avg:a{x:1,y:2},avg:b{*}", "--formulas", "query0 + query1", "--interval", "1h30m"}, window...), []wantRequest{{
			method: "POST", path: "/api/v2/query/timeseries",
			body: []string{`"formulas":[{"formula":"query0 + query1"}]`, `"interval":5400000`, `"name":"query0","query":"avg:a{x:1,y:2}"`, `"name":"query1","query":"avg:b{*}"`},
		}}},
		{"metrics query --query is --queries", append([]string{"metrics", "query", "--query", "avg:a{*}", "--queries", "avg:b{*}"}, window...), []wantRequest{{
			method: "POST", path: "/api/v2/query/timeseries",
			body: []string{`"name":"query0","query":"avg:a{*}"`, `"name":"query1","query":"avg:b{*}"`},
		}}},
		{"metrics list", []string{"metrics", "list", "--limit", "3", "--tag-filter", "env:prod"}, []wantRequest{{
			method: "GET", path: "/api/v2/metrics", query: []string{"page[size]=3", "filter[tags]=env:prod", "window[seconds]=86400"},
		}}},
		{"metrics list without a limit", []string{"metrics", "list", "--limit", "0"}, []wantRequest{{
			method: "GET", path: "/api/v2/metrics", query: []string{"page[size]=10000"},
		}}},
		{"metrics metadata", []string{"metrics", "metadata", "system.cpu.user"}, []wantRequest{{method: "GET", path: "/api/v1/metrics/system.cpu.user"}}},
		{"metrics context", []string{"metrics", "context", "system.cpu.user", "--include-assets", "--scope-tags", "env:prod,region:eu"}, []wantRequest{
			{method: "GET", path: "/api/v2/metrics/system.cpu.user/all-tags", query: []string{"filter[tags]=env:prod", "filter[tags]=region:eu"}},
			{method: "GET", path: "/api/v2/metrics/system.cpu.user/assets"},
		}},

		// --- flags ---
		{"flags list", []string{"flags", "list", "--search", "cart", "--limit", "3"}, []wantRequest{{
			method: "GET", path: "/api/v2/feature-flags", query: []string{"search=cart", "is_archived=false", "page[limit]=3", "page[offset]=0"},
		}}},
		{"flags history", append([]string{"flags", "history", "11111111-2222-4333-8444-555555555555"}, window...), []wantRequest{{
			method: "GET", path: "/api/v2/feature-flags/history",
			query: []string{"feature_flag_id=11111111-2222-4333-8444-555555555555", "start_date=1970-01-01T00:00:00Z", "end_date=2023-11-14T22:13:20Z"},
		}}},

		// --- dashboards ---
		{"dashboards list", []string{"dashboards", "list"}, []wantRequest{{method: "GET", path: "/api/v1/dashboard"}}},
		{"dashboards get", []string{"dashboards", "get", "abc-def"}, []wantRequest{{method: "GET", path: "/api/v1/dashboard/abc-def"}}},
		{"dashboards search", []string{"dashboards", "search", "--query", "backend"}, []wantRequest{{method: "GET", path: "/api/v1/dashboard"}}},

		// --- security / audit ---
		{"security rules", []string{"security", "rules"}, []wantRequest{{method: "GET", path: "/api/v2/security_monitoring/rules"}}},
		{"security signals", append([]string{"security", "signals", "--query", "status:high"}, window...), []wantRequest{{
			method: "POST", path: "/api/v2/security_monitoring/signals/search",
			body: []string{`"query":"status:high"`, `"from":"1970-01-01T00:00:00Z"`, `"to":"2023-11-14T22:13:20Z"`, `"page":{"limit":50}`},
		}}},
		{"audit-logs search", append([]string{"audit-logs", "search", "--query", "@action:modified"}, window...), []wantRequest{{
			method: "POST", path: "/api/v2/audit/events/search",
			body: []string{`"query":"@action:modified"`, `"from":"1970-01-01T00:00:00Z"`, `"page":{"limit":50}`},
		}}},

		// --- cases / cicd ---
		{"cases list", []string{"cases", "list"}, []wantRequest{{method: "GET", path: "/api/v2/cases"}}},
		{"cases get", []string{"cases", "get", "CASE-1"}, []wantRequest{{method: "GET", path: "/api/v2/cases/CASE-1"}}},
		{"cicd pipelines sends the window and limit", append([]string{"cicd", "pipelines", "--limit", "25"}, window...), []wantRequest{{
			method: "GET", path: "/api/v2/ci/pipelines/events",
			query: []string{"filter[from]=1970-01-01T00:00:00Z", "filter[to]=2023-11-14T22:13:20Z", "page[limit]=25"},
		}}},
		{"cicd pipelines query", append([]string{"cicd", "pipelines", "--query", "@ci.status:error"}, window...), []wantRequest{{
			method: "GET", path: "/api/v2/ci/pipelines/events", query: []string{"filter[query]=@ci.status:error", "page[limit]=50"},
		}}},
		{"cicd tests", append([]string{"cicd", "tests", "--query", "@test.status:fail"}, window...), []wantRequest{{
			method: "GET", path: "/api/v2/ci/tests/events",
			query: []string{"filter[query]=@test.status:fail", "filter[from]=1970-01-01T00:00:00Z", "filter[to]=2023-11-14T22:13:20Z", "page[limit]=50"},
		}}},

		// --- services / service-catalog ---
		{"service-catalog list", []string{"service-catalog", "list"}, []wantRequest{{method: "GET", path: "/api/v2/services/definitions", query: []string{"page[size]=51"}}}},
		{"service-catalog get", []string{"service-catalog", "get", "web"}, []wantRequest{{method: "GET", path: "/api/v2/services/definitions/web"}}},
		{"services get", []string{"services", "get", "web"}, []wantRequest{{method: "GET", path: "/api/v2/services/definitions/web", query: []string{"schema_version=v2.2"}}}},
		{"services deps", []string{"services", "deps", "web", "--direction", "upstream"}, []wantRequest{{method: "GET", path: "/api/v1/service_dependencies", query: []string{"env=production", "start=", "end="}}}},
		{"services team", []string{"services", "team", "backend"}, []wantRequest{{method: "GET", path: "/api/v2/services/definitions", query: []string{"page[size]=100", "page[number]=0"}}}},

		// --- synthetics / tags / users ---
		{"synthetics list", []string{"synthetics", "list"}, []wantRequest{{method: "GET", path: "/api/v1/synthetics/tests"}}},
		{"synthetics get", []string{"synthetics", "get", "abc-123"}, []wantRequest{{method: "GET", path: "/api/v1/synthetics/tests/abc-123"}}},
		{"tags list", []string{"tags", "list", "--source", "chef"}, []wantRequest{{method: "GET", path: "/api/v1/tags/hosts", query: []string{"source=chef"}}}},
		{"tags hosts", []string{"tags", "hosts", "host-1"}, []wantRequest{{method: "GET", path: "/api/v1/tags/hosts/host-1"}}},
		{"users list", []string{"users", "list"}, []wantRequest{{method: "GET", path: "/api/v2/users"}}},
		{"users get", []string{"users", "get", "u-1"}, []wantRequest{{method: "GET", path: "/api/v2/users/u-1"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ct := &captureTransport{}
			if _, err := runCLI(t, ct, tc.args...); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(ct.reqs) != len(tc.want) {
				t.Fatalf("want %d request(s), got %d: %+v", len(tc.want), len(ct.reqs), ct.reqs)
			}
			for i, want := range tc.want {
				got := ct.reqs[i]
				if got.Method != want.method || got.Path != want.path {
					t.Errorf("request %d: got %s %s, want %s %s", i, got.Method, got.Path, want.method, want.path)
				}
				if got.Host != "api.datadoghq.eu" {
					t.Errorf("request %d: host = %s, want the default site", i, got.Host)
				}
				query, _ := url.QueryUnescape(got.Query)
				for _, frag := range want.query {
					if !strings.Contains(query, frag) {
						t.Errorf("request %d: query %q is missing %q", i, query, frag)
					}
				}
				// encoding/json writes <, > and & as \u003c, \u003e and \u0026;
				// compare against the characters the API will decode.
				body := strings.NewReplacer(`\u003c`, "<", `\u003e`, ">", `\u0026`, "&").Replace(got.Body)
				for _, frag := range want.body {
					if !strings.Contains(body, frag) {
						t.Errorf("request %d: body is missing %q\n  body: %s", i, frag, got.Body)
					}
				}
			}
		})
	}
}

// The global --from/--to window is sent by every search command that takes
// one, including the default look-back when no flag is given.
func TestCicdDefaultsToTheGlobalWindow(t *testing.T) {
	ct := &captureTransport{}
	if _, err := runCLI(t, ct, "cicd", "pipelines"); err != nil {
		t.Fatal(err)
	}
	if len(ct.reqs) != 1 {
		t.Fatalf("want one request, got %+v", ct.reqs)
	}
	q, _ := url.ParseQuery(ct.reqs[0].Query)
	if q.Get("filter[from]") == "" || q.Get("filter[to]") == "" {
		t.Fatalf("the default window must be sent explicitly, got query %q", ct.reqs[0].Query)
	}
	if q.Has("filter[query]") {
		t.Fatalf("the default query * must not be sent as a filter, got %q", ct.reqs[0].Query)
	}
}

// metrics submit: the v2 intake takes {"timestamp","value"} point objects
// with a real POSIX timestamp and type 3 (gauge) — not v1 [[0, value]] tuples.
func TestMetricsSubmitBody(t *testing.T) {
	body := metricsSubmitBody("custom.gauge", 42.5, []string{"env:prod", "service:web"}, 1700000000)
	got, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"series":[{"metric":"custom.gauge","points":[{"timestamp":1700000000,"value":42.5}],"tags":["env:prod","service:web"],"type":3}]}`
	if string(got) != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}

	// Without tags the key is omitted rather than sent as null.
	got, _ = json.Marshal(metricsSubmitBody("m", 0, nil, 1))
	if strings.Contains(string(got), "tags") {
		t.Fatalf("tags must be omitted when empty: %s", got)
	}
}

func TestMetricsSubmitEndToEnd(t *testing.T) {
	ct := &captureTransport{}
	if _, err := runCLI(t, ct, "metrics", "submit", "--metric", "custom.gauge", "--value", "42", "--tags", "env:prod", "--yes"); err != nil {
		t.Fatal(err)
	}
	if len(ct.reqs) != 1 || ct.reqs[0].Method != "POST" || ct.reqs[0].Path != "/api/v2/series" {
		t.Fatalf("want one POST /api/v2/series, got %+v", ct.reqs)
	}
	var payload struct {
		Series []struct {
			Metric string   `json:"metric"`
			Type   int      `json:"type"`
			Tags   []string `json:"tags"`
			Points []struct {
				Timestamp int64   `json:"timestamp"`
				Value     float64 `json:"value"`
			} `json:"points"`
		} `json:"series"`
	}
	if err := json.Unmarshal([]byte(ct.reqs[0].Body), &payload); err != nil {
		t.Fatalf("body is not the v2 series shape: %v\n%s", err, ct.reqs[0].Body)
	}
	if len(payload.Series) != 1 || len(payload.Series[0].Points) != 1 {
		t.Fatalf("want one series with one point: %s", ct.reqs[0].Body)
	}
	s := payload.Series[0]
	if s.Metric != "custom.gauge" || s.Type != 3 || s.Points[0].Value != 42 || len(s.Tags) != 1 || s.Tags[0] != "env:prod" {
		t.Fatalf("unexpected series: %+v", s)
	}
	// The API rejects points more than an hour old: the timestamp must be now.
	if s.Points[0].Timestamp < 1700000000 {
		t.Fatalf("timestamp must be the current time, got %d", s.Points[0].Timestamp)
	}

	// Without --yes nothing is sent.
	ct = &captureTransport{}
	_, err := runCLI(t, ct, "metrics", "submit", "--metric", "custom.gauge", "--value", "42")
	if err == nil || !strings.Contains(err.Error(), "requires confirmation") || len(ct.reqs) != 0 {
		t.Fatalf("want a confirmation refusal and no request, got err=%v reqs=%+v", err, ct.reqs)
	}
}

// metrics context must not report success with an empty result when the
// lookups fail (wrong metric name, missing scope).
func TestMetricsContextErrors(t *testing.T) {
	notFound := func(match string) func(r *http.Request) (int, string) {
		return func(r *http.Request) (int, string) {
			if strings.Contains(r.URL.Path, match) {
				return 404, `{"errors":["metric not found"]}`
			}
			return 200, `{"data":{"id":"m"}}`
		}
	}

	t.Run("tags lookup fails and nothing else was asked", func(t *testing.T) {
		ct := &captureTransport{respond: notFound("/all-tags")}
		_, err := runCLI(t, ct, "metrics", "context", "nope.metric")
		if err == nil || !strings.Contains(err.Error(), "metric not found") {
			t.Fatalf("want the API error, got %v", err)
		}
	})
	t.Run("both lookups fail", func(t *testing.T) {
		ct := &captureTransport{respond: notFound("/api/v2/metrics/")}
		_, err := runCLI(t, ct, "metrics", "context", "nope.metric", "--include-assets")
		if err == nil || !strings.Contains(err.Error(), "metric not found") {
			t.Fatalf("want the API error, got %v", err)
		}
		if len(ct.reqs) != 2 {
			t.Fatalf("both lookups must be attempted, got %+v", ct.reqs)
		}
	})
	t.Run("one lookup fails: partial result, no error", func(t *testing.T) {
		ct := &captureTransport{respond: notFound("/assets")}
		if _, err := runCLI(t, ct, "metrics", "context", "some.metric", "--include-assets"); err != nil {
			t.Fatalf("a partial result is not an error, got %v", err)
		}
	})
	t.Run("success", func(t *testing.T) {
		ct := &captureTransport{}
		if _, err := runCLI(t, ct, "metrics", "context", "some.metric", "--include-assets"); err != nil {
			t.Fatal(err)
		}
	})
}

// User-supplied path segments are escaped: an ID can never change the
// endpoint being called or smuggle a query string.
func TestPathSegmentsAreEscaped(t *testing.T) {
	const hostile = "1/../../v2/users?x=y#z"
	const escaped = "1%2F..%2F..%2Fv2%2Fusers%3Fx=y%23z"
	cases := []struct {
		args     []string
		wantPath string // escaped path as sent on the wire
	}{
		{[]string{"monitors", "get", hostile}, "/api/v1/monitor/" + escaped},
		{[]string{"monitors", "mute", hostile, "--yes"}, "/api/v1/monitor/" + escaped + "/mute"},
		{[]string{"monitors", "unmute", hostile}, "/api/v1/monitor/" + escaped + "/unmute"},
		{[]string{"monitors", "delete", hostile, "--yes"}, "/api/v1/monitor/" + escaped},
		{[]string{"dashboards", "get", hostile}, "/api/v1/dashboard/" + escaped},
		{[]string{"notebooks", "get", hostile}, "/api/v1/notebooks/" + escaped},
		{[]string{"notebooks", "delete", hostile, "--yes"}, "/api/v1/notebooks/" + escaped},
		{[]string{"slos", "get", hostile}, "/api/v1/slo/" + escaped},
		{[]string{"synthetics", "get", hostile}, "/api/v1/synthetics/tests/" + escaped},
		{[]string{"tags", "hosts", hostile}, "/api/v1/tags/hosts/" + escaped},
		{[]string{"users", "get", hostile}, "/api/v2/users/" + escaped},
		{[]string{"cases", "get", hostile}, "/api/v2/cases/" + escaped},
		{[]string{"downtimes", "get", hostile}, "/api/v2/downtime/" + escaped},
		{[]string{"downtimes", "cancel", hostile, "--yes"}, "/api/v2/downtime/" + escaped},
		{[]string{"metrics", "metadata", hostile}, "/api/v1/metrics/" + escaped},
		{[]string{"service-catalog", "get", hostile}, "/api/v2/services/definitions/" + escaped},
		{[]string{"error-tracking", "issues", "get", hostile}, "/api/v2/error-tracking/issues/" + escaped},
		{[]string{"error-tracking", "issues", "set-state", hostile, "--state", "RESOLVED", "--yes"}, "/api/v2/error-tracking/issues/" + escaped + "/state"},
		{[]string{"logs", "metrics", "delete", hostile, "--yes"}, "/api/v2/logs/config/metrics/" + escaped},
		{[]string{"logs", "archives", "delete", hostile, "--yes"}, "/api/v2/logs/config/archives/" + escaped},
		{[]string{"rum", "metrics", "delete", hostile, "--yes"}, "/api/v2/rum/config/metrics/" + escaped},
		{[]string{"rum", "retention-filters", "list", "--app", hostile}, "/api/v2/rum/applications/" + escaped + "/retention_filters"},
		{[]string{"metrics", "tag-rules", "delete", hostile, "--yes"}, "/api/v2/metrics/tag-indexing-rules/" + escaped},
		{[]string{"on-call", "responders", "--schedule", hostile}, "/api/v2/on-call/schedules/" + escaped + "/responders"},
		{[]string{"traces", "waterfall", hostile}, "/api/v2/trace/" + escaped},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.args[:len(tc.args)-1], " "), func(t *testing.T) {
			ct := &captureTransport{}
			_, _ = runCLI(t, ct, tc.args...) // the canned response need not decode; only the request matters
			if len(ct.reqs) == 0 {
				t.Fatal("no request was sent")
			}
			got := ct.reqs[0]
			if got.EscapedPath != tc.wantPath {
				t.Errorf("escaped path = %s\n            want %s", got.EscapedPath, tc.wantPath)
			}
			if strings.Contains(got.Query, "x=y") {
				t.Errorf("the path argument leaked into the query string: %q", got.Query)
			}
		})
	}
}

// Ordinary IDs and names are unchanged by escaping.
func TestPathEscapingLeavesNormalIDsAlone(t *testing.T) {
	for _, id := range []string{"12345678", "abc-def-ghi", "3653d3c6-0c75-11ea-ad28-fb5701eabc7d", "system.cpu.user", "web-app1", "my_metric.count"} {
		if got := url.PathEscape(id); got != id {
			t.Errorf("PathEscape(%q) = %q; a normal id must pass through unchanged", id, got)
		}
	}
}
