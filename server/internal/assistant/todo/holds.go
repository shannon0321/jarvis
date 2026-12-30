package todo

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

// A hold is what an open to-do legitimately waits on. Each is read from the one place that owns it: the park, the
// supervisor's question and the execution pauses from the ledger, a card from the pending interactions, a watch or a
// lease wait from the conditions. One rule decides them all: a hold counts only while the to-do is open, the Agent it
// belongs to is still assigned, and it began after that assignment and after the last reopen.

// Holds are the waits the ledger does not own.
type Holds struct {
	Card    bool   // an Agent's question, approval or plan waits for an answer
	Owner   bool   // one of them waits for the owner, not for the supervisor that is asked first
	Outside bool   // an Agent waits for a watch or a lease
	What    string // what the first of those looks at or stands in line for, by its name; "" where it has none
}

// HeldBy reports whether a hold of Agent machine/session, begun at at (zero: not said), counts for t.
func (t Todo) HeldBy(machine, session string, at time.Time) bool {
	since := func(from time.Time) bool { return at.IsZero() || !at.Before(from) }
	return t.DoneAt == nil && (t.ReopenedAt == nil || since(*t.ReopenedAt)) && slices.ContainsFunc(t.Agents, func(a TodoAgent) bool {
		return a.Active() && a.MachineID == machine && a.SessionID == session && since(a.LinkedAt)
	})
}

// WorkerQuestions are the questions and blocks t's workers wait on their supervisor for, the oldest first.
func (t Todo) WorkerQuestions() []todorecord.WorkerInput {
	if t.Supervision == nil {
		return nil
	}
	var out []todorecord.WorkerInput
	for ref, q := range t.Supervision.Control.Inputs {
		if machine, session, ok := strings.Cut(ref, "/"); ok && t.HeldBy(machine, session, q.At) {
			out = append(out, q)
		}
	}
	slices.SortFunc(out, func(a, b todorecord.WorkerInput) int {
		return cmp.Or(a.At.Compare(b.At), strings.Compare(a.ID, b.ID))
	})
	return out
}

// OpenQuestion is the question or block t's supervisor Agent raised about it and waits on, with the Agent that asked
// ("machine/session"); nil for none. The Agent sits on t itself, or on the to-do t is a part of: then the ledger names it.
func (t Todo) OpenQuestion() (*todorecord.Escalation, string) {
	if t.DoneAt != nil || t.Supervision == nil || t.Supervision.Escalation == nil {
		return nil, ""
	}
	e, from := t.Supervision.Escalation, t.Supervision.Supervisor
	if e.OwnerReworkQuestion() {
		return e, e.From
	}
	if lead, seated := t.SupervisorAgent(); seated {
		from = lead.MachineID + "/" + lead.SessionID
		if !e.Current(from, lead.LinkedAt) {
			return nil, ""
		}
	} else if e.From != from || slices.ContainsFunc(t.Agents, func(a TodoAgent) bool { return a.Source == SourceLeader && a.MachineID+"/"+a.SessionID == from }) {
		return nil, "" // whoever asked supervises it no more, or left the seat on it
	}
	return e, from
}

// fenceHolds drops the holds of t's ledger that count no more: a question of a supervisor Agent that left, and an
// execution pause, with the limit raised for it, of an Agent no longer on the to-do. Every reader takes its copy
// through Snapshot, and the next ledger write saves the fenced one.
func (t *Todo) fenceHolds() {
	v := t.Supervision
	if v == nil || t.DoneAt != nil {
		return
	}
	if v.Escalation, _ = t.OpenQuestion(); v.Escalation != nil && t.ReopenedAt != nil && v.Escalation.At.Before(*t.ReopenedAt) {
		v.Escalation = nil
	}
	maps.DeleteFunc(v.Control.Execution, func(_ string, p assistantwire.ExecutionPause) bool {
		if p.At.IsZero() { // resumed: only its raised limit is left
			return !slices.ContainsFunc(t.Agents, func(a TodoAgent) bool { return a.Active() && a.MachineID == p.Machine && a.SessionID == p.Session })
		}
		return !t.HeldBy(p.Machine, p.Session, p.At)
	})
}

// WaitsOnPeople reports whether t waits for an answer: its supervisor's question, an execution pause or a card.
func (v *Supervision) WaitsOnPeople(t Todo) bool {
	return v.Escalation != nil || len(v.Control.Pauses()) > 0 || t.Holds.Card
}
