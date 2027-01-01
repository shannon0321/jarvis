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

	"github.com/shannon0321/jarvis/server/internal/assistant/agents"

	"github.com/shannon0321/jarvis/server/internal/assistant/tasks"

	"github.com/shannon0321/jarvis/server/internal/assistant/causality"
	"github.com/shannon0321/jarvis/server/internal/assistant/conditions"
	"github.com/shannon0321/jarvis/server/internal/assistant/membership"
	probes "github.com/shannon0321/jarvis/server/internal/assistant/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/assistant/planwire"
	"github.com/shannon0321/jarvis/server/internal/assistant/planwire/plandecode"
	"github.com/shannon0321/jarvis/server/internal/assistant/sessioncap"
	"github.com/shannon0321/jarvis/server/internal/assistant/toolreg"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ---- the assistant's task_plan tool ----

// planTaskOf is a task as task_plan's arguments have it (planwire), as the plan keeps it. Its todo_id is the todo to
// run on (PlanTask.ReuseTodo); the plan's own todo_id, the todo a started task became, is the hub's to set.
func planTaskOf(w planwire.Task) PlanTask {
	who := strings.TrimSpace(w.Agent)
	if who == "new" || strings.HasPrefix(who, "new:") {
		who = "" // Running sessions may still send the former spelling for an unnamed Agent.
	}
	t := PlanTask{ContextPolicy: w.ContextPolicy, Title: w.Title, PublicTitle: strings.TrimSpace(w.PublicTitle), Prompt: w.Prompt, Machine: w.Machine, MachinePolicy: strings.TrimSpace(w.MachinePolicy), Cwd: w.Cwd, CreateDir: w.CreateDir, DoneWhen: w.DoneWhen,
		Role: w.Role, Tier: w.Tier, Model: w.Model, Effort: w.Effort, ReuseTodo: strings.TrimSpace(w.TodoID), Supersedes: strings.TrimSpace(w.Supersedes),
		PartOf: w.PartOf, After: w.After, OnDone: w.OnDone, Resources: w.Resources,
		AutoSupervisor: w.Supervisor != nil && *w.Supervisor, keepWithMain: w.Supervisor != nil && !*w.Supervisor,
		Workers: slices.Clone(w.Workers), RepoHint: strings.TrimSpace(w.Repo), who: who, asked: true}
	for i := range t.Workers {
		worker := &t.Workers[i]
		if strings.TrimSpace(worker.Tier) == "" || strings.TrimSpace(worker.Tier) == strings.TrimSpace(w.Tier) {
			policy, _, _ := contextpolicy.Inherit(contextpolicy.Layer{Policy: worker.ContextPolicy}, contextpolicy.Layer{Policy: w.ContextPolicy})
			if !contextpolicy.Empty(&policy) {
				worker.ContextPolicy = &policy
			}
		}
	}
	if len(t.Workers) > 0 { // the first worker is the task's own Agent: where it runs is where the task runs
		first := t.Workers[0]
		t.ContextPolicy = first.ContextPolicy
		t.Machine, t.Cwd, t.Tier = cmp.Or(strings.TrimSpace(first.Machine), t.Machine), cmp.Or(strings.TrimSpace(first.Cwd), t.Cwd), cmp.Or(strings.TrimSpace(first.Tier), t.Tier)
		t.CreateDir = first.CreateDir || t.CreateDir
	}
	return t
}

