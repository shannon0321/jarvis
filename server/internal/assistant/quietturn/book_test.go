package quietturn

import (
	"slices"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu sync.Mutex
	at time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.at }
func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(d)
}

func start() *fakeClock { return &fakeClock{at: time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)} }

func TestAHoldLastsUntilSomeoneElseSpeaks(t *testing.T) {
	t.Parallel()
	clock := start()
	b := New(Dependencies{Clock: clock})
	b.Hold("c1")
	if at, ok := b.HeldSince("c1"); !ok || !at.Equal(clock.Now()) || !b.Held("c1") {
		t.Fatalf("hold: %v %v", at, ok)
	}
	if got := b.HeldIDs(); !slices.Equal(got, []string{"c1"}) {
		t.Fatalf("held ids: %v", got)
	}
	if !b.Release("c1") || b.Held("c1") {
		t.Fatal("release did not end the hold")
	}
	if b.Release("c1") {
		t.Fatal("a second release reported a hold")
	}
}

func TestEffectMarksOnlyAHeldTurnShown(t *testing.T) {
	t.Parallel()
	b := New(Dependencies{Clock: start()})
	b.Effect("c1", "card")
	if b.Shown("c1") {
		t.Fatal("a turn nobody held was marked shown")
	}
	b.Hold("c1")
	b.Effect("c1", "card")
	if !b.Shown("c1") {
		t.Fatal("a held turn that reached the owner is not shown")
	}
	b.Hold("c1") // the next supervision message starts a new turn
	if b.Shown("c1") {
		t.Fatal("a new hold kept the earlier turn's shown mark")
	}
}

func TestExpireDropsOldHolds(t *testing.T) {
	t.Parallel()
	clock := start()
	b := New(Dependencies{Clock: clock, Max: time.Hour})
	b.Hold("c1")
	b.Effect("c1", "card")
	clock.add(30 * time.Minute)
	b.Hold("c2")
	if b.Expire() {
		t.Fatal("expired a hold inside the maximum")
	}
	clock.add(45 * time.Minute)
	if !b.Expire() || b.Held("c1") || b.Shown("c1") || !b.Held("c2") {
		t.Fatalf("expire: c1 held %v shown %v, c2 held %v", b.Held("c1"), b.Shown("c1"), b.Held("c2"))
	}
}

func TestANilBookHoldsNothing(t *testing.T) {
	t.Parallel()
	var b *Book
	if _, ok := b.HeldSince("c1"); ok {
		t.Fatal("a nil book reported a hold")
	}
}

func TestTodoIsTheOneToDoOfTheHold(t *testing.T) {
	b := New(Dependencies{})
	if got := b.Todo("a"); got != "" {
		t.Fatalf("not held: %q", got)
	}
	b.Hold("a", "t1")
	b.Hold("a", "t1")
	if got := b.Todo("a"); got != "t1" {
		t.Fatalf("one to-do: %q", got)
	}
	b.Hold("a", "t2")
	if got := b.Todo("a"); got != "" {
		t.Fatalf("two to-dos: %q", got)
	}
	b.Release("a")
	b.Hold("a", "t3")
	if got := b.Todo("a"); got != "t3" {
		t.Fatalf("a new hold starts over: %q", got)
	}
	b.Hold("a", "")
	if got := b.Todo("a"); got != "" {
		t.Fatalf("a message that does not say: %q", got)
	}
}

func TestASupervisionTurnWithoutEffectIsArchived(t *testing.T) {
	t.Parallel()
	b := New(Dependencies{Clock: start()})
	b.Begin("c1", "t1", "supervision")
	if got := b.Stamps("c1"); len(got) != 0 {
		t.Fatalf("a running turn is not stamped: %v", got)
	}
	st, ok := b.End("c1")
	if !ok || st != (Stamp{TurnID: "t1", Visibility: Archived}) {
		t.Fatalf("stamp: %v %v", st, ok)
	}
	if got := b.Stamps("c1"); got["t1"] != Archived {
		t.Fatalf("stamps: %v", got)
	}
	if _, ok := b.End("c1"); ok {
		t.Fatal("a second end made a stamp")
	}
}

func TestAnEffectInASupervisionTurnShowsIt(t *testing.T) {
	t.Parallel()
	b := New(Dependencies{Clock: start()})
	b.Begin("c1", "t1", "supervision")
	b.Effect("c1", "notify_user")
	if st, _ := b.End("c1"); st.Visibility != Shown {
		t.Fatalf("stamp: %v", st)
	}
}

