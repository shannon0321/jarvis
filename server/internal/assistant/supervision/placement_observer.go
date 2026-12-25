package supervision

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type PlanLocation struct {
	Machine, Directory, Repository string
}

type PlacementWork struct {
	WorkerPlace
	Plans []PlanLocation
}

type RepositoryPlace struct {
	ID, Machine, Directory, Repository string
}

type PlacementReader struct {
	CanonicalMachine  func(string) string
	Worktree          func(context.Context, string, string) (proto.WorktreeStatus, error)
	Workspaces        func(context.Context, string) []proto.Workspace
	BoundRepositories func(context.Context) []string
	DefaultDirectory  func(context.Context, string) string
	LookupTimeout     time.Duration
}

// ObservePlacement collects worktree and workbench evidence from the machine that owns each path.
func ObservePlacement(ctx context.Context, in PlacementInput, work []PlacementWork, repos []RepositoryPlace, reader PlacementReader) Placement {
	nodes := make(map[string]PlacementNode, len(in.Nodes))
	aliases := make(map[string]string, 2*len(in.Nodes))
	for _, node := range in.Nodes {
		nodes[node.ID], aliases[node.ID], aliases[node.Alias] = node, node.ID, node.ID
	}
	canonical := func(name string) string { return cmp.Or(aliases[name], reader.CanonicalMachine(name)) }
	in.Machine = canonical(in.Machine)
	directories := map[[3]string]string{}
	for _, entry := range work {
		place := entry.WorkerPlace
		place.Machine = canonical(place.Machine)
		if place.Machine == "" {
			continue
		}
		if node := nodes[place.Machine]; node.Eligible {
			repo := ""
			for _, plan := range entry.Plans {
				if canonical(plan.Machine) == place.Machine {
					place.Directory, repo = cmp.Or(plan.Directory, place.Directory), plan.Repository
					break
				}
			}
			key := [3]string{place.Machine, place.Directory, repo}
			if _, known := directories[key]; !known {
				directories[key] = reader.canonicalDirectory(ctx, key[0], key[1], key[2], node.Home)
			}
			place.Directory = directories[key]
		}
		in.Workers = append(in.Workers, place)
	}
	chosen := ResolveSupervisorPlacement(in)
	if chosen.Machine == "" {
		chosen.Machine = in.Controller
		chosen.Directory = cmp.Or(in.Directory, nodes[in.Controller].Home, "~")
		return chosen
	}
	if in.Directory != "" || chosen.FromWorker {
		return chosen
	}
	for i := range in.Nodes {
		node := &in.Nodes[i]
		if node.ID != chosen.Machine {
			continue
		}
		if len(repos) > 0 {
			for _, id := range reader.BoundRepositories(ctx) {
				for _, repo := range repos {
					if repo.ID == id && canonical(repo.Machine) == node.ID {
						if dir := reader.canonicalDirectory(ctx, node.ID, repo.Directory, repo.Repository, node.Home); dir != "" {
							node.Repositories = append(node.Repositories, dir)
						}
					}
				}
			}
		}
		if len(node.Repositories) == 0 {
			node.Workbench = reader.workbench(ctx, node.ID, node.Home)
		}
	}
	chosen = ResolveSupervisorPlacement(in)
	chosen.Directory = cmp.Or(chosen.Directory, "~")
	return chosen
}

func (r PlacementReader) canonicalDirectory(ctx context.Context, machine, dir, repository, home string) string {
	dir = absoluteDirectory(proto.ExpandHome(strings.TrimSpace(dir), home))
	if dir == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, r.LookupTimeout)
	defer cancel()
	if status, err := r.Worktree(ctx, machine, dir); err == nil && status.Worktree {
		return absoluteDirectory(status.Root)
	}
	if strings.Contains(strings.ReplaceAll(dir, `\`, "/"), "/.worktrees/") {
		return absoluteDirectory(repository)
	}
	return dir
}

func (r PlacementReader) workbench(ctx context.Context, machine, home string) string {
	ctx, cancel := context.WithTimeout(ctx, r.LookupTimeout)
	defer cancel()
	list := r.Workspaces(ctx, machine)
	slices.SortStableFunc(list, func(a, b proto.Workspace) int {
		return cmp.Or(cmp.Compare(b.LastSeen, a.LastSeen), cmp.Compare(a.Index, b.Index))
	})
	for _, ws := range list {
		if ws.Available && ws.Online {
			dir := r.canonicalDirectory(ctx, machine, cmp.Or(ws.ProjectPath, ws.Cwd), "", home)
			if dir != "" && proto.NodeKey(dir) != proto.NodeKey(home) {
				return dir
			}
		}
	}
	return r.canonicalDirectory(ctx, machine, r.DefaultDirectory(ctx, machine), "", home)
}
