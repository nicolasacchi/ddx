package commands

import "testing"

func TestBuildSLOHistoryParamsEpochSeconds(t *testing.T) {
	p := buildSLOHistoryParams(1796203033, 1796203933)
	if got := p.Get("from_ts"); got != "1796203033" {
		t.Errorf("from_ts = %q, want epoch seconds", got)
	}
	if got := p.Get("to_ts"); got != "1796203933" {
		t.Errorf("to_ts = %q, want epoch seconds", got)
	}
}
