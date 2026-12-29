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

	"github.com/shannon0321/jarvis/server/internal/assistant/effectgate"
	"github.com/shannon0321/jarvis/server/internal/assistant/parentcloseout"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo/pieces"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const requestGateKey = supervision.RequestGateKey

func (t PlanTask) prerequisiteGated() bool { return t.RequestGate != "" || len(t.After) != 0 }

// waitsToStart: t starts only once its prerequisites are met and the Agent it names is free. Its start is claimed first,
// and never repeated by itself.
func (t PlanTask) waitsToStart() bool { return t.prerequisiteGated() || t.Agent != nil }

var errRequestGateRoot = errors.New("require_accepted_after can only be enabled on a request's root to-do")

// planRequestGate finds the request for a task's existing or proposed edges, including deleted enforced roots.
func (s *Service) planRequestGate(task PlanTask, grouping ...taskParent) string {
	todoRead := s.todos.Read()
	defer todoRead.Close()
	var root string
	var after []string
	if todo := todoRead.Item(firstNonEmpty(task.TodoID, task.ReuseTodo)); todo != nil {
		if gate := todoRead.RequestGateOf(todo.PartOf); len(todo.After) != 0 && gate != "" {
			return gate
		}
		root, after = todo.PartOf, todo.After
	}
	if task.PartOf != "" {
		root = task.PartOf
	}
	if len(grouping) != 0 && root == grouping[0].id && grouping[0].grandparent != "" {
		root = grouping[0].grandparent
	}
	if len(task.After) != 0 {
		after = task.After
	}
	if len(after) != 0 {
		return todoRead.RequestGateOf(root)
	}
	return ""
}

func (s *Service) hasRequestGate(parent string) bool {
	return s.requestGateOf(parent) != ""
}

func (s *Service) requestGateOf(parent string) string {
	todoRead := s.todos.Read()
	defer todoRead.Close()
	return todoRead.RequestGateOf(parent)
}

// requestBlockers are the to-dos task still waits for: its prerequisites, then the one the Agent it names is on. queued are
// the plans that wait for a start, as the caller read them.
func (s *Service) requestBlockers(ctx context.Context, task PlanTask, queued []*TaskPlan) []string {
	if unmet := s.unmetPrerequisites(ctx, task); len(unmet) != 0 {
		return unmet
	}
	if behind := s.agentBehind(ctx, task, queued); behind != "" {
		return []string{behind}
	}
	return nil
}

// requestBlockersNow is requestBlockers with the plans that wait now, which only a task that names an Agent needs.
func (s *Service) requestBlockersNow(ctx context.Context, task PlanTask) []string {
	var queued []*TaskPlan
	if task.Agent != nil {
		queued = s.queueCandidatePlans(ctx)
	}
	return s.requestBlockers(ctx, task, queued)
}

// waitingOn is requestBlockers for lists and watches: whom task waits behind for its Agent is what the queue found last, so
// that no list reads the plans for each of its tasks.
func (s *Service) waitingOn(ctx context.Context, task PlanTask) []string {
	unmet := s.unmetPrerequisites(ctx, task)
	if len(unmet) != 0 || task.Agent == nil || task.Queue == nil {
		return unmet
	}
	return slices.DeleteFunc(slices.Clone(task.Queue.Blockers), func(id string) bool {
		t, ok := s.todoNow(id)
		return !ok || t.DoneAt != nil
	})
}

// unmetPrerequisites reads the live links and the plan prerequisites retained for review.
func (s *Service) unmetPrerequisites(ctx context.Context, task PlanTask) []string {
	todoRead := s.todos.Read()
	parent, piece := todoRead.Item(task.RequestGate), todoRead.Item(task.TodoID)
	if piece == nil || task.RequestGate != "" && (parent == nil || parent.Cancelled() || parent.PartOf != "") {
		todoRead.Close()
		return []string{firstNonEmpty(task.RequestGate, task.TodoID)}
	}
	gated := todoRead.RequestGateOf(piece.PartOf) != ""
	after := task.prerequisites(piece.After, gated)
	todoRead.Close()
	return s.unaccepted(ctx, s.standIns(task.TodoID, after), task.requiresPrerequisiteReview(gated))
}