// toolTaskPlanFrom is task_plan from the conversation sessionID running on machine (where its attachments are).
func (s *Service) toolTaskPlanFrom(ctx context.Context, machine, sessionID string, args json.RawMessage) (proto.ToolResult, error) {
	ctx = s.withTurn(ctx, sessionID)
	wire, partOf, chat, problems := plandecode.DecodeBatch(args, prompts.Tool("task_plan").InputSchema, s.briefsOptional)
	if wire == nil {
		return proto.ToolResult{}, planwire.Rejected(problems)
	}
	tasks := make([]PlanTask, len(wire))
	for i, w := range wire {
		t := planTaskOf(w)
		problems = appendTaskError(problems, i, conditions.ValidateResources(t.Resources))
		if w.RelatedTo != nil {
			if s.isMain(ctx, sessionID) {
				t.RelatedTo = w.RelatedTo
			} else {
				problems = appendTaskError(problems, i, errRelatedMain)
			}
		}
		paths, err := s.turnAttachments(ctx, machine, sessionID, w.Attachments)
		problems = appendTaskError(problems, i, err)
		t.Attachments = paths
		tasks[i] = t
	}
	titles := make([]string, len(tasks))
	for i, t := range tasks {
		titles[i] = t.PublicTitle
	}
	room, err := s.roomAgent.PlanRoom(ctx, sessionID, chat.ID, titles, chat.TaskID != "")
	if chat.TaskID != "" && err == nil {
		if _, own := s.roomAgent.RoomOf(sessionID); room == "" || !own && !s.isMain(ctx, sessionID) {
			err = errors.New("room_task_id requires Main with room_id or the room conversation")
		}
	}
	if err != nil {
		problems = append(problems, proto.RefuseWork(proto.WorkErrorInvalidArguments, err))
	}

	for i := range tasks {
		tasks[i].RoomID, tasks[i].PublicTitle = room, titles[i]
		if room != "" && chat.TaskID == "" {
			tasks[i].RoomCall = s.publicRoomTurn(sessionID)
		}
	}
	return s.planBatch(ctx, machine, sessionID, tasks, partOf, planDispatch{roomTask: chat.TaskID}, problems...)
}

// planTasks plans tasks as sessionID's task_plan (machine is where its attachments are): what toolTaskPlanFrom does once the
// call is decoded into tasks, and the way for the hub's own code to plan tasks that carry what no tool call may say.
func (s *Service) planTasks(ctx context.Context, machine, sessionID string, tasks []PlanTask, problems ...error) (proto.ToolResult, error) {
	return s.planTasksWithParent(ctx, machine, sessionID, tasks, nil, nil, problems...)
}

type supervisorPlan struct {
	origin, conversation, caller, root string
	explicitParent                     bool
	recheck                            func(context.Context) error
}

func (s *Service) planTasksWithParent(ctx context.Context, machine, sessionID string, tasks []PlanTask, partOf *planwire.Parent, scoped *supervisorPlan, problems ...error) (proto.ToolResult, error) {
	return s.planBatch(ctx, machine, sessionID, tasks, partOf, planDispatch{scoped: scoped}, problems...)
}

