// Package reuse finds who already knows what a planned task is about: the Agents that finished work on the same subject,
// and the open work the task looks like. It compares plain values, keeps no state and reads nothing by itself; what it
// finds is shown to whoever plans the task, never acted on.
package reuse

import (
	"cmp"
	"iter"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

const (
	// rareMost is how many recent to-dos may name a thing before it stops telling one subject from another.
	rareMost = 12
	// lastWork is how many of its latest to-dos say what an Agent knows.
	lastWork = 3
	// alikeTitle is the similarity from which two titles are the same work (TitleSimilarity).
	alikeTitle = 0.7
)

// Task is a planned task as it is compared with finished work: its words and the to-dos its links name.
type Task struct {
	Title, Text string // Text: the assignment with its criteria
	Links       []string
	// Checks, of a task that is to verify other Agents' work, reports whether a finished to-do was such a check as well.
	// nil: the task verifies nothing.
	Checks func(todo string) bool
}

func (t Task) words() string { return t.Title + "\n" + t.Text }

// Work is a to-do an Agent finished.
type Work struct {
	ID, Title, Text string
	ClosedAt        time.Time
}

func (w Work) words() string { return w.Title + "\n" + w.Text }

// Agent is an Agent with the to-dos it finished, the latest first.
type Agent struct {
	Machine, Session string
	Work             []Work
}

// Match is an Agent that knows a task's subject and the finished to-do that shows it.
type Match struct {
	Agent Agent
	Work  Work
	Named bool     // the task names that to-do, or the Agent
	Both  []string // the specific things both name
}

// Knows are the Agents that know what t is about, the best match first: t names one of their to-dos or the Agent itself,
// both name the same specific thing (Refs) that few of the recent to-dos name, or their titles are nearly the same. An
// Agent whose own work t is to verify is left out: it is no second opinion. recent yields the words of recent to-dos.
func Knows(t Task, agents []Agent, recent iter.Seq[string]) []Match {
	q := ask(t, recent)
	var out []Match
	for _, a := range agents {
		best, found := Match{}, false
		for m := range q.about(a) {
			if t.Checks != nil && !t.Checks(m.Work.ID) {
				found = false
				break
			}
			if !found || !best.Named && (m.Named || len(m.Both) > len(best.Both)) {
				best, found = m, true
			}
		}
		if found {
			out = append(out, best)
		}
	}
	slices.SortStableFunc(out, func(a, b Match) int {
		if a.Named != b.Named {
			if a.Named {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(len(b.Both), len(a.Both)), b.Work.ClosedAt.Compare(a.Work.ClosedAt))
	})
	return out
}

// Authored is the work of a that t is to verify, by the same signs: a is then no second opinion.
func Authored(t Task, a Agent, recent iter.Seq[string]) (Work, bool) {
	if t.Checks != nil {
		for m := range ask(t, recent).about(a) {
			if !t.Checks(m.Work.ID) {
				return m.Work, true
			}
		}
	}
	return Work{}, false
}

// question is a task ready to be compared: its words in lower case and the rare things it names.
type question struct {
	Task
	low  string
	refs []ref
}

func ask(t Task, recent iter.Seq[string]) question {
	return question{t, strings.ToLower(t.words()), rare(Refs(t.words()), recent)}
}

// about yields the works of a that the task is about, and why.
func (q question) about(a Agent) iter.Seq[Match] {
	return func(yield func(Match) bool) {
		id := strings.ToLower(textfmt.Short(a.Session))
		meant := len(id) >= 8 && strings.Contains(q.low, id) // the Agent itself is named: its latest work stands for it
		for i, w := range a.Work {
			named := meant && i == 0 || w.ID != "" && (slices.Contains(q.Links, w.ID) || needleOf(w.ID).in(q.low))
			m := Match{Agent: a, Work: w, Named: named}
			if i < lastWork {
				words := strings.ToLower(w.words())
				for _, r := range q.refs {
					if r.in(words) {
						m.Both = append(m.Both, r.text)
					}
				}
			}
			if (m.Named || len(m.Both) > 0 || i == 0 && TitleSimilarity(q.Title, w.Title) >= alikeTitle) && !yield(m) {
				return
			}
		}
	}
}

// ref is a specific thing a task names, and how to find it in other texts.
type ref struct {
	text string
	needle
	seen int
}

// rare are the refs of names that at most rareMost texts of recent name.
func rare(names []string, recent iter.Seq[string]) []ref {
	if len(names) == 0 {
		return nil
	}
	refs := make([]ref, len(names))
	for i, name := range names {
		refs[i] = ref{text: name, needle: needleOf(name)}
	}
	for text := range recent {
		low := strings.ToLower(text)
		for i := range refs {
			if r := &refs[i]; r.seen <= rareMost && r.in(low) {
				r.seen++
			}
		}
	}
	return slices.DeleteFunc(refs, func(r ref) bool { return r.seen > rareMost })
}
