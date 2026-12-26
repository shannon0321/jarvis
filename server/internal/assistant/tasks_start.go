package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/replylang"
	"github.com/shannon0321/jarvis/server/internal/assistant/tasks"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/assistant/autosupervise"
	"github.com/shannon0321/jarvis/server/internal/assistant/causality"
	"github.com/shannon0321/jarvis/server/internal/assistant/machinedeploy"
	"github.com/shannon0321/jarvis/server/internal/assistant/planwire"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/taskleader"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/taskworkspace"
)

// ---- dispatching a plan ----

type planDispatch struct {
	parent taskParent
	scoped *supervisorPlan
}

// dispatchPlan records p as started, opens or reuses a todo for each task, emits its feed and event updates,
// and starts the agents in the background.
func (s *Service) dispatchPlan(ctx context.Context, p *TaskPlan, options ...planDispatch) (*TaskPlan, error) {
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return nil, err
	}
	var dispatch planDispatch
	if len(options) != 0 {
		dispatch = options[0]
	}
	parent, origin, caller := dispatch.parent, p.Conversation, ""
	if dispatch.scoped != nil {
		origin, caller = dispatch.scoped.origin, dispatch.scoped.caller
	}
	supervisor := func(t PlanTask) string {
		if caller != "" {
			return caller
		}
		return s.planTaskSupervisor(ctx, p.Conversation, t)
	}
	now := time.Now().UTC()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = now
	}
	slots := make([]string, len(p.Tasks))
	supervisors := make([]string, len(p.Tasks))
	for i := range p.Tasks {
		task := &p.Tasks[i]
		task.TerminalTarget, task.TerminalCleanup = taskTerminalTarget{}, ""
		task.TerminalAuthorized = false
		if task.CloseTabOnAccept && (task.ReuseTodo != "" || task.Parent != "") {
			return nil, errors.New("close_tab_on_accept requires a new to-do from this plan")
		}
		if err := task.normalizeMachinePolicy(); err != nil {
			return nil, err
		}
		if err := checkModelID(task.Model); err != nil {
			return nil, err
		}
		params := map[string]any{"speed": task.Speed}
		if _, err := validateStartSpeed(params); err != nil {
			return nil, err
		}
		preview := *task
		checkSpeed := false
		if err := s.applyTaskTier(ctx, &preview); err == nil {
			checkSpeed = proto.FasterSpeed(preview.Speed)
		}
		if checkSpeed {
			if _, err := s.fitPlanTaskSpeed(ctx, task); err != nil {
				return nil, err
			}
		}
		task.Permission = strings.TrimSpace(task.Permission)
		if m, ok := s.machineByName(ctx, task.Machine); ok && task.Role == roleLeader && s.isWorkMachine(m.ID) {
			return nil, fmt.Errorf("task %d: role \"leader\" cannot run on %s: a work-trust computer gives its agents only "+
				"the reporting tools, so it could not supervise workers. Put the task leader on a computer you own", i+1, m.Name)
		}
		if !s.placeTask(ctx, task) {
			return nil, i18n.Err("assistant-tasks.task_no_machine", i18n.Args{"task": task.Title, "machine": strconv.Quote(task.Machine)})
		}
		if task.ReservedTodoID == "" && task.ReuseTodo == "" {
			task.ReservedTodoID = "todo_" + randomHex(8)
		}
		if err := s.resolveTaskWorkspace(ctx, task); err != nil {
			return nil, err
		}
		s.resolveTaskRepo(ctx, task)
		task.RequestGate = s.planRequestGate(*task)
		slots[i] = firstNonEmpty(task.ReuseTodo, task.ReservedTodoID)
		supervisors[i] = supervisor(*task)
	}
	if parent.title != "" || parent.requestedTitle != "" || parent.group != "" {
		s.taskParentMu.Lock()
		defer s.taskParentMu.Unlock()
		// A concurrent plan may already have saved the first standalone task
		// or created the parent since validation.
		var err error
		if parent.group != "" && dispatch.scoped != nil {
			parent, err = s.resolveSupervisorPlanGroup(ctx, dispatch.scoped, parent.grandparent, parent.group)
		} else if parent.group != "" {
			parent, err = s.resolveTaskGroup(ctx, origin, parent.grandparent, parent.group)
		} else if ref := parent.requestedTitle; ref != "" {
			parent, err = s.planParent(ctx, p.Conversation, p.Tasks, &planwire.Parent{Ref: ref})
		} else {
			parent, err = s.refreshTaskParent(ctx, p.Conversation, parent)
		}
		if err != nil {
			return nil, err
		}
		for i := range p.Tasks {
			task := &p.Tasks[i]
			task.PartOf = parent.id
			task.RequestGate = s.planRequestGate(*task, parent)
			supervisors[i] = supervisor(*task)
		}
		if parent.id == "" && parent.requestedTitle != "" {
			p.Tasks[0].DeferredParentTitle = parent.requestedTitle
		}
	}
	order, problems := s.planPieces(ctx, p.Tasks, slots, parent)
	if err := planwire.Rejected(problems); err != nil {
		return nil, err
	}
	if dispatch.scoped != nil {
		if err := dispatch.scoped.recheck(ctx); err != nil {
			return nil, planwire.Rejected([]error{err})
		}
	}
	p.State = planStarted
	if existing, err := s.loadPlan(ctx, p.ID); err == nil && existing != nil {
		if _, err := s.movePlan(ctx, p, existing.State); err != nil {
			return nil, err
		}
	} else if err := s.savePlan(ctx, p); err != nil {
		return nil, err
	}
	defer s.discardEmptyTaskParent(ctx, parent)
	if err := s.createTaskParent(ctx, origin, p.Tasks[0].Project, parent); err != nil {
		return nil, err
	}
	planOwners := map[string]tasks.WorkspaceOwner{}
	planQueuedKeys := map[string]bool{}
	var feedTodos []string
	for _, i := range order {
		t := &p.Tasks[i]
		var (
			todo, before Todo
			err          error
		)
		if t.ReuseTodo != "" {
			// The todo is already there with its own title, notes and task card in the conversation's feed (a Lark topic
			// opened it): the task runs on it, and nothing is made or shown twice.
			todo, err = s.takeTodoForTask(ctx, p.ID, p.Conversation, *t, dispatch.scoped)
			if err != nil {
				t.Error = err.Error()
				continue
			}
			if t.Project != "" && todo.Project != t.Project {
				if moved, err := s.editTodo(ctx, todo.ID, db.TodoEdit{Project: &t.Project}); err != nil {
					s.logf("task %s: project: %v", todo.ID, err)
				} else {
					todo = moved
				}
			}
			before = todo
			todo, err = s.startPieces(ctx, *t, todo)
		} else {
			title := s.taskTitle(ctx, t.Title, t.Prompt)
			row := s.taskTodoRow(ctx, t.ReservedTodoID, title, t.Prompt, origin, p.ID, t.Project)
			row.PartOf, row.After = t.PartOf, t.After
			if t.containerWorkspace() && len(t.Workspace.Container.SelectedRepoIDs) > 0 {
				todo, err = s.createTaskTodoWithRepositories(ctx, row, t.Workspace.Container.SelectedRepoIDs)
			} else {
				todo, err = s.insertTodo(ctx, row)
			}
		}
		if err != nil {
			t.Error = err.Error()
			s.releaseTakenTodo(t.ReuseTodo)
			continue
		}
		if todo.PartOf != "" {
			if dispatch.scoped == nil {
				err = s.reopenTaskParent(ctx, todo.PartOf)
			} else if s.seatOf(todo) != dispatch.scoped.root {
				err = errLeaderScope
			}
			if err != nil {
				if t.ReuseTodo == "" {
					err = s.discardUnstartedSubtask(ctx, todo.ID, err)
				} else if before.PartOf != todo.PartOf || !slices.Equal(before.After, todo.After) {
					edit := db.TodoEdit{PartOf: &before.PartOf}
					if !slices.Equal(before.After, todo.After) {
						edit.After = &before.After
					}
					_, rollback := s.editTodoGuarded(context.WithoutCancel(ctx), todo.ID, edit, func(current Todo) error {
						if current.PartOf != todo.PartOf || !slices.Equal(current.After, todo.After) {
							return db.ErrTodoChanged
						}
						return nil
					})
					err = errors.Join(err, rollback)
				}
				t.Error = err.Error()
				s.releaseTakenTodo(t.ReuseTodo)
				continue
			}
		}
		t.TodoID = todo.ID
		t.StartedAgents = []agents.Ref{}
		t.After = cleanIDs(slices.Concat(t.After, todo.After))
		if t.Workspace != nil && t.Workspace.Mode == workspaceExisting && (!t.WorkspaceInferred || t.Workspace.Queue) && t.WorkspaceResolved != nil {
			effMachine := s.effectiveMachine(t.Machine)
			wsPath := t.WorkspaceResolved.Path
			wsKey := effMachine + "\x00" + s.taskDirKey(ctx, t.Machine)(wsPath)
			owner := s.taskWorkspaceOwner(ctx, t.Machine, wsPath, t.TodoID, false)
			if owner == nil {
				if prev, ok := planOwners[wsKey]; ok {
					cp := prev
					owner = &cp
				}
			}
			if owner != nil && s.shouldQueueExistingWorkspace(ctx, *t, owner) {
				q := s.workspaceQueueEntry(ctx, taskWorkspaceWait{
					Machine: effMachine, Path: wsPath, OwnerID: owner.ID, OwnerTitle: owner.Title,
				}, nil, false, nil)
				t.Queue = &q
				planQueuedKeys[wsKey] = true
			} else if owner == nil && (!t.prerequisiteGated() || len(s.requestBlockers(ctx, *t)) == 0) {
				planOwners[wsKey] = tasks.WorkspaceOwner{ID: todo.ID, Title: todo.Title}
			}
		}
		if t.Queue == nil && t.prerequisiteGated() {
			t.Queue = s.prerequisiteQueue(ctx, *t, s.requestBlockers(ctx, *t))
		}
		s.briefStarted(ctx, p, t, todo) // what was asked, kept from now on (task_brief_plan.go)
		s.supersedeOnStart(ctx, p.Conversation, *t, todo)
		// Its stage kind: general until a change of it shows up (task_stage_kind.go).
		s.restage(ctx, todo.ID, nil)
		// The planning lead owns its task from the first dispatch; main owns its own plans. A task leader's worker
		// keeps its leader Agent through supervisors[i].
		if sup := supervisors[i]; sup != "" {
			if t.Parent == "" && t.ReuseTodo == "" && sup != p.Conversation && !s.isLeaderRef(sup) {
				s.taskCard(ctx, sup, todo.ID, "")
			}
			if err := s.supervisePlanTask(ctx, todo.ID, sup, t, dispatch.scoped); err != nil {
				s.failPlanSupervision(ctx, todo, t, err)
				continue
			}
		}
		if t.Parent != "" || t.ReuseTodo != "" {
			continue
		}
		feedTodos = append(feedTodos, todo.ID)
	}
	if err := s.linkPlanRelated(ctx, p.Tasks); err != nil {
		for i := range p.Tasks {
			t := &p.Tasks[i]
			if t.TodoID != "" && t.Error == "" && len(t.RelatedTo) > 0 {
				t.Error = err.Error()
				if t.ReuseTodo == "" {
					_ = s.failTodo(ctx, t.TodoID, t.Error)
				}
				s.releaseTakenTodo(t.ReuseTodo)
			}
		}
	}
	if saved, err := s.movePlan(ctx, p, planStarted); err != nil || !saved { // keep the todo ids
		if err == nil {
			err = errors.New("plan is no longer started")
		}
		s.logf("plan %s: %v", p.ID, err)
		if slices.ContainsFunc(p.Tasks, func(task PlanTask) bool { return task.prerequisiteGated() }) {
			for _, task := range p.Tasks {
				s.releaseTakenTodo(firstNonEmpty(task.ReuseTodo, task.TodoID))
			}
			return nil, err
		}
	}
	if _, err := s.appendFeed(ctx, p.Conversation, feedPlan, p.ID, map[string]any{"plan": s.planWithSpace(ctx, p)}); err != nil {
		s.logf("task plan %s: feed: %v", p.ID, err)
	}
	for _, id := range feedTodos {
		if _, err := s.appendFeed(ctx, p.Conversation, feedTask, id, nil); err != nil {
			s.logf("task %s: feed: %v", id, err)
		}
	}
	s.event(ctx, map[string]any{"type": "task_plan", "plan": s.planWithSpace(ctx, p)})
	if dispatch.scoped == nil {
		s.seatPlan(ctx, p) // scoped dispatch already has a seat and cannot start another supervisor
	}
	// Pre-claim workspaces that have a later queued sibling in this same plan so deterministic FIFO order holds
	// before goroutines reach admitTaskWorkspace.
	for i := range p.Tasks {
		task := p.Tasks[i]
		if task.TodoID == "" || task.Error != "" || task.Queue != nil || task.Workspace == nil ||
			task.Workspace.Mode != workspaceExisting || (task.WorkspaceInferred && !task.Workspace.Queue) || task.WorkspaceResolved == nil {
			continue
		}
		effMachine := s.effectiveMachine(task.Machine)
		wsKey := effMachine + "\x00" + s.taskDirKey(ctx, task.Machine)(task.WorkspaceResolved.Path)
		if planQueuedKeys[wsKey] {
			s.taskWorkflow.PreclaimWorkspace(ctx, effMachine, task.WorkspaceResolved.Path, task.TodoID)
		}
	}
	var queuedRecheck []tasks.WorkspaceTarget
	for i := range p.Tasks {
		if task := p.Tasks[i]; task.TodoID != "" && task.Error == "" {
			if task.Queue != nil && task.Queue.Key == workspaceQueueKey && task.Queue.Workspace != nil {
				s.releaseTakenTodo(task.ReuseTodo)
				queuedRecheck = append(queuedRecheck, tasks.WorkspaceTarget{Machine: task.Queue.Workspace.Machine, Path: task.Queue.Workspace.Path})
				continue
			}
			s.startPlanTaskAsync(p.ID, p.Conversation, i, task, false, func() {
				s.releaseTakenTodo(task.ReuseTodo) // linked or failed: the todo is no longer in the gap
			})
		}
	}
	for _, target := range queuedRecheck {
		s.drainWorkspaceQueue(ctx, target.Machine, target.Path)
	}
	return p, nil
}

