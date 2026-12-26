package commands

import (
	"errors"
	"strings"
	"testing"

	"github.com/nicolasacchi/ddx/internal/client"
)

// A blank selector or window, as an unset shell variable gives, means "all" or
// "for ever" to the API: every write refuses it before any request.
func TestWritesRefuseBlankSelectors(t *testing.T) {
	downtime := []string{"downtimes", "create", "--scope", "env:prod"}
	destination := []string{"logs", "destinations", "create", "--name", "n", "--forwarder-json", "{}"}
	tagRule := []string{"metrics", "tag-rules", "create", "--name", "n"}
	for _, tc := range []struct {
		flag string
		args []string
	}{
		{"--monitor-tags", append(downtime, "--monitor-tags", "")},
		{"--monitor-tags", append(downtime, "--monitor-tags", " ")},
		{"--monitor-tags", append(downtime, "--monitor-tags", "service:web,")},
		{"--start", append(downtime, "--start", "")},
		{"--end", append(downtime, "--end", "")},
		{"--scope", []string{"downtimes", "create", "--scope", ""}},
		{"--query", []string{"logs", "metrics", "create", "--name", "n", "--compute", "count", "--query", ""}},
		{"--query", []string{"logs", "archives", "create", "--name", "n", "--destination-json", "{}", "--query", ""}},
		{"--query", []string{"logs", "archives", "update", "id", "--name", "n", "--destination-json", "{}", "--query", ""}},
		{"--query", append(destination, "--query", "")},
		{"--forward-tags-restriction-list", append(destination, "--forward-tags-restriction-list", "")},
		{"--forward-tags-restriction-list", append(destination, "--forward-tags-restriction-list", "host,")},
		{"--forward-tags-restriction-list-type", append(destination, "--forward-tags-restriction-list-type", "")},
		{"--query", []string{"logs", "destinations", "update", "id", "--query", ""}},
		{"--query", []string{"rum", "retention-filters", "create", "--app", "a", "--name", "n", "--event-type", "view", "--sample-rate", "50", "--query", ""}},
		{"--query", []string{"rum", "retention-filters", "update", "id", "--app", "a", "--query", ""}},
		{"--query", []string{"rum", "metrics", "create", "--id", "m", "--event-type", "action", "--compute", "count", "--query", ""}},
		{"--tags", []string{"metrics", "tags", "set", "m", "--metric-type", "count", "--tags", ""}},
		{"--tags", []string{"metrics", "tags", "set", "m", "--metric-type", "count", "--exclude-tags-mode", "--tags", "host,"}},
		{"--metric-name-matches", append(tagRule, "--metric-name-matches", "")},
		{"--ignored-metric-name-matches", append(tagRule, "--metric-name-matches", "a.*", "--ignored-metric-name-matches", "")},
		{"--tags", append(tagRule, "--metric-name-matches", "a.*", "--tags", "env,,host")},
		{"--metric-name-matches", []string{"metrics", "tag-rules", "update", "id", "--metric-name-matches", ""}},
		{"--ignored-metric-name-matches", []string{"metrics", "tag-rules", "update", "id", "--ignored-metric-name-matches", ""}},
		{"--project", []string{"monitors", "delete", "1", "--project", ""}},
		{"--site", []string{"monitors", "delete", "1", "--site", ""}},
	} {
		for _, mode := range []string{"--yes", "--dry-run"} {
			args := append(tc.args[:len(tc.args):len(tc.args)], mode)
			t.Run(strings.Join(args, " "), func(t *testing.T) {
				ct := &captureTransport{}
				_, err := runCLI(t, ct, args...)
				var apiErr *client.APIError
				if !errors.As(err, &apiErr) || apiErr.ExitCode() != 3 {
					t.Fatalf("err = %v, want a validation error (exit 3)", err)
				}
				if !strings.HasPrefix(err.Error(), tc.flag+" has a blank") || !strings.Contains(err.Error(), "shell variable") {
					t.Errorf("err = %v, want it to name %s and the shell variable", err, tc.flag)
				}
				if len(ct.reqs) != 0 {
					t.Errorf("sent %+v", ct.reqs)
				}
			})
		}
	}
}

// The preview and the confirmation say what is muted and until when.
func TestDowntimeCreateShowsMonitorsAndWindow(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, `downtime (scope="env:prod", ALL monitors in scope, from now, never ends)`},
		{[]string{"--monitor-id", "12"}, "monitor 12, from now, never ends"},
		{[]string{"--monitor-tags", "service:web, team:a", "--start", "2030-01-01T00:00:00Z", "--end", "2030-01-01T02:00:00Z"},
			"monitors with tags service:web,team:a, from 2030-01-01T00:00:00Z, until 2030-01-01T02:00:00Z"},
	} {
		args := append([]string{"downtimes", "create", "--scope", "env:prod"}, tc.args...)
		out, err := runCLI(t, &captureTransport{}, append(args, "--dry-run")...)
		if err != nil || !strings.Contains(out, tc.want) {
			t.Errorf("%v --dry-run: err = %v, out = %q, want %q", tc.args, err, out, tc.want)
		}
		if _, err := runCLI(t, &captureTransport{}, args...); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: err = %v, want %q", tc.args, err, tc.want)
		}
	}
}

// Without the flags the request is what it was: every monitor, no end.
func TestDowntimeCreateWithoutSelectorIsUnchanged(t *testing.T) {
	ct := &captureTransport{}
	if _, err := runCLI(t, ct, "downtimes", "create", "--scope", "env:prod", "--yes"); err != nil {
		t.Fatal(err)
	}
	if len(ct.reqs) != 1 || !strings.Contains(ct.reqs[0].Body, `"monitor_tags":["*"]`) || strings.Contains(ct.reqs[0].Body, "schedule") {
		t.Errorf("sent %+v", ct.reqs)
	}
}

func TestTracesGetSaysThatNoSpanIsIndexed(t *testing.T) {
	const note, hint = "no span of this trace is indexed in the last 48 hours", "traces waterfall abc` also reads"
	for _, tc := range []struct {
		name       string
		spans      int
		args       []string
		note, hint bool
	}{
		{"no span", 0, nil, true, true},
		{"no span, quiet", 0, []string{"-q"}, false, false},
		{"no span, filter", 0, []string{"--include-path", "service:db"}, true, true},
		{"no span, services", 0, []string{"--service-entry-only"}, true, false}, // the trace endpoint had none either
		{"spans", 5, nil, false, false},
		{"spans, none matches", 5, []string{"--include-path", "service:nope"}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tracesGetNotes(t, traceBackend(tc.spans, tc.spans, 200, 200, false, "{}"), tc.args...)
			if strings.Contains(got, note) != tc.note || strings.Contains(got, hint) != tc.hint {
				t.Errorf("notes = %q", got)
			}
		})
	}
}
