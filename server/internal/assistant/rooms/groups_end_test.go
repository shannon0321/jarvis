package rooms_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomstest"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
)

// state is a room's state and who ended it, as s reads it.
func state(t *testing.T, s *roomstest.Side, room string) string {
	t.Helper()
	r := row(t, s, room)
	return r.State + " " + r.ClosedBy
}

// left are the names of those s reads as having left the group.
func left(t *testing.T, s *roomstest.Side, room string) (names []string) {
	t.Helper()
	for _, p := range row(t, s, room).People {
		if p.Left {
			names = append(names, p.Name)
		}
	}
	slices.Sort(names)
	return names
}

// A member who leaves is out for everybody, what they left unanswered is asked of them no more, and nothing of theirs
// gets in afterwards. A connection that ends takes the two out of each other's groups, and the host's leaving ends the
// group.
func TestHowAGroupEnds(t *testing.T) {
	p := five(t)
	out := p.ask(p.alice, rooms.Asking{Question: "All set?", IfYes: "All set"})
	for _, s := range []*roomstest.Side{p.carol, p.dan, p.eve} {
		p.answer(s, rooms.Answering{Ask: out.Line, Yes: true})
	}
	// Bob leaves: the question has its answers from everybody still asked.
	p.bob.Leave(p.group)
	p.n.Sync()
	if got := state(t, p.bob, p.group); got != "closed me" {
		t.Fatalf("Bob: %s", got)
	}
	for _, s := range []*roomstest.Side{p.alice, p.carol, p.dan, p.eve} {
		state := p.asked(s, out.Line)
		if !state.Over || !state.Agreed || !slices.Equal(left(t, s, p.group), []string{"Bob"}) {
			t.Fatalf("%s: %+v, left %v", s.Name, state, left(t, s, p.group))
		}
	}
	if _, err := p.bob.Domain.Send(context.Background(), rooms.Say{Room: p.group, Text: "Still here?"}); rooms.CodeOf(err) != "room_closed" {
		t.Fatalf("Bob speaks after leaving: %v", err)
	}
	// Carol ends her connection with Alice: she is out of Alice's group, and both read so.
	p.carol.Leave(p.links[p.carol])
	p.n.Sync()
	if got := state(t, p.carol, p.group); got != "closed me" {
		t.Fatalf("Carol: %s", got)
	}
	if got := left(t, p.dan, p.group); !slices.Equal(got, []string{"Bob", "Carol"}) {
		t.Fatalf("Dan reads left: %v", got)
	}
	// Alice ends her connection with Eve while Eve is off: Eve learns it when she is back.
	p.eve.Off = true
	p.alice.Leave(p.links[p.eve])
	p.n.Sync()
	if got := left(t, p.dan, p.group); !slices.Equal(got, []string{"Bob", "Carol", "Eve"}) {
		t.Fatalf("Dan reads left: %v", got)
	}
	p.eve.Off = false
	p.n.Sync()
	if got := state(t, p.eve, p.group); got != "closed them" {
		t.Fatalf("Eve: %s", got)
	}
	// Alice leaves the group: it is over for Dan too, whose words go nowhere.
	p.say(p.dan, "Who is left?")
	p.alice.Leave(p.group)
	p.n.Sync()
	if a, d := state(t, p.alice, p.group), state(t, p.dan, p.group); a != "closed me" || d != "closed them" {
		t.Fatalf("Alice %s, Dan %s", a, d)
	}
	// Removing what is closed: it is gone, and nothing brings it back.
	p.dan.Leave(p.group)
	p.alice.Leave(p.group)
	p.n.Sync()
	for _, s := range []*roomstest.Side{p.alice, p.dan} {
		s.Start()
	}
	p.n.Sync()
	for _, s := range []*roomstest.Side{p.alice, p.dan} {
		if _, ok := s.Row(p.group); ok {
			t.Fatalf("%s still shows the removed group", s.Name)
		}
	}
	// The links with Bob and Dan live on.
	bob := p.links[p.bob]
	say(t, p.n, p.alice, p.bob, bob, "Still us two.")
	if got := said(t, p.bob, bob); !strings.HasSuffix(got[len(got)-1], "Alice: Still us two.") {
		t.Fatalf("the chat of two: %v", got)
	}
}