// seatPlan has the tasks of plan p supervised by whom they are to be (seatTask), once all of them are there.
func (s *Service) seatPlan(ctx context.Context, p *TaskPlan) {
	seats, asked := map[string]Todo{}, map[string]bool{}
	for _, t := range p.Tasks {
		if todo, ok := s.todoNow(t.TodoID); ok && t.Error == "" && t.Parent == "" {
			seat := cmp.Or(todo.PartOf, todo.ID)
			seats[seat], asked[seat] = todo, asked[seat] || t.AutoSupervisor && s.seatOf(todo) == ""
		}
	}
	for seat, todo := range seats {
		s.seatTask(ctx, todo, asked[seat], p.Conversation)
	}
}

// seatTask has new task t of conversation self supervised by whom it is to be. asked (supervisor: true) chooses a
// supervisor Agent for the request t is a part of, which its parts share, else for t.
func (s *Service) seatTask(ctx context.Context, t Todo, asked bool, self string) {
	seat := cmp.Or(t.PartOf, t.ID)
	if !asked {
		s.reseat(ctx, s.rootOf(t), self)
	} else if err := s.chooseSupervisor(ctx, seat, taskleader.ByAgent, self); err != nil {
		s.logf("task %s: a supervisor Agent: %v", seat, err) // its conversation supervises it
	}
}

// failPlanSupervision closes a prepared card whose required ledger could not be stored. Keeping TodoID preserves the
// visible failed-start link; Error keeps the async dispatcher from starting an unsupervised Agent.
func (s *Service) failPlanSupervision(ctx context.Context, todo Todo, t *PlanTask, cause error) {
	reason := clip(oneLine(fmt.Sprintf("record supervision: %v", cause)), 200)
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), taskFailTimeout)
	defer cancel()
	if !errors.Is(cause, errLeaderScope) {
		if err := s.failTodo(fctx, todo.ID, reason); err != nil {
			s.logf("task %s: fail after supervision error: %v", todo.ID, err)
		}
	}
	t.Error = reason
	// No async start body will run, so release every claim that body would have released.
	s.releaseTakenTodo(t.ReuseTodo)
	s.releaseTaskWorkspace(todo.ID)
	if t.admissionRelease != nil {
		t.admissionRelease()
		t.admissionRelease = nil
	}
}

