package repolinks

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/repositorywire"
)

type Store interface {
	TodoRepositories(context.Context, string) (repositorywire.TaskSet, error)
	SetTodoRepositories(context.Context, string, repositorywire.SetInput) (repositorywire.TaskSet, error)
}

func (d *Domain) Read(ctx context.Context, id string) (repositorywire.TaskSet, error) {
	if d.store() == nil {
		return repositorywire.TaskSet{}, repositorywire.Problem("store_unavailable")
	}
	if err := d.importLegacyTodoRepositoryLinks(ctx, id); err != nil {
		return repositorywire.TaskSet{}, err
	}
	return d.Saved(ctx, id)
}

func (d *Domain) Saved(ctx context.Context, id string) (repositorywire.TaskSet, error) {
	st := d.store()
	if st == nil {
		return repositorywire.TaskSet{}, repositorywire.Problem("store_unavailable")
	}
	// Import may have committed a new revision. The first response must describe that
	// committed state, just like later reads, rather than a pre-import snapshot.
	set, err := st.TodoRepositories(ctx, id)
	if err != nil {
		return set, err
	}
	return d.describeTodoRepositories(ctx, set)
}

func (d *Domain) describeTodoRepositories(ctx context.Context, set repositorywire.TaskSet) (repositorywire.TaskSet, error) {
	set.Manager = d.manager()
	if len(set.Repositories) == 0 {
		return set, nil
	}
	catalog, err := d.catalog(ctx)
	if err != nil {
		return set, err
	}
	for i, row := range set.Repositories {
		set.Repositories[i].CatalogState = repositorywire.CatalogState(row, catalog)
		d.describeProviderRow(&set.Repositories[i])
	}
	return set, nil
}

func (d *Domain) Set(ctx context.Context, id string, in repositorywire.SetInput) (repositorywire.TaskSet, error) {
	st := d.store()
	if st == nil {
		return repositorywire.TaskSet{}, repositorywire.Problem("store_unavailable")
	}
	if err := d.importLegacyTodoRepositoryLinks(ctx, id); err != nil {
		return repositorywire.TaskSet{}, err
	}
	if err := d.resolveSetInput(ctx, id, in); err != nil {
		return repositorywire.TaskSet{}, err
	}
	set, err := st.SetTodoRepositories(ctx, id, in)
	if err != nil {
		return set, err
	}
	// Associations carry no task progress and need no in-memory Todo projection.
	d.changed(ctx)
	return d.describeTodoRepositories(ctx, set)
}
