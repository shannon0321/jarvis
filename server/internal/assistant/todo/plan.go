package todo

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// DueDateLayout is the format of a calendar day in a Todo's due_date.
const DueDateLayout = "2006-01-02"

// PlanInput is the plan in a POST or PATCH body: due_at (RFC 3339) or due_date (YYYY-MM-DD), remind_at (RFC 3339),
// priority. A field left out is kept, null (or "") clears it.
type PlanInput struct {
	DueAt    json.RawMessage `json:"due_at"`
	DueDate  json.RawMessage `json:"due_date"`
	RemindAt json.RawMessage `json:"remind_at"`
	Priority *string         `json:"priority"`
}

// Apply puts the plan into e; an error says which field could not be read.
func (p PlanInput) Apply(e *managerstore.TodoEdit) error {
	if p.DueAt != nil || p.DueDate != nil {
		at, err := optionalField(p.DueAt, "due_at", func(s string) (time.Time, error) { return time.Parse(time.RFC3339, s) })
		if err != nil {
			return err
		}
		day, err := optionalField(p.DueDate, "due_date", func(s string) (time.Time, error) { return time.Parse(DueDateLayout, s) })
		if err != nil {
			return err
		}
		if at != nil && day != nil {
			return errors.New("give due_at or due_date, not both")
		}
		e.SetDue, e.DueAt, e.DueDate = true, utcPtr(at), day
	}
	if p.RemindAt != nil {
		at, err := optionalField(p.RemindAt, "remind_at", func(s string) (time.Time, error) { return time.Parse(time.RFC3339, s) })
		if err != nil {
			return err
		}
		e.SetRemind, e.RemindAt = true, utcPtr(at)
	}
	if p.Priority != nil {
		pr, err := todoPriority(*p.Priority)
		if err != nil {
			return err
		}
		e.Priority = &pr
	}
	return nil
}

// optionalField reads a JSON string field with parse: nil for null or "".
func optionalField(raw json.RawMessage, name string, parse func(string) (time.Time, error)) (*time.Time, error) {
	if raw == nil || string(raw) == "null" {
		return nil, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("%s must be a string or null", name)
	}
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	t, err := parse(strings.TrimSpace(s))
	if err != nil {
		return nil, fmt.Errorf("can't read %s %q", name, s)
	}
	return &t, nil
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// todoPriority is priority as it is stored: "" for normal (or none given), high, low.
func todoPriority(p string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "", "normal":
		return "", nil
	case managerstore.PriorityHigh:
		return managerstore.PriorityHigh, nil
	case managerstore.PriorityLow:
		return managerstore.PriorityLow, nil
	}
	return "", fmt.Errorf("priority must be high, normal or low, not %q", p)
}
