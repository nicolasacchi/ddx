package commands

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
)

// runAgainst runs one command line with every request going to handler and
// returns what it printed on stdout.
func runAgainst(t *testing.T, handler http.HandlerFunc, args ...string) string {
	t.Helper()
	srv := httptest.NewServer(handler)
	oldLimit, oldOut := limitFlag, os.Stdout
	oldQuiet, oldJSON, oldAPI, oldApp := quietFlag, jsonFlag, apiKeyFlag, appKeyFlag
	limitChanged := rootCmd.PersistentFlags().Lookup("limit").Changed
	testBaseURL = srv.URL
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	defer func() {
		srv.Close()
		os.Stdout, testBaseURL, limitFlag = oldOut, "", oldLimit
		quietFlag, jsonFlag, apiKeyFlag, appKeyFlag = oldQuiet, oldJSON, oldAPI, oldApp
		rootCmd.PersistentFlags().Lookup("limit").Changed = limitChanged
		rootCmd.SetArgs(nil)
	}()
	rootCmd.SetArgs(append(args, "--api-key", "k", "--app-key", "a", "--quiet"))
	done := make(chan []byte)
	go func() { b, _ := io.ReadAll(r); done <- b }()
	err = rootCmd.Execute()
	_ = w.Close()
	out := <-done
	if err != nil {
		t.Errorf("%v: %v", args, err)
	}
	return string(out)
}

// Datadog answers a page size of 0 with an empty list, an error or a short
// page, so --limit 0 (all) must never be sent as it is.
func TestLimitZeroAsksForAFullPage(t *testing.T) {
	size := regexp.MustCompile(`(?:page\[size\]|page\[limit\]|count|per_page)=(\d+)|"limit":(\d+)`)
	for _, line := range []string{
		"logs search --query a", "rum events", "rum sessions", "traces search --query a", "traces list",
		"events search --query a", "events list", "audit-logs search", "security signals", "profile list --service a",
		"cicd pipelines", "notebooks list", "notebooks search", "metrics tag-rules list",
	} {
		t.Run(line, func(t *testing.T) {
			var sent []string
			runAgainst(t, func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				query := strings.NewReplacer("%5B", "[", "%5D", "]").Replace(r.URL.RawQuery)
				if m := size.FindStringSubmatch(query + " " + string(body)); m != nil {
					sent = append(sent, m[1]+m[2])
				}
				_, _ = io.WriteString(w, `{"data":[]}`)
			}, append(strings.Fields(line), "--limit", "0")...)
			if len(sent) == 0 || sent[0] != "1000" {
				t.Errorf("sizes sent: %v, want 1000", sent)
			}
		})
	}
}

// hosts list and incidents list read every page with --limit 0.
func TestLimitZeroReadsEveryPage(t *testing.T) {
	page := func(n int) string { return strings.TrimSuffix(strings.Repeat(`{"id":"a"},`, n), ",") }
	for line, c := range map[string]struct {
		offset, format string
		size           int
	}{
		"hosts list":     {"start", `{"host_list":[%s],"total_matching":%d}`, 1000},
		"incidents list": {"page[offset]", `{"data":{"attributes":{"incidents":[%s],"total":%d}}}`, 100},
	} {
		out := runAgainst(t, func(w http.ResponseWriter, r *http.Request) {
			rows := c.size
			if r.URL.Query().Get(c.offset) != "0" {
				rows = 3
			}
			_, _ = fmt.Fprintf(w, c.format, page(rows), c.size+3)
		}, append(strings.Fields(line), "--limit", "0", "--json")...)
		var got []any
		if err := json.Unmarshal([]byte(out), &got); err != nil || len(got) != c.size+3 {
			t.Errorf("%s: %d rows, %v; want %d", line, len(got), err, c.size+3)
		}
	}
}

// --all is not cut by the default --limit, only by one that was typed.
func TestAllPrintsEveryRow(t *testing.T) {
	for line, body := range map[string]string{
		"hosts list --all":     `{"host_list":` + numbered(80, `{"id":"h%d"}`) + `,"total_matching":80}`,
		"incidents list --all": `{"data":{"attributes":{"incidents":` + numbered(80, `{"data":{"id":"i%d","attributes":{}}}`) + `,"total":80}}}`,
	} {
		for limit, want := range map[string]int{"": 80, "7": 7} {
			args := strings.Fields(line)
			if limit != "" {
				args = append(args, "--limit", limit)
			}
			stdout, err := runCLIStdout(t, &captureTransport{body: body}, args...)
			if err != nil {
				t.Fatal(err)
			}
			if got := len(jsonRows(t, stdout)); got != want {
				t.Errorf("%v: %d rows, want %d", args, got, want)
			}
		}
	}
}

func TestExtractWithMeta_FullPageNote(t *testing.T) {
	note := func(rows int) string {
		var b bytes.Buffer
		data := strings.TrimSuffix(strings.Repeat("{},", rows), ",")
		extractWithMetaTo(&b, json.RawMessage(`{"data":[`+data+`],"meta":{"page":{"after":"x"}}}`), "logs", rows, false)
		return b.String()
	}
	if got := note(fullPage); !strings.Contains(got, "raise --limit") {
		t.Errorf("a page of %d can still grow: %q", fullPage, got)
	}
	if got := note(maxPage); !strings.Contains(got, "narrow the search") || strings.Contains(got, "raise --limit") {
		t.Errorf("a page of %d cannot grow: %q", maxPage, got)
	}
}

func TestOverviewCountsActiveIncidents(t *testing.T) {
	out := runAgainst(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v2/incidents/search") {
			_, _ = io.WriteString(w, `{"data":{"attributes":{"incidents":[{"data":{"id":"a"}}],"total":3}}}`)
			return
		}
		_, _ = io.WriteString(w, `[]`)
	}, "overview", "--json")
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v in %q", err, out)
	}
	if got["active_incidents"] != float64(3) {
		t.Errorf("active_incidents = %v, want 3", got["active_incidents"])
	}
}
