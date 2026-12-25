package tasks

import (
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

type BriefLink struct {
	Brief, Continues, Reason string
	At                       time.Time
}

// ContinuationTodos follows the linked ancestors from oldest to newest within one brief.
func ContinuationTodos(id string, links map[string]BriefLink) []string {
	out := []string{id}
	link, ok := links[id]
	if !ok || link.Brief == "" {
		return out
	}
	brief := link.Brief
	seen := map[string]bool{id: true}
	for link.Continues != "" {
		parent := link.Continues
		link, ok = links[parent]
		if !ok || link.Brief != brief || seen[parent] {
			break
		}
		out = append(out, parent)
		seen[parent] = true
	}
	slices.Reverse(out)
	return out
}

// BriefLineage projects the link history over the available to-dos.
func BriefLineage(id string, links map[string]BriefLink, loadStep func(string) (todorecord.LineageStep, bool)) []todorecord.LineageStep {
	if len(links) == 0 {
		return nil
	}
	ids := make([]string, 0, len(links))
	for todo := range links {
		ids = append(ids, todo)
	}
	sortBriefTodos(ids, links)
	// Why a to-do stopped: the reason the one that took over from it gave, else its own end.
	superseded, by := map[string]BriefLink{}, map[string]string{}
	for _, todo := range ids {
		if l := links[todo]; l.Continues != "" {
			if _, ok := superseded[l.Continues]; !ok {
				superseded[l.Continues], by[l.Continues] = l, todo
			}
		}
	}
	out := make([]todorecord.LineageStep, 0, len(ids))
	for _, todo := range ids {
		step, ok := loadStep(todo)
		if !ok {
			continue
		}
		step.Continues, step.Current = links[todo].Continues, todo == id
		if l, ok := superseded[todo]; ok {
			step.SupersededBy = by[todo]
			if l.Reason != "" {
				step.Why = l.Reason
			}
		}
		out = append(out, step)
	}
	return out
}

// BriefTodoOrder returns the requested brief's members in stable link order.
func BriefTodoOrder(id string, links map[string]BriefLink) []string {
	var out []string
	for todo, link := range links {
		if link.Brief == id {
			out = append(out, todo)
		}
	}
	sortBriefTodos(out, links)
	return out
}

func sortBriefTodos(ids []string, links map[string]BriefLink) {
	slices.SortFunc(ids, func(x, y string) int {
		if c := links[x].At.Compare(links[y].At); c != 0 {
			return c
		}
		return strings.Compare(x, y)
	})
}
