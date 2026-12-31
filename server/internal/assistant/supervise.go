package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/todo"

	"github.com/shannon0321/jarvis/server/internal/assistant/acceptance"
	"github.com/shannon0321/jarvis/server/internal/assistant/conversation"
	"github.com/shannon0321/jarvis/server/internal/assistant/criteria"
	"github.com/shannon0321/jarvis/server/internal/assistant/ownerfence"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/todoread"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

// Supervised tasks (#3124, docs/assistant/unified-entry.md"Supervision"). A task the main conversation hands out (task_plan, or an
// startAgent that became a quiet task) has the main conversation as its supervisor: the task keeps a ledger (what
// done means, how long it should take, where its review stands) and the hub watches it without a model call. What
// needs the supervisor — the work looks finished and waits for review, an agent stopped short of it, waits for an
// answer too long, makes no progress, was cut off or did not start — becomes a signal; the signals of all tasks go to
// the main conversation as one supervision message (the quiet tasks' notices are among them), at most every few minutes, and
// an ordinary follow-up finishes quietly. The assistant records the verdict with task_review:
// accepted closes the todo; its agents close later, tasks_close.go.
// rework sends the gaps back to the agent, parked waits for something else until a time
// (parked.go), cancelled ends it.
//
// A supervised todo is never closed by the hub's judge (done.go): a finished stretch of work waits for review instead.

const (
	reviewPending   = todo.ReviewPending
	reviewAccepted  = todo.ReviewAccepted
	reviewRework    = todo.ReviewRework
	reviewCancelled = todo.ReviewCancelled
)

type Supervision = todo.Supervision

// SupervisionRun is one finished supervision turn as displayed on the to-do.
type SupervisionRun = supervision.Run

type TaskProgress = supervision.TaskProgress

type TaskReview = supervision.TaskReview

// ReviewCheck is a supervisor's reading of one criterion (criteria.Check).
type ReviewCheck = criteria.Check

// supervisionStore is what the ledgers keep in the database; a store without it keeps them in memory only.
type supervisionStore interface {
	ListTodoSupervision(ctx context.Context) ([]managerstore.TodoSupervisionRow, error)
	PutTodoSupervision(ctx context.Context, r managerstore.TodoSupervisionRow) error
	LinkTodoReviewer(ctx context.Context, todoID, machineID, sessionID, title, cwd, agent, via string, at time.Time) error
}

var _ supervisionStore = (*managerstore.Store)(nil)

func (s *Service) supervisionDB() supervisionStore { return storeOf[supervisionStore](s)() }

func supervisionFromRow(r managerstore.TodoSupervisionRow) *Supervision {
	v := &Supervision{NextCheckAt: r.NextCheckAt, CheckNote: r.CheckNote, Supervisor: r.Supervisor, SupervisorSource: r.SupervisorSource, AutoSupervisor: r.AutoSupervisor, Above: r.Above, OnDone: r.OnDone, DoneWhen: r.DoneWhen, Criteria: r.Criteria, ExpectMinutes: r.ExpectMinutes, State: r.State, Round: r.Round,
		PendingSince: r.PendingSince, UpdatedAt: r.UpdatedAt, CriterionEvidence: r.CriterionEvidence}
	_ = json.Unmarshal(r.Control, &v.Control)
	_ = json.Unmarshal(r.Reviews, &v.Reviews)
	_ = json.Unmarshal(r.Runs, &v.Runs)
	_ = json.Unmarshal(r.Checks, &v.Checks)
	v.Revision, v.SpecRev, v.SpecUpdatedAt, v.SeenSpecRev = r.Revision, r.SpecRev, r.SpecUpdatedAt, r.SeenSpecRev
	v.Escalation = supervision.ReadEscalation(r.Escalation)
	return v.Clone()
}

// autoEstimateKey marks a ledger write as the hub's own estimate extension, which is not a scope change.
type autoEstimateKey struct{}

