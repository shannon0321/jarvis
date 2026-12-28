package tasks

import (
	"cmp"
	"context"
	"errors"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

const RepositoryLookupTimeout = 5 * time.Second

// Directory is what a computer said of one of its directories. The zero value: it has not said.
type Directory struct {
	Machine, Path string
	Repository    string // the main checkout of the repository it is in; "" in none
	Linked        bool   // it is in a linked worktree, which can be removed while the repository stays
}

// Is reports whether the answer is about path on machine: a task that moved needs one of its own.
func (d Directory) Is(machine, path string) bool { return d.Machine == machine && d.Path == path }

// Home is where an Agent that works in the directory opens: the main checkout when a linked worktree could be removed
// under it, else the directory itself.
func (d Directory) Home() string {
	if d.Linked {
		return cmp.Or(d.Repository, d.Path)
	}
	return d.Path
}

// ResolveRepository asks machine about path. last is the main checkout last known for it, which stands when path itself is
// gone.
func (d *Domain) ResolveRepository(ctx context.Context, machine, path, last string) Directory {
	ctx, cancel := context.WithTimeout(ctx, RepositoryLookupTimeout)
	defer cancel()
	status, err := d.workspaces.WorktreeStatus(ctx, machine, path)
	if err == nil {
		return Directory{Machine: machine, Path: path, Repository: d.workspaces.ReadRepositoryRoot(status), Linked: status.Worktree}
	}
	if refusal, ok := errors.AsType[*rpc.Error](err); ok && refusal.Code == proto.CodeNoFolder && last != "" {
		return Directory{Machine: machine, Path: path, Repository: last, Linked: true}
	}
	d.logf("tasks: repository of %s on %s: %v", path, machine, err)
	return Directory{}
}
