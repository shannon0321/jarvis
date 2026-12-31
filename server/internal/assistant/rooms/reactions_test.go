package rooms_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomstest"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

func react(t *testing.T, s *roomstest.Side, room, id, emoji, action string, want int) {
	t.Helper()
	status, _, out := s.Route("PUT", "/api/v1/rooms/"+room+"/reactions", map[string]string{"target_id": id, "emoji": emoji, "action": action})
	if status != want {
		t.Fatalf("reaction %s: HTTP %d, want %d: %s", action, status, want, out)
	}
}

func TestRoomReactionLegacyExchange(t *testing.T) {
	n, host, member, room := pair(t)
	id := say(t, n, host, member, room, "Ready")
	key := keyOf(t, n, member, room)
	react(t, host, room, id, "👍", "add", 200)
	// The old caller doesn't advertise a reaction cursor. It still gets the numbered log.
	status, _, raw := host.Call(room, `{"v":1,"agreed":true,"groups":true,"room_tasks_v1":true,"key":"`+key+`","rooms":[{"id":"`+room+`","have":1}]}`)
	if status != 200 || strings.Contains(string(raw), "reaction") || !strings.Contains(string(raw), id) {
		t.Fatalf("legacy sync HTTP %d: %s", status, raw)
	}
	react(t, member, room, id, "🔥", "add", 200)
	member.Start()
	n.Tamper = func(answer bool, s *assistantwire.RoomSync) {
		if answer {
			*s = assistantwire.RoomSync{V: 1, Agreed: true, Groups: true, Rooms: frame(room)}
			return
		}
		b, _ := json.Marshal(s)
		if strings.Contains(string(b), "🔥") {
			t.Error("payload sent to a host without support")
		}
	}
	exchange(t, member, room)
	exchange(t, member, room)
	n.Tamper = nil
	n.Sync()
	if !strings.Contains(strings.Join(n.Wire, " "), "🔥") {
		t.Fatal("pending change lost after upgrade")
	}
	t.Logf("legacy sync HTTP %d, no reaction payload", status)
}

func TestRoomReactionRejectsPrivateOrUnnumberedLines(t *testing.T) {
	n, alice, bob, room := pair(t)
	id := alice.Say(room, "hold")
	react(t, alice, room, id, "👍", "add", 404)
	target := say(t, n, bob, bob, room, "Done")
	react(t, alice, room, target, "@Friday", "add", 400)
	react(t, alice, room, target, "👍", "toggle", 400)
	react(t, alice, room, row(t, alice, room).ID, "👍", "add", 404)
}

// Alice hosts the group but Dan hosts their link. Both directions of relay
// must preserve authorship and a stale frame must not undo a later removal.
func TestRoomReactionGroupRelay(t *testing.T) {
	p := five(t)
	p.say(p.alice, "Ready")
	id := p.alice.Lines(p.group)[1].ID
	dan := p.alice.SideOf(p.dan)
	react(t, p.dan, p.group, id, "❤️", "add", 200)
	var stale assistantwire.RoomFrame
	p.n.Tamper = func(answer bool, s *assistantwire.RoomSync) {
		for _, f := range s.Rooms {
			if !answer && f.ID == p.group && len(f.Reactions) > 0 && f.Reactions[0].Actor == dan {
				stale = f
			}
		}
	}
	p.n.Sync()
	p.n.Tamper = nil
	check := func(want bool) {
		t.Helper()
		for _, s := range p.all() {
			got, err := s.Store.ReactionChanges(t.Context(), p.group, "", "", true, 0, 100, 10)
			if err != nil || len(got) != 1 || got[0].TargetID != id || got[0].Emoji != "❤️" || got[0].Actor != dan || got[0].Active != want {
				t.Fatalf("%s got %+v, want active %v: %v", s.Name, got, want, err)
			}
		}
	}
	check(true)
	if stale.ID == "" {
		t.Fatal("no group relay")
	}
	react(t, p.dan, p.group, id, "❤️", "remove", 200)
	p.n.Sync()
	p.bob.Start()
	p.n.Tamper = func(answer bool, s *assistantwire.RoomSync) {
		if answer {
			s.Rooms = append(s.Rooms, stale)
		}
	}
	exchange(t, p.bob, p.links[p.bob])
	p.n.Tamper = nil
	check(false)
	// A member cannot attribute a reaction to another side.
	forged := stale
	forged.Reactions[0].Revision += 10
	p.n.Tamper = func(answer bool, s *assistantwire.RoomSync) {
		if !answer {
			s.Rooms = append(s.Rooms, forged)
		}
	}
	exchange(t, p.bob, p.links[p.bob])
	check(false)
}

func TestRoomReactionLostReply(t *testing.T) {
	n, a, b, room := pair(t)
	id := say(t, n, a, b, room, "Ready")
	n.Sync()
	notices := len(a.Notified) + len(b.Notified)
	a.Told, b.Told = nil, nil // Exclude initial session creation.
	react(t, b, room, id, "✅", "add", 200)
	n.Lose = func() (bool, bool) { return false, true }
	if _, err := b.Exchange(room); err == nil {
		t.Fatal("expected a lost reply")
	}
	n.Lose = nil
	b.Start()
	n.Sync()
	react(t, b, room, id, "✅", "add", 200)
	exchange(t, b, room)
	for _, s := range []*roomstest.Side{a, b} {
		if s.ReactionUpdates != 1 || len(s.Told) != 0 {
			t.Fatalf("%s: %d updates, %d turns", s.Name, s.ReactionUpdates, len(s.Told))
		}
	}
	if len(a.Notified)+len(b.Notified) != notices {
		t.Fatal("reaction sent a notification")
	}
}
