package output

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

// tableRows renders data as the command's table and returns the body rows as
// trimmed cells (header and border lines dropped).
func tableRows(t *testing.T, command, data string) (header []string, rows [][]string) {
	t.Helper()
	out, _ := capture(t, func() {
		if err := printTable(command, json.RawMessage(data)); err != nil {
			t.Errorf("printTable(%s): %v", command, err)
		}
	})
	for _, line := range strings.Split(out, "\n") {
		if !strings.HasPrefix(line, "|") {
			continue
		}
		parts := strings.Split(strings.Trim(line, "|"), "|")
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		if header == nil {
			header = parts
			continue
		}
		rows = append(rows, parts)
	}
	return header, rows
}

// Every table definition is rendered from a row in the shape its command
// really passes to printData (field names from the Datadog API schemas), and
// no column may come out empty. This is what catches a column key that does
// not exist in the data: tables only render on a TTY, so nothing else would.
func TestEveryTableFillsEveryColumn(t *testing.T) {
	fixtures := map[string]string{
		// POST /api/v2/logs/events/search: rows are passed through unflattened.
		"logs.search": `[{"id":"AQAAAY","type":"log","attributes":{"timestamp":"2026-12-01T10:00:00Z","status":"error","service":"web","message":"boom","tags":["env:prod"]}}]`,
		// GET /api/v1/monitor
		"monitors.list": `[{"id":12345678,"name":"High CPU","overall_state":"Alert","type":"metric alert"}]`,
		// GET /api/v1/monitor/search: the state is "status" here.
		"monitors.search": `[{"id":12345678,"name":"High CPU","status":"Alert","type":"metric alert","classification":"metric"}]`,
		// GET /api/v2/incidents/search, flattened to id + attributes.
		"incidents.list": `[{"id":"00000000-0000-0000-0000-000000000001","title":"Checkout down","severity":"SEV-2","state":"active","created":"2026-12-01T10:00:00Z","public_id":45}]`,
		// POST /api/v2/error-tracking/issues/search?include=issue, flattened and merged.
		"error-tracking.search": `[{"id":"c1726a66","total_count":82,"impacted_sessions":12,"error_type":"NoMethodError","error_message":"undefined method","service":"web","state":"OPEN"}]`,
		// GET /api/v2/metrics
		"metrics.list": `[{"id":"system.cpu.user","type":"metrics"}]`,
		// GET /api/v1/dashboard
		"dashboards.list":   `[{"id":"abc-def-ghi","title":"Backend","author_handle":"user@example.com"}]`,
		"dashboards.search": `[{"id":"abc-def-ghi","title":"Backend","author_handle":"user@example.com"}]`,
		// GET /api/v2/rum/applications, flattened to id + attributes.
		"rum.apps": `[{"id":"abc123","application_id":"abc123","name":"web","type":"browser"}]`,
		// Built by the flags commands from GET /api/v2/feature-flags and its history.
		"flags.list":    `[{"key":"button-colour","type":"BOOLEAN","environments":{"Production":"on","Staging":"off"},"updated_at":"2026-01-05T10:00:00Z"}]`,
		"flags.history": `[{"at":"2026-01-05T10:00:00Z","flag":"button-colour","environment":"Production","property":"ROLLOUT","description":"Allocation started."}]`,
		// Built locally from the config file.
		"config.list": `[{"name":"production","api_key":"0123****","app_key":"abcd****","site":"datadoghq.eu","default":true}]`,
	}
	for command, columns := range commandColumns {
		fixture, ok := fixtures[command]
		if !ok {
			t.Errorf("%s: no fixture; add the row shape its command passes to printData", command)
			continue
		}
		t.Run(command, func(t *testing.T) {
			header, rows := tableRows(t, command, fixture)
			if len(header) != len(columns) {
				t.Fatalf("header = %v, want %d columns", header, len(columns))
			}
			if len(rows) != 1 {
				t.Fatalf("want 1 row, got %v", rows)
			}
			for i, col := range columns {
				if header[i] != col.Header {
					t.Errorf("column %d header = %q, want %q", i, header[i], col.Header)
				}
				if rows[0][i] == "" {
					t.Errorf("column %s (key %q) is empty: the key is not in the row", col.Header, col.Key)
				}
			}
		})
	}
	for command := range fixtures {
		if _, ok := commandColumns[command]; !ok {
			t.Errorf("fixture for %s has no table definition", command)
		}
	}
}