func (s *Service) planBatch(ctx context.Context, machine, sessionID string, tasks []PlanTask, partOf *planwire.Parent, admission planDispatch, problems ...error) (proto.ToolResult, error) {
	scoped := admission.scoped
	ctx = s.withTurn(ctx, sessionID) // a plan's own call carries its turn already; the hub's starts may not
	if len(tasks) == 0 {
		return proto.ToolResult{}, proto.RefuseWork(proto.WorkErrorInvalidArguments, errors.New("tasks is empty"))
	}
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return proto.ToolResult{}, fmt.Errorf("todos are unavailable: %v", err)
	}
	slots := make([]string, len(tasks))
	caller := sessionID // who plans: a supervisor Agent by its reference
	if scoped != nil {
		caller = scoped.caller
	}
	cause := causality.FromContext(ctx)
	// An inherited room origin cannot restrict a full-access planner or its worker selection.
	room := s.roomAgent.Words(sessionID, cause)
	guarded := room != "" || scoped != nil && s.guardedTodo(ctx, scoped.root)
	for i := range tasks {
		t := &tasks[i]
		// A room's own checks still re-read its grant at dispatch, including after revocation.
		t.Guarded = room != "" && room == t.RoomID ||
			(t.Guarded || guarded || s.guardedTodo(ctx, t.ReuseTodo, t.Supersedes)) && !s.fullAccess(ctx, machine, sessionID)
		t.Causal = cause
		if cause.Trust != "" {
			t.Causal = causality.InternalChild(cause)
		}
		t.Unenforced = nil
		if t.CheckIn != "" {
			if _, err := parseParkUntil(t.CheckIn, time.Now()); err != nil {
				problems = appendTaskError(problems, i, fmt.Errorf("check_in: %w", err))
			}
		}
		t.TodoID, t.Error, t.ErrorCode, t.ErrorArgs, t.RetryWith = "", "", "", nil, nil
		slots[i] = "todo_" + randomHex(8)
		t.WorkspaceResolved, t.ReservedTodoID = nil, slots[i]
		t.Queue = nil
		t.CloseTabOnAccept, t.TerminalTarget, t.TerminalCleanup = false, taskTerminalTarget{}, ""
		t.TerminalAuthorized = false
		// Reroute is hub-owned: drop any reroute a plan arrives with, so healthyPlace seeds it only from a real health
		// detour and its first-detour guard keeps the true original machine (#2271).
		t.Reroute = nil
		t.Title, t.Prompt, t.Cwd = strings.TrimSpace(t.Title), strings.TrimSpace(t.Prompt), strings.TrimSpace(t.Cwd)
		t.Model, t.Tier, t.Effort = strings.TrimSpace(t.Model), strings.TrimSpace(t.Tier), strings.TrimSpace(t.Effort)
		problems = appendTaskError(problems, i, contextpolicy.ValidateValues(t.ContextPolicy))
		problems = appendTaskError(problems, i, t.checkRole())
		problems = appendTaskError(problems, i, t.checkWorkers())
		problems = appendTaskError(problems, i, t.normalizeMachinePolicy())
		t.DoneWhen = cleanDoneWhen(t.DoneWhen)
		t.Agent, t.Wake, t.PlannedBy, t.NewAgent, t.Follows, t.joins = nil, "", agents.Ref{}, "", "", false
		problems = appendTaskError(problems, i, s.nameAgent(ctx, machine, sessionID, caller, t))
		t.Brief = nil
		t.EstimateSource, t.EstimateEvidence, t.EstimateCalibration = "", nil, true
		if !s.briefsOptional && len(t.DoneWhen) == 0 {
			problems = appendTaskError(problems, i, briefRequired())
		}
		if t.Cwd == "" && t.Machine != "" && (t.who == "" || t.NewAgent != "") {
			problems = appendTaskError(problems, i, proto.RefuseWork(proto.WorkErrorInvalidArguments, errors.New("cwd is required")))
		}
		if t.Model != "" && !proto.ValidModelID(t.Model) {
			problems = appendTaskError(problems, i, proto.RefuseWork(proto.WorkErrorInvalidArguments, fmt.Errorf("model %q is not a model id: %s", t.Model, proto.ModelIDRule)))
		}
	}
	reused := map[string]bool{}
	unconfirmed := map[string]bool{}
	conversation := sessionID
	if scoped != nil {
		conversation = scoped.conversation
	}
	for i := range tasks {
		t := &tasks[i]
		if t.ReuseTodo == "" {
			continue
		}
		id := t.ReuseTodo
		var reuse todoReuse
		var err error
		if t.joins = s.joinsWork(ctx, *t); t.joins {
			err = s.checkJoin(ctx, sessionID, caller, *t)
			if admission.roomTask != "" && err == nil {
				if todo, ok := s.todoNow(id); !ok || todo.RoomID != t.RoomID || todo.PublicTitle != t.PublicTitle {
					err = errors.New("joining a running to-do keeps its room and public_title")
				}
			}
		} else {
			reuse, err = s.reusableTodo(ctx, conversation, id, *t, false, scoped)
		}
		if reused[id] {
			err = fmt.Errorf("todo_id %s is already the todo of another task in this plan", id)
		}
		reused[id] = true
		if err != nil {
			problems = appendTaskError(problems, i, err)
			t.ReuseTodo = "" // do not read rejected targets' links or use their workspace
			continue
		}
		slots[i], t.ReservedTodoID = id, id
		unconfirmed[id] = reuse.unconfirmed
	}

	for i := range tasks {
		ids, err := s.resolveRelated(slots[i], tasks[i].RelatedTo, slots)
		problems = appendTaskError(problems, i, err)
		tasks[i].RelatedTo = ids
	}
	var parent taskParent
	var err error
	switch {
	case scoped == nil:
		parent, err = s.planParent(ctx, sessionID, tasks, partOf)
	case partOf.Group != "":
		parent, err = s.resolveSupervisorPlanGroup(ctx, scoped, partOf.Ref, partOf.Group)
	default:
		// The supervisor's scope names the exact parent. Title grouping and
		// follow-up redirection could move the work outside that scope.
		parent.id = partOf.Ref
	}
	if scoped != nil {
		for i := range tasks {
			if tasks[i].ReuseTodo == "" || scoped.explicitParent {
				tasks[i].PartOf = parent.id
			}
		}
	}
	if err != nil {
		problems = append(problems, err)
	}
	problems = append(problems, s.supersedeProblems(ctx, sessionID, tasks, reused, scoped)...)
	_, linkErrors := s.planPieces(ctx, tasks, slots, parent)
	problems = append(problems, linkErrors...)
	if len(linkErrors) == 0 {
		i, err := s.waitProblem(ctx, tasks, slots)
		problems = appendTaskError(problems, i, err)
	}
	var batch probes.Batch
	for i := range tasks {
		t := &tasks[i]
		ctx := batch.Context(ctx, probes.Scope{Launcher: t.Launcher, Model: t.Model, Tier: t.Tier, Permission: t.Permission, Directory: t.Cwd, Role: t.Role})
		if t.Machine == "" {
			continue // the schema already reported a missing computer
		}
		var err error
		if t.Project, err = s.todoProject(ctx, ""); err != nil {
			problems = appendTaskError(problems, i, err)
			continue
		}
		if !s.placeTask(ctx, t) {
			problems = appendTaskError(problems, i, proto.RefuseWork(proto.WorkErrorComputer, fmt.Errorf("unknown machine %q (machines: %s)", t.Machine, s.machineIDs(ctx))))
			continue
		}
		m, _ := s.machineByName(ctx, t.Machine)
		if assistantWorkspace(m, t.Cwd) {
			problems = appendTaskError(problems, i, i18n.Err("rpc-errors.agent_assistant_workspace"))
			continue
		}
		if t.Agent == nil {
			problems = append(problems, s.workerPlacementProblems(ctx, i, *t)...)
			if err := s.fitNewAgent(ctx, sessionID, m, t); err != nil {
				problems = appendTaskError(problems, i, err)
				continue
			}
		}
		if err := s.validateTaskWorkspace(ctx, t); err != nil {
			problems = appendTaskError(problems, i, err)
			continue
		}
		s.resolveTaskRepo(ctx, t) // the kind planStartsAtOnce looks up
		problems = appendTaskError(problems, i, s.planRole(ctx, machine, sessionID, t))
	}
	if err := planwire.Rejected(problems); err != nil {
		return proto.ToolResult{}, err
	}
	s.linkPriorWork(ctx, machine, sessionID, tasks, parent.first)
	now := time.Now().UTC()
	p := &TaskPlan{ID: "plan_" + randomHex(6), Conversation: sessionID, Tasks: tasks, State: planStarted, CreatedAt: now, UpdatedAt: now}
	if err := s.hookPlan(ctx, machine, p); err != nil {
		return proto.ToolResult{}, err
	}
	p.Conversation = conversation
	routine := s.conversationRoutine(ctx, machine, sessionID)
	for i := range p.Tasks {
		t := &p.Tasks[i]
		t.Schedule = routine
		t.AttachFrom = ""
		if scoped == nil {
			t.Mentioned = s.mentionedAttachments(ctx, machine, sessionID, t.Prompt, t.Attachments)
		}
		if len(t.Attachments)+len(t.Mentioned) > 0 {
			t.AttachFrom = machine
		}
	}
	if err := s.planBriefs(ctx, machine, sessionID, p.Tasks); err != nil {
		return proto.ToolResult{}, err
	}
	rulesUnread := s.planRules(ctx, p.Tasks)
	admission.parent = parent
	started, err := s.dispatchPlan(ctx, p, admission)
	if err != nil {
		return proto.ToolResult{}, err
	}
	receipt, dispatch := s.planReceipts(ctx, sessionID, started, scoped, unconfirmed)
	receipt.RulesUnread = rulesUnread
	return toolreg.WorkResult(prompts.RenderPlanReceipt(receipt), dispatch, nil)
}

