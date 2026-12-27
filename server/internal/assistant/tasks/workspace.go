package tasks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/repositorywire"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/workspacenaming"
)

const (
	WorkspaceBackend   = "backend"
	WorkspaceContainer = "container"
	WorkspaceNew       = "new"
	WorkspaceExisting  = "existing"
	WorkspaceNone      = "none"
)

// TaskWorkspace is a task-level policy, separate from its resolved checkout. The
// object variants leave room for future repository entries without changing cwd.
type TaskWorkspace struct {
	Mode      string
	Existing  string
	Queue     bool
	Branch    string
	Backend   *BackendWorkspaceSelection
	Container *ContainerWorkspaceSelection
}

// BackendWorkspaceSelection references a saved naming plan for the target to-do.
type BackendWorkspaceSelection struct {
	OperationID string `json:"operation_id"`
	Host        string `json:"host,omitempty"`
}

// ContainerWorkspaceSelection selects a multi-repository container backend workspace:
// saved repository IDs to plan/prepare on the target machine, an existing saved/prepared
// container operation_id on todo_id, or both to pin a stable operation_id.
type ContainerWorkspaceSelection struct {
	SelectedRepoIDs []string `json:"selected_repo_ids,omitempty"`
	OperationID     string   `json:"operation_id,omitempty"`
	Host            string   `json:"host,omitempty"`
}

