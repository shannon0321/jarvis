package todo

import (
	"maps"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistant/todo/pieces"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

func (q Inventory) ParentID(id string) string {
	if t := q.Item(id); t != nil {
		return t.PartOf
	}
	return ""
}

// RoomTasks maps each task visible in a room to its parent. A nil scope is an ordinary read.
type RoomTasks map[string]string

func (q Inventory) RoomTasks(room, session string) RoomTasks {
	scope := RoomTasks{}
	for id, t := range q.Entries() {
		if room != "" && t.RoomID == room || t.Origin == session {
			scope[id] = t.PartOf
		}
	}
	return scope
}

func (scope RoomTasks) Hidden(id string) bool {
	_, visible := scope[id]
	return scope != nil && !visible
}

// Restrict removes private links from a detached read snapshot.
func (scope RoomTasks) Restrict(t *Todo) {
	if scope == nil {
		return
	}
	if scope.Hidden(t.PartOf) {
		t.PartOf = ""
	}
	t.After = slices.DeleteFunc(t.After, scope.Hidden)
	t.RelatedIDs = slices.DeleteFunc(t.RelatedIDs, scope.Hidden)
}

func (q Inventory) HasAncestor(id, ancestor string) bool {
	return id != "" && id != ancestor && slices.Contains(pieces.Lineage(id, q.ParentID), ancestor)
}

// Around returns the to-dos in the same request trees as heads.
func (q Inventory) Around(heads map[string]bool) map[string]bool {
	if len(heads) == 0 {
		return nil
	}
	ids := maps.Clone(heads)
	for id := range heads {
		for _, at := range pieces.Lineage(id, q.ParentID)[1:] {
			if q.Item(at) != nil {
				ids[at] = true
			}
		}
	}
	for id := range q.Entries() {
		for _, at := range pieces.Lineage(id, q.ParentID)[1:] {
			if ids[at] && q.Item(at) != nil {
				ids[id] = true
				break
			}
		}
	}
	return ids
}

func (q Inventory) OpenGroup(root, title string, pure func(Todo) bool) string {
	var match string
	for id, t := range q.Entries() {
		if t.PartOf == root && t.DoneAt == nil && !t.Cancelled() && t.DoneBy != managerstore.DoneBySuperseded &&
			strings.EqualFold(t.Title, title) && (match == "" || id < match) && (q.HasChildren(id) || pure(*t)) {
			match = id
		}
	}
	return match
}

// ReplaceRelated changes both endpoints while the inventory is locked.
func (w Edit) ReplaceRelated(id string, ids []string) {
	t := w.book.todos[id]
	for _, peer := range t.RelatedIDs {
		if p := w.book.todos[peer]; p != nil {
			p.RelatedIDs = slices.DeleteFunc(p.RelatedIDs, func(other string) bool { return other == id })
		}
	}
	t.RelatedIDs = ids
	for _, peer := range ids {
		p := w.book.todos[peer]
		p.RelatedIDs = append(p.RelatedIDs, id)
		slices.Sort(p.RelatedIDs)
	}
}
func (q Inventory) HasChildren(id string) bool {
	for _, c := range q.Entries() {
		if c.ID != id && (c.PartOf == id || slices.ContainsFunc(c.Agents, func(a TodoAgent) bool { return a.Source == SourceWorker && a.Via == id })) {
			return true
		}
	}
	return false
}