func (s *Service) rememberSpecRead(ctx context.Context, snapshot Todo, reviewer string) error {
	if snapshot.Supervision == nil || snapshot.Supervision.Supervisor != reviewer {
		return nil
	}
	return s.markSpec(ctx, snapshot.ID, reviewer, func(v *Supervision) bool { return supervision.ReadSpec(&v.SeenSpecRev, snapshot.Supervision.SpecRev) })
}

// markSpec records, by mark, what reviewer, to-do id's supervisor, has of its specification: the revision it read
// (rememberSpecRead) or one it wrote itself (Control.OwnSpecWrite). Nothing else in the ledger changes.
func (s *Service) markSpec(ctx context.Context, id, reviewer string, mark func(*Supervision) bool) error {
	s.supervise.writeMu.Lock()
	defer s.supervise.writeMu.Unlock()
	current, ok := s.todoNow(id)
	if !ok || reviewer == "" || current.Supervision == nil || current.Supervision.Supervisor != reviewer || !mark(current.Supervision) {
		return nil
	}
	v := current.Supervision
	if err := s.persistSupervision(ctx, v.Row(id)); err != nil {
		return err
	}
	todoEdit := s.todos.Edit()
	if t := todoEdit.Item(id); t != nil && t.Supervision != nil {
		t.Supervision.SeenSpecRev, t.Supervision.Control.OwnSpecRev = v.SeenSpecRev, v.Control.OwnSpecRev
	}
	todoEdit.Close()
	return nil
}

func (s *Service) withSpecNotices(list []prompts.SuperviseEntry, reviewer string) []prompts.SuperviseEntry {
	for i := range list {
		e := &list[i]
		switch e.Kind {
		case sigWorkerStopped, sigWorkerFault, sigWorkerInput, sigCheckDue:
			e.SpecFromTodo = true
			e.Asked, e.AskedAt, e.Started, e.StartedWhy = "", "", "", ""
		default:
			continue
		}
		if t, ok := s.todoNow(e.ID); ok && t.Supervision != nil && t.Supervision.Supervisor == reviewer && t.Supervision.Control.SpecNews(t.Supervision.SpecRev, t.Supervision.SeenSpecRev) {
			e.SpecChange = &prompts.SpecChange{TodoID: t.ID, Seen: t.Supervision.SeenSpecRev, Current: t.Supervision.SpecRev}
		}
	}
	return list
}

func (s *Service) specReviewError(ctx context.Context, t Todo, reviewer string, read *Supervision) error {
	v := t.Supervision
	if hubActing(ctx) || v == nil {
		return nil
	}
	if (v.Supervisor == reviewer && v.SpecRev > v.SeenSpecRev) || (read != nil && v.SpecRev != read.SpecRev) {
		return errors.New(prompts.RenderSpecReviewRetry(t.ID))
	}
	return nil
}

func (s *Service) specReviewGuard(ctx context.Context, read Todo, reviewer string, ref ownerfence.Ref, guard func(Todo) bool, refused *error) func(Todo) bool {
	return func(current Todo) bool {
		if guard != nil && !guard(current) {
			return false
		}
		*refused = s.specReviewError(ctx, current, reviewer, read.Supervision)
		if *refused == nil {
			*refused = s.reviewOwnerInput(ctx, current, ref)
		}
		return *refused == nil
	}
}

// cleanDoneWhen is a task's criteria as kept: trimmed, no empty or repeated ones, at most 6.
var cleanDoneWhen = criteria.Clean

// superviseTodo makes todo id a supervised task of conversation supervisor. A persistence failure leaves its in-memory
// ledger untouched; callers that must not start untracked work check the returned error.
func (s *Service) superviseTodo(ctx context.Context, id, supervisor string, doneWhen []string, expect int, source ...string) error {
	_, _, err := s.updateSupervision(ctx, id, func(v *Supervision) bool {
		if len(source) > 0 && !v.Assigned() {
			v.SupervisorSource = source[0]
		}
		v.Supervisor, v.DoneWhen, v.ExpectMinutes = supervisor, cleanDoneWhen(doneWhen), max(0, min(expect, 24*60))
		return true
	})
	if err != nil {
		s.logf("task %s: supervision: %v", id, err)
	}
	return err
}