func (w *TaskWorkspace) UnmarshalJSON(raw []byte) error {
	*w = TaskWorkspace{}
	var mode string
	if json.Unmarshal(raw, &mode) == nil {
		if mode != WorkspaceNew && mode != WorkspaceNone {
			return fmt.Errorf("workspace must be new, {existing: cwd or workspace_id}, {new: {branch: name}}, or none")
		}
		w.Mode = mode
		return nil
	}
	var in struct {
		Backend   *BackendWorkspaceSelection   `json:"backend"`
		Container *ContainerWorkspaceSelection `json:"container"`
		Existing  string                       `json:"existing"`
		Queue     bool                         `json:"queue"`
		New       *struct {
			Branch string `json:"branch"`
		} `json:"new"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return fmt.Errorf("invalid workspace: %w", err)
	}
	in.Existing = strings.TrimSpace(in.Existing)
	if in.Backend != nil {
		if in.Container != nil || in.New != nil || in.Existing != "" || in.Queue || !workspacenaming.ValidOperationID(in.Backend.OperationID) {
			return fmt.Errorf("workspace.backend requires a single saved operation_id")
		}
		w.Mode, w.Backend = WorkspaceBackend, in.Backend
		return nil
	}
	if in.Container != nil {
		if in.New != nil || in.Existing != "" || in.Queue {
			return fmt.Errorf("workspace must select exactly one of new, existing, none, backend, or container")
		}
		sel := &ContainerWorkspaceSelection{
			OperationID: strings.TrimSpace(in.Container.OperationID),
			Host:        strings.TrimSpace(in.Container.Host),
		}
		if sel.OperationID != "" && !workspacenaming.ValidOperationID(sel.OperationID) {
			return fmt.Errorf("workspace.container.operation_id is invalid")
		}
		if len(in.Container.SelectedRepoIDs) > repositorywire.MaxTaskRepositories {
			return fmt.Errorf("workspace.container.selected_repo_ids exceeds maximum of %d repositories", repositorywire.MaxTaskRepositories)
		}
		if len(in.Container.SelectedRepoIDs) > 0 {
			seen := make(map[string]bool, len(in.Container.SelectedRepoIDs))
			sel.SelectedRepoIDs = make([]string, 0, len(in.Container.SelectedRepoIDs))
			for _, id := range in.Container.SelectedRepoIDs {
				id = strings.TrimSpace(id)
				if id == "" || len(id) > 80 {
					return fmt.Errorf("workspace.container.selected_repo_ids contains an invalid repository id")
				}
				if seen[id] {
					return fmt.Errorf("workspace.container.selected_repo_ids contains duplicate repository id %q", id)
				}
				seen[id] = true
				sel.SelectedRepoIDs = append(sel.SelectedRepoIDs, id)
			}
		}
		if len(sel.SelectedRepoIDs) == 0 && sel.OperationID == "" {
			return fmt.Errorf("workspace.container requires selected_repo_ids or operation_id")
		}
		w.Mode, w.Container = WorkspaceContainer, sel
		return nil
	}
	if in.Existing != "" && in.New == nil {
		w.Mode, w.Existing, w.Queue = WorkspaceExisting, in.Existing, in.Queue
		return nil
	}
	if in.New != nil && in.Existing == "" && !in.Queue {
		w.Mode, w.Branch = WorkspaceNew, strings.TrimSpace(in.New.Branch)
		return nil
	}
	return fmt.Errorf("workspace must select exactly one of new, existing, or none")
}

func (w TaskWorkspace) MarshalJSON() ([]byte, error) {
	switch w.Mode {
	case WorkspaceBackend:
		return json.Marshal(map[string]any{"backend": w.Backend})
	case WorkspaceContainer:
		return json.Marshal(map[string]any{"container": w.Container})
	case WorkspaceExisting:
		if w.Queue {
			return json.Marshal(map[string]any{"existing": w.Existing, "queue": true})
		}
		return json.Marshal(map[string]string{"existing": w.Existing})
	case WorkspaceNew:
		if w.Branch != "" {
			return json.Marshal(map[string]any{"new": map[string]string{"branch": w.Branch}})
		}
	}
	return json.Marshal(w.Mode)
}

type BackendLaunchRepository struct {
	workspacenaming.RepositoryPlan
	ResolvedRef    string `json:"resolved_ref,omitempty"`
	ResolvedCommit string `json:"resolved_commit,omitempty"`
}

// TaskWorkspaceResolved is the server-computed checkout or directory. WorkspaceID belongs to the engine.
type TaskWorkspaceResolved struct {
	BackendWorkspaceID string                    `json:"backend_workspace_id,omitempty"`
	OperationID        string                    `json:"operation_id,omitempty"`
	Repositories       []BackendLaunchRepository `json:"repositories,omitempty"`
	Machine            string                    `json:"machine"`
	Path               string                    `json:"path"`
	Branch             string                    `json:"branch,omitempty"`
	WorkspaceID        string                    `json:"workspace_id,omitempty"`
	Created            bool                      `json:"created,omitempty"`
	Reused             bool                      `json:"reused,omitempty"`
	// Shared is retained in stored plans from automatic worktree placement.
	Shared bool `json:"shared,omitempty"`
}

func (w *TaskWorkspace) IsBackend() bool {
	return w != nil && (w.Mode == WorkspaceBackend || w.Mode == WorkspaceContainer)
}

type WorkspaceNode interface {
	WorktreeStatus(context.Context, string, string) (proto.WorktreeStatus, error)
	ReadRepositoryRoot(proto.WorktreeStatus) string
	ResolveDirectory(context.Context, string, string) (proto.Workspace, error)
}

// ValidateDirectory refuses dispatch only when the computer positively answers that cwd is missing
// (or, when createDir is true, that its parent is missing or cwd is a managed/worktree path).
// An offline or older computer, or a check that cannot run, dispatches as before.
func (d *Domain) ValidateDirectory(ctx context.Context, machine, cwd string, createDir bool) error {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	m, _ := d.machines.Lookup(ctx, machine)
	if AssistantWorkspace(m.DataDir, cwd) {
		return i18n.Err("rpc-errors.agent_assistant_workspace")
	}
	resolved, err := d.workspaces.ResolveDirectory(ctx, machine, cwd)
	if err == nil && AssistantWorkspace(m.DataDir, resolved.ID) {
		return i18n.Err("rpc-errors.agent_assistant_workspace")
	}
	if !isMissingDirErr(err) {
		return nil
	}
	if createDir {
		return d.validateCreateDir(ctx, machine, cwd)
	}
	return d.missingDirError(ctx, machine, cwd)
}

func (d *Domain) missingDirError(ctx context.Context, machine, cwd string) error {
	label := machine
	if m, ok := d.machines.Lookup(ctx, machine); ok && m.Name != "" {
		label = m.Name
	}
	return proto.RefuseWork(proto.WorkErrorInvalidArguments,
		i18n.ErrEnglish("apierr-apierr.no_folder", i18n.Args{"machine": label, "path": cwd}))
}

func (d *Domain) validateCreateDir(ctx context.Context, machine, cwd string) error {
	var home string
	if m, ok := d.machines.Lookup(ctx, machine); ok {
		home = m.Home
	}
	if identity.IsManagedOrReservedStartDir(cwd, home, "") {
		return proto.RefuseWork(proto.WorkErrorInvalidArguments,
			i18n.ErrEnglish("rpc-errors.create_dir_reserved", i18n.Args{"path": cwd}))
	}
	parent := proto.NodeParent(cwd)
	if parent == "" {
		return proto.RefuseWork(proto.WorkErrorInvalidArguments,
			i18n.ErrEnglish("rpc-errors.create_dir_parent_missing", i18n.Args{"path": cwd, "parent": parent}))
	}
	resolved, err := d.workspaces.ResolveDirectory(ctx, machine, parent)
	if err != nil {
		if isMissingDirErr(err) {
			return proto.RefuseWork(proto.WorkErrorInvalidArguments,
				i18n.ErrEnglish("rpc-errors.create_dir_parent_missing", i18n.Args{"path": cwd, "parent": parent}))
		}
		return nil
	}
	base := proto.NodeBase(cwd)
	for _, root := range []string{resolved.ID, resolved.Cwd} {
		if root != "" && base != "" && identity.IsManagedOrReservedStartDir(proto.NodeJoin(root, base), home, "") {
			return proto.RefuseWork(proto.WorkErrorInvalidArguments,
				i18n.ErrEnglish("rpc-errors.create_dir_reserved", i18n.Args{"path": cwd}))
		}
	}
	return nil
}

func isMissingDirErr(err error) bool {
	if err == nil {
		return false
	}
	var re *rpc.Error
	if errors.As(err, &re) && (re.Code == proto.CodeNoFolder || re.Code == proto.CodeWorkdirGone) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such file or directory") ||
		strings.Contains(msg, "does not exist") ||
		strings.Contains(msg, "is not a directory") ||
		strings.Contains(msg, "not a directory") ||
		strings.Contains(msg, "cannot find the path") ||
		strings.Contains(msg, "cannot find the file")
}
