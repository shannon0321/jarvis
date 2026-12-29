package todo

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

// lifecycleModel is one supervised to-do as the store and the books of holds keep it, driven by events.
type lifecycleModel struct {
	now   time.Time
	todo  Todo
	cards []lifecycleCard
	next  int
}

type lifecycleCard struct {
	session string
	at      time.Time
}

func (m *lifecycleModel) agent(source string) *TodoAgent {
	for i := range m.todo.Agents {
		if a := &m.todo.Agents[i]; a.Active() && a.Source == source {
			return a
		}
	}
	return nil
}

func (m *lifecycleModel) link(source string) {
	m.next++
	m.todo.Agents = append(m.todo.Agents, TodoAgent{MachineID: "m", SessionID: fmt.Sprintf("%s%d", source, m.next), Source: source, LinkedAt: m.now})
}

func (m *lifecycleModel) release(source string) {
	if a := m.agent(source); a != nil {
		at := m.now
		a.ReleasedAt = &at
	}
}

// row closes or reopens the to-do as Edit.ApplyRow does.
func (m *lifecycleModel) close(by string) {
	if m.todo.DoneAt != nil {
		return
	}
	at := m.now
	m.todo.DoneAt, m.todo.DoneBy = &at, by
	m.todo.Supervision.Close(by, at)
}

var lifecycleEvents = []struct {
	name  string
	apply func(*lifecycleModel)
}{
	{"wait", func(m *lifecycleModel) {
		if v := m.todo.Supervision; m.todo.DoneAt == nil {
			until := m.now.Add(time.Hour)
			v.State, v.NextCheckAt = ReviewParked, &until
			v.Reviews = append(v.Reviews, todorecord.TaskReview{At: m.now, Verdict: ReviewParked, Until: until})
		}
	}},
	{"ask", func(m *lifecycleModel) {
		if lead := m.agent(SourceLeader); lead != nil && m.todo.DoneAt == nil {
			m.todo.Supervision.Escalation = &todorecord.Escalation{Kind: "question", From: "m/" + lead.SessionID, At: m.now}
		}
	}},
	{"pause", func(m *lifecycleModel) {
		if w := m.agent("manual"); w != nil && m.todo.DoneAt == nil {
			m.todo.Supervision.Control.SetExecution(assistantwire.ExecutionPause{Machine: "m", Session: w.SessionID, At: m.now})
		}
	}},
	{"card", func(m *lifecycleModel) {
		if w := m.agent("manual"); w != nil {
			m.cards = append(m.cards, lifecycleCard{w.SessionID, m.now})
		}
	}},
	{"replace worker", func(m *lifecycleModel) { m.release("manual"); m.link("manual") }},
	{"replace supervisor", func(m *lifecycleModel) { m.release(SourceLeader); m.link(SourceLeader) }},
	{"release", func(m *lifecycleModel) { m.release("manual"); m.release(SourceLeader) }},
	{"done by the owner", func(m *lifecycleModel) { m.close("") }},
	{"accepted", func(m *lifecycleModel) { m.close(managerstore.DoneByReview) }},
	{"cancelled", func(m *lifecycleModel) { m.close(managerstore.DoneByCancelled) }},
	{"reopen", func(m *lifecycleModel) {
		if at := m.now; m.todo.DoneAt != nil {
			m.todo.DoneAt, m.todo.DoneBy, m.todo.ReopenedAt = nil, "", &at
			m.todo.Supervision.Reopen(at)
		}
	}},
}

// read is the to-do as every reader gets it: a snapshot, with its holds read from their books.
func (m *lifecycleModel) read() Todo {
	t := Snapshot(&m.todo)
	t.Holds.Card = slices.ContainsFunc(m.cards, func(c lifecycleCard) bool { return t.HeldBy("m", c.session, c.at) })
	return t
}

