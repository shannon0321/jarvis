package assistant

import (
	"cmp"
	"context"
	"errors"
	"iter"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/tasks"

	"github.com/shannon0321/jarvis/server/internal/assistant/interruptbatch"
	"github.com/shannon0321/jarvis/server/internal/assistant/mdtext"
	"github.com/shannon0321/jarvis/server/internal/assistant/recovery"
	"github.com/shannon0321/jarvis/server/internal/assistant/sessionwait"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/usagelimit"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ---- following a task's agents ----

// taskAgents are the sessions of t's active agents, as the clients see them (with state).
func (s *Service) taskAgents(ctx context.Context, t Todo) []proto.Session {
	return s.taskAgentsIn(ctx, t, machineSessions{})
}

// machineSessions are the machines' session lists read so far in one pass over many tasks (taskAgentsIn), by
// machine: each machine is listed once for all of them, not once per task (#3029). A failed read is kept too.
type machineSessions map[string]machineList

type machineList struct {
	list []proto.Session
	err  error
	// unlisted: the computer has not said what it runs since the manager started, so a session absent from list is
	// unknown, not gone.
	unlisted bool
}

// taskAgentsIn is taskAgents with the lists already read in this pass; the machines it lists are added to lists.
func (s *Service) taskAgentsIn(ctx context.Context, t Todo, lists machineSessions) []proto.Session {
	return tasks.LinkedSessions(ctx, activeTaskLinks(t), func(ctx context.Context, machine string) ([]proto.Session, error) {
		read := s.listIn(ctx, lists, machine)
		return read.list, read.err
	})
}

func activeTaskLinks(t Todo) iter.Seq[tasks.AgentLink] {
	return func(yield func(tasks.AgentLink) bool) {
		for _, agent := range t.Agents {
			if agent.ReleasedAt != nil || agent.DismissedAt != nil {
				continue
			}
			if !yield(tasks.AgentLink{Machine: agent.MachineID, Session: agent.SessionID, Supervisor: isTodoSupervisorRow(t, agent)}) {
				return
			}
		}
	}
}

func (s *Service) listIn(ctx context.Context, lists machineSessions, machine string) machineList {
	l, ok := lists[machine]
	if !ok {
		l.list, l.err = s.sessions(ctx, machine)
		l.unlisted = !s.computerState(machine).listed
		lists[machine] = l
	}
	return l
}

// agentReachPolicy bounds one supervision recheck across all machines.
type agentReachPolicy struct {
	attempts     int
	backoff, max time.Duration
}

func (s *Service) taskAgentsReached(ctx context.Context, t Todo) ([]proto.Session, bool) {
	policy := tasks.AgentReach{Attempts: s.agentReach.attempts, Backoff: s.agentReach.backoff, Max: s.agentReach.max}
	return tasks.ReachLinkedSessions(ctx, activeTaskLinks(t), policy, s.sessions)
}

func (s *Service) taskNeedsRecheck(ctx context.Context, t Todo) (waits, known bool) {
	return tasks.NeedsOwner(s.taskAgentsReached(ctx, t))
}

// taskWorking: one of the task's agents started a turn. The agent of a task the hub closed meanwhile (judged done,
// accepted) works on it again — sent more by agent_send, which resumes a closed one, or by the user: the task is open
// again first, as a change asked for on its "Please verify" card reopens it (#3457), so this turn is followed
// (interrupted or done receipt, judgment) and the task shows in progress, not done (#5892). An accepted task opens
// again only for what its conversation sent (closedTurnReopens; once the node took that send, the send opened it
// already, agentSendNote.sent); any other turn leaves it closed, and its end makes nothing of it either (settleTurn
// follows open tasks only). A turn that starts while such a send is still out waits for its answer (closedTurnHeld).
func (s *Service) taskWorking(ctx context.Context, mid, sid string) {
	s.tasks.completionMu.Lock()
	defer s.tasks.completionMu.Unlock()
	t, ok := s.taskOf(ctx, mid, sid)
	if !ok {
		closed, found := s.closedTaskOf(ctx, mid, sid)
		if !found {
			return
		}
		s.loadSendsOut(ctx) // the sends of more for it a manager before this one kept (tasks_sends_out.go)
		switch s.closedTurnReopens(closed, mid, sid) {
		case closedTurnHeld:
			s.logf("task %s: accepted; its agent works again while more for it is being sent: held for that send's answer", closed.ID)
			s.saveSendsOut(ctx) // the hold too: after a restart, the turn is the task's (recoverSendsOut)
			return
		case closedTurnStays:
			s.logf("task %s: accepted; its agent works again, but nothing was sent for the task: left closed", closed.ID)
			return
		}
		if err := s.reopenTodo(ctx, closed.ID); err != nil {
			s.logf("task %s: reopen: %v", closed.ID, err)
			return
		}
		if closed.DoneBy == db.DoneByReview {
			s.sendsOpened(ctx, closed, mid, sid) // the send it was opened for is done with
		}
		if t, ok = s.taskOf(ctx, mid, sid); !ok {
			return
		}
		s.logf("task %s: reopened: its agent works again", t.ID)
	}
	if !isTodoSupervisorTurn(t, mid, sid) && !s.selfWoke(ctx, t, mid, sid) {
		s.agentWorks(ctx, t, mid, sid, time.Now())
	}
}

// agentWorks is what a turn that an Agent of open task t, not its supervisor, works on it since at does to it.
// s.tasks.completionMu is held.
func (s *Service) agentWorks(ctx context.Context, t Todo, mid, sid string, at time.Time) {
	s.tasks.awaiting.Clear(supervision.AwaitingKey{MachineID: mid, SessionID: sid})
	s.supervise.mu.Lock()
	if s.supervise.workerFaults[t.ID] == sid {
		delete(s.supervise.workerFaults, t.ID)
	}
	s.supervise.mu.Unlock()
	if t.Supervision != nil {
		go s.retractWorkerStops(t.ID, mid, sid, time.Now())
	}
	s.taskWorks(ctx, t, at)
}

// taskWorks is what follows a turn's start on open task t: the stretch of work began at at, and what was judged or
// waited for before is moot. s.tasks.completionMu is held (taskWorking, or taskStartMissed for a start nobody heard).
func (s *Service) taskWorks(ctx context.Context, t Todo, at time.Time) {
	s.tasks.mu.Lock()
	s.tasks.working[t.ID] = at
	s.tasks.mu.Unlock()
	s.interruptsSoon()          // an interrupted receipt of it reads resumed now (interruptions.go)
	s.clearTaskCheck(ctx, t.ID) // it judged the work before this turn (task_check.go)
	s.setTaskStage(ctx, t.ID, "develop", "")
	s.taskPlanApproval()
	if t.Supervision != nil {
		s.supervisedWorking(ctx, t)
	}
}

// sendReopens reports whether the conversation asking for more is the task's origin or supervisor.
func (s *Service) sendReopens(_ context.Context, self string, t Todo) bool {
	return self != "" && (self == t.Origin || t.Supervision != nil && self == t.Supervision.Supervisor)
}

// closedTurn is what a new turn of its agent does to a closed task (closedTurnReopens).
type closedTurn int

const (
	closedTurnStays closedTurn = iota // other work: the task stays closed
	closedTurnOpens                   // the task opens again, and the turn is followed
	closedTurnHeld                    // a send that may reopen it is out: its answer decides (agentSendNote.sent)
)

// closedTurnReopens: what a new turn of agent mid/sid does to closed task t (taskWorking). One the hub's judge closed
// on its own opens again: that close is provisional (nobody accepted it, the judge may have been early), and more for
// it comes as a turn of its agent (#5892). One its supervisor accepted (done_by review) is closed for good, whoever
// started its agent: a turn for the agent's own timers, other conversations, messages from other sessions or the
// owner's words in its own session is no word that the task wants more. Such turns reopened the finished task each
// time and woke its supervision again, "judged done, waiting for your review" (#6726 for adopted agents; #7539 for
// agents a task_plan started, which once reopened on any turn). An accepted task reopens only for what the task's
// conversation or its supervisor (sendReopens) sent the agent after the
// acceptance: agent_send, agent_send with interrupt, or the owner's message on the task's card (which, when its agents
// have all stopped, reopens the task once its new agent started, routeToTaskAs). A send the node took reopens the task
// itself (agentSendNote.sent, tasks_sends_out.go). The agent's next turn after a send whose answer was unknown opens it
// here, however late (the agent may read the text much later); one that starts while a send is out is held for the
// answer. The owner can still reopen one by hand,
// and reopening a to-do (todo_update state open) does too. That covers an acceptance by the judge's own spot check (supervise_sample.go), which is a
// review too.
func (s *Service) closedTurnReopens(t Todo, mid, sid string) closedTurn {
	if t.DoneBy != db.DoneByReview {
		return closedTurnOpens
	}
	if t.DoneAt == nil {
		return closedTurnStays
	}
	s.tasks.mu.Lock()
	defer s.tasks.mu.Unlock()
	o := s.tasks.sendsOut[[2]string{mid, sid}]
	switch pending, answered := o.asking(t.ID, *t.DoneAt, time.Now()); {
	case answered: // it may be the turn that send asked for: no answer to wait for
		return closedTurnOpens
	case pending:
		o.held, o.heldAt, o.ended = t.ID, *t.DoneAt, false
		return closedTurnHeld
	}
	return closedTurnStays
}

type receiptBody struct {
	Title   string `json:"title"`
	State   string `json:"state"` // done, failed, interrupted
	Summary string `json:"summary,omitempty"`
	PR      string `json:"pr,omitempty"`
	Machine string `json:"machine,omitempty"`
	// Files: what the agent handed over this turn (task_files.go, #10511): name and where it is on the conversation's
	// computer, or why it could not come. Clients that do not know it ignore it.
	Files  []taskFile     `json:"files,omitempty"`
	Review *receiptReview `json:"review,omitempty"`
	// MachineID and SessionID name the run whose turn this is (#10465), so a reader of the to-do's history can give the
	// receipt to that run instead of guessing from the computer's name. Absent where no run started (a failed start)
	// and on older receipts.
	MachineID string `json:"machine_id,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	// Criteria: a done receipt's list of its brief's criteria as they stood when the agent stopped (#3822,
	// briefCriteriaNow): met or not met as the supervision ledger tracks them (#3635: the agent's reports and the
	// reviews), unchecked while pending there, or dropped by a scope change.
	// Absent without a brief or criteria. CriteriaMore: how many the list left out.
	Criteria     []BriefCriterion `json:"criteria,omitempty"`
	CriteriaMore int              `json:"criteria_more,omitempty"`
	// Reroute names the machine a flexible task was moved off and where it landed, with the health-check reason;
	// absent when it ran where it was asked (#2271).
	Reroute *PlanReroute `json:"reroute,omitempty"`
	// Error: what the model service answered when the turn was cut off (interrupted), for the card's detail.
	Error string `json:"error,omitempty"`
	// Interrupted receipts only (interruptions.go): Cause is the kind of error, Group the receipt heading the batch this
	// one joined (empty on a head), Resolution how its task was dealt with since (worked out on every read), Batch the
	// batch on its head.
	Cause      string                `json:"cause,omitempty"`
	Group      string                `json:"group,omitempty"`
	Resolution string                `json:"resolution,omitempty"`
	Batch      *interruptbatch.Batch `json:"batch,omitempty"`
}

// rerouteOfTask resolves the recorded machine reroute for the plan task that runs todoID: nil when the task has no
// plan, the plan no longer holds it, or it was never moved (#2271).
func (s *Service) rerouteOfTask(ctx context.Context, todoID, planID string) *PlanReroute {
	if planID == "" {
		return nil
	}
	p, err := s.loadPlan(ctx, planID)
	if err != nil || p == nil {
		return nil
	}
	for i := range p.Tasks {
		if p.Tasks[i].TodoID == todoID {
			return p.Tasks[i].Reroute
		}
	}
	return nil
}

type receiptReview struct {
	State    string `json:"state"` // checking: Persona follows up; awaiting: completion already judged
	Criteria int    `json:"criteria"`
}

// interruptedSummary is an interrupted task's receipt: the error itself is no conclusion (#1516).
const interruptedSummary = assistantwire.InterruptedSummary

// quietTurnKind is what a turn, read as items, is when it had no output at all: proto.TurnErrorStopped when Persona's
// Stop interrupted it (stopped: stopFor found that Stop), proto.TurnErrorNoOutput when nothing did (silentTurn). "" for
// a turn with output, one the user stopped themselves (Esc: theirs to go on with), or one that could not be read.
func quietTurnKind(items []proto.Item, stopped bool) string {
	none, userStopped := turnWithoutOutput(items)
	return tasks.QuietTurnKind(none, userStopped, stopped)
}

func sameTurnRow(now, last proto.Session) bool {
	return tasks.SameTurnRow(now, last)
}

// silentTurnErrorIn is the interrupted receipt's detail for a turn with no output at all (silentTurn, #2349), in l.
// Not kept in a package variable: that would read the catalogs whenever personad starts, a hook too (#1308).
func silentTurnErrorIn(l i18n.Lang) string { return i18n.T(l, "assistant-tasks.silent_turn") }

var prLink = lazyre.New(`https://github\.com/[\w.-]+/[\w.-]+/pull/\d+|https://[^/\s<>"()]+/(?:[^/\s<>"()]+/)+merge_requests/\d+\b`)

// taskTurnEnded: one of the task's agents (sid on machine) ended a turn. Once none of them works or waits for the
// user any more, the conversation gets a receipt (once per stretch of work), and the judge records delivery for review.
func (s *Service) taskTurnEnded(ctx context.Context, machine, sid string) {
	_, _ = s.taskTurnEndedOutcome(ctx, machine, sid)
}

// taskTurnEndedOutcome preserves whether this particular settlement could not reach an agent. A later probe is not a
// substitute: a transient failure may already have recovered by then, losing the reason to retain the recheck.
func (s *Service) taskTurnEndedOutcome(ctx context.Context, machine, sid string) (turnSettle, bool) {
	time.Sleep(s.settleDelay(ctx)) // a turn that ends to ask, or goes on at once, is not the end
	var unreachable bool
	result := s.settleTurnReporting(ctx, machine, sid, "", &unreachable)
	return result, unreachable
}

// afterTaskEnd separates direct reviews from the notification quiet window.
// Settlement rechecks the current assignment, worker activity and transcript.
func (s *Service) afterTaskEnd(ctx context.Context, machine, sid string) {
	delay := s.settleDelay(ctx)
	if t, ok := s.openTodoOfAgent(s.canonical(machine), sid); ok && s.directReview(t) && s.isMain(ctx, t.Supervision.Supervisor) {
		delay = min(delay, supervision.CompletionGather) // let a trailing answer or interaction reach the row
	}
	time.AfterFunc(delay, func() { s.taskTurnSettled(ctx, machine, sid) })
}

func (s *Service) taskTurnSettled(ctx context.Context, machine, sid string) {
	if looked, open := s.lookedOnly(ctx, machine, sid); looked || open {
		return
	}
	if task, ok := s.openTodoOfAgent(s.canonical(machine), sid); ok && task.Supervision != nil && !isTodoSupervisorTurn(task, machine, sid) {
		if row, ok := s.session(ctx, machine, sid); ok {
			s.workerTurnSettled(ctx, machine, row)
		}
	}
	s.settleTurn(ctx, machine, sid, "")
}

// turnSettle is what settleTurn made of a turn's end.
type turnSettle int

const (
	// settleRefused: nothing is made of this end as the task stands: no task (or another one's agent), a cancelled
	// one, an agent let go, a meeting's turn. Looking at it again changes nothing.
	settleRefused turnSettle = iota
	// settleLater: not now. An agent works or waits, a usage limit is waited out, the node did not answer, another
	// look is at it, or the task changed under this one.
	settleLater
	// settleHeld: the turn stopped between its tools and its answer (the user stopped it there): no receipt until
	// something is written to its transcript.
	settleHeld
	// settleTaken: the turn has its receipt, from this look or one before it.
	settleTaken
)

// settleTurn is taskTurnSettled, and says what it made of the end. unheard: the todo for which the supervision sweep
// read this turn closed in the session's transcript, with the ledger not having it (recoverTurn, task_turns.go); ""
// for an end that was told. A start nobody heard is taken here then (taskStartMissed), and only once every look that
// can refuse or put off the end has passed and the transcript, read again, still shows the turn closed: an end that
// is not taken leaves the task as it was (its stage, its check, what its supervisor waits for).
func (s *Service) settleTurn(ctx context.Context, machine, sid, unheard string) turnSettle {
	result := s.settleTurnReporting(ctx, machine, sid, unheard, nil)
	return result
}

// settleTurnReporting additionally reports an unreachable agent read, the one settleLater reason that has no other
// wake guaranteed. Existing callers keep the turnSettle-only wrapper above.
func (s *Service) settleTurnReporting(ctx context.Context, machine, sid, unheard string, unreachable *bool) turnSettle {
	switch looked, open := s.lookedOnly(ctx, machine, sid); {
	case open:
		return settleLater
	case looked:
		return settleRefused
	}
	if s.endHeld(ctx, machine, sid) {
		s.logf("agent %s/%s ended a turn held for a send still out: taken up once that send is answered", machine, short(sid))
		return settleLater
	}
	t, ok := s.taskOf(ctx, machine, sid)
	if !ok {
		// A session opened manually on the Agents page is not adopted just because its turn did work (#5732).
		if closed, found := s.closedTaskOf(ctx, machine, sid); found {
			// Its closed task's agent still: a turn nobody sent for the task, or one running when it was accepted
			// (#7539). Nothing is made of its end; this line says it was seen.
			s.logf("task %s: closed; its agent %s/%s ended a turn: dropped", closed.ID, machine, short(sid))
		}
		return settleRefused
	}
	if unheard != "" && t.ID != unheard || isTodoSupervisorTurn(t, machine, sid) {
		return settleRefused // the session is another task's agent now: its turns are not this todo's
	}
	if current, ok := s.todoNow(t.ID); ok && (current.Cancelled() || current.AgentAborted(machine, sid)) {
		s.logf("task %s: cancelled or agent %s/%s aborted: skipping turn end", t.ID, machine, sid)
		return settleRefused
	}
	agents, reached := s.taskAgentsReached(ctx, t)
	agents = s.rowsProven(agents) // an unknown status whose transcript showed the turn closed is a stopped agent (task_turns.go)
	var inboxRecipient proto.Session
	if s.taskInboxRecipient(ctx, t.ID, machine, sid) {
		for _, c := range agents {
			if c.MachineID == machine && c.SessionID == sid {
				inboxRecipient = c
				break
			}
		}
	}
	if !reached || !taskAgentsSettled(t, agents) {
		if unreachable != nil {
			*unreachable = !reached
		}
		// An event belongs to one Agent's turn, not the aggregate task's completion.
		if taskAgentSettled(inboxRecipient) && !usagelimit.TakenUp(inboxRecipient, time.Now()) {
			items, read := s.lastTurnItems(ctx, machine, sid)
			if _, closed := turnEndOf(items); read && closed &&
				s.taskInboxTurnEnded(ctx, t, inboxRecipient, items, silentTurn(items)) {
				return settleTaken
			}
		}
		return settleLater
	}
	agents = currentTaskAgents(agents, supersededAgents(t, agents)) // not an agent it was handed over from (#6483)
	observation := tasks.ObserveTurn(agents, inboxRecipient, func(agent proto.Session) (time.Time, bool) {
		now := time.Now()
		if usagelimit.TakenUp(agent, now) {
			return usagelimit.LookAgain(agent, now), true
		}
		return time.Time{}, false
	}, turnError)
	if observation.Blocked {
		if !observation.LookAgain.IsZero() {
			s.taskTurnEndedAfter(ctx, machine, sid, observation.LookAgain)
		}
		return settleLater
	}
	last, cut := observation.Last, observation.Interrupted
	var items []proto.Item
	read := false
	missedStart := false
	if unheard != "" {
		// Nothing above refuses the end. The turn must still be closed where the node has it now (the sweep's read is
		// a moment old), no other look may be at it, and it must be one that gets a receipt, before a start nobody
		// heard is taken for it.
		heard, settling := s.turnStartHeard(t.ID)
		if settling {
			return settleLater
		}
		if items, read = s.lastTurnItems(ctx, last.MachineID, last.SessionID); !read {
			return settleLater
		}
		if _, closed := turnEndOf(items); !closed {
			return settleLater // it went on since the sweep read it
		}
		_, stopped := s.stopFor(last.MachineID, last.SessionID, s.taskStretch(t))
		if cut.SessionID == "" && supervision.AwaitingAnswer(items) && quietTurnKind(items, stopped) == "" {
			return settleHeld // stopped between its tools and its answer: held as below, with no start taken for it
		}
		if !heard {
			s.logf("task %s: its agent %s/%s ended a turn with no start heard: taken up", t.ID, last.MachineID, short(last.SessionID))
			missedStart = true
		}
	}
	s.tasks.mu.Lock()
	since, worked := s.tasks.working[t.ID]
	if !worked {
		since = t.CreatedAt // a hub restarted since it began: count from the start
	}
	if r, ok := s.tasks.receipted[t.ID]; ok && !r.Before(since) && !missedStart {
		s.tasks.mu.Unlock()
		return settleLater // this stretch has its receipt, or another look is writing it
	}
	reserved := time.Now()
	s.tasks.receipted[t.ID] = reserved
	// With the reservation, under the task lock: no look sees the one without the other (turnStartHeard), and the
	// sweep leaves this turn alone while its end is handled here. The mark is in memory: nothing here waits for the
	// ledger, whose mutex is held across its database writes (turnsState's lock order, task_turns.go).
	s.taskJudging(t.ID, 1)
	s.tasks.mu.Unlock()
	defer s.taskJudging(t.ID, -1)
	// Reserve first: resumed-work idle retraction may wait on the turn ledger, and a look must be able to observe this
	// receipt while that ledger is held. The task's other work still happens before its receipt is written.
	if missedStart {
		if !s.taskStartMissed(ctx, t.ID) {
			s.releaseReceipt(ctx, t.ID, machine, sid, reserved)
			return settleRefused
		}
		// taskWorks timestamps the newly observed stretch. Read it now, as the pre-reservation call used to provide it,
		// so taskWorkCurrent and autoFinishTask use that start rather than the task's creation time.
		s.tasks.mu.Lock()
		since, worked = s.tasks.working[t.ID]
		s.tasks.mu.Unlock()
	}
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	// The computer named is the one of the run the receipt names (#10465), not of the session whose end set this off:
	// with a task's Agents on two computers the two can differ.
	run := last
	if cut.SessionID != "" {
		run = cut
	}
	name := cmp.Or(run.MachineID, machine)
	if m, ok := s.device(cctx, name); ok {
		name = m.Name
	}
	if !s.taskWorkCurrent(t.ID, since) || !s.taskRuntimeSettled(cctx, t) {
		s.releaseReceipt(ctx, t.ID, machine, sid, reserved)
		return settleLater
	}
	if unheard == "" {
		// The turn as its transcript has it: read before any receipt, since its end names the turn (task_turns.go).
		items, read = s.lastTurnItems(cctx, last.MachineID, last.SessionID)
		if !read {
			// A failed read cannot identify this turn's prompt or end. A later row or sweep may name it.
			items = nil
		}
		if !s.taskWorkCurrent(t.ID, since) || !s.taskRuntimeSettled(cctx, t) {
			s.releaseReceipt(ctx, t.ID, machine, sid, reserved)
			return settleLater
		}
	}
	end, named := turnEndOf(items)
	quiet := "" // the turn had no output: proto.TurnErrorNoOutput, or proto.TurnErrorStopped (silent_turns.go)
	// The Stop that interrupted this turn, if one did: read once, it classifies the turn and is the one its receipt
	// spends, never a newer one (stopFor, forgetStop).
	stop, stopped := s.stopFor(last.MachineID, last.SessionID, since)
	if read {
		quiet = quietTurnKind(items, stopped)
	}
	if cut.SessionID == "" && read && quiet == "" {
		if supervision.AwaitingAnswer(items) {
			ref, key := SessionRef{MachineID: machine, SessionID: sid}, supervision.AwaitingKey{MachineID: machine, SessionID: sid}
			latest, ok := s.session(cctx, last.MachineID, last.SessionID)
			moved := ok && (latest.Status != last.Status || latest.Rev != last.Rev || latest.LastText != last.LastText || !latest.UpdatedAt.Equal(last.UpdatedAt))
			if !moved && t.Supervision != nil && !s.completionChildrenRunning(last.MachineID, last) &&
				s.tasks.awaiting.Hold(key, since, time.Now(), s.tasks.awaitingGrace, func() { s.taskTurnSettled(context.WithoutCancel(ctx), machine, sid) }) {
				s.tasks.mu.Lock()
				delete(s.tasks.awaitingAnswer, ref)
				s.tasks.mu.Unlock()
				cut, cut.TurnError = last, i18n.T(s.lang(cctx), "assistant-tasks.silent_after_tools")
			} else {
				s.tasks.mu.Lock()
				if !s.tasks.working[t.ID].After(since) {
					delete(s.tasks.receipted, t.ID)
					if s.tasks.awaitingAnswer == nil {
						s.tasks.awaitingAnswer = make(map[SessionRef]bool)
					}
					s.tasks.awaitingAnswer[ref] = true
				}
				s.tasks.mu.Unlock()
				if moved && s.takeTaskAnswerRetry(machine, sid) {
					s.afterTaskEnd(context.WithoutCancel(ctx), machine, sid)
				}
				return settleLater
			}
		} else if notice := supervision.TurnErrorNotice(items); notice != "" {
			cut, cut.TurnError = last, notice
		}
	}
	if cut.SessionID != "" {
		s.forgetStop(last.MachineID, last.SessionID, stop)
		if _, again := s.takeTurn(cctx, t, last, items, end, named, since, turnInterrupted); again {
			if read && silentTurn(items) {
				s.taskInboxTurnEnded(cctx, t, last, items, true)
			}
			return settleTaken // this very turn was taken up before: no second receipt
		}
		// A turn cut off by the model service is no end of the work: an interrupted receipt (with "Continue" on the card),
		// and nothing to judge or close (#1516).
		s.logf("task %s: interrupted: %s", t.ID, clip(oneLine(cut.TurnError), 200))
		where := [2]string{cut.MachineID, cut.SessionID}
		body := receiptBody{Title: t.Title, State: "interrupted", Summary: i18n.T(s.lang(cctx), "assistant-tasks.interrupted"), Machine: name,
			Error: clip(strings.TrimSpace(cut.TurnError), 300)}
		s.appendInterrupted(cctx, t, SessionRef{MachineID: cut.MachineID, SessionID: cut.SessionID}, body, false)
		if s.closedWhileRead(t.ID) {
			return settleTaken
		}
		if read && silentTurn(items) && s.taskInboxTurnEnded(cctx, t, last, items, true) {
			return settleTaken
		}
		s.taskNotice(cctx, t, where[0], where[1], "interrupted", "", body.Error)
		s.taskReport(t, reportInterrupted, name, where, body.Error, nil)
		return settleTaken
	}
	if quiet != "" {
		// The verdict is the turn's that was read: the row must not have moved while its transcript was (the row was
		// taken before the read). Moved, it is looked at again, the row and the transcript read together.
		if now, ok := s.session(cctx, last.MachineID, last.SessionID); !ok || !sameTurnRow(now, last) {
			s.releaseReceipt(ctx, t.ID, machine, sid, reserved)
			if !ok && quiet == proto.TurnErrorNoOutput {
				// A vanished recipient still owes its recorded source a failure notice.
				s.taskInboxTurnEnded(cctx, t, last, items, true)
			}
			return settleLater
		}
		s.forgetStop(last.MachineID, last.SessionID, stop)
		// The ledger keeps the verdict with the turn, for a manager started again (silent_turns.go).
		if e, again := s.takeTurnAs(cctx, t, last, items, end, named, since, turnInterrupted, quiet); again {
			// This very turn was taken up before: no second receipt. Its verdict is on the row all the same, where the
			// ledger has it (just put there for a turn taken without it) and the row does not show it yet.
			if m, ok := s.quietMarks(last.MachineID)[last.SessionID]; e.Silent != "" && (!ok || !m.holds(last)) {
				s.markQuietTurn(last, e.Silent)
			}
			// An external event's no-output turn still has to be reconciled with its retry ledger (#10050);
			// a turn Persona's Stop interrupted neither acknowledges nor retries its event.
			if e.Silent == proto.TurnErrorNoOutput {
				s.taskInboxTurnEnded(cctx, t, last, items, true)
			}
			return settleTaken
		}
		// The Agent's row says so too, not "done" (#10187).
		s.markQuietTurn(last, quiet)
		l := s.lang(cctx)
		if quiet == proto.TurnErrorStopped {
			// The owner stopped the conversation that handed the task out, and Persona's Stop interrupted the Agent before
			// it had any output (stopReporting): stopped, not failed. A receipt that says so, with "Continue" on its card;
			// no notice or report, which that conversation does not get until the owner talks in it again.
			s.logf("task %s: stopped with its conversation before the turn had any output", t.ID)
			body := receiptBody{Title: t.Title, State: "interrupted", Summary: i18n.T(l, "assistant-tasks.stopped"), Machine: name,
				Error: quietTurnText(l, quiet), Cause: recovery.CauseStopped}
			s.appendInterrupted(cctx, t, SessionRef{MachineID: last.MachineID, SessionID: last.SessionID}, body, true)
			return settleTaken
		}
		// No reply and no tool call, yet no error either (the model service answered 200 with nothing in it): no end
		// of the work. Interrupted, as a cut-off turn is, with nothing to judge or close (#2349).
		s.logf("task %s: interrupted: the turn had no output", t.ID)
		where := [2]string{last.MachineID, last.SessionID}
		body := receiptBody{Title: t.Title, State: "interrupted", Summary: i18n.T(l, "assistant-tasks.interrupted"), Machine: name,
			Error: silentTurnErrorIn(l)}
		s.appendInterrupted(cctx, t, SessionRef{MachineID: last.MachineID, SessionID: last.SessionID}, body, true)
		if s.closedWhileRead(t.ID) {
			return settleTaken
		}
		if s.taskInboxTurnEnded(cctx, t, last, items, true) {
			return settleTaken
		}
		s.taskNotice(cctx, t, where[0], where[1], "interrupted", "", body.Error)
		s.taskReport(t, reportInterrupted, name, where, body.Error, nil)
		return settleTaken
	}
	if read {
		s.taskInboxTurnEnded(cctx, t, last, items, false)
	}
	// The whole last reply, as Markdown: the session list's last_text is one line cut at 200 characters.
	text := strings.TrimSpace(last.LastText)
	_, answer := turnExchange(items)
	text = cmp.Or(answer, text)
	// A paged reply may have lost its tail: read the whole item.
	text = s.taskAnswer(cctx, last.MachineID, last.SessionID, items, text)
	if current, ok := s.todoNow(t.ID); !ok || current.Cancelled() || current.AgentAborted(machine, sid) {
		s.logf("task %s: cancelled or agent %s/%s aborted: not issuing done receipt", t.ID, machine, sid)
		return settleRefused
	}
	s.forgetStop(last.MachineID, last.SessionID, stop) // a Stop that came after its output: this turn's
	// The files its reports handed over (task_files.go, #10511), copied to the computer of the conversation that hears of it.
	files := s.taskFiles(t.ID)
	body := receiptBody{Title: t.Title, State: "done", Summary: mdtext.Clip(text, 600), Machine: name, Files: files,
		MachineID: last.MachineID, SessionID: last.SessionID, Reroute: s.rerouteOfTask(cctx, t.ID, t.PlanID)}
	// Persona sends a supervised stop when the worker settles.
	// Read the latest todo in case it changed while reading the reply.
	if current, ok := s.todoNow(t.ID); ok && current.DoneAt == nil {
		if v := current.Supervision; v != nil {
			state := "checking" // receipt stays ahead of the model; a stopped turn is not a completion verdict
			if current.ReviewState() == reviewPending {
				state = "awaiting"
			}
			body.Review = &receiptReview{State: state, Criteria: len(v.DoneWhen)}
		}
	}
	if current, ok := s.todoNow(t.ID); ok {
		if list := s.briefCriteriaNow(current); len(list) > briefCriteriaMost {
			body.Criteria, body.CriteriaMore = list[:briefCriteriaMost], len(list)-briefCriteriaMost
		} else {
			body.Criteria = list
		}
	}
	if body.Summary == "" {
		body.Summary = i18n.T(s.lang(cctx), "assistant-tasks.done")
	}
	if pr := prLink.FindAllString(text, -1); len(pr) > 0 {
		body.PR = pr[len(pr)-1]
	}
	// One receipt, one judgment and one supervision signal for each turn the runtime closed, whatever tells of its end
	// and however often. The ledger says whether this turn was taken up before; its receipt has one id, so the feed
	// says it too where a manager stopped between the two (task_turns.go).
	turn, again := s.takeTurn(cctx, t, last, items, end, named, since, turnDone)
	if again && turn.State != turnDone {
		return settleTaken // it had an interrupted receipt
	}
	switch id := receiptID(t.ID, turn); {
	case again && turn.Receipt:
		// Taken up before it had a name, and its receipt went out then (under an id of its own): no second one.
	case id != "" && !s.isLeaderRef(t.Origin):
		// The feed's word outranks the ledger's where it has one: a receipt that is not there yet is written (a manager
		// stopped between the two). Where the feed cannot be asked or written, the ledger's word stands: a turn it has
		// is not handled a second time over a database error.
		if fresh, err := s.appendFeedOnce(cctx, id, t.Origin, feedReceipt, t.ID, body); err != nil {
			s.logf("task %s: receipt: %v", t.ID, err)
		} else {
			again = !fresh
		}
	default:
		if _, err := s.appendFeed(cctx, t.Origin, feedReceipt, t.ID, body); err != nil {
			s.logf("task %s: receipt: %v", t.ID, err)
		} else {
			s.turnReceipted(cctx, t.ID) // no name to find it by later: the ledger says it is out
		}
	}
	if s.closedWhileRead(t.ID) {
		s.turnJudged(cctx, t.ID, taskDoneCheck{}, nil, "done") // nothing to judge: the sweep does not ask again
		return settleTaken
	}
	if again {
		s.turnAgain(cctx, t, turn, last, since, worked)
		return settleTaken
	}
	s.taskNoticeOf(cctx, t, name, "done", "", mdtext.Clip(text, 1500), files)
	s.taskReport(t, reportDone, name, [2]string{last.MachineID, last.SessionID}, text, nil)
	if t.Supervision != nil {
		if !s.completionChildrenRunning(last.MachineID, last) {
			if _, sideTurn := s.taskReplies(cctx, t); !sideTurn {
				s.reviewStoppedWorkers(cctx, t)
			}
			s.workerStop(ctx, t, last, s.workerTurnKey(t, last), text, false)
		}
		s.turnJudged(cctx, t.ID, taskDoneCheck{}, nil, "supervised")
	} else {
		s.autoFinishTask(t, since, worked)
	}
	return settleTaken
}

// closedWhileRead: task id was closed (accepted, cancelled, closed by hand) while its agent's turn end was read. The
// receipt written for that end says how the turn ended, and that is all: no notice, stage, report, judgment or
// supervision signal for a task that is over (#7539).
func (s *Service) closedWhileRead(id string) bool {
	if t, ok := s.todoNow(id); ok && t.DoneAt == nil {
		return false
	}
	s.logf("task %s: closed while its agent's turn end was read: receipt only", id)
	return true
}

// releaseReceipt gives back the receipt taskTurnSettled reserved for task id at reserved, when its second look at
// the task's agents did not find them stopped: the node did not answer that time, or one works or waits again. The
// stretch keeps its claim to a receipt, and the turn end is looked at once more after receiptRetryAfter: without
// that, a link that dropped for a moment left the stretch with no receipt and no judgment for good, since nothing
// tells of the same turn end again. A look that finds an agent at work ends there; its own turn end follows.
func (s *Service) releaseReceipt(ctx context.Context, id, machine, sid string, reserved time.Time) {
	s.tasks.mu.Lock()
	mine := s.tasks.receipted[id].Equal(reserved)
	if mine {
		delete(s.tasks.receipted, id)
	}
	s.tasks.mu.Unlock()
	if mine {
		s.taskTurnEndedAfter(context.WithoutCancel(ctx), machine, sid, time.Now().Add(receiptRetryAfter))
	}
}

// taskTurnEndedAfter persists the look before arming its process-local timer. Recovery uses the same path after a
// manager restart; a storeless service retains the previous memory-only behavior.
func (s *Service) taskTurnEndedAfter(ctx context.Context, machine, sid string, at time.Time) {
	w := s.newReceiptRecheck(ctx, machine, sid, at)
	persisted := false
	if w.Receipt.TodoID != "" && s.store != nil && s.store() != nil {
		pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		selected, arm, err := s.persistReceiptRecheck(pctx, w)
		cancel()
		if err != nil {
			s.logf("persist receipt recheck %s/%s: %v", machine, sid, err)
		} else {
			if !arm {
				return
			}
			w, persisted = selected, true
		}
	}
	s.armReceiptRecheck(w, persisted)
}

// successorOpens: the owner's message on the card of closed task t (judged done or accepted, not cancelled) started
// started, a new agent for it, after its agents had all stopped, or may have (the start's answer is unknown; started is
// empty then). The owner asks the task for more: it is open again, and the new agent's work is the task's from now (it
// has no send on record for closedTurnReopens, and its first turn may have started before it was linked, while the
// task was still closed). A start that definitely failed (refused, or it never went out: rpc.ErrNotSent) asked for
// nothing, and the task stays as it was (#7539).
func (s *Service) successorOpens(ctx context.Context, t Todo, started proto.Session) {
	s.tasks.completionMu.Lock()
	defer s.tasks.completionMu.Unlock()
	if cur, ok := s.todoNow(t.ID); !ok || cur.DoneAt == nil || !sameInstant(*cur.DoneAt, *t.DoneAt) {
		return // opened already (its new agent's first turn), or moved since
	}
	if err := s.reopenTodo(ctx, t.ID); err != nil {
		s.logf("task %s: reopen for the owner's message: %v", t.ID, err)
		return
	}
	if started.SessionID == "" {
		s.logf("task %s: reopened: the owner's message may have started a new agent for it", t.ID)
		return
	}
	s.logf("task %s: reopened: the owner's message started a new agent for it", t.ID)
	if cur, ok := s.taskOf(ctx, started.MachineID, started.SessionID); ok && cur.ID == t.ID {
		s.taskWorks(ctx, cur, time.Now())
	}
}

// routeToTask sends text straight to the agent of task todoID that most needs it, and keeps it in the conversation as
// the user's (no from: a task card's Message, or a decision the owner made in Lark).
func (s *Service) routeToTask(ctx context.Context, conversation, todoID, text string) (FeedItem, error) {
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return FeedItem{}, err
	}
	return s.routeToTaskChecked(ctx, conversation, todoID, text, nil)
}

// routeToTaskChecked lets automatic decisions recheck their task after slow session/device lookups.
// Direct user messages retain routeToTask's ability to reuse a completed task's agent.
func (s *Service) routeToTaskChecked(ctx context.Context, conversation, todoID, text string, guard func(Todo) bool) (FeedItem, error) {
	return s.routeToTaskAs(ctx, conversation, todoID, text, "", guard)
}

// agentUnavailableError marks a routing refusal that no Agent can receive. The wrapper keeps the localized route error;
// a lower-level send failure with the same text is not marked and stays retryable.
type agentUnavailableError struct{ error }

func (e *agentUnavailableError) Unwrap() error { return e.error }
func (e *agentUnavailableError) Text(l i18n.Lang) string {
	return i18n.Localize(e.error, l)
}

func agentUnavailable(key string) error {
	return &agentUnavailableError{error: i18n.Err(key)}
}

// routeToTaskAs is routeToTaskChecked; relay marks the routed item it leaves ("": the owner's own words).
func (s *Service) routeToTaskAs(ctx context.Context, conversation, todoID, text, relay string, guard func(Todo) bool) (FeedItem, error) {
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return FeedItem{}, err
	}
	t, ok, err := s.todo(ctx, todoID)
	if err != nil {
		return FeedItem{}, err
	}
	if !ok || t.Origin != conversation {
		return FeedItem{}, i18n.Err("assistant-tasks.route_no_task")
	}
	whole := t
	if t, err = s.forMember(ctx, t); err != nil {
		return FeedItem{}, err
	}
	agents := s.taskAgents(ctx, t)
	if len(agents) == 0 {
		// A failed session list is not an answer. Retry with reachability before deciding that the task genuinely has
		// no Agent, or a transient lookup could end a decision as if the Agent were gone.
		reachedAgents, reached := s.taskAgentsReached(ctx, t)
		if !reached {
			return FeedItem{}, i18n.Err("assistant-tasks.route_offline")
		}
		agents = reachedAgents
	}
	if len(agents) == 0 {
		return FeedItem{}, agentUnavailable("assistant-tasks.route_no_agent")
	}
	live, last := liveTaskAgents(agents)
	if len(live) == 0 { // every agent has stopped (read-only, #4754): the user's message starts a new one (tasks_successor.go)
		if guard != nil {
			cur, ok := s.todoNow(todoID)
			if !ok || !guard(cur) {
				return FeedItem{}, db.ErrTodoCompleted
			}
		}
		if relay != "" {
			return FeedItem{}, agentUnavailable("assistant-tasks.route_agents_stopped")
		}
		// One new agent per task at a time: a second message while it starts (the owner's next line, or the same one
		// sent again after the app stopped waiting) goes to the agent that start brings up, not to a second one.
		st, ok := s.claimTaskStart(todoID)
		if !ok {
			return s.routeAfterStart(ctx, conversation, todoID, text, guard, st)
		}
		// A start that ended between the look at the agents and the claim linked its agent: the text is that one's.
		if c, ok := s.newlyLinkedAgent(whole, todoID); ok {
			s.endTaskStart(todoID, st, proto.Session{})
			return s.sendToTaskAgent(ctx, conversation, todoID, c, text, relay, guard)
		}
		if exitText(text) { // what it would close is closed: no new agent, and a closed task stays closed (#7539)
			s.endTaskStart(todoID, st, proto.Session{})
			return FeedItem{}, i18n.Err("assistant-tasks.route_agents_exited")
		}
		started, err := s.startTaskSuccessor(ctx, t, last, text)
		_, uncertain := errors.AsType[*uncertainTaskStart](err)
		if hubClosedTask(&t) && (err == nil || uncertain) { // a start that never went out asked for nothing
			s.successorOpens(ctx, t, started) // before a message that waited for the start goes to its agent
		}
		s.taskWorkflow.FinishStart(todoID, st, started, uncertain)
		if err != nil {
			return FeedItem{}, err
		}
		body := map[string]string{"text": text, "new_agent": started.SessionID, "new_agent_machine": started.MachineID}
		if started.SessionID != "" { // the run it reached (#10465); a start that named no session leaves it unknown
			body["machine_id"], body["session_id"] = started.MachineID, started.SessionID
		}
		it, err := s.appendFeed(ctx, conversation, feedRouted, todoID, body)
		if err != nil { // the new agent has the text as its first message
			return FeedItem{}, wordsSent{err}
		}
		return it, nil
	}
	return s.sendToTaskAgent(ctx, conversation, todoID, pickTaskAgent(live), text, relay, guard)
}