// supervisePlanTask records the supervision of a task the plan started: its supervisor, done_when and estimate.
func (s *Service) supervisePlanTask(ctx context.Context, id, supervisor string, t *PlanTask, scoped *supervisorPlan) error {
	checkAt, err := supervision.PlanCheckAt(t.CheckIn, time.Now())
	if err != nil {
		return err
	}
	var guard func(Todo) bool
	if scoped != nil {
		guard = func(todo Todo) bool { return s.supervisorMayWrite(todo, scoped.root, scoped.caller) }
	}
	_, updated, err := s.updateSupervisionGuarded(ctx, id, guard, func(v *Supervision) bool {
		if v.Assigned() {
			supervisor = v.Supervisor // a transfer that won before this write stays authoritative
		} else if scoped != nil {
			v.Supervise(scoped.caller, autosupervise.Auto, scoped.conversation)
		}
		if scoped != nil && t.ReuseTodo != "" {
			resetSupervisionRound(v)
		}
		v.OnDone = t.OnDone
		v.NextCheckAt, v.CheckNote = &checkAt, ""
		v.Supervisor, v.DoneWhen, v.ExpectMinutes = supervisor, cleanDoneWhen(t.DoneWhen), t.ExpectMinutes
		if v.SupervisorSource == "" && s.supervisionOwner(ctx, supervisor, true) {
			v.SupervisorSource = "plan"
		}
		v.Control.Readonly, v.Control.Liveness = false, nil
		v.AutoSupervisor = t.AutoSupervisor
		return true
	})
	if err == nil && !updated && scoped != nil {
		return errLeaderScope
	}
	if err != nil {
		s.logf("task %s: supervision: %v", id, err)
	}
	return err
}

// notReusable is the refusal of a todo_id: it says why, so the assistant can plan again without it.
func notReusable(id, why string) error {
	return fmt.Errorf("todo_id %s cannot be used: %s (leave todo_id out and the task gets a todo of its own)", id, why)
}

func (s *Service) taskTodoForConversation(ctx context.Context, conversation, id string, scope ...*supervisorPlan) (Todo, error) {
	t, ok := s.todoNow(id)
	switch {
	case !ok:
		return Todo{}, notReusable(id, "there is no such todo")
	case len(scope) > 0 && scope[0] != nil:
		scoped := scope[0]
		machine, session, _ := parseLeaderRef(scoped.caller)
		root, lead, active := s.leaderTask(ctx, machine, session)
		if !active || root.ID != scoped.root || !s.leaderSubtree(ctx, root, lead)[id] || !s.supervisorMayWrite(t, root.ID, scoped.caller) {
			return Todo{}, notReusable(id, "it is outside your supervised tree")
		}
	case s.isMain(ctx, conversation) && (supervisesMembers(t) || s.agentSupervised(t)):
	case conversation == "" || t.Origin != conversation && (t.Supervision == nil || t.Supervision.Supervisor != conversation):
		return Todo{}, notReusable(id, "it was not opened from this conversation, nor is it supervised by it")
	}
	return t, nil
}

type todoReuse struct {
	stopped     []TodoAgent
	unconfirmed bool
}

// reusableTodo checks that the conversation owns or supervises the open to-do, and that no agent,
// queued launch, start remedy or retry is working on it. A claimed launch that has settled without
// confirmation can be replaced by an explicit plan. Stopped or archived links can be released at
// takeover. Missing observations and unreachable computers do not prove a linked agent stopped.
// taking is set when this caller already holds the plan and start claims.
func (s *Service) reusableTodo(ctx context.Context, conversation, id, role string, taking bool, scope ...*supervisorPlan) (todoReuse, error) {
	t, err := s.taskTodoForConversation(ctx, conversation, id, scope...)
	if err != nil {
		return todoReuse{}, err
	}
	if t.ClosedForGood() {
		return todoReuse{}, notReusable(id, "it is already done")
	}
	var reuse todoReuse
	if queue := s.requestStartQueue(ctx, t); queue != nil {
		if s.tasks.launches.State(id, nil, true, queue) != assistantwire.TodoLaunchUnconfirmed {
			return todoReuse{}, notReusable(id, "an approved start for this request piece is already waiting or starting")
		}
		if until := queue.ClaimedAt.Add(nodeStartBudget); time.Now().Before(until) {
			return todoReuse{}, notReusable(id, "its last launch is not confirmed and the computer may still be starting that Agent: plan it again after "+
				until.In(s.location(ctx)).Format("15:04:05")+" if no Agent has appeared")
		}
		reuse.unconfirmed = true
	}
	if taking {
		// A launch can link its Agent and clear its claim while this caller reads the queue.
		t, err = s.taskTodoForConversation(ctx, conversation, id, scope...)
		if err != nil {
			return todoReuse{}, err
		}
		if t.ClosedForGood() {
			return todoReuse{}, notReusable(id, "it is already done")
		}
	}
	if s.workspaceQueuePending(ctx, t) {
		return todoReuse{}, notReusable(id, "a start for this to-do is already queued for its workspace")
	}
	if s.startRemedying(ctx, t) {
		return todoReuse{}, notReusable(id, "its start has a pending repair: wait for the start result")
	}
	for _, a := range t.Agents {
		if a.ReleasedAt != nil || a.DismissedAt != nil || a.Source == sourceLeader && role != roleLeader {
			continue
		}
		if !s.todoAgentStopped(ctx, a) {
			return todoReuse{}, notReusable(id, "an agent is already working on it: send it what is new with agent_send")
		}
		reuse.stopped = append(reuse.stopped, a)
	}
	if !taking {
		busy, starting := s.taskWorkflow.StartStatus(id)
		if busy {
			return todoReuse{}, notReusable(id, "another plan is starting an agent on it")
		}
		if starting {
			return todoReuse{}, notReusable(id, errStartingAgain)
		}
	}
	return reuse, nil
}

// errStartingAgain is why a to-do whose agent is starting again (tasksState.retrying) is not taken by a plan.
const errStartingAgain = "its agent is starting again already (a Retry, or a new agent on it): wait for how that start ends"

// startRemedying checks the saved repair of a supervised task. If the repair kept no tab and the task is no
// longer a failed start, the start claim already covers any retry still in flight.
func (s *Service) startRemedying(ctx context.Context, t Todo) bool {
	if t.Supervision == nil {
		return false
	}
	p, i, err := s.currentPlanAssignment(ctx, t)
	if err != nil {
		return false
	}
	r := p.Tasks[i].Start
	return r != nil && r.State == remedying && (!r.Until.IsZero() || t.FailedStart())
}

// todoAgentStopped: nothing runs agent a now, so a new agent may take over its to-do: its session is listed stopped
// (switchStopped) or archived, or its computer is gone from the hub. Not listed at all, or the computer not reached,
// is not known to be stopped.
func (s *Service) todoAgentStopped(ctx context.Context, a TodoAgent) bool {
	list, err := s.sessions(ctx, a.MachineID)
	if errors.Is(err, ErrNoDevice) {
		return true
	}
	if err != nil {
		return false
	}
	for _, c := range list {
		if c.SessionID == a.SessionID {
			return c.Archived || notRunning(c)
		}
	}
	return false
}

// takeTodoForTask is the todo a started plan's task runs on (PlanTask.ReuseTodo), checked again now (it may have been
// closed or taken since the plan was made) and held until the task's agent is linked (releaseTakenTodo). The hold is
// also the to-do's one start on its way (claimTaskStart, which a Retry takes too), so a Retry of a failed
// start and a plan taking it over never both start an agent on it, whichever comes first (#10365). The stopped agents
// still linked to it are let go first: the new agent is the one working on it, in a new round of the to-do's
// supervision (startSupervisionRound).
func (s *Service) takeTodoForTask(ctx context.Context, planID, conversation string, task PlanTask, scope ...*supervisorPlan) (Todo, error) {
	id := task.ReuseTodo
	claimed, busy := s.taskWorkflow.ClaimBinding(id)
	if busy {
		return Todo{}, notReusable(id, "another plan is starting an agent on it")
	}
	if !claimed {
		return Todo{}, notReusable(id, errStartingAgain)
	}
	reuse, err := s.reusableTodo(ctx, conversation, id, task.Role, true, scope...)
	if err != nil {
		s.releaseTakenTodo(id)
		return Todo{}, err
	}
	// TodoID is the execution binding; ReuseTodo preserves each historical plan's intended target.
	// Retire old bindings while this takeover holds the to-do, before the new agent can ask for approval. Main-chat
	// handoffs move the to-do, not its plans, so the old current binding can belong to any earlier conversation.
	// Creation order is not start order, and a later retry can change an old plan's UpdatedAt.
	plans, err := s.planExecutionHistory(ctx)
	if err != nil {
		s.releaseTakenTodo(id)
		return Todo{}, err
	}
	for _, p := range plans {
		if p.ID == planID {
			continue
		}
		for i, task := range p.Tasks {
			if task.TodoID == id {
				if err := s.patchPlanTask(ctx, p.ID, i, func(t *PlanTask) { t.TodoID = "" }); err != nil {
					s.releaseTakenTodo(id)
					return Todo{}, err
				}
			}
		}
	}
	if err := s.releaseStoppedAgents(ctx, id, reuse.stopped); err != nil {
		s.releaseTakenTodo(id)
		return Todo{}, err
	}
	if cur, ok := s.todoNow(id); ok && cur.FailedStart() {
		// A failed start taken up through todo_id is open again, its error cleared, as a Retry reopens it: the new
		// agent works on it, and it is not counted closed meanwhile (#10365). Another assistant sharing the store
		// that reopened it first is starting it again itself: not a second agent.
		_, reopened, err := s.reopenFailedTodo(ctx, id)
		if err == nil && !reopened {
			err = notReusable(id, errStartingAgain)
		}
		if err != nil {
			s.releaseTakenTodo(id)
			return Todo{}, err
		}
	}
	// The new Agent's work is a new round of its supervision: an earlier round's acceptance is history now (#11553).
	if len(scope) == 0 || scope[0] == nil {
		s.startSupervisionRound(ctx, id)
	}
	t, _ := s.todoNow(id)
	return formatTodo(t), nil
}

