package todo

import (
	"context"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"slices"
	"time"
)

// WorkspaceLinksToKeep returns the links of to-do id through space key (computer machine) whose directory is in an assistant space
// (identity.InSpace: any space counts, which only keeps more), kept at at: a space's unlink, move or void, which deletes
// the others, keeps them, in its own write (managerstore.KeptLinks), so what the to-do had stays told (todoVerdicts). The caller holds the write order.
func (b *Book) WorkspaceLinksToKeep(id, machine, key string, at time.Time) managerstore.KeptLinks {
	keep := managerstore.KeptLinks{At: at}
	todoRead := b.Read()
	if t := todoRead.Item(id); t != nil {
		for _, a := range t.Agents {
			if a.Source == "space" && a.Via == key && a.MachineID == machine && identity.InSpace(a.Cwd) {
				keep.Sessions = append(keep.Sessions, a.SessionID)
			}
		}
	}
	todoRead.Close()
	return keep
}

// KeepWorkspaceLinks takes to-do id's links keep names through space key off the space in memory once the store kept
// them: released and dismissed as a run taken off by hand is (the apps' row leaves them out, as it now has no such
// run). The caller holds the to-dos' lock.
func (w Edit) KeepWorkspaceLinks(id, machine, key string, keep managerstore.KeptLinks) {
	t := w.Item(id)
	if t == nil || len(keep.Sessions) == 0 {
		return
	}
	at := keep.At
	for i := range t.Agents {
		a := &t.Agents[i]
		if a.Source != "space" || a.Via != key || a.MachineID != machine || !slices.Contains(keep.Sessions, a.SessionID) {
			continue
		}
		a.Source, a.Via = "manual", ""
		if a.ReleasedAt == nil {
			a.ReleasedAt = &at
		}
		if a.DismissedAt == nil {
			a.DismissedAt = &at
		}
		if run := [2]string{machine, a.SessionID}; w.ActiveOwner(run) == id {
			w.DeactivateAgent(run)
		}
	}
}

// WorkspaceStore commits workspace ownership using the current Todo store.
type WorkspaceStore interface {
	LinkTodoSpace(ctx context.Context, todoID, machineID, space string, linkedAt time.Time, keep managerstore.KeptLinks) (string, error)
	UnlinkTodoSpace(ctx context.Context, todoID, machineID, space string, keep managerstore.KeptLinks) error
}

// LinkWorkspace commits the move and publishes the workspace and agent indexes.
// Its return value identifies the link generation for a later session scan.
func (b *Book) LinkWorkspace(ctx context.Context, store func() WorkspaceStore, todoID, mid, space string) (time.Time, error) {
	finishTodoWrite := b.BeginWrite()
	defer finishTodoWrite()
	now := time.Now().UTC()
	spKey := SpaceKey(mid, space)

	var oldTodoID string
	// Preserve the previous owner's links in assistant spaces in the same commit.
	todoRead := b.Read()
	holder := todoRead.WorkspaceOwner(spKey)
	todoRead.Close()
	var keep managerstore.KeptLinks
	if holder != "" && holder != todoID {
		keep = b.WorkspaceLinksToKeep(holder, mid, spKey, now)
	}
	if st := store(); st != nil {
		var err error
		oldTodoID, err = st.LinkTodoSpace(ctx, todoID, mid, space, now, keep)
		if err != nil {
			return time.Time{}, err
		}
	} else {
		todoRead := b.Read()
		t, ok := todoRead.Find(todoID)
		if ok {
			if oldID, has := todoRead.FindWorkspaceOwner(spKey); has && oldID != todoID {
				oldTodoID = oldID
			}
		}
		done := ok && t.DoneAt != nil
		todoRead.Close()
		if !ok {
			return time.Time{}, managerstore.ErrTodoNotFound
		}
		if done {
			return time.Time{}, managerstore.ErrTodoCompleted
		}
	}

	todoEdit := b.Edit()
	// Clean up from old todo if space belonged to another todo
	if oldTodoID != "" && oldTodoID != todoID {
		if oldTodoID == holder {
			todoEdit.KeepWorkspaceLinks(oldTodoID, mid, spKey, keep)
		}
		if oldT, ok := todoEdit.Find(oldTodoID); ok {
			var keptSpaces []TodoSpace
			for _, sp := range oldT.Spaces {
				if !(sp.MachineID == mid && sp.Space == space) {
					keptSpaces = append(keptSpaces, sp)
				}
			}
			oldT.Spaces = keptSpaces
			var keptAgents []TodoAgent
			for _, a := range oldT.Agents {
				if a.Source == "space" && a.Via == spKey {
					if todoEdit.ActiveOwner([2]string{a.MachineID, a.SessionID}) == oldTodoID {
						todoEdit.DeactivateAgent([2]string{a.MachineID, a.SessionID})
					}
					continue
				}
				keptAgents = append(keptAgents, a)
			}
			oldT.Agents = keptAgents
			oldT.UpdatedAt = now
		}
	}

	// Add or update in target todo
	if target := todoEdit.Item(todoID); target != nil {
		spFound := false
		for i := range target.Spaces {
			if target.Spaces[i].MachineID == mid && target.Spaces[i].Space == space {
				target.Spaces[i].LinkedAt = now
				spFound = true
				break
			}
		}
		if !spFound {
			target.Spaces = append(target.Spaces, TodoSpace{MachineID: mid, Space: space, LinkedAt: now})
		}
		todoEdit.BindWorkspace(spKey, todoID)
		target.UpdatedAt = now
	}
	todoEdit.Close()

	return now, nil
}

// UnlinkWorkspace commits the removal before retiring its workspace memberships.
func (b *Book) UnlinkWorkspace(ctx context.Context, store func() WorkspaceStore, todoID, mid, space string) error {
	finishTodoWrite := b.BeginWrite()
	defer finishTodoWrite()
	spKey := SpaceKey(mid, space)

	todoRead := b.Read()
	t, ok := todoRead.Find(todoID)
	spFound := false
	if ok {
		for _, sp := range t.Spaces {
			if sp.MachineID == mid && sp.Space == space {
				spFound = true
				break
			}
		}
	}
	todoRead.Close()
	if !spFound {
		return managerstore.ErrTodoNotFound
	}
	now := time.Now().UTC()
	keep := b.WorkspaceLinksToKeep(todoID, mid, spKey, now) // they stay, in the same write

	if st := store(); st != nil {
		if err := st.UnlinkTodoSpace(ctx, todoID, mid, space, keep); err != nil {
			return err
		}
	}

	todoEdit := b.Edit()
	todoEdit.KeepWorkspaceLinks(todoID, mid, spKey, keep)
	if cur, ok := todoEdit.Find(todoID); ok {
		var keptSpaces []TodoSpace
		for _, sp := range cur.Spaces {
			if !(sp.MachineID == mid && sp.Space == space) {
				keptSpaces = append(keptSpaces, sp)
			}
		}
		cur.Spaces = keptSpaces
		todoEdit.UnbindWorkspace(spKey)

		var keptAgents []TodoAgent
		for _, a := range cur.Agents {
			if a.Source == "space" && a.Via == spKey {
				if actTid, ok := todoEdit.FindActiveOwner([2]string{a.MachineID, a.SessionID}); ok && actTid == todoID {
					todoEdit.DeactivateAgent([2]string{a.MachineID, a.SessionID})
				}
				continue
			}
			keptAgents = append(keptAgents, a)
		}
		cur.Agents = keptAgents
		cur.UpdatedAt = now
	}
	todoEdit.Close()

	return nil
}