// routeAfterStart waits for task todoID's agent start st, then sends text to the new agent it started. Only a start
// known to have started none lets the message route again, which may start one. The wait goes
// on when the app stops waiting, as the start does, so the text is not lost; it is bounded by taskStartWait.
func (s *Service) routeAfterStart(ctx context.Context, conversation, todoID, text string, guard func(Todo) bool, st *tasks.Start) (FeedItem, error) {
	c, uncertain, completed := st.Wait(taskStartWait())
	if !completed {
		return FeedItem{}, i18n.Err("assistant-tasks.route_starting")
	}
	if uncertain {
		return FeedItem{}, i18n.Err("assistant-tasks.route_waited_unconfirmed")
	}
	if c.SessionID == "" {
		return s.routeToTaskAs(context.WithoutCancel(ctx), conversation, todoID, text, "", guard)
	}
	s.logf("task %s: a message waited for its new agent %s/%s", todoID, c.MachineID, short(c.SessionID))
	return s.sendToTaskAgent(context.WithoutCancel(ctx), conversation, todoID, c, text, "", guard)
}

// newlyLinkedAgent is an agent linked to task todoID since t was read, still active: one a start that ended meanwhile
// brought up, which its machine may not list yet.
func (s *Service) newlyLinkedAgent(t Todo, todoID string) (proto.Session, bool) {
	cur, ok := s.todoNow(todoID)
	if !ok {
		return proto.Session{}, false
	}
	seen := map[SessionRef]bool{}
	for _, a := range t.Agents {
		seen[SessionRef{MachineID: a.MachineID, SessionID: a.SessionID}] = true
	}
	for _, a := range cur.Agents {
		if a.ReleasedAt == nil && a.DismissedAt == nil && a.StartError == "" && !seen[SessionRef{MachineID: a.MachineID, SessionID: a.SessionID}] {
			return proto.Session{MachineID: a.MachineID, SessionID: a.SessionID, Cwd: a.Cwd, Agent: a.Agent}, true
		}
	}
	return proto.Session{}, false
}