// planReceipts describes the admitted plan with the owners recorded when the receipt is built.
func (s *Service) planReceipts(ctx context.Context, sessionID string, started *TaskPlan, scoped *supervisorPlan, unconfirmed map[string]bool) (prompts.PlanReceipt, proto.WorkReceipt) {
	receipt := prompts.PlanReceipt{Plan: started.ID}
	if scoped == nil {
		receipt.Parents = s.planParents(ctx, sessionID, started.Tasks)
	}
	dispatch := proto.WorkReceipt{V: 1, Tool: "task_plan", PlanID: started.ID, Count: len(started.Tasks)}
	main := s.settings(ctx).Main
	for i, t := range started.Tasks {
		t.planID, t.planIndex = started.ID, i
		if t.joins {
			t.TodoID = t.ReuseTodo
		}
		row := prompts.PlanReceiptTask{
			Parent: s.taskParentReceipt(t.TodoID), Title: t.Title, Machine: t.Machine, TodoID: t.TodoID, Error: t.Error, PreviousLaunchUnconfirmed: unconfirmed[t.TodoID],
			Catalog: t.Catalog, Joins: t.joins, Resumed: t.Wake == wakeResumed, Follows: t.Follows}
		if t.Agent != nil {
			row.Agent, row.Follows = short(t.Agent.Session), ""
		}
		if t.TodoID != "" && t.Error == "" {
			dispatch.TodoIDs = append(dispatch.TodoIDs, t.TodoID)
		}
		if t.Queue != nil && t.Queue.Key == requestGateKey { // read now that the whole plan is there
			row.WaitingOn, row.Away = s.requestBlockersNow(ctx, t), s.agentAway(ctx, t)
		}
		if todo, ok := s.todoNow(t.TodoID); ok && t.Error == "" && supervisorOf(todo) != "" {
			row.Group = todo.PartOf
			// Only the ledger records a completed handoff. One plan can have several supervisors.
			switch owner := supervisorOf(todo); {
			case s.agentSupervised(todo):
				row.Supervisor = "agent"
			case owner == sessionID:
				row.Supervisor = "self"
			case owner == main:
				row.Supervisor = "main"
			default:
				row.Supervisor = owner
			}
			if seat, chosen := s.todoNow(s.seatOf(todo)); chosen {
				row.Pending = row.Supervisor != "agent" && s.pendingSeat(ctx, todo, seat)
			}
		}
		receipt.Tasks = append(receipt.Tasks, row)
	}
	if sessionID == main && scoped == nil {
		direct := 0
		read := s.todos.Read()
		for _, t := range read.Entries() {
			if t.DoneAt == nil && !t.Cancelled() && !isAskTodo(t.ID) && supervisorOf(*t) == main && hasOwnWork(*t) {
				direct++
			}
		}
		read.Close()
		receipt.MainOpen = &direct
	}
	return receipt, dispatch
}

