package reminders

import (
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/todo"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

const late = 2 * time.Minute

// Reminder contains the fields needed to format and evaluate a notification.
type Reminder struct {
	Title   string
	Notes   string
	Origin  string
	DueDate string
	DueAt   *time.Time
	Done    bool
}

func (r Reminder) PhoneText(l i18n.Lang, loc *time.Location, at, now time.Time) (title, body string) {
	return r.text(l, loc, at, now, textfmt.Clip(textfmt.OneLine(r.Notes), 120), " · ")
}

func (r Reminder) FullText(l i18n.Lang, loc *time.Location, at, now time.Time) (title, body string) {
	return r.text(l, loc, at, now, r.Notes, "\n\n")
}

func (r Reminder) text(l i18n.Lang, loc *time.Location, at, now time.Time, notes, sep string) (title, body string) {
	var parts []string
	if display, overdue := r.localDue(loc, now); display != "" {
		key := "assistant-todos.remind_due"
		if overdue {
			key = "assistant-todos.remind_overdue"
		}
		parts = append(parts, i18n.T(l, key, i18n.Args{"when": display}))
	}
	if strings.TrimSpace(notes) != "" {
		parts = append(parts, notes)
	}
	if now.Sub(at) > late {
		parts = append(parts, i18n.T(l, "assistant-todos.remind_late", i18n.Args{"when": at.In(loc).Format("01-02 15:04")}))
	}
	if len(parts) == 0 {
		parts = append(parts, i18n.T(l, "assistant-todos.remind_body"))
	}
	return textfmt.Clip(r.Title, 120), strings.Join(parts, sep)
}

func (r Reminder) localDue(loc *time.Location, now time.Time) (string, bool) {
	if r.DueAt != nil {
		return r.DueAt.In(loc).Format("01-02 15:04"), !r.Done && now.After(*r.DueAt)
	}
	display, err := time.Parse(todo.DueDateLayout, r.DueDate)
	if err != nil {
		return "", false
	}
	day, err := time.ParseInLocation(todo.DueDateLayout, r.DueDate, loc)
	return display.Format("01-02"), err == nil && !r.Done && now.After(day.AddDate(0, 0, 1).Add(-time.Second))
}