func (t PlanTask) requiresPrerequisiteReview(gated bool) bool {
	return t.RequestGate != "" || gated || t.Phase == effectgate.PhaseEffect
}

func (t PlanTask) prerequisites(after []string, gated bool) []string {
	if t.TodoID == "" || t.requiresPrerequisiteReview(gated) {
		// Removing an approved dependency cannot waive its review.
		return slices.Concat(t.After, after)
	}
	return after
}

func pendingTodoStart(t Todo) bool {
	return t.DoneAt == nil && t.StartError == "" && !t.Cancelled() &&
		!slices.ContainsFunc(t.Agents, func(a TodoAgent) bool { return a.Active() && !isTodoSupervisorRow(t, a) })
}

// prerequisiteTask resolves the same durable binding for the graph and views.
// A task without a plan still has its stored prerequisites.
func (s *Service) prerequisiteTask(ctx context.Context, todo Todo, history func(context.Context) ([]*TaskPlan, error)) (PlanTask, bool, error) {
	if todo.PlanID != "" || todo.Supervision != nil || todo.Origin != "" && len(todo.After) != 0 {
		plan, i, err := s.currentPlanAssignmentIn(ctx, todo, history)
		switch {
		case err == nil && plan.State == planStarted:
			return plan.Tasks[i], true, nil
		case err != nil && !errors.Is(err, errTaskNotInPlan) && !errors.Is(err, errTaskPlanHistory):
			return PlanTask{}, false, err
		}
	}
	task := PlanTask{TodoID: todo.ID}
	if len(todo.After) > 0 {
		task.RequestGate = s.requestGateOf(todo.PartOf)
	}
	return task, false, nil
}

// standIns returns each prerequisite after following recorded replacements.
func (s *Service) standIns(id string, ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, dep := range ids {
		if dep = s.resolvePrerequisite(dep); dep != id {
			out = append(out, dep)
		}
	}
	return cleanIDs(out)
}

func (s *Service) resolvePrerequisite(dep string) string {
	for range 16 { // bound malformed chains from old ledgers
		t, ok := s.todoNow(dep)
		if !ok || t.DoneBy != managerstore.DoneBySuperseded {
			break
		}
		next := s.successorOf(dep)
		if next == "" {
			break
		}
		dep = next
	}
	return dep
}

// groupOnly identifies a grouping prerequisite whose review evidence lives entirely on its dispatched pieces.
func groupOnly(t Todo, children []*Todo) bool {
	v := t.Supervision
	return !t.IsConcern() && !isAskTodo(t.ID) && !isOutsideDecisionTodo(t.ID) &&
		(v == nil || len(v.DoneWhen) == 0 && len(v.Reviews) == 0 && v.Escalation == nil) &&
		!slices.ContainsFunc(t.Agents, func(a TodoAgent) bool { return a.Source != sourceLeader && a.DismissedAt == nil }) &&
		!slices.ContainsFunc(children, func(c *Todo) bool { return c.Origin == "" && c.Supervision == nil || closeoutPieceOf(*c).Held })
}

