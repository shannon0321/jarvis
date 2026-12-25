package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/tasks"
	"github.com/shannon0321/jarvis/server/internal/todorecord"

	"github.com/shannon0321/jarvis/server/internal/assistant/turnctx"
	"github.com/shannon0321/jarvis/server/internal/assistant/uplink"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Task briefs (#3822). A brief is one record per piece of work, made when the
// work is handed out and never rewritten: the owner's message that led to it, verbatim (or who started it when it was
// not the owner, and why), the goal in a sentence, what done means and how long it should take.
// A task's notes are the prompt its agent got, and a take-over's notes are the hand-over prompt; the brief is what all
// of them are held to. To-dos that carry the same work on (a take-over, a retry on another computer, a rework round, a
// task split off another) link to the same brief, and their links in order are its lineage.
//
// What happens to a brief afterwards is its log: a scope change (todo_update, task_brief_scope.go), the overdue mark
// (the clock, task_brief_scope.go) and the per-criterion result when the work is accepted (task_brief_result.go). The
// criteria in effect are the brief's as its scope changes left them; a supervised task's ledger carries the same list
// (Supervision.DoneWhen), which the done judge and task_review read.

// Who started a piece of work (TaskBrief.StartedBy).
const (
	briefByOwner     = "owner"     // the owner asked for it: Request is their message
	briefByAssistant = "assistant" // the assistant on its own (after a supervision message, a notice, a follow-up)
	briefByRoutine   = "routine"   // a scheduled routine's run
	briefByHub       = "hub"       // the hub itself (an agent that became a task, an inbox hand-off)
	briefByUnknown   = "unknown"   // the conversation could not be read, or nothing says (a reconstructed brief)
)

const (
	// briefRequestMax is how much of the owner's message a brief keeps; the rest is behind Request's pointer.
	briefRequestMax = 2000
	// briefHandoverMax is how much of the hand-over prompt a reconstructed brief keeps.
	briefHandoverMax = 600
	// briefLogMax is the most scope changes a brief takes: past it the work is another piece of work (todo_update says so).
	briefLogMax = 40
)

const (
	briefEstimateOverride = tasks.BriefEstimateOverride
)

// Kinds of brief log entries.
const (
	briefEventScope      = tasks.BriefEventScope
	briefEventEstimate   = tasks.BriefEventEstimate
	briefEventOverdue    = tasks.BriefEventOverdue
	briefEventDispatch   = tasks.BriefEventDispatch
	briefEventCompletion = tasks.BriefEventCompletion
	// briefEventSupervision: what a supervisor Agent did about the to-do without anyone above being told (superviseNote).
	briefEventSupervision = tasks.BriefEventSupervision
)

type BriefRequest = todorecord.BriefRequest

type BriefEvent = todorecord.BriefEvent

type BriefCriterion = todorecord.BriefCriterion

const (
	criterionMet       = "met"
	criterionNotMet    = "not_met"
	criterionUnchecked = "unchecked"
	criterionDropped   = "dropped"
)

type BriefResult = todorecord.BriefResult

type briefRecord = todorecord.BriefRecord

// briefState is what happened to a brief since (the state column).
type briefState struct {
	Log    []BriefEvent `json:"log,omitempty"`
	Result *BriefResult `json:"result,omitempty"`
}

type TaskBrief = todorecord.TaskBrief

type LineageStep = todorecord.LineageStep

type taskBrief struct {
	rec briefRecord
	st  briefState
}

type taskBriefLink = tasks.BriefLink

// taskBriefBook holds the briefs and each to-do's link to one. Its lock is never held across a call into the to-dos.
type taskBriefBook struct {
	writeMu sync.Mutex // one complete brief state transition, including its durable write, at a time
	mu      sync.Mutex
	briefs  map[string]*taskBrief
	links   map[string]taskBriefLink // by to-do id
	// digestAt: when a briefing last told the briefs, without a store (task_brief_digest.go).
	digestAt time.Time
}

func (b *taskBriefBook) init() {
	if b.briefs == nil {
		b.briefs, b.links = map[string]*taskBrief{}, map[string]taskBriefLink{}
	}
}

// taskBriefStore is what the briefs keep in the database; a store without it keeps them in memory only.
type taskBriefStore interface {
	ListTaskBriefs(ctx context.Context) ([]db.TaskBriefRow, []db.TaskBriefTodoRow, error)
	CreateTaskBrief(ctx context.Context, r db.TaskBriefRow) (bool, error)
	PutTaskBriefState(ctx context.Context, id string, state json.RawMessage, at time.Time) (bool, error)
	LinkTaskBriefTodo(ctx context.Context, l db.TaskBriefTodoRow) (bool, error)
	UnlinkTaskBriefTodo(ctx context.Context, todoID string) error
}

var _ taskBriefStore = (*db.DB)(nil)

func (s *Service) taskBriefDB() taskBriefStore {
	if s.todoDB() == nil {
		return nil
	}
	st, _ := s.store().(taskBriefStore)
	return st
}

// loadTaskBriefs reads the briefs with the to-dos (loadTodoInventory); a store that keeps none has none.
func (s *Service) loadTaskBriefs(ctx context.Context) error {
	st := s.taskBriefDB()
	if st == nil {
		return nil
	}
	rows, links, err := st.ListTaskBriefs(ctx)
	if err != nil {
		return err
	}
	b := &s.tbriefs
	b.mu.Lock()
	defer b.mu.Unlock()
	b.briefs, b.links = map[string]*taskBrief{}, map[string]taskBriefLink{}
	for _, r := range rows {
		tb := &taskBrief{}
		if json.Unmarshal(r.Brief, &tb.rec) != nil {
			continue
		}
		_ = json.Unmarshal(r.State, &tb.st)
		tb.rec.ID = r.ID
		b.briefs[r.ID] = tb
	}
	for _, l := range links {
		if b.briefs[l.BriefID] != nil {
			b.links[l.TodoID] = taskBriefLink{Brief: l.BriefID, Continues: l.Continues, Reason: l.Reason, At: l.LinkedAt}
		}
	}
	return nil
}

func (tb *taskBrief) model() tasks.BriefTimeline {
	return tasks.BriefTimeline{
		CreatedAt: tb.rec.CreatedAt, DoneWhen: tb.rec.DoneWhen,
		ExpectMinutes: tb.rec.ExpectMinutes, EstimateSource: tb.rec.EstimateSource, EstimateEvidence: tb.rec.EstimateEvidence,
		Events: tb.st.Log,
	}
}

func (tb *taskBrief) view() TaskBrief {
	v := tb.model().View()
	v.BriefRecord = tb.rec
	v.Log = slices.Clone(tb.st.Log)
	v.DoneWhen = slices.Clone(tb.rec.DoneWhen)
	if v.DoneWhen == nil {
		v.DoneWhen = []string{}
	}
	if v.Log == nil {
		v.Log = []BriefEvent{}
	}
	if tb.st.Result != nil {
		result := *tb.st.Result
		result.Criteria = slices.Clone(result.Criteria)
		v.Result = &result
	}
	return v
}

// ---- reading ----

// continuationTodos is the to-do and its actual continues ancestors, oldest first. Only the parent pointer is
// followed: another to-do on the same brief is not thereby an ancestor. A missing, cross-brief or already visited
// parent stops the walk, so a damaged link cannot import unrelated work or loop.
func (s *Service) continuationTodos(id string) []string {
	b := &s.tbriefs
	b.mu.Lock()
	defer b.mu.Unlock()
	b.init()
	return tasks.ContinuationTodos(id, b.links)
}

// briefOfTodo is the brief to-do id works for, false when it has none.
func (s *Service) briefOfTodo(id string) (TaskBrief, bool) {
	b := &s.tbriefs
	b.mu.Lock()
	defer b.mu.Unlock()
	b.init()
	tb := b.briefs[b.links[id].Brief]
	if tb == nil {
		return TaskBrief{}, false
	}
	return tb.view(), true
}

// briefTodos are the to-dos on brief id, in the order they joined it.
func (s *Service) briefTodos(id string) []string {
	b := &s.tbriefs
	b.mu.Lock()
	defer b.mu.Unlock()
	b.init()
	return tasks.BriefTodoOrder(id, b.links)
}

// briefTip is the to-do that carries brief id's work now: the one that joined it last (a take-over supersedes the
// to-dos before it, whether or not they were closed); "" when none is left.
func (s *Service) briefTip(id string) string {
	tip := ""
	for _, todo := range s.briefTodos(id) {
		if _, ok := s.todoNow(todo); ok {
			tip = todo
		}
	}
	return tip
}

// taskLineage is the chain of to-dos that carried to-do id's work (its brief's to-dos, oldest first): who worked on
// each, from when to when, and why it stopped. A to-do with no brief, or alone on its brief with nothing to tell, has
// its one step all the same.
func (s *Service) taskLineage(id string) []LineageStep {
	b := &s.tbriefs
	b.mu.Lock()
	b.init()
	brief := b.links[id].Brief
	links := map[string]taskBriefLink{}
	for todo, l := range b.links {
		if brief != "" && l.Brief == brief {
			links[todo] = l
		}
	}
	b.mu.Unlock()
	return s.lineageOf(id, links)
}

// briefLinks are the brief links read once for a whole list (GET /api/v1/todos): each to-do's brief, and the to-dos on
// each brief with their links. Reading them for every to-do would read every link n times (#5995).
type briefLinks struct {
	of map[string]string                   // brief id by to-do id
	on map[string]map[string]taskBriefLink // the links on a brief, by brief id and to-do id
}

func (s *Service) briefLinksNow() briefLinks {
	b := &s.tbriefs
	b.mu.Lock()
	defer b.mu.Unlock()
	b.init()
	out := briefLinks{of: make(map[string]string, len(b.links)), on: map[string]map[string]taskBriefLink{}}
	for todo, l := range b.links {
		out.of[todo] = l.Brief
		if l.Brief == "" {
			continue
		}
		on := out.on[l.Brief]
		if on == nil {
			on = map[string]taskBriefLink{}
			out.on[l.Brief] = on
		}
		on[todo] = l
	}
	return out
}

// lineageOf projects lineage over the existing to-do and brief snapshots.
func (s *Service) lineageOf(id string, links map[string]taskBriefLink) []LineageStep {
	return tasks.BriefLineage(id, links, s.lineageStep)
}

// lineageStep is to-do id's own part of its step in a lineage: read where it is kept, without copying the whole to-do.
func (s *Service) lineageStep(id string) (LineageStep, bool) {
	todoRead := s.todos.Read()
	defer todoRead.Close()
	t, ok := todoRead.Find(id)
	if !ok {
		return LineageStep{}, false
	}
	step := LineageStep{TodoID: id, Title: t.Title, Started: t.CreatedAt}
	var latest *TodoAgent
	for i := range t.Agents {
		if a := &t.Agents[i]; a.Source != "review" && (latest == nil || a.LinkedAt.After(latest.LinkedAt)) {
			latest = a
		}
	}
	if latest != nil {
		step.Agent, step.Machine, step.Session = latest.Agent, latest.MachineID, latest.SessionID
	}
	if at := cmp.Or(t.DoneAt, t.StartFailedAt); at != nil {
		ended := *at
		step.Ended = &ended
		step.Why = firstNonEmpty(t.StartError, t.CancelledReason, t.DoneReason)
	}
	return step, true
}

// visibleTodoReferences projects references without changing the supervisor's durable task ledger.
func (s *Service) visibleTodoReferences(t Todo) Todo {
	ctx := context.Background()
	t.Agents = slices.DeleteFunc(slices.Clone(t.Agents), func(a TodoAgent) bool {
		return s.sessionDeleted(ctx, a.MachineID, a.SessionID)
	})
	todoRead := s.todos.Read()
	defer todoRead.Close()
	if todoRead.Item(t.PartOf) == nil {
		t.PartOf = ""
	}
	t.After = slices.DeleteFunc(slices.Clone(t.After), func(id string) bool { return todoRead.Item(id) == nil })
	return t
}

// withBrief is to-do t as the apps get it with its brief and lineage (GET /api/v1/todos/{id}).
func (s *Service) withBrief(t Todo) Todo {
	if v, ok := s.briefOfTodo(t.ID); ok {
		t.Brief = &v
		t.Lineage = s.taskLineage(t.ID)
	}
	return s.withConditions(context.Background(), s.visibleTodoReferences(t))
}

// withBriefFrom is withBrief for one to-do of a list, its lineage read from links (briefLinksNow).
func (s *Service) withBriefFrom(t Todo, links briefLinks) Todo {
	if v, ok := s.briefOfTodo(t.ID); ok {
		t.Brief = &v
		t.Lineage = s.lineageOf(t.ID, links.on[links.of[t.ID]])
	}
	return t
}

// ---- making and linking ----

// putTaskBrief stores a new brief (its id and time filled in when empty) and puts to-do todoID on it.
func (s *Service) putTaskBrief(ctx context.Context, rec briefRecord, todoID string) (TaskBrief, error) {
	if rec.ID == "" {
		rec.ID = "brief_" + randomHex(8)
	}
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = time.Now().UTC()
	}
	rec.Goal = clip(oneLine(rec.Goal), 300)
	rec.DoneWhen = cleanDoneWhen(rec.DoneWhen)
	if rec.StartedBy == "" {
		rec.StartedBy = briefByUnknown
	}
	if st := s.taskBriefDB(); st != nil {
		raw, err := json.Marshal(rec)
		if err != nil {
			return TaskBrief{}, err
		}
		if _, err := st.CreateTaskBrief(ctx, db.TaskBriefRow{ID: rec.ID, Brief: raw, CreatedAt: rec.CreatedAt, UpdatedAt: rec.CreatedAt}); err != nil {
			return TaskBrief{}, err
		}
	}
	tb := &taskBrief{rec: rec}
	b := &s.tbriefs
	b.mu.Lock()
	b.init()
	if cur := b.briefs[rec.ID]; cur != nil {
		tb = cur // written once: one already there stays as it is
	} else {
		b.briefs[rec.ID] = tb
	}
	v := tb.view()
	b.mu.Unlock()
	if todoID != "" {
		if err := s.linkTaskBrief(ctx, rec.ID, todoID); err != nil {
			return v, err
		}
	}
	return v, nil
}

