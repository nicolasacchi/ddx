package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/nicolasacchi/ddx/internal/client"
)

func TestFilterByStateIsCaseInsensitive(t *testing.T) {
	data := json.RawMessage(`[{"id":1,"overall_state":"Alert"},{"id":2,"overall_state":"No Data"},{"id":3,"overall_state":"OK"}]`)
	for _, tc := range []struct {
		status string
		want   int
	}{{"alert", 1}, {"Alert", 1}, {"no_data", 1}, {"NO DATA", 1}, {"ok", 1}, {"warn", 0}} {
		got := filterByState(data, tc.status)
		var items []map[string]any
		if err := json.Unmarshal(got, &items); err != nil {
			t.Fatal(err)
		}
		if len(items) != tc.want {
			t.Errorf("status %q: got %d rows, want %d", tc.status, len(items), tc.want)
		}
	}
}

func TestParseMonitorStatus(t *testing.T) {
	for _, ok := range []string{"alert", "WARN", "ok", "no_data", "No Data"} {
		if _, err := parseMonitorStatus(ok); err != nil {
			t.Errorf("%q rejected: %v", ok, err)
		}
	}
	_, err := parseMonitorStatus("bogus")
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) || apiErr.ExitCode() != 3 {
		t.Fatalf("want validation error with exit 3, got %v", err)
	}
}

func TestListMonitorsLimitZeroPaginates(t *testing.T) {
	const total = 2*monitorsPageSize + 31
	pages := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		if r.URL.Query().Get("page_size") != strconv.Itoa(monitorsPageSize) {
			t.Errorf("page_size = %q", r.URL.Query().Get("page_size"))
		}
		pages++
		start, end := page*monitorsPageSize, (page+1)*monitorsPageSize
		if end > total {
			end = total
		}
		out := "["
		for i := start; i < end; i++ {
			if i > start {
				out += ","
			}
			out += fmt.Sprintf(`{"id":%d}`, i)
		}
		out += "]"
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(out))
	}))
	defer srv.Close()
	c := client.New("k", "a", "datadoghq.eu", false)
	c.SetBaseURL(srv.URL)

	data, err := listMonitors(context.Background(), c, url.Values{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	var items []map[string]any
	if err := json.Unmarshal(data, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != total || pages != 3 {
		t.Fatalf("got %d rows in %d pages, want %d in 3", len(items), pages, total)
	}
}

func TestListMonitorsLimitSinglePage(t *testing.T) {
	var gotSize, gotPage string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSize, gotPage = r.URL.Query().Get("page_size"), r.URL.Query().Get("page")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()
	c := client.New("k", "a", "datadoghq.eu", false)
	c.SetBaseURL(srv.URL)
	if _, err := listMonitors(context.Background(), c, url.Values{}, 25); err != nil {
		t.Fatal(err)
	}
	if gotSize != "25" || gotPage != "" {
		t.Fatalf("page_size=%q page=%q", gotSize, gotPage)
	}
}

func TestExplicitLimitZeroBypassesAgentCap(t *testing.T) {
	t.Setenv("CLAUDECODE", "1")
	rows := make([]int, 150)
	data, _ := json.Marshal(rows)
	count := func() int {
		var out []int
		if err := json.Unmarshal(capAgentRows(data), &out); err != nil {
			t.Fatal(err)
		}
		return len(out)
	}
	flags := rootCmd.PersistentFlags()
	oldLimit := limitFlag
	t.Cleanup(func() {
		limitFlag = oldLimit
		flags.Lookup("limit").Changed = false
	})

	limitFlag = 0
	if got := count(); got >= 150 {
		t.Fatalf("unset limit in agent mode: got %d rows, want capped", got)
	}
	if err := flags.Set("limit", "0"); err != nil {
		t.Fatal(err)
	}
	if got := count(); got != 150 {
		t.Fatalf("explicit --limit 0: got %d rows, want 150", got)
	}
}

// --quiet hides the note of the agent-mode row cap, not the cap itself.
func TestQuietHidesAgentCapNote(t *testing.T) {
	t.Setenv("CLAUDECODE", "1")
	data, _ := json.Marshal(make([]int, 150))
	oldQuiet, oldLimit, oldStderr := quietFlag, limitFlag, os.Stderr
	t.Cleanup(func() { quietFlag, limitFlag, os.Stderr = oldQuiet, oldLimit, oldStderr })
	limitFlag = 0

	for _, quiet := range []bool{false, true} {
		quietFlag = quiet
		f, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
		if err != nil {
			t.Fatal(err)
		}
		os.Stderr = f
		capped := capAgentRows(data)
		os.Stderr = oldStderr
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		note, err := os.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		var rows []int
		if err := json.Unmarshal(capped, &rows); err != nil {
			t.Fatal(err)
		}
		if len(rows) >= 150 {
			t.Errorf("quiet=%v: %d rows, want them capped", quiet, len(rows))
		}
		if got := strings.Contains(string(note), "output capped"); got == quiet {
			t.Errorf("quiet=%v: note printed = %v (%q)", quiet, got, note)
		}
	}
}
