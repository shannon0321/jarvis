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

func (d *Domain) ResolveRepository(ctx context.Context, machine, dir string) string {
	ctx, cancel := context.WithTimeout(ctx, RepositoryLookupTimeout)
	defer cancel()
	status, err := d.workspaces.WorktreeStatus(ctx, machine, dir)
	if err != nil {
		d.logf("tasks: repository of %s on %s: %v", dir, machine, err)
		return ""
	}
	return d.workspaces.ReadRepositoryRoot(status)
}

// SeatHome returns the main checkout for a linked working checkout. The last
// verified repository root still names it after that linked checkout is removed.
func (d *Domain) SeatHome(ctx context.Context, machine, cwd, knownRoot string) string {
	ctx, cancel := context.WithTimeout(ctx, RepositoryLookupTimeout)
	defer cancel()
	status, err := d.workspaces.WorktreeStatus(ctx, machine, cwd)
	if err == nil && status.Worktree {
		return cmp.Or(d.workspaces.ReadRepositoryRoot(status), cwd)
	}
	if refusal, ok := errors.AsType[*rpc.Error](err); ok && refusal.Code == proto.CodeNoFolder {
		return cmp.Or(knownRoot, cwd)
	}
	return cwd
}