// linkTaskBrief puts to-do todoID on brief id; a to-do already on a brief stays on it.
func (s *Service) linkTaskBrief(ctx context.Context, id, todoID string) error {
	l := taskBriefLink{Brief: id, At: time.Now().UTC()}
	b := &s.tbriefs
	b.mu.Lock()
	b.init()
	_, linked := b.links[todoID]
	known := b.briefs[id] != nil
	b.mu.Unlock()
	if linked || !known {
		return nil
	}
	if st := s.taskBriefDB(); st != nil {
		if _, err := st.LinkTaskBriefTodo(ctx, db.TaskBriefTodoRow{TodoID: todoID, BriefID: id, LinkedAt: l.At}); err != nil {
			return err
		}
	}
	b.mu.Lock()
	if _, linked := b.links[todoID]; !linked {
		b.links[todoID] = l
	}
	b.mu.Unlock()
	return nil
}

// changeBrief changes brief id's state with change (which says whether it changed anything) and writes it; the brief
// as it is then. The record itself is never touched. The whole read-before / mutate / durable-write transition is
// serialized so an older writer cannot finish after and overwrite a newer state.
func (s *Service) changeBrief(ctx context.Context, id string, change func(tb *taskBrief) bool) (TaskBrief, bool, error) {
	b := &s.tbriefs
	b.writeMu.Lock()
	defer b.writeMu.Unlock()
	return s.changeBriefLocked(ctx, id, change, nil)
}