// startSupervisionRound: a plan's task took todo id over to start a new Agent on it (task_plan with todo_id;
// takeTodoForTask). Final verdicts stay in the history and a fresh lifecycle starts its own rework count. An open
// closeout returns to work with its existing budget and question. More work sent to an accepted
// task's Agent, a message on its card or a Reopen by hand starts no new round (#3156, #7539). A to-do with no ledger
// gets none here.
func (s *Service) startSupervisionRound(ctx context.Context, id string) {
	if t, ok := s.todoNow(id); !ok || t.Supervision == nil {
		return
	}
	if _, _, err := s.updateSupervision(ctx, id, resetSupervisionRound); err != nil {
		s.logf("task %s: new supervision round: %v", id, err)
	}
}

func resetSupervisionRound(v *Supervision) (changed bool) {
	if v.State == reviewPending { // what waits for a review is the work of the Agent before
		v.State, changed = supervision.ResumedState(v.Round), true
	}
	if v.Escalation != nil && !v.Escalation.OwnerReworkQuestion() { // and so is what it asked
		v.Escalation, changed = nil, true
	}
	last := v.LastReview()
	if last == nil {
		return changed
	}
	if last.Verdict == supervision.MainCloseout {
		v.State = supervision.ResumedState(v.Round)
		return true
	}
	if last.Verdict != reviewAccepted && last.Verdict != reviewCancelled || v.Escalation.OwnerReworkQuestion() {
		return changed
	}
	v.State, v.Round, v.Control.ReworkLimit = "", 0, 0
	return true
}

var pendingSince = supervision.PendingSince

func (s *Service) updateSupervision(ctx context.Context, id string, change func(*Supervision) bool) (Supervision, bool, error) {
	return s.updateSupervisionAt(ctx, id, time.Now().UTC(), change)
}

// updateSupervisionAt is updateSupervision at the caller's supervision-pass time.
func (s *Service) updateSupervisionAt(ctx context.Context, id string, now time.Time, change func(*Supervision) bool) (Supervision, bool, error) {
	return s.updateSupervisionGuardedAt(ctx, id, now, nil, change)
}

// updateSupervisionGuarded is updateSupervision with a current-todo guard evaluated in the same write boundary.
func (s *Service) updateSupervisionGuarded(ctx context.Context, id string, guard func(Todo) bool, change func(*Supervision) bool) (Supervision, bool, error) {
	return s.updateSupervisionGuardedAt(ctx, id, time.Now().UTC(), guard, change)
}

// updateSupervisionGuardedAt preserves both the caller's supervision-pass time and the guarded write boundary.
func (s *Service) updateSupervisionGuardedAt(ctx context.Context, id string, now time.Time, guard func(Todo) bool, change func(*Supervision) bool) (Supervision, bool, error) {
	if guard != nil {
		// Match editTodo's write boundary. The guard, stored receipt and in-memory mirror are one admission relative
		// to a user close; taking writeMu first would invert the todos.writing → writeMu order used by other writers.
		finishTodoWrite := s.todos.BeginWrite()
		defer finishTodoWrite()
	}
	b := &s.supervise
	b.writeMu.Lock()
	defer b.writeMu.Unlock()
	return s.updateSupervisionGuardedLockedAt(ctx, id, now, guard, change)
}

// updateSupervisionGuardedLockedAt is the guarded form with supervise.writeMu already held.
func (s *Service) updateSupervisionGuardedLockedAt(ctx context.Context, id string, now time.Time, guard func(Todo) bool, change func(*Supervision) bool) (Supervision, bool, error) {
	return s.writeSupervisionChange(ctx, id, now, guard, change, ledgerWrite{})
}

