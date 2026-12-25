package supervision

import (
	"testing"
	"time"
)

// A self-started turn is only a look while it is short, the to-do waits as it did and something brings the Agent back;
// turns of one wait that follow at once are one stretch of it.
func TestAParkedTodosWakeIsOneStretchUntilDecided(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	parked, key := t0.Add(-time.Hour), [2]string{"m", "s"}
	wake := func(at time.Duration) Wake { return Wake{Todo: "todo", ParkedAt: parked, Started: t0.Add(at)} }
	var b Wakes
	if !b.Begin(key, wake(0)) {
		t.Fatal("the first turn")
	}
	b.Stop(key, t0.Add(30*time.Second))
	b.Stop(key, t0.Add(time.Hour)) // told twice: the first end stands
	got, _ := b.Get(key)
	if !got.Look(parked, true) || got.Look(parked, false) || got.Look(parked.Add(time.Second), true) {
		t.Fatalf("a 30-second turn: %+v", got)
	}
	if b.Begin(key, wake(40*time.Second)) {
		t.Fatal("a turn right after, undecided, is the same stretch")
	}
	if got, _ = b.Get(key); !got.Started.Equal(t0) || !got.Stopped.IsZero() {
		t.Fatalf("it runs again from its start: %+v", got)
	}
	b.Stop(key, t0.Add(ShortWake))
	if got, _ = b.Take(key); got.Look(parked, true) {
		t.Fatalf("two minutes is work: %+v", got)
	}
	if _, ok := b.Take(key); ok {
		t.Fatal("decided twice")
	}
	b.Begin(key, wake(0))
	if !b.Begin(key, wake(ShortWake)) {
		t.Fatal("one left undecided past the window is no part of the next")
	}
	if b.Tell([2]string{"m", "other"}) || !b.Tell(key) {
		t.Fatal("told the Agent whose turn is undecided, and no other")
	}
	b.Stop(key, t0.Add(ShortWake+time.Second))
	b.Begin(key, wake(ShortWake+2*time.Second)) // the same stretch keeps it
	b.Stop(key, t0.Add(ShortWake+3*time.Second))
	if got, _ = b.Get(key); got.Look(parked, true) {
		t.Fatalf("a turn a message went into is work, however short: %+v", got)
	}
}