// todoAgentReleaser is the store's letting go of one agent link (released_at only); a store without it keeps that in
// memory only.
type todoAgentReleaser interface {
	ReleaseTodoAgent(ctx context.Context, todoID, machineID, sessionID string, at time.Time) error
}

var _ todoAgentReleaser = (*db.DB)(nil)

// releaseStoppedAgents lets go of the stopped agents still linked to todo id (reusableTodo), so the agent taking it
// over is the one the to-do and its follow-up see. They stay in its history.
func (s *Service) releaseStoppedAgents(ctx context.Context, id string, stopped []TodoAgent) error {
	if len(stopped) == 0 {
		return nil
	}
	now := time.Now().UTC()
	finishTodoWrite := s.todos.BeginWrite()
	if st, ok := s.todoDB().(todoAgentReleaser); ok {
		for _, a := range stopped {
			if err := st.ReleaseTodoAgent(ctx, id, a.MachineID, a.SessionID, now); err != nil {
				finishTodoWrite()
				return err
			}
		}
	}
	todoEdit := s.todos.Edit()
	if t, ok := todoEdit.Find(id); ok {
		for _, a := range stopped {
			for i := range t.Agents {
				if t.Agents[i].MachineID == a.MachineID && t.Agents[i].SessionID == a.SessionID && t.Agents[i].ReleasedAt == nil {
					t.Agents[i].ReleasedAt = &now
				}
			}
			if key := [2]string{a.MachineID, a.SessionID}; todoEdit.ActiveOwner(key) == id {
				todoEdit.DeactivateAgent(key)
			}
		}
		t.UpdatedAt = now
	}
	todoEdit.Close()
	finishTodoWrite()
	s.logf("task %s: let go of %d stopped agent(s) for the agent taking it over", id, len(stopped))
	s.leaderLinksChanged(ctx, slices.ContainsFunc(stopped, func(a TodoAgent) bool { return a.Source == sourceLeader }))
	s.todosChanged(ctx)
	if t, ok := s.todoNow(id); ok {
		s.settleMemberSignals(ctx, t) // what waits about an Agent that left goes with it
	}
	for _, a := range stopped {
		s.drainWorkspaceQueue(ctx, a.MachineID, a.Cwd)
	}
	return nil
}

// releaseTakenTodo lets go of a todo takeTodoForTask held, and ends the start it claimed with it; id "" is nothing.
func (s *Service) releaseTakenTodo(id string) {
	s.taskWorkflow.ReleaseBinding(id)
}

// taskStartTimeout bounds one start of a task's agent: a busy machine's shell can take minutes to run claude
// (node's claudeStartWait, #1396).
var taskStartTimeout = 5 * time.Minute

// taskFailTimeout bounds recording a failed start (the todo, the plan, the receipt), after the start's own time.
const taskFailTimeout = 30 * time.Second

// startPlanTaskAsync reserves the start before launching its goroutine: the request may return before the
// goroutine is scheduled, and the manager must not see that gap as idle. Keep the reservation through cleanup.
func (s *Service) startPlanTaskAsync(planID, conversation string, i int, t PlanTask, retry bool, after func()) {
	s.taskStarting.Add(1)
	go func() {
		defer s.taskStarting.Add(-1)
		if after != nil {
			defer after()
		}
		s.runPlanTaskStart(planID, conversation, i, t, retry)
	}()
}

