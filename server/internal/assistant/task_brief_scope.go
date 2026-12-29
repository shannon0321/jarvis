package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/shannon0321/jarvis/server/internal/assistant/tasks"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/acceptance"
	"github.com/shannon0321/jarvis/server/internal/assistant/criteria"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// ---- scope changes and the clock (#3822) ----
//
// After a task is handed out, todo_update records changes to criteria and checks in its brief's log. The entry says
// what changed and why, and leaves the criteria and expected time in effect; the original brief is kept. New criteria
// come with the effects they have the task take (effectgate.IsEffect): one the task did not declare (declaredEffects)
// is a step only the owner may allow, refused unless the owner's own message started the turn that makes it, and that
// message is kept on the entry. The effects of a change are the task's declared ones from then on.
//
// The clock: a brief past max(expect_minutes × 3, a day) since it was handed out (or since its latest scope change)
// with no end raises one overdue signal to its supervisor, recorded in the log; a scope change starts the clock again.

const (
	briefCompletionReport = "report_to_supervisor"
	briefCompletionReview = "task_review"
	briefCompletionJudge  = "judge"
)

// scopeChange is one change to a task's scope, as applyScope takes it: the whole criteria list after it (DoneWhen nil
// keeps the criteria) and Expect, the expected time (0 keeps it). The owner-readable line of the change is made from
// its difference. Effects: the irreversible actions its criteria have the task take (effectgate.IsEffect), sorted; nil
// when the caller did not say. Approval: the owner's message that started the turn making the change, nil when there
// is none.
type scopeChange struct {
	By, Why      string
	DoneWhen     []string
	Effects      []string
	Checks       []acceptance.Declared // typed checks declared on the criteria as they are after the change
	Expect       int
	SpecEdit     bool
	Title, Notes *string
	Approval     *BriefRequest
	afterCommit  func() // test synchronization after the brief commit and before ledger propagation; nil in production
}

// errScopeNothing: the change changes nothing (the same criteria and time, no words).
var errScopeNothing = errors.New("nothing to change")

