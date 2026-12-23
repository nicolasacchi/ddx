package main

import (
	"runtime/debug"
	"testing"
)

func TestResolveVersion(t *testing.T) {
	mod := func(v string) *debug.BuildInfo { return &debug.BuildInfo{Main: debug.Module{Version: v}} }
	cases := []struct {
		name    string
		stamped string
		info    *debug.BuildInfo
		ok      bool
		want    string
	}{
		{"stamped by make or goreleaser", "v0.4.0", mod("v0.3.0"), true, "v0.4.0"},
		{"go install module@version", "dev", mod("v0.4.0"), true, "v0.4.0"},
		{"go install with nothing stamped at all", "", mod("v0.4.0"), true, "v0.4.0"},
		{"go build in a checkout without VCS info", "dev", mod("(devel)"), true, "dev"},
		{"empty module version", "dev", mod(""), true, "dev"},
		{"no build info", "dev", nil, false, "dev"},
		{"build info flagged unavailable", "dev", mod("v0.4.0"), false, "dev"},
	}
	for _, tc := range cases {
		if got := resolveVersion(tc.stamped, tc.info, tc.ok); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