// sendToTaskAgent sends text to c, an agent of task todoID, and keeps it in conversation's feed (routeToTaskAs).
func (s *Service) sendToTaskAgent(ctx context.Context, conversation, todoID string, c proto.Session, text, relay string, guard func(Todo) bool) (FeedItem, error) {
	if _, ok := s.device(ctx, c.MachineID); !ok {
		return FeedItem{}, agentUnavailable("assistant-tasks.route_offline")
	}
	// An offline row a node before #4754 lists is resumed first: that can take minutes, and goes on when the phone
	// stops waiting, as a send from the chat does.
	wait := liveSendWait
	if c.Status == proto.StatusOffline {
		wait = 5 * time.Minute
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), wait)
	defer cancel()
	if guard != nil {
		cur, ok := s.todoNow(todoID)
		if !ok {
			return FeedItem{}, db.ErrTodoNotFound
		}
		if !guard(cur) {
			return FeedItem{}, db.ErrTodoCompleted
		}
	}
	// The owner's words to the task reopen it (#6726, #7539): this task only, should its agent have gone to another one
	// since its agents were read (routeToTaskAs).
	note, err := s.noteAgentSend(sctx, conversation, c.MachineID, c.SessionID, todoID, text)
	if err != nil { // not sent: it would not reopen the task after a manager restart
		s.logf("task %s: card message: %v", todoID, err)
		return FeedItem{}, i18n.Err("assistant-tasks.route_not_kept")
	}
	err = s.call(sctx, c.MachineID, DeviceSessionSend, map[string]any{"session_id": c.SessionID, "text": text}, nil)
	note.sent(sctx, err)
	if err != nil {
		return FeedItem{}, s.dialogRefusal(ctx, c, err) // a dialog_open refusal names the agent and the dialog (#7343)
	}
	// The run it went to (#10465), so a client can say which run the message reached.
	body := map[string]string{"text": text, "machine_id": c.MachineID, "session_id": c.SessionID}
	if relay != "" {
		body["relay"] = relay
	}
	it, err := s.appendFeed(sctx, conversation, feedRouted, todoID, body)
	if err != nil { // its agent has the text
		return FeedItem{}, wordsSent{err}
	}
	return it, nil
}