// Two groups with the same host and member travel in the same calls; ending one leaves the other and the link.
func TestTwoGroupsOnOneLink(t *testing.T) {
	p := five(t)
	second := p.alice.Group("Release notes", p.bob, p.carol)
	p.n.Sync()
	p.alice.Say(p.group, "In the rollout.")
	p.alice.Say(second, "In the notes.")
	p.n.Advance(6 * time.Second)
	p.n.Sync()
	p.same([]*roomstest.Side{p.bob}, "01 Alice: started", "02 Alice: In the rollout.")
	if got := said(t, p.bob, second); !slices.Equal(got, []string{"01 Alice: started", "02 Alice: In the notes."}) {
		t.Fatalf("Bob reads the notes: %v", got)
	}
	p.alice.Leave(p.group)
	p.n.Sync()
	if got := state(t, p.bob, p.group); got != "closed them" {
		t.Fatalf("the rollout: %s", got)
	}
	if got := state(t, p.bob, second); got != "open " {
		t.Fatalf("the notes: %s", got)
	}
	if got := state(t, p.bob, p.links[p.bob]); got != "open " {
		t.Fatalf("the link: %s", got)
	}
}

// A profile that changes while the group is quiet goes out, once to each.
func TestAProfileReachesAQuietGroup(t *testing.T) {
	p := five(t)
	p.carol.Profile.Hue = "pink"
	p.carol.Profile.Look = "persona-new-look"
	p.carol.Profile.Team = "Billing"
	p.n.Advance(time.Minute)
	p.n.Sync()
	p.n.Sync()
	for _, s := range p.all() {
		for _, person := range row(t, s, p.group).People {
			if person.Name == "Carol" && (person.Hue != "pink" || person.Look != "persona-new-look" || person.Team != "Billing") {
				t.Fatalf("%s reads Carol: %+v", s.Name, person)
			}
		}
	}
	if got := row(t, p.alice, p.links[p.carol]).People[1].Team; got != "Billing" {
		t.Fatalf("Alice's chat of two with Carol says %q", got)
	}
	for _, s := range []*roomstest.Side{p.bob, p.dan, p.eve} {
		sent := 0
		for _, message := range p.n.Messages(p.links[s]) {
			if strings.Contains(message, "persona-new-look") {
				sent++
			}
		}
		if sent != 1 {
			t.Fatalf("%s was sent Carol's new profile %d times", s.Name, sent)
		}
	}
}

// Profiles with pictures that do not fit one call follow in the next ones: two more groups of everybody make twelve
// pictures of about 43 kB for each link, past the 256 kB of one call.
func TestManyPicturesFollow(t *testing.T) {
	p := five(t)
	groups := []string{p.group, p.alice.Group("Second", p.bob, p.carol, p.dan, p.eve), p.alice.Group("Third", p.bob, p.carol, p.dan, p.eve)}
	p.n.Sync()
	for i, s := range p.all() {
		s.Profile.Photo = bigPhoto(t, i)
	}
	p.n.Advance(time.Minute)
	p.n.Sync()
	for _, group := range groups {
		for _, s := range p.all() {
			for _, person := range row(t, s, group).People {
				if person.Photo == "" {
					t.Fatalf("%s has no picture of %s", s.Name, person.Name)
				}
			}
		}
	}
	// Nothing else is in these calls: none is much larger than the profiles one may carry.
	for _, message := range p.n.Wire {
		if len(message) > assistantwire.RoomProfileBytes+64<<10 {
			t.Fatalf("a call of %d bytes", len(message))
		}
	}
}

// A member whose database no longer has a group, as after one was restored from a copy, answers that it has nothing of
// it, and the host tells it everything again.
func TestALostGroupComesBack(t *testing.T) {
	p := five(t)
	p.say(p.alice, "Before the loss.")
	for _, s := range []*roomstest.Side{p.bob, p.eve} { // one calls the host, one is called by it
		if err := s.Store.Delete(context.Background(), p.group); err != nil {
			t.Fatal(err)
		}
		s.Start()
	}
	p.n.Sync()
	p.same(p.all(), "01 Alice: started", "02 Alice: Before the loss.")
}

// What an assistant is at reaches the whole group, also from a member through the host.
func TestWhatAssistantsDoReachesTheGroup(t *testing.T) {
	p := five(t)
	session := "session-Dan-" + p.group
	p.dan.Domain.Doing(session, assistantwire.RoomAsking)
	p.n.Sync()
	danSide := p.alice.SideOf(p.dan)
	for _, s := range p.all() {
		now := row(t, s, p.group).Now
		if len(now) != 1 || now[0].Side != danSide || now[0].Doing != "asking" {
			t.Fatalf("%s reads %+v", s.Name, now)
		}
	}
	p.dan.Domain.Free(session)
	p.n.Sync()
	for _, s := range p.all() {
		if now := row(t, s, p.group).Now; len(now) != 0 {
			t.Fatalf("%s still reads %+v", s.Name, now)
		}
	}
}

