package rooms_test

import (
	"context"
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomagent"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A turn that ends while Tell is still answering that the conversation is busy is not lost: what waited goes in at once.
func TestATurnThatEndsWhileTellAnswersIsNotLost(t *testing.T) {
	n, alice, bob, room := pair(t)
	var told []rooms.Turn
	bob.Tell = func(turn rooms.Turn) (string, error) {
		told = append(told, turn)
		if len(told) == 1 {
			bob.Domain.Free(turn.Session) // the turn it was busy with ends before the answer is read
			return "", rooms.ErrBusy
		}
		return turn.Session, nil
	}
	say(t, n, alice, bob, room, "@Kira Are you there?")
	if len(told) != 2 || told[1].Call.ID == "" {
		t.Fatalf("told %d time(s): %+v", len(told), told)
	}
}

// No public turn or TurnEnded reaches the agent. Only the room knows it has a pending call.
func TestIdleListDrainsPendingCallAndNextMention(t *testing.T) {
	n, alice, bob, room := pair(t)
	var finished []string
	reads := 0
	bob.Configure = func(d *rooms.Dependencies) {
		d.Store = func() rooms.Store { reads++; return bob.Store }
		d.Finish = func(_ context.Context, _, _, line, _ string, _, _ bool) error {
			finished = append(finished, line)
			return nil
		}
	}
	bob.Start()
	bob.Told = nil
	card := false
	agent := roomagent.New(roomagent.Dependencies{
		Rooms: func() roomagent.Rooms { return bob.Domain },
		Card:  func(string) bool { return card },
	})
	first := say(t, n, alice, bob, room, "@Kira first")
	second := say(t, n, alice, bob, room, "@Kira second")
	check := func(count int, pending string, done ...string) {
		t.Helper()
		r, found, err := bob.Store.Room(t.Context(), room)
		if err != nil || !found {
			t.Fatalf("room: found=%v err=%v", found, err)
		}
		if len(bob.Told) != count || r.Pending != pending || !slices.Equal(finished, done) {
			t.Fatalf("told=%d pending=%q heard=%d finished=%v, want %d %q %v", len(bob.Told), r.Pending, r.Heard, finished, count, pending, done)
		}
		if call := bob.Told[count-1].Call; call.Seq != r.Heard || pending != "" && call.ID != pending {
			t.Fatalf("last call %q at %d, heard=%d pending=%q", call.ID, call.Seq, r.Heard, pending)
		}
	}
	check(1, first)
	session := bob.Told[0].Session
	agent.Listed([]proto.Session{{SessionID: session, Status: proto.StatusWorking}})
	agent.Listed([]proto.Session{{SessionID: session, Status: proto.StatusBlocked}})
	agent.Listed([]proto.Session{{SessionID: session, Status: proto.StatusIdle, Starting: true}})
	idle := []proto.Session{{SessionID: session, Status: proto.StatusIdle}}
	card = true
	agent.Listed(idle)
	check(1, first)
	card = false
	agent.Listed(idle)
	check(2, second, first)
	agent.Listed(idle)
	check(2, "", first, second)
	before := reads
	for range 100 {
		agent.Listed(idle)
	}
	if reads != before {
		t.Fatalf("settled lists accessed the store %d times", reads-before)
	}
}

func TestIdleListResumesPendingCallFoundByTick(t *testing.T) {
	n, alice, bob, room := pair(t)
	attempts := 0
	bob.Configure = func(d *rooms.Dependencies) {
		d.Finish = func(context.Context, string, string, string, string, bool, bool) error {
			attempts++
			if attempts == 1 {
				return rooms.ErrBusy
			}
			return nil
		}
	}
	bob.Start()
	say(t, n, alice, bob, room, "@Kira still there?")
	session := row(t, bob, room).Session.SessionID
	bob.Start()
	bob.Domain.Tick(t.Context())
	if attempts != 1 {
		t.Fatalf("tick made %d finish attempts, want 1", attempts)
	}
	agent := roomagent.New(roomagent.Dependencies{Rooms: func() roomagent.Rooms { return bob.Domain }})
	agent.Listed([]proto.Session{{SessionID: session, Status: proto.StatusIdle}})
	r, found, err := bob.Store.Room(t.Context(), room)
	if err != nil || !found || r.Pending != "" || attempts != 2 {
		t.Fatalf("finish attempts=%d pending=%q found=%v err=%v", attempts, r.Pending, found, err)
	}
}

func TestIdleListDuringBusyTellIsNotLost(t *testing.T) {
	n, alice, bob, room := pair(t)
	agent := roomagent.New(roomagent.Dependencies{Rooms: func() roomagent.Rooms { return bob.Domain }})
	bob.Told = nil
	bob.Tell = func(turn rooms.Turn) (string, error) {
		if len(bob.Told) == 1 {
			agent.Listed([]proto.Session{{SessionID: turn.Session, Status: proto.StatusIdle}})
			return "", rooms.ErrBusy
		}
		return turn.Session, nil
	}
	line := say(t, n, alice, bob, room, "@Kira hello")
	if len(bob.Told) != 2 || bob.Told[1].Call.ID != line {
		t.Fatalf("told %d times, want the same call retried once", len(bob.Told))
	}
}

func TestReplacementSessionEndsBeforeTellReturns(t *testing.T) {
	n, alice, bob, room := pair(t)
	const replacement = "new-session"
	var finished []string
	bob.Configure = func(d *rooms.Dependencies) {
		d.Finish = func(_ context.Context, session, _, line, _ string, _, _ bool) error {
			if session != replacement {
				t.Fatalf("finished on %q", session)
			}
			finished = append(finished, line)
			return nil
		}
	}
	bob.Start()
	bob.Tell = func(turn rooms.Turn) (string, error) {
		bob.Domain.Idle(room, replacement)
		return replacement, nil
	}
	line := say(t, n, alice, bob, room, "@Kira hello")
	r, found, err := bob.Store.Room(t.Context(), room)
	if err != nil || !found || r.Session != replacement || r.Pending != "" || !slices.Equal(finished, []string{line}) {
		t.Fatalf("session=%q pending=%q finished=%v found=%v err=%v", r.Session, r.Pending, finished, found, err)
	}
}
