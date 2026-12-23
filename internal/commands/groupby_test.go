package commands

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/nicolasacchi/ddx/internal/client"
)

func assertValidationError(t *testing.T, err error, want string) {
	t.Helper()
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) || apiErr.ExitCode() != 3 {
		t.Fatalf("want an exit-3 validation error, got %v", err)
	}
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("error %q does not contain %q", err, want)
	}
}

func TestSplitGroupBy(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{"none", nil, nil},
		{"empty value means no grouping", []string{""}, nil},
		{"one", []string{"service"}, []string{"service"}},
		{"comma list", []string{"service, status"}, []string{"service", "status"}},
		{"repeated and mixed", []string{"a,b", "c"}, []string{"a", "b", "c"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := splitGroupBy(tc.in)
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, %v; want %v", got, err, tc.want)
			}
		})
	}
	_, err := splitGroupBy([]string{"service,"})
	assertValidationError(t, err, "empty field")
}

func TestAggregateGroupByLimit(t *testing.T) {
	cases := []struct {
		name      string
		facets    int
		limit     int
		explicit  bool
		wantLimit int
		wantNote  bool
	}{
		{"one facet keeps any limit", 1, 20000, true, 20000, false},
		{"one facet keeps 0", 1, 0, true, 0, false},
		{"two facets at the ceiling", 2, 100, true, 100, false},
		{"default limit fits two facets", 2, 50, false, 50, false},
		{"default limit is lowered for three", 3, 50, false, 21, true},
		{"0 becomes the largest that fits", 2, 0, true, 100, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, note, err := aggregateGroupBy(make([]string, tc.facets), tc.limit, tc.explicit, nameSort("asc"))
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != tc.facets || got[0]["limit"] != tc.wantLimit || (note != "") != tc.wantNote {
				t.Fatalf("got %v, note %q; want limit %d, note %v", got, note, tc.wantLimit, tc.wantNote)
			}
		})
	}
	_, _, err := aggregateGroupBy([]string{"a", "b"}, 101, true, nameSort("asc"))
	assertValidationError(t, err, "use --limit 100 or lower")
}

func TestUnsupportedArgumentsExit3WithoutARequest(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"extra-fields", []string{"logs", "search", "--extra-fields", "http*"}, "--extra-fields is not supported"},
		{"patterns", []string{"logs", "search", "--patterns"}, "--patterns is not supported"},
		{"extra-columns", []string{"logs", "sql", "SELECT COUNT(*) FROM logs", "--extra-columns", "[]"}, "--extra-columns is not supported"},
		{"logs sort", []string{"logs", "aggregate", "--group-by", "a", "--sort", "count"}, `invalid --sort "count"`},
		{"rum sort", []string{"rum", "aggregate", "--sort", ""}, `invalid --sort ""`},
		{"sql two order keys", []string{"logs", "sql", "SELECT a, COUNT(*) FROM logs GROUP BY a ORDER BY COUNT(*) DESC, a LIMIT 3"}, "ORDER BY takes one key"},
		{"sql unknown order key", []string{"logs", "sql", "SELECT a, COUNT(*) FROM logs GROUP BY a ORDER BY nope"}, `cannot ORDER BY "nope"`},
		{"sql NULLS LAST and LIMIT", []string{"logs", "sql", "SELECT a, COUNT(*) FROM logs GROUP BY a ORDER BY COUNT(*) NULLS LAST LIMIT 100"}, `unexpected "NULLS"`},
		{"sql position out of range", []string{"logs", "sql", "SELECT a, COUNT(*) FROM logs GROUP BY a ORDER BY 9"}, "ORDER BY position 9"},
		{"logs limit too high", []string{"logs", "aggregate", "--group-by", "a,b", "--limit", "500"}, "--limit 500 is too high"},
		{"rum limit too high", []string{"rum", "aggregate", "--group-by", "a", "--group-by", "b", "--limit", "500"}, "--limit 500 is too high"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ct := &captureTransport{}
			_, err := runCLI(t, ct, tc.args...)
			assertValidationError(t, err, tc.want)
			if len(ct.reqs) != 0 {
				t.Fatalf("a request was sent: %+v", ct.reqs)
			}
		})
	}
}

