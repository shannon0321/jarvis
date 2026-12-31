package rooms_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomstest"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// waits reads the timers that are set until one of d.
func waits(armed <-chan time.Duration, d time.Duration) {
	for <-armed != d {
	}
}

// holds reads the timers that are set until one of a second, and fails when a call comes instead.
func holds(t *testing.T, armed <-chan time.Duration, called <-chan struct{}) {
	t.Helper()
	for {
		select {
		case <-called:
			t.Fatal("called again at once")
		case d := <-armed:
			if d == time.Second {
				return
			}
		}
	}
}

// runs keeps a side running until the test ends.
func runs(t *testing.T, s *roomstest.Side) context.CancelFunc {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Domain.Run(ctx)
	}()
	stop := func() {
		cancel()
		<-done // every loop ends with its context
	}
	t.Cleanup(stop)
	return stop
}

// A waiting call is answered at once when there is news, else when its wait is over, within ten seconds while somebody
// is at work, and when the caller leaves or the host stops.
func TestTheWaitingAnswer(t *testing.T) {
	n, alice, bob, room := pair(t)
	armed := n.Clock.Armed()
	call := func(ctx context.Context) chan error {
		done := make(chan error, 1)
		go func() {
			_, err := bob.Domain.Exchange(ctx, room, assistantwire.RoomWaitMax)
			done <- err
		}()
		return done
	}
	waiting := call(context.Background())
	waits(armed, 25*time.Second)
	if _, err := alice.Domain.Send(context.Background(), rooms.Say{Room: room, Text: "News."}); err != nil {
		t.Fatal(err)
	}
	if err := <-waiting; err != nil || len(bob.Lines(room)) != 2 {
		t.Fatalf("news: %v, %d lines", err, len(bob.Lines(room)))
	}

	waiting = call(context.Background())
	waits(armed, 25*time.Second)
	alice.Domain.DrainSync()
	if err := <-waiting; err != nil {
		t.Fatal(err)
	}
	alice.Domain.ResumeSync()
	waiting = call(context.Background())
	waits(armed, 25*time.Second)
	n.Clock.Advance(25 * time.Second)
	if err := <-waiting; err != nil {
		t.Fatal(err)
	}

	alice.Domain.Doing(row(t, alice, room).Session.SessionID, "thinking")
	if err := <-call(context.Background()); err != nil { // news of what Alice's assistant is at
		t.Fatal(err)
	}
	waiting = call(context.Background())
	waits(armed, 10*time.Second)
	n.Clock.Advance(10 * time.Second)
	if err := <-waiting; err != nil || len(row(t, bob, room).Now) != 1 {
		t.Fatalf("at work: %v %+v", err, row(t, bob, room).Now)
	}

	ctx, leave := context.WithCancel(context.Background())
	waiting = call(ctx)
	waits(armed, 10*time.Second)
	leave()
	if err := <-waiting; err == nil {
		t.Fatal("a caller that left was answered")
	}

	alice.Say(room, "A line in its five seconds sets a timer.")
	stop := runs(t, alice)
	waits(armed, 5*time.Second)
	waiting = call(context.Background())
	waits(armed, 10*time.Second)
	stop()
	if err := <-waiting; err != nil {
		t.Fatalf("a stopping host: %v", err)
	}
}

// The loops of a running member bring the lines both ways without anybody calling them.
func TestTheLinkLoops(t *testing.T) {
	n, alice, bob, room := pair(t)
	armed := n.Clock.Armed()
	heard := func(s *roomstest.Side) chan string {
		ch := make(chan string, 16)
		s.Configure = func(d *rooms.Dependencies) {
			d.Notify = func(_ context.Context, _ rooms.Room, l assistantwire.RoomLine) { ch <- string(l.Body) }
		}
		s.Start()
		return ch
	}
	toAlice, toBob := heard(alice), heard(bob)
	runs(t, alice)
	runs(t, bob)
	waits(armed, time.Second) // the host's first answer comes at once
	n.Clock.Advance(time.Second)
	waits(armed, 25*time.Second)
	alice.Say(room, "From Alice.")
	n.Clock.Advance(5 * time.Second)
	if got := <-toBob; got != `{"text":"From Alice."}` {
		t.Fatalf("Bob heard %s", got)
	}
	bob.Say(room, "From Bob.")
	n.Clock.Advance(5 * time.Second)
	if got := <-toAlice; got != `{"text":"From Bob."}` {
		t.Fatalf("Alice heard %s", got)
	}
}

