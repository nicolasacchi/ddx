package commands

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMetricNamesOfQuery(t *testing.T) {
	for q, want := range map[string][]string{
		"avg:system.cpu.user{*}":                                    {"system.cpu.user"},
		"system.cpu.user{*}":                                        {"system.cpu.user"},
		"p95:app.request{env:prod} by {host}.rollup(max, 60)":       {"app.request"},
		"sum:app.hits{a:b}by{host}.as_count()":                      {"app.hits"},
		"count(v: v<=0.5):app.request{*}":                           {"app.request"},
		"sum:app.errors{*}/sum:app.hits{*}":                         {"app.errors", "app.hits"},
		"sum:app.hits{*}-app.errors{*}":                             {"app.hits", "app.errors"},
		`top(avg:app.request{x:1,y:2} by {host}, 5, "mean","desc")`: {"app.request"},
		"avg:app.hits{*} / avg:app.hits{env:prod}":                  {"app.hits"},
		"not a query": nil,
	} {
		if got := metricNamesOfQuery(q); !slices.Equal(got, want) {
			t.Errorf("%s: got %v, want %v", q, got, want)
		}
	}
}

const emptyTimeseries = `{"data":{"id":"0","type":"timeseries_response","attributes":{"series":[],"times":[],"values":[]}}}`

// metricsBackend serves the timeseries body and the metadata of the metrics in
// known; every other metric is a 404, as the API answers.
func metricsBackend(timeseries string, known ...string) *captureTransport {
	return &captureTransport{respond: func(r *http.Request) (int, string) {
		name, isMeta := strings.CutPrefix(r.URL.Path, "/api/v1/metrics/")
		if !isMeta {
			return 200, timeseries
		}
		if slices.Contains(known, name) {
			return 200, `{"type":"gauge","unit":null}`
		}
		return 404, `{"errors":["` + name + ` not found"]}`
	}}
}

func TestMetricsQueryEmptyResult(t *testing.T) {
	const (
		firstOnly = `{"data":{"attributes":{"series":[{"group_tags":[],"query_index":0}],"times":[1,2],"values":[[1.5,null]]}}}`
		allNull   = `{"data":{"attributes":{"series":[{"group_tags":[],"query_index":0}],"times":[1,2],"values":[[null,null]]}}}`
		missingB  = `warning: Datadog has no metric named "app.b"`
		existsA   = `note: no data for "app.a"`
	)
	for _, tc := range []struct {
		name       string
		timeseries string
		args       []string
		lookups    int
		want, not  []string
	}{
		{"unknown metric", emptyTimeseries, []string{"--queries", "avg:app.b{*}"}, 1, []string{missingB}, []string{existsA}},
		{"unknown metric, --metric", emptyTimeseries, []string{"--metric", "app.b"}, 1, []string{missingB}, nil},
		{"unknown metric, --quiet", emptyTimeseries, []string{"--queries", "avg:app.b{*}", "-q"}, 1, []string{missingB}, nil},
		{"known metric without data", emptyTimeseries, []string{"--queries", "avg:app.a{env:x}"}, 1, []string{existsA}, []string{"warning"}},
		{"known metric, --quiet", emptyTimeseries, []string{"--queries", "avg:app.a{env:x}", "-q"}, 1, nil, []string{"note", "warning"}},
		{"only null values", allNull, []string{"--queries", "avg:app.b{*}"}, 1, []string{missingB}, nil},
		{"data", firstOnly, []string{"--queries", "avg:app.a{*}"}, 0, nil, []string{"note", "warning"}},
		{"one of two queries", firstOnly, []string{"--queries", "avg:app.a{*},avg:app.b{*}"}, 1, []string{missingB}, []string{"app.a"}},
		{"each metric once", emptyTimeseries, []string{"--queries", "avg:app.a{*},avg:app.b{*},max:app.b{*}"}, 2, []string{missingB, existsA}, nil},
		{"empty formula", emptyTimeseries, []string{"--queries", "avg:app.a{*},avg:app.b{*},avg:app.c{*}", "--formulas", "query0 / query1"}, 2,
			[]string{missingB, existsA}, []string{"app.c"}},
		{"one of two formulas", firstOnly, []string{"--queries", "avg:app.a{*},avg:app.b{*}", "--formulas", "query0,abs(query1)"}, 1, []string{missingB}, []string{"app.a"}},
		{"cloud cost", emptyTimeseries, []string{"--queries", "sum:cost.b{*}", "--cloud-cost"}, 0, nil, []string{"note:", "Datadog has no metric"}},
		{"summary", emptyTimeseries, []string{"--queries", "avg:app.b{*}", "--summary"}, 1, []string{missingB}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ct := metricsBackend(tc.timeseries, "app.a", "app.c")
			_, stderr, err := runCLIStreams(t, ct, append([]string{"metrics", "query"}, tc.args...)...)
			if err != nil {
				t.Fatalf("an empty result is not a failure: %v", err)
			}
			lookups, posted := 0, false
			for _, r := range ct.reqs {
				posted = posted || r.Method == "POST"
				if posted && strings.HasPrefix(r.Path, "/api/v1/metrics/") {
					lookups++
				}
			}
			if lookups != tc.lookups {
				t.Errorf("%d metadata lookups after the query, want %d", lookups, tc.lookups)
			}
			for _, s := range tc.want {
				if strings.Count(stderr, s) != 1 {
					t.Errorf("want %q once in stderr, got %q", s, stderr)
				}
			}
			for _, s := range tc.not {
				if strings.Contains(stderr, s) {
					t.Errorf("%q must not be in stderr: %q", s, stderr)
				}
			}
		})
	}
}

