package output

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/jedib0t/go-pretty/v6/table"
	"golang.org/x/term"
)

type FormatFunc func(any) string

type ColumnDef struct {
	Header string
	Key    string
	Format FormatFunc
}

var commandColumns = map[string][]ColumnDef{
	"logs.search": {
		{Header: "TIMESTAMP", Key: "timestamp"},
		{Header: "STATUS", Key: "status"},
		{Header: "SERVICE", Key: "service"},
		{Header: "MESSAGE", Key: "message", Format: truncate80},
	},
	"monitors.list": {
		{Header: "ID", Key: "id"},
		{Header: "NAME", Key: "name"},
		{Header: "STATUS", Key: "overall_state"},
		{Header: "TYPE", Key: "type"},
	},
	// The search endpoint names the state "status"; list calls it "overall_state".
	"monitors.search": {
		{Header: "ID", Key: "id"},
		{Header: "NAME", Key: "name"},
		{Header: "STATUS", Key: "status"},
		{Header: "TYPE", Key: "type"},
	},
	"incidents.list": {
		{Header: "ID", Key: "id"},
		{Header: "TITLE", Key: "title"},
		{Header: "SEVERITY", Key: "severity"},
		{Header: "STATE", Key: "state"},
		{Header: "CREATED", Key: "created"},
	},
	"error-tracking.search": {
		{Header: "ID", Key: "id"},
		{Header: "TYPE", Key: "error_type"},
		{Header: "SERVICE", Key: "service"},
		{Header: "COUNT", Key: "total_count"},
		{Header: "MESSAGE", Key: "error_message", Format: truncate80},
	},
	"metrics.list": {
		{Header: "NAME", Key: "id"},
	},
	"flags.list": {
		{Header: "KEY", Key: "key"},
		{Header: "TYPE", Key: "type"},
		{Header: "ON IN", Key: "environments", Format: keysOn},
		{Header: "UPDATED", Key: "updated_at"},
	},
	"flags.history": {
		{Header: "AT", Key: "at"},
		{Header: "FLAG", Key: "flag"},
		{Header: "ENVIRONMENT", Key: "environment"},
		{Header: "PROPERTY", Key: "property"},
		{Header: "CHANGE", Key: "description", Format: truncate80},
	},
	"dashboards.list": {
		{Header: "ID", Key: "id"},
		{Header: "TITLE", Key: "title"},
		{Header: "AUTHOR", Key: "author_handle"},
	},
	"dashboards.search": {
		{Header: "ID", Key: "id"},
		{Header: "TITLE", Key: "title"},
		{Header: "AUTHOR", Key: "author_handle"},
	},
	"rum.apps": {
		{Header: "ID", Key: "id"},
		{Header: "NAME", Key: "name"},
		{Header: "TYPE", Key: "type"},
	},
	"config.list": {
		{Header: "NAME", Key: "name"},
		{Header: "API KEY", Key: "api_key"},
		{Header: "APP KEY", Key: "app_key"},
		{Header: "SITE", Key: "site"},
		{Header: "DEFAULT", Key: "default"},
	},
}

func printTable(command string, data json.RawMessage) error {
	columns, ok := commandColumns[command]
	if !ok {
		return fmt.Errorf("no table definition for %s", command)
	}

	var rows []map[string]any
	if err := json.Unmarshal(data, &rows); err != nil {
		var single map[string]any
		if err2 := json.Unmarshal(data, &single); err2 != nil {
			return fmt.Errorf("cannot render as table")
		}
		rows = []map[string]any{single}
	}

	t := table.NewWriter()
	t.SetOutputMirror(os.Stdout)

	if term.IsTerminal(int(os.Stdout.Fd())) {
		t.SetStyle(table.StyleLight)
	} else {
		t.SetStyle(table.StyleDefault)
	}

	header := make(table.Row, len(columns))
	for i, col := range columns {
		header[i] = col.Header
	}
	t.AppendHeader(header)

	for _, row := range rows {
		r := make(table.Row, len(columns))
		for i, col := range columns {
			if col.Format != nil {
				r[i] = col.Format(cell(row, col.Key))
			} else {
				r[i] = formatValue(cell(row, col.Key))
			}
		}
		t.AppendRow(r)
	}

	t.Render()
	return nil
}

// cell returns a row's value for a column key: the row's own field first, then
// the same field under "attributes". v2 API rows ({id, type, attributes}) reach
// the table unflattened (logs search), so that --jq paths stay stable.
func cell(row map[string]any, key string) any {
	if v, ok := row[key]; ok {
		return v
	}
	if attrs, ok := row["attributes"].(map[string]any); ok {
		return attrs[key]
	}
	return nil
}

func formatValue(v any) string {
	if v == nil {
		return ""
	}
	switch val := v.(type) {
	case string:
		return val
	case float64:
		if val == math.Trunc(val) {
			if math.Abs(val) < 1<<63 {
				return strconv.FormatInt(int64(val), 10)
			}
			// Too large for int64: the conversion would be undefined.
			return strconv.FormatFloat(val, 'f', -1, 64)
		}
		return fmt.Sprintf("%.2f", val)
	case bool:
		if val {
			return "true"
		}
		return "false"
	case []any:
		parts := make([]string, len(val))
		for i, item := range val {
			parts[i] = fmt.Sprintf("%v", item)
		}
		return strings.Join(parts, ", ")
	default:
		b, _ := json.Marshal(val)
		return string(b)
	}
}

// keysOn lists the keys of a {"name": "on"|"off"} map that are on, sorted.
func keysOn(v any) string {
	states, _ := v.(map[string]any)
	var on []string
	for name, state := range states {
		if state == "on" {
			on = append(on, name)
		}
	}
	slices.Sort(on)
	return strings.Join(on, ", ")
}

// truncate80 keeps a free-text cell on one line of at most 80 characters:
// whitespace runs (newlines of a stack trace included) collapse to one space,
// and the cut is made on a character boundary, never inside a UTF-8 sequence.
func truncate80(v any) string {
	s := strings.Join(strings.Fields(formatValue(v)), " ")
	r := []rune(s)
	if len(r) > 80 {
		return string(r[:77]) + "..."
	}
	return s
}