// changeBriefLocked stages a brief change under tbriefs.writeMu and publishes it after persistence succeeds.
// A scope edit can supply the writer that commits the brief with the revised specification.
func (s *Service) changeBriefLocked(ctx context.Context, id string, change func(tb *taskBrief) bool, persist func(TaskBrief, json.RawMessage) error) (TaskBrief, bool, error) {
	b := &s.tbriefs
	b.mu.Lock()
	b.init()
	tb := b.briefs[id]
	if tb == nil {
		b.mu.Unlock()
		return TaskBrief{}, false, fmt.Errorf("no brief %q", id)
	}
	next := *tb
	next.st.Log = slices.Clone(tb.st.Log)
	b.mu.Unlock()
	if !change(&next) {
		return next.view(), false, nil
	}
	raw, err := json.Marshal(next.st)
	if err != nil {
		return TaskBrief{}, false, err
	}
	v := next.view()
	if persist != nil {
		err = persist(v, raw)
	} else if st := s.taskBriefDB(); st != nil {
		_, err = st.PutTaskBriefState(ctx, id, raw, time.Now().UTC())
	}
	if err != nil {
		return TaskBrief{}, false, err
	}
	b.mu.Lock()
	tb.st = next.st
	b.mu.Unlock()
	return v, true, nil
}