// The lookup is an extra: when it fails or hangs the query still succeeds,
// prints the same document and claims nothing about the metric.
func TestMetricsQueryEmptyResultLookupFails(t *testing.T) {
	orig := emptyMetricLookupTimeout
	emptyMetricLookupTimeout = 50 * time.Millisecond
	t.Cleanup(func() { emptyMetricLookupTimeout = orig })
	for _, status := range []int{403, 429, 503} {
		ct := &captureTransport{respond: func(r *http.Request) (int, string) {
			if r.Method == "POST" {
				return 200, emptyTimeseries
			}
			return status, `{"errors":["no"]}`
		}}
		start := time.Now()
		stdout, stderr, err := runCLIStreams(t, ct, "metrics", "query", "--queries", "avg:app.b{*},avg:app.c{*}")
		if err != nil {
			t.Fatalf("%d: %v", status, err)
		}
		if stderr != "" || !strings.Contains(stdout, `"series": []`) {
			t.Errorf("%d: stdout %q stderr %q", status, stdout, stderr)
		}
		if d := time.Since(start); d > 900*time.Millisecond {
			t.Errorf("%d: the lookup held the result for %s", status, d)
		}
	}
}

// A scalar query answers [] or null for a metric that does not exist.
func TestMetricsScalarEmptyResult(t *testing.T) {
	column := func(name, values string) string {
		return `{"type":"number","name":"` + name + `","values":[` + values + `]}`
	}
	const (
		missingB = `warning: Datadog has no metric named "app.b"`
		existsA  = `note: no data for "app.a"`
	)
	for _, tc := range []struct {
		name    string
		columns string
		args    []string
		lookups int
		want    []string
		not     []string
	}{
		{"unknown metric", "", []string{"--queries", "avg:app.b{*}"}, 1, []string{missingB}, nil},
		{"unknown metric, --quiet", "", []string{"--queries", "avg:app.b{*}", "-q"}, 1, []string{missingB}, nil},
		{"known metric without data", "", []string{"--queries", "avg:app.a{env:x}"}, 1, []string{existsA}, []string{"warning"}},
		{"known metric, --quiet", "", []string{"--queries", "avg:app.a{env:x}", "-q"}, 1, nil, []string{"note", "warning"}},
		{"only null values", column("query0", "null,null"), []string{"--queries", "avg:app.b{*}"}, 1, []string{missingB}, nil},
		{"data", column("query0", "null,1"), []string{"--queries", "avg:app.b{*}"}, 0, nil, []string{"note", "warning"}},
		{"zero is data", column("query0", "0"), []string{"--queries", "avg:app.b{*}"}, 0, nil, []string{"note", "warning"}},
		{"one of two queries", column("query0", "1") + "," + column("query1", "null"), []string{"--queries", "avg:app.a{*},avg:app.b{*}"}, 1, []string{missingB}, []string{"app.a"}},
		{"formula", column("query0 / query1", "null"), []string{"--queries", "avg:app.a{*},avg:app.b{*},avg:app.c{*}", "--formulas", "query0 / query1"}, 2, []string{missingB, existsA}, []string{"app.c"}},
		{"formula with data", column("query0 / query1", "2"), []string{"--queries", "avg:app.a{*},avg:app.b{*}", "--formulas", "query0 / query1"}, 0, nil, []string{"note", "warning"}},
		{"a column with another name", column("query0/query1", "2"), []string{"--queries", "avg:app.a{*},avg:app.b{*}", "--formulas", "query0 / query1"}, 0, nil, []string{"note", "warning"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ct := metricsBackend(`{"data":{"attributes":{"columns":[`+tc.columns+`]}}}`, "app.a", "app.c")
			stdout, stderr, err := runCLIStreams(t, ct, append([]string{"metrics", "scalar"}, tc.args...)...)
			if err != nil {
				t.Fatalf("an empty result is not a failure: %v", err)
			}
			jsonRows(t, stdout)
			lookups := 0
			for _, r := range ct.reqs {
				if strings.HasPrefix(r.Path, "/api/v1/metrics/") {
					lookups++
				}
			}
			if lookups != tc.lookups {
				t.Errorf("%d metadata lookups, want %d", lookups, tc.lookups)
			}
			for _, s := range tc.want {
				if strings.Count(stderr, s) != 1 {
					t.Errorf("want %q once in stderr, got %q", s, stderr)
				}
			}
			for _, s := range tc.not {
				if strings.Contains(stderr, s) {
					t.Errorf("%q must not be in stderr: %q", s, stderr)
				}
			}
		})
	}
}
