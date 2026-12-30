package assistant

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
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
	if before != nil && before.Key == requestSeatClaim {
		before = nil // the prerequisite wait does not spend the capacity budget
	}
	return supervision.AdmissionQueueEntry(now, reason, key, retry, before)
}

func queueAttempt(t PlanTask) int {
	if t.Queue != nil {
		return t.Queue.Attempt
	}
	return 1
}

// admissionQueueLoop retries queued starts until they pass the gate or exceed the queue bounds, on a timer and when a
// to-do closed, which may free the Agent one waits for.
func (s *Service) admissionQueueLoop(ctx context.Context) {
	ticker := time.NewTicker(admissionQueueSweep)
	defer ticker.Stop()
	for planned := false; ; {
		planned = planned || s.planQueuedSends(ctx)
		select {
		case <-ctx.Done():
			return
		case <-s.queueWake:
		case <-ticker.C:
		}
		s.sweepAdmissionQueue(ctx)
	}
}

// kickAdmissionQueue asks the loop for a pass soon; it never blocks.
func (s *Service) kickAdmissionQueue() {
	select {
	case s.queueWake <- struct{}{}:
	default:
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
	queued := s.queueCandidatePlans(cctx)
	for _, p := range queued {
		if p.State != planStarted {
			continue
		}
		for i := range p.Tasks {
			pt := p.Tasks[i]
			pt.planID, pt.planIndex = p.ID, i
			q := pt.Queue
			if q == nil {
				continue
			}
			if q.Gateway != nil {
				s.retryGatewayWait(cctx, p, i, pt, now)
				continue
			}
			if q.Claimed && s.resumeLostClaim(cctx, &pt) {
				q = pt.Queue
			}
			if q.Claimed || q.Key != supervision.WorkspaceQueueKey && q.NextAt.After(now) {
				continue
			}
			todo, ok := s.todoNow(pt.TodoID)
			if !ok || !todo.InPlay() || startedSince(todo, q.QueuedAt) || pt.waitsToStart() && todo.ReopenedAt != nil && todo.ReopenedAt.After(q.QueuedAt) {
				if err := s.patchPlanTask(cctx, p.ID, i, func(t *PlanTask) { t.Queue = nil }); err != nil {
					s.logf("task %s: admission queue: clear ended task: %v", pt.TodoID, err)
				}
				continue
			}
			if q.Key == supervision.WorkspaceQueueKey {
				s.endQueuedStart(cctx, p, i, pt, q, i18n.T(s.lang(ctx), "assistant-tasks.workspace_queue_ended"))
				continue
			}
			if len(todo.After) != 0 {
				pt.After = todo.After
			}
			if pt.waitsToStart() {
				if len(s.unmetPrerequisites(cctx, pt)) == 0 && slices.Equal(q.Blockers, []string{s.agentBehind(cctx, pt, queued)}) {
					continue // it still waits behind the same one for its Agent
				}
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

// resumeLostClaim releases only an unadmitted start. A named Agent is linked before
// its input. A new Agent reserves a durable seat before creation and keeps it until
// the link is recorded or the node confirms that nothing started.
func (s *Service) resumeLostClaim(ctx context.Context, t *PlanTask) bool {
	if s.tasks.launches.State(t.TodoID, nil, true, t.Queue) != assistantwire.TodoLaunchUnconfirmed {
		return false
	}
	next := *t.Queue
	if t.Agent == nil {
		if next.Key == requestSeatClaim {
			next.Key = requestGateKey
		} else if t.ReuseTodo == "" {
			return false
		}
		launch, err := s.taskWorkflow.SeatLaunch(ctx, t.TodoID)
		if err != nil || launch.Agent.SessionID != "" {
			return false
		}
	}
	todo, ok := s.todoNow(t.TodoID)
	if !ok || reachedSince(todo, next.QueuedAt) {
		return false
	}
	next.Claimed, next.ClaimedAt = false, time.Time{}
	if !s.replaceTaskQueue(ctx, *t, &next, queueCAS) {
		return false
	}
	t.Queue = &next
	return true
}

// reachedSince reports whether an Agent was put on to-do t after at, be it still on it or taken off again.
func reachedSince(t Todo, at time.Time) bool {
	return slices.ContainsFunc(t.Agents, func(a TodoAgent) bool { return a.Starts() && a.LinkedAt.After(at) })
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
	TaskPlansQueued(ctx context.Context, since time.Time) ([]managerstore.TaskPlanRow, error)
}

var _ taskQueueStore = (*managerstore.Store)(nil)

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

// queuedSendsKey is the setting where managers kept follow-up tasks for a busy Agent before such a task waited in its plan.
const queuedSendsKey = "assistant.agent_queue"

// planQueuedSends plans the follow-up tasks an older manager left in queuedSendsKey for the Agents they were queued for.
// false: one is left, whose computer has not said yet what it runs.
func (s *Service) planQueuedSends(ctx context.Context) bool {
	st := s.store()
	if st == nil || s.ensureTodosLoaded(ctx) != nil {
		return st == nil
	}
	var kept []struct {
		TodoID string `json:"todo_id"`
		Agent  struct {
			Machine string `json:"machine_id"`
			Session string `json:"session_id"`
		} `json:"agent"`
		Send struct {
			Machine     string   `json:"machine_id"`
			Self        string   `json:"session_id"`
			Attachments []string `json:"attachments"`
			Args        struct {
				Text string `json:"text"`
				Task struct {
					DoneWhen   []string `json:"done_when"`
					Supervisor bool     `json:"supervisor"`
				} `json:"task"`
			} `json:"arguments"`
		} `json:"send"`
	}
	if _, err := st.Setting(ctx, queuedSendsKey, &kept); err != nil {
		s.logf("admission queue: read queued follow-ups: %v", err)
		return false
	}
	left := kept[:0:0]
	for i, e := range kept {
		if _, ok := s.device(ctx, e.Agent.Machine); (!ok || !s.computerState(e.Agent.Machine).listed) && !s.machineRemoved(ctx, e.Agent.Machine) {
			left = append(left, e)
			continue
		}
		if todo, ok := s.todoNow(e.TodoID); ok && pendingTodoStart(todo) {
			task := PlanTask{Title: todo.Title, Prompt: e.Send.Args.Text, DoneWhen: e.Send.Args.Task.DoneWhen, Machine: e.Agent.Machine,
				ReuseTodo: todo.ID, AutoSupervisor: e.Send.Args.Task.Supervisor, Attachments: e.Send.Attachments, who: leaderRef(e.Agent.Machine, e.Agent.Session)}
			if len(task.DoneWhen) == 0 {
				task.DoneWhen = []string{todo.Title}
			}
			if _, err := s.planTasks(ctx, e.Send.Machine, e.Send.Self, []PlanTask{task}); err != nil {
				reason := i18n.T(s.lang(ctx), "assistant-tasks.queued_send_failed", i18n.Args{"reason": i18n.Localize(err, s.lang(ctx))})
				if err := s.failTodo(ctx, todo.ID, reason); err != nil {
					s.logf("task %s: queued follow-up: %v", todo.ID, err)
				}
				if _, err := s.appendFeed(ctx, e.Send.Self, feedReceipt, todo.ID, receiptBody{Title: todo.Title, State: "failed", Summary: reason}); err != nil {
					s.logf("task %s: queued follow-up: feed: %v", todo.ID, err)
				}
				if todo, ok := s.todoNow(todo.ID); ok {
					s.taskReport(todo, reportFailed, e.Agent.Machine, [2]string{}, reason, nil)
				}
			}
		}
		if err := st.PutSetting(ctx, queuedSendsKey, slices.Concat(left, kept[i+1:])); err != nil {
			s.logf("admission queue: drop a queued follow-up: %v", err)
			return false
		}
	}
	return len(left) == 0
}
