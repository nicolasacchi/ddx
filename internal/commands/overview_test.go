package commands

import (
	"encoding/json"
	"testing"
)

func TestOverviewErrorsBodyOnlyDocumentedFields(t *testing.T) {
	body := overviewErrorsBody(10, 20)
	attrs := body["data"].(map[string]any)["attributes"].(map[string]any)
	for _, k := range []string{"sort", "limit"} {
		if _, ok := attrs[k]; ok {
			t.Fatalf("attributes must not carry undocumented %q: %v", k, attrs)
		}
	}
	if attrs["order_by"] != "TOTAL_COUNT" {
		t.Fatalf("order_by = %v, want TOTAL_COUNT", attrs["order_by"])
	}
	if attrs["persona"] != "BACKEND" {
		t.Fatalf("persona = %v, want BACKEND", attrs["persona"])
	}
	if attrs["from"] != int64(10000) || attrs["to"] != int64(20000) {
		t.Fatalf("from/to = %v/%v, want epoch ms", attrs["from"], attrs["to"])
	}
}

func TestOverviewTopErrorCountCapsAtFive(t *testing.T) {
	if got := overviewTopErrorCount(json.RawMessage(`[1,2,3,4,5,6,7,8]`)); got != 5 {
		t.Fatalf("count = %d, want 5", got)
	}
	if got := overviewTopErrorCount(json.RawMessage(`[1,2]`)); got != 2 {
		t.Fatalf("count = %d, want 2", got)
	}
}
