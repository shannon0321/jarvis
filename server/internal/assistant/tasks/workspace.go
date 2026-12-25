package tasks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/gitworktree"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/repositorywire"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
	"github.com/shannon0321/jarvis/server/internal/workspacenaming"
)

const (
	WorkspaceBackend   = "backend"
	WorkspaceContainer = "container"
	WorkspaceNew       = "new"
	WorkspaceExisting  = "existing"
	WorkspaceNone      = "none"
	PreferExisting     = "prefer-existing"
	PreferNew          = "prefer-new"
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
	// Shared: the engine could not prepare a checkout for an inferred new workspace, so the task runs in a cwd
	// another active task also writes in, as every task did before workspaces existed.
	Shared bool `json:"shared,omitempty"`
}

func (w *TaskWorkspace) IsBackend() bool {
	return w != nil && (w.Mode == WorkspaceBackend || w.Mode == WorkspaceContainer)
}

// WorkspaceRequest contains the task data that a workspace resolution or admission may use and update.
type WorkspaceRequest struct {
	Machine, MachinePolicy, Cwd, Repo        string
	CreateDir                                bool
	Title, Role, Parent, PartOf, RequestGate string
	TodoID, ReuseTodo, ReservedTodoID        string
	PlanID                                   string
	PlanIndex                                int
	After                                    []string
	WorkspaceInferred                        bool
	Workspace                                *TaskWorkspace
	WorkspaceResolved                        *TaskWorkspaceResolved
	Repository                               RepositoryObservation
}

type WorkspaceNode interface {
	Language(context.Context) i18n.Lang
	WorktreeStatus(context.Context, string, string) (proto.WorktreeStatus, error)
	ReadRepositoryRoot(proto.WorktreeStatus, string, string) (string, bool)
	ResolveDirectory(context.Context, string, string) (proto.Workspace, error)
	ListWorkspaces(context.Context, string) ([]proto.Workspace, error)
	Qualify(string, proto.Workspace) proto.Workspace
	PrepareCheckout(context.Context, string, string) (proto.WorktreePrepare, error)
	FindCheckout(context.Context, string, string, string, bool) (proto.WorktreePrepare, error)
	CreateCheckout(context.Context, string, string, string, bool) (proto.WorktreeCreateResult, error)
}

type WorkspacePolicy interface {
	ResolveBackend(context.Context, *WorkspaceRequest) error
	InferredContainerRepositories(context.Context, WorkspaceRequest) []string
	SharedBranch(context.Context, WorkspaceRequest) bool
	Preference(context.Context) string
	QueueBehind(context.Context, WorkspaceRequest, WorkspaceOwner) bool
	CheckoutOnly(context.Context, WorkspaceRequest) bool
	RecordPlacement(context.Context, WorkspaceRequest, bool) error
}

