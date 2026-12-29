package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/ai"
	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistant/ownerline"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

// Closing a finished task (#1092). When a task's agents have all stopped and its receipt
// went out, the judge model reads the task's title, the prompt it was handed out with and what its agents said last,
// and only "done" closes the todo (done_by auto, with why). Anything else — not finished, waiting on someone,
// needing the user, unsure, no model, a model error, an agent whose turn the model service cut off (#1516) — leaves
// it open. A todo the user reopened is not closed again by the same stretch of work. A supervised task (supervise.go)
// is not closed at all: finished, it waits for its supervisor's review. While assistant.done_needs_delivery is on (off
// by default), done also needs the work live and checked (or nothing to ship): one its Agent reported held at a PR,
// merged or off by default stays open as undelivered (delivery.go). Every verdict is kept on the todo as its
// check (task_check.go), so an open task can say why it is not done.

const (
	verdictDone      = "done"
	verdictNotDone   = "not_done"
	verdictWaiting   = "waiting"
	verdictNeedsUser = "needs_user"
	verdictUnsure    = "unsure"
	// verdictUndelivered: done as asked, but its work is not live yet (delivery.go); the hub's own, not the model's.
	verdictUndelivered = "undelivered"
)

// taskDoneTimeout bounds one judgment (reading the replies and the model).
var taskDoneTimeout = 90 * time.Second

// taskDoneRetryAfter is how long a failed judgment waits before it is asked once more.
var taskDoneRetryAfter = 3 * time.Second

// taskDoneReply is one agent's last reply used for deterministic completion checks.
type taskDoneReply struct {
	Machine, Ask, Text string
	From               string `json:"from,omitempty"`
	Source             string `json:"source,omitempty"`
	Earlier            string `json:"earlier,omitempty"`
}

// taskDoneCheck is one judgment, as POST /api/v1/todos/{id}/done-check answers it.
type taskDoneCheck struct {
	Verdict    string `json:"verdict"`
	Reason     string `json:"reason"`
	WouldClose bool   `json:"would_close"`
	Skip       string `json:"skip"` // why the automatic pass would not judge it now; "" when it would
	Replies    int    `json:"replies"`
	// Delivery: how far the work went out, as its Agent reported it, when the delivery is judged (done_needs_delivery).
	Delivery *TodoDelivery `json:"delivery,omitempty"`
	// AutoCheck: the judge's own check of a supervised task's done_when, when asked (taskDoneInput.Checks,
	// supervise_sample.go).
	AutoCheck *taskAutoCheck `json:"auto_check,omitempty"`
	// Detail: what the supervisor is told in place of the verdict's words and reason, in the owner's language, when the
	// hub can say more than either (an agy pane not linked to its conversation, agy_unlinked.go); "" otherwise.
	Detail string `json:"detail,omitempty"`
	// reasonKey: the i18n key of the hub's own reason, when it decided without the model (the todo's check says it in
	// the user's language, task_check.go); "" for the judge's.
	reasonKey string
}

// autoDoneSkip says why the hub would not judge t now: "" when it would. work is when one of its agents last started
// a turn (worked false: not known, a hub restarted since).
func autoDoneSkip(t Todo, work time.Time, worked bool) string {
	switch {
	case t.Origin == "":
		return "not_a_task" // a todo the user made by hand: only they close it
	case t.Cancelled():
		return "cancelled"
	case t.DoneAt != nil:
		return "done"
	case t.ReopenedAt != nil && !(worked && work.After(*t.ReopenedAt)):
		return "reopened" // no new turn since the user reopened it
	}
	if _, ok := todoSupervisorAgent(t); ok && !supervisesMembers(t) {
		// A supervisor's own turns are coordination. Judge the work of the members or pieces instead.
		return "supervisor"
	}
	return ""
}

