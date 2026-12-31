package inboxview

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// An item's state is read from the Inbox core and its triage record together: an item the core has not filed is
// open, a filed one whose record says handled is handled, and every other filed one is archived (so the items filed
// before records were kept read as archived). Marking writes the record first and files or reopens the item after:
// should the second step fail, the item reads as it did and the mark can simply be made again.

const (
	maxNoteRunes = 500
	maxByLen     = 64
	maxLinkLen   = 128
)

// Mark is how an item was dealt with. Nil fields keep what the record holds; an empty string clears it.
type Mark struct {
	State           string  `json:"state"`
	TriageNote      *string `json:"triage_note,omitempty"`
	HandledBy       string  `json:"handled_by,omitempty"`
	LinkedA2ATaskID *string `json:"linked_a2a_task_id,omitempty"`
	LinkedTodoID    *string `json:"linked_todo_id,omitempty"`
}

var errInvalidMark = errors.New("invalid mark")

type markError struct{ msg string }

func (e markError) Error() string { return e.msg }
func (e markError) Unwrap() error { return errInvalidMark }

func badMark(msg string) error { return markError{msg} }

func (d *Domain) store() Store {
	if d.d.Store == nil {
		return nil
	}
	return d.d.Store()
}

func (d *Domain) now() time.Time {
	if d.d.Now != nil {
		return d.d.Now().UTC()
	}
	return time.Now().UTC()
}

// triage fills each item's state and triage record.
func (d *Domain) triage(ctx context.Context, items []Item) error {
	records := map[string]managerstore.InboxTriage{}
	if st := d.store(); st != nil && len(items) > 0 {
		ids := make([]string, len(items))
		for i, it := range items {
			ids[i] = it.ID
		}
		var err error
		if records, err = st.InboxTriages(ctx, ids); err != nil {
			return err
		}
	}
	for i := range items {
		it := &items[i]
		t, ok := records[it.ID]
		switch {
		case it.DoneAt == nil:
			it.State = StateOpen
		case ok && t.State == StateHandled:
			it.State = StateHandled
		default:
			it.State = StateArchived
		}
		if ok {
			it.TriageNote, it.HandledBy, it.HandledAt = t.TriageNote, t.HandledBy, t.HandledAt
			it.LinkedA2ATaskID, it.LinkedTodoID = t.LinkedA2ATaskID, t.LinkedTodoID
		}
		if it.LinkedTodoID == "" {
			it.LinkedTodoID = it.TodoID
		}
	}
	return nil
}

func checkLink(name string, v *string) error {
	if v == nil {
		return nil
	}
	*v = strings.TrimSpace(*v)
	if len(*v) > maxLinkLen || strings.ContainsFunc(*v, func(r rune) bool { return r < 0x20 || r == ' ' }) {
		return badMark(name + " must be an id of at most 128 characters")
	}
	return nil
}

// Mark records how item id was dealt with and files or reopens it to match: handled and archived file it, open
// reopens it. by is who marks it when the mark names nobody ("owner" from the app, "assistant" from a tool).
func (d *Domain) Mark(ctx context.Context, id string, m Mark, by string) (Detail, error) {
	if d.agent != "" && (m.State == StateOpen || m.HandledBy != "" || m.LinkedTodoID != nil || m.LinkedA2ATaskID != nil) {
		return Detail{}, badMark("a specialist may only file delivered items and leave a note")
	}
	if m.State != StateOpen && m.State != StateHandled && m.State != StateArchived {
		return Detail{}, badMark("state must be open, handled or archived")
	}
	if m.TriageNote != nil {
		note := strings.Join(strings.Fields(*m.TriageNote), " ")
		if utf8.RuneCountInString(note) > maxNoteRunes {
			return Detail{}, badMark("triage_note must be at most 500 characters")
		}
		m.TriageNote = &note
	}
	m.HandledBy = strings.TrimSpace(m.HandledBy)
	if len(m.HandledBy) > maxByLen || strings.ContainsFunc(m.HandledBy, func(r rune) bool { return r < 0x20 }) {
		return Detail{}, badMark("handled_by must be at most 64 characters")
	}
	if err := checkLink("linked_a2a_task_id", m.LinkedA2ATaskID); err != nil {
		return Detail{}, err
	}
	if err := checkLink("linked_todo_id", m.LinkedTodoID); err != nil {
		return Detail{}, err
	}
	v, ok := d.Get(ctx, id)
	if !ok || v.folded {
		return Detail{}, errNoItem
	}
	if st := d.store(); st != nil {
		now := d.now()
		rec := managerstore.InboxTriage{ItemID: v.ID, State: m.State, TriageNote: v.TriageNote, HandledBy: v.HandledBy,
			HandledAt: v.HandledAt, LinkedA2ATaskID: v.LinkedA2ATaskID, LinkedTodoID: v.LinkedTodoID, UpdatedAt: now}
		if d.agent != "" {
			rec.ExpectedLast = &v.last
		}
		if rec.LinkedTodoID == v.TodoID {
			rec.LinkedTodoID = "" // the core's own link is read from the item
		}
		if m.TriageNote != nil {
			rec.TriageNote = *m.TriageNote
		}
		if m.LinkedA2ATaskID != nil {
			rec.LinkedA2ATaskID = *m.LinkedA2ATaskID
		}
		if m.LinkedTodoID != nil {
			rec.LinkedTodoID = *m.LinkedTodoID
		}
		switch {
		case m.State == StateHandled && (v.State != StateHandled || m.HandledBy != ""):
			rec.HandledBy, rec.HandledAt = cmpOr(m.HandledBy, by), &now
		case m.State == StateOpen:
			rec.HandledBy, rec.HandledAt = "", nil
		}
		if err := st.PutInboxTriage(ctx, rec); err != nil {
			return Detail{}, err
		}
	}
	if done := m.State != StateOpen; done != (v.DoneAt != nil) {
		var err error
		if d.agent != "" {
			err = d.d.Handle(ctx, v.ID, v.version)
		} else {
			err = d.d.Book.SetInboxItemDone(ctx, id, done)
		}
		if err != nil {
			return Detail{}, err
		}
	}
	out, ok := d.Get(ctx, id)
	if !ok {
		return Detail{}, errNoItem
	}
	return out, nil
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// LinkA2A records on item id the task delegated for it (assistant/peera2a). A completed task marks the item handled
// by handledBy with the peer's summary as its note, unless it was settled meanwhile; any other state only links it.
func (d *Domain) LinkA2A(ctx context.Context, id, taskID, state, summary, handledBy string) error {
	v, ok := d.Get(ctx, id)
	if !ok {
		return errNoItem
	}
	m := Mark{State: v.State, LinkedA2ATaskID: &taskID}
	if state == "completed" && v.State == StateOpen {
		note := strings.Join(strings.Fields(summary), " ")
		if utf8.RuneCountInString(note) > maxNoteRunes {
			note = string([]rune(note)[:maxNoteRunes-1]) + "…"
		}
		m.State, m.TriageNote, m.HandledBy = StateHandled, &note, handledBy
	}
	_, err := d.Mark(ctx, id, m, handledBy)
	return err
}
