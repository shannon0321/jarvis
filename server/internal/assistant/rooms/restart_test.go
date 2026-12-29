package rooms_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomstest"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

func TestRoomPermissionChangedWhileOpening(t *testing.T) {
	t.Parallel()
	n := roomstest.New(t)
	alice, bob := n.Side("Alice", "Friday"), n.Side("Bob", "Kira")
	var applied []string
	alice.Configure = func(d *rooms.Dependencies) {
		d.ApplyPermissionMode = func(_ context.Context, session string) error {
			applied = append(applied, session)
			return nil
		}
	}
	alice.Start()
	alice.Tell = func(turn rooms.Turn) (string, error) {
		if status, _, body := alice.Route(http.MethodPatch, "/api/v1/rooms/"+turn.Room.ID, `{"permission_mode":"plan"}`); status != http.StatusOK {
			t.Fatalf("change during start: %d %s", status, body)
		}
		return "starting", nil
	}
	room := n.Connect(alice, bob)
	if !slices.Equal(applied, []string{"starting"}) || len(alice.Told) != 1 || row(t, alice, room).PermissionMode != "plan" {
		t.Fatalf("applied %v after %d turns", applied, len(alice.Told))
	}
}

// opens connects the two sides from where they are and checks that both show the same words first.
func opens(t *testing.T, alice, bob *roomstest.Side, room string) {
	t.Helper()
	a, b := row(t, alice, room), row(t, bob, room)
	if a.State != "comparing" || b.State != "comparing" || !slices.Equal(a.Words, b.Words) {
		t.Fatalf("comparing: %+v / %+v", a, b)
	}
	alice.Agree(room)
	bob.Agree(room)
	exchange(t, bob, room)
	exchange(t, bob, room)
	if a, b := row(t, alice, room), row(t, bob, room); a.State != "open" || b.State != "open" {
		t.Fatalf("open: %s %s", a.State, b.State)
	}
}

// A restart at any step of the handshake leaves it either going on by itself or to be done again with the same
// invitation.
func TestRestartsDuringTheHandshake(t *testing.T) {
	t.Parallel()
	steps := []struct {
		name string
		// run takes the invitation with the restarts of the step, and answers Bob's room.
		run func(t *testing.T, n *roomstest.Net, alice, bob *roomstest.Side, room, invitation string)
	}{
		{"the host before the invitation is taken", func(t *testing.T, _ *roomstest.Net, alice, bob *roomstest.Side, _, invitation string) {
			alice.Start()
			bob.Join(invitation)
		}},
		{"the host between the two calls", func(t *testing.T, n *roomstest.Net, alice, bob *roomstest.Side, room, invitation string) {
			n.Tamper = func(answer bool, s *assistantwire.RoomSync) {
				if !answer && s.Hello != nil && s.Hello.Nonce != "" {
					alice.Start()
				}
			}
			status, code, _ := bob.Route(http.MethodPost, "/api/v1/rooms/join", assistantwire.RoomInvitationText{Invitation: invitation})
			if status == http.StatusOK || code != "room_key" {
				t.Fatalf("joined across a restart: %d %s", status, code)
			}
			if _, ok := bob.Row(room); ok {
				t.Fatal("half a room is left")
			}
			n.Tamper = nil
			bob.Join(invitation)
		}},
		{"both, the second answer lost", func(t *testing.T, n *roomstest.Net, alice, bob *roomstest.Side, room, invitation string) {
			calls := 0
			n.Lose = func() (bool, bool) { calls++; return false, calls == 2 }
			bob.Join(invitation)
			n.Lose = nil
			alice.Start()
			bob.Start()
			exchange(t, bob, room)
		}},
		{"the member, the second call lost", func(t *testing.T, n *roomstest.Net, alice, bob *roomstest.Side, room, invitation string) {
			calls := 0
			n.Lose = func() (bool, bool) { calls++; return calls == 2, false }
			bob.Join(invitation)
			n.Lose = nil
			if a := row(t, alice, room); a.State != "invited" {
				t.Fatalf("the host heard it: %+v", a)
			}
			bob.Start()
			exchange(t, bob, room)
		}},
	}
	for _, step := range steps {
		t.Run(step.name, func(t *testing.T) {
			t.Parallel()
			n := roomstest.New(t)
			alice, bob := n.Side("Alice", "Friday"), n.Side("Bob", "Kira")
			room, invitation := alice.Invite()
			step.run(t, n, alice, bob, room, invitation)
			opens(t, alice, bob, room)
		})
	}
}

