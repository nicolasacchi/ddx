package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/nicolasacchi/ddx/internal/client"
)

// Shapes of /api/v2/feature-flags, with invented data.
const (
	ffID    = "11111111-2222-4333-8444-555555555555"
	ffOnID  = "aaaaaaaa-0000-4000-8000-000000000001"
	ffOffID = "aaaaaaaa-0000-4000-8000-000000000002"

	ffVariants = `"variants":[
		{"id":"` + ffOnID + `","key":"green","name":"Green button","value":"true","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"},
		{"id":"` + ffOffID + `","key":"grey","name":"Grey button","value":"false","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}]`

	ffCommon = `"key":"button-colour","name":"Button colour","description":"Colour of the button","value_type":"BOOLEAN","distribution_channel":"ALL",
		"bucketing_mode":"DATADOG","archived_at":null,"created_at":"2026-01-01T00:00:00Z","created_by":"user-1","updated_at":"2026-01-05T10:00:00Z","last_updated_by":"user-2",
		"require_approval":false,"staleness_status":"ACTIVE","staleness_details":{"id":"s","staleness_status":"STALE","stale_reason":"NO_EVALUATIONS"},"tags":["team:shop"],` + ffVariants

	ffListItem = `{"id":"` + ffID + `","type":"feature-flags","attributes":{` + ffCommon + `,"feature_flag_environments":[
		{"environment_id":"e1","environment_name":"Staging","status":"DISABLED","is_production":false,"default_variant_id":"` + ffOffID + `","override_variant_id":null},
		{"environment_id":"e2","environment_name":"Production","status":"ENABLED","is_production":true,"default_variant_id":"` + ffOffID + `","override_variant_id":"` + ffOnID + `"}]}}`

	ffAllocation = `{"id":"a1","name":"Spain and France","key":"alloc-key-1","type":"FEATURE_GATE","status":"published","experiment_id":"exp-1","order_position":0,"environment_ids":["e2"],"guardrail_metrics":[],
		"targeting_rules":[
			{"id":"t1","conditions":[{"id":"c1","operator":"ONE_OF","attribute":"country","value":["ES","FR"]},{"id":"c2","operator":"GTE","attribute":"version","value":["2"]}]},
			{"id":"t2","conditions":[{"id":"c3","saved_filter_id":"filter-1"}]}],
		"variant_weights":[{"id":"w1","value":70,"variant_id":"` + ffOnID + `"},{"id":"w2","value":30,"variant_id":"` + ffOffID + `","variant":{"id":"` + ffOffID + `","key":"grey"}}],
		"exposure_schedule":{"id":"x","absolute_start_time":"2026-01-04T00:00:00Z","scheduled_start_time":null,"guardrail_triggered_action":null,
			"rollout_options":{"strategy":"NO_ROLLOUT","autostart":true},"rollout_steps":[{"id":"s1","order_position":0,"exposure_ratio":0.5,"interval_ms":null,"is_pause_record":false}]}}`

	ffStepsAllocation = `{"id":"a0","name":"Everyone else","key":"alloc-key-0","type":"FEATURE_GATE","status":"draft","experiment_id":null,"order_position":1,"targeting_rules":[],
		"variant_weights":[{"id":"w3","value":100,"variant_id":"` + ffOnID + `"}],
		"exposure_schedule":{"id":"y","absolute_start_time":null,"scheduled_start_time":"2026-02-01T00:00:00Z","rollout_options":{"strategy":"UNIFORM_INTERVALS"},
			"rollout_steps":[{"order_position":1,"exposure_ratio":1,"interval_ms":null,"is_pause_record":false},{"order_position":0,"exposure_ratio":0.1,"interval_ms":3600000,"is_pause_record":false}]}}`

	ffDetail = `{"data":{"id":"` + ffID + `","type":"feature-flags","attributes":{` + ffCommon + `,"feature_flag_environments":[
		{"environment_id":"e1","environment_name":"Staging","status":"DISABLED","is_production":false,"default_variant_id":"` + ffOffID + `","override_variant_id":null,"allocations":null},
		{"environment_id":"e2","environment_name":"Production","status":"ENABLED","is_production":true,"default_variant_id":"` + ffOffID + `","override_variant_id":null,
		 "allocations":[` + ffStepsAllocation + `,` + ffAllocation + `]}]}}}`
)

func ffEvent(property, description, extra string) string {
	return fmt.Sprintf(`{"id":"ev","type":"change-events","attributes":{"action":"updated","property":%q,"description":%q,"timestamp":"2026-01-05T10:00:01Z",
		"user_id":"user-2","version_number":4,"creation_source":"UI","environment":{"id":"e2","name":"Production","is_production":true},
		"feature_flag":{"id":"%s","key":"button-colour","name":"Button colour"}%s}}`, property, description, ffID, extra)
}

