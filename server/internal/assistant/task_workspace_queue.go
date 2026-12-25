package assistant

import (
	"context"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/tasks"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// Serial workspace queueing and deterministic FIFO auto-start (#13142).
//
// When a task targeting an existing workspace opts into queueing (workspace.queue == true) or names the occupying
// task in its after prerequisites, occupancy at admission parks the task in a durable TaskQueue entry instead of
// failing into a start-error card. When the occupying task completes, is accepted/cancelled, or otherwise releases
// the workspace (and any after prerequisites are satisfied), the hub deterministically dequeues and starts the next
// FIFO waiter for that (machine, workspace) without timers or polling.

const workspaceQueueKey = supervision.WorkspaceQueueKey

// taskWorkspaceWait identifies the occupied (machine, path) a workspace-queued task waits on and the occupying task
// last observed holding it.
type taskWorkspaceWait = supervision.WorkspaceWait

// shouldQueueExistingWorkspace reports whether task t should enter the serial workspace queue rather than failing
// immediately when its existing workspace is occupied by owner.
func (s *Service) shouldQueueExistingWorkspace(ctx context.Context, t PlanTask, owner *tasks.WorkspaceOwner) bool {
	if owner == nil || t.RequestGate != "" || t.Workspace == nil || t.Workspace.Mode != workspaceExisting {
		return false
	}
	if t.Workspace.Queue {
		return true
	}
	if t.WorkspaceInferred {
		return false
	}
	return s.taskWaitsAfter(t, owner.ID)
}

// taskWaitsAfter reports whether task t (or its bound to-do) directly or transitively lists targetID in its after
// prerequisites.
func (s *Service) taskWaitsAfter(t PlanTask, targetID string) bool {
	targetID = strings.TrimSpace(targetID)
	if targetID == "" {
		return false
	}
	todoRead := s.todos.Read()
	defer todoRead.Close()
	queue := cleanIDs(t.After)
	if todoID := firstNonEmpty(t.TodoID, t.ReuseTodo); todoID != "" {
		if td := todoRead.Item(todoID); td != nil {
			queue = cleanIDs(t.prerequisites(td.After, todoRead.RequestGateOf(td.PartOf) != ""))
		}
	}
	seen := map[string]bool{}
	for len(queue) > 0 {
		id := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		if id == targetID {
			return true
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		if dep := todoRead.Item(id); dep != nil {
			queue = append(queue, dep.After...)
		}
	}
	return false
}

// workspaceQueueEntry preserves the original FIFO position while an entry
// waits for the workspace owner or for its after prerequisites.
func (s *Service) workspaceQueueEntry(ctx context.Context, workspace taskWorkspaceWait, blockers []string, retry bool, before *TaskQueue) TaskQueue {
	now := s.taskWorkflow.NextWorkspaceQueueTime()
	q := TaskQueue{
		Key: workspaceQueueKey, Attempt: 1, QueuedAt: now, NextAt: now,
		Retry: retry, Blockers: blockers, Workspace: &workspace,
	}
	if before != nil && before.Key == workspaceQueueKey {
		q.QueuedAt, q.Retry = before.QueuedAt, before.Retry
		q.Attempt = before.Attempt + 1
		if len(blockers) > 0 {
			q.Attempt = max(1, before.Attempt)
		}
	}
	q.Reason = workspaceQueueReason(s.lang(ctx), workspace, blockers)
	return q
}

// workspaceQueueReason says what a queued start waits for: in the owner's language on the card, in English to a model.
func workspaceQueueReason(l i18n.Lang, workspace taskWorkspaceWait, blockers []string) string {
	if len(blockers) > 0 {
		return i18n.T(l, "assistant-tasks_workspace.queued_after", i18n.Args{
			"blockers": strings.Join(blockers, ", "), "machine": workspace.Machine, "path": workspace.Path,
		})
	}
	return i18n.T(l, "assistant-tasks_workspace.queued", i18n.Args{
		"id": workspace.OwnerID, "title": workspace.OwnerTitle, "machine": workspace.Machine, "path": workspace.Path,
	})
}

// workspaceQueuePending reports whether todo currently has a pending workspace-queued start in its bound plan.
func (s *Service) workspaceQueuePending(ctx context.Context, todo Todo) bool {
	plan, index, err := s.currentPlanAssignment(ctx, todo)
	return err == nil && plan.Tasks[index].Queue != nil && plan.Tasks[index].Queue.Key == workspaceQueueKey
}

// queueWorkspaceBusy parks task (planID, i) in the durable workspace queue when admission observes occupancy.
// After persisting, it immediately re-checks whether the workspace became free during the handoff so a concurrent
// completion of the occupying task can never be missed.
func (s *Service) queueWorkspaceBusy(planID string, i int, t PlanTask, busy *tasks.WorkspaceBusy, retry bool) {
	ctx, cancel := context.WithTimeout(context.Background(), taskFailTimeout)
	defer cancel()
	if todo, ok := s.todoNow(t.TodoID); !ok || todo.DoneAt != nil || todo.Cancelled() || todo.StartError != "" {
		s.clearAdmissionQueue(ctx, planID, i, t.TodoID)
		return
	}
	if err := s.patchPlanTask(ctx, planID, i, func(pt *PlanTask) {
		if pt.TodoID != t.TodoID {
			return
		}
		q := s.workspaceQueueEntry(ctx, taskWorkspaceWait{
			Machine: busy.Machine, Path: busy.Path, OwnerID: busy.OwnerID, OwnerTitle: busy.OwnerTitle,
		}, nil, retry, pt.Queue)
		pt.Queue = &q
		pt.Error, pt.ErrorCode, pt.ErrorArgs = "", "", nil
	}); err != nil {
		s.logf("task %s: workspace queue: persist: %v", t.TodoID, err)
		return
	}
	s.logf("task %s: queued for workspace %s on %s behind %s (%s)", t.TodoID, busy.Path, busy.Machine, busy.OwnerID, busy.OwnerTitle)
	// Re-check after persisting in case the occupying task finished between admission and persistence.
	if s.taskWorkspaceOwner(ctx, busy.Machine, busy.Path, "", false) == nil {
		s.drainWorkspaceQueue(ctx, busy.Machine, busy.Path)
	}
}

// clearWorkspaceQueueEntry removes a workspace queue entry from a started plan task when its to-do has ended or
// been cancelled, removing the JSON key so TaskPlansQueued stops scanning the plan.
func (s *Service) clearWorkspaceQueueEntry(ctx context.Context, planID string, index int, todoID string) {
	if err := s.patchPlanTask(ctx, planID, index, func(pt *PlanTask) {
		if pt.TodoID == todoID && pt.Queue != nil && pt.Queue.Key == workspaceQueueKey {
			pt.Queue = nil
		}
	}); err != nil {
		s.logf("task %s: workspace queue: clear: %v", todoID, err)
	}
}

type workspaceQueueCandidate struct {
	plan  *TaskPlan
	index int
	task  PlanTask
	todo  Todo
}

// drainWorkspaceQueue deterministically dequeues and auto-starts at most one eligible FIFO task waiting on
// (machine, cwd) once the workspace is free and that task's after prerequisites are satisfied.
func (s *Service) drainWorkspaceQueue(ctx context.Context, machine, cwd string) {
	if strings.TrimSpace(machine) == "" || strings.TrimSpace(cwd) == "" {
		return
	}
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), taskFailTimeout)
	defer cancel()
	if err := s.ensureTodosLoaded(dctx); err != nil {
		s.logf("workspace queue: load todos: %v", err)
		return
	}

	s.tasks.workspaceQueueMu.Lock()
	defer s.tasks.workspaceQueueMu.Unlock()

	effMachine := s.effectiveMachine(machine)
	dirKeyFn := s.taskDirKey(dctx, machine)
	targetDirKey := dirKeyFn(cwd)

	var waiters []workspaceQueueCandidate
	for _, p := range s.queueCandidatePlans(dctx) {
		if p.State != planStarted {
			continue
		}
		for i := range p.Tasks {
			pt := p.Tasks[i]
			q := pt.Queue
			if pt.TodoID == "" || pt.Error != "" || q == nil || q.Key != workspaceQueueKey || q.Workspace == nil {
				continue
			}
			if s.effectiveMachine(q.Workspace.Machine) != effMachine ||
				s.taskDirKey(dctx, q.Workspace.Machine)(q.Workspace.Path) != targetDirKey {
				continue
			}
			todo, ok := s.todoNow(pt.TodoID)
			if !ok || todo.DoneAt != nil || todo.Cancelled() || todo.StartError != "" || todoHasActiveAgent(todo) {
				s.clearWorkspaceQueueEntry(dctx, p.ID, i, pt.TodoID)
				continue
			}
			if q.Claimed {
				if s.taskWorkflow.WorkspaceDispatching(pt.TodoID) {
					return // an auto-start for this workspace is already in flight in this process
				}
				// Claimed by an earlier process before a crash or by a peer hub: never replay automatically.
				continue
			}
			pt.planID, pt.planIndex = p.ID, i
			waiters = append(waiters, workspaceQueueCandidate{plan: p, index: i, task: pt, todo: todo})
		}
	}
	if len(waiters) == 0 {
		return
	}

	if owner := s.taskWorkspaceOwner(dctx, effMachine, cwd, "", false); owner != nil {
		// Refresh waiters whose displayed owner is stale (e.g. a predecessor handed off to owner).
		for _, w := range waiters {
			if w.task.Queue.Workspace.OwnerID != owner.ID || len(w.task.Queue.Blockers) > 0 {
				updated := s.workspaceQueueEntry(dctx, taskWorkspaceWait{
					Machine: effMachine, Path: w.task.Queue.Workspace.Path, OwnerID: owner.ID, OwnerTitle: owner.Title,
				}, nil, w.task.Queue.Retry, w.task.Queue)
				updated.Attempt = w.task.Queue.Attempt // display refresh is not a new refusal attempt
				s.replaceTaskQueue(dctx, w.task, &updated, queueCAS)
			}
		}
		return
	}

	sort.Slice(waiters, func(i, j int) bool {
		a, b := waiters[i], waiters[j]
		if !a.task.Queue.QueuedAt.Equal(b.task.Queue.QueuedAt) {
			return a.task.Queue.QueuedAt.Before(b.task.Queue.QueuedAt)
		}
		if !a.plan.CreatedAt.Equal(b.plan.CreatedAt) {
			return a.plan.CreatedAt.Before(b.plan.CreatedAt)
		}
		if a.plan.ID != b.plan.ID {
			return a.plan.ID < b.plan.ID
		}
		if a.index != b.index {
			return a.index < b.index
		}
		return a.task.TodoID < b.task.TodoID
	})

	for idx, w := range waiters {
		blockers := s.requestBlockers(dctx, w.task)
		if len(blockers) > 0 {
			if w.task.Queue.Workspace.OwnerID != "" || !slices.Equal(w.task.Queue.Blockers, blockers) {
				updated := s.workspaceQueueEntry(dctx, taskWorkspaceWait{
					Machine: effMachine, Path: w.task.Queue.Workspace.Path,
				}, blockers, false, w.task.Queue)
				s.replaceTaskQueue(dctx, w.task, &updated, queueCAS)
			}
			continue
		}
		if !s.taskWorkflow.PreclaimWorkspace(dctx, effMachine, w.task.Queue.Workspace.Path, w.task.TodoID) {
			return // workspace was claimed concurrently
		}
		claimed := *w.task.Queue
		claimed.Claimed = true
		claimed.Blockers = nil
		claimed.NextAt = time.Now().UTC()
		if !s.replaceTaskQueue(dctx, w.task, &claimed, queueCAS) {
			s.releaseWorkspaceClaimsOnly(w.task.TodoID)
			return
		}
		w.task.Queue = &claimed
		s.taskWorkflow.SetWorkspaceDispatching(w.task.TodoID, true)
		s.logf("task %s: workspace %s on %s is free; dequeuing FIFO waiter", w.task.TodoID, w.task.Queue.Workspace.Path, effMachine)
		// Update remaining waiters on the same workspace so their status points to the newly started task.
		for _, rest := range waiters[idx+1:] {
			updated := s.workspaceQueueEntry(dctx, taskWorkspaceWait{
				Machine: effMachine, Path: rest.task.Queue.Workspace.Path, OwnerID: w.task.TodoID, OwnerTitle: w.todo.Title,
			}, nil, rest.task.Queue.Retry, rest.task.Queue)
			updated.Attempt = rest.task.Queue.Attempt
			s.replaceTaskQueue(dctx, rest.task, &updated, queueCAS)
		}
		todoID := w.task.TodoID
		s.startPlanTaskAsync(w.plan.ID, w.plan.Conversation, w.index, w.task, claimed.Retry, func() {
			s.taskWorkflow.SetWorkspaceDispatching(todoID, false)
		})
		return
	}
}

