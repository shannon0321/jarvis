package todoread

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/repositorywire"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

type AgentReading struct {
	Machine, Session, Title, State string
}

type SubtaskReading struct {
	ID, Title, State string
	Sessions         []string
}

type DecisionReading struct {
	Row                   managerstore.TodoDecisionRow
	EarlierOutcome, Prior bool
	At                    time.Time
}

// Snapshot holds the current read view before formatting. A conditional read
// can compare this snapshot without building the detailed response.
type Snapshot struct {
	Overview
	AllDecisions                  bool `json:"-"` // every decision in force, not the newest MaxDecisions
	Zone, Layout                  string
	Phase, Escalation, DecisionID string
	Agents                        []AgentReading
	Subtasks                      []SubtaskReading
	Decisions                     []DecisionReading
	OwnerDecisions                []managerstore.TodoDecisionRow
	Repositories                  repositorywire.TaskSet
	Reports                       []Report `json:"-"` // include_reports=true (nil: not asked for)
}

func (s Snapshot) Render(loc *time.Location) string {
	var b strings.Builder
	WriteOverview(&b, s.Overview, loc, s.Layout)
	if s.Phase != "" {
		fmt.Fprintf(&b, "control_phase: %s\n", s.Phase)
	}
	b.WriteString(s.Escalation)
	if s.DecisionID != "" {
		fmt.Fprintf(&b, "decision_id: %s\n", s.DecisionID)
	}
	if len(s.Agents) > 0 {
		b.WriteString("agents:\n")
		for _, a := range s.Agents {
			fmt.Fprintf(&b, "- %s/%s %q %s\n", a.Machine, a.Session, a.Title, a.State)
		}
	}
	if !s.Brief && len(s.Subtasks) > 0 {
		fmt.Fprintf(&b, "open_subtasks (%d):\n", len(s.Subtasks))
		for _, sub := range s.Subtasks {
			fmt.Fprintf(&b, "- %s [%s] %q", sub.ID, sub.State, textfmt.Clip(textfmt.OneLine(sub.Title), 80))
			if len(sub.Sessions) > 0 {
				fmt.Fprintf(&b, " (%s)", strings.Join(sub.Sessions, ", "))
			}
			b.WriteByte('\n')
		}
	}
	if len(s.OwnerDecisions) > 0 {
		b.WriteString("owner decisions in force on parent tasks:\n")
		for _, d := range s.OwnerDecisions {
			fmt.Fprintf(&b, "%s ", d.TodoID)
			WriteDecision(&b, d, false, false, time.Time{}, loc, s.Layout)
		}
	}
	if len(s.Decisions) > 0 {
		b.WriteString("decisions in force:\n")
		shown := s.ShownDecisions()
		for _, d := range shown {
			WriteDecision(&b, d.Row, d.EarlierOutcome, d.Prior, d.At, loc, s.Layout)
		}
		if n := len(s.Decisions) - len(shown); n > 0 {
			fmt.Fprintf(&b, "(+%d earlier decisions; include_notes=true)\n", n)
		}
	}
	if s.CanonicalRepository {
		b.WriteString(FormatRepositories(s.Repositories))
	}
	WriteReports(&b, s.Reports, loc, s.Layout)
	return b.String()
}

func (s Snapshot) ShownDecisions() []DecisionReading {
	if s.AllDecisions {
		return s.Decisions
	}
	return NewestDecisions(s.Decisions, MaxDecisions)
}

// MaxDecisions is how many decisions in force a read shows unless it asks for notes whole.
const MaxDecisions = 5

// NewestDecisions are the newest n of list (oldest first, as listed), with an earlier decision on the same question as
// a newer one left out.
func NewestDecisions(list []DecisionReading, n int) []DecisionReading {
	seen := map[string]bool{}
	var out []DecisionReading
	for i := len(list) - 1; i >= 0 && len(out) < n; i-- {
		d := list[i]
		if q := strings.ToLower(strings.Join(strings.Fields(d.Row.Question), " ")); !d.EarlierOutcome && q != "" {
			if seen[q] {
				continue
			}
			seen[q] = true
		}
		out = append(out, d)
	}
	slices.Reverse(out)
	return out
}

// RecentDecision is how long a decision of a closed to-do stays in a compaction's recovery.
const RecentDecision = 24 * time.Hour

// StaleDecision reports whether a decision made at created on a to-do closed at doneAt (nil: open) is history a
// compaction's recovery leaves out: the to-do closed and the decision is older than RecentDecision.
func StaleDecision(doneAt *time.Time, created, now time.Time) bool {
	return doneAt != nil && now.Sub(created) > RecentDecision
}
