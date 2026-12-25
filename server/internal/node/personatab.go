package node

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/host"
)

// Every tab Persona opens for an agent is marked with personaTabToken (herdr keeps a pane's metadata tokens until the
// pane goes; a herdr restart drops them). When the agent exits — by itself, by /exit, or stopped by Persona
// (retire.go) — the tab stays with the shell it ran in (#4754, docs/integrations/engines.md "Agents run in a
// terminal"), for the user to read and Resume in, until it has sat unchanged for the grace period: then the node
// closes it (finished_close.go, #10111), on herdr only a tab with this mark. The mark names the session the terminal was
// opened for.

// personaTabToken marks a pane Persona opened for an agent; its value is the session id when the start knew it.
const personaTabToken = "persona_tab"

// personaWorktreeToken marks the first shell of a worktree workspace the assistant made for an Agent (#10624): the
// engine opens it with the workspace, and the Agent runs in a tab beside it. The grace-period close takes it once
// every other pane of its workspace is a finished Agent terminal (finished_close.go).
const personaWorktreeToken = "persona_worktree"

// markPersonaTab marks pane as one Persona opened for session id (empty when not known yet).
func markPersonaTab(ctx context.Context, launch host.Launcher, pane host.PaneRef, id string) {
	r, ok := launch.(host.MetadataReporter)
	if !ok || pane.ID == "" {
		return
	}
	if id == "" {
		id = "agent"
	}
	_ = r.ReportMetadata(ctx, pane, "persona", map[string]*string{personaTabToken: &id})
}

type agentWorktreeKey struct{}

// withAgentWorktree says whether the worktree.create this ctx carries is the assistant's, for an Agent (for_agent).
func withAgentWorktree(ctx context.Context, forAgent bool) context.Context {
	if !forAgent {
		return ctx
	}
	return context.WithValue(ctx, agentWorktreeKey{}, true)
}

// markWorktreeShell marks the first shell of a worktree the assistant made for an Agent (withAgentWorktree) as
// Persona's: herdr's persona_worktree token, or, on an engine without tokens, the node's in-memory record. A worktree
// the user makes, or one with no first pane, is left unmarked.
func (n *Node) markWorktreeShell(ctx context.Context, h host.Host, created *host.Created) {
	if on, _ := ctx.Value(agentWorktreeKey{}).(bool); !on || created == nil || created.Pane.ID == "" {
		return
	}
	if r, ok := h.(host.MetadataReporter); ok {
		mark := "1"
		_ = r.ReportMetadata(ctx, created.Pane, "persona", map[string]*string{personaWorktreeToken: &mark})
	}
}

// closeWorktreeShells closes the first shell of an Agent's worktree in workspace ws (markWorktreeShell) once the
// Agent's own tab (keep) is open there: an empty tab next to the Agent's otherwise stays until the Agent finishes
// (finishedPanes). Only a shell worktreeShellLocked still passes (no Agent in it or bound to it, nobody watching it) of
// the host's last snapshot is closed; a failed close leaves it for finishedPanes.
func (n *Node) closeWorktreeShells(ctx context.Context, launch host.Launcher, ws, keep string) {
	h, ok := launch.(host.Host)
	if !ok {
		return
	}
	org, ok := h.(host.Organizer)
	if !ok {
		return
	}
	_, marks := h.(host.MetadataReporter)
	var shells []host.Agent
	n.mu.Lock()
	inUse := map[string]bool{}
	for _, a := range n.agents {
		inUse[a.PaneID] = true
	}
	for _, p := range n.layouts[h.Kind()].panes {
		if p.WorkspaceID == ws && p.PaneID != "" && p.PaneID != keep && n.worktreeShellLocked(p, marks, inUse) {
			shells = append(shells, p)
		}
	}
	n.mu.Unlock()
	for _, p := range shells {
		_ = org.Close(ctx, n.hosts.Ref(p.PaneID), p.WorkspaceID, p.TabID)
	}
}
