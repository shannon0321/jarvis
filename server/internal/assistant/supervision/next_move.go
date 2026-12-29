package supervision

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// NextMove is one open to-do as the board reads it.
type NextMove struct {
	Todo, Goal, Actor, Supervisor string
	Since                         time.Time
}

// Seat identifies the specific supervisor, or the role that holds the move.
func (m NextMove) Seat() string {
	switch m.Actor {
	case assistantwire.TodoNextActorSupervisor:
		return m.Supervisor
	case assistantwire.TodoNextActorMain:
		if m.Supervisor != "" && !strings.Contains(m.Supervisor, "/") {
			return m.Supervisor
		}
		return m.Actor
	case assistantwire.TodoNextActorOwner:
		return m.Actor
	}
	return ""
}

// Owed returns the moves held by seat, oldest first, without reordering the board.
func Owed(moves []NextMove, seat string) []NextMove {
	var out []NextMove
	for _, m := range moves {
		if seat != "" && m.Seat() == seat {
			out = append(out, m)
		}
	}
	slices.SortFunc(out, func(a, b NextMove) int { return cmp.Or(a.Since.Compare(b.Since), strings.Compare(a.Todo, b.Todo)) })
	return out
}

// Reminder is one would-be task_stalled digest. Level counts attempts at this seat.
type Reminder struct {
	Seat  string
	Todos []string
	Level int
}

type goalReminders struct {
	moves []NextMove
	since time.Time
	shown bool
	seats map[string]attempts
}

type attempts struct {
	count int
	at    time.Time
}

// target advances after two unanswered reminders per seat. A scheduled
// conversation, like Main, answers to the owner.
func (g *goalReminders) target(m NextMove, now time.Time, busy map[string]bool) string {
	seat := m.Seat()
	for {
		a := g.seats[seat]
		if busy[seat] || a.count > 0 && now.Sub(a.at) < StallRecoverWithin {
			return ""
		}
		if a.count < 2 {
			return seat
		}
		if m.Actor != assistantwire.TodoNextActorSupervisor || seat == assistantwire.TodoNextActorMain {
			return assistantwire.TodoNextActorOwner
		}
		seat = assistantwire.TodoNextActorMain
	}
}

// Reminders observes a complete board. A changed goal starts a fresh grace
// period. A seat gets one digest across all its goals, oldest work first.
func (b *StallBook) Reminders(now time.Time, moves []NextMove, busy map[string]bool) []Reminder {
	b.mu.Lock()
	defer b.mu.Unlock()
	goals := map[string]*goalReminders{}
	for _, m := range moves {
		if goals[m.Goal] == nil {
			goals[m.Goal] = &goalReminders{since: now}
		}
		g := goals[m.Goal]
		g.moves = append(g.moves, m)
	}
	// A goal keeps only attempts that actually included it. Adjacent goals
	// can join a digest but cannot delay it or consume each other's attempts.
	var candidates []NextMove
	due := map[string]bool{}
	for id, g := range goals {
		slices.SortFunc(g.moves, func(a, b NextMove) int { return strings.Compare(a.Todo, b.Todo) })
		if prev := b.goals[id]; prev != nil && slices.Equal(prev.moves, g.moves) {
			g = prev
			goals[id] = g
		} else {
			g.seats = map[string]attempts{}
		}
		if g.shown {
			continue
		}
		for _, m := range g.moves {
			from := m.Seat()
			if from == "" || from == assistantwire.TodoNextActorOwner {
				continue
			}
			to := g.target(m, now, busy)
			if to == "" {
				continue
			}
			if from != to {
				m.Actor, m.Supervisor = to, ""
			}
			candidates = append(candidates, m)
			if now.Sub(g.since) >= StallGrace {
				due[to] = true
			}
		}
	}
	b.goals = goals
	var out []Reminder
	for seat := range due {
		r := Reminder{Seat: seat}
		for _, m := range Owed(candidates, seat) {
			g := goals[m.Goal]
			r.Todos = append(r.Todos, m.Todo)
			if seat == assistantwire.TodoNextActorOwner {
				g.shown = true
			}
			a := g.seats[seat]
			if !a.at.Equal(now) {
				a = attempts{a.count + 1, now}
				g.seats[seat] = a
			}
			r.Level = max(r.Level, a.count)
		}
		out = append(out, r)
	}
	return out
}
