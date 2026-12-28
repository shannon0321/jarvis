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
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

const (
	WorkspaceNew      = "new"
	WorkspaceExisting = "existing"
	WorkspaceNone     = "none"
)

// TaskWorkspace is a task-level policy, separate from its resolved checkout.
type TaskWorkspace struct {
	Mode     string
	Existing string
	Queue    bool
	Branch   string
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
		Existing string `json:"existing"`
		Queue    bool   `json:"queue"`
		New      *struct {
			Branch string `json:"branch"`
		} `json:"new"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return fmt.Errorf("invalid workspace: %w", err)
	}
	in.Existing = strings.TrimSpace(in.Existing)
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

// TaskWorkspaceResolved is the server-computed checkout or directory. WorkspaceID belongs to the engine.
type TaskWorkspaceResolved struct {
	Machine     string `json:"machine"`
	Path        string `json:"path"`
	Branch      string `json:"branch,omitempty"`
	WorkspaceID string `json:"workspace_id,omitempty"`
	Created     bool   `json:"created,omitempty"`
	Reused      bool   `json:"reused,omitempty"`
	// Shared is retained in stored plans from automatic worktree placement.
	Shared bool `json:"shared,omitempty"`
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
