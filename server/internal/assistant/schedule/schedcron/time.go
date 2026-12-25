package schedcron

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

// HHMM matches a 24-hour clock time ("09:00", "21:30").
var HHMM = lazyre.New(`^([01]?\d|2[0-3]):([0-5]\d)$`)

// NextDaily returns the first daily occurrence strictly after after in loc.
func NextDaily(hhmmStr string, weekdays []int, after time.Time, loc *time.Location) time.Time {
	m := HHMM.FindStringSubmatch(hhmmStr)
	if m == nil {
		return time.Time{}
	}
	hh, _ := strconv.Atoi(m[1])
	mm, _ := strconv.Atoi(m[2])
	at := after.In(loc)
	for i := 0; i < 8; i++ {
		wall := time.Date(at.Year(), at.Month(), at.Day()+i, hh, mm, 0, 0, time.UTC)
		d := WallInstant(wall, loc)
		if !d.After(after) {
			continue
		}
		wd := int(wall.Weekday())
		if wd == 0 {
			wd = 7
		}
		if len(weekdays) == 0 || slices.Contains(weekdays, wd) {
			return d
		}
	}
	return time.Time{}
}

// Relative reads "30m" / "2h" / "1d".
func Relative(s string) (time.Duration, bool) {
	s = strings.TrimSpace(s)
	if n, ok := strings.CutSuffix(s, "d"); ok {
		if d, err := strconv.Atoi(n); err == nil {
			if d < 0 || int64(d) > math.MaxInt64/int64(24*time.Hour) {
				return 0, false
			}
			return time.Duration(d) * 24 * time.Hour, true
		}
	}
	if d, err := time.ParseDuration(s); err == nil {
		return d, true
	}
	return 0, false
}

// ParseWhen reads RFC 3339, local clock time, or relative "30m" / "2h" / "1d".
func ParseWhen(s string, now time.Time, loc *time.Location) (time.Time, error) {
	s = strings.TrimSpace(s)
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02T15:04:05", s, loc); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02 15:04", s, loc); err == nil {
		return t, nil
	}
	if d, ok := Relative(s); ok {
		return now.Add(d), nil
	}
	return time.Time{}, fmt.Errorf("can't read time %q: use RFC 3339 (2026-10-27T09:50:00+08:00) or 30m / 2h / 1d", s)
}

// UntilIn parses an optional end time from raw JSON.
func UntilIn(v json.RawMessage, now time.Time, loc *time.Location) (at time.Time, has, clear bool, err error) {
	if len(v) == 0 {
		return time.Time{}, false, false, nil
	}
	if bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
		return time.Time{}, true, true, nil
	}
	var s string
	if err := json.Unmarshal(v, &s); err != nil || strings.TrimSpace(s) == "" {
		return time.Time{}, true, false, errors.New("until must be an RFC 3339 time, or 30m / 2h / 1d")
	}
	at, err = ParseWhen(s, now, loc)
	if err != nil {
		return time.Time{}, true, false, err
	}
	return at.UTC(), true, false, nil
}

// EveryText formats an interval in minutes ("30 minutes", "2 hours").
func EveryText(minutes int) string {
	if minutes == 60 {
		return "1 hour"
	}
	if minutes%60 == 0 {
		return fmt.Sprintf("%d hours", minutes/60)
	}
	if minutes == 1 {
		return "1 minute"
	}
	return fmt.Sprintf("%d minutes", minutes)
}

// WeekdayText formats ISO weekdays (1=Mon..7=Sun).
func WeekdayText(ds []int) string {
	if len(ds) == 0 || len(ds) == 7 {
		return "every day"
	}
	if len(ds) == 5 && !slices.Contains(ds, 6) && !slices.Contains(ds, 7) {
		return "weekdays"
	}
	names := []string{"", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"}
	var out []string
	for _, d := range ds {
		if d >= 1 && d <= 7 {
			out = append(out, names[d])
		}
	}
	return strings.Join(out, "/")
}

// Until formats the remaining duration until t.
func Until(t time.Time) string {
	d := time.Until(t).Round(time.Minute)
	switch {
	case d < time.Hour:
		return fmt.Sprintf("in %d min", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("in %.1f h", d.Hours())
	}
	return fmt.Sprintf("in %d days", int(d.Hours()/24))
}

// HumanDuration formats a positive duration ("25 min", "3 h", "2 days").
func HumanDuration(d time.Duration) string {
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h", int(d.Hours()))
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24))
}