// A host that cannot be reached is tried after 1, 2, 4 … 60 seconds; the room says since when it is away.
func TestBackingOff(t *testing.T) {
	n, _, bob, room := pair(t)
	armed := n.Clock.Armed()
	var lost atomic.Bool
	lost.Store(true)
	n.Lose = func() (bool, bool) { return lost.Load(), false }
	since := n.Clock.Now()
	runs(t, bob)
	for _, pause := range []time.Duration{1, 2, 4, 8, 16, 32, 60, 60} {
		if got := <-armed; got != pause*time.Second {
			t.Fatalf("pause %v, want %v", got, pause*time.Second)
		}
		if got := row(t, bob, room).AwaySince; got == nil || !got.Equal(since) {
			t.Fatalf("away since %v, want %v", got, since)
		}
		if pause == 60 {
			lost.Store(false)
		}
		n.Clock.Advance(pause * time.Second)
		if pause == 60 {
			break
		}
	}
	waits(armed, 25*time.Second) // through again: the next call waits
	if got := row(t, bob, room).AwaySince; got != nil {
		t.Fatalf("back, still away since %v", got)
	}
}

// However fast either assistant changes what it is at, the member makes at most one call of each kind a second, which
// the host's budget allows.
func TestABusySideIsCalledAtMostOnceASecond(t *testing.T) {
	n, alice, bob, room := pair(t)
	armed := n.Clock.Armed()
	listens := make(chan struct{}, 100) // waiting calls that start,
	spoke := make(chan struct{}, 100)   // and calls without waiting that are done
	bob.Configure = func(d *rooms.Dependencies) {
		call := d.Call
		d.Call = func(ctx context.Context, link rooms.Link, in assistantwire.RoomSync) (assistantwire.RoomSync, error) {
			if in.Wait > 0 {
				listens <- struct{}{}
				return call(ctx, link, in)
			}
			defer func() { spoke <- struct{}{} }()
			return call(ctx, link, in)
		}
	}
	bob.Start()
	session := func(s *roomstest.Side) string { return row(t, s, room).Session.SessionID }
	mine, hosts := session(bob), session(alice)
	runs(t, bob)
	<-listens
	holds(t, armed, listens) // the first answer comes at once; the next waiting call starts a second later
	n.Clock.Advance(time.Second)
	<-listens
	waits(armed, 25*time.Second)

	bob.Domain.Doing(mine, "thinking") // the first word goes at once,
	<-spoke
	bob.Domain.Doing(mine, "checking") // the next one a second later
	holds(t, armed, spoke)
	n.Clock.Advance(time.Second)
	<-spoke

	alice.Domain.Doing(hosts, "thinking") // a waiting call older than a second is followed at once,
	<-listens
	alice.Domain.Doing(hosts, "checking") // a fresh one a second later
	holds(t, armed, listens)
}

// A refusal that says when to try again is not tried sooner.
func TestARefusalThatSaysWhenIsNotTriedSooner(t *testing.T) {
	n, _, bob, _ := pair(t)
	var calls atomic.Int32
	bob.Configure = func(d *rooms.Dependencies) {
		d.Call = func(context.Context, rooms.Link, assistantwire.RoomSync) (assistantwire.RoomSync, error) {
			calls.Add(1)
			return assistantwire.RoomSync{}, &rooms.Failure{Code: assistantwire.CodeRoomUnreachable, After: 15 * time.Minute}
		}
	}
	bob.Start()
	armed := n.Clock.Armed()
	runs(t, bob)
	for i := range 2 {
		waits(armed, 15*time.Minute)
		if got := calls.Load(); got != int32(i+1) {
			t.Fatalf("%d calls", got)
		}
		n.Clock.Advance(15 * time.Minute)
	}
}

// A call with a wait can also bring messages. Even if its reply is lost during
// replacement, the next exchange must converge without duplicating either side.
func TestSyncAcrossHostReload(t *testing.T) {
	n, alice, bob, room := pair(t)
	alice.Domain.DrainSync()
	alice.Say(room, "From Alice.")
	bob.Say(room, "From Bob.")
	n.Advance(5 * time.Second)
	n.Lose = func() (bool, bool) { return false, true }
	if _, err := bob.Domain.Exchange(t.Context(), room, assistantwire.RoomWaitMax); err == nil {
		t.Fatal("expected a lost reply")
	}
	want := []string{"01 Alice: connected", "02 Alice: From Alice.", "03 Bob: From Bob."}
	same(t, said(t, alice, room), want...)
	alice.Start()
	n.Lose = nil
	exchange(t, bob, room)
	same(t, said(t, alice, room), want...)
	same(t, said(t, bob, room), want...)
}
