package turnctx

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"
)

type clock struct{ at time.Time }

func (c *clock) now() time.Time      { return c.at }
func (c *clock) add(d time.Duration) { c.at = c.at.Add(d) }
func newBook() (*Book, *clock) {
	c := &clock{at: time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)}
	return New(c.now), c
}
func owner(id, text string) Input {
	return Input{ID: id, Origin: Owner, Owner: &OwnerInput{MessageID: id, Text: text}}
}
func persona(id string, o Origin) Input { return Input{ID: id, Origin: o, Title: "t-" + id} }

func TestTheOwnersMessageStartsAnOwnerTurn(t *testing.T) {
	b, _ := newBook()
	b.Delivered("c", owner("m1", "start the build"))
	b.Started("c")
	got, ok := b.Current("c")
	if !ok || !got.ByOwner() || got.TurnID != "m1" || got.OwnerText() != "start the build" || !got.Running || got.Kind != "" {
		t.Fatalf("turn: %+v %v", got, ok)
	}
	if ids := got.OwnerMessageIDs(); !slices.Equal(ids, []string{"m1"}) {
		t.Fatalf("ids: %v", ids)
	}
}

func TestAPersonaMessageStartsATurnTheOwnerDidNotStart(t *testing.T) {
	b, _ := newBook()
	b.Delivered("c", persona("s1", Supervision))
	b.Started("c")
	got, _ := b.Current("c")
	if got.ByOwner() || got.Origin != Supervision || got.TurnID != "s1" || got.Title != "t-s1" || len(got.Owner) != 0 {
		t.Fatalf("turn: %+v", got)
	}
}

func TestTheOwnerSpeakingMidTurnMakesTheTurnTheirs(t *testing.T) {
	b, _ := newBook()
	b.Delivered("c", persona("s1", Supervision))
	b.Started("c")
	b.Delivered("c", owner("m1", "stop that and do this"))
	got, _ := b.Current("c")
	if !got.ByOwner() || got.TurnID != "s1" || got.OwnerText() != "stop that and do this" {
		t.Fatalf("turn: %+v", got)
	}
}

func TestWorkingSnapshotPreservesTheRunningTurn(t *testing.T) {
	t.Parallel()
	b, _ := newBook()
	b.Delivered("c", owner("first", "start"))
	if b.Direct("c", "first") {
		t.Fatal("pending input granted authority")
	}
	if got, started := b.ObserveStart("c", false); !started || got.TurnID != "first" || !b.Direct("c", "first") {
		t.Fatalf("initial working snapshot: %+v", got)
	}
	if _, started := b.ObserveStart("c", false); started || !b.Direct("c", "first") {
		t.Fatal("reconnect replaced the active owner turn")
	}
	b.Delivered("c", persona("other", Supervision))
	b.Delivered("c", owner("next", "continue"))
	if _, started := b.ObserveStart("c", false); started || b.Direct("c", "next") || b.Direct("c", "first") {
		t.Fatal("reconnect promoted a mixed turn")
	}
	b.Ended("c")
	b.Delivered("c", owner("last", "start again"))
	if got, started := b.ObserveStart("c", true); !started || got.TurnID != "last" || !b.Direct("c", "last") {
		t.Fatalf("new owner turn: %+v", got)
	}
}

func TestATurnTakesOnlyItsOwnInputs(t *testing.T) {
	b, c := newBook()
	b.Delivered("c", owner("m1", "first"))
	b.Started("c")
	c.add(5 * time.Minute)
	b.Ended("c")
	c.add(time.Minute)
	b.Delivered("c", persona("s1", Schedule))
	b.Started("c")
	got, _ := b.Current("c")
	if got.ByOwner() || got.Origin != Schedule || got.TurnID != "s1" {
		t.Fatalf("the owner's earlier turn leaked into a scheduled one: %+v", got)
	}
}

func TestATurnWithNothingNewTakesWhatCameTooLateForTheTurnBefore(t *testing.T) {
	b, c := newBook()
	b.Delivered("c", persona("s1", Supervision))
	b.Started("c")
	b.Delivered("c", owner("early", "read at a tool boundary"))
	c.add(2 * time.Minute)
	b.Delivered("c", owner("late", "came as it finished"))
	c.add(5 * time.Second)
	b.Ended("c")
	c.add(time.Second)
	b.Started("c")
	got, _ := b.Current("c")
	if !got.ByOwner() || got.TurnID != "late" || got.OwnerText() != "came as it finished" {
		t.Fatalf("turn: %+v", got)
	}
}

