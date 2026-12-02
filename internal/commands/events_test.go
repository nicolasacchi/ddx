package commands

import "testing"

func TestEventsListQueryDefaultsToStar(t *testing.T) {
	if got := eventsListCmd.Flags().Lookup("query").DefValue; got != "*" {
		t.Fatalf("events list --query default = %q, want *", got)
	}
	if got := eventsSearchCmd.Flags().Lookup("query").DefValue; got != "" {
		t.Fatalf("events search --query default = %q, want empty (required)", got)
	}
	if eventsListQuery != "*" {
		t.Fatalf("eventsListQuery = %q, want * (not reset by search flag)", eventsListQuery)
	}
}

func TestEventsSearchBody(t *testing.T) {
	body := eventsSearchBody("*", "-timestamp", 1, 2, 7)
	if q := body["filter"].(map[string]any)["query"]; q != "*" {
		t.Fatalf("query = %v", q)
	}
	if l := body["page"].(map[string]any)["limit"]; l != 7 {
		t.Fatalf("limit = %v", l)
	}
}