// checkWorkers checks the Agents a task is planned for (workers): their number, each one's role and part, and the criteria
// each answers for, which it keeps as the task's own texts. A task with workers is a new to-do of its own.
func (t *PlanTask) checkWorkers() error {
	if len(t.Workers) == 0 {
		return nil
	}
	if err := membership.CheckTeam(len(t.Workers)); err != nil {
		return err
	}
	if t.ReuseTodo != "" {
		return errors.New("workers make a new to-do; omit todo_id, or have each Agent join that to-do with todo_id and agent")
	}
	criteria := cleanDoneWhen(t.DoneWhen)
	seen := map[string]bool{}
	for j := range t.Workers {
		w := &t.Workers[j]
		if err := contextpolicy.ValidateValues(w.ContextPolicy); err != nil {
			return fmt.Errorf("worker %d: %w", j+1, err)
		}
		w.Title, w.Prompt = strings.TrimSpace(w.Title), strings.TrimSpace(w.Prompt)
		w.Machine, w.Cwd, w.Tier = strings.TrimSpace(w.Machine), strings.TrimSpace(w.Cwd), strings.TrimSpace(w.Tier)
		a, err := membership.NewAssignment(w.Title, w.DoneWhen, 0, criteria)
		switch {
		case err != nil:
			return fmt.Errorf("worker %d: %w", j+1, err)
		case w.Prompt == "":
			return fmt.Errorf("worker %d: prompt is its part of the work and cannot be blank", j+1)
		case seen[a.Title]:
			return fmt.Errorf("worker %d: role %q is another worker's too; give each its own", j+1, a.Title)
		}
		seen[a.Title] = true
		w.Title, w.DoneWhen = a.Title, a.Criteria
	}
	return nil
}

