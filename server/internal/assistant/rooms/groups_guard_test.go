package rooms_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomstest"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// frames are the group frames of each message on the link, in order.
func frames(t *testing.T, messages []string, group string) (out []assistantwire.RoomFrame) {
	t.Helper()
	for _, message := range messages {
		var sync assistantwire.RoomSync
		i := strings.Index(message, "{")
		if i < 0 || json.Unmarshal([]byte(message[i:]), &sync) != nil {
			continue
		}
		for _, f := range sync.Rooms {
			if f.ID == group {
				out = append(out, f)
			}
		}
	}
	return out
}

// A host that calls a member does not know yet what they have: its first frame says who is in the group and carries no
// lines.
func TestAHostThatCallsSendsNoLinesBeforeItKnows(t *testing.T) {
	p := five(t)
	got := frames(t, p.n.Messages(p.links[p.dan]), p.group)
	if len(got) == 0 || got[0].Group == nil || len(got[0].Lines) != 0 {
		t.Fatalf("the first frame: %+v", got)
	}
}

// The answer that told a member of a new group got lost: its next call brings it all the same.
func TestALostAnswerAboutANewGroup(t *testing.T) {
	p := five(t)
	lost := false
	p.n.Lose = func() (bool, bool) {
		if lost {
			return false, false
		}
		lost = true
		return false, true
	}
	second := p.alice.Group("Second", p.bob, p.carol)
	if _, err := p.bob.Exchange(p.links[p.bob]); err == nil {
		t.Fatal("the answer got through")
	}
	p.n.Sync()
	if got := said(t, p.bob, second); !slices.Equal(got, []string{"01 Alice: started"}) {
		t.Fatalf("Bob reads: %v", got)
	}
}

// Once a member and its host know that it left, no call speaks of the group again.
func TestLeavingIsToldUntilHeard(t *testing.T) {
	p := five(t)
	for _, s := range []*roomstest.Side{p.bob, p.dan} { // Bob calls the host, Dan is called by it
		s.Leave(p.group)
		p.n.Sync()
		if got := row(t, s, p.group).State; got != "closed" {
			t.Fatalf("%s: %s", s.Name, got)
		}
		before := len(frames(t, p.n.Messages(p.links[s]), p.group))
		p.send(p.alice, "Still going, "+s.Name+" left.")
		p.n.Sync()
		if after := len(frames(t, p.n.Messages(p.links[s]), p.group)); after != before {
			t.Fatalf("%s's link still speaks of the group: %d frames more", s.Name, after-before)
		}
	}
	lines := said(t, p.carol, p.group)
	if got := strings.Join(lines, "\n"); strings.Count(got, ": left") != 2 {
		t.Fatalf("Carol reads: %v", lines)
	}
}

// A question of another member's waiting beside our own owner's line: the turn is not the owner's.
func TestAQuestionIsNeverTheOwnersWords(t *testing.T) {
	p := five(t)
	p.ask(p.alice, rooms.Asking{Question: "Ready?", People: []string{p.alice.SideOf(p.bob)}})
	p.say(p.bob, "Not yet.")
	turn := p.last(p.bob)
	if len(turn.Questions) != 1 || len(turn.Lines) != 1 || !turn.Lines[0].Mine || turn.Owner != nil {
		t.Fatalf("Bob: %+v", turn)
	}
}

// Answers are never lines of a turn: their question has them.
func TestWhatATurnOfAGroupHolds(t *testing.T) {
	p := five(t)
	out := p.ask(p.alice, rooms.Asking{Question: "Ready?"})
	p.answer(p.bob, rooms.Answering{Ask: out.Line, Yes: true, Note: "Ready."})
	p.send(p.carol, "Friday, I am thinking about it.")
	for _, turn := range p.alice.Turns(p.group) {
		for _, l := range turn.Lines {
			if l.Kind == assistantwire.RoomKindAnswer {
				t.Fatalf("an answer in a turn: %+v", l)
			}
		}
	}
}

// A side hears of a group only from its host: frames for a group that the sender neither hosts nor is in change nothing.
func TestForgedGroupFrames(t *testing.T) {
	p := five(t)
	others := p.alice.Group("Without Bob", p.carol, p.dan)
	p.n.Sync()
	// Dan's own group, with Alice and Bob: he needs a chat with Bob first.
	p.n.Connect(p.dan, p.bob)
	dans := p.dan.Group("Dan's", p.bob, p.alice)
	p.n.Sync()
	line := func(id, text string) assistantwire.RoomLine {
		body, _ := json.Marshal(assistantwire.RoomSaidBody{Text: text})
		return assistantwire.RoomLine{ID: id, Kind: assistantwire.RoomKindSaid, Side: p.alice.SideOf(p.bob), At: p.n.Clock.Now(), Body: body}
	}
	forged := true
	p.n.Tamper = func(answer bool, s *assistantwire.RoomSync) {
		if answer || !forged || !slices.ContainsFunc(s.Rooms, func(f assistantwire.RoomFrame) bool { return f.ID == p.links[p.bob] }) {
			return
		}
		forged = false
		// Bob speaks in Alice's group that he is not in, and ends Dan's group, which is Dan's to say.
		s.Rooms = append(s.Rooms,
			assistantwire.RoomFrame{ID: others, Lines: []assistantwire.RoomLine{line("line_00000000000000000000f001", "I am not in this")}},
			assistantwire.RoomFrame{ID: dans, Left: true,
				Group: &assistantwire.RoomGroup{Name: "Dan's", Sides: []string{p.alice.SideOf(p.bob), row(t, p.alice, p.group).Me}}})
	}
	if _, err := p.bob.Exchange(p.links[p.bob]); err != nil {
		t.Fatal(err)
	}
	if forged {
		t.Fatal("nothing was forged")
	}
	p.n.Sync()
	if got := said(t, p.carol, others); !slices.Equal(got, []string{"01 Alice: started"}) {
		t.Fatalf("Carol reads: %v", got)
	}
	if got := row(t, p.alice, dans).State; got != "open" {
		t.Fatalf("Dan's group at Alice: %s", got)
	}
}