// runPlanTaskStart is the shared start body; its caller owns the idle reservation through every return path.
func (s *Service) runPlanTaskStart(planID, conversation string, i int, t PlanTask, retry bool) {
	began := time.Now()
	t.planID, t.planIndex = planID, i
	prerequisites := t.prerequisiteGated()
	if todo, ok := s.todoNow(t.TodoID); ok {
		prerequisites = prerequisites || len(todo.After) != 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), taskStartTimeout)
	defer cancel()
	push := func() {}
	if prerequisites {
		// Register before committing a queue claim so an explicit plan cannot see it as settled mid-launch.
		done := s.tasks.launches.Track(t.TodoID)
		defer func() { done(); push() }()
	}
	if prerequisites && t.Queue != nil && !t.Queue.Claimed {
		queued := t.Queue
		if !s.claimRequestStart(ctx, &t) {
			return
		}
		if queueExpired(queued, time.Now()) {
			task := &TaskPlan{ID: planID, Conversation: conversation}
			s.failQueuedStart(ctx, task, i, t, queued)
			return
		}
	} else if t.RequestGate == "" && s.planRequestGate(t) != "" {
		s.logf("task %s: prerequisites changed before dispatch; make a new plan", t.TodoID)
		return
	}
	if prerequisites {
		// Only a launch that goes ahead shows on the to-do. The queue loop comes by every minute for one still waiting.
		push = s.todosPushSoon
		push()
	}
	defer s.releaseTaskWorkspace(t.TodoID)
	// The admission claim (if the gate took one) is released when this start body ends either way: on success the
	// agent is linked into the todo by then so the ledger's direction count carries it, and on failure nothing runs.
	defer func() {
		if t.admissionRelease != nil {
			t.admissionRelease()
			t.admissionRelease = nil
		}
	}()
	placed, placedWhy, placedPermission := t.Machine, t.Why, t.Permission
	t.Permission = strings.TrimSpace(t.Permission)
	ctx, recovered, start := s.taskWorkflow.StartWithRetry(ctx, planLaunchAttempt{s: s, task: &t, retry: retry}, t.TodoID, taskStartTimeout, s.taskStartRetry())
	if recovered != nil {
		defer recovered()
	}
	mid, sid, err := start.Machine, start.Session, start.Err
	var lost startLinkLost
	var quota *gatewayQuotaWaitError
	var wsWait *tasks.WorkspaceBusy
	if errors.As(err, &quota) {
		if saveErr := s.persistGatewayWait(ctx, t, quota.queue); saveErr != nil {
			s.logf("task %s: save gateway quota wait: %v", t.TodoID, saveErr)
			err = i18n.Err("assistant-tasks.gateway_quota_unsaved")
		} else {
			return
		}
	}
	if errors.Is(err, errGatewayTaskHandled) {
		s.replaceTaskQueue(ctx, t, nil, queueCAS)
		return
	}
	var quotaState *gatewayQueueStateError
	if errors.As(err, &quotaState) {
		s.logf("task %s: queued launch eligibility unconfirmed: %v", t.TodoID, quotaState)
		return
	}
	t.noteWhy(machinedeploy.AtStart(s.physicalDevices(), mid, sid, t.startedAgent, s.lang(ctx)))
	if t.Machine != placed || t.Why != placedWhy || t.Permission != placedPermission { // workspace admission already persisted the actual checkout
		s.updatePlanTask(ctx, planID, i, t)
	}
	launched := err == nil
	if launched {
		// The start's own context can be spent already: an unanswered start whose session was just reconciled
		// (#6540) reaches here after taskStartTimeout, and a database write on that context fails at once, which
		// would fail the task although its agent is running. The link gets its own time, like the bookkeeping below.
		linkCtx, linkCancel := context.WithTimeout(context.WithoutCancel(ctx), taskFailTimeout)
		if t.TerminalTarget.Machine != "" {
			if saveErr := s.patchPlanTask(linkCtx, planID, i, func(pt *PlanTask) {
				if pt.TodoID == t.TodoID && pt.CloseTabOnAccept && pt.TerminalCleanup == "" && pt.TerminalTarget.Machine == "" {
					pt.TerminalTarget = t.TerminalTarget
				}
			}); saveErr != nil {
				s.logf("task %s: record terminal identity: %v", t.TodoID, saveErr)
			}
		}
		err = s.linkPlanAgent(linkCtx, t, mid, sid, false)
		if err == nil {
			s.recordPlanAgent(linkCtx, planID, i, t.TodoID, mid, sid)
			s.deliverTaskFirstInput(causality.WithContext(linkCtx, t.Causal), t.TodoID, mid, sid, t.preparedSession)
		}
		linkCancel()
		if errors.Is(err, db.ErrTodoCompleted) {
			// The user tapped "Done" while the agent was starting (a busy machine takes minutes, #1396). The task stays
			// done and its agent stays in it: nothing reads failed, and the close loop still finds the agent to retire.
			retryCtx, retryCancel := context.WithTimeout(context.WithoutCancel(ctx), taskFailTimeout)
			err = s.linkPlanAgent(retryCtx, t, mid, sid, true)
			retryCancel()
			if err != nil {
				s.logf("task %s: link to the finished task: %v", t.TodoID, err)
			}
		}
	}
	if err == nil {
		if t.Queue != nil { // a queued retry made it through the gate and linked: its waiting record is done
			s.clearAdmissionQueue(context.WithoutCancel(ctx), planID, i, t.TodoID)
			s.armStartedCheck(context.WithoutCancel(ctx), t, time.Now()) // its supervision runs from this start
		}
		s.remedyStarted(context.WithoutCancel(ctx), planID, conversation, i, t)
		if launched && len(t.Workers) > 0 {
			s.startPlanWorkersAsync(planID, conversation, i, t, mid, sid)
		}
		return
	}
	var blocked *requestBlocked
	if errors.As(err, &blocked) {
		s.requeueRequestStart(ctx, t, blocked.ids)
		return
	}
	if t.startWithoutReplay() {
		var remote *rpc.Error
		if launched || startResultUnknown(err) || errors.As(err, &lost) || nodeMayHaveTaken(err) ||
			errors.As(err, &remote) && remote.Code == "identity_conflict" {
			s.logf("task %s: queued launch unconfirmed, not replaying: %v", t.TodoID, err)
			return
		}
	}
	if errors.As(err, &wsWait) {
		s.queueWorkspaceBusy(planID, i, t, wsWait, retry)
		return
	}
	// An admission-gate refusal means the machine or direction is briefly full, not that the start failed: park the
	// task in the admission queue (no failTodo, no failure receipt) and let the queue loop retry it (task_queue.go).
	if isAdmissionDenied(err) {
		s.queueAdmissionRefusal(planID, i, t, err, retry)
		return
	}
	s.logf("task %s: start: %v", t.TodoID, err)
	// The start may have used up ctx (a busy machine's shell taking all of taskStartTimeout): recording the failure
	// on it failed too, and the task stayed "starting" with no agent for ever (#4510). The bookkeeping gets its own time.
	ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), taskFailTimeout)
	defer cancel()
	limit := 200
	if code, _ := codedStartRefusal(err); code != "" {
		limit = proto.CodedStartErrorMax // the hub's sentence, whose remedy comes last (#1642): kept whole
	}
	reason := clip(oneLine(s.startFailureText(ctx, t.Machine, err)), limit)
	if t.Queue != nil {
		// A queued start got past the gate and failed otherwise: its wait is over, and its card reads what happened
		// next rather than "waiting" until the queue's bounds run out (#8092).
		s.clearAdmissionQueue(ctx, planID, i, t.TodoID)
	}
	code, args := codedStartRefusal(err)
	// The launcher this start ran, when the refusal does not name it: a tier, a start-defaults policy or the agent.new
	// binding may have chosen it, which the plan does not keep, and a retry on another launcher starts from it
	// (ranLauncher, #10365).
	if args["launcher"] == "" {
		if args == nil {
			args = map[string]string{}
		}
		args["launcher"] = s.startLauncher(ctx, t.Launcher)
	}
	// A retry recorded under the former Assistant repair flow still needs a terminal remedy state and receipt.
	remedied := t.Start != nil && t.Start.State == remedying
	// Its launcher's failure on that computer: the others there it may start with, for the card and the supervisor
	// (start_retry_launcher.go, #10365). Only suggested: nothing starts on them unless someone asks.
	var retryWith []string
	if m, ok := s.machineByName(ctx, t.Machine); ok {
		failed := t
		failed.ErrorCode, failed.ErrorArgs = code, args
		retryWith = s.retryLaunchers(ctx, m, failed, err)
	}
	if failed, ferr := s.failTodoIf(ctx, t.TodoID, reason, func(cur Todo) bool { return !startedSince(cur, began) }); ferr != nil {
		s.logf("task %s: fail: %v", t.TodoID, ferr)
	} else if !failed {
		return
	}
	if perr := s.patchPlanTask(ctx, planID, i, func(pt *PlanTask) {
		pt.Error = err.Error()
		var problem *taskworkspace.Problem
		if errors.As(err, &problem) {
			pt.WorkspaceError = problem
		} else if t.backendWorkspace() && t.backendRequest != nil {
			pt.WorkspaceError = taskworkspace.Failure("engine_start_failed", "start", t.backendRequest.OperationID, "", t.Cwd)
		}
		pt.ErrorCode, pt.ErrorArgs, pt.RetryWith = code, args, retryWith
		if remedied && pt.Start != nil {
			pt.Start.State, pt.Start.Pane, pt.Start.At = remedyFailed, "", time.Now().UTC()
		}
	}); perr != nil {
		s.logf("plan %s: task %d's start error: %v", planID, i, perr)
	}
	s.tasks.mu.Lock()
	s.tasks.receipted[t.TodoID] = time.Now()
	s.tasks.mu.Unlock()
	if remedied {
		s.remedyStep(ctx, conversation, t.TodoID, startRemedyBody{Action: "gave_up", By: "hub", Attempt: t.Start.Attempt, Reason: reason})
	}
	if retry && !remedied {
		return
	}
	_, _ = s.appendFeed(ctx, conversation, feedReceipt, t.TodoID, receiptBody{Title: t.Title, State: "failed",
		Summary: i18n.T(s.lang(ctx), "assistant-tasks.failed_start", i18n.Args{"reason": reason})})
	if todo, ok, err := s.todo(ctx, t.TodoID); err == nil && ok {
		s.taskStartFailed(ctx, todo, t.Machine, t.Start, reason)
		s.taskReport(todo, reportFailed, t.Machine, [2]string{}, reason, nil)
	}
}

func (s *Service) recordPlanAgent(ctx context.Context, planID string, index int, todo, machine, session string) {
	agent := agents.Ref{Machine: machine, Session: session}
	if err := s.patchPlanTask(ctx, planID, index, func(task *PlanTask) {
		if task.TodoID == todo && !slices.Contains(task.StartedAgents, agent) {
			task.StartedAgents = append(slices.Clone(task.StartedAgents), agent)
		}
	}); err != nil {
		s.logf("task %s: record dispatch target: %v", todo, err)
	}
}

// startPlanWorkersAsync runs startPlanWorkers for task t, whose own Agent mid/sid was just linked; the manager counts the
// starts as under way until they end.
func (s *Service) startPlanWorkersAsync(planID, conversation string, index int, t PlanTask, mid, sid string) {
	s.taskStarting.Add(1)
	go func() {
		defer s.taskStarting.Add(-1)
		s.startPlanWorkers(planID, conversation, index, t, mid, sid)
	}()
}

// startPlanWorkers puts a task several Agents share to work. Its own Agent (mid/sid) is its first worker and answers for
// that part; each other worker starts on the to-do as a member with its part (startPlanWorker). A worker that is or was on
// the to-do already (a retried or continued start of the task) is not started again. The to-do keeps its one
// supervisor, which supervises them all as its members.
func (s *Service) startPlanWorkers(planID, conversation string, index int, t PlanTask, mid, sid string) {
	ctx, cancel := context.WithTimeout(context.Background(), taskFailTimeout)
	if err := s.setAssignment(ctx, t.TodoID, mid, sid, memberAssignment(t.Workers[0], time.Now().UTC())); err != nil {
		s.logf("task %s: worker %q: %v", t.TodoID, t.Workers[0].Title, err)
	}
	cancel()
	todo, ok := s.todoNow(t.TodoID)
	if !ok || !todo.InPlay() {
		return
	}
	had := map[string]bool{}
	for _, a := range todo.Agents {
		if a.Assignment != nil {
			had[a.Assignment.Title] = true
		}
	}
	var wg sync.WaitGroup
	for _, w := range t.Workers[1:] {
		if had[w.Title] {
			continue
		}
		wg.Go(func() { s.startPlanWorker(planID, conversation, index, t, w) })
	}
	wg.Wait()
}

