package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/agentqueue"
	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/toolreg"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The admission queue. A start the admission gate refuses because the machine is briefly full (a stale 30-second
// sample, a load spike, the direction cap) is not a failed start: the task stays open, its card reads as waiting with
// the gate's reason, and this loop retries it on a timer until it starts or the bounds below are reached. Only the
// hub retries these; no supervisor turn is involved. A full launcher group (admissionGroupFullKey) has no bounds: the
// task waits for the shared pool as long as it takes, and the bounds apply again from the moment another line holds it.

const (
	// admissionQueueSweep is how often the loop looks for due retries.
	admissionQueueSweep = time.Minute
	// admissionQueueInterval is the wait between a refusal and the next start attempt.
	admissionQueueInterval = supervision.AdmissionQueueInterval
	// admissionQueueMaxAttempts bounds the number of automatic retries regardless of how short each wait was.
	admissionQueueMaxAttempts = 10
	// admissionQueueMaxWait bounds the total time a task may spend queued before its start fails for good.
	admissionQueueMaxWait = 30 * time.Minute
	// admissionQueueLookback bounds the recent-update side of the database scan; a serialized queue survives downtime.
	admissionQueueLookback = time.Hour
)

type TaskQueue = supervision.TaskQueue

// queueAdmissionRefusal parks a task the admission gate refused instead of failing it. The claim held by the start
// is released in runPlanTaskStart's defer, so a queued task holds no machine or direction slot while it waits.
func (s *Service) queueAdmissionRefusal(planID string, i int, t PlanTask, err error, retry bool) {
	ctx, cancel := context.WithTimeout(context.Background(), taskFailTimeout)
	defer cancel()
	var denied *admissionDeniedError
	if !errors.As(err, &denied) {
		return // only gate refusals queue; other failures keep the ordinary failed-start path
	}
	now := time.Now().UTC()
	reason := denied.msg.Text(s.lang(ctx))
	key := ""
	if denied.reason != nil {
		key = denied.reason.Key
	}
	if t.claimedGatewayStart() {
		// A peer can finish the task and clear this claim during the start's
		// preflight. Only the exact claim may become an ordinary resource wait.
		q := admissionQueueEntry(now, reason, key, retry, t.Queue)
		if s.replaceTaskQueue(ctx, t, &q, queueQuotaStart) {
			s.logf("task %s: admission queued (attempt %d): %s", t.TodoID, q.Attempt, reason)
		}
		return
	}
	if perr := s.patchPlanTask(ctx, planID, i, func(pt *PlanTask) {
		q := admissionQueueEntry(now, reason, key, retry, pt.Queue)
		pt.Queue = &q
		pt.Error = ""
		pt.ErrorCode, pt.ErrorArgs = "", nil
	}); perr != nil {
		s.logf("task %s: admission queue: persist: %v", t.TodoID, perr)
	}
	s.logf("task %s: admission queued (attempt %d): %s", t.TodoID, queueAttempt(t), reason)
}

func admissionQueueEntry(now time.Time, reason, key string, retry bool, before *TaskQueue) TaskQueue {
	return supervision.AdmissionQueueEntry(now, reason, key, retry, before)
}

func queueAttempt(t PlanTask) int {
	if t.Queue != nil {
		return t.Queue.Attempt
	}
	return 1
}

// admissionQueueLoop retries queued starts until they pass the gate or exceed the queue bounds.
func (s *Service) admissionQueueLoop(ctx context.Context) {
	ticker := time.NewTicker(admissionQueueSweep)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.sweepAdmissionQueue(ctx)
		}
	}
}