func TestNewInputsStartTheTurnNotTheTurnBeforesLateOnes(t *testing.T) {
	b, c := newBook()
	b.Delivered("c", owner("m1", "do it"))
	b.Started("c")
	b.Delivered("c", owner("m2", "and this"))
	b.Ended("c")
	c.add(time.Second)
	b.Delivered("c", persona("s1", Supervision))
	b.Started("c")
	got, _ := b.Current("c")
	if got.ByOwner() || got.TurnID != "s1" {
		t.Fatalf("an owner message of the turn before was carried into a supervision round: %+v", got)
	}
}

func TestAMissedEndStillStartsANewTurn(t *testing.T) {
	b, c := newBook()
	b.Delivered("c", owner("m1", "do it"))
	b.Started("c")
	c.add(time.Hour)
	b.Delivered("c", persona("s1", Supervision)) // joins the turn whose end was never seen
	b.Started("c")
	got, _ := b.Current("c")
	if got.ByOwner() {
		t.Fatalf("a turn whose end was missed lent the owner's origin to the next one: %+v", got)
	}
}

func TestCurrentBeforeTheStartAndAfterTheEnd(t *testing.T) {
	b, c := newBook()
	if _, ok := b.Current("c"); ok {
		t.Fatal("an unknown conversation has a turn")
	}
	b.Delivered("c", owner("m1", "hi"))
	if got, ok := b.Current("c"); !ok || !got.ByOwner() || got.Running {
		t.Fatalf("the turn about to start: %+v %v", got, ok)
	}
	b.Started("c")
	b.Ended("c")
	c.add(Grace / 2)
	if got, ok := b.Current("c"); !ok || !got.ByOwner() || got.Running {
		t.Fatalf("a call that raced the end: %+v %v", got, ok)
	}
	c.add(Grace)
	if got, ok := b.Current("c"); ok {
		t.Fatalf("a turn long over still answers: %+v", got)
	}
}

// waits checks the owner's messages conversation c has yet to answer, by id, each with until when it counts.
func waits(t *testing.T, b *Book, when string, want ...Unanswered) {
	t.Helper()
	got := b.Unanswered("c")
	if !slices.EqualFunc(got, want, func(a, b Unanswered) bool { return a.MessageID == b.MessageID && a.Until.Equal(b.Until) }) {
		t.Fatalf("%s: %+v, want %+v", when, got, want)
	}
}

func waiting(id string, until time.Time) Unanswered {
	return Unanswered{OwnerInput: OwnerInput{MessageID: id}, Until: until}
}

func TestTheOwnersMessageIsUnansweredUntilItsTurnEnds(t *testing.T) {
	b, c := newBook()
	waits(t, b, "nothing said")
	b.Delivered("c", persona("s1", Supervision))
	b.Delivered("c", owner("m1", "look at it"))
	waits(t, b, "before its turn", waiting("m1", c.at.Add(StartsWithin)))
	b.Started("c")
	c.add(time.Hour)
	b.Delivered("c", owner("m2", "and at this"))
	waits(t, b, "while it runs", waiting("m1", time.Time{}), waiting("m2", time.Time{}))
	c.add(LateWindow + time.Second)
	b.Ended("c")
	waits(t, b, "after it")
}

func TestAMessageThatCameAsATurnEndedMayBeTheNextOnes(t *testing.T) {
	b, c := newBook()
	b.Delivered("c", persona("s1", Supervision))
	b.Started("c")
	c.add(time.Minute)
	b.Delivered("c", owner("late", "look at it"))
	c.add(5 * time.Second)
	b.Ended("c")
	waits(t, b, "between the turns", waiting("late", c.at.Add(Grace)))
	c.add(time.Second)
	b.Started("c")
	waits(t, b, "in the next one", waiting("late", time.Time{}))
	b.Ended("c")
	waits(t, b, "after it")
}

func TestARefusedMessageIsInNoTurn(t *testing.T) {
	b, c := newBook()
	theirs := func(when string, want bool) {
		t.Helper()
		if got, ok := b.Current("c"); !ok || !got.Running || got.ByOwner() != want {
			t.Fatalf("%s: %+v %v", when, got, ok)
		}
	}
	b.Delivered("c", owner("m1", "start the build"))
	b.Refused("c", "m1")
	if got, ok := b.Current("c"); ok {
		t.Fatalf("a message that never went in waits for a turn: %+v", got)
	}
	b.Delivered("c", persona("s1", Supervision))
	b.Started("c")
	theirs("the turn after it", false)
	b.Delivered("c", owner("m2", "stop"))
	theirs("one that joins the turn", true)
	b.Refused("c", "m2")
	theirs("once that is refused", false)
	b.Ended("c")
	c.add(time.Second)
	b.Started("c")
	theirs("the turn after that", false)
	b.Ended("c")
	b.Delivered("c", owner("m1", "start the build"))
	b.Started("c")
	theirs("sent again under its id", true)
}