// ResolveWorkspace is metadata-only: it must never create a checkout on a
// waiting card. Re-resolving after an edit or a machine change asks that machine.
func (d *Domain) ResolveWorkspace(ctx context.Context, t *WorkspaceRequest) error {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	if t.ReservedTodoID == "" {
		t.ReservedTodoID = textfmt.FirstNonEmpty(t.ReuseTodo, t.TodoID, d.newTodoID())
	}
	if t.Workspace.IsBackend() {
		return d.workspacePolicy.ResolveBackend(ctx, t)
	}
	var sourceCwd string // the inferred cwd's workspace, and the other task that writes there
	var owner *WorkspaceOwner
	t.Repository.status, t.Repository.statusOf = nil, "" // never an answer about a folder an earlier resolve asked of
	if t.Workspace == nil || t.WorkspaceInferred {
		mode := WorkspaceNone
		queueExisting := false
		if repoIDs := d.workspacePolicy.InferredContainerRepositories(ctx, *t); len(repoIDs) >= 2 {
			t.Workspace = &TaskWorkspace{
				Mode:      WorkspaceContainer,
				Container: &ContainerWorkspaceSelection{SelectedRepoIDs: repoIDs},
			}
			t.WorkspaceInferred = true
			return d.workspacePolicy.ResolveBackend(ctx, t)
		}
		st, err := d.workspaces.WorktreeStatus(ctx, t.Machine, t.Cwd)
		if err != nil {
			if isMissingDirErr(err) {
				if t.CreateDir {
					if cerr := d.validateCreateDir(ctx, t.Machine, t.Cwd); cerr != nil {
						return cerr
					}
					t.Workspace = &TaskWorkspace{Mode: WorkspaceNone}
					t.WorkspaceInferred = true
					t.WorkspaceResolved = &TaskWorkspaceResolved{Machine: t.Machine, Path: proto.NodeClean(t.Cwd)}
					return nil
				}
				return d.missingDirError(ctx, t.Machine, t.Cwd)
			}
			return fmt.Errorf("%s: %w", i18n.T(d.workspaces.Language(ctx), "assistant-tasks_workspace.infer", i18n.Args{"machine": t.Machine}), err)
		}
		// What the machine says of t.Cwd, for resolveTaskRepo: used only while t runs in that folder (or its checkout).
		t.Repository.status, t.Repository.statusOf = &st, t.Machine+"\x00"+proto.NodeClean(t.Cwd)
		if st.Path != "" {
			mode = WorkspaceExisting
			source, err := d.workspaces.ResolveDirectory(ctx, t.Machine, t.Cwd)
			if err != nil {
				return fmt.Errorf("%s: %w", i18n.T(d.workspaces.Language(ctx), "assistant-tasks_workspace.resolve", i18n.Args{"path": t.Cwd}), err)
			}
			if !source.Available || !proto.NodeAbs(source.Cwd) {
				return i18n.ErrEnglish("assistant-tasks_workspace.unavailable", i18n.Args{"path": t.Cwd})
			}
			sourceCwd, owner = source.Cwd, d.WorkspaceOwner(ctx, t.Machine, source.Cwd, textfmt.FirstNonEmpty(t.TodoID, t.ReuseTodo), false)
			if d.workspacePolicy.SharedBranch(ctx, *t) {
				mode = WorkspaceExisting
				queueExisting = true
			} else if d.workspacePolicy.Preference(ctx) == PreferNew || owner != nil {
				mode = WorkspaceNew
			}
		}
		t.Workspace = &TaskWorkspace{Mode: mode}
		if mode == WorkspaceExisting {
			t.Workspace.Existing = t.Cwd
			t.Workspace.Queue = queueExisting
		}
		t.WorkspaceInferred = true
	}
	res := &TaskWorkspaceResolved{Machine: t.Machine, Path: proto.NodeClean(t.Cwd)}
	switch t.Workspace.Mode {
	case WorkspaceNone:
		if !t.WorkspaceInferred {
			if err := d.ValidateDirectory(ctx, t.Machine, t.Cwd, t.CreateDir); err != nil {
				return err
			}
		}
	case WorkspaceExisting:
		selected := t.Workspace.Existing
		if selected == "" {
			return fmt.Errorf("workspace.existing requires a cwd or workspace_id")
		}
		if m, ok := d.machines.Lookup(ctx, t.Machine); ok {
			selected = proto.ExpandHome(selected, m.Home)
		}
		if !proto.NodeAbs(selected) {
			list, err := d.workspaces.ListWorkspaces(ctx, t.Machine)
			if err != nil {
				return fmt.Errorf("%s: %w", i18n.T(d.workspaces.Language(ctx), "assistant-tasks_workspace.list", i18n.Args{"machine": t.Machine}), err)
			}
			var found bool
			for _, w := range list {
				qualified := d.workspaces.Qualify(t.Machine, w)
				if w.ID == selected || qualified.ID == selected {
					if !w.Available || w.Cwd == "" {
						return i18n.ErrEnglish("assistant-tasks_workspace.catalog_unavailable", i18n.Args{"workspace": selected, "machine": t.Machine})
					}
					selected, res.WorkspaceID, res.Branch = w.Cwd, w.ID, w.Branch
					found = true
					break
				}
			}
			if !found {
				return i18n.ErrEnglish("assistant-tasks_workspace.not_found", i18n.Args{"workspace": selected, "machine": t.Machine})
			}
		}
		// terminal: the directory as the Agent's terminal opens it (a home reached through a link keeps its own
		// spelling, #10365); older nodes answer the physical path as before.
		resolved, err := d.workspaces.ResolveDirectory(ctx, t.Machine, selected)
		if err != nil {
			return fmt.Errorf("%s: %w", i18n.T(d.workspaces.Language(ctx), "assistant-tasks_workspace.resolve", i18n.Args{"path": selected}), err)
		}
		if !resolved.Available || !proto.NodeAbs(resolved.Cwd) {
			return i18n.ErrEnglish("assistant-tasks_workspace.unavailable", i18n.Args{"path": selected})
		}
		res.Path = proto.NodeClean(resolved.Cwd)
	case WorkspaceNew:
		res.Branch = textfmt.FirstNonEmpty(t.Workspace.Branch, "task/"+textfmt.FirstNonEmpty(t.TodoID, t.ReservedTodoID))
		prep, err := d.workspaces.PrepareCheckout(ctx, t.Machine, t.Cwd)
		if err != nil {
			if repositoryWithoutCommits(err) {
				// Nothing is committed, so no checkout can be made; the folder itself is the only workspace (#5548).
				if !t.WorkspaceInferred || sourceCwd == "" {
					return i18n.ErrEnglish("assistant-tasks_workspace.no_commits", i18n.Args{"machine": t.Machine, "path": t.Cwd})
				}
				if owner != nil {
					return i18n.ErrEnglish("assistant-tasks_workspace.busy_no_commits",
						i18n.Args{"id": owner.ID, "title": owner.Title, "machine": t.Machine, "path": sourceCwd})
				}
				res.Branch = ""
				t.Workspace, res.Path = &TaskWorkspace{Mode: WorkspaceExisting, Existing: t.Cwd}, proto.NodeClean(sourceCwd)
				break
			}
			if t.WorkspaceInferred && sourceCwd != "" && engineCannotPrepare(err) {
				// An engine without checkouts (Paseo, Cindy, or a host without checkout support) runs the task in its cwd,
				// as tasks did before workspaces: a busy cwd is shared rather than claimed, a free one is reused.
				res.Branch = ""
				if owner != nil {
					t.Workspace, res.Shared = &TaskWorkspace{Mode: WorkspaceNone}, true
				} else {
					t.Workspace, res.Path = &TaskWorkspace{Mode: WorkspaceExisting, Existing: t.Cwd}, proto.NodeClean(sourceCwd)
				}
				break
			}
			return fmt.Errorf("%s: %w", i18n.T(d.workspaces.Language(ctx), "assistant-tasks_workspace.prepare", i18n.Args{"machine": t.Machine}), err)
		}
		if !proto.NodeAbs(prep.Path) {
			return i18n.ErrEnglish("assistant-tasks_workspace.engine_path")
		}
		res.Path = proto.NodeJoin(prep.Path, gitworktree.WorktreeDirName(res.Branch))
	default:
		return fmt.Errorf("unknown task workspace policy %q", t.Workspace.Mode)
	}
	t.WorkspaceResolved = res
	return nil
}

