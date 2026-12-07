package output

import (
	"encoding/json"
	"io"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// capture runs fn with os.Stdout and os.Stderr replaced by pipes and returns
// what it wrote to each.
func capture(t *testing.T, fn func()) (stdout, stderr string) {
	t.Helper()
	origOut, origErr := os.Stdout, os.Stderr
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout, os.Stderr = outW, errW
	var wg sync.WaitGroup
	var outB, errB []byte
	wg.Add(2)
	go func() { defer wg.Done(); outB, _ = io.ReadAll(outR) }()
	go func() { defer wg.Done(); errB, _ = io.ReadAll(errR) }()
	func() {
		defer func() {
			os.Stdout, os.Stderr = origOut, origErr
			_ = outW.Close()
			_ = errW.Close()
		}()
		fn()
	}()
	wg.Wait()
	return string(outB), string(errB)
}

func TestIsJSON(t *testing.T) {
	if !IsJSON(true, "") {
		t.Error("--json must force JSON")
	}
	if !IsJSON(false, "#.id") {
		t.Error("--jq must force JSON")
	}
	// Under "go test" stdout is not a terminal, so the default is JSON too.
	if !IsJSON(false, "") {
		t.Error("a non-TTY stdout must default to JSON")
	}
}

func TestPrintDataJSON(t *testing.T) {
	data := json.RawMessage(`[{"id":1,"name":"a"},{"id":2,"name":"b"}]`)
	out, _ := capture(t, func() {
		if err := PrintData("monitors.list", data, true, ""); err != nil {
			t.Errorf("PrintData: %v", err)
		}
	})
	want := "[\n  {\n    \"id\": 1,\n    \"name\": \"a\"\n  },\n  {\n    \"id\": 2,\n    \"name\": \"b\"\n  }\n]\n"
	if out != want {
		t.Fatalf("got %q\nwant %q", out, want)
	}
}

// Log messages, queries and URLs are full of <, > and &. The output is read
// in a terminal or by a JSON parser, never embedded in HTML, so they must be
// printed as they are rather than as \u003c, \u003e and \u0026.
func TestJSONOutputKeepsHTMLCharacters(t *testing.T) {
	const msg = `GET /search?q=a&b=1 took > 5s in #<Thread:0x1 run>`
	// As the API sends it, and as json.Marshal re-encodes it inside ddx.
	raw := json.RawMessage(`[{"message":"` + msg + `"}]`)
	remarshalled, err := json.Marshal([]map[string]any{{"message": msg}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(remarshalled), `\u0026`) {
		t.Fatal("test setup: json.Marshal is expected to HTML-escape")
	}
	checks := map[string]func() error{
		"PrintData, API bytes":           func() error { return PrintData("x", raw, true, "") },
		"PrintData, re-marshalled":       func() error { return PrintData("x", remarshalled, true, "") },
		"PrintData with --jq":            func() error { return PrintData("x", remarshalled, true, "0.message") },
		"PrintData falling back to JSON": func() error { return PrintData("x", remarshalled, false, "") },
		"PrintJSONValue":                 func() error { return PrintJSONValue(map[string]string{"message": msg}) },
		"PrintError":                     func() error { PrintError(msg, 400); return nil },
	}
	for name, fn := range checks {
		t.Run(name, func(t *testing.T) {
			out, _ := capture(t, func() {
				if err := fn(); err != nil {
					t.Errorf("%s: %v", name, err)
				}
			})
			if !strings.Contains(out, msg) {
				t.Fatalf("want the message verbatim, got %s", out)
			}
			if !json.Valid([]byte(out)) {
				t.Fatalf("output is not valid JSON: %s", out)
			}
		})
	}
}

func TestUnescapeHTML(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"nothing to do", `{"a":"b"}`, `{"a":"b"}`},
		{"all three", `"\u003ca\u003e \u0026"`, `"<a> &"`},
		{"upper-case hex", `"\u003C\u003E"`, `"<>"`},
		{"other escapes are kept", `"\u00e8 \n \" \u2028"`, `"\u00e8 \n \" \u2028"`},
		{"an escaped backslash is not an escape", `"C:\\u003c"`, `"C:\\u003c"`},
		{"escaped backslash then a real escape", `"\\\u003c"`, `"\\<"`},
		{"truncated escape at the end", `"\u003`, `"\u003`},
		{"lone trailing backslash", `"\u0026\`, `"&\`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := string(unescapeHTML([]byte(tc.in)))
			if got != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
			// Same decoded value before and after, whenever the input is JSON.
			var a, b any
			if json.Unmarshal([]byte(tc.in), &a) == nil {
				if err := json.Unmarshal([]byte(got), &b); err != nil || !reflect.DeepEqual(a, b) {
					t.Fatalf("decoded value changed: %v -> %v (%v)", a, b, err)
				}
			}
		})
	}
}

func TestPrintDataAppliesFilter(t *testing.T) {
	data := json.RawMessage(`[{"id":1,"name":"a"},{"id":2,"name":"b"}]`)
	cases := []struct{ filter, want string }{
		{"#.name", "[\n  \"a\",\n  \"b\"\n]\n"},
		{"#", "2\n"},
		{"1.id", "2\n"},
		{`#(name=="b").id`, "2\n"},
		{"#.{n:name}", "[\n  {\n    \"n\": \"a\"\n  },\n  {\n    \"n\": \"b\"\n  }\n]\n"},
	}
	for _, tc := range cases {
		out, _ := capture(t, func() {
			if err := PrintData("monitors.list", data, true, tc.filter); err != nil {
				t.Errorf("%s: %v", tc.filter, err)
			}
		})
		if out != tc.want {
			t.Errorf("filter %q: got %q, want %q", tc.filter, out, tc.want)
		}
	}
}

