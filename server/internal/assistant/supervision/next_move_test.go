package supervision

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestOwedGroupsBySeatOldestFirst(t *testing.T) {
	t.Parallel()
	now := time.Unix(100, 0)
	late := NextMove{"b", "g", "supervisor", "box/lead", now}
	early := NextMove{"a", "g", "supervisor", "box/lead", now.Add(-time.Minute)}
	main := NextMove{"c", "g", "main", "box/lead", now}
	moves := []NextMove{late, main, early, {"d", "g", "supervisor", "box/other", now}}
	before := slices.Clone(moves)
	if !slices.Equal(Owed(moves, "box/lead"), []NextMove{early, late}) || !slices.Equal(Owed(moves, "main"), []NextMove{main}) || !slices.Equal(moves, before) {
		t.Fatalf("wrong seat, order or mutation: %v", moves)
	}
}

func TestSeatRemindersStopAtTheOwnerUntilTheGoalChanges(t *testing.T) {
	t.Parallel()
	var b StallBook
	now := time.Unix(100, 0)
	moves := []NextMove{{"b", "g", "supervisor", "box/lead", now}, {"a", "g", "supervisor", "box/lead", now.Add(-time.Minute)}, {"other", "g", "system", "box/lead", now}}
	check := func(wait time.Duration, busy string, want ...Reminder) {
		t.Helper()
		now = now.Add(wait)
		if got := b.Reminders(now, moves, map[string]bool{busy: true}); !reflect.DeepEqual(got, want) {
			t.Fatalf("at %v got %+v, want %+v", now, got, want)
		}
	}
	ids := []string{"a", "b"}
	first := Reminder{"box/lead", ids, 1}
	check(0, "")
	check(StallGrace-time.Second, "")
	check(time.Second, "box/lead")
	check(0, "", first)
	check(StallRecoverWithin-time.Second, "")
	check(time.Second, "", Reminder{"box/lead", ids, 2})
	check(StallRecoverWithin, "main")
	check(0, "", Reminder{"main", ids, 1})
	check(StallRecoverWithin, "", Reminder{"main", ids, 2})
	check(StallRecoverWithin, "main")
	check(0, "", Reminder{"owner", ids, 1})
	check(24*time.Hour, "")
	moves[2].Since = now
	check(0, "")
	check(StallGrace, "", first)
	check(StallRecoverWithin, "", Reminder{"box/lead", ids, 2})
	check(StallRecoverWithin, "", Reminder{"main", ids, 1})
	moves = nil
	check(StallRecoverWithin, "")
}

func TestRemindersShareOneBudgetAcrossGoalsAndStopForTheWholeGoal(t *testing.T) {
	t.Parallel()
	var b StallBook
	now := time.Unix(100, 0)
	moves := []NextMove{{"one", "g", "main", "", now}, {"three", "g", "supervisor", "box/lead", now}}
	b.Reminders(now, moves, nil)
	now = now.Add(StallGrace / 2)
	moves = append(moves, NextMove{"two", "other", "main", "", now})
	busy := map[string]bool{"box/lead": true}
	b.Reminders(now, moves, busy)
	var got []Reminder
	for n := 1; n <= 24; n++ {
		got = append(got, b.Reminders(now.Add(time.Duration(n)*StallGrace/2), moves, busy)...)
	}
	got = append(got, b.Reminders(now.Add(time.Hour), moves, nil)...)
	ids := []string{"one", "two"}
	want := []Reminder{{"main", ids, 1}, {"main", ids, 2}, {"owner", ids, 1}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mixed seats: got %v, want %v", got, want)
	}
}

func TestRemindersOnlyChargeGoalsTheSeatSaw(t *testing.T) {
	t.Parallel()
	now := time.Unix(100, 0)
	var b StallBook
	moves := []NextMove{{"a", "a", "main", "", now}, {"b", "b", "supervisor", "box/lead", now}}
	b.Reminders(now, moves, nil)
	now = now.Add(StallGrace)
	for range 2 {
		b.Reminders(now, moves, nil)
		now = now.Add(StallRecoverWithin)
	}
	got := b.Reminders(now, moves, nil)
	slices.SortFunc(got, func(a, b Reminder) int { return strings.Compare(a.Seat, b.Seat) })
	want := []Reminder{{"main", []string{"b"}, 1}, {"owner", []string{"a"}, 1}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestChangingWorkCannotPostponeAnotherGoal(t *testing.T) {
	t.Parallel()
	now := time.Unix(100, 0)
	var b StallBook
	moves := []NextMove{{"a", "a", "main", "", now}, {"b", "b", "main", "", now}}
	b.Reminders(now, moves, nil)
	var got []Reminder
	for range 4 {
		now = now.Add(StallGrace / 2)
		moves[1].Since = now
		got = append(got, b.Reminders(now, moves, nil)...)
	}
	if len(got) != 1 || !slices.Contains(got[0].Todos, "a") {
		t.Fatalf("overdue goal: %v", got)
	}
}