// superviseNote records on to-do t's brief what its supervisor Agent (e.By) did about it without anyone above being
// told. Only the acts of the to-do's supervisor (an Agent, or the conversation that supervises it) are recorded; the
// newest uplink.RecordMost stay, and no scope change or mark of the clock is pushed out by them.
func (s *Service) superviseNote(ctx context.Context, t Todo, e BriefEvent) {
	if !s.isLeaderRef(e.By) && (t.Supervision == nil || t.Supervision.Supervisor != e.By) {
		return
	}
	b, err := s.ensureTaskBrief(ctx, t)
	if err == nil {
		e.At, e.Kind, e.Todo = time.Now().UTC(), briefEventSupervision, t.ID
		_, _, err = s.changeBrief(ctx, b.ID, func(tb *taskBrief) bool {
			tb.st.Log = uplink.Cut(append(tb.st.Log, e), func(x BriefEvent) bool { return x.Kind == briefEventSupervision }, uplink.RecordMost)
			return true
		})
	}
	if err != nil {
		s.logf("task %s: supervision record: %v", t.ID, err)
	}
}

// ensureTaskBrief is to-do t's brief, reconstructed now when it has none (a task from before briefs): its title as the
// goal, its notes as the prompt at hand-over (not the owner's words), when it was made, its conversation and its
// ledger's criteria. Nothing else is invented, and it is marked reconstructed.
func (s *Service) ensureTaskBrief(ctx context.Context, t Todo) (TaskBrief, error) {
	if v, ok := s.briefOfTodo(t.ID); ok {
		return v, nil
	}
	rec := briefRecord{CreatedAt: t.CreatedAt, StartedBy: briefByUnknown, Conversation: t.Origin, Goal: t.Title,
		Reconstructed: true, Handover: clipMiddle(strings.TrimSpace(t.Notes), briefHandoverMax/2)}
	if t.Supervision != nil {
		rec.DoneWhen, rec.ExpectMinutes = t.Supervision.DoneWhen, t.Supervision.ExpectMinutes
	}
	if _, err := s.putTaskBrief(ctx, rec, t.ID); err != nil {
		return TaskBrief{}, err
	}
	v, _ := s.briefOfTodo(t.ID) // the one it is on now: another call may have linked it first
	return v, nil
}