// ---- a parked to-do's Agent working on its own (supervision.Wake) ----

// wakeKey is the Agent session a self-started turn is kept by.
func (s *Service) wakeKey(machine, sid string) [2]string { return [2]string{s.canonical(machine), sid} }

// agentRow is the Agent's row as its node listed it, else as it says now.
func (s *Service) agentRow(ctx context.Context, machine, sid string) (proto.Session, bool) {
	if row, ok := s.nodeSession(machine, sid); ok {
		return row, true
	}
	return s.session(ctx, machine, sid)
}

// selfWoke notes a turn that the Agent of parked to-do t began on its own: it is not work on the to-do, which stays
// parked, until it lasts supervision.ShortWake, reports or is spoken to (wakeIsWork). False for any other turn.
func (s *Service) selfWoke(ctx context.Context, t Todo, machine, sid string) bool {
	park := t.Supervision.Parking()
	if park == nil {
		return false
	}
	if row, ok := s.agentRow(ctx, machine, sid); !ok || !row.WokeByTask {
		return false
	}
	started := time.Now()
	if s.tasks.wakes.Begin(s.wakeKey(machine, sid), supervision.Wake{Todo: t.ID, ParkedAt: park.At, Started: started}) {
		s.supervise.mu.Lock()
		after := s.supervise.afterFunc
		s.supervise.mu.Unlock()
		supervision.Schedule(after, supervision.ShortWake, func() { s.wakeLasted(context.WithoutCancel(ctx), machine, sid, started) })
	}
	return true
}

