package supervision

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

var (
	// parkDefault: how long a task is parked when the review gives no time; parkMin and parkMax bound the time it gives.
	parkDefault = 24 * time.Hour
	parkMin     = time.Minute
	parkMax     = 30 * 24 * time.Hour
)

// ParseParkUntil reads a park's time: a duration ("3d", "36h", "2d12h", "90m") or an RFC 3339 time; "" is parkDefault
// from now. It must be parkMin to parkMax ahead.
func ParseParkUntil(raw string, now time.Time) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return now.Add(parkDefault).UTC(), nil
	}
	var at time.Time
	if d, ok := parkDuration(raw); ok {
		at = now.Add(d)
	} else if t, err := time.Parse(time.RFC3339, raw); err == nil {
		at = t
	} else {
		return time.Time{}, fmt.Errorf("until %q: give a duration such as 3d, 36h or 90m, or an RFC 3339 time", raw)
	}
	if d := at.Sub(now); d < parkMin || d > parkMax {
		return time.Time{}, fmt.Errorf("until %q: must be between 1 minute and 30 days from now", raw)
	}
	return at.UTC(), nil
}

// parkDuration reads a duration that may count days ("3d", "2d12h"), which time.ParseDuration does not.
func parkDuration(raw string) (time.Duration, bool) {
	days, rest, hasDays := strings.Cut(raw, "d")
	if !hasDays {
		d, err := time.ParseDuration(raw)
		return d, err == nil
	}
	n, err := strconv.Atoi(days)
	if err != nil || n < 0 || n > 365 {
		return 0, false
	}
	d := time.Duration(n) * 24 * time.Hour
	if rest != "" {
		more, err := time.ParseDuration(rest)
		if err != nil || more < 0 {
			return 0, false
		}
		d += more
	}
	return d, true
}