// backfillBriefs reconstructs the brief of every open task that has an agent and no brief (ensureTaskBrief), a few at
// a time: a task whose brief is being made with it has no agent linked yet, so it is never taken for one from before.
func (s *Service) backfillBriefs(ctx context.Context, tasks []Todo) {
	n := 0
	for _, t := range tasks {
		if t.DoneAt != nil || len(t.Agents) == 0 || n >= 20 {
			continue
		}
		if _, ok := s.briefOfTodo(t.ID); ok {
			continue
		}
		if _, err := s.ensureTaskBrief(ctx, t); err != nil {
			s.logf("task %s: reconstruct its brief: %v", t.ID, err)
		}
		n++
	}
}

// ---- who asked ----

// toolCallerKey carries the conversation a model's tool call came from (Tool), for what is made deep inside a tool to
// say who asked for it. The hub's own calls of a tool (runTool) carry none.
type toolCallerKey struct{}

type toolCaller struct{ machine, conversation string }

func withToolCaller(ctx context.Context, machine, conversation string) context.Context {
	return context.WithValue(ctx, toolCallerKey{}, toolCaller{machine, conversation})
}

// briefOrigin is who started the work conversation is handing out now: the turn it is on (assistant/turnctx). The
// owner's own message in it is the request, verbatim (the latest of theirs). A turn Persona or another conversation
// started (a supervision round, a notice, a follow-up, a routine's run, a relay) means the owner did not ask for this
// just now: the work is marked as started by the assistant, a leader or a routine, with what it followed, and no older
// message of the owner's is attributed; a relay that carried the owner's own words, as the hub verified them, passes
// them on. A turn not known (the manager restarted during it) says unknown.
func (s *Service) briefOrigin(ctx context.Context, conversation string) briefRecord {
	t, ok := turnctx.From(ctx)
	if !ok || t.Conversation != conversation {
		t, ok = s.turnCtx.Current(conversation)
	}
	if !ok {
		return briefRecord{StartedBy: briefByUnknown, Conversation: conversation}
	}
	return briefOfTurn(t, conversation)
}

