package assistant

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/repository"
	"github.com/shannon0321/jarvis/server/internal/assistant/tasks"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	workspaceBackend   = tasks.WorkspaceBackend
	workspaceContainer = tasks.WorkspaceContainer
	workspaceNew       = tasks.WorkspaceNew
	workspaceExisting  = tasks.WorkspaceExisting
	workspaceNone      = tasks.WorkspaceNone
	preferExisting     = tasks.PreferExisting
	preferNew          = tasks.PreferNew
)

// Keep the existing plan API types available to Manager callers.
type (
	TaskWorkspace               = tasks.TaskWorkspace
	TaskWorkspaceResolved       = tasks.TaskWorkspaceResolved
	BackendWorkspaceSelection   = tasks.BackendWorkspaceSelection
	ContainerWorkspaceSelection = tasks.ContainerWorkspaceSelection
	BackendLaunchRepository     = tasks.BackendLaunchRepository
	taskCheckoutRefusal         = tasks.CheckoutRefusal
)

func validWorkspacePreference(v string) bool {
	return v == preferExisting || v == preferNew
}

func (cfg Settings) taskWorkspacePreference() string {
	if cfg.TaskWorkspacePreference == preferNew {
		return preferNew
	}
	return preferExisting
}

func (s *Service) newTaskDomain() *tasks.Domain {
	machines := taskMachines{s}
	return tasks.New(tasks.Dependencies{
		BackendNodes: backendTaskNodes{s}, BackendStore: storeOf[tasks.BackendWorkspaceStore](s), BackendNaming: func() tasks.BackendWorkspacePlans { st, _ := s.store().(workspaceNamingStore); return st },
		Delivery: taskDelivery{s}, Herdr: herdrTaskWorkspaces{s}, Machines: machines, Placement: machines, Plans: storeOf[tasks.PlanStore](s),
		Workspaces: taskWorkspaceNodes{s}, WorkspacePolicy: taskWorkspacePolicy{s}, Owners: taskWorkspaceOwners{s},
		Now: time.Now, NewTodoID: func() string { return "todo_" + randomHex(8) }, Logf: s.logf,
	})
}

type taskMachines struct{ s *Service }

func (m taskMachines) Lookup(ctx context.Context, machine string) (Device, bool) {
	return m.s.machineByName(ctx, machine)
}
func (m taskMachines) Canonical(machine string) string {
	return m.s.effectiveMachine(machine)
}
func (m taskMachines) IsWorkMachine(machine string) bool {
	return m.s.isWorkMachine(machine)
}
func (m taskMachines) StartLauncher(ctx context.Context, launcher string) string {
	return m.s.startLauncher(ctx, launcher)
}
func (m taskMachines) HealthDetour(ctx context.Context, device Device, launcher, model string, suitable func(Device) bool) (Device, string, bool) {
	return m.s.healthDetour(ctx, device, launcher, model, suitable)
}
func (m taskMachines) Admit(ctx context.Context, dispatch launchpolicy.Dispatch) error {
	return m.s.settings(ctx).LaunchPolicy.Admit(dispatch)
}
func (m taskMachines) DirectoryExists(ctx context.Context, machine, cwd string) bool {
	return m.s.taskDirectoryExists(ctx, machine, cwd)
}
func (taskMachines) Rehome(cwd string, from, to Device) string { return rehome(cwd, from, to) }

type taskWorkspaceNodes struct{ s *Service }