// check is what no sequence of events may break; last is the event just applied.
func (m *lifecycleModel) check(last string) error {
	t := m.read()
	v := t.Supervision
	phase := v.ControlPhaseFor(t)
	if t.DoneAt != nil {
		want := map[string]string{managerstore.DoneByReview: ReviewAccepted, managerstore.DoneByCancelled: ReviewCancelled}[t.DoneBy]
		if v.State != want || v.Parked != nil || v.NextCheckAt != nil || v.Escalation != nil || len(v.Control.Execution) != 0 || phase != todorecord.Done {
			return fmt.Errorf("a closed to-do keeps a position: state %q, phase %s", v.State, phase)
		}
		return nil
	}
	if v.State == ReviewAccepted || v.State == ReviewCancelled {
		return fmt.Errorf("an open to-do is %s", v.State)
	}
	if last == "reopen" && t.ReopenedAt != nil && t.ReopenedAt.Equal(m.now) && (phase != todorecord.Running || v.NextCheckAt != nil) {
		return fmt.Errorf("reopened into phase %s", phase)
	}
	// Whatever holds it belongs to an Agent that is still assigned, since it was.
	began := func(session string, at time.Time) bool { return t.HeldBy("m", session, at) }
	if e := v.Escalation; e != nil && !began(e.From[len("m/"):], e.At) {
		return fmt.Errorf("the question of %s outlives its assignment", e.From)
	}
	for _, p := range v.Control.Pauses() {
		if !began(p.Session, p.At) {
			return fmt.Errorf("the pause of %s outlives its assignment", p.Session)
		}
	}
	if last == "release" && phase == todorecord.WaitingHuman {
		return fmt.Errorf("a to-do nobody works on waits for a person")
	}
	if !t.NeedsAcceptance() && len(t.Agents) > 0 {
		return fmt.Errorf("work an Agent did needs no acceptance")
	}
	return nil
}

// Every sequence of up to four events keeps the invariants of a to-do's life.
func TestEverySequenceOfEventsKeepsTheLifecycleInvariants(t *testing.T) {
	const depth = 4
	start := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	var walk func(path []int)
	walk = func(path []int) {
		m := &lifecycleModel{now: start, todo: Todo{ID: "todo_1", Supervision: &Supervision{Supervisor: "conv"}}}
		m.link(SourceLeader)
		m.link("manual")
		var names []string
		for _, i := range path {
			m.now = m.now.Add(time.Minute)
			e := lifecycleEvents[i]
			e.apply(m)
			names = append(names, e.name)
		}
		if len(path) > 0 {
			if err := m.check(names[len(names)-1]); err != nil {
				t.Errorf("%v: %v", names, err)
				return
			}
		}
		if len(path) < depth {
			for i := range lifecycleEvents {
				walk(append(slices.Clone(path), i))
			}
		}
	}
	walk(nil)
}

// A ledger an older build left behind reads as a close or a reopen of today would have left it.
func TestAnOlderLedgerLoadsWithoutItsOldPosition(t *testing.T) {
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	closed := at.Add(time.Hour)
	for _, c := range []struct {
		state  string
		done   bool
		round  int
		want   string
		legacy bool
	}{
		{ReviewAccepted, false, 0, "", false}, // reopened, or a crash between the verdict and the close
		{ReviewCancelled, false, 2, ReviewRework, false},
		{ReviewParked, false, 0, "", false}, // without the review that parked it
		{MainCloseout, false, 0, "", false},
		{ReviewPending, false, 0, ReviewPending, false},
		{"needs_user", false, 0, ReviewPending, true},
		{"timeout_closing", false, 1, ReviewPending, true},
		{ReviewPending, true, 0, "", false},
		{ReviewRework, true, 1, "", false},
		{ReviewAccepted, true, 0, ReviewAccepted, false},
		{"user_check", true, 0, ReviewAccepted, false},
		{"timed_out", true, 0, "", false},
	} {
		item := Todo{ID: "todo_1"}
		if c.done {
			item.DoneAt = &closed
		}
		legacy := item.LoadLedger(&Supervision{State: c.state, Round: c.round, NextCheckAt: &at, UpdatedAt: at})
		if got := item.ReviewState(); got != c.want || legacy != c.legacy {
			t.Errorf("%s (done %v): loads as %q, told %v", c.state, c.done, got, legacy)
		}
		if c.done && item.Supervision.NextCheckAt != nil {
			t.Errorf("%s: a closed to-do keeps its check", c.state)
		}
	}
}