// onTodoWorkspaceReleased handles a to-do that completed, was accepted/cancelled, failed, or was deleted:
//   - clears its own workspace queue entry if it was cancelled/closed before starting,
//   - drains the FIFO workspace queue for every workspace it occupied, and
//   - wakes any workspace-queued task waiting on it as an after prerequisite when maySatisfyAfter is true.
func (s *Service) onTodoWorkspaceReleased(ctx context.Context, before Todo, maySatisfyAfter bool) {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), taskFailTimeout)
	defer cancel()

	// Release any in-memory admission claim held by this task without re-entering drain.
	claimed := s.releaseWorkspaceClaimsOnly(before.ID)

	plans := s.queueCandidatePlans(rctx)
	var hasWorkspaceQueue bool
	for _, p := range plans {
		if p.State != planStarted {
			continue
		}
		for i, pt := range p.Tasks {
			if pt.Queue == nil || pt.Queue.Key != workspaceQueueKey {
				continue
			}
			hasWorkspaceQueue = true
			if pt.TodoID == before.ID {
				s.clearWorkspaceQueueEntry(rctx, p.ID, i, before.ID)
			}
		}
	}
	if !hasWorkspaceQueue {
		return
	}

	seen := map[string]bool{}
	var targets []tasks.WorkspaceTarget
	addTarget := func(machine, cwd string) {
		if strings.TrimSpace(machine) == "" || strings.TrimSpace(cwd) == "" {
			return
		}
		eff := s.effectiveMachine(machine)
		key := eff + "\x00" + s.taskDirKey(rctx, machine)(cwd)
		if seen[key] {
			return
		}
		seen[key] = true
		targets = append(targets, tasks.WorkspaceTarget{Machine: eff, Path: cwd})
	}
	for _, a := range before.Agents {
		if a.ReleasedAt == nil && a.DismissedAt == nil {
			addTarget(a.MachineID, a.Cwd)
		}
	}
	for _, c := range claimed {
		addTarget(c.Machine, c.Path)
	}
	if maySatisfyAfter && before.ID != "" {
		for _, p := range plans {
			if p.State != planStarted {
				continue
			}
			for _, pt := range p.Tasks {
				if pt.Queue == nil || pt.Queue.Key != workspaceQueueKey || pt.Queue.Workspace == nil || pt.TodoID == before.ID {
					continue
				}
				after := cleanIDs(pt.After)
				if td, ok := s.todoNow(pt.TodoID); ok {
					after = cleanIDs(pt.prerequisites(td.After, s.hasRequestGate(td.PartOf)))
				}
				if slices.Contains(after, before.ID) {
					addTarget(pt.Queue.Workspace.Machine, pt.Queue.Workspace.Path)
				}
			}
		}
	}
	for _, target := range targets {
		s.drainWorkspaceQueue(rctx, target.Machine, target.Path)
	}
}

