package tasks

import (
	"context"
	"time"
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