func TestPrintTableShapes(t *testing.T) {
	t.Run("a single object is one row", func(t *testing.T) {
		_, rows := tableRows(t, "metrics.list", `{"id":"system.cpu.user"}`)
		if len(rows) != 1 || rows[0][0] != "system.cpu.user" {
			t.Fatalf("rows = %v", rows)
		}
	})
	t.Run("an empty array is a header with no rows", func(t *testing.T) {
		header, rows := tableRows(t, "metrics.list", `[]`)
		if len(header) != 1 || header[0] != "NAME" || len(rows) != 0 {
			t.Fatalf("header = %v rows = %v", header, rows)
		}
	})
	t.Run("a top-level field wins over attributes", func(t *testing.T) {
		_, rows := tableRows(t, "metrics.list", `[{"id":"top","attributes":{"id":"nested"}}]`)
		if rows[0][0] != "top" {
			t.Fatalf("rows = %v", rows)
		}
	})
	t.Run("a missing field is an empty cell", func(t *testing.T) {
		_, rows := tableRows(t, "monitors.list", `[{"id":1,"attributes":"not an object"}]`)
		if rows[0][0] != "1" || rows[0][1] != "" {
			t.Fatalf("rows = %v", rows)
		}
	})
	for name, data := range map[string]string{"array of scalars": `["a"]`, "scalar": `1`, "invalid": `{`} {
		t.Run(name+" cannot be a table", func(t *testing.T) {
			var err error
			out, _ := capture(t, func() { err = printTable("metrics.list", json.RawMessage(data)) })
			if err == nil || out != "" {
				t.Fatalf("want an error and no output, got err=%v out=%q", err, out)
			}
		})
	}
	t.Run("unknown command", func(t *testing.T) {
		if err := printTable("nope.nope", json.RawMessage(`[]`)); err == nil {
			t.Fatal("want an error")
		}
	})
}

func TestFormatValue(t *testing.T) {
	cases := []struct {
		in   any
		want string
	}{
		{nil, ""},
		{"text", "text"},
		{float64(42), "42"},
		{float64(-7), "-7"},
		{float64(12345678901), "12345678901"},
		{3.14159, "3.14"},
		{0.5, "0.50"},
		{1e19, "10000000000000000000"},   // beyond int64: no overflow garbage
		{-1e19, "-10000000000000000000"}, //
		{true, "true"},
		{false, "false"},
		{[]any{"env:prod", float64(2), true}, "env:prod, 2, true"},
		{[]any{}, ""},
		{map[string]any{"value": "SEV-1"}, `{"value":"SEV-1"}`},
	}
	for _, tc := range cases {
		if got := formatValue(tc.in); got != tc.want {
			t.Errorf("formatValue(%#v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestTruncate80(t *testing.T) {
	short := "short message"
	if got := truncate80(short); got != short {
		t.Errorf("got %q", got)
	}
	exactly80 := strings.Repeat("a", 80)
	if got := truncate80(exactly80); got != exactly80 {
		t.Errorf("80 characters must be kept whole, got %d", len(got))
	}
	if got := truncate80(strings.Repeat("a", 81)); got != strings.Repeat("a", 77)+"..." {
		t.Errorf("got %q", got)
	}
	if got := truncate80(nil); got != "" {
		t.Errorf("nil: got %q", got)
	}

	// Multi-byte text is cut on a character boundary and counted in
	// characters: 80 accented letters fit, 81 are cut to 77 + "...".
	if got := truncate80(strings.Repeat("è", 80)); got != strings.Repeat("è", 80) {
		t.Errorf("80 multi-byte characters must be kept whole")
	}
	got := truncate80(strings.Repeat("è", 100))
	if !utf8.ValidString(got) {
		t.Fatalf("truncation produced invalid UTF-8: %q", got)
	}
	if got != strings.Repeat("è", 77)+"..." {
		t.Errorf("got %q", got)
	}

	// A stack trace stays on one table line.
	if got := truncate80("NoMethodError:\n\tundefined method\r\n  app/models/x.rb:1"); got != "NoMethodError: undefined method app/models/x.rb:1" {
		t.Errorf("got %q", got)
	}
}

func TestKeysOn(t *testing.T) {
	if got := keysOn(map[string]any{"Staging": "on", "Test": "off", "Production": "on"}); got != "Production, Staging" {
		t.Errorf("got %q", got)
	}
	if got := keysOn(nil); got != "" {
		t.Errorf("got %q", got)
	}
}