// What is in its five seconds at a restart leaves when they are over, and is looked at once more.
func TestRestartsDuringTheFiveSeconds(t *testing.T) {
	t.Parallel()
	n := roomstest.New(t)
	alice, bob := n.Side("Alice", "Friday"), n.Side("Bob", "Kira")
	looks := 0
	alice.Configure = func(d *rooms.Dependencies) {
		d.Judge = func(context.Context, rooms.Draft) rooms.Slip { looks++; return rooms.Fine }
	}
	alice.Start()
	room := n.Connect(alice, bob)

	alice.Say(room, "Mine, in time.")
	bob.Say(room, "Bob's, in time.")
	n.Clock.Advance(2 * time.Second)
	alice.Start()
	bob.Start()
	n.Advance(time.Second)
	exchange(t, bob, room)
	same(t, said(t, bob, room), "01 Alice: connected", "- Bob: Bob's, in time. [five_seconds]")
	if looks != 2 {
		t.Fatalf("looks: %d", looks)
	}
	n.Advance(2 * time.Second)
	exchange(t, bob, room)
	same(t, said(t, bob, room), "01 Alice: connected", "02 Alice: Mine, in time.", "03 Bob: Bob's, in time.")

	alice.Say(room, "Overdue at the start.")
	bob.Say(room, "Bob's too.")
	n.Clock.Advance(time.Hour)
	alice.Start()
	bob.Start()
	n.Advance(0)
	// Released but not yet brought, a line survives a restart.
	bob.Start()
	exchange(t, bob, room)
	want := []string{"01 Alice: connected", "02 Alice: Mine, in time.", "03 Bob: Bob's, in time.",
		"04 Alice: Overdue at the start.", "05 Bob: Bob's too."}
	same(t, said(t, alice, room), want...)
	same(t, said(t, bob, room), want...)
}

// A line numbered by the host whose answer got lost comes to the member once, after restarts on both sides; the
// assistant is told it once.
func TestRestartsBetweenTheHostAndTheMember(t *testing.T) {
	n, alice, bob, room := pair(t)
	bob.Told, alice.Told = nil, nil
	alice.Say(room, "@Friday @Kira Numbered.")
	bob.Say(room, "@Friday @Kira Not yet.")
	n.Advance(5 * time.Second)
	n.Lose = func() (bool, bool) { return false, true }
	if _, err := bob.Exchange(room); err == nil {
		t.Fatal("the answer arrived")
	}
	n.Lose = nil
	alice.Start()
	bob.Start()
	for range 3 {
		exchange(t, bob, room)
		n.Advance(time.Second)
	}
	want := []string{"01 Alice: connected", "02 Alice: @Friday @Kira Numbered.", "03 Bob: @Friday @Kira Not yet."}
	same(t, said(t, alice, room), want...)
	same(t, said(t, bob, room), want...)
	for _, s := range []*roomstest.Side{alice, bob} {
		var told []string
		for _, turn := range s.Told {
			told = append(told, turn.Call.Text)
		}
		slices.Sort(told)
		if !slices.Equal(told, []string{"@Friday @Kira Not yet.", "@Friday @Kira Numbered."}) {
			t.Fatalf("%s was told %v", s.Name, told)
		}
	}
}

// A conversation that is busy is asked again when its turn ends, and after a restart; a turn that fails is tried again
// at growing pauses, then waits for a new line.
func TestTellingLater(t *testing.T) {
	n, alice, bob, room := pair(t)
	busy := true
	var told []rooms.Turn
	bob.Tell = func(turn rooms.Turn) (string, error) {
		told = append(told, turn)
		if busy {
			return "", rooms.ErrBusy
		}
		return turn.Session, nil
	}
	say(t, n, alice, bob, room, "@Kira Are you there?")
	say(t, n, alice, bob, room, "@Kira Hello?")
	if len(told) != 1 {
		t.Fatalf("told while busy: %d", len(told))
	}
	bob.Start()
	n.Advance(time.Second)
	if len(told) != 2 || told[1].Call.ID != told[0].Call.ID {
		t.Fatalf("after a restart: %+v", told)
	}
	busy = false
	bob.Domain.Free(told[0].Session)
	if len(told) != 3 || told[2].OnceID != told[1].OnceID || told[2].Call.Text != "@Kira Are you there?" {
		t.Fatalf("after Free: %+v", told)
	}
	bob.Domain.Free(told[0].Session)
	n.Advance(time.Second)
	if len(told) != 4 || told[3].Call.Text != "@Kira Hello?" {
		t.Fatalf("told what it has read: %+v", told[3:])
	}

	failures := 0
	bob.Tell = func(rooms.Turn) (string, error) { failures++; return "", errors.New("the computer is away") }
	say(t, n, alice, bob, room, "@Kira Ping.")
	for _, pause := range []time.Duration{10 * time.Second, time.Minute, 5 * time.Minute, 30 * time.Minute, time.Hour, time.Hour} {
		n.Advance(pause)
	}
	if failures != 5 {
		t.Fatalf("tries: %d", failures)
	}
	bob.Tell = nil
	bob.Told = nil
	say(t, n, alice, bob, room, "Pong.")
	if len(bob.Told) != 1 || bob.Told[0].Call.Text != "@Kira Ping." {
		t.Fatalf("a new line tries again: %+v", bob.Told)
	}
}