// startPlanWorker starts worker w of task t on its to-do and links it as a member with its part. One that does not start
// is said on the to-do's card in the conversation that planned it, whose supervisor can send another Agent
// (agent_send with task.todo_id); the task's other Agents go on.
func (s *Service) startPlanWorker(planID, conversation string, index int, t PlanTask, w planwire.Worker) {
	ctx, cancel := context.WithTimeout(context.Background(), taskStartTimeout)
	defer cancel()
	d := planWorkerTask(t, w)
	var mid, sid string
	err := fmt.Errorf("unknown machine %q", d.Machine)
	if s.placeTask(ctx, &d) {
		mid, sid, err = s.startTaskAgent(ctx, &d, false)
	}
	if d.admissionRelease != nil {
		defer d.admissionRelease()
	}
	lctx, lcancel := context.WithTimeout(context.WithoutCancel(ctx), taskFailTimeout)
	defer lcancel()
	if err == nil {
		s.roles.Reserve(s.canonical(mid), sid, d.AssignedRole)
		if err = s.linkTodoAgentWithSource(db.WithAssignedRole(lctx, d.AssignedRole), d.TodoID, mid, sid, w.Title, d.Cwd, d.startedAgent, "", "manual", ""); err != nil {
			go s.stopCancelledAgent(context.WithoutCancel(ctx), d.TodoID, mid, sid) // started, but the to-do closed meanwhile
		} else {
			if err := s.setAssignment(lctx, d.TodoID, mid, sid, memberAssignment(w, time.Now().UTC())); err != nil {
				s.logf("task %s: worker %q: %v", d.TodoID, w.Title, err)
			}
			s.recordPlanAgent(lctx, planID, index, d.TodoID, mid, sid)
			s.deliverTaskFirstInput(causality.WithContext(lctx, d.Causal), d.TodoID, mid, sid, d.preparedSession)
			return
		}
	}
	s.logf("task %s: worker %q: start: %v", d.TodoID, w.Title, err)
	note := i18n.T(s.lang(lctx), "assistant-tasks.worker_start_failed",
		i18n.Args{"role": w.Title, "reason": clip(oneLine(s.startFailureText(lctx, d.Machine, err)), 200)})
	if _, ferr := s.appendFeed(lctx, conversation, feedRouted, d.TodoID, map[string]string{"text": note, "from": routedFromAssistant}); ferr != nil {
		s.logf("task %s: worker feed: %v", d.TodoID, ferr)
	}
}

var (
	errTaskNotRetryable = i18n.Err("assistant-tasks.not_retryable")
	errTaskNotInPlan    = tasks.ErrTaskNotInPlan
	errMachineOffline   = errors.New("machine offline") // matched with errors.Is; the text is machineOffline's
)

// machineOffline is errMachineOffline for machine name, said in the request's language.
func machineOffline(name string) error {
	return offlineError{i18n.Err("assistant-tasks.machine_offline", i18n.Args{"name": name})}
}

type offlineError struct{ msg error }

func (e offlineError) Error() string        { return e.msg.Error() }
func (e offlineError) Unwrap() error        { return e.msg }
func (e offlineError) Is(target error) bool { return target == errMachineOffline }

var errTaskPlanHistory = errors.New("task plan execution history is unavailable")

type planExecutionHistoryStore interface {
	TaskPlansMadeSince(ctx context.Context, since time.Time) ([]db.TaskPlanRow, error)
}

// planExecutionHistory lists every started or dismissed plan across conversations. Main-chat handoffs move open
// to-dos without moving their plans, so no single Origin/Supervisor/historical conversation is a complete search scope.
func (s *Service) planExecutionHistory(ctx context.Context) ([]*TaskPlan, error) {
	if st := s.store(); st != nil {
		history, ok := st.(planExecutionHistoryStore)
		if !ok {
			return nil, errTaskPlanHistory
		}
		rows, err := history.TaskPlansMadeSince(ctx, time.Time{})
		if err != nil {
			return nil, err
		}
		plans := make([]*TaskPlan, 0, len(rows))
		for _, row := range rows {
			plans = append(plans, planFromRow(row))
		}
		return plans, nil
	}
	s.tasks.mu.Lock()
	defer s.tasks.mu.Unlock()
	return s.tasks.plans.ExecutionHistory(), nil
}

// planHistoryOnce is planExecutionHistory read at most once, when first asked: one sweep over the open tasks
// (remedyWatch) shares it, as it lists each machine once (machineSessions), instead of reading and decoding every plan
// ever started for each to-do with no plan id of its own (#8770). Its plans are read only. A failed first read is
// shared too, so that pass defers every remedy expiry to the next sweep, which builds a fresh closure and tries again.
func (s *Service) planHistoryOnce() func(context.Context) ([]*TaskPlan, error) {
	return tasks.PlanHistoryOnce(s.planExecutionHistory)
}

// currentPlanAssignment resolves the execution binding, which is not the to-do's historical PlanID after a same-to-do
// continuation. An exact binding in the same owning conversation keeps the ordinary direct lookup cheap. A handoff or
// retired binding requires a global started-plan check: exactly one exact TodoID is current; guessing or merging
// candidates could restore the wrong permission, so absence and ambiguity both fail closed with errTaskNotInPlan.
func (s *Service) currentPlanAssignment(ctx context.Context, todo Todo) (*TaskPlan, int, error) {
	return s.currentPlanAssignmentIn(ctx, todo, s.planExecutionHistory)
}

// currentPlanAssignmentIn is currentPlanAssignment with the global check reading the plans' history through history.
func (s *Service) currentPlanAssignmentIn(ctx context.Context, todo Todo, history func(context.Context) ([]*TaskPlan, error)) (*TaskPlan, int, error) {
	assignment := tasks.Assignment{Todo: todo.ID, Plan: todo.PlanID, Origin: todo.Origin}
	if todo.Supervision != nil {
		assignment.Supervisor = todo.Supervision.Supervisor
	}
	return tasks.CurrentAssignment(ctx, assignment, s.loadPlan, history)
}

// retryTaskWith is retryTask, on another launcher of the same computer when with names one (retryOn, #10365): checked
// before the to-do is reopened, a refusal changes nothing. The same launcher goes back to the tab its last start
// stopped in while the computer keeps it (keptTabOf), so a shell question answered there meanwhile does not stop it
// again in a new tab; another launcher opens a new one. With an answer, that answer is typed into the tab first
// (answerKeptTab), and only a failed start whose question it answers starts again: refused, nothing changes. So with a
// launcher: when another start of the task is on its way (a Retry or a plan taking the to-do over) or it
// started since, nothing starts on the launcher asked for, and that is refused rather than answered as if it had.
func (s *Service) retryTaskWith(ctx context.Context, todoID string, with retryWith) (json.RawMessage, error) {
	view, started, err := s.retryTaskStart(ctx, todoID, with)
	if err == nil && !started && with.launcher != "" {
		return nil, retryRefused{i18n.Err("assistant-tasks.retry_launcher_not_started", i18n.Args{"launcher": with.launcher})}
	}
	return view, err
}

// retryTaskStart is retryTaskWith; started: this call started the task's agent again (else the to-do is answered as
// it is: another start is on its way, or it started since, a cut-off agent of it told to go on unless a launcher was
// named).
func (s *Service) retryTaskStart(ctx context.Context, todoID string, with retryWith) (_ json.RawMessage, started bool, _ error) {
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return nil, false, err
	}
	cur, ok, err := s.todo(ctx, todoID)
	if err != nil {
		return nil, false, err
	}
	if !ok {
		return nil, false, db.ErrTodoNotFound
	}
	st, action := s.taskWorkflow.BeginRetry(tasks.RetryRequest{
		Todo: todoID, Origin: cur.Origin, DoneAt: cur.DoneAt, StartFailedAt: cur.StartFailedAt,
		FailedAt: with.failedAt, Answer: with.answer != "", Launcher: with.launcher != "",
	})
	switch action {
	case tasks.RetryForbidden:
		return nil, false, errTaskNotRetryable
	case tasks.RetryAnswerNotWaiting:
		return nil, false, errAnswerNotWaiting
	case tasks.RetryAsIs:
		view, err := s.todoView(ctx, todoID)
		return view, false, err
	case tasks.RetryContinue:
		view, err := s.continueTask(ctx, cur)
		return view, false, err
	}
	defer func() {
		if !started {
			s.endTaskStart(todoID, st, proto.Session{})
		}
	}()
	p, i, err := s.currentPlanAssignment(ctx, cur)
	if err != nil {
		return nil, false, err
	}
	t := p.Tasks[i]
	if t.prerequisiteGated() || s.planRequestGate(t) != "" {
		return nil, false, retryRefused{i18n.Err("assistant-tasks.request_new_plan")}
	}
	t.Permission = strings.TrimSpace(t.Permission)
	m, ok := s.machineByName(ctx, t.Machine)
	if !ok {
		return nil, false, i18n.Err("assistant-tasks.no_machine", i18n.Args{"machine": strconv.Quote(t.Machine)})
	}
	if err := s.leaderOnWorkMachine(&t, m); err != nil { // a retry of a leader plan saved on a computer that is work-trust now
		return nil, false, fmt.Errorf("%w; nothing was started", err)
	}
	if !m.Reachable {
		return nil, false, machineOffline(m.Name)
	}
	launcher, model, from := t.Launcher, t.Model, s.ranLauncher(ctx, t)
	inPane := keptTabOf(t, time.Now())
	if err := s.retryOn(ctx, &t, m, with); err != nil {
		return nil, false, err
	}
	moved := t.Launcher != launcher && t.Launcher != from // on another launcher than the one that failed
	if moved || t.Model != model {                        // switching launcher or model opens a new tab
		inPane = ""
	}
	typed := false
	if with.answer != "" {
		if typed, err = s.answerKeptTab(ctx, m, t, inPane, with.answer); err != nil {
			return nil, false, err
		}
	}
	reopened, ok, err := s.reopenFailedTodo(ctx, todoID)
	if err != nil {
		return nil, false, err
	}
	view, err := json.Marshal(reopened)
	if err != nil {
		return nil, false, err
	}
	if !ok { // another assistant sharing the store reopened it first
		return view, false, nil
	}
	// Task i is kept as this retry starts it (t), its error cleared. The plan is read again under its lock, so what its
	// other tasks recorded since p was read stays.
	if err := s.patchPlanTask(ctx, p.ID, i, func(pt *PlanTask) {
		*pt = t
		pt.WorkspaceError = nil
		pt.Error, pt.ErrorCode, pt.ErrorArgs, pt.RetryWith = "", "", nil, nil
	}); err != nil {
		s.logf("plan %s: %v", p.ID, err)
	}
	if moved && with.by != "" { // the step the task's history shows: who moved it to which launcher
		s.remedyStep(ctx, p.Conversation, todoID, startRemedyBody{Action: "retry", By: with.by, LauncherFrom: from, LauncherTo: t.Launcher})
	}
	switch { // the answer's id, never what a prompt asked for
	case with.answer != "" && typed:
		s.remedyStep(ctx, p.Conversation, todoID, startRemedyBody{Action: "answer", By: with.by, Choice: with.answer})
	case with.answer != "": // the question had left the tab's last line (answered at the computer): not the owner's answer
		s.remedyStep(ctx, p.Conversation, todoID, startRemedyBody{Action: "answer_not_typed", By: with.by, Choice: with.answer})
	}
	s.logf("task %s: retrying its start on %s", todoID, m.ID)
	started = true
	t.inPane = inPane
	s.startPlanTaskAsync(p.ID, p.Conversation, i, t, true, func() { s.endTaskStart(todoID, st, proto.Session{}) })
	return view, true, nil
}

