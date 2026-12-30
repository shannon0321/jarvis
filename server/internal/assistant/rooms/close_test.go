package rooms_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomstest"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

func closedBy(t *testing.T, s *roomstest.Side, room, by string) {
	t.Helper()
	if got := row(t, s, room); got.State != "closed" || got.ClosedBy != by {
		t.Fatalf("%s: %s by %q, want closed by %q", s.Name, got.State, got.ClosedBy, by)
	}
}

// refused checks that nothing can be said into a closed chat, while its lines stay readable.
func refused(t *testing.T, s *roomstest.Side, room string) {
	t.Helper()
	status, code, _ := s.Route(http.MethodPost, "/api/v1/rooms/"+room+"/lines", assistantwire.RoomSay{ID: roomstest.ID("line_"), Text: "Still there?"})
	if status != http.StatusConflict || code != "room_closed" {
		t.Fatalf("%s: a line into a closed chat: %d %s", s.Name, status, code)
	}
	if len(s.Lines(room)) == 0 {
		t.Fatalf("%s: the lines are gone", s.Name)
	}
}

// Either side ends the link; both see who did, the host's hub ends the credential, and the lines stay.
func TestDisconnecting(t *testing.T) {
	t.Parallel()
	t.Run("the host", func(t *testing.T) {
		n, alice, bob, room := pair(t)
		say(t, n, alice, bob, room, "Bye.")
		alice.Leave(room)
		closedBy(t, alice, room, "me")
		if len(alice.Revoked) != 0 {
			t.Fatal("revoked before the member heard")
		}
		exchange(t, bob, room)
		closedBy(t, bob, room, "them")
		n.Advance(0)
		if !slices.Equal(alice.Revoked, []string{room}) {
			t.Fatalf("revoked: %v", alice.Revoked)
		}
		refused(t, alice, room)
		refused(t, bob, room)
		if done, err := bob.Exchange(room); !done || err != nil {
			t.Fatalf("still calling: %v %v", done, err)
		}
	})
	t.Run("the member", func(t *testing.T) {
		n, alice, bob, room := pair(t)
		say(t, n, bob, bob, room, "Bye.")
		bob.Leave(room)
		closedBy(t, bob, room, "me")
		exchange(t, bob, room)
		closedBy(t, alice, room, "them")
		n.Advance(0)
		if !slices.Equal(alice.Revoked, []string{room}) {
			t.Fatalf("revoked: %v", alice.Revoked)
		}
		if done, err := bob.Exchange(room); !done || err != nil {
			t.Fatalf("still calling: %v %v", done, err)
		}
		refused(t, alice, room)
	})
	t.Run("the host while the member stays away", func(t *testing.T) {
		n, alice, bob, room := pair(t)
		alice.Leave(room)
		n.Advance(24*time.Hour - time.Second)
		if len(alice.Revoked) != 0 {
			t.Fatal("revoked early")
		}
		alice.Start() // a restart keeps the plan
		n.Advance(time.Second)
		if !slices.Equal(alice.Revoked, []string{room}) {
			t.Fatalf("revoked: %v", alice.Revoked)
		}
		exchange(t, bob, room) // the hub refuses the credential
		closedBy(t, bob, room, "them")
	})
	// Back within the day, the member hears it from the host, and the credential ends at once.
	t.Run("the host while the member is away for an hour", func(t *testing.T) {
		n, alice, bob, room := pair(t)
		alice.Leave(room)
		n.Advance(time.Hour)
		if len(alice.Revoked) != 0 {
			t.Fatal("revoked before the member heard")
		}
		exchange(t, bob, room)
		closedBy(t, bob, room, "them")
		n.Advance(0)
		if !slices.Equal(alice.Revoked, []string{room}) {
			t.Fatalf("revoked: %v", alice.Revoked)
		}
	})
	// A waiting call brings the news: the member says that it heard, and the credential ends at once.
	t.Run("the host while the member waits", func(t *testing.T) {
		n, alice, bob, room := pair(t)
		exchange(t, bob, room) // nothing left to tell
		armed := n.Clock.Armed()
		done := make(chan error, 1)
		go func() {
			_, err := bob.Domain.Exchange(context.Background(), room, assistantwire.RoomWaitMax)
			done <- err
		}()
		select {
		case <-armed:
		case err := <-done:
			t.Fatalf("answered without waiting: %v", err)
		}
		alice.Leave(room)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		closedBy(t, bob, room, "them")
		n.Advance(0)
		if !slices.Equal(alice.Revoked, []string{room}) {
			t.Fatalf("revoked: %v", alice.Revoked)
		}
	})
	t.Run("the member while the host is away", func(t *testing.T) {
		n, alice, bob, room := pair(t)
		bob.Leave(room)
		n.Lose = func() (bool, bool) { return true, false }
		if done, err := bob.Exchange(room); done || err == nil {
			t.Fatalf("gave up at once: %v %v", done, err)
		}
		bob.Start()
		n.Advance(23 * time.Hour)
		if done, err := bob.Exchange(room); done || err == nil {
			t.Fatalf("gave up early: %v %v", done, err)
		}
		n.Advance(time.Hour)
		if done, _ := bob.Exchange(room); !done {
			t.Fatal("calls for ever")
		}
		n.Lose = nil
		closedBy(t, bob, room, "me")
		if got := row(t, alice, room); got.State != "open" || got.AwaySince == nil {
			t.Fatalf("the host: %+v", got)
		}
	})
}