// unaccepted checks live completion, including all subtasks of a parent.
func (s *Service) unaccepted(ctx context.Context, after []string, reviewed bool) []string {
	if len(after) == 0 {
		return nil
	}
	todoRead := s.todos.Read()
	type ownerCheck struct {
		dep     Todo
		blocker string
	}
	children := map[string][]*Todo{}
	for _, t := range todoRead.Entries() {
		if t.PartOf != "" && !isAskTodo(t.ID) && !isOutsideDecisionTodo(t.ID) {
			children[t.PartOf] = append(children[t.PartOf], t)
		}
	}
	var blockers []string
	var ownerChecks []ownerCheck
	accepted := func(dep *Todo, blocker string) bool {
		if dep == nil || dep.DoneAt == nil || dep.Cancelled() || dep.DoneBy == managerstore.DoneBySuperseded || dep.StartError != "" {
			return false
		}
		if reviewed {
			if dep.ReviewState() != reviewAccepted || dep.Supervision.LastReview() == nil ||
				dep.Supervision.LastReview().Verdict != reviewAccepted || dep.DoneBy != managerstore.DoneByReview {
				return false
			}
			if dep.Supervision.LastReview().UserCheck {
				ownerChecks = append(ownerChecks, ownerCheck{Todo{ID: dep.ID, DoneAt: dep.DoneAt, ReopenedAt: dep.ReopenedAt}, blocker})
			}
		}
		return true
	}
	var ready func(dep *Todo, id string, depth int) bool
	ready = func(dep *Todo, id string, depth int) bool {
		if dep == nil || dep.DoneAt == nil || dep.Cancelled() || dep.DoneBy == managerstore.DoneBySuperseded || dep.StartError != "" {
			return false
		}
		subtasks := children[dep.ID]
		if len(subtasks) == 0 {
			return !reviewed || accepted(dep, id)
		}
		if depth == 0 {
			return false
		}
		parts := make([]parentcloseout.Piece, 0, len(subtasks))
		for _, child := range subtasks {
			parts = append(parts, closeoutPieceOf(*child))
		}
		if reviewed && !groupOnly(*dep, subtasks) && !accepted(dep, id) ||
			!reviewed && !parentcloseout.Ready(parts) {
			return false
		}
		return !slices.ContainsFunc(subtasks, func(child *Todo) bool {
			return (reviewed || len(children[child.ID]) != 0) && !ready(child, id, depth-1)
		})
	}
	for _, id := range after {
		if !ready(todoRead.Item(id), id, pieces.MaxDepth) {
			blockers = append(blockers, id)
		}
	}
	todoRead.Close()
	if len(ownerChecks) > 0 {
		s.accept.mu.Lock()
		defer s.accept.mu.Unlock()
		for _, check := range ownerChecks {
			dep := check.dep
			ask, err := s.readAcceptLocked(ctx, dep.ID)
			if err != nil || ask == nil || ask.Conclusion || decideAsk(ask) || ask.ByAssistant || ask.BySupervisor || ask.ByDefault ||
				ask.AskedAt.IsZero() || acceptAskStale(ask, dep) || ask.AcceptedAt.Before(*dep.DoneAt) || ask.AcceptedAt.Before(ask.AskedAt) {
				blockers = append(blockers, check.blocker)
			}
		}
	}
	return cleanIDs(blockers)
}

func (s *Service) prerequisiteQueue(ctx context.Context, task PlanTask, blockers []string) *TaskQueue {
	now := time.Now().UTC()
	queue := &TaskQueue{Key: requestGateKey, QueuedAt: now, NextAt: now, Blockers: blockers}
	if task.Queue != nil && task.Queue.Key == requestGateKey {
		queue.QueuedAt, queue.NextAt, queue.Retry = task.Queue.QueuedAt, task.Queue.NextAt, task.Queue.Retry
	}
	if len(blockers) == 1 && task.Agent != nil && len(s.unmetPrerequisites(ctx, task)) == 0 {
		behind, _ := s.todoNow(blockers[0])
		queue.Reason = i18n.T(s.lang(ctx), "assistant-tasks.agent_waiting", i18n.Args{"task": clip(oneLine(behind.Title), 80)})
	} else if len(blockers) > 0 {
		key := "assistant-tasks.request_waiting"
		if task.RequestGate == "" {
			key = "assistant-tasks.prerequisites_waiting"
			for _, id := range blockers {
				if dep, ok := s.todoNow(id); !ok || dep.Cancelled() || dep.DoneBy == managerstore.DoneBySuperseded || dep.StartError != "" {
					key = "assistant-tasks.prerequisites_blocked"
					break
				}
			}
		}
		queue.Reason = i18n.T(s.lang(ctx), key, i18n.Args{"pieces": strings.Join(blockers, ", ")})
	} else if away := s.agentAway(ctx, task); away != "" {
		queue.Reason, queue.AwaySince = i18n.T(s.lang(ctx), "assistant-tasks.agent_away", i18n.Args{"machine": away}), now
	} else if s.joinsWork(ctx, task) {
		queue.Reason = i18n.T(s.lang(ctx), "assistant-tasks.agent_at_work")
	} else {
		queue.Reason = i18n.T(s.lang(ctx), "assistant-tasks.request_ready")
	}
	return queue
}