func TestACallsApprovalWaitStaysWithItsOwner(t *testing.T) {
	p := five(t)
	session := "session-Dan-" + p.group
	const line = "line_0123456789abcdef01234567"
	p.dan.Domain.Doing(session, assistantwire.RoomChecking+":"+line)
	p.n.Sync()
	for _, s := range p.all() {
		now := row(t, s, p.group).Now
		if len(now) != 1 || now[0].Doing != assistantwire.RoomChecking || now[0].Answers != line {
			t.Fatalf("%s lost the public call: %+v", s.Name, now)
		}
	}
	p.dan.Domain.Doing(session, assistantwire.RoomAsking+":"+line)
	p.n.Sync()
	for _, s := range p.all() {
		now := row(t, s, p.group).Now
		if s == p.dan {
			if len(now) != 1 || now[0].Doing != assistantwire.RoomAsking || now[0].Answers != line {
				t.Fatalf("owner lost the approval: %+v", now)
			}
		} else if len(now) != 0 {
			t.Fatalf("%s sees a private wait: %+v", s.Name, now)
		}
	}
}

// A question works in a chat of two as well: the person answers, and the asker reads the end.
func TestAQuestionInAChatOfTwo(t *testing.T) {
	n, alice, bob, room := pair(t)
	say(t, n, alice, bob, room, "Morning.")
	out, err := alice.Domain.Ask(context.Background(), rooms.Asking{Room: room, Question: "Ship today?", IfYes: "We ship today"})
	if err != nil {
		t.Fatal(err)
	}
	exchange(t, bob, room)
	if got := bob.Turns(room); len(got) != 1 || got[0].OnceID != "" {
		t.Fatalf("question woke Bob: %v", got)
	}
	if _, err := bob.Domain.Answer(context.Background(), rooms.Answering{Room: room, Ask: out.Line, Yes: true, Person: true}); err != nil {
		t.Fatal(err)
	}
	n.Sync()
	for _, s := range []*roomstest.Side{alice, bob} {
		lines := s.Lines(room)
		var ask *assistantwire.RoomAskState
		for _, l := range lines {
			if l.ID == out.Line {
				ask = l.Ask
			}
		}
		if ask == nil || !ask.Over || !ask.Agreed || !ask.Answers[0].Person {
			t.Fatalf("%s: %+v", s.Name, ask)
		}
		if s.Page(room).Top != nil {
			t.Fatalf("%s: a chat of two has no agreed strip", s.Name)
		}
	}
	if got := alice.Turns(room)[len(alice.Turns(room))-1]; len(got.Questions) != 1 || !got.Questions[0].Agreed {
		t.Fatalf("Alice: %+v", got)
	}
	// Asked and unanswered questions count as unread, and the answers do not.
	if _, err := alice.Domain.Ask(context.Background(), rooms.Asking{Room: room, Question: "And tomorrow?"}); err != nil {
		t.Fatal(err)
	}
	n.Sync()
	if r := row(t, bob, room); r.Unread != 3 { // the line and two questions
		t.Fatalf("unread: %d", r.Unread)
	}
}