// planWorkerTask is the start of worker w of task t, the task's other Agents than its own: the task as it was planned, on w's
// computer, directory and tier, run in that directory as it is (its workspace, leases and queue are the task's own start's),
// outside the plan (nothing it does is written back to the task).
func planWorkerTask(t PlanTask, w planwire.Worker) PlanTask {
	d, own := t, t.storedLaunch() // as the plan keeps it: what its own Agent's start filled in from a tier or a policy is that one's
	d.Launcher, d.Model, d.Effort, d.Speed, d.Permission, d.Ultracode = own.launcher, own.model, own.effort, own.speed, own.permission, own.ultracode
	d.Machine, d.Cwd, d.Tier = cmp.Or(w.Machine, t.Machine), cmp.Or(w.Cwd, t.Cwd), cmp.Or(w.Tier, own.tier)
	d.ContextPolicy = w.ContextPolicy
	d.CreateDir = w.CreateDir || (t.CreateDir && d.Machine == t.Machine && d.Cwd == t.Cwd)
	if d.Machine != t.Machine || d.Tier != own.tier { // a launcher and mode fitted to the task's computer are its own
		d.Permission, d.defaulted = "", false
		if d.Launcher != "" && (d.Tier != own.tier || d.Launcher != t.NamedLauncher) {
			d.Launcher, d.Model = "", "" // the model is that launcher's
		}
	}
	d.Workspace, d.WorkspaceResolved = &TaskWorkspace{Mode: workspaceNone}, nil
	d.Repo, d.Why, d.Reroute, d.Resources, d.After, d.Queue = "", "", nil, nil, nil, nil
	d.ReservedTodoID, d.ReuseTodo, d.Supersedes, d.RelatedTo = "", "", "", nil
	d.Agent, d.Wake, d.NewAgent, d.Follows = nil, "", "", ""
	d.Error, d.ErrorCode, d.ErrorArgs, d.RetryWith, d.Start = "", "", nil, nil, nil
	d.CloseTabOnAccept, d.TerminalTarget, d.TerminalCleanup, d.TerminalAuthorized = false, taskTerminalTarget{}, "", false
	d.Workers, d.member, d.planID, d.planIndex = nil, &w, "", 0
	d.seatClaim, d.seatClosedAt, d.seatPrevious, d.seatRecord = nil, nil, nil, nil
	d.callerPick, d.startFilled, d.startNamed, d.startedAgent, d.preparedSession, d.admissionRelease = nil, startFill{}, startNamed{}, "", nil, nil
	return d
}

// guardedTodo says that one of the to-dos ids was planned guarded: what takes its place or goes on with it stays so.
func (s *Service) guardedTodo(ctx context.Context, ids ...string) bool {
	for _, id := range ids {
		if t, ok := s.todoNow(id); ok && id != "" {
			// A room's grouping goal has an origin but no execution slot.
			if t.PlanID == "" && s.isRoomConversation(ctx, t.Origin) {
				return true
			}
			if p, i, err := s.currentPlanAssignment(ctx, t); err == nil && p.Tasks[i].Guarded {
				return true
			}
		}
	}
	return false
}

// fitNewAgent checks what a new Agent for task t would run on and settles its computer, launcher and permission mode.
func (s *Service) fitNewAgent(ctx context.Context, sessionID string, m Device, t *PlanTask) error {
	if err := s.nameTaskLauncher(ctx, sessionID, m, t); err != nil {
		return err
	}
	// Validate the tier now without pinning its model: it is resolved again at dispatch.
	preview := *t
	if err := s.applyTaskTier(ctx, &preview); err != nil {
		return err
	}
	s.healthyPlace(ctx, &preview) // health follows the resolved launcher
	t.Machine, t.Cwd, t.Why = preview.Machine, preview.Cwd, preview.Why
	t.Reroute = preview.Reroute
	// What it runs on the computer it lands on (#2640): a default that computer lacks is swapped now, so the card
	// names the launcher that will run and its why says so; a launcher this plan names that it lacks is refused.
	if m, ok := s.machineByName(ctx, t.Machine); ok {
		fit, configuredMode, err := s.fitPlanTask(ctx, t)
		if err != nil {
			if s.isMain(ctx, sessionID) {
				err = s.taskModelHint(ctx, m, t, err)
			}
			return err
		}
		switch {
		case t.Permission == "" && configuredMode != "" && fit.supportsPermissionMode(configuredMode):
			t.Permission = configuredMode
		case fit.allowAllOver(t.Permission):
			t.Permission = "bypassPermissions"
		}
		if err := s.guardTaskMode(ctx, t, fit); err != nil {
			return err
		}
	}
	// Unset: settled on the computer it lands on, so the card shows what will run (tasks_permission.go).
	if t.Permission == "" {
		t.Permission = proto.ModeBypass
	}
	return nil
}

