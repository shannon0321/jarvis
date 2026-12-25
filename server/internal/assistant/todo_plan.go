package assistant

import (
	"cmp"
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/repository"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo/reminders"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// A todo's plan (#1683): when it is due (a moment, or a day in the
// user's time zone), when the phone is reminded of it, and its priority. The apps set them through POST / PATCH
// /api/v1/todos; the assistant's todo_* tools (todo_tools.go) set and show only the reminder. remindLoop pushes each
// reminder once, when it is due: claimed in the store first, so neither a restart nor a second manager pushes it again.

// todoRowOf is todo t as a row (what memory has of it; the store-less PATCH changes it).
func todoRowOf(t Todo) db.TodoRow {
	row := db.TodoRow{ID: t.ID, Title: t.Title, Notes: t.Notes, DoneAt: t.DoneAt, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
		Origin: t.Origin, PlanID: t.PlanID, StartError: t.StartError, StartFailedAt: t.StartFailedAt, DoneBy: t.DoneBy, DoneReason: t.DoneReason,
		ReopenedAt: t.ReopenedAt, Quiet: t.Quiet}
	t.KeepPlan(&row)
	return row
}

// createPlainTodo makes a todo of the user's (no conversation, no plan of tasks) with plan's due date, reminder and
// priority, and tells the apps.
func (s *Service) createPlainTodo(ctx context.Context, title, notes string, plan db.TodoEdit, bindings ...*repository.CreateBindings) (Todo, error) {
	return s.createPlainTodoWithImages(ctx, title, notes, plan, nil, bindings...)
}

func (s *Service) createPlainTodoWithImages(ctx context.Context, title, notes string, plan db.TodoEdit, images []db.TodoImage, bindings ...*repository.CreateBindings) (Todo, error) {
	return s.createTodoFromWithImages(ctx, title, notes, "", plan, images, bindings...)
}

func (s *Service) createTodoFromWithImages(ctx context.Context, title, notes, inboxItem string, plan db.TodoEdit, images []db.TodoImage, bindings ...*repository.CreateBindings) (Todo, error) {
	now := time.Now().UTC()
	row := db.TodoRow{ID: "todo_" + randomHex(8), Title: title, Notes: notes, CreatedAt: now, UpdatedAt: now, InboxItem: inboxItem, Images: images}
	plan.Title, plan.Notes, plan.Done = nil, nil, nil
	plan.Apply(&row, now)
	return s.insertTodo(ctx, row, bindings...)
}

// createPieceTodo inserts a request piece with its links during adoption, before the Agent is linked.
func (s *Service) createPieceTodo(ctx context.Context, conversation, title, notes string, plan db.TodoEdit, bindings ...*repository.CreateBindings) (Todo, error) {
	now := time.Now().UTC()
	row := db.TodoRow{ID: "todo_" + randomHex(8), Title: title, Notes: notes, CreatedAt: now, UpdatedAt: now,
		Origin: conversation, Quiet: s.quietTask(ctx, conversation)}
	plan.Title, plan.Notes, plan.Done = nil, nil, nil
	plan.Apply(&row, now)
	return s.insertTodo(ctx, row, bindings...)
}

// editTodo makes edit e to todo id as the user's PATCH does: stored, put into memory, the apps and the hub told; a
// todo it closes has its outcome recorded and a question's to-do answered as dropped. db.ErrTodoNotFound when it is not
// there.
func (s *Service) editTodo(ctx context.Context, id string, e db.TodoEdit) (Todo, error) {
	return s.editTodoGuarded(ctx, id, e, nil)
}

func (s *Service) editTodoGuarded(ctx context.Context, id string, e db.TodoEdit, guard func(Todo) error) (Todo, error) {
	cur, ok := s.todoNow(id)
	if !ok {
		return Todo{}, db.ErrTodoNotFound
	}
	if e.Done != nil && *e.Done && cur.DoneAt == nil && s.outsideBackingPending(id) {
		return Todo{}, errOutsideDecisionPending
	}
	if cur.IsConcern() && cur.DoneAt == nil && e.Done != nil && *e.Done {
		return Todo{}, db.ErrConcernUnreported // only its report closes it (concerns.go); the store checks it again
	}
	links := e.PartOf != nil || e.After != nil || e.RequireAcceptedAfter != nil
	if f := s.pieceWriteHook; links && f != nil {
		f(id)
	}
	if f := s.editWriteHook; f != nil {
		f(id)
	}
	reopening := e.Done != nil && !*e.Done
	unlock := s.lockTodoLedger()
	current, found := s.todoNow(id) // as the writes before this one left it
	if !found {
		unlock()
		return Todo{}, db.ErrTodoNotFound // deleted since: never made again from the copy read before the lock
	}
	if guard != nil {
		if err := guard(current); err != nil {
			unlock()
			return Todo{}, err
		}
	}
	if links {
		// Checked again with the graph held still: a write since the caller's check may have changed the request
		// (todo_pieces.go). A *pieceError when it no longer holds.
		l, err := s.recheckPieces(ctx, id, e)
		if err != nil {
			unlock()
			return Todo{}, err
		}
		e.PartOf, e.After = l.PartOf, l.After
	}
	if e.ExpectedUpdatedAt != nil {
		if !plainTodoCompletion(current) || !current.UpdatedAt.Truncate(time.Microsecond).Equal(e.ExpectedUpdatedAt.Truncate(time.Microsecond)) {
			unlock()
			return Todo{}, db.ErrTodoChanged
		}
	}

	if e.RelatedTo != nil {
		ids, err := s.resolveRelated(id, *e.RelatedTo, nil)
		if err != nil {
			unlock()
			return Todo{}, err
		}
		e.RelatedTo = &ids
	}
	now := time.Now().UTC()
	switch v := current.Supervision; {
	case e.Done != nil && *e.Done && current.DoneAt == nil:
		c := s.closing(current, db.Close{}, now)
		e.Close = &c
	case reopening && (current.DoneAt != nil || current.FailedStart()) && v != nil:
		v.Reopen(now)
		ledger := v.Row(id)
		e.Reopened = &ledger
	}
	var row *db.TodoRow
	if st := s.todoDB(); st != nil {
		var err error
		if row, err = st.EditTodo(ctx, id, e, now); err != nil {
			unlock()
			return Todo{}, err
		}
	} else {
		r := todoRowOf(current)
		if current.Supervision != nil && e.ChangesSpec(current.Title, current.Notes) {
			r.SpecUpdate = &db.TodoSpecUpdate{Revision: current.Supervision.SpecRev + 1, At: now}
		}
		e.Apply(&r, now)
		row = &r
	}
	if e.RelatedTo != nil {
		todoEdit := s.todos.Edit()
		todoEdit.ReplaceRelated(id, *e.RelatedTo)
		todoEdit.Close()
	}
	out, doneKeys, applied := s.setTodoRow(id, *row)
	unlock()
	if applied {
		s.todoRowSet(ctx, doneKeys)
		if row.SpecUpdate != nil { // a title or notes revision its supervisor wrote itself is no news to it (failing: news once more)
			_ = s.markSpec(ctx, id, supervision.SpecEditor(ctx), func(v *Supervision) bool { return v.Control.OwnSpecWrite(v.SeenSpecRev, row.SpecUpdate.Revision) })
		}
	}
	if row.DoneAt != nil {
		s.closed(ctx, current, *row)
	}
	if e.PartOf != nil && row.PartOf != current.PartOf {
		s.reseat(ctx, cmp.Or(row.PartOf, id), "")
		if current.PartOf != "" {
			s.evaluateParentCloseout(ctx, current.PartOf)
		}
		s.evaluateParentCloseout(ctx, row.PartOf)
	}
	if reopening && row.DoneAt == nil && (current.DoneAt != nil ||
		row.ReopenedAt != nil && (cur.ReopenedAt == nil || !row.ReopenedAt.Equal(*cur.ReopenedAt))) {
		s.resetWakes(ctx, id)
	}
	if e.PartOf != nil || e.After != nil {
		s.maybeEmitTodoReady(ctx, out)
		if out.PlanID != "" {
			if plan, i, err := s.currentPlanAssignment(ctx, out); err == nil {
				if q := plan.Tasks[i].Queue; q != nil && q.Workspace != nil {
					s.drainWorkspaceQueue(ctx, q.Workspace.Machine, q.Workspace.Path)
				}
			}
		}
	}
	return out, nil
}

// deleteTodo deletes todo id as the user's DELETE does; db.ErrTodoNotFound when it is not there.
func (s *Service) deleteTodo(ctx context.Context, id string) error {
	cur, ok := s.todoNow(id)
	if !ok {
		return db.ErrTodoNotFound
	}
	if s.outsideBackingPending(id) {
		return errOutsideDecisionPending
	}
	if err := s.removeTodo(ctx, id); err != nil {
		return err
	}
	s.askTodoClosed(context.WithoutCancel(ctx), id, cur.Title) // a question's to-do deleted unanswered (ask_todo.go)
	s.onTodoWorkspaceReleased(ctx, cur, false)
	s.evaluateTodoAfterDependents(ctx, id)
	return nil
}

func (s *Service) newTodoReminders() *reminders.Domain {
	return reminders.New(reminders.Dependencies{
		Index:   todoReminderIndex{s},
		Store:   func() reminders.Store { return s.todoDB() },
		Standby: func(ctx context.Context) bool { return s.hello(ctx).Assistant.Standby },
		Notify:  s.notifyTodoReminder,
		Now:     time.Now,
		Log:     s.logf,
	})
}

func (s *Service) remindLoop(ctx context.Context) { s.todoReminders.Run(ctx) }

type todoReminderIndex struct{ s *Service }

func (i todoReminderIndex) Ready(ctx context.Context) bool {
	return i.s.todoDB() != nil && i.s.ensureTodosLoaded(ctx) == nil || i.s.todosLoaded()
}

func (i todoReminderIndex) Pending(now time.Time) (due []reminders.Due, next time.Time) {
	b := &i.s.todos
	todoReadb := b.Read()
	defer todoReadb.Close()
	for id, t := range todoReadb.Entries() {
		if t.RemindAt == nil || t.RemindedAt != nil || t.DoneAt != nil {
			continue
		}
		if !t.RemindAt.After(now) {
			due = append(due, reminders.Due{ID: id, At: *t.RemindAt})
		} else if next.IsZero() || t.RemindAt.Before(next) {
			next = *t.RemindAt
		}
	}
	return due, next
}

func (i todoReminderIndex) Record(ctx context.Context, due reminders.Due, stamp time.Time) (reminders.Reminder, bool) {
	b := &i.s.todos
	todoEditb := b.Edit()
	t := todoEditb.Item(due.ID)
	if t == nil || t.RemindAt == nil || !t.RemindAt.Equal(due.At) || t.RemindedAt != nil {
		todoEditb.Close()
		return reminders.Reminder{}, false
	}
	t.RemindedAt = &stamp
	value := reminders.Reminder{Title: t.Title, Notes: t.Notes, Origin: t.Origin,
		DueDate: t.DueDate, DueAt: t.DueAt, Done: t.DoneAt != nil}
	todoEditb.Close()
	i.s.todosChanged(ctx)
	return value, true
}

func (s *Service) notifyTodoReminder(ctx context.Context, due reminders.Due, reminder reminders.Reminder, now time.Time) {
	title, body := reminder.PhoneText(s.lang(ctx), s.location(ctx), due.At, now)
	fullTitle, fullBody := reminder.FullText(s.lang(ctx), s.location(ctx), due.At, now)
	set := s.settings(ctx)
	// Evaluate the full text once so the phone and channels use the same privacy decision.
	space, _ := s.selfSpace(ctx, reminder.Origin)
	if s.exitPolicy(ctx, fullTitle+"\n"+fullBody, reminder.Origin, space).Redact {
		title, body = s.redactedNotice(ctx, s.lang(ctx), space)
	}
	// The owner set this reminder for themself. Each due time rings once.
	s.push(ctx, Notification{Subtitle: i18n.T(s.lang(ctx), "assistant-todos.remind_subtitle"), DeviceID: set.MachineID,
		SessionID: set.Main, Title: title, Body: body, Level: assistantwire.LevelP0, Attention: assistantwire.AttentionDecide,
		RelatedKey: "todo-remind:" + due.ID + "@" + due.At.UTC().Format(time.RFC3339)})
	go s.channelPush(set.MachineID, set.Main, title, body)
	s.logf("todo %s: reminded (due %s)", due.ID, due.At.Format(time.RFC3339))
}