// ledgerWrite is what a ledger change commits with it: a scope edit, or the close its verdict gives, with what comes of
// that close (writeClose) for the caller to run, or the reopening it gives.
type ledgerWrite struct {
	scope  *managerstore.TodoScopeEdit
	reopen bool
	close  *managerstore.Close
	follow *func(context.Context)
}

// closeByReview is updateSupervisionGuarded for a final verdict: it and the close it gives are one write. follow is nil
// when nothing closed.
func (s *Service) closeByReview(ctx context.Context, id string, c managerstore.Close, guard func(Todo) bool, change func(*Supervision) bool) (v Supervision, follow func(context.Context), err error) {
	unlock := s.lockTodoLedger()
	defer unlock()
	v, _, err = s.writeSupervisionChange(ctx, id, time.Now().UTC(), guard, change, ledgerWrite{close: &c, follow: &follow})
	return v, follow, err
}

func (s *Service) persistSupervision(ctx context.Context, row managerstore.TodoSupervisionRow) error {
	if st := s.supervisionDB(); st != nil && s.todoDB() != nil {
		return st.PutTodoSupervision(ctx, row)
	}
	return nil
}

func (s *Service) writeSupervisionChange(ctx context.Context, id string, now time.Time, guard func(Todo) bool, change func(*Supervision) bool, w ledgerWrite) (Supervision, bool, error) {
	edit := w.scope
	t, ok := s.todoNow(id)
	if !ok {
		return Supervision{}, false, managerstore.ErrTodoNotFound
	}
	v := t.Supervision.Clone()
	if v == nil {
		v = (&Supervision{}).Clone()
	}
	if guard != nil && !guard(t) {
		return *v, false, nil
	}
	before := v.State
	phase, deadline, control := v.ControlPhaseFor(t), v.NextCheckAt, v.Control.Clone()
	var parkedAt time.Time
	if p := v.Parking(); p != nil {
		parkedAt = p.At
	}
	scope, supervisor := v.ScopeSignature(), v.Supervisor
	if !change(v) {
		return *v, false, nil
	}
	if scope != "" && v.ScopeSignature() != scope && ctx.Value(autoEstimateKey{}) == nil {
		v.Revision++
	}
	if edit != nil && (!slices.Equal(t.Supervision.DoneWhen, v.DoneWhen) ||
		(managerstore.TodoEdit{Title: edit.Title, Notes: edit.Notes}).ChangesSpec(t.Title, t.Notes)) {
		v.SpecRev++
		at := now.UTC()
		v.SpecUpdatedAt = &at
		v.Control.NoteSpecWrite(ctx, v.Supervisor, v.SeenSpecRev, v.SpecRev)
	}
	if v.Supervisor != supervisor {
		v.SeenSpecRev = v.SpecRev
	}
	v.Criteria, v.Checks = managerstore.AlignTodoCriteria(v.DoneWhen, v.Criteria), acceptance.Align(v.DoneWhen, v.Checks)
	v.CriterionEvidence = criteria.AlignEvidence(v.DoneWhen, v.CriterionEvidence)
	v.CheckCloseoutSpec()
	if before == supervision.MainCloseout && v.State == before && (!slices.Equal(v.DoneWhen, t.Supervision.DoneWhen) || !slices.Equal(v.CriterionEvidence, t.Supervision.CriterionEvidence)) {
		v.State = supervision.ResumedState(v.Round)
	}
	if v.State != supervision.MainCloseout {
		v.Control.Closeout = nil
	}
	v.UpdatedAt = now.UTC()
	if p := v.Parking(); !parkedAt.IsZero() && (p == nil || !p.At.Equal(parkedAt)) {
		supervision.EndPark(v.Reviews, parkedAt, v.UpdatedAt, deadline, &v.NextCheckAt, &v.CheckNote,
			s.directReview(t))
	}
	v.PendingSince = pendingSince(before, v.State, v.PendingSince, v.UpdatedAt)

	// The phase and epoch describe the assignment after the reopen.
	next := t
	if w.reopen {
		next.DoneAt = nil
		next.ReopenedAt = &now
	}
	nextPhase := v.ControlPhaseFor(next)
	if v.State == reviewAccepted || v.State == reviewCancelled {
		v.NextCheckAt, v.CheckNote = nil, ""
	}
	if phase != nextPhase || !maps.Equal(control.Execution, v.Control.Execution) || deadline != v.NextCheckAt || edit != nil {
		v.Control.Advance(v.Epoch(next), now)
	}
	var closed, reopened *managerstore.TodoRow
	var err error
	switch st := s.todoDB(); {
	case w.close != nil:
		closed, err = s.commitClose(ctx, t, v, w.close, now)
	case w.reopen:
		done := false
		ledger := v.Row(id)
		reopen := managerstore.TodoEdit{Done: &done, Reopened: &ledger, ExpectedUpdatedAt: &t.UpdatedAt}
		if st != nil {
			reopened, err = st.EditTodo(ctx, id, reopen, now)
		} else {
			row := todoRowOf(t)
			reopen.Apply(&row, now)
			reopened = &row
		}
	case edit != nil && st != nil:
		err = st.PutTodoScope(ctx, v.Row(id), *edit)
	default:
		err = s.persistSupervision(ctx, v.Row(id))
	}
	if err != nil {
		return Supervision{}, false, err
	}
	if w.close != nil && closed == nil {
		return *v, false, nil // it closed meanwhile
	}
	if reopened != nil {
		s.publishTodoRow(id, *reopened, v)
		s.todosChanged(ctx)
		return *v, true, nil
	}
	todoEdit := s.todos.Edit()
	if cur := todoEdit.Item(id); cur != nil {
		next := v.Clone()
		if cur.Supervision != nil { // the progress is noteProgress's: a report that came meanwhile stays
			next.Progress = cur.Supervision.Clone().Progress
		}
		cur.Supervision = next
		if edit != nil {
			if edit.Title != nil {
				cur.Title = *edit.Title
			}
			if edit.Notes != nil {
				cur.Notes = *edit.Notes
			}
			cur.UpdatedAt = v.UpdatedAt
		}
	}
	todoEdit.Close()
	if closed != nil {
		*w.follow = s.publishClose(id, *closed, *w.close)
	}
	s.todosChanged(ctx)
	if v.NextCheckAt != nil && v.Control.Look != nil && (control.Look == nil || !v.Control.Look.At.Equal(control.Look.At)) {
		go s.observeCheckLook(s.runCtx(), id, v.Control.Look.At)
	}
	return *v, true, nil
}

