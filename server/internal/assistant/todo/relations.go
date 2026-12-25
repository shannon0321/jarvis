package todo

import "slices"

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