// continueText is what goes on a cut-off turn: what the chat's "Retry" on an API error card sends.
const continueText = "Continue"

// continueHold bounds how long a sent "Continue" keeps further taps from sending another while the agent takes it up.
var continueHold = 30 * time.Second

// continueTask tells the agent of a task whose latest turn the model service cut off (#1516) to go on, as the chat's
// "Retry" on the error card does; the task shows as in progress again once the agent works. One "Continue" per cut: taps while
// one is on its way, or before the agent took it up, answer the todo as it is, as does a task with no agent cut off.
// The agent's machine offline is refused.
func (s *Service) continueTask(ctx context.Context, cur Todo) (json.RawMessage, error) {
	cut := supervision.InterruptedAgent(s.taskAgents(ctx, cur))
	if cut.SessionID == "" {
		return s.todoView(ctx, cur.ID)
	}
	if proto.UnrecoverableTurnErrorCode(cut.TurnError) != "" || cut.TurnErrorKind == proto.TurnErrorUnrecoverable ||
		cut.TurnErrorCode == proto.TurnErrorCompactionSealed {
		return nil, i18n.Err("assistant-agents_work.conversation_invalid")
	}
	at := s.cutRow(cut) // the turn picked, by the identity it shows by: every check below goes by it
	m, ok := s.device(ctx, cut.MachineID)
	if !ok || !m.Reachable {
		name := cut.MachineID
		if ok {
			name = m.Name
		}
		return nil, machineOffline(name)
	}
	st, claimed := s.claimTaskStart(cur.ID)
	if !claimed {
		return s.todoView(ctx, cur.ID)
	}
	release := func() { s.endTaskStart(cur.ID, st, proto.Session{}) }
	// Still the turn it was picked for, now that this Continue holds the claim: one that went on meanwhile (an
	// earlier Continue taken up, the owner at the computer) is not continued again.
	if now := supervision.InterruptedAgent(s.taskAgents(ctx, cur)); now.SessionID != cut.SessionID || now.TurnError != cut.TurnError || continueTakenUp(now, cut, at) {
		release()
		return s.todoView(ctx, cur.ID)
	}
	if stoppedAgent(cut) { // it stopped since (read-only, #4754): a new agent goes on with the task (tasks_successor.go)
		var started proto.Session
		var uncertain bool
		defer func() { s.taskWorkflow.FinishStart(cur.ID, st, started, uncertain) }() // a message that waited for it goes to the new agent
		if live, _ := liveTaskAgents(s.taskAgents(ctx, cur)); len(live) > 0 {
			return s.todoView(ctx, cur.ID) // another agent of the task still runs: it is that one's
		}
		var err error
		if started, err = s.startTaskSuccessor(ctx, cur, cut, continueText); err != nil {
			_, uncertain = errors.AsType[*uncertainTaskStart](err)
			return nil, err
		}
		return s.todoView(ctx, cur.ID)
	}
	if err := s.call(ctx, cut.MachineID, DeviceSessionSend, map[string]any{"session_id": cut.SessionID, "text": continueText}, nil); err != nil {
		release()
		return nil, err
	}
	s.logf("task %s: told %s/%s to go on after: %s", cur.ID, cut.MachineID, cut.SessionID, clip(oneLine(cut.TurnError), 120))
	go func() {
		defer release()
		ctx := context.WithoutCancel(ctx)
		n := 0
		for end := time.Now().Add(continueHold); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
			if n++; s.continuePolled != nil {
				s.continuePolled(n)
			}
			// Still cut off by the same error: not taken up yet. The session is as the node lists it: Claude Code's error
			// is its last words, a Codex turn's the node's own TurnError (no words of its answer, #2185).
			c, ok := s.session(ctx, cut.MachineID, cut.SessionID)
			if !ok {
				continue // no answer this time: nothing says it took it up, the claim stays (until continueHold)
			}
			if c.Status == proto.StatusWorking || continueTakenUp(c, cut, at) {
				return // it took it up: a later cut may be continued again
			}
		}
	}()
	return s.todoView(ctx, cur.ID)
}

// cutRow is the identity of cut's turn that Continue goes by (continueTakenUp): for the hub's own word on a turn with
// no output (silent_turns.go), the row its verdict was made at, which is what the verdict holds by; a row read later
// (a moment late, its time corrected since) is no other turn. Otherwise the row as picked.
func (s *Service) cutRow(cut proto.Session) rowAt {
	if proto.SilentTurnKind(cut.TurnErrorKind) {
		if m, ok := s.quietMarks(cut.MachineID)[cut.SessionID]; ok {
			return m.rowAt
		}
	}
	return rowOf(cut)
}

func continueTakenUp(c, cut proto.Session, at rowAt) bool {
	return supervision.ContinueTakenUp(c, cut, at.holds(c))
}

// taskStartRetryDelay is how long a task waits before its one retry after a start the new tab's terminal was not
// ready for, or a flexible task's move (Service.taskRetry shortens it in tests). A start that found no connection to
// its machine waits for the link instead (waitMachineBack, tasks_start_link.go).
const taskStartRetryDelay = 3 * time.Second

// taskStartRetry is the wait before a failed task start's one retry: taskStartRetryDelay unless tests set taskRetry.
func (s *Service) taskStartRetry() time.Duration {
	if s.taskRetry > 0 {
		return s.taskRetry
	}
	return taskStartRetryDelay
}

type planLaunchAttempt struct {
	s     *Service
	task  *PlanTask
	retry bool
}

func (a planLaunchAttempt) Start(ctx context.Context) tasks.LaunchResult {
	mid, sid, err := a.s.startTaskAgent(ctx, a.task, a.retry)
	outcome := tasks.LaunchResult{Machine: mid, Session: sid, Err: err, NoReplay: a.task.startWithoutReplay()}
	if err != nil {
		var lost startLinkLost
		var quota *gatewayQuotaWaitError
		var occupied *tasks.WorkspaceBusy
		outcome.LinkRecovered = errors.As(err, &lost) && lost.back
		outcome.Parked = startStalled(err) || errors.As(err, &quota) || errors.As(err, &occupied)
		outcome.Unknown = startResultUnknown(err)
		outcome.Offline = errors.Is(err, errMachineOffline) || errors.Is(err, apierr.ErrOffline)
	}
	return outcome
}

func (a planLaunchAttempt) MoveFlexible(ctx context.Context) bool {
	return a.s.healthyPlace(ctx, a.task)
}

func (a planLaunchAttempt) Machine() string { return a.task.Machine }

func (a planLaunchAttempt) WaitForMachine(ctx context.Context) {
	a.s.waitMachineBack(ctx, a.task.Machine)
}