func (s *Service) recordSupervisionRuns(ctx context.Context, updates ...supervision.RunUpdate) {
	if len(updates) == 0 {
		return
	}
	fallbacks := map[string]time.Time{}
	fallbackAgents := map[string][]proto.Session{}
	for _, update := range updates {
		if !update.Finished {
			continue
		}
		for id := range update.Targets {
			t, ok := s.todoNow(id)
			if !ok || t.DoneAt != nil || t.Supervision == nil || t.Supervision.NextCheckAt != nil || supervision.Quiescent(t.Supervision.ControlPhaseFor(t)) {
				continue
			}
			agents := s.taskAgents(ctx, t)
			if slices.ContainsFunc(agents, func(c proto.Session) bool {
				return c.Status == proto.StatusWorking || c.State == proto.StateWorking || c.BackgroundWorking
			}) {
				fallbacks[id] = update.Run.At.Add(time.Duration(update.Run.DurationMs)*time.Millisecond + 30*time.Minute).UTC()
				fallbackAgents[id] = agents
			}
		}
	}
	s.supervise.writeMu.Lock()
	defer s.supervise.writeMu.Unlock()
	changed := false
	for _, update := range updates {
		for id := range update.Targets {
			t, ok := s.todoNow(id)
			if !ok || t.Supervision == nil {
				continue
			}
			v := t.Supervision
			if update.Finished {
				update.Run.Summary = update.Summarize(id, v.Reviews, v.Escalation, v.Control.Answers...)
			}
			if !update.Apply(id, &v.Runs, &v.RunStartedAt, &v.RunStartedSignals) {
				continue
			}
			if update.Finished {
				if at, fallback := fallbacks[id]; fallback && t.DoneAt == nil && v.NextCheckAt == nil && !supervision.Quiescent(v.ControlPhaseFor(t)) {
					v.NextCheckAt = &at
					v.Control.ResetLiveness(fallbackAgents[id], at.Add(-30*time.Minute))
					v.Control.Advance(v.Epoch(t), at.Add(-30*time.Minute))
				}
				if err := s.persistSupervision(ctx, v.Row(id)); err != nil {
					s.logf("supervise: record run for %s: %v", id, err)
				}
			}
			todoEdit := s.todos.Edit()
			if cur := todoEdit.Item(id); cur != nil && cur.Supervision != nil {
				cur.Supervision.Runs, cur.Supervision.RunStartedAt, cur.Supervision.RunStartedSignals = v.Runs, v.RunStartedAt, v.RunStartedSignals
				cur.Supervision.NextCheckAt = v.NextCheckAt
				cur.Supervision.Control = v.Control
				changed = true
			}
			todoEdit.Close()
		}
	}
	if changed {
		s.todosPushSoon()
	}
}