// A member who left can say nothing more in the group, whatever their installation sends.
func TestNothingFromWhoLeft(t *testing.T) {
	p := five(t)
	p.bob.Leave(p.group)
	p.n.Sync()
	body, _ := json.Marshal(assistantwire.RoomSaidBody{Text: "Back again"})
	p.n.Tamper = func(answer bool, s *assistantwire.RoomSync) {
		if !answer && len(s.Rooms) > 0 && s.Rooms[0].ID == p.links[p.bob] {
			s.Rooms = append(s.Rooms, assistantwire.RoomFrame{ID: p.group, Lines: []assistantwire.RoomLine{
				{ID: "line_00000000000000000000f002", Kind: assistantwire.RoomKindSaid, At: p.n.Clock.Now(), Body: body}}})
		}
	}
	p.n.Sync()
	if got := strings.Join(said(t, p.alice, p.group), "\n"); strings.Contains(got, "Back again") {
		t.Fatalf("Alice reads: %s", got)
	}
}

// A question whose time ran out while the host was off still counts what a member answered in time: the host waits for
// the members after its start.
func TestAHostThatWasOffWaitsForTheAnswers(t *testing.T) {
	p := five(t)
	out := p.ask(p.alice, rooms.Asking{Question: "Ready?", IfYes: "go", People: []string{p.alice.SideOf(p.bob)}, Hours: 1})
	p.alice.Off = true
	if _, err := p.bob.Domain.Answer(context.Background(), rooms.Answering{Room: p.group, Ask: out.Line, Yes: true}); err != nil {
		t.Fatal(err)
	}
	p.n.Advance(2 * time.Hour)
	p.alice.Off = false
	p.alice.Start()
	p.n.Advance(time.Second)
	p.n.Sync()
	if state := p.asked(p.alice, out.Line); !state.Over || !state.Agreed {
		t.Fatalf("Alice: %+v", state)
	}
}

// Who a group can be made with, and under which name.
func TestMakingAGroup(t *testing.T) {
	p := five(t)
	bob, carol := p.alice.SideOf(p.bob), p.alice.SideOf(p.carol)
	me := row(t, p.alice, p.group).Me
	make_ := func(id, name string, people ...string) (int, string) {
		status, code, _ := p.alice.Route(http.MethodPost, "/api/v1/rooms/groups", assistantwire.RoomGroupCreate{ID: id, Name: name, People: people})
		return status, code
	}
	for what, c := range map[string]struct {
		name   string
		people []string
		status int
		code   string
	}{
		"one other":       {"Two", []string{bob, bob}, http.StatusConflict, "room_people"},
		"ourselves":       {"Us", []string{bob, carol, me}, http.StatusConflict, "room_people"},
		"a stranger":      {"X", []string{bob, "side_ffffffffffffffffffffffff"}, http.StatusConflict, "room_people"},
		"no name":         {" \n ", []string{bob, carol}, http.StatusBadRequest, "room_name"},
		"a long name":     {strings.Repeat("é", 81), []string{bob, carol}, http.StatusBadRequest, "room_name"},
		"a secret name":   {"ghp_" + strings.Repeat("a1B2", 9), []string{bob, carol}, http.StatusConflict, "room_line_secret"},
		"the longest one": {strings.Repeat("é", 80), []string{bob, carol}, http.StatusOK, ""},
	} {
		if status, code := make_(roomstest.ID("room_"), c.name, c.people...); status != c.status || code != c.code {
			t.Errorf("%s: %d %s, want %d %s", what, status, code, c.status, c.code)
		}
	}
	if status, code := make_(p.links[p.bob], "Taken", bob, carol); status != http.StatusConflict || code != "room_taken" {
		t.Errorf("a chat's id: %d %s", status, code)
	}
	id := roomstest.ID("room_")
	for range 2 {
		if status, code := make_(id, "Again", bob, carol); status != http.StatusOK {
			t.Fatalf("again: %d %s", status, code)
		}
	}
	p.n.Sync()
	if got := said(t, p.bob, id); !slices.Equal(got, []string{"01 Alice: started"}) {
		t.Fatalf("made once: %v", got)
	}
}
