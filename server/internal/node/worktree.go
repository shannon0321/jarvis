package node

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/node/machine"
	"github.com/shannon0321/jarvis/server/internal/proto"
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
	_ = h.n.refreshHosts(ctx, terminal)
}

type machineCheckoutAgents struct{ n *Node }

func (a machineCheckoutAgents) Refresh(ctx context.Context) error {
	return a.n.refreshHostInventory(ctx, true)
}
func (a machineCheckoutAgents) LiveDirectories() []string {
	var dirs []string
	a.n.mu.Lock()
	for _, agent := range a.n.agents {
		if agent.AgentStatus != proto.StatusOffline {
			dirs = append(dirs, agent.Cwd)
		}
	}
	for _, proc := range a.n.procs {
		dirs = append(dirs, proc.cwd)
	}
	a.n.mu.Unlock()
	for _, start := range a.n.starts.listed(nil) {
		if start.Starting {
			dirs = append(dirs, start.Cwd)
		}
	}
	for _, session := range a.n.runtimes.appendSessions(nil) {
		if session.Status != proto.StatusOffline {
			dirs = append(dirs, session.Cwd)
		}
	}
	return dirs
}

func (a machineCheckoutAgents) Spaces() []host.Space {
	a.n.mu.Lock()
	defer a.n.mu.Unlock()
	var spaces []host.Space
	for _, layout := range a.n.layouts {
		for _, space := range layout.spaces {
			spaces = append(spaces, space)
		}
	}
	return spaces
}

func (n *Node) agentRunsIn(dir string) bool { return n.machineService().AgentRunsIn(dir) }

func (n *Node) portableWorktreeLinks(dir string) { n.machineService().MakeWorktreeLinksPortable(dir) }

func canWorktree(h host.Host) bool  { return machine.CanWorktree(h) }
func worktreeTop(dir string) string { return machine.WorktreeTop(dir) }