// agentAwayAfter is how long the computer of a task's Agent may be away before who planned the task hears of the wait.
const agentAwayAfter = 10 * time.Minute

// agentAway is the computer of the Agent task names while that one is away; "" when it is there or task names none.
func (s *Service) agentAway(ctx context.Context, task PlanTask) string {
	if task.Agent == nil {
		return ""
	}
	d, _ := s.device(ctx, task.Agent.Machine)
	if d.Reachable && s.computerState(task.Agent.Machine).listed { // it has said what it runs, too
		return ""
	}
	return cmp.Or(d.Name, task.Agent.Machine)
}

// waitForComputer keeps task in its place while its Agent's computer away is away; it goes by itself once that is back. Who
// planned it hears of a long wait once (the signal's key).
func (s *Service) waitForComputer(ctx context.Context, task PlanTask, away string) {
	s.requeueRequestStart(ctx, task, nil)
	since := task.Queue.AwaySince
	if since.IsZero() || time.Since(since) < agentAwayAfter {
		return
	}
	todo, _ := s.todoNow(task.TodoID)
	s.signal(superviseSignal{Todo: task.TodoID, Kind: sigWorkerFault, FaultKind: supervision.FaultTaskStalled, SupervisorUp: true,
		To: s.closeoutTarget(ctx, todo), Key: "queued-away:" + task.Agent.Session + "@" + since.UTC().Format(time.RFC3339),
		Detail: fmt.Sprintf("waits for Agent %s, whose computer %s has been away since %s. It keeps its place and goes by itself when the "+
			"computer is back; to not wait, close it and give the work to another Agent", task.Agent.Session, away, since.UTC().Format("15:04 UTC"))})
}

func (s *Service) requestStartQueue(ctx context.Context, todo Todo) *TaskQueue {
	plan, index, err := s.currentPlanAssignment(ctx, todo)
	if err != nil || !plan.Tasks[index].waitsToStart() && len(todo.After) == 0 {
		return nil
	}
	return plan.Tasks[index].Queue
}

// requestStartQueued: todo's planned start waits in a queue (for capacity or its prerequisites), not on an Agent.
func (s *Service) requestStartQueued(ctx context.Context, todo Todo) bool {
	plan, index, err := s.currentPlanAssignment(ctx, todo)
	return todo.PlanID != "" && err == nil && plan.Tasks[index].Queue != nil
}

// awaitingPrerequisites: t has no worker Agent, its start waiting for open prerequisites (WaitsForPrerequisites).
func (s *Service) awaitingPrerequisites(ctx context.Context, t Todo) bool {
	if !pendingTodoStart(t) {
		return false
	}
	plan, i, err := s.currentPlanAssignment(ctx, t)
	if err != nil {
		return false
	}
	task := plan.Tasks[i]
	after := task.prerequisites(t.After, s.hasRequestGate(t.PartOf))
	if task.Agent != nil {
		after = append(slices.Clone(after), s.waitingOn(ctx, task)...)
	}
	return supervision.WaitsForPrerequisites(task.waitsToStart() || len(t.After) > 0, task.Queue, func() []string { return s.waitingOn(ctx, task) },
		s.standIns(t.ID, after), func(id string) bool {
			dep, ok := s.todoNow(id)
			return ok && dep.DoneAt == nil && !dep.Cancelled() && dep.StartError == ""
		})
}

