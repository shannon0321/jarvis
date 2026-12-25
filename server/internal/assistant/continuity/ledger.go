package continuity

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The most of each ledger a checkpoint lists.
const (
	mostDecisions = 16
	mostFollowups = 16
	mostAgents    = 24
)

// Decision is an external decision still open, of to-do TodoID when it has one.
type Decision struct{ ID, State, Source, Title, TodoID string }

// Followup is a follow-up or scheduled task still to run.
type Followup struct {
	ID, Label, Schedule string
	Next                time.Time
}

// Ledger is what goes on beside the main conversation's to-dos: decisions waiting, follow-ups to come, and the Agents
// at work that no open to-do holds.
type Ledger struct {
	Decisions []Decision
	Followups []Followup
	Agents    []proto.Session
}

// Open: the decision still waits on something.
func (d Decision) Open() bool {
	switch d.State {
	case "", "pending", "snoozed", "executing":
		return true
	}
	return false
}

// entries are l's lines, each under the reference a tool takes.
func (l Ledger) entries() (out []prompts.RecoveryEntry) {
	decisions := slices.DeleteFunc(slices.Clone(l.Decisions), func(d Decision) bool { return !d.Open() })
	slices.SortFunc(decisions, func(a, b Decision) int { return strings.Compare(a.ID, b.ID) })
	for _, d := range decisions[:min(len(decisions), mostDecisions)] {
		out = append(out, prompts.RecoveryEntry{Source: "decision/" + d.ID,
			Text: facts(cmp.Or(d.State, "pending"), line(d.Source, 40), named("todo=", d.TodoID), line(d.Title, 200))})
	}
	followups := slices.Clone(l.Followups)
	slices.SortFunc(followups, func(a, b Followup) int {
		if a.Next.IsZero() != b.Next.IsZero() {
			if a.Next.IsZero() {
				return 1 // no time of its own: after those that come due
			}
			return -1
		}
		return cmp.Or(a.Next.Compare(b.Next), strings.Compare(a.ID, b.ID))
	})
	for _, f := range followups[:min(len(followups), mostFollowups)] {
		next := ""
		if !f.Next.IsZero() {
			next = "next=" + f.Next.UTC().Format(time.RFC3339)
		}
		out = append(out, prompts.RecoveryEntry{Source: "followup/" + f.ID, Text: facts(line(f.Schedule, 60), next, line(f.Label, 100))})
	}
	agents := slices.DeleteFunc(slices.Clone(l.Agents), func(a proto.Session) bool {
		return a.Assistant || a.Archived || a.IsDeleted() || a.Status != proto.StatusWorking && a.Status != proto.StatusBlocked && a.State != proto.StateNeedsYou
	})
	slices.SortFunc(agents, func(a, b proto.Session) int {
		return cmp.Or(strings.Compare(a.MachineID, b.MachineID), strings.Compare(a.SessionID, b.SessionID))
	})
	for _, a := range agents[:min(len(agents), mostAgents)] {
		out = append(out, prompts.RecoveryEntry{Source: "agent/" + a.MachineID + "/" + a.SessionID, Text: facts(a.Status, line(a.Model, 60), line(a.Title, 80))})
	}
	return out
}

// Standing is an Agent of a to-do as its entry names it: its reference, its part, how it runs and on what.
func Standing(machine, session string, supervisor bool, row proto.Session, listed bool) string {
	part, state := "worker", row.Status
	if supervisor {
		part = "supervisor"
	}
	switch {
	case !listed:
		state = "unlisted"
	case row.AtWork():
		state = proto.StatusWorking
	}
	return machine + "/" + session + " (" + strings.Join(present(part, state, line(row.Model, 60)), ", ") + ")"
}

func facts(parts ...string) string { return strings.Join(present(parts...), " · ") }

func present(parts ...string) []string {
	return slices.DeleteFunc(parts, func(s string) bool { return s == "" })
}

func named(prefix, value string) string {
	if value == "" {
		return ""
	}
	return prefix + value
}