// A command without a table definition, or data that is not rows of objects,
// falls back to JSON even when JSON mode is off (a TTY).
func TestPrintDataFallsBackToJSON(t *testing.T) {
	cases := []struct{ name, command, data string }{
		{"no table definition", "slos.list", `[{"id":"a"}]`},
		{"array of scalars", "monitors.list", `["a","b"]`},
		{"scalar", "monitors.list", `42`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, _ := capture(t, func() {
				if err := PrintData(tc.command, json.RawMessage(tc.data), false, ""); err != nil {
					t.Errorf("PrintData: %v", err)
				}
			})
			if !json.Valid([]byte(out)) || strings.Contains(out, "+--") {
				t.Fatalf("want a JSON fallback, got %q", out)
			}
		})
	}
}

func TestPrintDataRendersTableOutsideJSONMode(t *testing.T) {
	data := json.RawMessage(`[{"id":12345678,"name":"High CPU","overall_state":"Alert","type":"metric alert"}]`)
	out, _ := capture(t, func() {
		if err := PrintData("monitors.list", data, false, ""); err != nil {
			t.Errorf("PrintData: %v", err)
		}
	})
	for _, want := range []string{"ID", "NAME", "STATUS", "TYPE", "12345678", "High CPU", "Alert", "metric alert"} {
		if !strings.Contains(out, want) {
			t.Errorf("table is missing %q:\n%s", want, out)
		}
	}
	if json.Valid([]byte(out)) {
		t.Fatalf("want a table, got JSON: %s", out)
	}
}

func TestPrintDataInvalidJSONIsAnError(t *testing.T) {
	var err error
	capture(t, func() { err = PrintData("x", json.RawMessage(`{"a":`), true, "") })
	if err == nil || !strings.Contains(err.Error(), "json encode") {
		t.Fatalf("want a json encode error, got %v", err)
	}
}

func TestPrintError(t *testing.T) {
	out, errOut := capture(t, func() { PrintError("not found", 404) })
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	if got["ok"] != false || got["error"] != "not found" || got["status_code"] != float64(404) {
		t.Fatalf("unexpected envelope: %v", got)
	}
	if errOut != "" {
		t.Fatalf("PrintError must write to stdout only, stderr got %q", errOut)
	}

	// No HTTP status (a local error): the key is left out, not sent as 0.
	out, _ = capture(t, func() { PrintError("bad flag", 0) })
	if strings.Contains(out, "status_code") {
		t.Fatalf("status_code must be omitted without a status: %s", out)
	}
}

func TestPrintJSONValue(t *testing.T) {
	out, _ := capture(t, func() {
		if err := PrintJSONValue(map[string]any{"b": 1, "a": []string{"x"}}); err != nil {
			t.Errorf("PrintJSONValue: %v", err)
		}
	})
	want := "{\n  \"a\": [\n    \"x\"\n  ],\n  \"b\": 1\n}\n"
	if out != want {
		t.Fatalf("got %q, want %q", out, want)
	}

	var err error
	capture(t, func() { err = PrintJSONValue(func() {}) })
	if err == nil {
		t.Fatal("an unencodable value must be an error")
	}
}

func TestApplyFilter(t *testing.T) {
	data := json.RawMessage(`{"data":[{"id":"a","attributes":{"n":1}},{"id":"b","attributes":{"n":2}}],"meta":{"s":"x y"}}`)
	cases := []struct{ name, path, want string }{
		{"empty path returns the input", "", string(data)},
		{"array projection", "data.#.id", `["a","b"]`},
		{"index", "data.1.attributes.n", `2`},
		{"string keeps its quotes", "meta.s", `"x y"`},
		{"object", "data.0.attributes", `{"n":1}`},
		{"count", "data.#", `2`},
		{"missing path is null", "nope", `null`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got json.RawMessage
			var err error
			capture(t, func() { got, err = ApplyFilter(data, tc.path) })
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
}

// The gjson cheat sheet goes to stderr, only when a filter misses against data
// that had something to match, and only once per process.
func TestApplyFilterCheatSheet(t *testing.T) {
	data := json.RawMessage(`[{"id":1}]`)

	helpersCheatSheetOnce = sync.Once{}
	out, errOut := capture(t, func() {
		for i := 0; i < 3; i++ {
			if _, err := ApplyFilter(data, ".[].id"); err != nil { // jq syntax: matches nothing
				t.Errorf("ApplyFilter: %v", err)
			}
		}
	})
	if out != "" {
		t.Fatalf("the hint must never reach stdout: %q", out)
	}
	if n := strings.Count(errOut, "--jq uses gjson path syntax"); n != 1 {
		t.Fatalf("want the hint exactly once, got %d:\n%s", n, errOut)
	}

	for _, tc := range []struct{ name, data, path string }{
		{"filter matched", `[{"id":1}]`, "#.id"},
		{"empty array input", `[]`, "#.id"},
		{"empty object input", `{}`, "data"},
		{"null input", `null`, "data"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			helpersCheatSheetOnce = sync.Once{}
			_, errOut := capture(t, func() {
				if _, err := ApplyFilter(json.RawMessage(tc.data), tc.path); err != nil {
					t.Errorf("ApplyFilter: %v", err)
				}
			})
			if errOut != "" {
				t.Fatalf("no hint expected, got %q", errOut)
			}
		})
	}
}
