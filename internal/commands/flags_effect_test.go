package commands

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/nicolasacchi/ddx/internal/client"
)

// The --summary of a series with gaps: a null is a missing point, not a zero.
func TestMetricsSummarySkipsMissingPoints(t *testing.T) {
	ct := &captureTransport{body: `{"data":{"attributes":{
		"times":[1700000000000,1700000060000,1700000120000],
		"series":[{"query_index":0,"group_tags":["env:a"]},{"query_index":0,"group_tags":["env:b"]},{"query_index":0,"group_tags":["env:c"]}],
		"values":[[10,null,20],[null,null,null],[null,-3,0]]}}}`}
	stdout, _, err := runCLIStreams(t, ct, "metrics", "query", "--queries", "avg:a.b{*} by {env}", "--summary")
	if err != nil {
		t.Fatal(err)
	}
	rows := jsonRows(t, stdout)
	if len(rows) != 2 {
		t.Fatalf("a series without points must be left out: %v", rows)
	}
	for i, want := range []map[string]float64{{"min": 10, "max": 20, "avg": 15}, {"min": -3, "max": 0, "avg": -1.5}} {
		overall := rows[i]["overall"].(map[string]any)
		for k, v := range want {
			if overall[k] != v {
				t.Errorf("series %d: %s = %v, want %v", i, k, overall[k], v)
			}
		}
		if rows[i]["points"] != float64(2) || len(rows[i]["buckets"].([]any)) != 2 {
			t.Errorf("series %d: want 2 points and 2 buckets, got %v", i, rows[i])
		}
	}
	last := rows[0]["buckets"].([]any)[1].(map[string]any)
	if last["value"] != float64(20) || last["time"] != "2023-11-14T22:15:20Z" {
		t.Errorf("the second bucket lost its own time: %v", last)
	}
}

// 2,500 hosts are three pages.
func TestHostsQueryCountsEveryHost(t *testing.T) {
	hosts := func(total int) *captureTransport {
		return &captureTransport{respond: func(r *http.Request) (int, string) {
			start, _ := strconv.Atoi(r.URL.Query().Get("start"))
			n := max(min(2500-start, 1000), 0)
			return 200, `{"host_list":` + numbered(n, `{"name":"h%d","os":"l"}`) + `,"total_matching":` + strconv.Itoa(total) + `}`
		}}
	}
	ct := hosts(2500)
	stdout, stderr, err := runCLIStreams(t, ct, "hosts", "query", "--group-by", "os")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(strings.Fields(stdout), "") != `{"l":2500}` || stderr != "" {
		t.Errorf("stdout %s, stderr %q", stdout, stderr)
	}
	if q := ct.reqs[2].Query; !strings.Contains(q, "sort_field=name") {
		t.Errorf("pages need a stable order: %s", q)
	}
	if _, stderr, _ = runCLIStreams(t, hosts(2600), "hosts", "query", "--group-by", "os", "--quiet"); !strings.Contains(stderr, "INCOMPLETE: read 2500 of 2600") {
		t.Errorf("missing hosts not reported: %q", stderr)
	}
}

// Without a sort the API follows the CPU load, which moves between two pages.
func TestHostPagesHaveAFixedOrder(t *testing.T) {
	for _, line := range []string{"hosts query", "hosts query --group-by os --sort -cpu", "hosts list --all", "hosts list --limit 0"} {
		ct := &captureTransport{body: `{"host_list":[]}`}
		if _, err := runCLI(t, ct, strings.Fields(line)...); err != nil {
			t.Fatal(err)
		}
		if q := ct.reqs[0].Query; !strings.Contains(q, "sort_dir=asc&sort_field=name") {
			t.Errorf("%s sent %s", line, q)
		}
	}
}

func TestHostsQuerySort(t *testing.T) {
	for sort, want := range map[string]string{"name": "sort_dir=asc&sort_field=name", "-cpu": "sort_dir=desc&sort_field=cpu"} {
		ct := &captureTransport{body: `{"host_list":[]}`}
		if _, err := runCLI(t, ct, "hosts", "query", "--sort", sort); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(ct.reqs[0].Query, want) {
			t.Errorf("--sort %s sent %s", sort, ct.reqs[0].Query)
		}
	}
	wantRefused(t, "hosts", "query", "--sort", "color")
}

func TestDashboardsSearchSort(t *testing.T) {
	body := `{"dashboards":[{"id":"1","title":"b","modified_at":"2026-01-02T00:00:00Z"},{"id":"2","title":"A","modified_at":"2026-01-03T00:00:00Z"},{"id":"3","title":"c","modified_at":"2026-01-01T00:00:00Z"}]}`
	for sort, want := range map[string]string{"": "1 2 3", "title": "2 1 3", "-title": "3 1 2", "-modified_at": "2 1 3"} {
		stdout, err := runCLIStdout(t, &captureTransport{body: body}, "dashboards", "search", "--sort", sort)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(listedIDs(t, stdout), " "); got != want {
			t.Errorf("--sort %q: %s, want %s", sort, got, want)
		}
	}
	wantRefused(t, "dashboards", "search", "--sort", "-popularity")
}

func TestMetricsContextIncludeTags(t *testing.T) {
	for flag, want := range map[string]bool{"--include-tags": false, "--include-tags=false": true} {
		ct := &captureTransport{body: `{"data":{}}`}
		if _, err := runCLI(t, ct, "metrics", "context", "a.b", flag); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(ct.reqs[0].Query, "include_tag_values"); got != want {
			t.Errorf("%s sent %s", flag, ct.reqs[0].Query)
		}
	}
}

// wantRefused runs a command that must stop with exit code 3 before a request.
func wantRefused(t *testing.T, args ...string) {
	t.Helper()
	ct := &captureTransport{}
	_, err := runCLI(t, ct, args...)
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) || apiErr.ExitCode() != 3 || apiErr.Hint == "" || len(ct.reqs) != 0 {
		t.Errorf("%v: want a validation error with a hint and no request, got %v after %d requests", args, err, len(ct.reqs))
	}
}

func TestFlagsWithoutEffectAreRefused(t *testing.T) {
	for _, line := range []string{
		"incidents get 1 --timeline-from 1h",
		"incidents get 1 --timeline-to now",
		"dashboards search --include-vars",
		"metrics query --metric a.b --raw",
		"services list --detailed",
	} {
		wantRefused(t, strings.Fields(line)...)
	}
}

// Every flag variable is read somewhere: besides its declaration and its
// registration it must appear in the code, unless the flag is refused.
func TestNoFlagIsIgnored(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var code strings.Builder
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		code.Write(b)
	}
	flag := regexp.MustCompile(`VarP?\(&(\w+), "([\w-]+)".*`)
	found := flag.FindAllStringSubmatch(code.String(), -1)
	if len(found) < 100 {
		t.Fatalf("only %d flags found", len(found))
	}
	for _, m := range found {
		uses := len(regexp.MustCompile(`\b`+m[1]+`\b`).FindAllString(code.String(), -1))
		if uses <= 2 && !strings.Contains(strings.ToLower(m[0]), "not supported") {
			t.Errorf("--%s (%s) is never read", m[2], m[1])
		}
	}
}