// supervisionConversations resolves every referenced Persona conversation once per read.
func (s *Service) supervisionConversations(ctx context.Context, main string) func(string) *assistantwire.TodoConversationRef {
	read := make(map[string]*assistantwire.TodoConversationRef)
	return func(id string) *assistantwire.TodoConversationRef {
		id = strings.TrimPrefix(id, todorecord.CriterionBySupervisor)
		if id == "" || strings.Contains(id, "/") {
			return nil
		}
		if c := read[id]; c != nil {
			return c
		}
		c := &assistantwire.TodoConversationRef{ConversationID: id, IsMain: id == main}
		if !c.IsMain && s.conversationIDAvailable(ctx, id) == nil {
			title := s.shownConversationTitle(ctx, id)
			machine := s.canonical(s.conversationMachine(ctx, id, title.machine))
			if !s.sessionDeleted(ctx, machine, id) {
				c.Title = title.title
				if title.machine != "" {
					c.MachineID = machine
				} else if row, ok := s.rawNodeSession(machine, id); ok && supervision.IsAssistantSession(row) {
					c.MachineID = machine
					if c.Title == "" {
						c.Title = conversation.ExplicitTitle(row)
					}
				}
			}
		}
		read[id] = c
		return c
	}
}

// supervisionLog is what the supervision of to-do t came to; nil for one nobody supervises. It is read with the one to-do
// it belongs to, never with a list, and no conversation is told it.
func (s *Service) supervisionLog(t Todo, conversation func(string) *assistantwire.TodoConversationRef) *assistantwire.TodoSupervisionLog {
	v := t.Supervision
	if v == nil {
		return nil
	}
	// A piece is supervised by the Agent of the whole, and one that was taken off stays the actor of what it did: by the rows of
	// every to-do, looked up once for each supervisor.
	agents := map[string]bool{}
	in := supervision.LogInput{State: v.State, DoneWhen: v.DoneWhen, Reviews: v.Reviews, Runs: v.Runs, Answers: v.Control.Answers, Escalation: v.Escalation, Closed: t.DoneAt != nil,
		Conversation: conversation,
		Agent: func(ref string) bool {
			agent, known := agents[ref]
			if !known {
				agent = s.isLeaderRef(ref)
				agents[ref] = agent
			}
			return agent
		}}
	if c := v.Control.Covered; c.Verdict == reviewParked && v.NextCheckAt != nil {
		in.Looked = &supervision.Looked{At: c.At, By: v.Supervisor, Look: todorecord.Look{Says: v.CheckNote, Until: *v.NextCheckAt}}
	}
	log := supervision.ReadLog(in)
	if conversation != nil {
		log.CriterionConversations = todoread.CriterionConversations(v.Criteria, conversation)
	}
	return &log
}

