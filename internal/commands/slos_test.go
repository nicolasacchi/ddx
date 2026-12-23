package commands

import "testing"

func TestBuildSLOHistoryParamsEpochSeconds(t *testing.T) {
	p := buildSLOHistoryParams(1700000000, 1700000900)
	if got := p.Get("from_ts"); got != "1700000000" {
		t.Errorf("from_ts = %q, want epoch seconds", got)
	}
	if got := p.Get("to_ts"); got != "1700000900" {
		t.Errorf("to_ts = %q, want epoch seconds", got)
	}
}
