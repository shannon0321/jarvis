package node

import (
	"context"
	"maps"

	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/node/machine"
)

type spaceDirectory struct {
	workspace, cwd string
	fallback       bool
}

type machineWorktreeHosts struct{ n *Node }

func (h machineWorktreeHosts) Host(kind string) (host.Host, error) {
	return h.n.hostOfKind(kind)
}

func (h machineWorktreeHosts) WorkspacePath(ctx context.Context, workspace, kind string) (string, error) {
	return h.n.gitDirOf(ctx, "", workspace, kind)
}

func (h machineWorktreeHosts) GitPath(cwd string) (string, error) { return h.n.gitDir(cwd) }

func (machineWorktreeHosts) Directories(ctx context.Context, h host.Host) ([]machine.WorkspaceDirectory, bool, error) {
	source, ok := h.(interface {
		directorySpaces(context.Context) ([]spaceDirectory, error)
	})
	if !ok {
		return nil, false, nil
	}
	local, err := source.directorySpaces(ctx)
	dirs := make([]machine.WorkspaceDirectory, 0, len(local))
	for _, d := range local {
		dirs = append(dirs, machine.WorkspaceDirectory{Workspace: d.workspace, Cwd: d.cwd, Fallback: d.fallback})
	}
	return dirs, true, err
}

func (machineWorktreeHosts) SupportsCheckoutOnly(h host.Host) bool {
	_, ok := h.(*herdrHost)
	return ok
}

func (h machineWorktreeHosts) WorkspaceOpened(ctx context.Context, terminal host.Host, created *host.Created) {
	h.n.markWorktreeShell(ctx, terminal, created)
	_ = h.n.refreshHosts(ctx, terminal)
}

type machineCheckoutAgents struct{ n *Node }

func (a machineCheckoutAgents) Refresh(ctx context.Context) error {
	return a.n.refreshHostInventory(ctx, true)
}
func (a machineCheckoutAgents) Snapshot() map[string]host.Agent {
	a.n.mu.Lock()
	defer a.n.mu.Unlock()
	return maps.Clone(a.n.agents)
}

func (n *Node) agentRunsIn(dir string) bool { return n.machineService().AgentRunsIn(dir) }

func (n *Node) portableWorktreeLinks(dir string) { n.machineService().MakeWorktreeLinksPortable(dir) }

func canWorktree(h host.Host) bool  { return machine.CanWorktree(h) }
func worktreeTop(dir string) string { return machine.WorktreeTop(dir) }