// Words that differ, or an invitation taken back, leave nothing; the other side hears who ended it.
func TestRefusingBeforeItOpens(t *testing.T) {
	t.Parallel()
	t.Run("taking the invitation back", func(t *testing.T) {
		t.Parallel()
		n := roomstest.New(t)
		alice, bob := n.Side("Alice", "Friday"), n.Side("Bob", "Kira")
		room, invitation := alice.Invite()
		alice.Leave(room)
		n.Advance(0)
		if _, ok := alice.Row(room); ok || !slices.Equal(alice.Revoked, []string{room}) {
			t.Fatalf("still here, revoked %v", alice.Revoked)
		}
		if status, code, _ := bob.Route(http.MethodPost, "/api/v1/rooms/join", assistantwire.RoomInvitationText{Invitation: invitation}); code != "room_expired" {
			t.Fatalf("joined a withdrawn invitation: %d %s", status, code)
		}
	})
	t.Run("the host refuses the words", func(t *testing.T) {
		t.Parallel()
		n := roomstest.New(t)
		alice, bob := n.Side("Alice", "Friday"), n.Side("Bob", "Kira")
		room, invitation := alice.Invite()
		bob.Join(invitation)
		bob.Agree(room)
		alice.Leave(room)
		if _, ok := alice.Row(room); ok {
			t.Fatal("Alice keeps a room she refused")
		}
		exchange(t, bob, room)
		closedBy(t, bob, room, "them")
		n.Advance(time.Minute)
		if !slices.Equal(alice.Revoked, []string{room}) {
			t.Fatalf("revoked: %v", alice.Revoked)
		}
		if _, err := alice.Domain.Sync(context.Background(), room, assistantwire.RoomSync{V: 1}); rooms.CodeOf(err) != "room_unknown" {
			t.Fatalf("still there: %v", err)
		}
		bob.Leave(room)
		if _, ok := bob.Row(room); ok {
			t.Fatal("a room that never opened stays after leaving it")
		}
	})
	t.Run("the member refuses the words", func(t *testing.T) {
		t.Parallel()
		n := roomstest.New(t)
		alice, bob := n.Side("Alice", "Friday"), n.Side("Bob", "Kira")
		room, invitation := alice.Invite()
		bob.Join(invitation)
		bob.Leave(room)
		if _, ok := bob.Row(room); ok {
			t.Fatal("Bob sees a room he refused")
		}
		exchange(t, bob, room)
		closedBy(t, alice, room, "them")
		n.Advance(0)
		if !slices.Equal(alice.Revoked, []string{room}) {
			t.Fatalf("revoked: %v", alice.Revoked)
		}
		if _, err := bob.Domain.Sync(context.Background(), room, assistantwire.RoomSync{V: 1}); rooms.CodeOf(err) != "room_unknown" {
			t.Fatalf("Bob still has it: %v", err)
		}
		n.Advance(24 * time.Hour)
		if _, ok := alice.Row(room); ok {
			t.Fatal("a room that never opened outlived a day")
		}
	})
}

