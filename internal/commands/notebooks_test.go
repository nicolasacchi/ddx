package commands

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestMergeNotebookCells(t *testing.T) {
	existing := json.RawMessage(`[{"id":"a"},{"id":"b"}]`)
	added := json.RawMessage(`[{"id":"c"}]`)
	got, err := mergeNotebookCells(existing, added)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `[{"id":"a"},{"id":"b"},{"id":"c"}]` {
		t.Fatalf("merged = %s", got)
	}

	// A notebook with no cells yet is fine.
	for _, empty := range []json.RawMessage{nil, json.RawMessage(`null`)} {
		got, err := mergeNotebookCells(empty, added)
		if err != nil || string(got) != `[{"id":"c"}]` {
			t.Fatalf("empty existing: %s, %v", got, err)
		}
	}
}

func TestMergeNotebookCellsErrorsInsteadOfWipingCells(t *testing.T) {
	// Malformed existing cells must not be treated as empty (the PUT would wipe them).
	if _, err := mergeNotebookCells(json.RawMessage(`{"not":"an array"}`), json.RawMessage(`[{"id":"c"}]`)); err == nil {
		t.Fatal("expected error for malformed existing cells")
	}
	// A non-array --cells with --append is an error, not a silent no-op.
	if _, err := mergeNotebookCells(json.RawMessage(`[{"id":"a"}]`), json.RawMessage(`{"id":"c"}`)); err == nil {
		t.Fatal("expected error for non-array --cells")
	}
}

func TestExtractWithMetaTruncationHint(t *testing.T) {
	full := json.RawMessage(`{"data":[{"a":1},{"a":2}],"meta":{"page":{"after":"cursor"}}}`)
	cases := []struct {
		name, cmd string
		raw       json.RawMessage
		limit     int
		want      string // substring; "" means no output at all
	}{
		{"full page with cursor (logs)", "logs", full, 2, `logs: showing 2, more results exist; raise --limit or use "logs aggregate" for counts`},
		{"full page with cursor (rum)", "rum", full, 2, `"rum aggregate"`},
		{"no aggregate sibling", "spans", full, 2, "spans: showing 2, more results exist; raise --limit\n"},
		{"fewer rows than limit", "logs", full, 5, ""},
		{"no cursor", "logs", json.RawMessage(`{"data":[{"a":1},{"a":2}]}`), 2, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			out := extractWithMetaTo(&buf, tc.raw, tc.cmd, tc.limit)
			if !strings.HasPrefix(string(out), "[") {
				t.Fatalf("data not unwrapped: %s", out)
			}
			if tc.want == "" {
				if buf.Len() != 0 {
					t.Fatalf("unexpected stderr: %q", buf.String())
				}
				return
			}
			if !strings.Contains(buf.String(), tc.want) {
				t.Fatalf("stderr = %q, want substring %q", buf.String(), tc.want)
			}
		})
	}
}
