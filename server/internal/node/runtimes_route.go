package node

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Where a start's launcher runs: the Antigravity companion a start names (host agy), a runtime that offers the
// launcher, or a terminal (runtimeOf).

// runtimeOfIn resolves an explicitly selected AGY companion before the default lookup.
func (n *Node) runtimeOfIn(ctx context.Context, name string) *runtimeConn {
	if assistantLauncherPurpose(ctx) {
		return n.assistantRuntime(name)
	}
	runtime, _ := n.startRuntime(name)
	return runtime
}

// agyRuntimeConnected: a start naming host agy has a companion to go to (runtimeOfIn's), a connected agy runtime.
func (n *Node) agyRuntimeConnected() bool {
	runtimes := n.runtimes
	if runtimes == nil {
		return false
	}
	runtimes.mu.Lock()
	defer runtimes.mu.Unlock()
	return runtimes.byRuntime(agyAgent) != nil
}

// launcherDriver is the driver that answers for launcher name whichever conversation asks (its models, its commands): its
// CLI's, or the runtime that brought the launcher. declared is the hub's word for the CLI of one hub.json names. nil
// while it is not connected.
func (n *Node) launcherDriver(name, declared string) *runtimeConn {
	if id := n.structuredLauncher(name, declared); id != "" {
		h, _ := n.structuredRuntime(id, name)
		return h
	}
	h, _ := n.startRuntime(name)
	return h
}

// runtimeLauncherModelsIn is runtimeLauncherModels for a start in ctx (runtimeOfIn): the advertisement of the runtime
// that runs the launcher there; false when none does.
func (n *Node) runtimeLauncherModelsIn(ctx context.Context, name string) (proto.LauncherModels, bool) {
	return launcherModelsOf(n.runtimeOfIn(ctx, name), name)
}

// agentKindOf is the CLI launcher name starts, the node's one answer to that: what the caller said (the hub's word, from
// the form or a task), else a launcher kept in Persona's agent, else the login shell's word for it, else what its name
// says (harnesspolicy.NamedCLI).
func (n *Node) agentKindOf(name, given string) string {
	if given != "" {
		return given
	}
	if m, ok := n.managedLauncher(name); ok {
		return m.AgentType()
	}
	launcherCache.Lock()
	defer launcherCache.Unlock()
	for _, l := range launcherCache.list {
		if l.Name == name && l.Agent != "" {
			return l.Agent
		}
	}
	return harnesspolicy.NamedCLI(name)
}
