package assistant

import (
	"context"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/assistant/tasks"
	"github.com/shannon0321/jarvis/server/internal/taskworkspace"
	"github.com/shannon0321/jarvis/server/internal/workspacenaming"
)

type taskWorkspaceStore = tasks.BackendWorkspaceStore
type BackendWorkspaceInspection = tasks.BackendWorkspaceInspection

type backendTaskNodes struct{ s *Service }

func (n backendTaskNodes) ManagerIdentity() string { return n.s.managerIdentity() }
func (n backendTaskNodes) HasDevice(ctx context.Context, machine string) bool {
	_, ok := n.s.device(ctx, machine)
	return ok
}
func (n backendTaskNodes) WorkspaceCapability(ctx context.Context, machine string) (string, error) {
	var result struct {
		Capability string `json:"capability"`
	}
	err := n.s.call(ctx, machine, "task.workspace.capabilities", nil, &result)
	return result.Capability, err
}
func (n backendTaskNodes) CallWorkspace(ctx context.Context, machine, method string, request taskworkspace.Request) (taskworkspace.Record, error) {
	var result taskworkspace.Record
	err := n.s.call(ctx, machine, method, request, &result)
	return result, err
}

func (s *Service) PrepareBackendWorkspace(ctx context.Context, id, op string) (*taskworkspace.Record, error) {
	return s.taskWorkflow.PrepareBackendWorkspace(ctx, id, op)
}
func (s *Service) InspectBackendWorkspace(ctx context.Context, id, op string) (BackendWorkspaceInspection, error) {
	return s.taskWorkflow.InspectBackendWorkspace(ctx, id, op)
}
func (s *Service) CancelBackendWorkspace(ctx context.Context, id, op string) (*taskworkspace.Record, error) {
	return s.taskWorkflow.CancelBackendWorkspace(ctx, id, op)
}
func (s *Service) AcquireBackendWorkspace(ctx context.Context, id, op, use string) (*taskworkspace.Record, error) {
	return s.taskWorkflow.AcquireBackendWorkspace(ctx, id, op, use)
}
func (s *Service) CheckBackendWorkspaceUse(ctx context.Context, id, op, use string) (*taskworkspace.Record, error) {
	return s.taskWorkflow.CheckBackendWorkspaceUse(ctx, id, op, use)
}
func (s *Service) ReleaseBackendWorkspace(ctx context.Context, id, op, use string) (*taskworkspace.Record, error) {
	return s.taskWorkflow.ReleaseBackendWorkspace(ctx, id, op, use)
}

func (s *Service) ensureBackendWorkspacePlan(ctx context.Context, id string, in namingRequest) error {
	if !workspacenaming.ValidOperationID(in.OperationID) || len(in.WorkspaceRules) > 0 {
		return taskworkspace.Failure("invalid_input", "plan", in.OperationID, "", "")
	}
	st, ok := s.store().(workspaceNamingStore)
	if !ok {
		return taskworkspace.Failure("store_unavailable", "plan", in.OperationID, "", "")
	}
	prior, err := st.WorkspaceNamingPlanForSave(ctx, id, in.OperationID)
	if err != nil {
		return err
	}
	if prior != nil {
		if in.MachineID != "" && in.MachineID != prior.Source.MachineID || in.Layout != "" && in.Layout != prior.Source.Layout {
			return taskworkspace.Failure("operation_conflict", "plan", in.OperationID, "", "")
		}
		if in.SelectedRepoIDs != nil {
			ids := []string{}
			for _, r := range prior.Source.Repositories.Repositories {
				ids = append(ids, r.RepoID)
			}
			if taskworkspace.Hash(ids) != taskworkspace.Hash(backendSortedIDs(in.SelectedRepoIDs)) {
				return taskworkspace.Failure("operation_conflict", "plan", in.OperationID, "", "")
			}
		}
		return nil
	}
	preview, revision, err := s.namingPreview(ctx, id, in, false)
	if err != nil {
		return err
	}
	if preview.Plan == nil {
		return taskworkspace.Failure("naming_incomplete", "plan", in.OperationID, "", "")
	}
	_, err = st.SaveWorkspaceNamingPlan(ctx, id, in.OperationID, revision, *preview.Plan)
	return err
}

func backendSortedIDs(ids []string) []string {
	out := slices.Clone(ids)
	slices.Sort(out)
	return out
}
