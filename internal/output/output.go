package output

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"
)

// IsJSON returns true if output should be JSON (non-TTY, --json flag, or --jq set).
func IsJSON(jsonFlag bool, jqFilter string) bool {
	if jsonFlag || jqFilter != "" {
		return true
	}
	return !term.IsTerminal(int(os.Stdout.Fd()))
}

// PrintData outputs data as JSON or table depending on context.
func PrintData(command string, data json.RawMessage, jsonMode bool, jqFilter string) error {
	if !jsonMode {
		if err := printTable(command, data); err == nil {
			return nil
		}
	}

	if jqFilter != "" {
		filtered, err := ApplyFilter(data, jqFilter)
		if err != nil {
			return err
		}
		data = filtered
	}

	return printJSON(data)
}

// PrintError outputs a structured error to stdout.
func PrintError(errMsg string, statusCode int) {
	errObj := map[string]any{"ok": false, "error": errMsg}
	if statusCode > 0 {
		errObj["status_code"] = statusCode
	}
	_ = newEncoder(os.Stdout).Encode(errObj) // already on the error path; stderr carries the message too
}

// newEncoder returns the indented JSON encoder every printer shares. HTML
// escaping is off: the output goes to a terminal or a pipe, never into HTML,
// and the default would print "a > b", "<main>" and "?x=1&y=2" in log
// messages and URLs as \u003e, \u003c and \u0026.
func newEncoder(w io.Writer) *json.Encoder {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc
}

func printJSON(data json.RawMessage) error {
	if err := newEncoder(os.Stdout).Encode(json.RawMessage(unescapeHTML(data))); err != nil {
		return fmt.Errorf("json encode: %w", err)
	}
	return nil
}

// unescapeHTML turns the \u003c, \u003e and \u0026 escapes back into <, > and
// &. Data that a command re-marshalled on the way here (json.Marshal escapes
// them) would otherwise print differently from data passed through as the API
// sent it. An escaped backslash is skipped as a pair, so the literal text
// "\\u003c" is left alone.
func unescapeHTML(data []byte) []byte {
	if !bytes.Contains(data, []byte(`\u00`)) {
		return data
	}
	out := make([]byte, 0, len(data))
	for i := 0; i < len(data); i++ {
		if data[i] != '\\' || i+1 >= len(data) {
			out = append(out, data[i])
			continue
		}
		if data[i+1] == 'u' && i+5 < len(data) {
			switch strings.ToLower(string(data[i+2 : i+6])) {
			case "003c":
				out = append(out, '<')
				i += 5
				continue
			case "003e":
				out = append(out, '>')
				i += 5
				continue
			case "0026":
				out = append(out, '&')
				i += 5
				continue
			}
		}
		out = append(out, data[i], data[i+1])
		i++
	}
	return out
}

// PrintJSONValue prints any Go value as formatted JSON.
func PrintJSONValue(v any) error {
	if err := newEncoder(os.Stdout).Encode(v); err != nil {
		return fmt.Errorf("json encode: %w", err)
	}
	return nil
}