// workerPlacementProblems checks where the other workers of task i run, as the task itself was checked.
func (s *Service) workerPlacementProblems(ctx context.Context, i int, t PlanTask) []error {
	var problems []error
	for j, w := range t.Workers {
		if j == 0 {
			continue // the task's own Agent: checked as the task
		}
		d := planWorkerTask(t, w)
		var err error
		if !s.placeTask(ctx, &d) {
			err = proto.RefuseWork(proto.WorkErrorComputer, fmt.Errorf("unknown machine %q (machines: %s)", d.Machine, s.machineIDs(ctx)))
		} else if d.Cwd == "" {
			err = proto.RefuseWork(proto.WorkErrorInvalidArguments, errors.New("cwd is required"))
		} else if m, _ := s.machineByName(ctx, d.Machine); assistantWorkspace(m, d.Cwd) {
			err = i18n.Err("rpc-errors.agent_assistant_workspace")
		} else {
			_, _, err = s.fitPlanTask(ctx, &d)
			if err == nil {
				err = s.taskWorkflow.ValidateDirectory(ctx, d.Machine, d.Cwd, d.CreateDir)
			}
		}
		if err != nil {
			problems = appendTaskError(problems, i, fmt.Errorf("worker %d: %w", j+1, err))
		}
	}
	return problems
}

// checkRole accepts the default worker role, the explicit spelling used by older callers, and a derived role, which is
// kept beside the worker it varies.
func (t *PlanTask) checkRole() (err error) {
	var derived string
	t.Role, derived, err = tasks.WorkerRole(t.Role)
	if derived != "" {
		t.AssignedRole = derived
	}
	return err
}

// planRole refuses a task whose Agents would be born with a derived role the planner may not hand them
// (spawnRole), on any computer they are to run on. A planner of a derived role asks for no Supervisor Agent: one
// would hold what the planner does not.
func (s *Service) planRole(ctx context.Context, machine, sessionID string, t *PlanTask) error {
	on := []string{t.Machine}
	for _, w := range t.Workers {
		if w.Machine != "" && !slices.Contains(on, w.Machine) {
			on = append(on, w.Machine)
		}
	}
	for _, target := range on {
		if _, err := s.spawnRole(ctx, machine, sessionID, target, t.AssignedRole); err != nil {
			return roleRefusal(err)
		}
	}
	if !t.AutoSupervisor || s.fromMainConversation(ctx, ToolCall{MachineID: s.canonical(machine), SessionID: sessionID}) {
		return nil
	}
	mine, err := s.roles.Of(ctx, s.canonical(machine), sessionID)
	if err != nil || mine == "" {
		return err
	}
	return roleRefusal(sessioncap.EscalationError{Reason: "you hold a derived role: leave supervisor out, since a Supervisor Agent holds tools you do not"})
}

func roleRefusal(err error) error {
	var escalation sessioncap.EscalationError
	if errors.As(err, &escalation) {
		return proto.RefuseWork(proto.WorkErrorRoleEscalation, err)
	}
	return proto.RefuseWork(proto.WorkErrorInvalidArguments, err)
}

// refused gives each problem of err (one, or a joined list) the refusal code, so each is still reported on a line of its own.
func refused(code string, err error) error {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		var each []error
		for _, child := range joined.Unwrap() {
			each = append(each, proto.RefuseWork(code, child))
		}
		return errors.Join(each...)
	}
	return proto.RefuseWork(code, err)
}

func appendTaskError(problems []error, i int, err error) []error {
	return tasks.AppendPlanProblem(problems, i, err)
}
