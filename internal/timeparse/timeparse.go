package timeparse

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// now is the clock; tests replace it.
var now = time.Now

// absoluteLayouts are the zone-less absolute forms accepted besides RFC3339.
// They are read as UTC.
var absoluteLayouts = []string{
	"2006-01-02",
	"2006-01-02T15:04:05",
	"2006-01-02 15:04:05",
	"2006-01-02T15:04",
	"2006-01-02 15:04",
	"2006-01-02T15",
	"2006-01-02 15",
}

// Parse converts a time string to a Unix timestamp in seconds.
// Supports:
//   - Relative: "1h", "5m", "24h", "7d", "30d", "1h30m" (now-X), "now-1h", "now+1h"
//   - Absolute: RFC3339 ("2026-03-19T09:00:00Z"), or a zone-less date / date-time
//     read as UTC ("2026-03-19", "2026-03-19T09:00:00", "2026-03-19 09:00",
//     "2026-03-19T09")
//   - Unix: epoch seconds or milliseconds (a bare number is always an epoch,
//     never a duration: "0" is 1970-01-01, not "now")
//   - Special: "now"
func Parse(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" || s == "now" {
		return now().Unix(), nil
	}

	// "now-1h" / "now+1h" style
	if strings.HasPrefix(s, "now-") || strings.HasPrefix(s, "now+") {
		dur, err := parseDuration(s[4:])
		if err != nil {
			return 0, fmt.Errorf("parse relative time %q: %w", s, err)
		}
		if s[3] == '-' {
			dur = -dur
		}
		return now().Add(dur).Unix(), nil
	}

	// Pure relative like "1h", "7d" (treated as now-X)
	if dur, err := parseDuration(s); err == nil {
		return now().Add(-dur).Unix(), nil
	}

	// RFC3339
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.Unix(), nil
	}

	// Zone-less date or date-time, read as UTC
	for _, layout := range absoluteLayouts {
		if t, err := time.ParseInLocation(layout, s, time.UTC); err == nil {
			return t.Unix(), nil
		}
	}

	// Unix timestamp
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		// If > 1e12, it's milliseconds
		if n > 1e12 {
			return n / 1000, nil
		}
		return n, nil
	}

	return 0, fmt.Errorf("cannot parse time %q: use relative (1h, 7d, now-2h), RFC3339, a UTC date (2026-03-19) or hour (2026-03-19T09), or a Unix timestamp", s)
}

// ParseMillis is like Parse but returns milliseconds.
func ParseMillis(s string) (int64, error) {
	secs, err := Parse(s)
	if err != nil {
		return 0, err
	}
	return secs * 1000, nil
}

// ParseDuration parses a bare duration string ("1h", "5m", "24h", "7d",
// "30d", "1w", "1h30m", ...) into a time.Duration, with no "now" anchoring applied.
// Exported so callers that need the magnitude of a bare duration without
// Parse's default past-anchoring (now-X) can reuse the same unit handling
// (s/m/h/d/w plus compound Go durations) instead of duplicating it.
func ParseDuration(s string) (time.Duration, error) {
	return parseDuration(s)
}

func parseDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("empty duration")
	}

	// Find where the number ends and the unit begins
	i := 0
	for i < len(s) && (s[i] >= '0' && s[i] <= '9' || s[i] == '.') {
		i++
	}
	if i == 0 {
		return 0, fmt.Errorf("no number in duration %q", s)
	}

	numStr := s[:i]
	unit := strings.TrimSpace(s[i:])

	num, err := strconv.ParseFloat(numStr, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid number in %q: %w", s, err)
	}

	switch unit {
	case "s", "sec", "second", "seconds":
		return time.Duration(num * float64(time.Second)), nil
	case "m", "min", "minute", "minutes":
		return time.Duration(num * float64(time.Minute)), nil
	case "h", "hr", "hour", "hours":
		return time.Duration(num * float64(time.Hour)), nil
	case "d", "day", "days":
		return time.Duration(num * 24 * float64(time.Hour)), nil
	case "w", "week", "weeks":
		return time.Duration(num * 7 * 24 * float64(time.Hour)), nil
	case "":
		// A bare number is an epoch timestamp, never a duration.
		return 0, fmt.Errorf("missing time unit in %q", s)
	default:
		// Compound Go durations ("1h30m", "2m30s").
		if d, err := time.ParseDuration(s); err == nil && d >= 0 {
			return d, nil
		}
		return 0, fmt.Errorf("unknown time unit %q in %q", unit, s)
	}
}