// sweepAdmissionQueue runs one pass: due retries start again, over-bounds waits fail for good, and tasks whose todo
// ended while queued simply drop their queue.
func (s *Service) sweepAdmissionQueue(ctx context.Context) {
	cctx, cancel := context.WithTimeout(ctx, taskFailTimeout)
	defer cancel()
	if err := s.ensureTodosLoaded(cctx); err != nil {
		s.logf("admission queue: load todos: %v", err)
		return
	}
	now := time.Now().UTC()
	for _, p := range s.queueCandidatePlans(cctx) {
		if p.State != planStarted {
			continue
		}
		for i := range p.Tasks {
			pt := p.Tasks[i]
			q := pt.Queue
			if q == nil {
				continue
			}
			if q.Gateway != nil {
				s.retryGatewayWait(cctx, p, i, pt, now)
				continue
			}
			if q.Claimed || q.Key != supervision.WorkspaceQueueKey && q.NextAt.After(now) {
				continue
			}
			todo, ok := s.todoNow(pt.TodoID)
			if !ok || !todo.InPlay() || startedSince(todo, q.QueuedAt) || pt.prerequisiteGated() && todo.ReopenedAt != nil && todo.ReopenedAt.After(q.QueuedAt) {
				if err := s.patchPlanTask(cctx, p.ID, i, func(t *PlanTask) { t.Queue = nil }); err != nil {
					s.logf("task %s: admission queue: clear ended task: %v", pt.TodoID, err)
				}
				continue
			}
			if q.Key == supervision.WorkspaceQueueKey {
				s.endQueuedStart(cctx, p, i, pt, q, i18n.T(s.lang(ctx), "assistant-tasks.workspace_queue_ended"))
				continue
			}
			if pt.prerequisiteGated() || len(todo.After) != 0 || q.Key == requestGateKey {
				s.startPlanTaskAsync(p.ID, p.Conversation, i, pt, q.Retry, nil)
				continue
			}
			if queueExpired(q, now) {
				s.failQueuedStart(cctx, p, i, pt, q)
				continue
			}
			s.retryQueuedStart(cctx, p, i, pt)
		}
	}
}

// startedSince reports whether an Agent was put on to-do t after at. A start asked for by then is not wanted any more: it
// would bring a second Agent, and its failure says nothing about the to-do.
func startedSince(t Todo, at time.Time) bool {
	return slices.ContainsFunc(t.Agents, func(a TodoAgent) bool { return a.Active() && a.Starts() && a.LinkedAt.After(at) })
}

func (s *Service) olderResourceWait(ctx context.Context, t *PlanTask) bool {
	for _, plan := range s.queueCandidatePlans(ctx) {
		if plan.State != planStarted {
			continue
		}
		for _, peer := range plan.Tasks {
			q := peer.Queue
			if peer.Machine != t.Machine || peer.TodoID == t.TodoID || q == nil {
				continue
			}
			switch q.Key {
			case "assistant-tasks.admission_memory", "assistant-tasks.admission_swap", "assistant-tasks.admission_parallel", "assistant-tasks.admission_fifo":
				if t.Queue == nil || q.QueuedAt.Before(t.Queue.QueuedAt) || q.QueuedAt.Equal(t.Queue.QueuedAt) && peer.TodoID < t.TodoID {
					if todo, ok := s.todoNow(peer.TodoID); ok && todo.InPlay() {
						return true
					}
				}
			}
		}
	}
	return false
}

// queueBounded says the generic attempt and time bounds apply. Group, prerequisite, quota and workspace waits manage their own.
func queueBounded(q *TaskQueue) bool {
	return q.Key != admissionGroupFullKey && q.Key != requestGateKey && q.Key != gatewayQuotaWaitKey && q.Key != supervision.WorkspaceQueueKey
}

func queueExpired(q *TaskQueue, now time.Time) bool {
	return queueBounded(q) && (q.Attempt >= admissionQueueMaxAttempts || now.Sub(q.QueuedAt) >= admissionQueueMaxWait)
}

// retryQueuedStart starts the task again through the ordinary async start path, which re-runs the gate and either
// links the agent or parks the task again. The queue record is kept (not cleared) with NextAt pushed past the max wait
// so the sweep cannot start it twice while this attempt is in flight: success clears it in runPlanTaskStart, another
// refusal parks it again with the attempt counted on.
func (s *Service) retryQueuedStart(ctx context.Context, p *TaskPlan, i int, pt PlanTask) {
	if err := s.patchPlanTask(ctx, p.ID, i, func(t *PlanTask) {
		if t.Queue != nil {
			t.Queue.NextAt = time.Now().Add(admissionQueueMaxWait)
		}
	}); err != nil {
		s.logf("task %s: admission queue: mark retry in flight: %v", pt.TodoID, err)
		return
	}
	s.logf("task %s: admission queue: retrying start on %s", pt.TodoID, pt.Machine)
	// The same kind of start the gate refused: a first start that now fails past the gate is told as one (#8092).
	s.startPlanTaskAsync(p.ID, p.Conversation, i, pt, pt.Queue != nil && pt.Queue.Retry, nil)
}