// briefOfTurn is briefOrigin for turn t of conversation.
func briefOfTurn(t turnctx.TurnContext, conversation string) briefRecord {
	rec := briefRecord{StartedBy: briefByAssistant, Conversation: conversation}
	if n := len(t.Owner); n > 0 {
		o := t.Owner[n-1]
		rec.Request = ownerRequest(o.Text, o.At, firstNonEmpty(o.Conversation, conversation), o.MessageID)
		rec.Request.Via = o.Via
		if o.Conversation == "" {
			rec.StartedBy = briefByOwner
			return rec
		}
	}
	switch {
	case t.Origin == turnctx.Wake:
		rec.Trigger = "wake"
	case t.Kind == proto.SourcePatrol:
		rec.StartedBy, rec.Trigger, rec.TriggerTitle = briefByRoutine, "routine", t.Title
	case t.Kind == proto.SourceFollowup:
		rec.Trigger, rec.TriggerTitle = "followup", t.Title
	case t.Kind == proto.SourceSupervision:
		rec.Trigger = "supervision"
	case t.Kind == proto.SourceConversation:
		rec.Trigger, rec.TriggerTitle = "conversation", t.Title
	case t.Kind == proto.SourceMeeting:
		rec.Trigger, rec.TriggerTitle = "meeting", t.Title
	default:
		rec.Trigger, rec.TriggerTitle = "notice", t.Title
	}
	rec.TriggerTitle = clip(oneLine(rec.TriggerTitle), 120)
	return rec
}

// callerOrigin is briefOrigin for the conversation whose tool call this is (withToolCaller); the hub's own call, or one
// from another conversation than the task's, is the hub's.
func (s *Service) callerOrigin(ctx context.Context, conversation string) briefRecord {
	c, ok := ctx.Value(toolCallerKey{}).(toolCaller)
	if !ok || c.conversation != conversation {
		return briefRecord{StartedBy: briefByHub, Conversation: conversation}
	}
	return s.briefOrigin(ctx, conversation)
}

// briefFor makes the brief of a task handed out outside a plan (startAgent's task, an adopted agent, an agent that
// became a task): who asked is origin, the goal its title, done as given. Logged, never fatal: the task goes on.
func (s *Service) briefFor(ctx context.Context, origin briefRecord, todo Todo, doneWhen []string, expect int) {
	origin.Goal, origin.DoneWhen, origin.ExpectMinutes = todo.Title, doneWhen, expect
	if _, err := s.putTaskBrief(ctx, origin, todo.ID); err != nil {
		s.logf("task %s: brief: %v", todo.ID, err)
	}
}