// armStartedCheck arms queued plan task t's first check from its Agent's start (now) (supervision.StartArmsCheck).
func (s *Service) armStartedCheck(ctx context.Context, t PlanTask, now time.Time) {
	at := supervision.StartCheckAt(t.CheckIn, now)
	if _, _, err := s.updateSupervisionGuarded(ctx, t.TodoID, func(cur Todo) bool {
		v := cur.Supervision
		return cur.DoneAt == nil && v != nil && supervision.StartArmsCheck(v.ControlPhaseFor(cur), v.Parking(), parkDate, cur.Holds.Outside)
	}, func(v *Supervision) bool {
		if supervision.DatePark(v.Parking(), parkDate) {
			v.State = supervision.ResumedState(v.Round) // its review gets ParkEndedAt (writeSupervisionChange)
		}
		v.NextCheckAt, v.Control.Liveness = &at, nil
		if v.Control.Look == nil {
			v.Control.RecordLook(nil, now)
		}
		return true
	}); err != nil {
		s.logf("task %s: arm its first check: %v", t.TodoID, err)
	}
}

type requestBlocked struct{ ids []string }

func (*requestBlocked) Error() string { return "request prerequisites are not accepted" }

func (s *Service) checkRequestStart(ctx context.Context, task PlanTask) error {
	todo, ok := s.todoNow(task.TodoID)
	if task.seatClosedAt != nil && (!ok || todo.DoneAt != nil && !sameSeatClosure(todo, task.seatClosedAt)) {
		return managerstore.ErrTodoCompleted
	}
	if !task.waitsToStart() && len(todo.After) == 0 {
		return nil
	}
	if !ok || todo.DoneAt != nil && !sameSeatClosure(todo, task.seatClosedAt) || todo.Cancelled() ||
		task.Queue != nil && todo.ReopenedAt != nil && todo.ReopenedAt.After(task.Queue.QueuedAt) {
		return &requestBlocked{[]string{task.TodoID}}
	}
	if blockers := s.requestBlockersNow(ctx, task); len(blockers) != 0 {
		return &requestBlocked{blockers}
	}
	return nil
}

func (s *Service) claimRequestStart(ctx context.Context, task *PlanTask) bool {
	if task.Queue == nil || task.Queue.Claimed {
		return false
	}
	if err := s.checkRequestStart(ctx, *task); err != nil {
		blocked := err.(*requestBlocked)
		s.requeueRequestStart(ctx, *task, blocked.ids)
		return false
	}
	if away := s.agentAway(ctx, *task); away != "" {
		s.waitForComputer(ctx, *task, away)
		return false
	}
	if s.joinsWork(ctx, *task) { // the Agent it takes over from went back to work: once that one rests
		s.requeueRequestStart(ctx, *task, nil)
		return false
	}
	claimed := *task.Queue
	claimed.Claimed, claimed.ClaimedAt, claimed.Blockers, claimed.AwaySince = true, time.Now().UTC(), nil, time.Time{}
	claimed.Reason = i18n.T(s.lang(ctx), "assistant-tasks.request_unconfirmed")
	if !s.replaceTaskQueue(ctx, *task, &claimed, queueCAS) {
		return false
	}
	task.Queue = &claimed
	return true
}

func (s *Service) requeueRequestStart(ctx context.Context, task PlanTask, blockers []string) {
	next := s.prerequisiteQueue(ctx, task, blockers)
	if task.Queue == nil || task.Queue.Key != next.Key || task.Queue.Claimed || task.Queue.Reason != next.Reason || !slices.Equal(task.Queue.Blockers, next.Blockers) {
		s.replaceTaskQueue(ctx, task, next, queueCAS)
	}
}

type queueCASPolicy int

const (
	queueCAS queueCASPolicy = iota
	queueQuotaStart
)