// A room that does not open within a day is deleted on both sides; an open one stays.
func TestExpiry(t *testing.T) {
	t.Parallel()
	n := roomstest.New(t)
	alice, bob, carol := n.Side("Alice", "Friday"), n.Side("Bob", "Kira"), n.Side("Carol", "Otto")
	open := n.Connect(alice, bob)
	waiting, invitation := alice.Invite()
	compared, second := carol.Invite()
	bob.Join(second)
	n.Clock.Advance(24*time.Hour - time.Second)
	if _, ok := alice.Row(waiting); !ok {
		t.Fatal("deleted early")
	}
	n.Clock.Advance(time.Second)
	// Before the timer ran, a late taker is refused too.
	if status, code, _ := bob.Route(http.MethodPost, "/api/v1/rooms/join", assistantwire.RoomInvitationText{Invitation: invitation}); code != "room_expired" {
		t.Fatalf("an old invitation: %d %s", status, code)
	}
	n.Advance(0)
	for side, room := range map[*roomstest.Side]string{alice: waiting, bob: compared, carol: compared} {
		if _, ok := side.Row(room); ok {
			t.Fatalf("%s keeps %s", side.Name, room)
		}
	}
	if !slices.Contains(carol.Revoked, compared) {
		t.Fatalf("revoked: %v", carol.Revoked)
	}
	if _, ok := alice.Row(open); !ok {
		t.Fatal("the open chat is gone")
	}
}

// After a link ends, a new invitation connects the two again, next to the old chat.
func TestConnectingAgain(t *testing.T) {
	n, alice, bob, room := pair(t)
	alice.Leave(room)
	exchange(t, bob, room)
	n.Advance(time.Minute)
	again := n.Connect(alice, bob)
	if got := row(t, bob, again); got.State != "open" {
		t.Fatalf("again: %+v", got)
	}
	say(t, n, bob, bob, again, "Back.")
	same(t, said(t, alice, again), "01 Alice: connected", "02 Bob: Back.")
	if rows, _, _ := alice.Domain.Rows(context.Background()); len(rows) != 2 {
		t.Fatalf("rooms: %d", len(rows))
	}
	rooms_, err := alice.Domain.List(context.Background())
	if err != nil || len(rooms_) != 2 || rooms_[0].ID != again || rooms_[0].Others[0].Assistant != "Kira" {
		t.Fatalf("list: %+v %v", rooms_, err)
	}
}

// A side that calls too often is told so and waits, without reading as away; a caller without the link's key has a
// budget of its own, so it costs the member nothing.
func TestCallingTooOften(t *testing.T) {
	n, alice, bob, room := pair(t)
	var err error
	for range 200 {
		if _, err = bob.Exchange(room); err != nil {
			break
		}
	}
	if rooms.CodeOf(err) != "room_busy" {
		t.Fatalf("never refused: %v", err)
	}
	if got := row(t, bob, room).AwaySince; got != nil {
		t.Fatalf("away since %v for calling too often", got)
	}
	n.Advance(20 * time.Second)
	exchange(t, bob, room)

	stranger := func() (int, string) {
		status, code, _ := alice.Call(room, `{"v":1,"key":"not the key"}`)
		return status, code
	}
	for range 10 {
		if status, code := stranger(); status != http.StatusForbidden || code != "room_key" {
			t.Fatalf("a stranger: %d %s", status, code)
		}
	}
	if status, code := stranger(); status != http.StatusTooManyRequests || code != "room_busy" {
		t.Fatalf("a stranger's eleventh call: %d %s", status, code)
	}
	if status, code, _ := alice.Call(room, `{"v":1,"hello":{"commit":"00"}}`); code != "room_busy" {
		t.Fatalf("a stranger's handshake: %d %s", status, code)
	}
	for range 20 {
		exchange(t, bob, room)
	}
	// After a restart the host still knows the member's key from the start.
	alice.Start()
	n.Advance(0)
	for range 12 {
		stranger()
	}
	exchange(t, bob, room)
}