// doneSkip is autoDoneSkip, and also "supervisor" for a to-do run by a planned supervisor Agent whose pieces (child to-dos)
// are open, however many rows of its own it has: a stray row there is no member that finished the to-do.
func (s *Service) doneSkip(t Todo, work time.Time, worked bool) string {
	if skip := autoDoneSkip(t, work, worked); skip != "" {
		return skip
	}
	if _, ok := todoSupervisorAgent(t); ok && !isMemberSupervised(t) {
		todoRead := s.todos.Read()
		defer todoRead.Close()
		for _, c := range todoRead.Entries() {
			if c.DoneAt == nil && !c.Cancelled() && todoRead.HasAncestor(c.ID, t.ID) {
				return "supervisor"
			}
		}
	}
	return ""
}

// taskReplies are the last replies of t's active agents: the whole last answer read from the agent's transcript, or
// the session list's clipped last_text when that cannot be read.
func (s *Service) taskReplies(ctx context.Context, t Todo) (out []taskDoneReply, sideTurnBlocked bool) {
	for _, a := range t.Agents {
		if a.ReleasedAt != nil || a.DismissedAt != nil || isTodoSupervisorRow(t, a) {
			continue
		}
		m, ok := s.device(ctx, a.MachineID)
		if !ok {
			continue
		}
		earlier, items, read := s.lastTwoTurns(ctx, m.ID, a.SessionID)
		if read && supervision.AwaitingAnswer(items) {
			return nil, false // one unfinished agent invalidates the whole task's completion evidence
		}
		ask, text := turnExchange(items)
		from, source := taskTurnSource(t, items)
		if source != "" {
			current, ok := s.todoNow(t.ID)
			s.tasks.mu.Lock()
			since := s.tasks.working[t.ID]
			s.tasks.mu.Unlock()
			if report, evidence, valid := freshTaskDoneReport(current, items, since); ok && valid && source != "meeting" {
				text = strings.Join(append([]string{text, report}, evidence...), "\n")
			} else {
				sideTurnBlocked = true
			}
		}
		if text == "" {
			if c, ok := s.session(ctx, m.ID, a.SessionID); ok {
				text = strings.TrimSpace(c.LastText)
			}
		}
		if text == "" {
			continue
		}
		if source == "" && sameRequest(ask, t.Notes) {
			ask = "" // the turn that answers the task's own prompt: the prompt is already in the input
		}
		r := taskDoneReply{Machine: m.Name, From: from, Source: source, Ask: clipMiddle(ask, 500), Text: clipMiddle(text, 1500)}
		if ask != "" && source == "" {
			// The user's own follow-up in the task's session (not a side conversation): a short "done?" gets a short "yes,
			// all done"; the report of the work is in the turn before, which the judge reads with it (#3111).
			if _, before := turnExchange(earlier); before != "" && before != text {
				r.Earlier = clipMiddle(before, 1500)
			}
		}
		out = append(out, r)
	}
	return out, sideTurnBlocked
}

// lastTurn reads the latest exchange, not necessarily a user request about the task.
// Completion separately retains and gates its peer/injected provenance.
func (s *Service) lastTurn(ctx context.Context, machine, sid string) (ask, answer string) {
	items, _ := s.lastTurnItems(ctx, machine, sid)
	return turnExchange(items)
}