// A side of Release 2 knows no groups: it cannot be put into one and is sent nothing of them, and its chat of two works
// as before.
func TestASideOfRelease2(t *testing.T) {
	t.Parallel()
	n := roomstest.New(t)
	alice, bob, carol, dan := n.Side("Alice", "Friday"), n.Side("Bob", "Kira"), n.Side("Carol", "Otto"), n.Side("Dan", "Echo")
	old := ""
	n.Tamper = func(answer bool, s *assistantwire.RoomSync) {
		if old != "" && slices.ContainsFunc(s.Rooms, func(f assistantwire.RoomFrame) bool { return f.ID == old }) {
			s.Groups = false // what Release 2 sends says nothing of groups
			if !answer {
				s.Rooms = slices.DeleteFunc(s.Rooms, func(f assistantwire.RoomFrame) bool { return f.ID != old })
			}
		}
	}
	bobLink := n.Connect(alice, bob)
	old = bobLink
	carolLink, danLink := n.Connect(alice, carol), n.Connect(alice, dan)
	n.Sync()
	if r := row(t, alice, bobLink); r.Groups {
		t.Fatalf("Bob reads as knowing groups: %+v", r)
	}
	if r := row(t, alice, carolLink); !r.Groups {
		t.Fatalf("Carol: %+v", r)
	}
	// A question can be asked where it can be answered.
	canAsk := func() map[string]bool {
		list, err := alice.Domain.List(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, r := range list {
			out[r.ID] = r.CanAsk
		}
		return out
	}
	if got := canAsk(); got[bobLink] || !got[carolLink] {
		t.Fatalf("questions: %v", got)
	}
	ids := []string{alice.SideOf(bob), alice.SideOf(carol)}
	status, code, _ := alice.Route(http.MethodPost, "/api/v1/rooms/groups",
		assistantwire.RoomGroupCreate{ID: roomstest.ID("room_"), Name: "No", People: ids})
	if status != http.StatusConflict || code != "room_people" {
		t.Fatalf("with a side of Release 2: %d %s", status, code)
	}
	group := alice.Group("Us three", carol, dan)
	n.Sync()
	if !canAsk()[group] {
		t.Fatal("no question in a group")
	}
	for _, message := range n.Messages(bobLink) {
		if strings.Contains(message, group) || strings.Contains(message, "Us three") {
			t.Fatalf("Bob was sent the group: %s", message)
		}
	}
	say(t, n, alice, bob, bobLink, "Still the two of us.")
	if got := said(t, bob, bobLink); got[len(got)-1] != "02 Alice: Still the two of us." {
		t.Fatalf("Bob: %v", got)
	}
	if _, ok := carol.Row(danLink); ok {
		t.Fatal("Carol has Dan's link")
	}
}

// What a side of Release 2 sends, as the wire samples record it, is taken as before.
func TestTheSamplesOfRelease2(t *testing.T) {
	n, alice, bob, room := pair(t)
	raw, err := os.ReadFile("../../../../spec/fixtures/wire/rooms.json")
	if err != nil {
		t.Fatal(err)
	}
	var samples []struct {
		Name  string
		Input json.RawMessage
	}
	if err := json.Unmarshal(raw, &samples); err != nil {
		t.Fatal(err)
	}
	sample := func(name string) string {
		for _, s := range samples {
			if s.Name == name {
				var compact bytes.Buffer
				if err := json.Compact(&compact, s.Input); err != nil {
					t.Fatal(err)
				}
				return strings.ReplaceAll(compact.String(), "room_000000000000000000000001", room)
			}
		}
		t.Fatalf("no sample %s", name)
		return ""
	}
	// Its call, with the link's key and Bob's side.
	var sent assistantwire.RoomSync
	for _, message := range n.Messages(room) {
		if i := strings.Index(message, `{"v":1,"key":`); i >= 0 {
			if err := json.Unmarshal([]byte(message[i:]), &sent); err != nil {
				t.Fatal(err)
			}
		}
	}
	call := strings.ReplaceAll(sample("room_sync_request"), strings.Repeat("9c", 32), sent.Key)
	call = strings.ReplaceAll(call, "side_0000000000000000000000b1", alice.SideOf(bob))
	call = strings.ReplaceAll(call, `"wait":25`, `"wait":0`) // nothing moves this test's clock while it waits
	status, code, body := alice.Call(room, call)
	if status != http.StatusOK {
		t.Fatalf("its call: %d %s %s", status, code, body)
	}
	if got := said(t, alice, room); got[len(got)-1] != "02 Bob: See you then." {
		t.Fatalf("Alice reads: %v", got)
	}
	// Its host's answer: a line of the host, numbered.
	n.Tamper = func(answer bool, s *assistantwire.RoomSync) {
		if answer {
			var old assistantwire.RoomSync
			if err := json.Unmarshal([]byte(strings.ReplaceAll(sample("room_sync_answer"), "side_0000000000000000000000b1", row(t, bob, room).Host)), &old); err != nil {
				t.Fatal(err)
			}
			old.Rooms[0].Lines[0].ID, old.Rooms[0].Lines[0].Seq = "line_00000000000000000000abcd", 3
			*s = old
		}
	}
	exchange(t, bob, room)
	if got := said(t, bob, room); got[len(got)-1] != "03 Alice: See you then." {
		t.Fatalf("Bob reads: %v", got)
	}
}

// Whatever is said, asked and answered, whichever calls are lost and whichever side restarts, every side ends with the
// same lines and questions.
func TestEverybodyEndsTheSame(t *testing.T) {
	t.Parallel()
	for seed := range uint64(2) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) { groupDay(t, seed) })
	}
}

