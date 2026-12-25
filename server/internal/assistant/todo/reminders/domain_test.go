package reminders

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
)

type reminderIndex struct {
	due      []Due
	next     time.Time
	recorded []string
}

func (*reminderIndex) Ready(context.Context) bool { return true }

func (i *reminderIndex) Pending(time.Time) ([]Due, time.Time) { return i.due, i.next }

func (i *reminderIndex) Record(_ context.Context, due Due, _ time.Time) (Reminder, bool) {
	i.recorded = append(i.recorded, due.ID)
	return Reminder{Title: due.ID}, due.ID != "replaced"
}

type claims struct{ calls []string }

func (c *claims) ClaimTodoReminder(_ context.Context, id string, _, _ time.Time) (bool, error) {
	c.calls = append(c.calls, id)
	switch id {
	case "store_error":
		return false, errors.New("store unavailable")
	case "claimed_elsewhere":
		return false, nil
	default:
		return true, nil
	}
}

func TestDeliveryRequiresClaimAndCurrentDueTime(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	i := &reminderIndex{
		next: now.Add(time.Hour),
		due: []Due{
			{ID: "last", At: now},
			{ID: "claimed_elsewhere", At: now.Add(-time.Minute)},
			{ID: "store_error", At: now.Add(-2 * time.Minute)},
			{ID: "replaced", At: now.Add(-3 * time.Minute)},
			{ID: "first", At: now.Add(-4 * time.Minute)},
		},
	}
	s := &claims{}
	var delivered []string
	standby := true
	d := New(Dependencies{
		Index: i, Store: func() Store { return s }, Now: func() time.Time { return now }, Log: t.Logf,
		Standby: func(context.Context) bool { return standby },
		Notify: func(_ context.Context, due Due, _ Reminder, _ time.Time) {
			delivered = append(delivered, due.ID)
		},
	})
	if got := d.DeliverDue(t.Context(), now); !got.Equal(i.next) || len(s.calls) != 0 {
		t.Fatalf("standby reported %v and claimed %v", got, s.calls)
	}
	standby = false
	if got := d.DeliverDue(t.Context(), now); !got.Equal(i.next) {
		t.Fatalf("next due = %v, want %v", got, i.next)
	}
	if want := []string{"first", "replaced", "store_error", "claimed_elsewhere", "last"}; !reflect.DeepEqual(s.calls, want) {
		t.Errorf("claims = %v, want %v", s.calls, want)
	}
	if want := []string{"first", "replaced", "claimed_elsewhere", "last"}; !reflect.DeepEqual(i.recorded, want) {
		t.Errorf("recorded = %v, want %v", i.recorded, want)
	}
	if want := []string{"first", "last"}; !reflect.DeepEqual(delivered, want) {
		t.Errorf("delivered = %v, want %v", delivered, want)
	}
}

func TestReminderUsesLocalDueDateAndFullNotes(t *testing.T) {
	t.Parallel()
	loc := time.FixedZone("test", -5*60*60)
	r := Reminder{Title: "Example", Notes: "First line\nSecond line", DueDate: "2026-01-02"}
	at := time.Date(2026, 1, 2, 16, 0, 0, 0, loc)
	now := at.Add(9 * time.Hour)
	if title, body := r.PhoneText(i18n.En, loc, at, now); title != r.Title || body != "Was due 01-02 · First line Second line · Meant for 01-02 16:00" {
		t.Fatalf("phone reminder: %q, %q", title, body)
	}
	if _, body := r.FullText(i18n.En, loc, at, now); !strings.Contains(body, "First line\nSecond line") {
		t.Fatalf("full reminder: %q", body)
	}
	now = at.Add(7 * time.Hour)
	if _, body := r.PhoneText(i18n.En, loc, now, now); !strings.HasPrefix(body, "Due 01-02 · ") {
		t.Fatalf("same local day reminder: %q", body)
	}
}
