// Package pieces validates the prerequisites and parent of a to-do.
package pieces

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type Links struct {
	PartOf string
	After  []string
}

type Edit struct {
	PartOf *string
	After  *[]string
}

var ErrNotFound = errors.New("to-do not found")

const MaxDepth = 2

// Lineage returns the supplied ID and its parents, nearest first.
func Lineage(id string, parent func(string) string) []string {
	var ids []string
	for id != "" && len(ids) <= MaxDepth && !slices.Contains(ids, id) {
		ids = append(ids, id)
		id = parent(id)
	}
	return ids
}

func Ancestors[T any](book map[string]T, links func(T) Links, id string) []string {
	if id == "" {
		return nil
	}
	return Lineage(id, func(at string) string {
		if t, ok := book[at]; ok {
			return links(t).PartOf
		}
		return ""
	})[1:]
}

func Depth[T any](book map[string]T, links func(T) Links, id string) (int, bool) {
	seen := map[string]bool{}
	for depth := 0; ; depth++ {
		t, ok := book[id]
		if !ok || seen[id] {
			return 0, false
		}
		seen[id] = true
		if id = links(t).PartOf; id == "" {
			return depth, true
		}
	}
}

func Height[T any](book map[string]T, links func(T) Links, id string) int {
	return height(id, childrenOf(book, links, ""), map[string]bool{})
}

func height(id string, children map[string][]string, seen map[string]bool) int {
	seen[id] = true
	h := 0
	for _, child := range children[id] {
		if !seen[child] {
			h = max(h, 1+height(child, children, seen))
		}
	}
	return h
}

func childrenOf[T any](book map[string]T, links func(T) Links, skip string) map[string][]string {
	children := make(map[string][]string)
	for child, t := range book {
		if parent := links(t).PartOf; child != skip && parent != "" {
			children[parent] = append(children[parent], child)
		}
	}
	return children
}

// Fold keeps open matching families together, showing only actionable children
// and the branches that lead to them. Relative order within a family is retained.
func Fold[T any](rows []T, id, parent func(T) string, open, actionable func(T) bool) ([]T, map[string][]T) {
	parents := map[string]string{}
	for _, row := range rows {
		if open(row) {
			parents[id(row)] = parent(row)
		}
	}
	visible := map[string]bool{}
	for _, row := range rows {
		if actionable(row) {
			for _, at := range Lineage(id(row), func(at string) string { return parents[at] }) {
				visible[at] = true
			}
			visible[parent(row)] = true
		}
	}
	children := map[string][]T{}
	rows = slices.DeleteFunc(rows, func(row T) bool {
		p := parent(row)
		if _, ok := parents[p]; !ok || p == id(row) {
			return false
		}
		if visible[id(row)] {
			children[p] = append(children[p], row)
		}
		return true
	})
	return rows, children
}

// Check validates a link change against the supplied view of the to-do book.
// effectiveAfter supplies the edges used by dispatch. The returned edit contains
// only the requested stored links.
func Check[T any](book map[string]T, links func(T) Links, id string, p Edit, effectiveAfter func(string, Links) []string) (Edit, error) {
	var out Edit
	var cur Links // its links now, as the book has them (a write may have changed them since the caller read it)
	if id != "" {
		t, ok := book[id]
		if !ok {
			return out, ErrNotFound // deleted since the caller read it: nothing to check, nothing to write
		}
		cur = links(t)
	}
	partOf := cur.PartOf
	if p.PartOf != nil {
		partOf = strings.TrimSpace(*p.PartOf)
	}
	after, afterGiven := cur.After, p.After != nil
	if afterGiven {
		after = CleanIDs(*p.After)
	}

	var problems []error
	var children map[string][]string
	if p.PartOf != nil && partOf != "" {
		_, exists := book[partOf]
		depth, valid := Depth(book, links, partOf)
		path := append([]string{partOf}, Ancestors(book, links, partOf)...)
		children = childrenOf(book, links, id)
		switch {
		case partOf == id:
			problems = append(problems, errors.New("part_of can't name the to-do itself"))
		case !exists:
			problems = append(problems, fmt.Errorf("part_of: no to-do %q (todo_list has their ids)", partOf))
		case slices.Contains(path, id) || !valid:
			problems = append(problems, fmt.Errorf("part_of: %q has a cyclic or missing parent chain", partOf))
		default:
			h := height(id, children, map[string]bool{})
			if depth+1+h > MaxDepth {
				root := path[len(path)-1]
				if h >= MaxDepth {
					problems = append(problems, errors.New("part_of: tasks nest at most 3 levels (goal -> group -> task); keep this to-do at the root"))
				} else {
					allowed := path[min(depth, depth+1+h-MaxDepth)]
					problems = append(problems, fmt.Errorf("part_of: tasks nest at most 3 levels (goal -> group -> task); attach to %q or root %q", allowed, root))
				}
			}
		}
	}
	if afterGiven {
		for _, a := range after {
			if _, ok := book[a]; !ok {
				problems = append(problems, fmt.Errorf("after: no task %q (todo_list has task IDs)", a))
			}
		}
	}
	if len(problems) == 0 {
		if children == nil {
			children = childrenOf(book, links, id)
		}
		// Changing after adds outgoing edges from id. Changing part_of adds
		// an incoming edge from the new parent. Check both against the proposed graph.
		next := func(at string) []string {
			if at == id {
				return slices.Concat(effectiveAfter(id, Links{PartOf: partOf, After: after}), children[at])
			}
			if t, ok := book[at]; ok {
				return slices.Concat(effectiveAfter(at, links(t)), children[at])
			}
			return nil
		}
		for _, a := range effectiveAfter(id, Links{PartOf: partOf, After: after}) {
			if id != "" && reaches(a, id, next) || partOf != "" && reaches(a, partOf, next) {
				problems = append(problems, cycle(a))
				break
			}
		}
		if p.PartOf != nil && id != "" && partOf != "" && reaches(id, partOf, next) && len(problems) == 0 {
			problems = append(problems, cycle(partOf))
		}
	}
	if err := errors.Join(problems...); err != nil {
		return out, err
	}
	if p.PartOf != nil {
		out.PartOf = &partOf
	}
	if afterGiven {
		out.After = &after
	}
	return out, nil
}

func cycle(id string) error {
	return proto.RefuseWork(proto.WorkErrorDependencyCycle, fmt.Errorf("after: %q would create a dependency cycle", id))
}

func reaches(start, target string, edges func(string) []string) bool {
	seen := map[string]bool{}
	next := []string{start}
	for len(next) > 0 {
		at := next[len(next)-1]
		next = next[:len(next)-1]
		if at == target {
			return true
		}
		if !seen[at] {
			seen[at] = true
			next = append(next, edges(at)...)
		}
	}
	return false
}

// CleanIDs is ids trimmed, without empty ones or repeats, in their order; never nil.
func CleanIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}