func (n taskWorkspaceNodes) Language(ctx context.Context) i18n.Lang { return n.s.lang(ctx) }
func (n taskWorkspaceNodes) WorktreeStatus(ctx context.Context, machine, cwd string) (proto.WorktreeStatus, error) {
	var result proto.WorktreeStatus
	err := n.s.call(ctx, machine, "worktree.status", map[string]any{"cwd": cwd}, &result)
	return result, err
}
func (taskWorkspaceNodes) ReadRepositoryRoot(status proto.WorktreeStatus, source, target string) (string, bool) {
	if !repository.StatusNames(status, source, target) {
		return "", false
	}
	return repository.RootOfStatus(status), true
}
func (n taskWorkspaceNodes) ResolveDirectory(ctx context.Context, machine, cwd string) (proto.Workspace, error) {
	var result proto.Workspace
	err := n.s.call(ctx, machine, "workspace.resolve", map[string]any{"path": cwd, "terminal": true}, &result)
	return result, err
}
func (n taskWorkspaceNodes) ListWorkspaces(ctx context.Context, machine string) ([]proto.Workspace, error) {
	var result proto.WorkspacesResponse
	err := n.s.call(ctx, machine, "workspaces.list", map[string]any{}, &result)
	return result.Workspaces, err
}
func (taskWorkspaceNodes) Qualify(machine string, workspace proto.Workspace) proto.Workspace {
	return qualifyWorkspace(machine, workspace)
}
func (n taskWorkspaceNodes) PrepareCheckout(ctx context.Context, machine, cwd string) (proto.WorktreePrepare, error) {
	var result proto.WorktreePrepare
	err := n.s.call(ctx, machine, DeviceWorktreePrepare, map[string]any{"cwd": cwd}, &result)
	return result, err
}
func (n taskWorkspaceNodes) FindCheckout(ctx context.Context, machine, cwd, branch string, own bool) (proto.WorktreePrepare, error) {
	var result proto.WorktreePrepare
	err := n.s.call(ctx, machine, DeviceWorktreePrepare, map[string]any{"cwd": cwd, "branch": branch, "allow_untracked": own}, &result)
	return result, err
}
func (n taskWorkspaceNodes) CreateCheckout(ctx context.Context, machine, cwd, branch string, checkoutOnly bool) (proto.WorktreeCreateResult, error) {
	return n.s.newWorktreeForTask(ctx, machine, cwd, branch, checkoutOnly)
}

type taskWorkspacePolicy struct{ s *Service }

func (t PlanTask) workspaceRequest() tasks.WorkspaceRequest {
	return tasks.WorkspaceRequest{
		Machine: t.Machine, MachinePolicy: t.MachinePolicy, Cwd: t.Cwd, CreateDir: t.CreateDir, Repo: t.Repo,
		Title: t.Title, Role: t.Role, Parent: t.Parent, PartOf: t.PartOf, RequestGate: t.RequestGate,
		TodoID: t.TodoID, ReuseTodo: t.ReuseTodo, ReservedTodoID: t.ReservedTodoID, PlanID: t.planID, PlanIndex: t.planIndex,
		After: t.After, WorkspaceInferred: t.WorkspaceInferred,
		Workspace: t.Workspace, WorkspaceResolved: t.WorkspaceResolved, Repository: t.workspaceRepo,
	}
}
func (t *PlanTask) applyWorkspace(w tasks.WorkspaceRequest) {
	t.Cwd, t.CreateDir, t.Repo, t.MachinePolicy = w.Cwd, w.CreateDir, w.Repo, w.MachinePolicy
	t.Workspace, t.WorkspaceResolved, t.WorkspaceInferred = w.Workspace, w.WorkspaceResolved, w.WorkspaceInferred
	t.ReservedTodoID, t.workspaceRepo = w.ReservedTodoID, w.Repository
}
func (taskWorkspacePolicy) task(w tasks.WorkspaceRequest) PlanTask {
	t := PlanTask{Machine: w.Machine, Title: w.Title, Role: w.Role, Parent: w.Parent, PartOf: w.PartOf, RequestGate: w.RequestGate,
		TodoID: w.TodoID, ReuseTodo: w.ReuseTodo, planID: w.PlanID, planIndex: w.PlanIndex, After: w.After}
	t.applyWorkspace(w)
	return t
}
func (p taskWorkspacePolicy) ResolveBackend(ctx context.Context, w *tasks.WorkspaceRequest) error {
	t := p.task(*w)
	err := p.s.resolveBackendTask(ctx, &t)
	*w = t.workspaceRequest()
	return err
}
func (p taskWorkspacePolicy) InferredContainerRepositories(ctx context.Context, w tasks.WorkspaceRequest) []string {
	return p.s.inferredSharedBranchContainerRepos(ctx, p.task(w))
}
func (p taskWorkspacePolicy) SharedBranch(ctx context.Context, w tasks.WorkspaceRequest) bool {
	return p.s.resolvedTaskWorkflow(ctx, p.task(w)) == repository.TaskWorkflowSharedBranch
}
func (p taskWorkspacePolicy) Preference(ctx context.Context) string {
	return p.s.settings(ctx).taskWorkspacePreference()
}
func (p taskWorkspacePolicy) QueueBehind(ctx context.Context, w tasks.WorkspaceRequest, owner tasks.WorkspaceOwner) bool {
	return p.s.shouldQueueExistingWorkspace(ctx, p.task(w), &owner)
}
func (p taskWorkspacePolicy) CheckoutOnly(ctx context.Context, w tasks.WorkspaceRequest) bool {
	return p.s.taskCheckoutOnly(ctx, p.task(w))
}
func (p taskWorkspacePolicy) RecordPlacement(ctx context.Context, w tasks.WorkspaceRequest, keep bool) error {
	return p.s.patchPlanTask(ctx, w.PlanID, w.PlanIndex, func(t *PlanTask) {
		t.Repo = w.Repo
		if keep {
			t.Cwd, t.Workspace, t.WorkspaceResolved = w.Cwd, w.Workspace, w.WorkspaceResolved
			t.WorkspaceInferred, t.ReservedTodoID, t.MachinePolicy = w.WorkspaceInferred, w.ReservedTodoID, w.MachinePolicy
		}
	})
}

