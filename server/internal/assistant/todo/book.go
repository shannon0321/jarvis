package todo

import (
	"iter"
	"maps"
	"sync"
	"time"
)

// Book owns the in-memory Todo inventory, its membership indexes and the order
// in which durable writes become visible to readers.
type Book struct {
	mu                  sync.RWMutex
	writing             sync.Mutex
	loaded              bool
	todos               map[string]*Todo
	deletedRequestGates map[string]bool
	activeBySession     map[[2]string]string
	snapshotSyncing     map[[2]string]bool
	spacesByKey         map[string]string
	botmux              map[string]botmuxSeen
}

// BeginWrite serializes a durable mutation from validation through publication.
// The returned function ends the write before callers notify peers.
func (b *Book) BeginWrite() func() {
	b.writing.Lock()
	return b.writing.Unlock
}

// Read pins one coherent inventory generation while a query forms its result.
func (b *Book) Read() Inventory {
	b.mu.RLock()
	return Inventory{b}
}

// Inventory is a read held until Close. Entries are borrowed inside that scope
// and must be copied before leaving it.
type Inventory struct{ book *Book }

func (q Inventory) Close()                            { q.book.mu.RUnlock() }
func (q Inventory) Find(id string) (*Todo, bool)      { t, ok := q.book.todos[id]; return t, ok }
func (q Inventory) Item(id string) *Todo              { return q.book.todos[id] }
func (q Inventory) Entries() iter.Seq2[string, *Todo] { return maps.All(q.book.todos) }
func (q Inventory) Count() int                        { return len(q.book.todos) }
func (q Inventory) Loaded() bool                      { return q.book.loaded }
func (q Inventory) WorkspaceOwner(key string) string  { return q.book.spacesByKey[key] }
func (q Inventory) FindWorkspaceOwner(key string) (string, bool) {
	id, ok := q.book.spacesByKey[key]
	return id, ok
}
func (q Inventory) ActiveOwner(key [2]string) string { return q.book.activeBySession[key] }
func (q Inventory) FindActiveOwner(key [2]string) (string, bool) {
	id, ok := q.book.activeBySession[key]
	return id, ok
}
func (q Inventory) ActiveOwners() iter.Seq2[[2]string, string] {
	return maps.All(q.book.activeBySession)
}
func (q Inventory) DeletedRequestGate(id string) bool  { return q.book.deletedRequestGates[id] }
func (q Inventory) SyncingSnapshot(key [2]string) bool { return q.book.snapshotSyncing[key] }

// Edit starts an atomic publication to the inventory. Durable changes first
// enter BeginWrite and acquire Edit only after the store commits.
func (b *Book) Edit() Edit {
	b.mu.Lock()
	return Edit{Inventory{b}}
}

type Edit struct{ Inventory }

func (w Edit) Close() { w.book.mu.Unlock() }
func (w Edit) Put(id string, t *Todo) {
	w.book.initInventory()
	w.book.todos[id] = t
}
func (w Edit) Delete(id string) { delete(w.book.todos, id) }
func (w Edit) BindWorkspace(key, id string) {
	w.book.initInventory()
	w.book.spacesByKey[key] = id
}
func (w Edit) UnbindWorkspace(key string) { delete(w.book.spacesByKey, key) }
func (w Edit) ActivateAgent(key [2]string, id string) {
	w.book.initInventory()
	w.book.activeBySession[key] = id
}
func (w Edit) DeactivateAgent(key [2]string) { delete(w.book.activeBySession, key) }
func (w Edit) SetLoaded(loaded bool) {
	w.book.initInventory()
	w.book.loaded = loaded
}
func (w Edit) SetSnapshotSyncing(key [2]string, pending bool) {
	if pending {
		w.book.snapshotSyncing[key] = true
	} else {
		delete(w.book.snapshotSyncing, key)
	}
}
func (w Edit) MarkDeletedRequestGate(id string) {
	if w.book.deletedRequestGates == nil {
		w.book.deletedRequestGates = make(map[string]bool)
	}
	w.book.deletedRequestGates[id] = true
}

// Snapshot copies the current item while its generation is pinned.
func (b *Book) Snapshot(id string) (Todo, bool) {
	q := b.Read()
	defer q.Close()
	if t := q.Item(id); t != nil {
		return Snapshot(t), true
	}
	return Todo{}, false
}

// SpaceKey computes the unified space key string ("machineID/space").
func SpaceKey(machineID, space string) string {
	if machineID == "" || space == "" {
		return ""
	}
	return machineID + "/" + space
}

func (b *Book) Loaded() bool {
	q := b.Read()
	defer q.Close()
	return q.Loaded()
}

func (b *Book) initInventory() {
	if b.todos == nil {
		b.todos = make(map[string]*Todo)
		b.activeBySession = make(map[[2]string]string)
		b.spacesByKey = make(map[string]string)
	}
	if b.snapshotSyncing == nil {
		b.snapshotSyncing = make(map[[2]string]bool)
	}
}

func (q Inventory) WorkspaceLinkCurrent(id, key string, linkedAt time.Time) bool {
	if t := q.Item(id); t != nil && q.WorkspaceOwner(key) == id {
		for _, sp := range t.Spaces {
			if SpaceKey(sp.MachineID, sp.Space) == key && sp.LinkedAt.Equal(linkedAt) {
				return true
			}
		}
	}
	return false
}

const SourceLeader = "leader"
const SourceWorker = "worker"

func (t Todo) SupervisorAgent() (TodoAgent, bool) {
	for _, a := range t.Agents {
		if a.Active() && a.Source == SourceLeader {
			return a, true
		}
	}
	return TodoAgent{}, false
}

func (q Inventory) AssignedItem(key [2]string) *Todo {
	return q.Item(q.ActiveOwner(key))
}

func (q Inventory) HasRequestGate(root string) bool {
	if t := q.Item(root); t != nil {
		return t.RequireAcceptedAfter
	}
	return q.DeletedRequestGate(root)
}

// supervisorSessionsLocked returns all sessions (machine, session) that serve or served as a to-do's supervisor Agent
// (source "leader"), except any currently active on an open to-do in a non-leader role. s.todos.mu is held (read).
func (q Inventory) SupervisorSessions() map[[2]string]bool {
	out := map[[2]string]bool{}
	for _, t := range q.Entries() {
		for _, a := range t.Agents {
			if a.Source == SourceLeader && a.MachineID != "" && a.SessionID != "" {
				out[[2]string{a.MachineID, a.SessionID}] = true
			}
		}
	}
	for key, id := range q.ActiveOwners() {
		if !out[key] {
			continue
		}
		t := q.Item(id)
		if t == nil || t.DoneAt != nil {
			continue
		}
		for _, a := range t.Agents {
			if a.MachineID == key[0] && a.SessionID == key[1] && a.Active() && a.Source != SourceLeader {
				delete(out, key)
				break
			}
		}
	}
	return out
}

func (q Inventory) Workspaces() iter.Seq2[string, string] { return maps.All(q.book.spacesByKey) }