func ffPage(total int, items ...string) string {
	return fmt.Sprintf(`{"data":[%s],"meta":{"page":{"type":"offset_limit","total":%d}}}`, strings.Join(items, ","), total)
}

// ffBackend knows one flag, button-colour, and the given history events.
func ffBackend(events ...string) *captureTransport {
	return &captureTransport{respond: func(r *http.Request) (int, string) {
		switch r.URL.Path {
		case "/api/v2/feature-flags":
			if k := r.URL.Query().Get("key"); k != "" && k != "button-colour" {
				return 200, ffPage(0)
			}
			return 200, ffPage(1, ffListItem)
		case "/api/v2/feature-flags/" + ffID:
			return 200, ffDetail
		case "/api/v2/feature-flags/history":
			return 200, ffPage(len(events), events...)
		}
		return 404, `{"errors":[{"status":"404","title":"Not Found","detail":"feature flag not found"}]}`
	}}
}

// sameJSON compares a printed document with the wanted one.
func sameJSON(t *testing.T, got, want string) {
	t.Helper()
	norm := func(s string) string {
		var v any
		if err := json.Unmarshal([]byte(s), &v); err != nil {
			t.Fatalf("not JSON: %v\n%s", err, s)
		}
		b, _ := json.MarshalIndent(v, "", " ")
		return string(b)
	}
	if g, w := norm(got), norm(want); g != w {
		t.Errorf("got:\n%s\nwant:\n%s", g, w)
	}
}

func TestFlagsList(t *testing.T) {
	stdout, _, err := runCLIStreams(t, ffBackend(), "flags", "list")
	if err != nil {
		t.Fatal(err)
	}
	sameJSON(t, stdout, `[{
		"key":"button-colour","name":"Button colour","id":"`+ffID+`","type":"BOOLEAN","tags":["team:shop"],"staleness":"STALE",
		"variants":[{"key":"green","name":"Green button","value":"true"},{"key":"grey","name":"Grey button","value":"false"}],
		"environments":{"Production":"on","Staging":"off"},
		"overrides":{"Production":"green"},
		"updated_at":"2026-01-05T10:00:00Z","updated_by":"user-2"}]`)
}

func TestFlagsListRequests(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want url.Values
	}{
		{nil, url.Values{"is_archived": {"false"}, "page[limit]": {"50"}, "page[offset]": {"0"}}},
		{[]string{"--search", "colour", "--limit", "3"}, url.Values{"is_archived": {"false"}, "search": {"colour"}, "page[limit]": {"3"}, "page[offset]": {"0"}}},
		{[]string{"--query", "colour", "--include-archived"}, url.Values{"search": {"colour"}, "page[limit]": {"50"}, "page[offset]": {"0"}}},
	} {
		ct := ffBackend()
		if _, err := runCLI(t, ct, append([]string{"flags", "list"}, tc.args...)...); err != nil {
			t.Fatal(err)
		}
		if len(ct.reqs) != 1 || ct.reqs[0].Query != tc.want.Encode() {
			t.Errorf("%v: got %+v, want %s", tc.args, ct.reqs, tc.want.Encode())
		}
	}
}

func TestFlagsListPaging(t *testing.T) {
	const total = 120
	ct := &captureTransport{respond: func(r *http.Request) (int, string) {
		var off, lim int
		_, _ = fmt.Sscan(r.URL.Query().Get("page[offset]"), &off)
		_, _ = fmt.Sscan(r.URL.Query().Get("page[limit]"), &lim)
		var items []string
		for i := off; i < min(off+lim, total); i++ {
			items = append(items, fmt.Sprintf(`{"id":"f%d","attributes":{"key":"k%d"}}`, i, i))
		}
		return 200, ffPage(total, items...)
	}}
	for _, tc := range []struct {
		args []string
		rows int
		note string
	}{
		{nil, total, ""},
		{[]string{"-q"}, total, ""},
		{[]string{"--limit", "70"}, 70, "flags: --limit 70 cut the result to 70 of 120 rows"},
		{[]string{"--limit", "70", "-q"}, 70, "flags: --limit 70 cut the result to 70 of 120 rows"},
		{[]string{"--limit", "0"}, 120, ""},
	} {
		stdout, stderr, err := runCLIStreams(t, ct, append([]string{"flags", "list"}, tc.args...)...)
		if err != nil {
			t.Fatal(err)
		}
		rows := jsonRows(t, stdout)
		if len(rows) != tc.rows || rows[len(rows)-1]["key"] != fmt.Sprintf("k%d", tc.rows-1) {
			t.Errorf("%v: %d rows, want %d", tc.args, len(rows), tc.rows)
		}
		if (tc.note == "") != (stderr == "") || !strings.Contains(stderr, tc.note) {
			t.Errorf("%v: stderr %q, want %q", tc.args, stderr, tc.note)
		}
	}
}