type taskWorkspaceOwners struct{ s *Service }

func (o taskWorkspaceOwners) FindByID(id string) *tasks.WorkspaceOwner {
	if t, ok := o.s.todoNow(id); ok {
		return &tasks.WorkspaceOwner{ID: t.ID, Title: t.Title}
	}
	return nil
}
func (o taskWorkspaceOwners) FindActive(ctx context.Context, except string, match func(machine, cwd string) bool) *tasks.WorkspaceOwner {
	for _, t := range o.s.todosOf(ctx, "*") {
		if t.ID == except || t.DoneAt != nil {
			continue
		}
		for _, a := range t.Agents {
			if a.Source != sourceLeader && a.ReleasedAt == nil && a.DismissedAt == nil && match(a.MachineID, a.Cwd) {
				return &tasks.WorkspaceOwner{ID: t.ID, Title: t.Title}
			}
		}
	}
	return nil
}

func (s *Service) resolveTaskWorkspace(ctx context.Context, t *PlanTask) error {
	w := t.workspaceRequest()
	err := s.taskWorkflow.ResolveWorkspace(ctx, &w)
	t.applyWorkspace(w)
	return err
}

func (s *Service) admitTaskWorkspace(ctx context.Context, t *PlanTask) error {
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return err
	}
	if t.backendWorkspace() {
		return s.admitBackendTask(ctx, t)
	}
	w := t.workspaceRequest()
	err := s.taskWorkflow.AdmitWorkspace(ctx, &w)
	t.applyWorkspace(w)
	return err
}

func (s *Service) taskWorkspaceOwner(ctx context.Context, machine, cwd, except string, descendants bool) *tasks.WorkspaceOwner {
	return s.taskWorkflow.WorkspaceOwner(ctx, machine, cwd, except, descendants)
}

func (s *Service) taskDirKey(ctx context.Context, machine string) func(string) string {
	return s.taskWorkflow.DirectoryKey(ctx, machine)
}

func (s *Service) releaseWorkspaceClaimsOnly(todoID string) []tasks.WorkspaceTarget {
	return s.taskWorkflow.ReleaseWorkspaces(todoID)
}

func (s *Service) releaseTaskWorkspace(todoID string) {
	if released := s.releaseWorkspaceClaimsOnly(todoID); len(released) > 0 {
		s.drainReleasedWorkspaces(released)
	}
}