func transientStartErr(err error) bool { return tasks.TransientStartError(err) }

func (s *Service) sessionDriver(machine string) supervision.DeviceDriver {
	return supervision.DeviceDriver{Call: func(ctx context.Context, method string, payload, response any) error {
		return s.call(ctx, machine, method, payload, response)
	}}
}

func (s *Service) prepareTaskSession(ctx context.Context, t *PlanTask, machine string, params map[string]any, idPrefix string, legacyCatalog bool) error {
	root, ok := s.todoNow(t.TodoID)
	if !ok || root.DoneAt != nil {
		return db.ErrTodoNotFound
	}
	id := idPrefix + newStartSessionID()
	binding := supervision.PrepareBinding(id, root.ID, machine, t.Role, params, time.Now().UTC())
	binding.Automatic, binding.LegacyCatalog = t.supervising, legacyCatalog
	if root.Supervision != nil {
		binding.Epoch = root.Supervision.Revision
	}
	if store, ok := s.todoDB().(supervision.BindingStore); ok {
		if err := store.PrepareTaskSession(ctx, binding); err != nil {
			return err
		}
	}
	t.preparedSession = &binding
	supervision.SeparateFirstIntent(params, binding)
	return nil
}

func (s *Service) restoreUnpreparedSession(ctx context.Context, t *PlanTask, params map[string]any) {
	if b := t.preparedSession; b != nil {
		supervision.RestoreFirstIntent(params, b.Intent)
		if store, ok := s.todoDB().(supervision.BindingStore); ok {
			b.State = assistantwire.SessionClosed
			if err := store.UpdateTaskSession(ctx, *b, assistantwire.SessionPrepared); err != nil {
				s.logf("task %s: close unused binding: %v", t.TodoID, err)
			}
		}
		t.preparedSession = nil
	}
}

func (s *Service) deliverTaskFirstInput(ctx context.Context, todo, machine, session string, b *assistantwire.SessionBinding) {
	store, _ := s.todoDB().(supervision.BindingStore)
	driver := s.sessionDriver(machine)
	err := supervision.FirstDelivery(ctx, b, session, store, s.proveSupervisorReady, func(ctx context.Context, method string, params map[string]any) error {
		text := b.Intent.Text
		if !strings.HasPrefix(text, "<persona-context kind=\"conversation-role\">") {
			// A pending launch saved by an older manager still needs the current supervisor role.
			canPlan, _ := s.supervisorSessionInstructionTools(ctx, machine, session)
			text = prompts.WithConversationRole(text, prompts.RenderTaskLeader(prompts.TaskLeader{
				Language: replylang.ForTask(s.replyLang(ctx, s.hello(ctx).Locale), text), CanPlan: canPlan,
			}))
		}
		if b.Automatic && b.Reachable == "command_bridge" {
			entry := prompts.TaskHandoff{Executable: s.nodeExecutable(ctx, machine)}
			text = prompts.WithConversationRole(text, prompts.RenderTaskHandoff(entry))
		}
		params["text"] = text
		return supervision.DeliverWithReceipt(ctx, driver, method, params)
	})
	if err != nil {
		s.logf("task %s: cannot confirm initial business input: %v", todo, err)
		s.signal(superviseSignal{Todo: todo, Machine: machine, Kind: sigWorkerFault, FaultKind: "turn_error",
			Key: "first-input:" + session, Detail: oneLine(err.Error()), At: time.Now()})
	}
}

func (s *Service) proveSupervisorReady(ctx context.Context, b *assistantwire.SessionBinding) error {
	root, _, ok := s.leaderTask(ctx, b.Machine, b.NativeID)
	if !ok || root.ID != b.TodoID || root.Supervision != nil && root.Supervision.Revision != b.Epoch {
		return db.ErrBindingChanged
	}
	request := assistantwire.PrepareToolsRequest{SessionID: b.NativeID, LaunchID: b.LaunchID, Cwd: b.Cwd, Epoch: b.Epoch, Role: b.Role, SpecRevision: b.Spec.Revision, PrivateToolCache: true}
	driver := s.sessionDriver(b.Machine)
	if b.LegacyCatalog {
		row, found := s.nodeSession(b.Machine, b.NativeID)
		return supervision.ConfirmLegacyCatalog(b, row, found)
	}
	return supervision.ActivatePreparedBinding(ctx, driver, b, request)
}

func (s *Service) retryTaskFirstInputs(ctx context.Context) {
	store, ok := s.todoDB().(supervision.BindingStore)
	if !ok || s.ensureTodosLoaded(ctx) != nil {
		return
	}
	pending, err := store.PendingTaskSessions(ctx, 32)
	if err != nil {
		s.logf("load pending first inputs: %v", err)
		return
	}
	for _, binding := range pending {
		root, found := s.todoNow(binding.TodoID)
		if !found || root.DoneAt != nil || root.Supervision != nil && root.Supervision.Revision != binding.Epoch {
			old := binding.State
			binding.State = assistantwire.SessionClosed
			_ = store.UpdateTaskSession(ctx, binding, old)
			continue
		}
		lead, found := todoSupervisorAgent(root)
		if !found && time.Since(binding.PreparedAt) >= taskStartTimeout {
			lead, found = s.recoverPreparedSupervisor(ctx, root, binding)
		}
		if !found || s.canonical(lead.MachineID) != binding.Machine {
			continue
		}
		if binding.NativeID == "" {
			row, listed := s.nodeSession(binding.Machine, lead.SessionID)
			if !listed || row.CreationID() != binding.LaunchID {
				continue
			}
			binding.NativeID = row.SessionID
		}
		if lead.SessionID == binding.NativeID {
			first := ctx
			if root.PlanID != "" {
				plan, err := s.loadPlan(ctx, root.PlanID)
				if err != nil && !errors.Is(err, errPlanNotFound) {
					s.logf("causality: recover plan lineage: %v", err)
					continue
				}
				if plan != nil {
					for _, task := range plan.Tasks {
						if task.TodoID == root.ID {
							first = causality.WithContext(ctx, task.Causal)
							break
						}
					}
				}
			}
			s.deliverTaskFirstInput(first, binding.TodoID, binding.Machine, binding.NativeID, &binding)
		}
	}
}

// Recover only a native start that recorded the same immutable launch ID.
// A missing receipt never licenses creating a replacement process.
func (s *Service) recoverPreparedSupervisor(ctx context.Context, root Todo, binding assistantwire.SessionBinding) (TodoAgent, bool) {
	rows, _ := s.nodeSessionsWhere(binding.Machine, func(row *proto.Session) bool {
		return row.CreationID() == binding.LaunchID && row.StartedByPersona
	})
	if len(rows) != 1 {
		return TodoAgent{}, false
	}
	attempt := PlanTask{TodoID: root.ID, Title: root.Title, Role: roleLeader, Cwd: binding.Cwd, supervising: binding.Automatic, startedAgent: rows[0].Agent}
	if err := s.linkPlanAgent(ctx, attempt, binding.Machine, rows[0].SessionID, false); err != nil {
		return TodoAgent{}, false
	}
	current, _ := s.todoNow(root.ID)
	lead, ok := todoSupervisorAgent(current)
	if ok && binding.Automatic {
		s.reseat(ctx, root.ID, leaderRef(lead.MachineID, lead.SessionID))
	}
	return lead, ok
}

// notRunning: nothing runs agent c now (it stopped, or its terminal went).
func notRunning(c proto.Session) bool {
	return stoppedAgent(c) || c.Status == proto.StatusOffline || c.Status == proto.StatusInterrupted
}

// linkPlanRelated runs after every plan to-do has been allocated and before any Agent starts.
func (s *Service) linkPlanRelated(ctx context.Context, tasks []PlanTask) error {
	links := map[string][]string{}
	for _, t := range tasks {
		if t.TodoID != "" && t.Error == "" && len(t.RelatedTo) > 0 {
			links[t.TodoID] = t.RelatedTo
		}
	}
	if len(links) == 0 {
		return nil
	}
	finishTodoWrite := s.todos.BeginWrite()
	defer finishTodoWrite()
	for id, targets := range links {
		if _, err := s.resolveRelated(id, targets, nil); err != nil {
			return err
		}
	}
	if st, ok := s.todoDB().(interface {
		AddTodoRelations(context.Context, map[string][]string) error
	}); ok {
		if err := st.AddTodoRelations(ctx, links); err != nil {
			return err
		}
	}
	todoEdit := s.todos.Edit()
	for id, targets := range links {
		t := todoEdit.Item(id)
		ids := slices.Concat(t.RelatedIDs, targets)
		slices.Sort(ids)
		todoEdit.ReplaceRelated(id, slices.Compact(ids))
	}
	todoEdit.Close()
	s.todosChanged(ctx)
	return nil
}