// The history of a whole organization passes 50 changes; every one is printed,
// in agent mode too, and a source that stops early is named.
func TestFlagsHistoryReadsAll(t *testing.T) {
	t.Setenv("CLAUDECODE", "1")
	for _, tc := range []struct {
		served int
		note   string
	}{{130, ""}, {60, "flags history: INCOMPLETE, read 60 of 130"}} {
		ct := &captureTransport{respond: func(r *http.Request) (int, string) {
			var off, lim int
			_, _ = fmt.Sscan(r.URL.Query().Get("page[offset]"), &off)
			_, _ = fmt.Sscan(r.URL.Query().Get("page[limit]"), &lim)
			var items []string
			for i := off; i < min(off+lim, tc.served); i++ {
				items = append(items, fmt.Sprintf(`{"id":"e%d","attributes":{}}`, i))
			}
			return 200, ffPage(130, items...)
		}}
		stdout, stderr, err := runCLIStreams(t, ct, "flags", "history", "-q")
		if err != nil {
			t.Fatal(err)
		}
		if n := len(jsonRows(t, stdout)); n != tc.served {
			t.Errorf("served %d: %d rows", tc.served, n)
		}
		if (tc.note == "") != (stderr == "") || !strings.Contains(stderr, tc.note) {
			t.Errorf("served %d: stderr %q, want %q", tc.served, stderr, tc.note)
		}
	}
}

func TestFlagsListEmptyIsAnArray(t *testing.T) {
	for _, args := range [][]string{{"flags", "list"}, {"flags", "history"}} {
		stdout, _, err := runCLIStreams(t, &captureTransport{body: ffPage(0)}, args...)
		if err != nil || strings.TrimSpace(stdout) != "[]" {
			t.Errorf("%v: want [], got %q, %v", args, stdout, err)
		}
	}
}

const ffRulesWant = `[
	{"name":"Spain and France","key":"alloc-key-1","status":"published","when":["country ONE_OF [ES, FR] AND version GTE [2]","saved filter filter-1"],
	 "split":{"green":70,"grey":30},"exposure_percent":50,"started_at":"2026-01-04T00:00:00Z","experiment_id":"exp-1"},
	{"name":"Everyone else","key":"alloc-key-0","status":"draft","when":["all subjects"],"split":{"green":100},
	 "rollout":{"strategy":"UNIFORM_INTERVALS","steps":["10% for 1h0m0s","100%"]},"scheduled_start":"2026-02-01T00:00:00Z"}]`

func TestFlagsGet(t *testing.T) {
	want := `{
		"key":"button-colour","name":"Button colour","id":"` + ffID + `","description":"Colour of the button","type":"BOOLEAN","tags":["team:shop"],"staleness":"STALE",
		"variants":[{"key":"green","name":"Green button","value":"true"},{"key":"grey","name":"Grey button","value":"false"}],
		"environments":[
			{"name":"Production","production":true,"on":true,"default":"grey","rules":` + ffRulesWant + `},
			{"name":"Staging","production":false,"on":false,"default":"grey"}],
		"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-05T10:00:00Z","updated_by":"user-2",
		"last_change":{"at":"2026-01-05T10:00:01Z","flag":"button-colour","action":"updated","property":"ENVIRONMENT_STATUS","environment":"Production",
			"description":"Changed environment status from DISABLED to ENABLED.","from":"DISABLED","to":"ENABLED","by":"user-2","source":"UI","version":4}}`
	event := ffEvent("ENVIRONMENT_STATUS", "Changed environment status from DISABLED to ENABLED.", `,"previous_value":"DISABLED","new_value":"ENABLED"`)
	for arg, requests := range map[string]int{"button-colour": 3, ffID: 2} {
		t.Run(arg, func(t *testing.T) {
			ct := ffBackend(event)
			stdout, stderr, err := runCLIStreams(t, ct, "flags", "get", arg)
			if err != nil {
				t.Fatal(err)
			}
			sameJSON(t, stdout, want)
			if len(ct.reqs) != requests || stderr != "" {
				t.Errorf("%d requests, want %d; stderr %q", len(ct.reqs), requests, stderr)
			}
			for _, r := range ct.reqs {
				if r.Method != "GET" {
					t.Errorf("not a read: %s %s", r.Method, r.Path)
				}
			}
			if q := ct.reqs[len(ct.reqs)-1].Query; !strings.Contains(q, "feature_flag_id="+ffID) || !strings.Contains(q, "page%5Blimit%5D=1") {
				t.Errorf("history query = %s", q)
			}
		})
	}
}

