package assistant

import (
	"context"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/todo/events"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// todoEventPublisher is optional for in-process embedders. Production uses the
// private bus path to publish these events.
type todoEventPublisher interface {
	TodoEvent(event string, params any) error
}

func (b *BusHub) TodoEvent(event string, params any) error { return b.notifyHub(event, params) }

type todoEventBus struct{ todoEventPublisher }

func (b todoEventBus) PublishChanged(event assistantwire.TodoChangedEvent) error {
	return b.TodoEvent(assistantwire.EventTodoChanged, event)
}

func (b todoEventBus) PublishDecision(event assistantwire.TodoDecisionEvent) error {
	return b.TodoEvent(assistantwire.EventTodoDecision, event)
}

func (s *Service) newTodoEvents() *events.Domain {
	var publisher events.Publisher
	if bus, ok := s.hub.(todoEventPublisher); ok {
		publisher = todoEventBus{bus}
	}
	return events.New(events.Dependencies{
		Source: todoEventMarks{&s.todos.Book}, Publisher: publisher,
		Verdicts: func(ctx context.Context, ids []string, gone map[string]*events.Evidence) map[string]events.Verdict {
			return s.todoVerdicts(ctx, ids, gone, nil)
		},
		Context: s.runCtx,
		After:   func(d time.Duration, f func()) { time.AfterFunc(d, f) },
		Log:     s.logf,
	})
}

type todoEventMarks struct{ book *todo.Book }

func (v todoEventMarks) Snapshot() map[string]events.Mark {
	inventory := v.book.Read()
	defer inventory.Close()
	return todoMarks(inventory)
}

func (v todoEventMarks) Mark(id string) (events.Mark, bool) {
	inventory := v.book.Read()
	defer inventory.Close()
	if t := inventory.Item(id); t != nil {
		return markOf(t), true
	}
	return events.Mark{}, false
}

func todoMarks(inventory todo.Inventory) map[string]events.Mark {
	marks := make(map[string]events.Mark, inventory.Count())
	for id, t := range inventory.Entries() {
		marks[id] = markOf(t)
	}
	return marks
}

func markOf(t *Todo) events.Mark {
	m := events.Mark{Title: t.Title, Done: t.DoneAt != nil, Failed: t.StartError != "", Kind: t.Kind}
	if t.Supervision != nil {
		m.Supervisor = t.Supervision.Supervisor
	}
	if t.Thread != nil {
		m.Bound, m.Thread = true, assistantwire.TodoEventThread(*t.Thread)
	}
	if t.Responsible != nil {
		m.HasResponsible, m.Responsible = true, assistantwire.TodoEventResponsible(*t.Responsible)
	}
	return m
}

// todoMarksBaseline and todoGone run with the Todo book locked.
func (s *Service) todoMarksBaseline(inventory todo.Inventory) {
	if s.tevents.Enabled() {
		s.tevents.Baseline(todoMarks(inventory))
	}
}

func (s *Service) todoGone(t *Todo) {
	if s.tevents.Enabled() {
		s.tevents.Remove(t.ID, evidenceOf(t))
	}
}

func (s *Service) todoChangedSoon() { s.tevents.Schedule() }

func (s *Service) todoDecisionEvent(row managerstore.TodoDecisionRow) {
	s.tevents.Decision(row.TodoID, assistantwire.TodoEventDecision{
		ID: row.ID, Question: row.Question, Choice: row.Choice, Reason: row.Reason,
		Source: row.Source, SupersedesID: row.SupersedesID,
	})
}