// The computer may be seen working before the input that started its turn is noted: that input was read, so no later
// turn takes it as one that came too late.
func TestTheInputThatStartedATurnIsNotLate(t *testing.T) {
	b, c := newBook()
	b.Started("c")
	b.Delivered("c", owner("m1", "start the build"))
	if got, ok := b.Current("c"); !ok || !got.ByOwner() || got.TurnID != "m1" {
		t.Fatalf("the turn it started: %+v %v", got, ok)
	}
	c.add(time.Second)
	b.Ended("c")
	c.add(time.Second)
	b.Started("c")
	if got, _ := b.Current("c"); got.ByOwner() || got.TurnID != "" {
		t.Fatalf("the next turn: %+v", got)
	}
}

// What came too late for a turn starts only a turn that begins within Grace of its end, as Unanswered says.
func TestLateInputsStartOnlyATurnThatFollowsAtOnce(t *testing.T) {
	b, c := newBook()
	b.Delivered("c", persona("s1", Supervision))
	b.Started("c")
	b.Delivered("c", owner("late", "came as it finished"))
	b.Ended("c")
	c.add(Grace + time.Second)
	waits(t, b, "once no turn followed")
	b.Started("c")
	if got, _ := b.Current("c"); got.ByOwner() || got.TurnID != "" {
		t.Fatalf("a turn long after: %+v", got)
	}
}

// Delivered says whether it counted the input, so that a send that did not go in takes back only its own note.
func TestARetryIsNotCountedTwice(t *testing.T) {
	b, _ := newBook()
	if !b.Delivered("c", owner("m1", "hi")) || b.Delivered("c", owner("m1", "hi")) {
		t.Fatal("waiting for its turn")
	}
	b.Started("c")
	if b.Delivered("c", owner("m1", "hi")) {
		t.Fatal("in its turn")
	}
}

func TestAnIdleConversationIsForgotten(t *testing.T) {
	b, c := newBook()
	b.Delivered("old", owner("m1", "hi"))
	c.add(Keep + time.Minute)
	b.Delivered("new", owner("m2", "hello"))
	if _, ok := b.Current("old"); ok {
		t.Fatal("a conversation idle for longer than Keep is still remembered")
	}
}

func TestATurnKeepsItsFirstInputAndTheOwnersWords(t *testing.T) {
	b, _ := newBook()
	b.Delivered("c", persona("s0", Supervision))
	b.Started("c")
	b.Delivered("c", owner("m1", "keep me"))
	for i := range 3 * inputsMost {
		b.Delivered("c", persona(fmt.Sprintf("n%d", i), System))
	}
	got, _ := b.Current("c")
	if got.TurnID != "s0" || !got.ByOwner() || got.OwnerText() != "keep me" {
		t.Fatalf("bounded turn: %+v", got)
	}
}

func TestTheContextCarriesTheTurn(t *testing.T) {
	ctx := context.Background()
	if OwnerTurn(ctx) {
		t.Fatal("no turn is the owner's")
	}
	ctx = With(ctx, TurnContext{Origin: Owner})
	if got, ok := From(ctx); !ok || !got.ByOwner() || !OwnerTurn(ctx) {
		t.Fatalf("from: %+v %v", got, ok)
	}
	if OwnerTurn(With(context.Background(), TurnContext{Origin: Schedule})) {
		t.Fatal("a scheduled turn is the owner's")
	}
}

func TestANilBookKnowsNothing(t *testing.T) {
	var b *Book
	b.Delivered("c", owner("m1", "hi"))
	b.Started("c")
	b.Refused("c", "m1")
	b.Ended("c")
	if _, ok := b.Current("c"); ok || b.Unanswered("c") != nil {
		t.Fatal("a nil book has a turn")
	}
}

// OwnerMessageIDs are the client_msg_ids of the owner's messages in this turn, oldest first.
func (t TurnContext) OwnerMessageIDs() []string {
	ids := make([]string, 0, len(t.Owner))
	for _, o := range t.Owner {
		if o.MessageID != "" {
			ids = append(ids, o.MessageID)
		}
	}
	return ids
}
