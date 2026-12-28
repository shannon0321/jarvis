package assistant

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/repository"
	"github.com/shannon0321/jarvis/server/internal/assistant/tasks"
	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	workspaceBackend   = tasks.WorkspaceBackend
	workspaceContainer = tasks.WorkspaceContainer
	workspaceNone      = tasks.WorkspaceNone
	workspaceNew       = tasks.WorkspaceNew
	workspaceExisting  = tasks.WorkspaceExisting
)

// Keep the existing plan API types available to Manager callers.
type (
	TaskWorkspace               = tasks.TaskWorkspace
	TaskWorkspaceResolved       = tasks.TaskWorkspaceResolved
	BackendWorkspaceSelection   = tasks.BackendWorkspaceSelection
	ContainerWorkspaceSelection = tasks.ContainerWorkspaceSelection
	BackendLaunchRepository     = tasks.BackendLaunchRepository
)

func (s *Service) newTaskDomain() *tasks.Domain {
	machines := taskMachines{s}
	return tasks.New(tasks.Dependencies{
		SeatStore:    storeOf[tasks.SeatStore](s),
		BackendNodes: backendTaskNodes{s}, BackendStore: storeOf[tasks.BackendWorkspaceStore](s), BackendNaming: func() tasks.BackendWorkspacePlans { st, _ := s.store().(workspaceNamingStore); return st },
		Delivery: taskDelivery{s}, Herdr: herdrTaskWorkspaces{s}, Machines: machines, Placement: machines, Plans: storeOf[tasks.PlanStore](s),
		Workspaces: taskWorkspaceNodes{s}, Now: time.Now, Logf: s.logf,
	})
}

type taskMachines struct{ s *Service }

func (m taskMachines) Lookup(ctx context.Context, machine string) (Device, bool) {
	return m.s.machineByName(ctx, machine)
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

func (n taskWorkspaceNodes) WorktreeStatus(ctx context.Context, machine, cwd string) (proto.WorktreeStatus, error) {
	var result proto.WorktreeStatus
	err := n.s.call(ctx, machine, "worktree.status", map[string]any{"cwd": cwd}, &result)
	return result, err
}
func (n taskWorkspaceNodes) ResolveDirectory(ctx context.Context, machine, cwd string) (proto.Workspace, error) {
	var result proto.Workspace
	err := n.s.call(ctx, machine, "workspace.resolve", map[string]any{"path": cwd}, &result)
	return result, err
}
func (taskWorkspaceNodes) ReadRepositoryRoot(status proto.WorktreeStatus) string {
	return repository.RootOfStatus(status)
}

func (s *Service) validateTaskWorkspace(ctx context.Context, t *PlanTask) error {
	if t.Workspace == nil {
		if ids := s.inferredSharedBranchContainerRepos(ctx, *t); len(ids) >= 2 {
			t.Workspace = &TaskWorkspace{Mode: workspaceContainer, Container: &ContainerWorkspaceSelection{SelectedRepoIDs: ids}}
		}
	}
	if t.backendWorkspace() {
		return s.resolveBackendTask(ctx, t)
	}
	if t.Agent != nil {
		if c, ok := s.session(ctx, t.Agent.Machine, t.Agent.Session); ok && t.Cwd == c.Cwd {
			return nil // it is there; once that folder is gone, a new Agent opens in its repository (launchTaskSeat)
		}
	}
	return s.taskWorkflow.ValidateDirectory(ctx, t.Machine, t.Cwd, t.CreateDir)
}