// Only the newest waiting call of a room waits.
func TestOnlyTheNewestCallWaits(t *testing.T) {
	n, _, bob, room := pair(t)
	armed := n.Clock.Armed()
	call := func() chan error {
		done := make(chan error, 1)
		go func() {
			_, err := bob.Domain.Exchange(context.Background(), room, assistantwire.RoomWaitMax)
			done <- err
		}()
		return done
	}
	first := call()
	waits(armed, 25*time.Second)
	second := call()
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	waits(armed, 25*time.Second)
	select {
	case err := <-second:
		t.Fatalf("the newest was answered too: %v", err)
	default:
	}
	n.Clock.Advance(25 * time.Second)
	if err := <-second; err != nil {
		t.Fatal(err)
	}
}

// Leaving a closed chat removes it, lines and all, once the other side and the hub have what they need.
func TestRemovingAClosedChat(t *testing.T) {
	t.Parallel()
	gone := func(t *testing.T, s *roomstest.Side, room string) {
		t.Helper()
		if _, ok := s.Row(room); ok {
			t.Fatalf("%s still shows it", s.Name)
		}
		if status, code, _ := s.Route(http.MethodGet, "/api/v1/rooms/"+room+"/lines", nil); status != http.StatusNotFound || code != "room_unknown" {
			t.Fatalf("%s: lines of a removed chat: %d %s", s.Name, status, code)
		}
		listed, err := s.Domain.List(context.Background())
		if _, ok, lookupErr := s.Domain.OfSession(t.Context(), "session-"+s.Name+"-"+room); ok || lookupErr != nil || err != nil || slices.ContainsFunc(listed, func(r rooms.Room) bool { return r.ID == room }) {
			t.Fatalf("%s: the assistant still sees a removed chat: %v", s.Name, err)
		}
	}
	kept := func(t *testing.T, s *roomstest.Side, room string) int {
		t.Helper()
		rooms, err := s.Store.Rooms(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return len(rooms)
	}
	t.Run("by the host before the member heard", func(t *testing.T) {
		n, alice, bob, room := pair(t)
		say(t, n, alice, bob, room, "Bye.")
		alice.Leave(room)
		alice.Leave(room)
		gone(t, alice, room)
		if kept(t, alice, room) != 1 {
			t.Fatal("deleted before the member heard")
		}
		exchange(t, bob, room)
		closedBy(t, bob, room, "them")
		n.Advance(0)
		if kept(t, alice, room) != 0 || !slices.Equal(alice.Revoked, []string{room}) {
			t.Fatalf("not ended: %d rooms, revoked %v", kept(t, alice, room), alice.Revoked)
		}
		bob.Leave(room)
		n.Advance(0)
		gone(t, bob, room)
		if kept(t, bob, room) != 0 {
			t.Fatal("Bob keeps the room")
		}
	})
	t.Run("by the member while the host is away", func(t *testing.T) {
		n, alice, bob, room := pair(t)
		bob.Leave(room)
		bob.Leave(room)
		gone(t, bob, room)
		n.Lose = func() (bool, bool) { return true, false }
		bob.Exchange(room)
		n.Advance(time.Hour)
		if kept(t, bob, room) != 1 {
			t.Fatal("deleted before the host was told")
		}
		n.Lose = nil
		exchange(t, bob, room)
		n.Advance(0)
		closedBy(t, alice, room, "them")
		if kept(t, bob, room) != 0 {
			t.Fatalf("kept after the host was told")
		}
	})
}

// A credential the hub could not end is ended later; nothing is forgotten before.
func TestEndingACredentialAgain(t *testing.T) {
	t.Parallel()
	t.Run("an invitation taken back", func(t *testing.T) {
		t.Parallel()
		n := roomstest.New(t)
		alice := n.Side("Alice", "Friday")
		room, _ := alice.Invite()
		alice.HubDown = errors.New("the hub is restarting")
		alice.Leave(room)
		n.Advance(0)
		if left, _ := alice.Store.Rooms(context.Background()); len(left) != 1 {
			t.Fatal("forgotten before the credential ended")
		}
		n.Advance(4 * time.Second)
		alice.HubDown = nil
		n.Advance(time.Second)
		if left, _ := alice.Store.Rooms(context.Background()); len(left) != 0 || !slices.Equal(alice.Revoked, []string{room}) {
			t.Fatalf("not ended: %v", alice.Revoked)
		}
	})
	t.Run("a link", func(t *testing.T) {
		n, alice, bob, room := pair(t)
		alice.HubDown = errors.New("the hub is restarting")
		bob.Leave(room)
		exchange(t, bob, room)
		for _, pause := range []time.Duration{0, 5 * time.Second, 30 * time.Second} {
			n.Advance(pause)
		}
		if r, _, _ := alice.Store.Room(context.Background(), room); len(r.People) != 2 || r.People[0].Link+r.People[1].Link == "" {
			t.Fatal("the link was forgotten before the credential ended")
		}
		alice.HubDown = nil
		n.Advance(2 * time.Minute)
		if r, _, _ := alice.Store.Room(context.Background(), room); r.People[0].Link+r.People[1].Link != "" || !slices.Equal(alice.Revoked, []string{room}) {
			t.Fatalf("not ended: %v", alice.Revoked)
		}
	})
}

// Without a name of their own and of their assistant nobody makes or takes an invitation.
func TestNamesAreNeeded(t *testing.T) {
	t.Parallel()
	n := roomstest.New(t)
	alice, bob := n.Side("Alice", "Friday"), n.Side("Bob", "Kira")
	_, invitation := alice.Invite()
	nameless := func(s *roomstest.Side, method, path string, body any) {
		t.Helper()
		if status, code, _ := s.Route(method, path, body); status != http.StatusConflict || code != "room_names" {
			t.Fatalf("%s %s: %d %s", s.Name, path, status, code)
		}
	}
	bob.Profile.Assistant = ""
	nameless(bob, http.MethodPost, "/api/v1/rooms/join", assistantwire.RoomInvitationText{Invitation: invitation})
	alice.Profile.Name = " "
	nameless(alice, http.MethodPost, "/api/v1/rooms", assistantwire.RoomCreate{ID: roomstest.ID("room_"), Credential: "c", Addresses: []string{alice.Address}})
	if rows, _, _ := bob.Domain.Rows(context.Background()); len(rows) != 0 {
		t.Fatalf("Bob's rooms: %d", len(rows))
	}
}

// A new name arrives even when the answer that brought it was lost, and a host that just started misses nobody yet.
func TestALostAnswerAndARestartOfTheHost(t *testing.T) {
	n, alice, bob, room := pair(t)
	alice.Profile.Name = "Alicia"
	n.Lose = func() (bool, bool) { return false, true }
	bob.Exchange(room)
	n.Lose = nil
	exchange(t, bob, room)
	if got := row(t, bob, room).People[1].Name; got != "Alicia" {
		t.Fatalf("the name: %q", got)
	}
	if got := row(t, alice, room).People[0].Name; got != "Alicia" {
		t.Fatalf("her own row: %q", got)
	}
	n.Clock.Advance(time.Hour)
	alice.Start()
	if got := row(t, alice, room).AwaySince; got != nil {
		t.Fatalf("away at the start: %v", got)
	}
	n.Clock.Advance(time.Minute)
	if row(t, alice, room).AwaySince == nil {
		t.Fatal("never away")
	}
}

// A closed invitation that did not open is deleted after a day, and its credential ends even when the timers slept.
func TestAnOldClosedRoomKeepsNoCredential(t *testing.T) {
	t.Parallel()
	n := roomstest.New(t)
	alice, bob := n.Side("Alice", "Friday"), n.Side("Bob", "Kira")
	room, invitation := alice.Invite()
	bob.Join(invitation)
	alice.Leave(room)
	n.Clock.Advance(25 * time.Hour)
	alice.Start()
	alice.Domain.Tick(context.Background())
	if left, err := alice.Store.Rooms(context.Background()); err != nil || len(left) != 0 || !slices.Contains(alice.Revoked, room) {
		t.Fatalf("revoked: %v, %d rooms left", alice.Revoked, len(left))
	}
}

// What an assistant is at crosses as one word, and is gone 15 seconds after the last news of it; a side that is not
// heard of is away.
func TestNowAndAway(t *testing.T) {
	n, alice, bob, room := pair(t)
	session := func(s *roomstest.Side) string { return row(t, s, room).Session.SessionID }
	alice.Domain.Doing(session(alice), "checking")
	bob.Domain.Doing(session(bob), "dancing") // not a word of this version
	exchange(t, bob, room)
	me := row(t, alice, room).Me
	if got := row(t, bob, room).Now; len(got) != 1 || got[0] != (assistantwire.RoomNow{Side: me, Doing: "checking"}) {
		t.Fatalf("now: %+v", got)
	}
	n.Clock.Advance(14 * time.Second)
	if len(row(t, bob, room).Now) != 1 {
		t.Fatal("gone early")
	}
	n.Clock.Advance(time.Second)
	if got := row(t, bob, room).Now; len(got) != 0 {
		t.Fatalf("stale: %+v", got)
	}
	if got := row(t, alice, room).Now; len(got) != 1 {
		t.Fatalf("my own stays until it ends: %+v", got)
	}
	alice.Domain.Free(session(alice))
	if got := row(t, alice, room).Now; len(got) != 0 {
		t.Fatalf("over: %+v", got)
	}

	n.Lose = func() (bool, bool) { return true, false }
	bob.Exchange(room)
	since := n.Clock.Now()
	n.Clock.Advance(time.Minute)
	bob.Exchange(room)
	if got := row(t, bob, room).AwaySince; got == nil || !got.Equal(since) {
		t.Fatalf("the member's: %v, want %v", got, since)
	}
	if got := row(t, alice, room).AwaySince; got == nil {
		t.Fatal("the host does not miss the member")
	}
	n.Lose = nil
	exchange(t, bob, room)
	if a, b := row(t, alice, room).AwaySince, row(t, bob, room).AwaySince; a != nil || b != nil {
		t.Fatalf("back: %v %v", a, b)
	}
}

// The end of a credential is tried twelve times, each with thirty seconds; then one line says it opens nothing, and the
// next start tries again. An invitation that expired meanwhile opens nothing: not to the owner and not to a call.
func TestEndingACredentialStopsTrying(t *testing.T) {
	t.Parallel()
	n := roomstest.New(t)
	alice, bob := n.Side("Alice", "Friday"), n.Side("Bob", "Kira")
	var logged []string
	alice.Configure = func(d *rooms.Dependencies) {
		d.Logf = func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) }
	}
	alice.Start()
	room, invitation := alice.Invite()
	bob.Join(invitation)
	alice.Agree(room) // Bob never does
	key := keyOf(t, n, bob, room)
	alice.HubDown = errors.New("the hub is down")
	n.Advance(24 * time.Hour) // the room did not open in time
	for range 30 {
		n.Advance(10 * time.Minute)
	}
	if alice.RevokeCalls != 12 {
		t.Fatalf("tries: %d", alice.RevokeCalls)
	}
	if alice.RevokeWithin > 30*time.Second || alice.RevokeWithin < 25*time.Second {
		t.Fatalf("a try was given %v", alice.RevokeWithin)
	}
	last := logged[len(logged)-1]
	if !strings.Contains(last, room) || !strings.Contains(last, "opens nothing") {
		t.Fatalf("the last word: %q", last)
	}

	if status, code, _ := alice.Route(http.MethodPost, "/api/v1/rooms/"+room+"/agree", nil); status != http.StatusGone || code != "room_expired" {
		t.Fatalf("agreeing late: %d %s", status, code)
	}
	status, _, body := alice.Call(room, `{"v":1,"key":"`+key+`","agreed":true}`)
	if status != http.StatusOK || !strings.Contains(string(body), `"closed":true`) || row(t, alice, room).State != "comparing" {
		t.Fatalf("a late call: %d %s, the room is %s", status, body, row(t, alice, room).State)
	}

	alice.HubDown = nil
	n.Advance(time.Hour)
	if alice.RevokeCalls != 12 {
		t.Fatalf("tried after giving up: %d", alice.RevokeCalls)
	}
	alice.Start()
	n.Advance(0)
	if left, err := alice.Store.Rooms(context.Background()); err != nil || len(left) != 0 || !slices.Equal(alice.Revoked, []string{room}) {
		t.Fatalf("the next start: %v, %d rooms, revoked %v", err, len(left), alice.Revoked)
	}
}