// applyScope appends c to the log of to-do t's brief (reconstructed first when it has none) and applies the criteria
// and expected time it leaves to the ledger of every open to-do on that brief. The brief as it is then.
func (s *Service) applyScope(ctx context.Context, t Todo, c scopeChange) (TaskBrief, error) {
	// A scope's brief commit and its ledger propagation are one ordered transition. Otherwise an older writer paused
	// after its commit can write older criteria after a newer scope has already reached the ledgers.
	b := &s.tbriefs
	b.writeMu.Lock()
	defer b.writeMu.Unlock()
	current, ok := s.todoNow(t.ID)
	if !ok {
		return TaskBrief{}, fmt.Errorf("no task %q", t.ID)
	}
	t = current
	if t.DoneAt != nil {
		return TaskBrief{}, fmt.Errorf("task %s is done already: its brief is closed; hand out a new task for what is left", t.ID)
	}
	brief, err := s.ensureTaskBrief(ctx, t)
	if err != nil {
		return TaskBrief{}, err
	}
	if brief.ID == "" {
		return TaskBrief{}, fmt.Errorf("task %s has no brief", t.ID)
	}
	next := brief.Criteria
	expect := max(0, min(c.Expect, 24*60))
	if c.DoneWhen != nil {
		var err error
		if next, err = criteria.Replacement(brief.Criteria, c.DoneWhen); err != nil {
			return TaskBrief{}, fmt.Errorf("todo_update: %w; nothing was written", err)
		}
	}
	var held []acceptance.Check
	if t.Supervision != nil {
		held = t.Supervision.Checks
	}
	merged, err := acceptance.Apply(next, held, c.Checks)
	if err != nil {
		return TaskBrief{}, fmt.Errorf("todo_update: %w; nothing was written", err)
	}
	criteriaChanged := !slices.Equal(brief.Criteria, next)
	checksChanged := !slices.Equal(held, merged)
	if !criteriaChanged && !checksChanged && (expect == 0 || expect == brief.ExpectNow) {
		return brief, errScopeNothing
	}
	kind := briefEventScope
	var risk []string
	if expect > 0 && !criteriaChanged && !checksChanged {
		// Estimate explanations are audit data and never extend the authorized work.
		kind = briefEventEstimate
	} else if c.Effects == nil && c.Approval == nil && slices.ContainsFunc(next, func(x string) bool { return !slices.Contains(brief.Criteria, x) }) {
		// What new criteria have the task take is the caller's to declare: not declared, they may add anything.
		return TaskBrief{}, errors.New("todo_update: done_when adds criteria: give effects, the irreversible actions they have the task take " +
			"(merge, push, deploy-test, deploy-production, send, delete, spend; [] for none); nothing was applied")
	} else if declared, _, ok := s.declaredEffects(ctx, t); !ok {
		risk = c.Effects
	} else {
		risk = slices.DeleteFunc(slices.Clone(c.Effects), func(a string) bool { return slices.Contains(declared, a) })
	}
	if len(risk) > 0 && c.Approval == nil {
		return TaskBrief{}, fmt.Errorf("this change adds a step only the owner may allow (%s): it was not applied. Ask the owner "+
			"(use the runtime's native question tool in the owner's conversation, or report the question to your supervisor), and call todo_update again in the turn their answer starts",
			strings.Join(risk, ", "))
	}
	scopes := 0
	for _, e := range brief.Log {
		if tasks.RestartsClock(e) {
			scopes++
		}
	}
	if scopes >= briefLogMax {
		return TaskBrief{}, fmt.Errorf("task %s's scope changed %d times already: this is other work by now; close it (task_review) and hand out a new task", t.ID, scopes)
	}
	estimateSource := ""
	if expect > 0 && brief.EstimateSourceNow != "" {
		estimateSource = briefEstimateOverride
	}
	ev := BriefEvent{At: time.Now().UTC(), Kind: kind, Todo: t.ID, By: c.By, Change: clip(oneLine(c.Why), 300),
		Why: clip(oneLine(c.Why), 300), ExpectMinutes: expect, EstimateSource: estimateSource, Effects: c.Effects}
	if criteriaChanged {
		ev.DoneWhen = next
	}
	if len(risk) > 0 { // the owner's message that allowed it stays on the entry
		ev.Approval = c.Approval
	}
	apply := func(id string, scope TaskBrief, track bool) func(*Supervision) bool {
		return func(v *Supervision) bool {
			if track && !slices.Equal(v.DoneWhen, scope.Criteria) {
				v.SpecRev++
				at := time.Now().UTC()
				v.SpecUpdatedAt = &at
				v.Control.NoteSpecWrite(ctx, v.Supervisor, v.SeenSpecRev, v.SpecRev)
			}
			v.DoneWhen, v.ExpectMinutes = slices.Clone(scope.Criteria), scope.ExpectNow
			if id == t.ID {
				v.Checks = merged
			} else {
				setReviewChecks(v, c.Checks)
			}
			if criteriaChanged && (v.State == reviewAccepted || v.State == reviewCancelled) {
				// The terminal review covered the old criteria, not this new scope (#6880).
				v.State = supervision.ResumedState(v.Round)
			}
			return true
		}
	}
	var persist func(TaskBrief, json.RawMessage) error
	if c.Title != nil || c.Notes != nil {
		persist = func(scope TaskBrief, raw json.RawMessage) error {
			return s.writeCombinedScope(ctx, t, managerstore.TodoScopeEdit{
				Title: c.Title, Notes: c.Notes, BriefID: scope.ID, BriefState: raw,
			}, apply(t.ID, scope, false))
		}
	}
	brief, _, err = s.changeBriefLocked(ctx, brief.ID, func(tb *taskBrief) bool {
		tb.st.Log = append(tb.st.Log, ev)
		return true
	}, persist)
	if err != nil {
		return TaskBrief{}, err
	}
	if c.afterCommit != nil {
		c.afterCommit()
	}
	for _, id := range s.briefTodos(brief.ID) {
		if id == t.ID && persist != nil {
			continue
		}
		o, ok := s.todoNow(id)
		// A task with no ledger gets none here: a ledger moves its notices into supervision messages (#4101).
		if !ok || o.DoneAt != nil || o.Supervision == nil {
			continue
		}
		if _, _, err := s.updateSupervision(ctx, id, apply(id, brief, c.SpecEdit)); err != nil {
			s.logf("task %s: scope: ledger: %v", id, err)
		}
	}
	s.todosChanged(ctx)
	return brief, nil
}