// Keep looks and answer excerpts on the detail page. Lists only need the kind of follow-up.
func withoutLooks(v *Supervision) {
	if v != nil {
		for i := range v.Runs {
			v.Runs[i].Look = nil
			if v.Runs[i].Summary.Action == supervision.EffectWorkerMessage {
				v.Runs[i].Summary.Detail = ""
			}
		}
	}
}

// Reports and their replies leave updated_at alone: it names the review the task waits for.
func (s *Service) changeReports(ctx context.Context, id string, change func(Todo, *todorecord.Control) bool) bool {
	s.supervise.writeMu.Lock()
	defer s.supervise.writeMu.Unlock()
	cur, ok := s.todoNow(id)
	if !ok || cur.DoneAt != nil || cur.Supervision == nil {
		return false
	}
	control := &cur.Supervision.Control
	if !change(cur, control) {
		return false
	}
	if err := s.persistSupervision(ctx, cur.Supervision.Row(id)); err != nil {
		s.logf("task %s: keep report: %v", id, err)
		return false
	}
	todoEdit := s.todos.Edit()
	if item := todoEdit.Item(id); item != nil && item.Supervision != nil {
		item.Supervision.Control = *control
	}
	todoEdit.Close()
	return true
}

// A reactive wake can reuse a native turn ID. Keep the evidence, but
// retire its completion claim when that same worker resumes work.
func (s *Service) resumeReportedWorker(ctx context.Context, id, machine, session string, at time.Time) {
	ref := s.sessionKey(machine, session)
	s.changeReports(ctx, id, func(_ Todo, c *todorecord.Control) bool {
		report, ok := c.Reported[ref]
		if !ok || !report.ResumedAt.IsZero() || report.At.After(at) {
			return false
		}
		report.ResumedAt = at.UTC()
		c.Reported[ref] = report
		return true
	})
}

func (s *Service) keepDoneReport(ctx context.Context, t Todo, machine, session string, report todorecord.DoneReport) {
	ref := s.sessionKey(machine, session)
	s.changeReports(ctx, t.ID, func(_ Todo, c *todorecord.Control) bool {
		if c.Reported == nil {
			c.Reported = map[string]todorecord.DoneReport{}
		}
		c.Reported[ref] = report
		delete(c.Inputs, ref)
		return true
	})
}

func (s *Service) keepWorkerInput(ctx context.Context, g superviseSignal) {
	ref := s.sessionKey(g.Machine, g.Session)
	s.changeReports(ctx, g.Todo, func(_ Todo, c *todorecord.Control) bool {
		if c.Inputs == nil {
			c.Inputs = make(map[string]todorecord.WorkerInput)
		}
		c.Inputs[ref] = todorecord.WorkerInput{ID: supervision.EventIdentity(g.SignalValue()), At: g.At.UTC(), Text: ownerWords(g.Detail), Turn: g.WorkerTurn}
		return true
	})
}

// noteProgress keeps p as supervised task id's progress (in memory, no ledger write: see Supervision.Progress) and
// tells the apps; false when id is no supervised task.
func (s *Service) noteProgress(ctx context.Context, id string, p TaskProgress) bool {
	todoEdit := s.todos.Edit()
	cur := todoEdit.Item(id)
	ok := cur != nil && cur.Supervision != nil
	if ok {
		v := cur.Supervision.Clone()
		v.Progress = &p
		cur.Supervision = v
	}
	todoEdit.Close()
	if ok {
		s.todosChanged(ctx)
	}
	return ok
}

func (s *Service) sessionKey(machine, session string) string {
	return s.canonical(machine) + "/" + session
}