// lastTurnItems are the items of the agent's latest turn, as the node pages them (from its last user prompt on);
// ok is false when the node could not be asked.
func (s *Service) lastTurnItems(ctx context.Context, machine, sid string) (items []proto.Item, ok bool) {
	var res struct {
		Items []proto.Item `json:"items"`
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := s.call(cctx, machine, DeviceSessionItems, map[string]any{"session_id": sid, "turns": 1}, &res); err != nil {
		return nil, false
	}
	_, items = splitLastTurn(res.Items)
	return items, true
}

// lastTwoTurns are the items of the agent's turn before its latest one (earlier; none when there is none) and of its
// latest one (last), from one read of its last two turns; ok is false when the node could not be asked.
func (s *Service) lastTwoTurns(ctx context.Context, machine, sid string) (earlier, last []proto.Item, ok bool) {
	var res struct {
		Items []proto.Item `json:"items"`
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := s.call(cctx, machine, DeviceSessionItems, map[string]any{"session_id": sid, "turns": 2}, &res); err != nil {
		return nil, nil, false
	}
	earlier, last = splitLastTurn(res.Items)
	return earlier, last, true
}

// splitLastTurn splits items at the last turn's prompt (the last user message not queued, as the node counts turns):
// all of them are the last turn when no prompt is among them.
func splitLastTurn(items []proto.Item) (earlier, last []proto.Item) {
	for i := len(items) - 1; i > 0; i-- {
		if it := items[i]; it.Role == "user" && it.Kind == proto.KindText && !it.Queued && strings.TrimSpace(it.Text) != "" {
			return items[:i], items[i:]
		}
	}
	return nil, items
}

// turnExchange is what a turn's items say: the user's ask (its first user message; "" when none) and the agent's
// last reply ("" when none).
func turnExchange(items []proto.Item) (ask, answer string) {
	for _, it := range items {
		if it.Kind == proto.KindText && it.Role == "user" && strings.TrimSpace(it.Text) != "" {
			ask = strings.TrimSpace(it.Text)
			break
		}
	}
	for i := len(items) - 1; i >= 0; i-- {
		if it := items[i]; it.Kind == proto.KindText && it.Role == "assistant" && strings.TrimSpace(it.Text) != "" {
			return ask, strings.TrimSpace(it.Text)
		}
	}
	return ask, ""
}

// userStoppedNotice is the notice the transcript reader puts where the user stopped a turn (Claude Code's "[Request
// interrupted by user]", Codex's turn_aborted; transcript/user_text.go, codex.go).
const userStoppedNotice = turnmodel.LegacyInterrupted

// silentTurn: a turn the node could read (it has items, at least the prompt) in which the agent neither replied nor
// called a tool. Claude Code ends a turn so, without an error, when the model service answers 200 with nothing in it
// (it retries once with a hidden "no visible output" prompt, then stops); Codex's rollout maps to the same items.
// Thinking alone is no output: the user sees nothing.
func silentTurn(items []proto.Item) bool {
	none, stopped := turnWithoutOutput(items)
	return none && !stopped // stopped: the user stopped it (Esc), no failure to report
}

// turnWithoutOutput: a turn the node could read (none: it has items, at least the prompt) in which the agent neither
// replied nor called a tool, and whether the transcript says it was stopped (the interrupted notice). Thinking alone
// is no output.
func turnWithoutOutput(items []proto.Item) (none, stopped bool) {
	if len(items) == 0 {
		return false, false // nothing to go by (an older node, a runtime that does not page items): not judged silent
	}
	for _, it := range items {
		if turnmodel.IsInterruptedNotice(it) {
			stopped = true
		}
		if it.Role != "assistant" {
			continue
		}
		switch it.Kind {
		case proto.KindToolUse, proto.KindImage:
			return false, stopped
		case proto.KindText:
			if strings.TrimSpace(it.Text) != "" {
				return false, stopped
			}
		}
	}
	return true, stopped
}

// sameRequest: ask is the task's own prompt (as sent, maybe with context around it).
func sameRequest(ask, prompt string) bool {
	ask, prompt = oneLine(ask), oneLine(prompt)
	if ask == "" || prompt == "" {
		return ask == prompt
	}
	if r := []rune(prompt); len(r) > 80 {
		prompt = string(r[:80])
	}
	return strings.Contains(ask, prompt)
}

// clipMiddle keeps a long text's first and last n runes: a final answer says what was done first and what is left last.
func clipMiddle(s string, n int) string {
	if utf8.RuneCountInString(s) <= 2*n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "\n…\n" + string(r[len(r)-n:])
}

// judgeTaskDone checks legacy unsupervised work with deterministic rules only. Managed work waits for its supervisor.
func (s *Service) judgeTaskDone(ctx context.Context, t Todo) (taskDoneCheck, error) {
	if t.Supervision != nil {
		return taskDoneCheck{Verdict: verdictUnsure, Skip: "supervised"}, nil
	}
	replies, sideTurnBlocked := s.taskReplies(ctx, t)
	if len(replies) == 0 && !sideTurnBlocked {
		// Nothing to read because an agy pane is not linked to its conversation: say so, and where its reply may be
		// (#13456), rather than only that there was no reply.
		if detail := s.agyUnlinked(ctx, t); detail != "" {
			return taskDoneCheck{Verdict: verdictUnsure, Reason: reasonAgyUnlinked, reasonKey: checkReasonAgyUnlinked, Detail: detail}, nil
		}
	}
	if c, ok := taskDoneWithoutModel(replies, sideTurnBlocked); ok {
		if sideTurnBlocked {
			s.logf("task %s: side-conversation reply without current task completion evidence: left open", t.ID)
		}
		return c, nil
	}
	c := taskDoneCheck{Verdict: verdictUnsure, Replies: len(replies)}
	for _, r := range replies {
		if action := ownerline.ActionLine(r.Text); action != "" {
			c.Verdict, c.Reason = verdictNeedsUser, clip(oneLine(action), 40)
			return c, nil
		}
	}
	if s.doneNeedsDelivery(ctx) {
		d := reportedDelivery(t)
		c.Delivery = &d
		if d.Held() {
			c.Verdict = verdictUndelivered
			c.Reason = d.Gate
		}
	}
	return c, nil
}

// taskDoneWithoutModel is the deterministic verdict given before checking owner action lines: a reply from a side
// conversation with no evidence for this task, no reply at all, or a turn the model service cut off.
func taskDoneWithoutModel(replies []taskDoneReply, sideTurnBlocked bool) (c taskDoneCheck, ok bool) {
	c = taskDoneCheck{Replies: len(replies)}
	if sideTurnBlocked {
		c.Verdict, c.Reason, c.reasonKey = verdictNotDone, verdictWords[verdictNotDone], checkReasonSideTurn
		return c, true
	}
	if len(replies) == 0 {
		c.Verdict, c.Reason, c.reasonKey = verdictUnsure, "no reply of the Agent could be read", checkReasonNoReply
		return c, true
	}
	for _, r := range replies {
		if cutOff(r.Text) { // its turn was cut off by the model service: not finished, whatever came before (#1516)
			c.Verdict, c.Reason, c.reasonKey = verdictNotDone, "the model service cut its turn off", checkReasonInterrupted
			return c, true
		}
	}
	return c, false
}

// autoFinishTask: t's receipt went out (its agents all stopped). work is when one of them last started a turn. The
// judge records delivery and waiting state when it finds the work finished; it never closes the todo.
func (s *Service) autoFinishTask(t Todo, work time.Time, worked bool) {
	s.autoFinishTaskMode(t, work, worked, true)
}

// autoFinishTaskRetry is the supervision sweep's deferred pass. Its backoff replaces another inline three-second wait.
func (s *Service) autoFinishTaskRetry(t Todo, work time.Time, worked bool) {
	s.autoFinishTaskMode(t, work, worked, false)
}

func (s *Service) autoFinishTaskMode(t Todo, work time.Time, worked bool, immediateRetry bool) {
	if current, ok := s.todoNow(t.ID); ok && current.Supervision != nil {
		s.turnJudged(context.Background(), t.ID, taskDoneCheck{}, nil, "supervised")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), taskDoneTimeout)
	defer cancel()
	if skip := s.doneSkip(t, work, worked); skip != "" {
		if skip == "reopened" {
			s.logf("task %s: reopened by the user and no new turn since: not judged", t.ID)
		}
		s.turnJudged(ctx, t.ID, taskDoneCheck{}, nil, skip) // nothing to judge: the sweep does not ask again (task_turns.go)
		return
	}
	s.taskJudging(t.ID, 1) // the sweep leaves a turn alone while it is judged (resumeTurn)
	defer s.taskJudging(t.ID, -1)
	if !worked {
		work = t.CreatedAt
	}
	if !s.taskCompletionCurrent(ctx, t, work) {
		return
	}
	c, err := s.judgeTaskDone(ctx, t)
	if immediateRetry && err != nil && !ai.IsPaused(err) && !ai.IsNotConfigured(err) && ctx.Err() == nil {
		// One failed call (a model service hiccup, a reply that was no verdict) is asked once more before the task is
		// left unjudged (#3111); no model at all is not asked again.
		s.logf("task %s: done judge: %v (asked again)", t.ID, err)
		select {
		case <-time.After(taskDoneRetryAfter):
			c, err = s.judgeTaskDone(ctx, t)
		case <-ctx.Done():
		}
	}
	if !s.taskCompletionCurrent(ctx, t, work) {
		if cur, ok := s.todoNow(t.ID); !ok || cur.DoneAt != nil {
			s.logf("task %s: closed while judged: judgment dropped", t.ID) // accepted, cancelled or closed by hand (#7539)
		} else {
			s.logf("task %s: work changed while judged: left open", t.ID)
		}
		return
	}
	s.applyTaskDone(ctx, t, work, worked, c, err)
}

// applyTaskDone writes judgment c (err: the judge could not say) of task t, whose agents last started a turn at work
// (worked false: not known): the verdict on the todo, where its delivery is held, and then what follows a finished
// stretch of work. Every task waits for the main conversation's review or explicit user completion; none is closed
// here. autoFinishTask and Re-check with apply (doneCheckRoute) end here. A task closed since that stretch began
// (accepted, cancelled, closed by hand, or a review that has written its acceptance and not closed the to-do yet)
// gets none of it: the judgment is of work that is over (#7539).
func (s *Service) applyTaskDone(ctx context.Context, t Todo, work time.Time, worked bool, c taskDoneCheck, err error) {
	since := work
	if !worked {
		since = t.CreatedAt
	}
	if s.closedSince(t.ID, since) {
		s.logf("task %s: closed since the work judged began: judged %s, dropped", t.ID, cmp.Or(c.Verdict, "with an error"))
		s.turnJudged(ctx, t.ID, taskDoneCheck{}, nil, "done") // nothing to judge: the sweep does not ask again
		return
	}
	if ai.IsNotConfigured(err) && c.Verdict != verdictNeedsUser {
		// A missing provider is not a transient judge failure: keep the same localized explanation the settings row shows.
		// A deterministic owner-only action remains actionable without a judge and must reach the visible wait (#5732).
		c = taskDoneCheck{Verdict: verdictWaiting, Reason: mc(s.lang(ctx), s.noAPIStatus(ctx))}
	}
	if err == nil || ai.IsNotConfigured(err) {
		s.keepTaskCheck(ctx, t, work, c) // why it is (not) done, on the todo (task_check.go)
	}
	if err == nil && c.Delivery != nil && c.Verdict != verdictNotDone {
		s.setTaskDelivery(ctx, t.ID, *c.Delivery) // where it is held, on its card (delivery.go)
	}
	if t.Supervision == nil {
		if _, reporting := s.reporterOf(ctx, t.Origin); reporting {
			// An active reporting conversation deliberately keeps its task unsupervised (#12152): preserve its ordinary
			// quiet completion instead of attaching main here. Other legacy unsupervised tasks join main below (#5732).
			// judgeTaskDoneWith suppresses WouldClose for universal review; this legacy route alone restores main's verdict.
			c.WouldClose = c.Verdict == verdictDone
			s.turnJudged(ctx, t.ID, c, err, "")
			if err != nil {
				if !ai.IsPaused(err) {
					s.logf("task %s: done judge: %v (left open)", t.ID, err)
				}
				return
			}
			if !c.WouldClose {
				s.logf("task %s: not closed: %s (%s)", t.ID, c.Verdict, c.Reason)
				return
			}
			reason := c.Reason
			if reason == "" {
				reason = mc(s.lang(ctx), doneReasonFallback)
			}
			if !worked {
				work = t.CreatedAt
			}
			ok, err := s.finishCurrentTask(ctx, t.ID, reason, work)
			switch {
			case err != nil:
				s.logf("task %s: auto done: %v", t.ID, err)
			case ok:
				s.logf("task %s: done (auto): %s", t.ID, reason)
				s.taskClosedReport(t, reason)
			default:
				s.logf("task %s: changed while judged: left as it is", t.ID)
			}
			return
		}
		// Tasks created before universal supervision still join the main conversation instead of being closed (#5732).
		main := s.settings(ctx).Main
		if main == "" {
			// Without a reviewer, leave the turn unjudged so the same completed work reaches main after settings recover.
			s.logf("task %s: no main conversation to review delivery; left unjudged", t.ID)
			return
		}
		if err := s.superviseTodo(ctx, t.ID, main, nil, 0); err != nil {
			// Leave the turn unjudged so the next sweep can attach this legacy delivery and tell main after the
			// store recovers. Marking it now would strand an open task without anybody allowed to review it (#5732).
			return
		}
		if current, ok := s.todoNow(t.ID); ok {
			s.reviewStoppedWorkers(ctx, current)
			s.signal(superviseSignal{Todo: current.ID, Kind: sigWorkerStopped,
				Key: "legacy-completion@" + checkKey(since), Detail: c.Reason})
			s.turnJudged(ctx, current.ID, taskDoneCheck{}, nil, "supervised")
		}
	}
}

// doneCheckRoute: POST /api/v1/todos/{id}/done-check runs the judgment on a todo as it is and answers it. Without
// apply nothing is written (for looking into why a task was or was not closed). With {"apply": true} (Re-check, #4867)
// it writes the judgment as a finished stretch of work's is (applyTaskDone), when the hub would judge it at all (no
// skip) and its agents are still: applied says whether it did.
func (s *Service) doneCheckRoute() {
	s.handle("POST /api/v1/todos/{id}/done-check", func(w http.ResponseWriter, r *http.Request) {
		if !fullRole(r) {
			apierr.Write(w, http.StatusForbidden, errors.New("read-only role cannot judge todos"))
			return
		}
		if err := s.ensureTodosLoaded(r.Context()); err != nil {
			apierr.Write(w, http.StatusServiceUnavailable, errors.New("todos service unavailable"))
			return
		}
		id := r.PathValue("id")
		t, ok, err := s.todo(r.Context(), id)
		if err != nil {
			apierr.Write(w, http.StatusServiceUnavailable, errors.New("todos service unavailable"))
			return
		}
		if !ok {
			apierr.Write(w, http.StatusNotFound, managerstore.ErrTodoNotFound)
			return
		}
		var in struct {
			Apply bool `json:"apply"`
		}
		if r.ContentLength != 0 {
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
				apierr.Write(w, http.StatusBadRequest, err)
				return
			}
		}
		s.tasks.mu.Lock()
		work, worked := s.tasks.working[id]
		s.tasks.mu.Unlock()
		ctx, cancel := context.WithTimeout(r.Context(), taskDoneTimeout)
		defer cancel()
		apply := in.Apply && t.Supervision == nil && s.doneSkip(t, work, worked) == "" && s.taskRuntimeSettled(ctx, t)
		c, err := s.judgeTaskDone(ctx, t)
		if err != nil && c.Verdict != verdictNeedsUser {
			// An explicit owner action is deterministic and must still be applied; every other model error leaves the
			// judgment indeterminate (#5732).
			apierr.Write(w, http.StatusBadGateway, err)
			return
		}
		c.Skip = cmp.Or(c.Skip, s.doneSkip(t, work, worked))
		if c.Skip != "" {
			c.WouldClose = false
		}
		applied := false
		if apply && c.Skip == "" {
			since := work
			if !worked {
				since = t.CreatedAt
			}
			if s.taskCompletionCurrent(ctx, t, since) { // nothing started or changed while it was judged
				s.applyTaskDone(context.WithoutCancel(ctx), t, since, worked, c, nil)
				applied = true
			}
		}
		if !in.Apply {
			apierr.WriteJSON(w, c)
			return
		}
		out := struct {
			taskDoneCheck
			Applied bool   `json:"applied"`
			Stage   string `json:"stage,omitempty"`
		}{taskDoneCheck: c, Applied: applied}
		if cur, ok := s.todoNow(id); ok {
			out.Stage = cur.Stage
		}
		apierr.WriteJSON(w, out)
	})
}