// clearAdmissionQueue drops a task's queue marker once a retry got past the gate: its agent started for good, or its
// start failed for another reason.
func (s *Service) clearAdmissionQueue(ctx context.Context, planID string, i int, todoID string) {
	if err := s.patchPlanTask(ctx, planID, i, func(t *PlanTask) {
		if t.Queue != nil {
			t.Queue = nil
		}
	}); err != nil {
		s.logf("task %s: admission queue: clear past the gate: %v", todoID, err)
	}
}

func (s *Service) failQueuedStart(ctx context.Context, p *TaskPlan, i int, pt PlanTask, q *TaskQueue) {
	reason := i18n.T(s.lang(ctx), "assistant-tasks.admission_queue_timeout", i18n.Args{
		"limit": admissionQueueMaxWait.Round(time.Minute).String(), "reason": q.Reason})
	s.endQueuedStart(ctx, p, i, pt, q, reason)
}

// endQueuedStart records the end of a queued start and sends the ordinary failure receipt.
func (s *Service) endQueuedStart(ctx context.Context, p *TaskPlan, i int, pt PlanTask, q *TaskQueue, reason string) {
	remedied := pt.Start != nil && pt.Start.State == remedying
	if failed, err := s.failTodoIf(ctx, pt.TodoID, reason, nil); err != nil {
		s.logf("task %s: admission queue: fail: %v", pt.TodoID, err)
	} else if !failed {
		s.clearAdmissionQueue(ctx, p.ID, i, pt.TodoID)
		return
	}
	if err := s.patchPlanTask(ctx, p.ID, i, func(t *PlanTask) {
		t.Queue = nil
		t.Error = reason
		if remedied && t.Start != nil {
			t.Start.State, t.Start.Pane, t.Start.At = remedyFailed, "", time.Now().UTC()
		}
	}); err != nil {
		s.logf("plan %s: task %d's queue timeout: %v", p.ID, i, err)
	}
	s.tasks.mu.Lock()
	s.tasks.receipted[pt.TodoID] = time.Now()
	s.tasks.mu.Unlock()
	if remedied {
		s.remedyStep(ctx, p.Conversation, pt.TodoID, startRemedyBody{Action: "gave_up", By: "hub", Attempt: pt.Start.Attempt, Reason: reason})
	}
	if _, err := s.appendFeed(ctx, p.Conversation, feedReceipt, pt.TodoID, receiptBody{Title: pt.Title, State: "failed",
		Summary: i18n.T(s.lang(ctx), "assistant-tasks.failed_start", i18n.Args{"reason": reason})}); err != nil {
		s.logf("task %s: admission queue: receipt: %v", pt.TodoID, err)
	}
	if todo, ok := s.todoNow(pt.TodoID); ok {
		s.taskStartFailed(ctx, todo, pt.Machine, pt.Start, reason) // a retry's timeout is news even with the same reason (#6027)
		s.taskReport(todo, reportFailed, pt.Machine, [2]string{}, reason, nil)
	}
	s.logf("task %s: admission queue: gave up after %d attempt(s)", pt.TodoID, q.Attempt)
}

// taskQueueStore lists recently updated or durably queued plans whose task blobs may hold admission queue records.
type taskQueueStore interface {
	TaskPlansQueued(ctx context.Context, since time.Time) ([]db.TaskPlanRow, error)
}

var _ taskQueueStore = (*db.DB)(nil)

// queueCandidatePlans returns recently updated or durably queued started plans, from the database or the in-memory
// store, without returning unrelated historical plans. Queue writes refresh updated_at; created_at may be older.
func (s *Service) queueCandidatePlans(ctx context.Context) []*TaskPlan {
	st := s.store()
	if st == nil {
		s.tasks.mu.Lock()
		out := make([]*TaskPlan, 0, len(s.tasks.plans))
		for _, p := range s.tasks.plans {
			cp := *p
			cp.Tasks = append([]PlanTask(nil), p.Tasks...)
			out = append(out, &cp)
		}
		s.tasks.mu.Unlock()
		return out
	}
	ev, ok := st.(taskQueueStore)
	if !ok {
		return nil
	}
	rows, err := ev.TaskPlansQueued(ctx, time.Now().Add(-admissionQueueLookback))
	if err != nil {
		s.logf("admission queue: list plans: %v", err)
		return nil
	}
	plans := make([]*TaskPlan, 0, len(rows))
	for _, row := range rows {
		plans = append(plans, planFromRow(row))
	}
	return plans
}

