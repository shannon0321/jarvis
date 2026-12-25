package supervision

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// TestARunStatesWhoRanAndWhatItDid replays supervision runs the way the run book sees them: a delivery, the turn it
// enters, what the supervisor did on the to-do and when that turn ended.
func TestARunStatesWhoRanAndWhatItDid(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	const todo, main, lead = "todo-alpha", "box/conv-main", "node-a/lead-a"
	type effect struct {
		session, todo, action string
		at                    time.Duration
	}
	for _, c := range []struct {
		name string
		key  string
		// midTurn: the delivery goes into a running turn; supervisionTurn: a supervision message started that turn.
		supervisionTurn, midTurn bool
		reviews                  []TaskReview
		escalation               *Escalation
		effects                  []effect
		want                     string
		wantAt                   time.Duration
	}{
		{name: "booked to the wrong turn: a review written in the turn a mid-turn delivery entered", key: main, midTurn: true,
			reviews: []TaskReview{{At: t0.Add(20 * time.Second), Reviewer: "conv-main", Verdict: "rework"}}, want: "rework", wantAt: 10 * time.Second},
		{name: "a mid-turn delivery joins the supervision run of its turn", key: main, midTurn: true, supervisionTurn: true,
			reviews: []TaskReview{{At: t0.Add(5 * time.Second), Reviewer: "conv-main", Verdict: "accepted"}}, want: "accepted"},
		{name: "cross-tier close: the conversation above accepts", key: main, midTurn: true,
			reviews: []TaskReview{{At: t0.Add(12 * time.Second), Reviewer: "conv-main", Verdict: "accepted"}}, want: "accepted", wantAt: 10 * time.Second},
		{name: "escalation chain: the supervisor Agent reports blocked", key: lead, supervisionTurn: true,
			escalation: &Escalation{Kind: "blocked", Text: "Needs a key", From: lead, At: t0.Add(15 * time.Second)}, want: "blocked"},
		{name: "escalation chain: the conversation above puts the question to the owner", key: main, supervisionTurn: true,
			effects: []effect{{"conv-main", todo, EffectQuestion, 20 * time.Second}}, want: EffectQuestion},
		{name: "a message to the worker", key: lead, supervisionTurn: true,
			effects: []effect{{"lead-a", todo, EffectWorkerMessage, 20 * time.Second}}, want: EffectWorkerMessage},
		{name: "a re-armed check after the message", key: lead, supervisionTurn: true,
			effects: []effect{{"lead-a", todo, EffectWorkerMessage, 20 * time.Second}, {"lead-a", todo, EffectScheduledCheck, 21 * time.Second}}, want: EffectScheduledCheck},
		{name: "a review wins over an effect", key: lead, supervisionTurn: true,
			reviews: []TaskReview{{At: t0.Add(5 * time.Second), Reviewer: lead, Verdict: "rework"}},
			effects: []effect{{"lead-a", todo, EffectWorkerMessage, 20 * time.Second}}, want: "rework"},
		{name: "an effect on another to-do", key: lead, supervisionTurn: true,
			effects: []effect{{"lead-a", "todo-beta", EffectWorkerMessage, 20 * time.Second}}, want: NoEffect},
		{name: "another session's effect", key: lead, supervisionTurn: true,
			effects: []effect{{"lead-b", todo, EffectWorkerMessage, 20 * time.Second}}, want: NoEffect},
	} {
		var book RunBook
		var updates []RunUpdate
		if c.midTurn {
			if c.supervisionTurn {
				opened := book.Offer(c.key, Targets{"todo-other": {"check_due"}})
				opened(true)
			}
			book.Started(c.key, t0)
			delivered := book.OfferTurn(c.key, Targets{todo: {"worker_input"}}, nil, true, t0.Add(10*time.Second))
			updates = append(updates, delivered(true))
		} else {
			delivered := book.Offer(c.key, Targets{todo: {"worker_input"}})
			delivered(true)
			updates = append(updates, book.Started(c.key, t0)...)
		}
		for _, e := range c.effects {
			book.NoteEffect(e.session, e.todo, RunSummary{Action: e.action}, t0.Add(e.at))
		}
		updates = append(updates, book.Ended(c.key, t0.Add(30*time.Second))...)
		book.NoteEffect(sessionOf(c.key), todo, RunSummary{Action: EffectWorkerMessage}, t0.Add(time.Minute)) // no run's
		var run *RunUpdate
		for i := range updates {
			if _, ok := updates[i].Targets[todo]; ok && updates[i].Finished {
				run = &updates[i]
			}
		}
		if run == nil {
			t.Errorf("%s: no finished run for the to-do in %+v", c.name, updates)
			continue
		}
		if got := run.Summarize(todo, c.reviews, c.escalation); got.Action != c.want {
			t.Errorf("%s: summary = %+v, want %s", c.name, got, c.want)
		}
		if !run.Run.At.Equal(t0.Add(c.wantAt)) || run.Run.Actor != c.key {
			t.Errorf("%s: run at %s by %q, want %s by %q", c.name, run.Run.At, run.Run.Actor, t0.Add(c.wantAt), c.key)
		}
	}
}