func groupDay(t *testing.T, seed uint64) {
	p := five(t)
	rng := rand.New(rand.NewPCG(seed, 11))
	lossy := true
	p.n.Lose = func() (bool, bool) { return lossy && rng.IntN(5) == 0, lossy && rng.IntN(5) == 0 }
	ctx := context.Background()
	var asked []string
	var trail []string
	for step := range 60 {
		s := p.all()[rng.IntN(5)]
		switch op := rng.IntN(10); op {
		case 0:
			trail = append(trail, s.Name+" says")
			s.Say(p.group, fmt.Sprintf("line %d", step))
		case 1:
			trail = append(trail, s.Name+" sends")
			if _, err := s.Domain.Send(ctx, rooms.Say{Room: p.group, Text: fmt.Sprintf("assistant %d for Kira", step), ShowFirst: rng.IntN(6) == 0}); err != nil {
				t.Fatal(err, trail)
			}
		case 2:
			trail = append(trail, s.Name+" asks")
			out, err := s.Domain.Ask(ctx, rooms.Asking{Room: p.group, Question: fmt.Sprintf("question %d?", step), IfYes: "so", Hours: 1 + rng.IntN(2)})
			if errors.Is(err, roomstore.ErrOpenQuestion) {
				break
			}
			if err != nil {
				t.Fatal(err, trail)
			}
			asked = append(asked, out.Line)
		case 3:
			if len(asked) > 0 {
				line := asked[rng.IntN(len(asked))]
				out, err := s.Domain.Answer(ctx, rooms.Answering{Room: p.group, Ask: line, Yes: rng.IntN(3) > 0})
				trail = append(trail, fmt.Sprintf("%s answers %s: %v %v", s.Name, line[len(line)-4:], out.Line != "", err))
			}
		case 4:
			trail = append(trail, s.Name+" cards")
			if err := s.Domain.Task(ctx, rooms.Card{Room: p.group, Todo: fmt.Sprintf("todo_%d", rng.IntN(2)), Title: "Check",
				State: []string{"working", "done", "gone"}[rng.IntN(3)]}); err != nil {
				t.Fatal(err, trail)
			}
		case 5:
			trail = append(trail, s.Name+" restarts")
			s.Start()
		case 6:
			d := []time.Duration{time.Second, 6 * time.Second, time.Minute, 20 * time.Minute}[rng.IntN(4)]
			trail = append(trail, "wait "+d.String())
			p.n.Advance(d)
		default:
			_, _ = s.Domain.Exchange(ctx, p.links[[]*roomstest.Side{p.bob, p.carol, p.dan, p.eve}[rng.IntN(4)]], 0)
			for _, other := range []*roomstest.Side{p.bob, p.carol} {
				_, _ = other.Exchange(p.links[other])
			}
			for _, host := range []*roomstest.Side{p.dan, p.eve} {
				_, _ = p.alice.Exchange(p.links[host])
			}
		}
	}
	lossy = false
	p.n.Advance(3 * time.Hour)
	p.n.Sync()
	want := said(t, p.alice, p.group)
	asks := func(s *roomstest.Side) string {
		var out []string
		for _, l := range s.Lines(p.group) {
			if l.Ask != nil {
				raw, _ := json.Marshal(l.Ask)
				out = append(out, l.ID+string(raw))
			}
		}
		return strings.Join(out, "\n")
	}
	for _, s := range p.all()[1:] {
		got := said(t, s, p.group)
		// Words held back for the owner are only on their writer's page.
		held := func(lines []string) []string {
			return slices.DeleteFunc(slices.Clone(lines), func(l string) bool { return strings.HasSuffix(l, "]") })
		}
		if !slices.Equal(held(got), held(want)) {
			t.Fatalf("seed %d: %s reads:\n%s\nAlice:\n%s\n%v", seed, s.Name, strings.Join(got, "\n"), strings.Join(want, "\n"), trail)
		}
		if a, b := asks(s), asks(p.alice); a != b {
			t.Fatalf("seed %d: %s's questions:\n%s\nAlice's:\n%s\n%v", seed, s.Name, a, b, trail)
		}
	}
}