// The Agent queue. A task for an Agent still on a supervised task of the same conversation waits behind it instead of
// being refused: its to-do is made at once, so it can be seen and closed, and once that Agent is free the queue replays
// the agent_send that asked for it (agentqueue keeps it, first in first out per Agent, across restarts).

// agentQueueSweep is how often the queue looks again, beside the passes a to-do change wakes.
const agentQueueSweep = time.Minute

// agentQueueAwayAfter is how long a queued task's computer may be away before its dispatcher hears of the wait.
const agentQueueAwayAfter = 10 * time.Minute

// queuedSend is the hand-off a queued task replays: the agent_send call of Self on Machine, with what only the first
// call could resolve. Todo is set while it is replayed.
type queuedSend struct {
	Machine     string          `json:"machine_id"`
	Self        string          `json:"session_id"`
	Args        json.RawMessage `json:"arguments"`
	Attachments []string        `json:"attachments,omitempty"` // the owner's files, resolved when it was queued
	InputID     string          `json:"input_id"`              // the receipt's, so the message sent is the one it named
	Todo        string          `json:"-"`
}

type queuedSendKey struct{}

// queueAgent is the queue's key for Agent session on machine.
func queueAgent(machine, session string) agentqueue.Agent {
	return agentqueue.Agent{Machine: machine, Session: proto.SessionID(session)}
}

// queuedSendOf is the queued hand-off ctx replays, nil for a call of a conversation's own.
func queuedSendOf(ctx context.Context) *queuedSend {
	q, _ := ctx.Value(queuedSendKey{}).(*queuedSend)
	return q
}

// queuedTodo is the to-do ctx's replayed hand-off was queued with, "" for a call of a conversation's own.
func queuedTodo(ctx context.Context) string {
	if q := queuedSendOf(ctx); q != nil {
		return q.Todo
	}
	return ""
}

// queueBehind is the to-do a new task for Agent c waits behind: c's open supervised task of conversation self, or the
// last task already waiting for c. "" when c takes the task now, or cannot take it at all (sendTaskAllowed says why).
// A task for an existing to-do joins or replaces at once, and is never queued.
func (s *Service) queueBehind(ctx context.Context, self string, am Device, c proto.Session, task sendTask, text string) (string, error) {
	if strings.TrimSpace(task.TodoID) != "" || strings.TrimSpace(task.ReplaceLeader) != "" || exitText(text) {
		return "", nil
	}
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return "", err
	}
	if t, busy := s.openTodoOfAgent(am.ID, c.SessionID); busy {
		if t.Supervision == nil || othersTask(c, t, self) != nil {
			return "", nil
		}
		return t.ID, nil
	}
	last, waiting, err := s.agentQueue.Last(ctx, queueAgent(am.ID, c.SessionID))
	if err != nil || !waiting {
		return "", err
	}
	return last.TodoID, nil
}