func sessionOf(key string) string {
	_, session, _ := strings.Cut(key, "/")
	return session
}

func TestAMidTurnDeliveryIsNotBookedToTheNextTurn(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	var book RunBook
	book.Started("box/conv-main", t0) // the owner's turn
	delivered := book.OfferTurn("box/conv-main", Targets{"todo-alpha": {"worker_input"}}, nil, true, t0.Add(10*time.Second))
	if u := delivered(true); u.Finished || !u.Run.At.Equal(t0.Add(10*time.Second)) {
		t.Fatalf("the running cue = %+v, want the run open from the delivery", u)
	}
	review := TaskReview{At: t0.Add(20 * time.Second), Reviewer: "conv-main", Verdict: "parked", Until: t0.Add(time.Hour)}
	ended := book.Ended("box/conv-main", t0.Add(30*time.Second))
	if len(ended) != 1 || !ended[0].Finished || ended[0].Summarize("todo-alpha", []TaskReview{review}, nil).Action != EffectScheduledCheck {
		t.Fatalf("the turn's end = %+v, want the review inside the run", ended)
	}
	if next := book.Started("box/conv-main", t0.Add(time.Minute)); len(next) != 0 {
		t.Fatalf("the next turn took the delivery again: %+v", next)
	}
	// A delivery offered while no turn is observed waits for the next start, as any other.
	book.Ended("box/conv-main", t0.Add(90*time.Second))
	late := book.OfferTurn("box/conv-main", Targets{"todo-alpha": {"worker_input"}}, nil, true, t0.Add(2*time.Minute))
	if u := late(true); len(u.Targets) != 0 {
		t.Fatalf("a delivery with no running turn emitted %+v", u)
	}
	if up := book.Started("box/conv-main", t0.Add(3*time.Minute)); len(up) != 1 || !up[0].Run.At.Equal(t0.Add(3*time.Minute)) {
		t.Fatalf("the next start = %+v", up)
	}
}

func TestAJoinedRunKeepsTheEffectOfEitherDelivery(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	history := KeepRun(nil, Run{At: at, Signals: []string{"check_due"}, Summary: RunSummary{Action: NoEffect}, Actor: "box/conv-main"})
	history = KeepRun(history, Run{At: at, Signals: []string{"worker_input"}, Summary: RunSummary{Action: "rework"}})
	if len(history) != 1 || history[0].Summary.Action != "rework" || history[0].Actor != "box/conv-main" || len(history[0].Signals) != 2 {
		t.Fatalf("joined run = %+v", history)
	}
}

// A piece's wake is no run of its request: copied there, a quiet piece opened the request's circuit breaker.
func TestARunTargetsOnlyTheToDoItsSignalIsAbout(t *testing.T) {
	t.Parallel()
	targets := Targets{}
	targets.AddSignal("todo-piece", "worker_stopped", true)
	targets.AddSignal("todo-other", "check_due", false)
	want := Targets{"todo-piece": {"worker_stopped", "spec_updated"}, "todo-other": {"check_due"}}
	if len(targets) != len(want) {
		t.Fatalf("targets = %v", targets)
	}
	for id, signals := range want {
		if !slices.Equal(targets[id], signals) {
			t.Fatalf("targets = %v, want %v", targets, want)
		}
	}
}