// writeCombinedScope publishes the metadata and criteria with one spec revision. Review admission and metadata-only
// writes take the same locks, so a reader sees either the old specification or the whole edit.
func (s *Service) writeCombinedScope(ctx context.Context, t Todo, edit managerstore.TodoScopeEdit, apply func(*Supervision) bool) error {
	finishTodoWrite := s.todos.BeginWrite()
	defer finishTodoWrite()
	s.supervise.writeMu.Lock()
	defer s.supervise.writeMu.Unlock()
	_, written, err := s.writeSupervisionChange(ctx, t.ID, time.Now(), func(current Todo) bool {
		return t.Supervision != nil && current.DoneAt == nil && current.Supervision != nil && current.Supervision.Supervisor == t.Supervision.Supervisor
	}, apply, ledgerWrite{scope: &edit})
	if err == nil && !written {
		return managerstore.ErrTodoChanged
	}
	return err
}

// scopeTask reports whether the scope write also saved the title or notes.
func (s *Service) scopeTask(ctx context.Context, t Todo, change scopeChange) (string, bool, error) {
	if origin := s.callerOrigin(ctx, change.By); origin.Request != nil && len(origin.Request.Via) == 0 {
		change.Approval = origin.Request
	}
	started := time.Now()
	brief, err := s.applyScope(ctx, t, change)
	if errors.Is(err, errScopeNothing) {
		return fmt.Sprintf("Task %s already has the requested criteria and checks. No edits made, nothing logged.", t.ID), false, nil
	}
	if err != nil {
		return "", false, err
	}
	s.mainAdvancedTask(ctx, change.By, t, started)
	savedMetadata := change.Title != nil || change.Notes != nil
	if savedMetadata {
		s.linksChanged(ctx)
	}
	result := fmt.Sprintf("Logged on task %s's brief.", t.ID)
	if brief.Log[len(brief.Log)-1].DoneWhen != nil {
		s.tellAgentsScope(ctx, t, brief.Criteria)
		result += " Criteria now: " + criteria.Count(brief.Criteria) + " (the list you gave; todo_get reads it)."
	}
	return result, savedMetadata, nil
}

// tellAgentsScope tells the Agents working on task t that what done means changed, with the whole list as it is now:
// the list an Agent was handed with its task, replaced. An Agent that has stopped is not woken (its successor's first
// message carries the list).
func (s *Service) tellAgentsScope(ctx context.Context, t Todo, criteria []string) {
	live := liveTaskAgents(s.taskAgents(ctx, t))
	if len(live) == 0 {
		return
	}
	text := prompts.RenderTaskScopeChanged(criteria)
	for _, c := range live {
		if err := s.sendToSession(context.WithoutCancel(ctx), c.MachineID, c.SessionID, text); err != nil {
			s.logf("task %s: scope change to %s/%s: %v", t.ID, c.MachineID, short(c.SessionID), err)
		}
	}
}

// briefFromView rebuilds the mutable brief helpers without changing the stored record.
func briefFromView(v TaskBrief) *taskBrief {
	return &taskBrief{rec: v.BriefRecord, st: briefState{Log: v.Log, Result: v.Result}}
}

// recordBriefCompletion keeps the first active completion of the current task_plan round. report_to_supervisor is
// normally earliest; recordBriefResult covers supervisor acceptance and judgeClose when no such report arrived.
func (s *Service) recordBriefCompletion(ctx context.Context, t Todo, source string, now time.Time) {
	if t.Supervision == nil || t.StartError != "" {
		return
	}
	brief, ok := s.briefOfTodo(t.ID)
	if !ok {
		return
	}
	tb := briefFromView(brief)
	if _, estimateSource, _ := tb.model().EstimateState(); estimateSource == "" {
		return // manual and pre-feature work has no automatic estimate history
	}
	if tip := s.briefTip(brief.ID); tip != "" && tip != t.ID {
		return // a late report from a superseded leg is not this brief's completion
	}
	roundID, start, ok := tb.model().RoundFor(t.ID, t.ReopenedAt)
	if !ok || tb.model().CompletionFor(roundID, t.ID) != nil {
		return
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	actual := 1 // sub-minute work and an equal timestamp both remain a real, nonzero sample
	if elapsed := now.Sub(start); elapsed > 0 {
		actual = int((elapsed + time.Minute - 1) / time.Minute)
	}
	ev := BriefEvent{At: now.UTC(), Kind: briefEventCompletion, Todo: t.ID, Source: source, RoundID: roundID, ActualMinutes: actual}
	_, changed, err := s.changeBrief(ctx, brief.ID, func(current *taskBrief) bool {
		if current.model().CompletionFor(roundID, t.ID) != nil {
			return false
		}
		current.st.Log = append(current.st.Log, ev)
		return true
	})
	if err != nil {
		s.logf("task %s: completion duration: %v", t.ID, err)
		return
	}
	if changed {
		s.todosChanged(ctx)
	}
}