func TestPaParseGroupBysCommaList(t *testing.T) {
	got, err := paParseGroupBys([]string{"@view.name:50,@type", "@os.name"})
	want := []paGroup{{"@view.name", 50}, {"@type", paDefaultGroupLim}, {"@os.name", paDefaultGroupLim}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, %v; want %v", got, err, want)
	}
	if _, err := paParseGroupBys([]string{""}); err == nil {
		t.Fatal("an empty facet must fail")
	}
}

func TestGroupHostsBySeveralFields(t *testing.T) {
	hosts := []map[string]any{
		{"os": "linux", "kind": "a"},
		{"os": "linux", "kind": "a"},
		{"os": "linux"},
	}
	if got, want := groupHostsBy(hosts, []string{"os"}), map[string]int{"linux": 3}; !reflect.DeepEqual(got, want) {
		t.Errorf("one field: got %v, want %v", got, want)
	}
	if got, want := groupHostsBy(hosts, []string{"os", "kind"}), map[string]int{"linux,a": 2, "linux,unknown": 1}; !reflect.DeepEqual(got, want) {
		t.Errorf("two fields: got %v, want %v", got, want)
	}
}

func TestLogsSQLGroupSort(t *testing.T) {
	const (
		byCount = `"sort":{"aggregation":"count","order":"desc","type":"measure"}`
		byAvg   = `"sort":{"aggregation":"avg","metric":"@d","order":"desc","type":"measure"}`
	)
	cases := []struct {
		name, sql string
		want      []string // one sort per GROUP BY facet
	}{
		{"no ORDER BY: first aggregate", "SELECT a, AVG(@d), COUNT(*) FROM logs GROUP BY a", []string{byAvg}},
		{"second aggregate", "SELECT a, COUNT(*), AVG(@d) FROM logs GROUP BY a ORDER BY AVG(@d) DESC", []string{byAvg}},
		{"every facet by the aggregate", "SELECT a, b, COUNT(*) FROM logs GROUP BY a, b ORDER BY COUNT(*)", []string{byCount, byCount}},
		{"ascending", "SELECT a, COUNT(*) FROM logs GROUP BY a ORDER BY COUNT(*) ASC", []string{`"sort":{"aggregation":"count","order":"asc","type":"measure"}`}},
		{"alias", "SELECT a, COUNT(*), AVG(@d) AS mean FROM logs GROUP BY a ORDER BY mean", []string{byAvg}},
		{"alias in another case", "SELECT a, COUNT(*), AVG(@d) AS Mean FROM logs GROUP BY a ORDER BY mean", []string{byAvg}},
		{"alias named like a function", "SELECT a, AVG(@d), COUNT(*) AS count FROM logs GROUP BY a ORDER BY count", []string{byCount}},
		{"position", "SELECT a, COUNT(*), AVG(@d) FROM logs GROUP BY a ORDER BY 3", []string{byAvg}},
		{"facet by name, the other by value", "SELECT a, b, COUNT(*) FROM logs GROUP BY a, b ORDER BY b ASC", []string{byCount, `"sort":{"order":"asc","type":"alphabetical"}`}},
		{"time bucket", "SELECT a, DATE_TRUNC('hour', timestamp) AS h, COUNT(*) FROM logs GROUP BY a, DATE_TRUNC('hour', timestamp) ORDER BY h", []string{byCount}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ct := &captureTransport{}
			if _, err := runCLI(t, ct, "logs", "sql", tc.sql); err != nil {
				t.Fatal(err)
			}
			if len(ct.reqs) != 1 {
				t.Fatalf("want 1 request, got %+v", ct.reqs)
			}
			got := regexp.MustCompile(`"sort":\{[^}]*\}`).FindAllString(ct.reqs[0].Body, -1)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestApmSortsByCount(t *testing.T) {
	const want = `"group_by":[{"facet":"resource_name","limit":3,"sort":{"aggregation":"count","order":"desc","type":"measure"}}]`
	for _, sub := range []string{"endpoints", "errors", "stats"} {
		t.Run(sub, func(t *testing.T) {
			ct := &captureTransport{}
			if _, err := runCLI(t, ct, "apm", sub, "--service", "web", "--limit", "3"); err != nil {
				t.Fatal(err)
			}
			if len(ct.reqs) != 1 || !strings.Contains(ct.reqs[0].Body, want) {
				t.Fatalf("got %+v, want one request with %s", ct.reqs, want)
			}
		})
	}
}

func TestAggregatesNoteGroupsAtLimit(t *testing.T) {
	const (
		two    = `{"data":{"buckets":[{"by":{"a":"x"},"computes":{"c0":2}},{"by":{"a":"y"},"computes":{"c0":1}}]}}`
		nested = `{"data":{"buckets":[{"by":{"a":"x","b":"1"}},{"by":{"a":"x","b":"2"}},{"by":{"a":"y","b":"1"}}]}}`
		spans  = `{"data":[{"attributes":{"by":{"resource_name":"r1"}}},{"attributes":{"by":{"resource_name":"r2"}}}]}`
		total  = `{"data":{"buckets":[{"by":{},"computes":{"c0":2}}]}}`
	)
	ten := `{"data":{"buckets":[` + strings.TrimSuffix(strings.Repeat(`{"by":{"a":"N"}},`, 10), ",") + `]}}`
	for _, v := range strings.Split("0123456789", "") {
		ten = strings.Replace(ten, "N", v, 1)
	}
	cases := []struct {
		name, body string
		args       []string
		want       string // the note's end, "" for none
	}{
		{"logs", two, []string{"logs", "aggregate", "--group-by", "a", "--limit", "2"}, "a reached --limit 2"},
		{"logs under the limit", two, []string{"logs", "aggregate", "--group-by", "a", "--limit", "3"}, ""},
		{"logs all groups", two, []string{"logs", "aggregate", "--group-by", "a", "--limit", "0"}, ""},
		{"logs quiet", two, []string{"logs", "aggregate", "--group-by", "a", "--limit", "2", "--quiet"}, ""},
		{"logs without groups", total, []string{"logs", "aggregate", "--limit", "1"}, ""},
		{"rum", two, []string{"rum", "aggregate", "--group-by", "a", "--limit", "2"}, "a reached --limit 2"},
		{"rum two fields", nested, []string{"rum", "aggregate", "--group-by", "a,b", "--limit", "2"}, "a, b reached --limit 2"},
		{"the limit counts per outer value", nested, []string{"rum", "aggregate", "--group-by", "a,b", "--limit", "3"}, ""},
		{"apm endpoints", spans, []string{"apm", "endpoints", "--service", "web", "--limit", "2"}, "resource_name reached --limit 2"},
		{"apm errors", spans, []string{"apm", "errors", "--service", "web", "--limit", "2"}, "resource_name reached --limit 2"},
		{"apm stats", spans, []string{"apm", "stats", "--service", "web", "--limit", "2"}, "resource_name reached --limit 2"},
		{"sql", two, []string{"logs", "sql", "SELECT a, COUNT(*) FROM logs GROUP BY a LIMIT 2"}, "a reached LIMIT 2"},
		{"sql under the default limit", two, []string{"logs", "sql", "SELECT a, COUNT(*) FROM logs GROUP BY a"}, ""},
		{"sql at the default limit", ten, []string{"logs", "sql", "SELECT a, COUNT(*) FROM logs GROUP BY a"}, "a reached LIMIT 10"},
		{"sql groups dropped by HAVING count", two, []string{"logs", "sql", "SELECT a, COUNT(*) FROM logs GROUP BY a HAVING COUNT(*) > 1 LIMIT 2"}, "a reached LIMIT 2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "stderr")
			f, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			old := os.Stderr
			os.Stderr = f
			stdout, err := runCLIStdout(t, &captureTransport{body: tc.body}, tc.args...)
			os.Stderr = old
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			want := ""
			if tc.want != "" {
				want = "note: more groups may exist: " + tc.want + "\n"
			}
			if tc.args[1] == "endpoints" { // always adds its own note: TestApmEndpointsNotes
				want += "note: counts and latency cover indexed spans only, a sample of the traffic: see --help for the real number of requests\n"
			}
			if string(got) != want {
				t.Errorf("stderr %q, want %q", got, want)
			}
			if strings.Contains(stdout, "note:") {
				t.Errorf("the note is on stdout: %s", stdout)
			}
		})
	}
}
