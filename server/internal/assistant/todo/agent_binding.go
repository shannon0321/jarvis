package todo

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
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

type AgentSeatStore interface {
	ReplaceTodoAgent(context.Context, managerstore.TodoAgentRow, []managerstore.TodoAgentRow, bool) error
}

// ReplaceAgent publishes one membership handoff under the same write order as BindAgent. next may have joined the to-do
// through its workspace before its launch answered: the handoff takes that link over. A previous link that ended
// meanwhile is left as it is, so each generation is released once.
func (b *Book) ReplaceAgent(ctx context.Context, store AgentSeatStore, id string, next TodoAgent, previous []TodoAgent, allowDone bool) (bool, error) {
	q := b.Read()
	t := q.Item(id)
	if t == nil || t.DoneAt != nil && !allowDone {
		q.Close()
		if t == nil {
			return false, managerstore.ErrTodoNotFound
		}
		return false, managerstore.ErrTodoCompleted
	}
	if owner := q.ActiveOwner([2]string{next.MachineID, next.SessionID}); owner != "" && owner != id {
		if on := q.Item(owner); on != nil && on.DoneAt == nil { // finished work holds nobody
			q.Close()
			return false, managerstore.ErrTodoAgentAssigned
		}
	}
	rows := make([]managerstore.TodoAgentRow, 0, len(previous))
	leaving := make([]TodoAgent, 0, len(previous))
	for _, current := range t.Agents {
		if current.Active() && slices.ContainsFunc(previous, current.sameLink) {
			leaving = append(leaving, current)
			rows = append(rows, managerstore.TodoAgentRow{MachineID: current.MachineID, SessionID: current.SessionID, LinkedAt: current.LinkedAt})
		}
	}
	if len(leaving) == 1 {
		next.Assignment = leaving[0].Assignment
	}
	q.Close()
	if store != nil {
		row := managerstore.TodoAgentRow{TodoID: id, MachineID: next.MachineID, SessionID: next.SessionID,
			Title: next.Title, Cwd: next.Cwd, Agent: next.Agent, Source: next.Source, Via: next.Via, LinkedAt: next.LinkedAt}
		if err := store.ReplaceTodoAgent(ctx, row, rows, allowDone); err != nil {
			return false, err
		}
	}
	_, leaderChanged, err := b.publishAgentLink(id, next, false, leaving...)
	return leaderChanged, err
}

// sameLink reports whether other is this very link of the Agent, not an earlier or later one.
func (a TodoAgent) sameLink(other TodoAgent) bool {
	return a.MachineID == other.MachineID && a.SessionID == other.SessionID && a.LinkedAt.Equal(other.LinkedAt)
}

// HoldsSeat reports whether link's Agent is on the to-do as link says, with none of the links it replaces left.
func (t Todo) HoldsSeat(link TodoAgent, previous []TodoAgent) bool {
	held := false
	for _, a := range t.Agents {
		switch {
		case !a.Active():
		case a.MachineID == link.MachineID && a.SessionID == link.SessionID:
			held = a.Source == link.Source && a.Via == link.Via
		case slices.ContainsFunc(previous, a.sameLink):
			return false
		}
	}
	return held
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
			return false, false, managerstore.ErrTodoNotFound
		}
		if target.Done && policy != LinkFinishedAgent {
			return false, false, managerstore.ErrTodoCompleted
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
	if !a.Active() || link.Assignment != nil {
		a.Assignment = link.Assignment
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

func (b *Book) publishAgentLink(todoID string, agent TodoAgent, onlyUnassigned bool, previous ...TodoAgent) (bool, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if onlyUnassigned {
		for id, other := range b.todos {
			for _, member := range other.Agents {
				if member.MachineID == agent.MachineID && member.SessionID == agent.SessionID && member.ReleasedAt == nil {
					if id == todoID {
						return false, false, nil
					}
					return false, false, managerstore.ErrTodoAgentAssigned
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
		for _, old := range previous {
			for i := range target.Agents {
				a := &target.Agents[i]
				if a.MachineID == old.MachineID && a.SessionID == old.SessionID {
					a.ReleasedAt = &agent.LinkedAt
					leaderChanged = leaderChanged || a.Source == SourceLeader
					key := [2]string{a.MachineID, a.SessionID}
					if b.activeBySession[key] == todoID {
						delete(b.activeBySession, key)
					}
					break
				}
			}
		}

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