// wakeLasted takes a self-started turn for work once the Agent is still at it after supervision.ShortWake.
func (s *Service) wakeLasted(ctx context.Context, machine, sid string, started time.Time) {
	w, ok := s.tasks.wakes.Get(s.wakeKey(machine, sid))
	if !ok || !w.Started.Equal(started) || !w.Stopped.IsZero() {
		return // decided, or over: its end decides it
	}
	if row, ok := s.agentRow(ctx, machine, sid); ok && (row.Status == proto.StatusWorking || row.Status == proto.StatusBlocked) {
		s.wakeIsWork(ctx, machine, sid)
	}
}

// wakeIsWork takes the undecided self-started turn of machine's session, if any, for work on its parked to-do: the
// park ends. False when there is none.
func (s *Service) wakeIsWork(ctx context.Context, machine, sid string) bool {
	w, ok := s.tasks.wakes.Take(s.wakeKey(machine, sid))
	if !ok {
		return false
	}
	s.tasks.completionMu.Lock()
	defer s.tasks.completionMu.Unlock()
	t, ok := s.taskOf(ctx, machine, sid)
	if !ok || t.ID != w.Todo {
		return false
	}
	s.agentWorks(ctx, t, machine, sid, w.Started)
	return true
}

// sentIntoWake: a message a manager sends an Agent at a turn it began on its own goes into that turn, whose row still
// says nobody started it. The turn is work from now on, as with the owner's message, and no look however soon it ends.
// The sender may hold s.tasks.completionMu, so the end of the park is not waited for.
func (s *Service) sentIntoWake(ctx context.Context, machine string, params any) {
	p, _ := params.(map[string]any)
	if sid, _ := p["session_id"].(string); sid != "" && s.tasks.wakes.Tell(s.wakeKey(machine, sid)) {
		go s.wakeIsWork(context.WithoutCancel(ctx), machine, sid)
	}
}

