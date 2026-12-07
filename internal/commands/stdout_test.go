package commands

import (
	"encoding/json"
	"strings"
	"testing"
)

// issueSearchResponse is a POST /api/v2/error-tracking/issues/search?include=issue
// response: results carry only counts, the issue itself is in "included".
const issueSearchResponse = `{
  "data": [
    {"id": "issue-1", "type": "error_tracking_search_result",
     "attributes": {"total_count": 82, "impacted_sessions": 12, "impacted_users": 4},
     "relationships": {"issue": {"data": {"id": "issue-1", "type": "issue"}}}},
    {"id": "issue-2", "type": "error_tracking_search_result",
     "attributes": {"total_count": 7},
     "relationships": {"issue": {"data": {"id": "issue-2", "type": "issue"}}}}
  ],
  "included": [
    {"id": "issue-2", "type": "issue",
     "attributes": {"error_type": "Timeout::Error", "error_message": "execution expired", "service": "worker", "state": "OPEN"}},
    {"id": "issue-1", "type": "issue",
     "attributes": {"error_type": "NoMethodError", "error_message": "undefined method <=> for nil", "service": "web", "state": "OPEN", "file_path": "app/models/cart.rb", "first_seen": 1700000000000}},
    {"id": "user-1", "type": "user", "attributes": {"error_type": "must not be merged", "name": "someone"}}
  ]
}`

func TestErrorTrackingSearchPrintsIssueDetails(t *testing.T) {
	for _, persona := range []string{"backend", "all"} {
		t.Run(persona, func(t *testing.T) {
			ct := &captureTransport{body: issueSearchResponse}
			stdout, err := runCLIStdout(t, ct, "error-tracking", "issues", "search", "--persona", persona, "--from", "1d", "--limit", "1")
			if err != nil {
				t.Fatal(err)
			}
			wantReqs := 1
			if persona == "all" {
				wantReqs = 3
			}
			if len(ct.reqs) != wantReqs {
				t.Fatalf("want %d requests, got %d", wantReqs, len(ct.reqs))
			}
			for _, r := range ct.reqs {
				if r.Method != "POST" || r.Path != "/api/v2/error-tracking/issues/search" || r.Query != "include=issue" {
					t.Fatalf("want POST /api/v2/error-tracking/issues/search?include=issue, got %s %s?%s", r.Method, r.Path, r.Query)
				}
			}

			var items []map[string]any
			if err := json.Unmarshal([]byte(stdout), &items); err != nil {
				t.Fatalf("stdout is not a JSON array: %v\n%s", err, stdout)
			}
			if len(items) != 1 {
				t.Fatalf("--limit 1: want 1 item, got %d", len(items))
			}
			got := items[0]
			want := map[string]any{
				"id": "issue-1", "total_count": float64(82), "impacted_sessions": float64(12),
				"error_type": "NoMethodError", "error_message": "undefined method <=> for nil",
				"service": "web", "state": "OPEN", "file_path": "app/models/cart.rb",
			}
			for k, v := range want {
				if got[k] != v {
					t.Errorf("%s = %v, want %v", k, got[k], v)
				}
			}
			if _, ok := got["name"]; ok {
				t.Errorf("attributes of a non-issue included resource were merged: %v", got)
			}
			// Printed as text, not as <=>.
			if !strings.Contains(stdout, "undefined method <=> for nil") {
				t.Errorf("message is HTML-escaped in the output:\n%s", stdout)
			}
		})
	}
}