type TaskEstimateEvidence = todorecord.TaskEstimateEvidence

// ---- superseding ----

// supersedeProblems checks each task's supersedes when a plan is made (supersedeRefusal), and that no two tasks of the
// plan replace the same to-do.
func (s *Service) supersedeProblems(ctx context.Context, conversation string, tasks []PlanTask) (problems []error) {
	seen := map[string]bool{}
	for i, t := range tasks {
		if t.Supersedes == "" {
			continue
		}
		err := s.supersedeRefusal(ctx, conversation, t)
		if seen[t.Supersedes] {
			err = fmt.Errorf("supersedes %s: another task of this plan replaces it already", t.Supersedes)
		}
		seen[t.Supersedes] = true
		problems = appendTaskError(problems, i, err)
	}
	return problems
}

// supersedeRefusal says why task may not replace the to-do it supersedes: there is none, this conversation neither
// opened nor supervises it, it is closed (a failed start is not) or a concern, or it is an ancestor of the task: the
// to-do the task runs on, the request it is a piece of, or one either continues.
func (s *Service) supersedeRefusal(ctx context.Context, conversation string, task PlanTask) error {
	id := task.Supersedes
	t, ok := s.todoNow(id)
	ancestors := slices.Concat(s.continuationTodos(task.ReuseTodo), s.continuationTodos(task.PartOf))
	_, foreign := s.taskTodoForConversation(ctx, conversation, id)
	switch {
	case !ok:
		return fmt.Errorf("supersedes %s: there is no such to-do", id)
	case foreign != nil:
		return fmt.Errorf("supersedes %s: it is not yours to replace: only a to-do this conversation opened or supervises is", id)
	case t.DoneAt != nil:
		return fmt.Errorf("supersedes %s: it is already done", id)
	case t.IsConcern():
		return fmt.Errorf("supersedes %s: a concern closes only once its outcome is reported", id)
	case slices.Contains(ancestors, id):
		return fmt.Errorf("supersedes %s: the task runs on it, is a piece of it or continues it, so it cannot replace it", id)
	}
	return nil
}

// supersedeOnStart closes the to-do a started plan task replaces (its supersedes) as superseded by successor, the
// task's to-do; a refusal leaves both as they are, the new one running.
func (s *Service) supersedeOnStart(ctx context.Context, conversation string, task PlanTask, successor Todo) {
	if task.Supersedes == "" {
		return
	}
	if err := s.supersede(ctx, conversation, task, successor.ID); err != nil {
		s.logf("task %s: supersede %s: %v", successor.ID, task.Supersedes, err)
	}
}

// supersede checks task's supersedes again (it may have closed or changed hands since the plan was made), then closes
// it, releases its agents and points successor's brief link at it in one write (writeClose), which memory
// then follows, and does what a closed task's end does: its workspace and supervisor Agent let go, its parent looked
// at, its interrupted receipts resolved again (as rerouted, receiptResolution).
func (s *Service) supersede(ctx context.Context, conversation string, task PlanTask, successor string) error {
	if err := s.supersedeRefusal(ctx, conversation, task); err != nil {
		return err
	}
	if s.todoDB() == nil {
		return fmt.Errorf("superseding needs the store")
	}
	old := task.Supersedes
	follow, err := s.writeClose(ctx, old, db.Close{By: db.DoneBySuperseded, Successor: successor}, nil)
	if err != nil {
		return err
	}
	b := &s.tbriefs
	b.mu.Lock()
	if l, ok := b.links[successor]; ok {
		l.Continues = old
		b.links[successor] = l
	}
	b.mu.Unlock()
	follow(ctx)
	return nil
}

// successorOf is the to-do whose brief link continues to-do id (a take-over, or a to-do that superseded it); "" when
// none does.
func (s *Service) successorOf(id string) string {
	b := &s.tbriefs
	b.mu.Lock()
	defer b.mu.Unlock()
	for todo, l := range b.links {
		if l.Continues == id {
			return todo
		}
	}
	return ""
}