// sweepWorkspaceQueues reconciles all persisted workspace-queued tasks (cleaning up cancelled/ended ones and
// starting ready FIFO waiters after a hub restart).
func (s *Service) sweepWorkspaceQueues(ctx context.Context) {
	seen := map[string]bool{}
	var targets []tasks.WorkspaceTarget
	for _, p := range s.queueCandidatePlans(ctx) {
		if p.State != planStarted {
			continue
		}
		for i, pt := range p.Tasks {
			if pt.Queue == nil || pt.Queue.Key != workspaceQueueKey {
				continue
			}
			if pt.Queue.Workspace == nil {
				s.clearWorkspaceQueueEntry(ctx, p.ID, i, pt.TodoID)
				continue
			}
			eff := s.effectiveMachine(pt.Queue.Workspace.Machine)
			key := eff + "\x00" + s.taskDirKey(ctx, pt.Queue.Workspace.Machine)(pt.Queue.Workspace.Path)
			if seen[key] {
				continue
			}
			seen[key] = true
			targets = append(targets, tasks.WorkspaceTarget{Machine: eff, Path: pt.Queue.Workspace.Path})
		}
	}
	for _, target := range targets {
		s.drainWorkspaceQueue(ctx, target.Machine, target.Path)
	}
}

// drainReleasedWorkspaces drains any workspace queues for keys just released from workspaceClaims.
func (s *Service) drainReleasedWorkspaces(released []tasks.WorkspaceTarget) {
	if len(released) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), taskFailTimeout)
	defer cancel()
	for _, target := range released {
		s.drainWorkspaceQueue(ctx, target.Machine, target.Path)
	}
}
