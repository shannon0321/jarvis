package rooms_test

import (
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomstest"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// The two calls of a link are answered and read side by side, so an answer can be read after a newer one. A profile says
// when it changed, and an older one that is read late changes nothing: not our chat of two with its side, not its copy in
// a group we host, and not the copy a group's host told us.
func TestAProfileReadLateChangesNothing(t *testing.T) {
	p := five(t)
	dan := p.alice.SideOf(p.dan)
	link, bobs := p.links[p.dan], p.links[p.bob] // Dan hosts the first, Alice the second
	has := func(f assistantwire.RoomFrame, room string) bool { return f.ID == room }

	// The older profile, as Dan's answer and as the group's host told it.
	var older *assistantwire.RoomProfile
	var told *assistantwire.RoomFrame
	p.n.Tamper = func(answer bool, s *assistantwire.RoomSync) {
		if !answer {
			return
		}
		if s.Me != nil && s.Me.Team == "Platform" {
			me := *s.Me
			older = &me
		}
		for _, f := range s.Rooms {
			if f.ID == p.group && f.Group != nil && slices.ContainsFunc(f.Group.People, func(m assistantwire.RoomMember) bool {
				return m.Side == dan && m.Team == "Platform"
			}) {
				told = &assistantwire.RoomFrame{ID: f.ID, Have: f.Have, Group: f.Group}
			}
		}
	}
	p.dan.Profile.Team = "Platform"
	p.n.Sync()
	p.dan.Profile.Team = "Support"
	p.n.Sync()
	if older == nil || told == nil {
		t.Fatalf("the older profile did not cross: %v, %v", older, told)
	}

	late := 0
	p.n.Tamper = func(answer bool, s *assistantwire.RoomSync) {
		if !answer {
			return
		}
		if slices.ContainsFunc(s.Rooms, func(f assistantwire.RoomFrame) bool { return has(f, link) }) {
			me := *older
			s.Me, late = &me, late+1
		}
		if slices.ContainsFunc(s.Rooms, func(f assistantwire.RoomFrame) bool { return has(f, bobs) }) {
			s.Rooms, late = append(s.Rooms, *told), late+1
		}
	}
	p.n.Sync()
	if late < 2 {
		t.Fatalf("%d answers came late", late)
	}
	taskReady(t, p.bob, p.group, true)
	for _, c := range []struct {
		what string
		side *roomstest.Side
		room string
	}{
		{"Alice's chat with Dan", p.alice, link},
		{"the group Alice hosts", p.alice, p.group},
		{"the group as Bob was told", p.bob, p.group},
	} {
		row, ok := c.side.Row(c.room)
		if k := slices.IndexFunc(row.People, func(person assistantwire.RoomPerson) bool { return person.Side == dan }); !ok || k < 0 ||
			row.People[k].Team != "Support" {
			t.Errorf("%s shows %+v", c.what, row.People)
		}
	}
}
