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
	if p.PartOf != nil && partOf != "" {
		root, ok := book[partOf]
		switch {
		case partOf == id:
			problems = append(problems, errors.New("part_of can't name the to-do itself"))
		case !ok:
			problems = append(problems, fmt.Errorf("part_of: no to-do %q (todo_list has their ids)", partOf))
		case links(root).PartOf != "":
			problems = append(problems, fmt.Errorf("part_of: %q is itself a piece of %q; name the request's own to-do, %q", partOf, links(root).PartOf, links(root).PartOf))
		}
		if id != "" {
			for child, t := range book {
				if links(t).PartOf == id {
					problems = append(problems, fmt.Errorf("part_of: this to-do is a request with pieces (%q among them), so it can't be a piece itself", child))
					break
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
		children := make(map[string][]string)
		for child, t := range book {
			if parent := links(t).PartOf; child != id && parent != "" {
				children[parent] = append(children[parent], child)
			}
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