// queueSend makes the to-do of a task that waits behind to-do behind and queues the agent_send that asked for it. The
// receipt reads accepted: the message is kept for the Agent and goes by itself, under the input id it names.
func (s *Service) queueSend(ctx context.Context, machine, self string, am Device, c proto.Session, args json.RawMessage,
	task sendTask, text string, attachments []string, behind string) (proto.ToolResult, error) {
	if task.CheckIn != "" {
		if _, err := parseParkUntil(task.CheckIn, time.Now()); err != nil {
			return proto.ToolResult{}, fmt.Errorf("task.check_in: %w; nothing was sent", err)
		}
	}
	var call map[string]any
	if err := json.Unmarshal(args, &call); err != nil {
		return proto.ToolResult{}, fmt.Errorf("arguments: %w", err)
	}
	call["session_id"] = am.ID + "/" + c.SessionID // the replay names this Agent, whatever prefix the call used
	delete(call, "attachments")
	replay, err := json.Marshal(call)
	if err != nil {
		return proto.ToolResult{}, err
	}
	title := s.adoptedTitle(ctx, c, task.Title, text)
	var todo Todo
	if part := strings.TrimSpace(task.PartOf); part != "" {
		todo, err = s.createPieceTodo(ctx, self, title, text, db.TodoEdit{PartOf: &part})
	} else {
		todo, err = s.newTodo(ctx, title, text, self, "", s.quietTask(ctx, self))
	}
	if err != nil {
		return proto.ToolResult{}, fmt.Errorf("%w; nothing was queued", err)
	}
	inputID := "agent-send-" + randomHex(16)
	send, err := json.Marshal(queuedSend{Machine: machine, Self: self, Args: replay, Attachments: attachments, InputID: inputID})
	ahead := 0
	if err == nil {
		var activate func() error
		if todo.PartOf != "" {
			activate = func() error { return s.reopenTaskParent(ctx, todo.PartOf) }
		}
		ahead, err = s.agentQueue.PushBeforeDispatch(ctx, agentqueue.Entry{
			TodoID: todo.ID, Agent: queueAgent(am.ID, c.SessionID), Behind: behind, Send: send,
		}, activate)
	}
	if err != nil {
		return proto.ToolResult{}, fmt.Errorf("%w; nothing was queued", s.discardUnstartedSubtask(ctx, todo.ID, err))
	}
	s.todosChanged(ctx)
	s.kickAgentQueue() // the Agent may have been freed since the checks
	c.MachineID = am.ID
	receipt := agents.AgentSendReceipt(c, inputID, proto.InputAccepted, todo.ID)
	receipt.QueuedBehind = behind
	waits := ""
	if ahead > 0 {
		waits = fmt.Sprintf(", %d queued ahead of it", ahead)
	}
	return toolreg.WorkResult(fmt.Sprintf("Queued for %s on %s: it takes this after to-do %s closes%s, and the message goes then by itself. "+
		"To-do %s (%q) holds it; nothing was sent yet. Close that to-do to drop it.", agentLabel(c), am.Name, behind, waits, todo.ID, todo.Title)+s.taskParentReceipt(todo.ID), receipt, nil)
}

// kickAgentQueue asks the queue's loop for a pass soon; it never blocks.
func (s *Service) kickAgentQueue() {
	select {
	case s.agentQueueWake <- struct{}{}:
	default:
	}
}

// agentQueueLoop hands queued tasks on: at once what a restart left, then after to-do changes and on a timer.
func (s *Service) agentQueueLoop(ctx context.Context) {
	ticker := time.NewTicker(agentQueueSweep)
	defer ticker.Stop()
	for {
		s.passAgentQueue(ctx, func(dispatch func()) { go dispatch() })
		select {
		case <-ctx.Done():
			return
		case <-s.agentQueueWake:
		case <-ticker.C:
		}
	}
}

// passAgentQueue drops the tasks whose to-do ended and hands the next one of each free Agent to run.
func (s *Service) passAgentQueue(ctx context.Context, run func(func())) {
	if err := s.ensureTodosLoaded(ctx); err != nil {
		s.logf("agent queue: load todos: %v", err)
		return
	}
	// A to-do that closed, was deleted or already has its Agent has nothing left to hand on.
	waiting := func(id string) bool {
		t, ok := s.todoNow(id)
		return ok && t.InPlay() && !slices.ContainsFunc(t.Agents, TodoAgent.Active)
	}
	if dropped, err := s.agentQueue.Prune(ctx, func(e agentqueue.Entry) bool { return !waiting(e.TodoID) }); err != nil {
		s.logf("agent queue: prune: %v", err)
	} else if len(dropped) > 0 {
		s.logf("agent queue: dropped %d task(s) whose to-do ended", len(dropped))
	}
	s.tellQueuedAway(ctx)
	claimed, err := s.agentQueue.Claim(ctx, func(e agentqueue.Entry) bool {
		if !waiting(e.TodoID) {
			return false
		}
		if _, busy := s.openTodoOfAgent(e.Agent.Machine, string(e.Agent.Session)); busy {
			return false
		}
		d, ok := s.device(ctx, e.Agent.Machine)
		return ok && d.Reachable // its computer away: it waits for it to come back
	})
	if err != nil {
		s.logf("agent queue: claim: %v", err)
		return
	}
	for _, e := range claimed {
		run(func() { s.dispatchQueued(context.WithoutCancel(ctx), e) })
	}
}

