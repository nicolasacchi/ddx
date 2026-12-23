package timeparse

import (
	"strings"
	"testing"
	"time"
)

// fixed is the clock every test runs against.
var fixed = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

func freeze(t *testing.T) {
	t.Helper()
	orig := now
	now = func() time.Time { return fixed }
	t.Cleanup(func() { now = orig })
}

func TestParse(t *testing.T) {
	freeze(t)
	n := fixed.Unix()
	cases := []struct {
		in   string
		want int64
	}{
		// now
		{"", n},
		{"now", n},
		{"  now  ", n},
		// bare durations are look-backs
		{"1h", n - 3600},
		{"5m", n - 300},
		{"30s", n - 30},
		{"24h", n - 86400},
		{"7d", n - 7*86400},
		{"2w", n - 14*86400},
		{"1.5h", n - 5400},
		{"1 hour", n - 3600},
		{"2 days", n - 2*86400},
		{"15min", n - 900},
		{"1h30m", n - 5400},
		{"2m30s", n - 150},
		// explicit anchors
		{"now-1h", n - 3600},
		{"now-7d", n - 7*86400},
		{"now+1h", n + 3600},
		{"now+2d", n + 2*86400},
		{"now-1h30m", n - 5400},
		// RFC3339
		{"2026-03-19T09:00:00Z", time.Date(2026, 3, 19, 9, 0, 0, 0, time.UTC).Unix()},
		{"2026-03-19T09:00:00+02:00", time.Date(2026, 3, 19, 7, 0, 0, 0, time.UTC).Unix()},
		// zone-less absolute forms are UTC
		{"2026-12-01", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).Unix()},
		{"2026-12-01T08:30:15", time.Date(2026, 12, 1, 8, 30, 15, 0, time.UTC).Unix()},
		{"2026-12-01 08:30:15", time.Date(2026, 12, 1, 8, 30, 15, 0, time.UTC).Unix()},
		{"2026-12-01T08:30", time.Date(2026, 12, 1, 8, 30, 0, 0, time.UTC).Unix()},
		{"2026-12-01 08:30", time.Date(2026, 12, 1, 8, 30, 0, 0, time.UTC).Unix()},
		{"2026-12-01T08", time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC).Unix()},
		{"2026-12-01 08", time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC).Unix()},
		// epochs: a bare number is never a duration
		{"0", 0},
		{"1700000000", 1700000000},
		{"1700000000000", 1700000000}, // milliseconds
		{"1000000000000", 1000000000000},
		{"1000000000001", 1000000000},
	}
	for _, tc := range cases {
		got, err := Parse(tc.in)
		if err != nil {
			t.Errorf("Parse(%q): unexpected error %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("Parse(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestParseErrors(t *testing.T) {
	freeze(t)
	for _, in := range []string{
		"yesterday",
		"1x",
		"h",
		"now-",
		"now-abc",
		"now+",
		"now*2h",
		"2026-13-45",
		"2026-12-01T25:00:00Z",
		"1h-30m",
		"-1h",
		"1.2.3h",
	} {
		if got, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) = %d, want an error", in, got)
		}
	}
	_, err := Parse("yesterday")
	if err == nil || !strings.Contains(err.Error(), `cannot parse time "yesterday"`) {
		t.Errorf("error should quote the input, got %v", err)
	}
	_, err = Parse("now-abc")
	if err == nil || !strings.Contains(err.Error(), `parse relative time "now-abc"`) {
		t.Errorf("relative error should quote the input, got %v", err)
	}
}

func TestParseMillis(t *testing.T) {
	freeze(t)
	got, err := ParseMillis("1h")
	if err != nil {
		t.Fatal(err)
	}
	if want := (fixed.Unix() - 3600) * 1000; got != want {
		t.Errorf("ParseMillis(1h) = %d, want %d", got, want)
	}
	if got, _ := ParseMillis("1700000000000"); got != 1700000000000 {
		t.Errorf("ParseMillis(epoch ms) = %d", got)
	}
	if _, err := ParseMillis("nope"); err == nil {
		t.Error("ParseMillis(nope): want an error")
	}
}

func TestParseDuration(t *testing.T) {
	cases := []struct {
		in   string
		want time.Duration
	}{
		{"1s", time.Second},
		{"10sec", 10 * time.Second},
		{"1second", time.Second},
		{"3seconds", 3 * time.Second},
		{"5m", 5 * time.Minute},
		{"5min", 5 * time.Minute},
		{"1minute", time.Minute},
		{"2minutes", 2 * time.Minute},
		{"1h", time.Hour},
		{"1hr", time.Hour},
		{"1hour", time.Hour},
		{"3hours", 3 * time.Hour},
		{"1d", 24 * time.Hour},
		{"1day", 24 * time.Hour},
		{"2days", 48 * time.Hour},
		{"1w", 7 * 24 * time.Hour},
		{"1week", 7 * 24 * time.Hour},
		{"2weeks", 14 * 24 * time.Hour},
		{"0.5h", 30 * time.Minute},
		{"1.5d", 36 * time.Hour},
		{" 2h ", 2 * time.Hour},
		{"1h30m", 90 * time.Minute},
		{"1h30m15s", 90*time.Minute + 15*time.Second},
		{"0s", 0},
	}
	for _, tc := range cases {
		got, err := ParseDuration(tc.in)
		if err != nil {
			t.Errorf("ParseDuration(%q): unexpected error %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseDuration(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}

	for in, wantErr := range map[string]string{
		"":      "empty duration",
		"   ":   "empty duration",
		"h":     "no number",
		"abc":   "no number",
		"0":     "missing time unit",
		"42":    "missing time unit",
		"1.5":   "missing time unit",
		"1x":    "unknown time unit",
		"1.2.3": "invalid number",
		"1h-5m": "unknown time unit",
	} {
		_, err := ParseDuration(in)
		if err == nil || !strings.Contains(err.Error(), wantErr) {
			t.Errorf("ParseDuration(%q): want error containing %q, got %v", in, wantErr, err)
		}
	}
}