// lookedOnly decides the end of a self-started turn of a parked to-do's Agent: a look, of which nothing is made
// (looked: it was short, the to-do is parked as it was, and something brings the Agent back), or work on the to-do,
// whose park ends before the end is handled as any other. open: the Agent is still at it. Neither for any other turn.
func (s *Service) lookedOnly(ctx context.Context, machine, sid string) (looked, open bool) {
	key := s.wakeKey(machine, sid)
	w, ok := s.tasks.wakes.Get(key)
	if !ok {
		return false, false
	}
	row, listed := s.decoratedSession(machine, sid)
	if listed && (row.Status == proto.StatusWorking || row.Status == proto.StatusBlocked) {
		return false, true
	}
	if w.Stopped.IsZero() { // its end was not heard
		w.Stopped = time.Now()
	}
	if t, ok := s.taskOf(ctx, machine, sid); ok && t.ID == w.Todo && listed && row.WokeByTask {
		if park := t.Supervision.Parking(); park != nil && w.Look(park.At, row.Wait != nil || sessionwait.Moving(&row, time.Now())) {
			if _, undecided := s.tasks.wakes.Take(key); !undecided {
				return false, false // a report, say, made it work meanwhile
			}
			s.tasks.mu.Lock()
			s.tasks.receipted[t.ID] = time.Now() // nothing is due for the stretch: this end, told again, makes nothing
			s.tasks.mu.Unlock()
			s.noteLook(ctx, t.ID, row)
			return true, false
		}
	}
	s.wakeIsWork(ctx, machine, sid)
	return false, false
}

// noteLook has the turn sweep make nothing of a look, where the transcript closed its turn (task_turns.go).
func (s *Service) noteLook(ctx context.Context, todo string, row proto.Session) {
	s.turnOf(ctx, todo) // the ledger is read
	if items, read := s.lastTurnItems(ctx, row.MachineID, row.SessionID); read {
		if end, closed := turnEndOf(items); closed {
			s.turnSeen(ctx, todo, row, end)
		}
	}
}
