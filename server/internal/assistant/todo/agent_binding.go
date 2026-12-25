package todo

import (
	"cmp"
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/identity"
)

type AgentLinkPolicy uint8

const (
	MoveAgent AgentLinkPolicy = iota
	AttachAgent
	LinkFinishedAgent
)

// AgentLinkStore commits an explicit membership in the existing Todo store.
type AgentLinkStore interface {
	AttachUnassignedTodoAgent(ctx context.Context, todoID, machineID, sessionID, title, cwd, agent string, linkedAt time.Time) (bool, error)
	LinkTodoAgentWithSource(ctx context.Context, todoID, machineID, sessionID, title, cwd, agent, startError, source, via string, linkedAt time.Time) ([]string, error)
	LinkTodoAgentOfDoneTask(ctx context.Context, todoID, machineID, sessionID, title, cwd, agent, startError, source, via string, linkedAt time.Time) ([]string, error)
}

type agentLinkTarget struct {
	Exists, Done bool
	WorkspaceCwd string
}

// BindAgent commits the explicit membership before publishing it. The caller
// holds the write order when the operation composes with another domain.
func (b *Book) BindAgent(ctx context.Context, store AgentLinkStore, id string, agent TodoAgent, policy AgentLinkPolicy) (bool, bool, error) {
	findWorkspace := agent.Cwd != "" && !identity.InSpace(agent.Cwd)
	var target agentLinkTarget
	if store == nil || findWorkspace {
		target = b.agentLinkTargetFor(id, agent, findWorkspace)
		agent.Cwd = cmp.Or(target.WorkspaceCwd, agent.Cwd)
	}
	if store == nil {
		if !target.Exists {
			return false, false, db.ErrTodoNotFound
		}
		if target.Done && policy != LinkFinishedAgent {
			return false, false, db.ErrTodoCompleted
		}
	} else if policy == AttachAgent {
		changed, err := store.AttachUnassignedTodoAgent(ctx, id, agent.MachineID, agent.SessionID, agent.Title, agent.Cwd, agent.Agent, agent.LinkedAt)
		if err != nil || !changed {
			return false, false, err
		}
	} else {
		link := store.LinkTodoAgentWithSource
		if policy == LinkFinishedAgent {
			link = store.LinkTodoAgentOfDoneTask
		}
		if _, err := link(ctx, id, agent.MachineID, agent.SessionID, agent.Title, agent.Cwd, agent.Agent,
			agent.StartError, agent.Source, agent.Via, agent.LinkedAt); err != nil {
			return false, false, err
		}
	}
	return b.publishAgentLink(id, agent, store == nil && policy == AttachAgent)
}

// Relink preserves the stored snapshot fields that the latest session report omitted.
func (a *TodoAgent) Relink(link TodoAgent) {
	if !a.Active() {
		a.Assignment = nil
	}
	a.ReleasedAt, a.DismissedAt = nil, nil
	a.Source, a.Via, a.LinkedAt = link.Source, link.Via, link.LinkedAt
	a.Title = cmp.Or(link.Title, a.Title)
	a.Cwd = cmp.Or(link.Cwd, a.Cwd)
	a.Agent = cmp.Or(link.Agent, a.Agent)
	a.StartError = cmp.Or(link.StartError, a.StartError)
}

func (b *Book) agentLinkTargetFor(todoID string, agent TodoAgent, findWorkspace bool) agentLinkTarget {
	b.mu.RLock()
	defer b.mu.RUnlock()
	t := b.todos[todoID]
	if t == nil {
		return agentLinkTarget{}
	}
	target := agentLinkTarget{Exists: true, Done: t.DoneAt != nil}
	if findWorkspace {
		for _, a := range t.Agents {
			if a.MachineID == agent.MachineID && a.SessionID == agent.SessionID && identity.InSpace(a.Cwd) {
				target.WorkspaceCwd = a.Cwd
			}
		}
	}
	return target
}

func (b *Book) publishAgentLink(todoID string, agent TodoAgent, onlyUnassigned bool) (bool, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if onlyUnassigned {
		for id, other := range b.todos {
			for _, member := range other.Agents {
				if member.MachineID == agent.MachineID && member.SessionID == agent.SessionID && member.ReleasedAt == nil {
					if id == todoID {
						return false, false, nil
					}
					return false, false, db.ErrTodoAgentAssigned
				}
			}
		}
	}
	leaderChanged := agent.Source == SourceLeader
	// mark active rows in all other todos (including completed) as released
	for oid, other := range b.todos {
		if oid != todoID {
			for i := range other.Agents {
				if other.Agents[i].MachineID == agent.MachineID && other.Agents[i].SessionID == agent.SessionID && other.Agents[i].ReleasedAt == nil {
					leaderChanged = leaderChanged || other.Agents[i].Source == SourceLeader
					other.Agents[i].ReleasedAt = &agent.LinkedAt
					other.UpdatedAt = agent.LinkedAt
				}
			}
		}
	}

	if target, ok := b.todos[todoID]; ok {
		found := false
		for i := range target.Agents {
			if target.Agents[i].MachineID == agent.MachineID && target.Agents[i].SessionID == agent.SessionID {
				leaderChanged = leaderChanged || target.Agents[i].Source == SourceLeader
				target.Agents[i].Relink(agent)
				found = true
				break
			}
		}
		if !found {
			target.Agents = append(target.Agents, agent)
		}
		target.UpdatedAt = agent.LinkedAt
		if target.FailedStart() && agent.Starts() { // as the store left it
			target.StartError, target.StartFailedAt, target.ReopenedAt = "", nil, &agent.LinkedAt
		}
		if target.DoneAt == nil { // as during restoration: only an open todo's agents work for it
			b.activeBySession[[2]string{agent.MachineID, agent.SessionID}] = todoID
		}
	}
	return true, leaderChanged, nil
}

// BindWorkspaceAgent discards a session scan if its workspace link was moved,
// unlinked or replaced while the scan was in flight.
func (b *Book) BindWorkspaceAgent(ctx context.Context, store func() AgentLinkStore, id string, link TodoAgent, linkedAt time.Time) (bool, bool, error) {
	finish := b.BeginWrite()
	defer finish()
	q := b.Read()
	current := q.WorkspaceLinkCurrent(id, link.Via, linkedAt)
	alreadyLinked := q.ActiveOwner([2]string{link.MachineID, link.SessionID}) == id
	q.Close()
	if !current || alreadyLinked {
		return false, false, nil
	}
	link.LinkedAt = time.Now().UTC()
	return b.BindAgent(ctx, store(), id, link, MoveAgent)
}

// DismissAgent publishes a durable unlink while retaining its membership history.
func (w Edit) DismissAgent(todoID, mid, sid string, now time.Time) (string, bool) {
	var unlinkedCwd string
	leaderUnlinked := false
	if target, ok := w.Find(todoID); ok {
		for i := range target.Agents {
			if target.Agents[i].MachineID == mid && target.Agents[i].SessionID == sid {
				unlinkedCwd = target.Agents[i].Cwd
				leaderUnlinked = target.Agents[i].Source == SourceLeader
				target.Agents[i].ReleasedAt = &now
				target.Agents[i].DismissedAt = &now
				break
			}
		}
		target.UpdatedAt = now
	}
	if curTid, ok := w.FindActiveOwner([2]string{mid, sid}); ok && curTid == todoID {
		w.DeactivateAgent([2]string{mid, sid})
	}
	return unlinkedCwd, leaderUnlinked
}