// tellQueuedAway tells the dispatcher of each task queued behind an Agent whose computer has been away for
// agentQueueAwayAfter, once for one queueing (the signal's key): the task keeps its place and goes when it is back.
func (s *Service) tellQueuedAway(ctx context.Context) {
	name := map[string]string{}
	held, err := s.agentQueue.HeldAway(ctx, agentQueueAwayAfter, func(machine string) bool {
		d, ok := s.device(ctx, machine)
		name[machine] = cmp.Or(d.Name, machine)
		return !ok || !d.Reachable
	})
	if err != nil {
		s.logf("agent queue: read what waits: %v", err)
	}
	for _, e := range held {
		t, _ := s.todoNow(e.TodoID)
		s.signal(superviseSignal{Todo: e.TodoID, Kind: sigWorkerFault, FaultKind: supervision.FaultTaskStalled, SupervisorUp: true,
			To: s.closeoutTarget(ctx, t), Key: "queued-away:" + string(e.Agent.Session) + "@" + e.At.UTC().Format(time.RFC3339),
			Detail: fmt.Sprintf("queued for Agent %s, whose computer %s has been away since %s. It keeps its place and goes by itself when the "+
				"computer is back; to not wait, close it and give the work to another Agent", e.Agent.Session, name[e.Agent.Machine], e.Since.UTC().Format("15:04 UTC"))})
	}
}

// dispatchQueued replays the hand-off of claimed entry e, now that its Agent is free. A send that cannot go closes the
// to-do with why; one that may have arrived keeps it, as a live agent_send does.
func (s *Service) dispatchQueued(ctx context.Context, e agentqueue.Entry) {
	ctx, cancel := context.WithTimeout(ctx, compactSendWait+5*time.Minute)
	defer cancel()
	var q queuedSend
	err := json.Unmarshal(e.Send, &q)
	q.Todo = e.TodoID
	var res proto.ToolResult
	if err == nil {
		res, err = s.sendFromTool(context.WithValue(ctx, queuedSendKey{}, &q), q.Machine, q.Self, q.Args)
	}
	todo, ok := s.todoNow(e.TodoID)
	arriving := ok && todo.InPlay() && slices.ContainsFunc(todo.Agents, TodoAgent.Active) && sendUnknown(err)
	switch {
	case err == nil && !res.IsError, !ok, !todo.InPlay(), arriving:
		// sent, gone meanwhile, or possibly with the Agent already: nothing left to hand on
	case proto.WorkRefusalCode(err) == proto.WorkErrorAgentBusy:
		s.agentQueue.Release(e) // another task reached the Agent first: this one stays at the head
		return
	default:
		s.failQueuedSend(ctx, q.Self, e, todo, err, res)
	}
	if _, err := s.agentQueue.Drop(ctx, e.TodoID); err != nil {
		s.logf("agent queue: drop %s: %v", e.TodoID, err)
	}
}

// failQueuedSend closes the to-do of a queued task that could not be handed on, and says why in its conversation.
func (s *Service) failQueuedSend(ctx context.Context, self string, e agentqueue.Entry, todo Todo, cause error, res proto.ToolResult) {
	why := ""
	switch {
	case cause != nil:
		why = i18n.Localize(cause, s.lang(ctx))
	case len(res.Content) > 0:
		why = res.Content[0].Text
	}
	reason := i18n.T(s.lang(ctx), "assistant-tasks.queued_send_failed", i18n.Args{"reason": why})
	s.logf("agent queue: task %s: %s", e.TodoID, why)
	if err := s.failTodo(ctx, e.TodoID, reason); err != nil {
		s.logf("agent queue: fail to-do %s: %v", e.TodoID, err)
	}
	if self == "" {
		return
	}
	if _, err := s.appendFeed(ctx, self, feedReceipt, e.TodoID, receiptBody{Title: todo.Title, State: "failed", Summary: reason}); err != nil {
		s.logf("agent queue: receipt %s: %v", e.TodoID, err)
	}
	if t, ok := s.todoNow(e.TodoID); ok {
		s.taskReport(t, reportFailed, e.Agent.Machine, [2]string{}, reason, nil)
	}
}