// replaceTaskQueue compares the exact queue entry before replacing it. A
// launch claim is committed before remote mutations and cannot be replayed
// automatically after a crash or missing reply.
func (s *Service) replaceTaskQueue(ctx context.Context, task PlanTask, next *TaskQueue, policy queueCASPolicy) bool {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), taskFailTimeout)
	defer cancel()
	book := &s.tasks
	book.planEdits.acquire(task.planID)
	defer book.planEdits.release(task.planID)
	index := task.planIndex
	plan, err := s.loadPlan(ctx, task.planID)
	if err != nil || plan.State != planStarted || index < 0 || index >= len(plan.Tasks) {
		return false
	}
	current := &plan.Tasks[index]
	expected, _ := json.Marshal(task.Queue)
	actual, _ := json.Marshal(current.Queue)
	if current.TodoID != task.TodoID || current.RequestGate != task.RequestGate || string(expected) != string(actual) {
		return false
	}
	current.Queue = next
	var changed bool
	st := s.store()
	if policy == queueQuotaStart && st != nil {
		store, ok := st.(gatewayQueueStore)
		if !ok || task.Queue.Gateway == nil {
			return false
		}
		plan.UpdatedAt = time.Now().UTC()
		replacement, _ := json.Marshal(next)
		changed, err = store.ClaimUnstartedTaskQueue(ctx, plan.ID, index, task.TodoID,
			task.Queue.Gateway.Since, expected, replacement, plan.UpdatedAt)
	} else if store, ok := st.(interface {
		CompareTaskQueue(context.Context, string, int, string, json.RawMessage, json.RawMessage, time.Time) (bool, error)
	}); ok {
		plan.UpdatedAt = time.Now().UTC()
		replacement, _ := json.Marshal(next)
		changed, err = store.CompareTaskQueue(ctx, plan.ID, index, task.TodoID, expected, replacement, plan.UpdatedAt)
	} else {
		if policy == queueQuotaStart {
			ready, err := s.gatewayTaskReadyAt(ctx, task, task.Queue.Gateway.Since)
			if err != nil || !ready {
				return false
			}
		}
		changed, err = s.movePlan(ctx, plan, planStarted)
	}
	if err != nil {
		s.logf("task %s: compare task queue: %v", task.TodoID, err)
		return false
	}
	if changed {
		s.invalidatePlanHistory()
		s.event(ctx, map[string]any{"type": "task_plan", "plan": s.planWithSpace(ctx, plan)})
	}
	return changed
}

// effectAssignments tells the effect gate what a session works on: its to-do, and the phase and unaccepted
// prerequisites of the planned task that to-do runs, read from the live graph at the moment of asking.
type effectAssignments struct{ s *Service }

func (a effectAssignments) Assignment(ctx context.Context, machine, session string) (effectgate.Assignment, bool) {
	todo, ok := a.s.taskOf(ctx, machine, session)
	if !ok {
		return effectgate.Assignment{}, false
	}
	out := effectgate.Assignment{TodoID: todo.ID, Supervised: todo.Supervision != nil && todo.Supervision.Supervisor != ""}
	if cur, ok := a.s.session(ctx, machine, session); ok {
		out.Cwd = cmp.Or(cur.WorkspaceCwd, cur.Cwd)
	}
	if plan, i, err := a.s.currentPlanAssignment(ctx, todo); err == nil {
		if out.Phase = plan.Tasks[i].Phase; out.Phase == effectgate.PhaseEffect {
			out.Blockers = a.s.unmetPrerequisites(ctx, plan.Tasks[i])
		}
	}
	return out, true
}

// effectRequest answers a node's effect gate (proto.MethodEffectCommands, proto.MethodEffectCheck) from manager.json
// agents.effect_gate.
func (s *Service) effectRequest(ctx context.Context, machine, method string, params json.RawMessage) (any, error) {
	commands := s.hello(ctx).Agents.EffectGate.Commands
	if method == proto.MethodEffectCommands {
		return effectgate.Listed(commands), nil
	}
	var p proto.EffectCheck
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	return s.effectGate().Answer(ctx, machine, p, commands), nil
}
