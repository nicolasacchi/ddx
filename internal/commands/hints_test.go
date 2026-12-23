package commands

import (
	"strings"
	"testing"
)

// Wrong calls that come back often: the error must keep cobra's own text and
// say what to run instead. Nothing is sent.
func TestWrongCallsExplainThemselves(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want []string
	}{
		{"flag and value in one word", []string{"logs", "aggregate", "--group-by @a.b"},
			[]string{"unknown flag: --group-by @a.b;", "one word", "--group-by=VALUE", "${VAR:+--group-by=$VAR}"}},
		{"one word, value with an equals sign", []string{"logs", "search", "--query a:b c=d"}, []string{"--query=VALUE"}},
		{"one word, global flag", []string{"monitors", "list", "--from 1h"}, []string{"--from=VALUE"}},
		{"one word, flag only on search", []string{"monitors", "list", "--query cpu"}, []string{`"ddx monitors search" has --query`}},
		{"flag of the search sibling", []string{"monitors", "list", "--query", "cpu"}, []string{"unknown flag: --query;", `"ddx monitors search" has --query`}},
		{"unknown subcommand hidden behind a flag", []string{"logs", "find", "--query", "x"},
			[]string{`unknown command "find" for "ddx logs"`, "aggregate, ", "search"}},
		{"api", []string{"api", "get", "/api/v1/monitor"}, []string{`unknown command "api" for "ddx";`, "MCP server"}},
		{"spans", []string{"spans", "search", "--query", "x"}, []string{`unknown command "spans" for "ddx";`, "ddx traces search --query", "ddx apm stats --service"}},
		{"spans --help", []string{"spans", "--help"}, []string{"ddx traces search --query"}},
		{"after a global flag", []string{"--from", "1h", "spans"}, []string{"ddx traces search --query"}},
		{"singular", []string{"experiment", "list"}, []string{`unknown command "experiment" for "ddx";`}},
		{"experiments", []string{"experiments", "-h"}, []string{`unknown command "experiments" for "ddx";`, "MCP server"}},
		{"api-keys", []string{"api-keys", "list"}, []string{`unknown command "api-keys" for "ddx";`, "ddx config"}},
		{"sql given twice", []string{"logs", "sql", "SELECT COUNT(*) FROM logs", "--query", "service:web"}, []string{"not both"}},
		{"metric name as an argument", []string{"metrics", "search", "cpu"}, []string{`--query "cpu"`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ct := &captureTransport{}
			out, err := runCLI(t, ct, tc.args...)
			if err == nil {
				t.Fatal("want an error")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not contain %q", err, w)
				}
			}
			if out != "" || len(ct.reqs) != 0 {
				t.Errorf("want no output and no request, got %q, %+v", out, ct.reqs)
			}
		})
	}
}

// With nothing useful to add, the error stays as cobra wrote it.
func TestPlainFlagErrorsAreUnchanged(t *testing.T) {
	for want, args := range map[string][]string{
		"unknown flag: --extra-fields":        {"logs", "aggregate", "--extra-fields", "x"}, // hidden on logs search
		"unknown flag: --query":               {"slos", "list", "--query", "x"},
		"unknown flag: --nope":                {"logs", "search", "--nope"},
		"unknown shorthand flag: 'z' in -z":   {"logs", "search", "-z"},
		"flag needs an argument: --query":     {"logs", "search", "--query"},
		`unknown command "nothing" for "ddx"`: {"nothing"},
	} {
		if _, err := runCLI(t, &captureTransport{}, args...); err == nil || err.Error() != want {
			t.Errorf("%v: got %v, want %q", args, err, want)
		}
	}
}

// Spellings that can only mean one thing are accepted.
func TestAcceptedSpellings(t *testing.T) {
	for path, args := range map[string][]string{
		"/api/v2/logs/analytics/aggregate": {"logs", "sql", "--query", "SELECT COUNT(*) FROM logs WHERE service = 'web'"},
		"/api/v2/metrics":                  {"metrics", "search", "--query", "cpu"},
		"/api/v1/slo":                      {"slo", "list"},
	} {
		ct := &captureTransport{}
		if _, err := runCLI(t, ct, args...); err != nil {
			t.Errorf("%v: %v", args, err)
			continue
		}
		if len(ct.reqs) != 1 || ct.reqs[0].Path != path {
			t.Errorf("%v: want one request to %s, got %+v", args, path, ct.reqs)
		}
		if args[0] == "logs" && len(ct.reqs) == 1 && !strings.Contains(ct.reqs[0].Body, "service:web") {
			t.Errorf("the SQL of --query was not used: %s", ct.reqs[0].Body)
		}
	}
}