// The change event is an extra: without it the flag still prints.
func TestFlagsGetWithoutHistory(t *testing.T) {
	ct := ffBackend()
	inner := ct.respond
	ct.respond = func(r *http.Request) (int, string) {
		if strings.HasSuffix(r.URL.Path, "/history") {
			return 403, `{"errors":["Forbidden"]}`
		}
		return inner(r)
	}
	stdout, stderr, err := runCLIStreams(t, ct, "flags", "get", ffID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stdout, "last_change") || !strings.Contains(stdout, `"updated_at"`) || !strings.Contains(stderr, "change history") {
		t.Errorf("stdout %s\nstderr %q", stdout, stderr)
	}
}

func TestFlagsUnknownKey(t *testing.T) {
	for _, verb := range []string{"get", "history"} {
		_, err := runCLI(t, ffBackend(), "flags", verb, "no-such-flag")
		var apiErr *client.APIError
		if !errors.As(err, &apiErr) || apiErr.ExitCode() != 4 || !strings.Contains(apiErr.Error(), `"no-such-flag"`) {
			t.Errorf("%s: got %v", verb, err)
		}
	}
}

func TestFlagsHistory(t *testing.T) {
	events := []string{
		ffEvent("ALLOCATIONS", "Changed targeting rules.", `,"previous_value":"[]","new_value":`+quoteJSON("["+ffStepsAllocation+","+ffAllocation+"]")),
		ffEvent("ROLLOUT", "Allocation started.", `,"new_value":"started","change_metadata":"{\"action\":\"started\"}"`),
		ffEvent("JSON_SCHEMA", "Changed the schema.", `,"new_value":`+quoteJSON(strings.Repeat("x", 500))),
	}
	ct := ffBackend(events...)
	stdout, _, err := runCLIStreams(t, ct, "flags", "history", "button-colour", "--from", "2026-01-01", "--to", "2026-01-06")
	if err != nil {
		t.Fatal(err)
	}
	common := `"at":"2026-01-05T10:00:01Z","flag":"button-colour","action":"updated","environment":"Production","by":"user-2","source":"UI","version":4`
	// The stored rules carry variant ids only for weights without a variant
	// object, so those print as the id.
	rules := strings.ReplaceAll(ffRulesWant, `"green"`, `"`+ffOnID+`"`)
	sameJSON(t, stdout, `[
		{`+common+`,"property":"ALLOCATIONS","description":"Changed targeting rules.","rules_before":[],"rules_after":`+rules+`},
		{`+common+`,"property":"ROLLOUT","description":"Allocation started.","to":"started"},
		{`+common+`,"property":"JSON_SCHEMA","description":"Changed the schema."}]`)

	q, _ := url.ParseQuery(ct.reqs[1].Query)
	if q.Get("feature_flag_id") != ffID || q.Get("start_date") != "2026-01-01T00:00:00Z" || q.Get("end_date") != "2026-01-06T00:00:00Z" {
		t.Errorf("history query = %v", q)
	}
}

// Without a flag the history is the organization's, and without --from the
// whole of it: the global 1h default would hide almost everything.
func TestFlagsHistoryOfEveryFlag(t *testing.T) {
	ct := ffBackend()
	if _, err := runCLI(t, ct, "flags", "history"); err != nil {
		t.Fatal(err)
	}
	if len(ct.reqs) != 1 || ct.reqs[0].Query != "page%5Blimit%5D=50&page%5Boffset%5D=0" {
		t.Errorf("got %+v", ct.reqs)
	}
}

func TestFlagsAliases(t *testing.T) {
	for _, name := range []string{"flags", "flag", "feature-flags", "feature-flag"} {
		ct := ffBackend()
		if _, err := runCLI(t, ct, name, "list"); err != nil {
			t.Errorf("%s: %v", name, err)
		} else if len(ct.reqs) != 1 || ct.reqs[0].Path != "/api/v2/feature-flags" {
			t.Errorf("%s: %+v", name, ct.reqs)
		}
	}
}

func quoteJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestRatioPercent(t *testing.T) {
	for in, want := range map[float64]float64{0: 0, 0.07: 7, 0.5: 50, 0.125: 12.5, 1: 100} {
		if got := ratioPercent(in); got != want {
			t.Errorf("ratioPercent(%v) = %v, want %v", in, got, want)
		}
	}
}
