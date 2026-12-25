package todo

import (
	"context"
	"time"
)

// AutoLink identifies the provisional membership and the links it replaced.
type AutoLink struct {
	TodoID   string
	Agent    TodoAgent
	Released []string
}

// undoAutoLink takes back in memory an automatic link the store did not keep (b.mu held): only while its entry is
// still the one item made (same LinkedAt, not dismissed). Then the entry goes, also when a hand link to another todo
// released it meanwhile (#2704), and the agent's active todo with it if that is still item's. One relinked by hand since
// has another LinkedAt and stays, with its active todo; one the user dismissed stays too (the unlink cleared that
// already). The links on done todos it released come back while the agent is linked to no todo (#2904): a link by
// hand since released them in the store as well. True when memory changed.
func (w Edit) undoAutoLink(item AutoLink, now time.Time) bool {
	b := w.book
	key := [2]string{item.Agent.MachineID, item.Agent.SessionID}
	changed := false
	if target, ok := b.todos[item.TodoID]; ok {
		kept := target.Agents[:0:0]
		for _, a := range target.Agents {
			if a.MachineID == item.Agent.MachineID && a.SessionID == item.Agent.SessionID && a.LinkedAt.Equal(item.Agent.LinkedAt) && a.DismissedAt == nil {
				continue
			}
			kept = append(kept, a)
		}
		if len(kept) != len(target.Agents) {
			target.Agents = kept
			target.UpdatedAt = now
			if b.activeBySession[key] == item.TodoID {
				delete(b.activeBySession, key)
			}
			changed = true
		}
	}
	if len(item.Released) == 0 || b.linkedNow(key) {
		return changed
	}
	for _, id := range item.Released {
		t := b.todos[id]
		if t == nil {
			continue
		}
		for i := range t.Agents {
			a := &t.Agents[i]
			if a.MachineID == key[0] && a.SessionID == key[1] && a.DismissedAt == nil && a.ReleasedAt != nil && a.ReleasedAt.Equal(item.Agent.LinkedAt) {
				a.ReleasedAt = nil
				t.UpdatedAt = now
				if t.DoneAt == nil { // reopened meanwhile: it works for it again
					b.activeBySession[key] = t.ID
				}
				changed = true
			}
		}
	}
	return changed
}

// linkedNow: the agent has a link that is neither released nor dismissed, on any todo (b.mu held).
func (b *Book) linkedNow(key [2]string) bool {
	for _, t := range b.todos {
		for _, a := range t.Agents {
			if a.MachineID == key[0] && a.SessionID == key[1] && a.ReleasedAt == nil && a.DismissedAt == nil {
				return true
			}
		}
	}
	return false
}

// ProvisionAgent links an unassigned session for immediate inventory readers.
// The caller retains the write order and queues the returned link for storage.
func (w Edit) ProvisionAgent(id string, agent TodoAgent) (AutoLink, bool) {
	target := w.Item(id)
	for _, a := range target.Agents {
		if a.MachineID == agent.MachineID && a.SessionID == agent.SessionID {
			return AutoLink{}, false
		}
	}
	link := AutoLink{TodoID: id, Agent: agent}
	for otherID, other := range w.Entries() {
		for i := range other.Agents {
			if a := &other.Agents[i]; a.MachineID == agent.MachineID && a.SessionID == agent.SessionID && a.ReleasedAt == nil {
				a.ReleasedAt = &agent.LinkedAt
				other.UpdatedAt = agent.LinkedAt
				link.Released = append(link.Released, otherID)
			}
		}
	}
	target.Agents = append(target.Agents, agent)
	w.ActivateAgent([2]string{agent.MachineID, agent.SessionID}, id)
	target.UpdatedAt = agent.LinkedAt
	return link, true
}

type AutoLinkStore interface {
	AutoLinkUnlinkedTodoAgent(ctx context.Context, todoID, machineID, sessionID, title, cwd, agent, startError, source, via string, linkedAt time.Time) (bool, []string, error)
}

type AutoLinkResult struct {
	Inserted     bool
	Undone       bool
	StoreRefused bool
}

// CommitProvisionalAgent keeps the provisional membership only if the durable
// store accepts it. A workspace link rechecks its exact membership generation
// under the same write order before it can reach the store.
func (b *Book) CommitProvisionalAgent(ctx context.Context, store AutoLinkStore, item AutoLink) (AutoLinkResult, error) {
	finish := b.BeginWrite()
	defer finish()
	agent := item.Agent
	if agent.Source == "space" {
		q := b.Read()
		via, current := q.currentProvisionalWorkspace(item)
		q.Close()
		if !current {
			edit := b.Edit()
			defer edit.Close()
			return AutoLinkResult{Undone: edit.undoAutoLink(item, time.Now().UTC())}, nil
		}
		agent.Via = via
	}
	inserted, _, err := store.AutoLinkUnlinkedTodoAgent(ctx, item.TodoID, agent.MachineID, agent.SessionID,
		agent.Title, agent.Cwd, agent.Agent, agent.StartError, agent.Source, agent.Via, agent.LinkedAt)
	if err == nil && inserted {
		return AutoLinkResult{Inserted: true}, nil
	}
	edit := b.Edit()
	defer edit.Close()
	return AutoLinkResult{StoreRefused: true, Undone: edit.undoAutoLink(item, time.Now().UTC())}, err
}

func (q Inventory) currentProvisionalWorkspace(item AutoLink) (string, bool) {
	link := item.Agent
	if target := q.Item(item.TodoID); target != nil {
		for _, a := range target.Agents {
			if a.MachineID == link.MachineID && a.SessionID == link.SessionID && a.LinkedAt.Equal(link.LinkedAt) &&
				a.Active() && a.Source == "space" && q.WorkspaceOwner(a.Via) == item.TodoID {
				return a.Via, true
			}
		}
	}
	return "", false
}