func TestIrMergeIncludedIssues(t *testing.T) {
	t.Run("joins through the relationship, not the result id", func(t *testing.T) {
		raw := json.RawMessage(`{
			"data": [{"id": "result-9", "attributes": {"total_count": 3}, "relationships": {"issue": {"data": {"id": "issue-9"}}}}],
			"included": [{"id": "issue-9", "type": "issue", "attributes": {"service": "web"}}]}`)
		items, err := irParseIssueItems(raw)
		if err != nil {
			t.Fatal(err)
		}
		if len(items) != 1 || items[0]["service"] != "web" || items[0]["id"] != "result-9" {
			t.Fatalf("items = %v", items)
		}
	})
	t.Run("falls back to the result id without a relationship", func(t *testing.T) {
		raw := json.RawMessage(`{
			"data": [{"id": "issue-1", "attributes": {"total_count": 3}}],
			"included": [{"id": "issue-1", "type": "issue", "attributes": {"service": "web"}}]}`)
		items, err := irParseIssueItems(raw)
		if err != nil {
			t.Fatal(err)
		}
		if items[0]["service"] != "web" {
			t.Fatalf("items = %v", items)
		}
	})
	t.Run("a field of the result is never overwritten", func(t *testing.T) {
		raw := json.RawMessage(`{
			"data": [{"id": "issue-1", "attributes": {"total_count": 3, "state": "from-result"}}],
			"included": [{"id": "issue-1", "type": "issue", "attributes": {"state": "from-issue", "id": "other", "total_count": 99}}]}`)
		items, err := irParseIssueItems(raw)
		if err != nil {
			t.Fatal(err)
		}
		if items[0]["state"] != "from-result" || items[0]["id"] != "issue-1" || items[0]["total_count"] != float64(3) {
			t.Fatalf("items = %v", items)
		}
	})
	t.Run("no included list leaves the results as they are", func(t *testing.T) {
		items, err := irParseIssueItems(json.RawMessage(`{"data": [{"id": "issue-1", "attributes": {"total_count": 3}}]}`))
		if err != nil {
			t.Fatal(err)
		}
		if len(items) != 1 || len(items[0]) != 2 {
			t.Fatalf("items = %v", items)
		}
	})
	t.Run("an issue missing from included is kept, without details", func(t *testing.T) {
		raw := json.RawMessage(`{
			"data": [{"id": "issue-1", "attributes": {"total_count": 3}}, {"id": "issue-2", "attributes": {"total_count": 1}}],
			"included": [{"id": "issue-2", "type": "issue", "attributes": {"service": "web"}}]}`)
		items, err := irParseIssueItems(raw)
		if err != nil {
			t.Fatal(err)
		}
		if len(items) != 2 || items[0]["service"] != nil || items[1]["service"] != "web" {
			t.Fatalf("items = %v", items)
		}
	})
	t.Run("empty and malformed responses", func(t *testing.T) {
		items, err := irParseIssueItems(json.RawMessage(`{"data": []}`))
		if err != nil || len(items) != 0 {
			t.Fatalf("items = %v err = %v", items, err)
		}
		irMergeIncludedIssues(nil, json.RawMessage(`not json`)) // must not panic
	})
}

// What a command prints on stdout when piped: the JSON document, the --jq
// projection of it, and nothing else.
func TestStdoutIsTheJSONDocument(t *testing.T) {
	monitors := `[{"id":1,"name":"High CPU","overall_state":"Alert"},{"id":2,"name":"Disk > 90% on /var","overall_state":"OK"}]`

	t.Run("plain", func(t *testing.T) {
		stdout, err := runCLIStdout(t, &captureTransport{body: monitors}, "monitors", "list")
		if err != nil {
			t.Fatal(err)
		}
		var got []map[string]any
		if err := json.Unmarshal([]byte(stdout), &got); err != nil || len(got) != 2 {
			t.Fatalf("stdout is not the 2-monitor array: %v\n%s", err, stdout)
		}
		if !strings.Contains(stdout, `"Disk > 90% on /var"`) {
			t.Fatalf("names must print verbatim:\n%s", stdout)
		}
	})
	t.Run("--jq projection", func(t *testing.T) {
		stdout, err := runCLIStdout(t, &captureTransport{body: monitors}, "monitors", "list", "--jq", `#(overall_state=="Alert")#.name`)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Join(strings.Fields(stdout), "") != `["HighCPU"]` {
			t.Fatalf("got %s", stdout)
		}
	})
	t.Run("--jq that matches nothing prints null", func(t *testing.T) {
		stdout, err := runCLIStdout(t, &captureTransport{body: monitors}, "monitors", "list", "--jq", "data.nope")
		if err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(stdout) != "null" {
			t.Fatalf("got %q", stdout)
		}
	})
	t.Run("logs search keeps the v2 row shape", func(t *testing.T) {
		logs := `{"data":[{"id":"a","type":"log","attributes":{"status":"error","message":"GET /x?a=1&b=2 <500>"}}]}`
		stdout, err := runCLIStdout(t, &captureTransport{body: logs}, "logs", "search", "--query", "status:error", "--jq", "0.attributes.message")
		if err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(stdout) != `"GET /x?a=1&b=2 <500>"` {
			t.Fatalf("got %s", stdout)
		}
	})
}