func TestOtherOriginsAreAlwaysShown(t *testing.T) {
	t.Parallel()
	b := New(Dependencies{Clock: start()})
	for i, origin := range []string{"owner", "schedule", "relay", "wake", "system", ""} {
		id := string(rune('a' + i))
		b.Begin("c1", id, origin)
		if st, ok := b.End("c1"); !ok || st.Visibility != Shown {
			t.Fatalf("%q: %v %v", origin, st, ok)
		}
	}
}

func TestALateEffectFlipsAnArchivedStampWithinTheWindow(t *testing.T) {
	t.Parallel()
	clock := start()
	b := New(Dependencies{Clock: clock})
	b.Begin("c1", "t1", "supervision")
	b.End("c1")
	clock.add(LateWindow - time.Second)
	if !b.Effect("c1", "card") {
		t.Fatal("a late effect did not flip the stamp")
	}
	if got := b.Stamps("c1")["t1"]; got != Shown {
		t.Fatalf("stamp: %v", got)
	}
	if b.Effect("c1", "card") {
		t.Fatal("a shown stamp flipped again")
	}
}

func TestALateEffectAfterTheWindowChangesNothing(t *testing.T) {
	t.Parallel()
	clock := start()
	b := New(Dependencies{Clock: clock})
	b.Begin("c1", "t1", "supervision")
	b.End("c1")
	clock.add(LateWindow + time.Second)
	if b.Effect("c1", "card") || b.Stamps("c1")["t1"] != Archived {
		t.Fatal("an effect after the window changed the stamp")
	}
}

func TestAnEffectOnlyReachesTheLatestTurn(t *testing.T) {
	t.Parallel()
	b := New(Dependencies{Clock: start()})
	b.Begin("c1", "t1", "supervision")
	b.End("c1")
	b.Begin("c1", "t2", "supervision")
	b.End("c1")
	b.Effect("c1", "card")
	got := b.Stamps("c1")
	if got["t1"] != Archived || got["t2"] != Shown {
		t.Fatalf("stamps: %v", got)
	}
}

func TestABeginEndsTheTurnStillOpen(t *testing.T) {
	t.Parallel()
	b := New(Dependencies{Clock: start()})
	b.Begin("c1", "t1", "supervision")
	if !b.Begin("c1", "t2", "owner") {
		t.Fatal("the open turn was not ended")
	}
	if got := b.Stamps("c1"); got["t1"] != Archived || len(got) != 1 {
		t.Fatalf("stamps: %v", got)
	}
	if b.Begin("", "x", "owner") || b.Begin("c1", "", "owner") {
		t.Fatal("a begin without ids counted")
	}
}

func TestStampsAreBoundedAndExpire(t *testing.T) {
	t.Parallel()
	clock := start()
	b := New(Dependencies{Clock: clock})
	for i := 0; i < StampsMost+5; i++ {
		b.Begin("c1", "t"+string(rune('A'+i%26))+string(rune('a'+i/26)), "supervision")
		b.End("c1")
	}
	if got := b.Stamps("c1"); len(got) != StampsMost {
		t.Fatalf("stamps kept: %d", len(got))
	}
	clock.add(StampKeep + time.Minute)
	b.Expire()
	if got := b.Stamps("c1"); len(got) != 0 || len(b.StampedIDs()) != 0 {
		t.Fatalf("stamps after expiry: %v", got)
	}
}

func TestAnEffectKeepsTheHoldBehaviour(t *testing.T) {
	t.Parallel()
	b := New(Dependencies{Clock: start()})
	b.Hold("c1")
	b.Begin("c1", "t1", "supervision")
	b.Effect("c1", "notify_user")
	if !b.Shown("c1") {
		t.Fatal("effect did not show the held turn")
	}
	b.Release("c1")
	if b.Shown("c1") {
		t.Fatal("release kept shown")
	}
}

func TestRolloverIsQuietUntilAnOwnerEffect(t *testing.T) {
	t.Parallel()
	b := New(Dependencies{Clock: start()})
	b.Begin("c", "first", "rollover")
	if st, _ := b.End("c"); st.Visibility != Archived {
		t.Fatal("the brief is internal")
	}
	b.Begin("c", "second", "rollover")
	b.Effect("c", "notify_user")
	if st, _ := b.End("c"); st.Visibility != Shown {
		t.Fatal("a real owner notification stays visible")
	}
}