// ValidateDirectory refuses dispatch only when the computer positively answers that cwd is missing
// (or, when createDir is true, that its parent is missing or cwd is a managed/worktree path).
// An offline or older computer, or a check that cannot run, dispatches as before.
func (d *Domain) ValidateDirectory(ctx context.Context, machine, cwd string, createDir bool) error {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	_, err := d.workspaces.WorktreeStatus(ctx, machine, cwd)
	if err == nil || !isMissingDirErr(err) {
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

// engineCannotPrepare: the machine's engine has no checkouts to prepare (a runtime such as Paseo or Cindy, or a host
// without checkout support), as the node's error code says; any other failure, a missing host included, stays an error.
func engineCannotPrepare(err error) bool {
	var re *rpc.Error
	return errors.As(err, &re) && re.Code == proto.CodeWorktreeUnsupported
}

// repositoryWithoutCommits: the node refused a checkout because the cwd's repository has no commit yet.
func repositoryWithoutCommits(err error) bool {
	var re *rpc.Error
	return errors.As(err, &re) && re.Code == proto.CodeWorktreeNoCommits
}

// AdmitWorkspace resolves at the final placement, creates through the same
// engine as startAgent and claims the actual cwd before any session can start.
func (d *Domain) AdmitWorkspace(ctx context.Context, t *WorkspaceRequest) error {
	d.workspaceAdmission.Lock()
	defer d.workspaceAdmission.Unlock()
	prepared := t.WorkspaceResolved != nil && (t.WorkspaceResolved.Created || t.WorkspaceResolved.Reused)
	if prepared && t.WorkspaceResolved.Machine != t.Machine {
		return i18n.ErrEnglish("assistant-tasks_workspace.machine_local", i18n.Args{"from": t.WorkspaceResolved.Machine, "to": t.Machine})
	}
	if !prepared {
		if err := d.ResolveWorkspace(ctx, t); err != nil {
			return err
		}
		if t.Workspace.Mode == WorkspaceNew {
			wt, reused, err := d.newTaskWorktree(ctx, t)
			if err != nil {
				return fmt.Errorf("%s: %w", i18n.T(d.workspaces.Language(ctx), "assistant-tasks_workspace.create"), err)
			}
			if !proto.NodeAbs(wt.Path) {
				return i18n.ErrEnglish("assistant-tasks_workspace.engine_path")
			}
			t.WorkspaceResolved = &TaskWorkspaceResolved{Machine: t.Machine, Path: proto.NodeClean(wt.Path),
				Branch: textfmt.FirstNonEmpty(wt.Branch, t.WorkspaceResolved.Branch), WorkspaceID: wt.WorkspaceID, Created: !reused, Reused: reused}
			// Once allocated it is machine-local, including automatic and explicit retries.
			t.MachinePolicy = MachineFixed
		}
	}
	t.Cwd = t.WorkspaceResolved.Path
	// A shared fallback has mode none, but its resolved marker must still survive the start.
	keep := t.Workspace.Mode != WorkspaceNone || t.WorkspaceResolved.Shared
	// The repository is the one this folder is in, not the one the plan was made from: an existing workspace, or the
	// checkout the engine made, can be another repository (#8259). A task without a workspace runs where it was planned.
	repo := t.Repo
	if t.Repository.resolvedOf != t.Machine+"\x00"+proto.NodeClean(t.Cwd) && keep {
		d.ResolveRepository(ctx, t)
	}
	if t.Workspace.Mode != WorkspaceNone {
		if owner := d.WorkspaceOwner(ctx, t.Machine, t.Cwd, t.TodoID, false); owner != nil {
			if d.workspacePolicy.QueueBehind(ctx, *t, *owner) {
				return &WorkspaceBusy{
					Machine:    d.machines.Canonical(t.Machine),
					Path:       t.Cwd,
					OwnerID:    owner.ID,
					OwnerTitle: owner.Title,
				}
			}
			return i18n.ErrEnglish("assistant-tasks_workspace.busy", i18n.Args{"id": owner.ID, "title": owner.Title, "machine": t.Machine, "path": t.Cwd})
		}
		if t.TodoID != "" {
			d.ClaimWorkspace(ctx, t.Machine, t.Cwd, t.TodoID)
		}
	}
	// Save the actual checkout before starting. A retry then reuses the same tree.
	if t.PlanID != "" && (keep || t.Repo != repo) {
		return d.workspacePolicy.RecordPlacement(ctx, *t, keep)
	}
	return nil
}

// newTaskWorktree makes a checkout or reuses the idle checkout of its branch. Explicit branches must be clean
// (#8357). The to-do's generated branch can retain untracked files in the checkouts folder. A node that cannot
// look up the branch still falls back to normal creation.
func (d *Domain) newTaskWorktree(ctx context.Context, t *WorkspaceRequest) (proto.WorktreeCreateResult, bool, error) {
	branch, own := t.Workspace.Branch, false
	if branch == "" {
		branch, own = t.WorkspaceResolved.Branch, true
	}
	if branch != "" {
		prep, err := d.workspaces.FindCheckout(ctx, t.Machine, t.Cwd, branch, own)
		switch at := prep.Existing; {
		case err != nil && !own:
			return proto.WorktreeCreateResult{}, false, err
		case err != nil:
			if refused := ownCheckoutRefusal(err); refused != nil {
				return proto.WorktreeCreateResult{}, false, refused
			}
		case at != nil:
			if !proto.NodeAbs(at.Path) || at.Branch != branch {
				return proto.WorktreeCreateResult{}, false, i18n.ErrEnglish("assistant-tasks_workspace.engine_checkout")
			}
			// in_checkouts from the node; an older one leaves it out, and its path then says it as written.
			if own && !at.InCheckouts && !nodePathWithin(at.Path, prep.Path) {
				return proto.WorktreeCreateResult{}, false, i18n.ErrEnglish("assistant-tasks_workspace.own_checkout_elsewhere",
					i18n.Args{"branch": branch, "path": at.Path})
			}
			if owner := d.WorkspaceOwner(ctx, t.Machine, at.Path, t.TodoID, true); owner != nil {
				return proto.WorktreeCreateResult{}, false, i18n.ErrEnglish("assistant-tasks_workspace.busy",
					i18n.Args{"id": owner.ID, "title": owner.Title, "machine": t.Machine, "path": at.Path})
			}
			return proto.WorktreeCreateResult{Path: at.Path, Branch: at.Branch}, true, nil
		}
	}
	wt, err := d.workspaces.CreateCheckout(ctx, t.Machine, t.Cwd, t.WorkspaceResolved.Branch, d.workspacePolicy.CheckoutOnly(ctx, *t))
	if own && err != nil {
		if path, taken := pathTaken(err); taken {
			return wt, false, CheckoutRefusal{i18n.ErrEnglish("assistant-tasks_workspace.own_path_taken",
				i18n.Args{"path": path}).(*i18n.Message), err}
		}
	}
	return wt, false, err
}

// ownCheckoutRefusal is the hub's sentence for the node's coded refusal of the to-do's own leftover checkout (dirty,
// in use, changed or unverifiable), naming its path and what to do next; nil for any other failure.
func ownCheckoutRefusal(err error) error {
	var re *rpc.Error
	if !errors.As(err, &re) {
		return nil
	}
	var data struct{ Branch, Path, Owner, Files string }
	_ = json.Unmarshal(re.Data, &data)
	args := i18n.Args{"branch": data.Branch, "path": data.Path, "owner": data.Owner}
	var key string
	switch re.Code {
	case proto.CodeCheckoutDirty:
		key = "own_checkout_dirty"
		if data.Files != "" {
			key = "own_checkout_dirty_files"
			args["files"] = data.Files
		}
		message := i18n.ErrEnglish("assistant-tasks_workspace."+key, args).(*i18n.Message)
		return fmt.Errorf("%w (%s)", CheckoutRefusal{message, err}, data.Path)
	case proto.CodeCheckoutInUse:
		key = "own_checkout_in_use"
	case proto.CodeCheckoutChanged, proto.CodeCheckoutUnverified:
		key = "own_checkout_unverified"
	default:
		return nil
	}
	return CheckoutRefusal{i18n.ErrEnglish("assistant-tasks_workspace."+key, args).(*i18n.Message), err}
}

// pathTaken: the node refused to make the checkout because its folder already holds something (code
// worktree_path_taken), and where.
func pathTaken(err error) (string, bool) {
	var re *rpc.Error
	if !errors.As(err, &re) || re.Code != proto.CodeWorktreePathTaken {
		return "", false
	}
	var data struct{ Path string }
	_ = json.Unmarshal(re.Data, &data)
	return data.Path, data.Path != ""
}

// CheckoutRefusal reads as the hub's sentence and keeps the node's coded refusal under it, so the task's error
// still carries that code (errors.As) for the clients that map codes first.
type CheckoutRefusal struct {
	*i18n.Message
	node error
}

func (e CheckoutRefusal) Unwrap() []error { return []error{e.Message, e.node} }

// nodePathWithin: the node's path p is dir or lies under it, compared as the node's paths are (proto.NodeKey).
func nodePathWithin(p, dir string) bool {
	if dir == "" {
		return false
	}
	p, dir = strings.ReplaceAll(proto.NodeKey(p), `\`, "/"), strings.TrimRight(strings.ReplaceAll(proto.NodeKey(dir), `\`, "/"), "/")
	return p == dir || strings.HasPrefix(p, dir+"/")
}

// HomeDirectoryKey is proto.NodeKey(dir), with dir under real (a home as its links resolve) written under home; the key
// alone when either home is unknown, they are one path, or are of different systems.
func HomeDirectoryKey(dir, home, real string) string {
	dir = proto.NodeKey(dir)
	if !proto.NodeAbs(home) || !proto.NodeAbs(real) || proto.WindowsPath(home) != proto.WindowsPath(real) {
		return dir
	}
	home, real = proto.NodeKey(home), proto.NodeKey(real)
	sep := "/"
	if proto.WindowsPath(real) {
		sep = `\`
	}
	under := strings.TrimSuffix(real, sep) + sep
	if home == real || strings.HasPrefix(home, under) { // a home inside its own target is no spelling to fold
		return dir
	}
	if dir == real {
		return home
	}
	if rest, ok := strings.CutPrefix(dir, under); ok {
		return strings.TrimSuffix(home, sep) + sep + rest
	}
	return dir
}
