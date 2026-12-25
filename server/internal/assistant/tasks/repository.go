package tasks

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

const RepositoryLookupTimeout = 5 * time.Second

// RepositoryObservation retains a worktree status only for the machine and directory that supplied it.
type RepositoryObservation struct {
	status               *proto.WorktreeStatus
	statusOf, resolvedOf string
}

func RunDirectory(machine, directory string, selection *TaskWorkspace, resolved *TaskWorkspaceResolved) string {
	if resolved == nil || resolved.Path == "" || resolved.Machine != machine || !proto.NodeAbs(resolved.Path) {
		return directory
	}
	if !resolved.Created && selection != nil && selection.Mode == WorkspaceNew {
		return directory
	}
	return resolved.Path
}

func (d *Domain) ResolveRepository(ctx context.Context, request *WorkspaceRequest) {
	dir := RunDirectory(request.Machine, request.Cwd, request.Workspace, request.WorkspaceResolved)
	observation := &request.Repository
	request.Repo, observation.resolvedOf = "", request.Machine+"\x00"+proto.NodeClean(dir)
	if observation.status != nil {
		if root, matches := d.workspaces.ReadRepositoryRoot(*observation.status, observation.statusOf, observation.resolvedOf); matches {
			request.Repo = root
			return
		}
	}
	ctx, cancel := context.WithTimeout(ctx, RepositoryLookupTimeout)
	defer cancel()
	status, err := d.workspaces.WorktreeStatus(ctx, request.Machine, dir)
	if err != nil {
		d.logf("tasks: repository of %s on %s: %v", dir, request.Machine, err)
		return
	}
	request.Repo, _ = d.workspaces.ReadRepositoryRoot(status, observation.resolvedOf, observation.resolvedOf)
}
