package todoread

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// The to-do tools' argument readers: an optional text, a time the model wrote, and a reminder. They moved here from
// the assistant's todo tools unchanged.

// ParseWhen reads RFC 3339, a local clock time or 30m / 2h / 1d from now: the schedules' reader (schedcron.ParseWhen),
// handed in so this package depends on no other domain.
type ParseWhen func(v string, now time.Time, loc *time.Location) (time.Time, error)

// ReadTime reads a time the model wrote, in the user's time zone loc: a day "2006-01-02" (its start; day true), a
// moment in RFC 3339 or "2006-01-02 15:04", or 30m / 2h / 1d from now.
func ReadTime(v string, now time.Time, loc *time.Location, parse ParseWhen) (time.Time, bool, error) {
	v = strings.TrimSpace(v)
	if d, err := time.ParseInLocation(listDay, v, loc); err == nil {
		return d, true, nil
	}
	if t, err := time.ParseInLocation("2006-01-02T15:04", v, loc); err == nil {
		return t, false, nil
	}
	t, err := parse(v, now, loc)
	return t, false, err
}

// SetRemind sets reminder v ("" clears it) into e; a moment past by more than a minute is refused (a wrong year or
// time zone, most likely), as is a day without a time. layout writes a refused moment.
func SetRemind(e *managerstore.TodoEdit, v string, now time.Time, loc *time.Location, layout string, parse ParseWhen) error {
	if strings.TrimSpace(v) == "" {
		e.RemindAt = nil
		return nil
	}
	e.SetRemind = true
	at, day, err := ReadTime(v, now, loc, parse)
	if err != nil {
		return fmt.Errorf("remind: %w", err)
	}
	if day {
		return fmt.Errorf("remind %q is a day: give the time too (2026-11-12 09:00 or RFC 3339)", v)
	}
	if at.Before(now.Add(-time.Minute)) {
		return fmt.Errorf("remind %s is in the past (now is %s)", at.In(loc).Format(layout), now.In(loc).Format(layout))
	}
	u := at.UTC()
	e.RemindAt = &u
	return nil
}

// OptionalText reads an optional string argument: set false when it is left out, "" for null.
func OptionalText(raw json.RawMessage, name string) (string, bool, error) {
	if raw == nil {
		return "", false, nil
	}
	if string(raw) == "null" {
		return "", true, nil
	}
	var v string
	if err := json.Unmarshal(raw, &v); err != nil {
		return "", false, fmt.Errorf("%s must be a string (or null to clear it)", name)
	}
	return v, true, nil
}
