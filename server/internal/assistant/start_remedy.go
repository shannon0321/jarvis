package assistant

import (
	"cmp"
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// StartRemedy records a saved attempt to repair a task's start.
type StartRemedy struct {
	State   string    `json:"state"`             // remedying, started, failed
	Attempt int       `json:"attempt,omitempty"` // legacy Assistant retries
	By      string    `json:"by,omitempty"`      // who acted last: assistant, user, hub
	Machine string    `json:"machine,omitempty"` // the machine id of the kept tab
	Pane    string    `json:"pane,omitempty"`    // the kept tab, while remedying
	Until   time.Time `json:"until,omitzero"`    // until when the computer keeps it
	Code    string    `json:"code,omitempty"`    // why it did not start: shell_waiting, agent_start_stalled…
	Reason  string    `json:"reason,omitempty"`  // the same in the user's language
	At      time.Time `json:"at"`                // when it last changed
}

// StartRemedy.State values.
const (
	remedying     = "remedying"
	remedyStarted = "started"
	remedyFailed  = "failed"
)

// feedStartRemedy is a step of a start being remedied (ref: the todo; body: startRemedyBody).
const feedStartRemedy = "start_remedy"

// startRemedyBody is a start_remedy feed item: what was done (screen, keys, retry) and how it ended (started,
// gave_up), by whom, and why in the user's words. Keys and text are what was typed; the screen read is not kept.
type startRemedyBody struct {
	Action     string   `json:"action"`
	By         string   `json:"by"`
	Attempt    int      `json:"attempt,omitempty"`
	Keys       []string `json:"keys,omitempty"`
	Text       string   `json:"text,omitempty"`
	Reason     string   `json:"reason,omitempty"`
	Suggestion string   `json:"suggestion,omitempty"`
	// LauncherFrom, LauncherTo: a retry on another launcher of the same computer (start_retry_launcher.go, #10365).
	LauncherFrom string `json:"launcher_from,omitempty"`
	LauncherTo   string `json:"launcher_to,omitempty"`
	// Choice: the id of the answer the owner gave the tab's startup question from the app (start_answer.go, #10365):
	// typed into the tab (action answer), or not, the question having left the tab's last line before it came
	// (answer_not_typed: answered at the computer, or gone by itself).
	Choice string `json:"choice,omitempty"`
}

// keptTabCode: a start refusal whose tab the computer keeps for someone to look at or answer.
func keptTabCode(code string) bool {
	return code == proto.CodeShellWaiting || code == proto.CodeAgentStartStalled
}

// keptTabOf is the tab task t's last start stopped in (keptTabCode) while its computer still keeps it (kept_until
// ahead of now), "" when there is none: a retry starts there (the node claims it, node/startremedy.go) rather than in a
// new tab that would stop on the same shell question (#10365). Its question still there, the node refuses at once and
// keeps the tab.
func keptTabOf(t PlanTask, now time.Time) string {
	if !keptTabCode(t.ErrorCode) || t.ErrorArgs["pane"] == "" {
		return ""
	}
	until, err := time.Parse(time.RFC3339, t.ErrorArgs["kept_until"])
	if err != nil || !now.Before(until) {
		return ""
	}
	return t.ErrorArgs["pane"]
}

// remedyOf is the plan task of todo id whose start is being remedied, with its plan and index: the plan that binds it
// now (currentPlanAssignment), also for a to-do a plan took over through todo_id, which has no plan id of its own (#8770).
func (s *Service) remedyOf(ctx context.Context, id string) (Todo, *TaskPlan, int, error) {
	todo, ok := s.todoNow(id)
	if !ok {
		return Todo{}, nil, 0, managerstore.ErrTodoNotFound
	}
	p, i, err := s.currentPlanAssignment(ctx, todo)
	if err != nil {
		return todo, nil, 0, err
	}
	return todo, p, i, nil
}

// remedyStep writes a start_remedy item into conversation's feed for todo.
func (s *Service) remedyStep(ctx context.Context, conversation, todo string, b startRemedyBody) {
	if _, err := s.appendFeed(ctx, conversation, feedStartRemedy, todo, b); err != nil {
		s.logf("task %s: remedy step: %v", todo, err)
	}
}

// remedyStarted completes a saved repair when its pending start succeeds.
func (s *Service) remedyStarted(ctx context.Context, planID, conversation string, i int, t PlanTask) {
	if t.Start == nil || t.Start.State != remedying {
		return
	}
	_ = s.patchPlanTask(ctx, planID, i, func(pt *PlanTask) {
		if pt.Start != nil {
			pt.Start.State, pt.Start.Pane, pt.Start.At = remedyStarted, "", time.Now().UTC()
		}
	})
	s.remedyStep(ctx, conversation, t.TodoID, startRemedyBody{Action: "started", By: cmp.Or(t.Start.By, "assistant"), Attempt: t.Start.Attempt})
	// The supervisor tells the user it started after all, and why it had not.

}

// giveUpStart fails task todo's start that was being remedied for good, as a start that could not be remedied fails:
// its start_error, the failed receipt, the bot's report. told: the user heard of it in the main conversation; else
// the hub tells them itself there and pushes it (failedStartNotice).
func (s *Service) giveUpStart(ctx context.Context, id, by string, told bool) {
	todo, p, i, err := s.remedyOf(ctx, id)
	if err != nil {
		return
	}
	pt := p.Tasks[i]
	if pt.Start == nil || pt.Start.State != remedying {
		return
	}
	if s.taskStartOnWay(id) || pt.Queue != nil {
		return
	}
	reason := cmp.Or(pt.Start.Reason, pt.Error)
	if err := s.patchPlanTask(ctx, p.ID, i, func(t *PlanTask) {
		if t.Start != nil {
			t.Start.State, t.Start.By, t.Start.At = remedyFailed, by, time.Now().UTC()
		}
	}); err != nil {
		s.logf("task %s: give up its start: %v", id, err)
		return
	}
	if err := s.failTodo(ctx, id, reason); err != nil {
		s.logf("task %s: fail: %v", id, err)
	}
	s.tasks.mu.Lock()
	s.tasks.receipted[id] = time.Now()
	s.tasks.mu.Unlock()
	s.remedyStep(ctx, p.Conversation, id, startRemedyBody{Action: "gave_up", By: by, Attempt: pt.Start.Attempt, Reason: reason})
	_, _ = s.appendFeed(ctx, p.Conversation, feedReceipt, id, receiptBody{Title: pt.Title, State: "failed",
		Summary: i18n.T(s.lang(ctx), "assistant-tasks.failed_start", i18n.Args{"reason": reason})})
	if t, ok := s.todoNow(id); ok {
		todo = t
	}
	s.taskReport(todo, reportFailed, pt.Machine, [2]string{}, reason, nil)
	if !told {
		s.failedStartNotice(ctx, p.Conversation, todo, pt.Machine, reason)
	}
}

// failedStartNotice tells the user in conversation that task t did not start, and why, and pushes it: what the hub
// says itself when the supervision turn that saw the failure did not (#2570).
func (s *Service) failedStartNotice(ctx context.Context, conversation string, t Todo, machine, reason string) {
	text := i18n.T(s.lang(ctx), "assistant-tasks.start_remedy_notice", i18n.Args{"title": t.Title, "reason": reason})
	if _, err := s.appendFeed(ctx, conversation, feedNotice, "", noticeBody{Text: text}); err != nil {
		s.logf("task %s: notice: %v", t.ID, err)
	}
	s.notifyTaskFailed(ctx, t, machine, reason)
}

// remedyWatch expires saved repairs whose tab is no longer kept and that are not starting again:
// on the supervisor's tick, so a hub restarted meanwhile catches up. history is the sweep's one read of the plans
// (planHistoryOnce): it only picks the starts to give up, and giveUpStart reads the one it gives up again.
func (s *Service) remedyWatch(ctx context.Context, t Todo, now time.Time, history func(context.Context) ([]*TaskPlan, error)) {
	if len(t.Agents) > 0 || t.DoneAt != nil {
		return
	}
	p, i, err := s.currentPlanAssignmentIn(ctx, t, history)
	if err != nil {
		return
	}
	if r := p.Tasks[i].Start; r != nil && r.State == remedying && p.Tasks[i].Queue == nil && !r.Until.IsZero() && now.After(r.Until) {
		s.giveUpStart(ctx, t.ID, "hub", false)
	}
}

// failSeen is a failed start a supervision message carried: when it was put into the message, and the conversation
// the message is for ("" when it is not known: any held conversation's turn then ends it, as before #4927).
type failSeen struct {
	at time.Time
	to string
}

// remedyGoesTo records the conversation that received a start failure.
func (s *Service) remedyGoesTo(to string, list []superviseSignal) {
	b := &s.supervise
	b.mu.Lock()
	defer b.mu.Unlock()
	b.init()
	now := time.Now()
	for _, g := range list {
		if g.Kind == sigWorkerFault && g.FaultKind == "start_failed" {
			b.failSeen[g.Todo] = failSeen{at: now, to: to}
		}
	}
}

// remedyTurnEnded: conversation id's turn ended. A supervision turn that carried a failed start (by its
// hold, in the conversation the message was for) ends what it left: a start still being remedied and not starting
// again fails for good; a failure the turn did not tell the user about gets the hub's notice.
func (s *Service) remedyTurnEnded(ctx context.Context, id string) {
	b := &s.supervise
	b.mu.Lock()
	held, ok := s.turns.HeldSince(id)
	told := s.turns.Shown(id)
	var due []string
	if ok {
		for todo, seen := range b.failSeen {
			if seen.to != "" && seen.to != id {
				continue // another conversation's message carried it
			}
			if !held.Before(seen.at) {
				due = append(due, todo)
				delete(b.failSeen, todo)
			}
		}
	}
	b.mu.Unlock()
	for _, todo := range due {
		t, ok := s.todoNow(todo)
		if !ok {
			continue
		}
		switch {
		case t.FailedStart() && !told:
			s.failedStartNotice(ctx, t.Origin, t, "", t.StartError)
		case t.DoneAt == nil && !t.FailedStart():
			s.giveUpStart(ctx, todo, "assistant", told)
		}
	}
}
