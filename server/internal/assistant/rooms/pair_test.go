package rooms_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomstest"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
)

func TestMain(m *testing.M) { os.Exit(dbtest.Main(m)) }

// pair is Alice (the host) and Bob (the member), connected.
func pair(t *testing.T) (n *roomstest.Net, alice, bob *roomstest.Side, room string) {
	t.Helper()
	t.Parallel()
	n = roomstest.New(t)
	alice, bob = n.Side("Alice", "Friday"), n.Side("Bob", "Kira")
	return n, alice, bob, n.Connect(alice, bob)
}

// say is the owner's line, past its five seconds and across.
func say(t *testing.T, n *roomstest.Net, from, member *roomstest.Side, room, text string) string {
	t.Helper()
	line := from.Say(room, text)
	n.Advance(6 * time.Second)
	exchange(t, member, room)
	return line
}

func exchange(t *testing.T, member *roomstest.Side, room string) {
	t.Helper()
	if _, err := member.Exchange(room); err != nil {
		t.Fatal(err)
	}
}

// said is each line of a room as one side's owner reads it: its number, writer and words.
func said(t *testing.T, s *roomstest.Side, room string) []string {
	t.Helper()
	var out []string
	for _, l := range s.Lines(room) {
		var body struct{ Text, Title, State, What, Question string }
		if err := json.Unmarshal(l.Body, &body); err != nil {
			t.Fatal(err)
		}
		who := l.Side
		if row, ok := s.Row(room); ok {
			for _, p := range row.People {
				if p.Side == l.Side {
					who = p.Name
					if l.Assistant {
						who = p.Assistant
					}
				}
			}
		}
		text := body.Text + body.Title + body.Question
		if body.State != "" {
			text += " (" + body.State + ")"
		}
		text += body.What
		if l.Held != "" {
			text += " [" + l.Held + "]"
		}
		number := "-"
		if l.Seq != 0 {
			number = string(rune('0'+l.Seq/10)) + string(rune('0'+l.Seq%10))
		}
		out = append(out, number+" "+who+": "+text)
	}
	return out
}

func same(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("lines:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func row(t *testing.T, s *roomstest.Side, room string) assistantwire.RoomRow {
	t.Helper()
	r, ok := s.Row(room)
	if !ok {
		t.Fatalf("%s has no row of %s", s.Name, room)
	}
	return r
}

// The handshake, from the invitation to an open chat: both see the same four words, and lines cross only once both
// owners agreed.
func TestConnecting(t *testing.T) {
	t.Parallel()
	n := roomstest.New(t)
	alice, bob := n.Side("Alice", "Friday"), n.Side("Bob", "Kira")
	room, invitation := alice.Invite()
	if !strings.Contains(invitation, "persona-connect:") || !strings.HasPrefix(invitation, "Paste this whole message") {
		t.Fatalf("invitation: %q", invitation)
	}
	invited := row(t, alice, room)
	if invited.State != "invited" || len(invited.People) != 1 || invited.ExpiresAt == nil || invited.Words != nil {
		t.Fatalf("invited: %+v", invited)
	}
	if id := bob.Join("Hi Bob, here:\n" + invitation + "\nsee you"); id != room {
		t.Fatalf("joined %s, invited to %s", id, room)
	}
	a, b := row(t, alice, room), row(t, bob, room)
	if a.State != "comparing" || b.State != "comparing" || len(a.Words) != 4 || !slices.Equal(a.Words, b.Words) {
		t.Fatalf("words: %v / %v (%s, %s)", a.Words, b.Words, a.State, b.State)
	}
	if a.People[0].Name != "Alice" || a.People[1].Name != "Bob" || a.People[1].Assistant != "Kira" || b.People[0].Name != "Bob" || b.People[1].Assistant != "Friday" {
		t.Fatalf("people: %+v / %+v", a.People, b.People)
	}
	// Before both agreed, nothing can be said.
	if status, code, _ := alice.Route(http.MethodPost, "/api/v1/rooms/"+room+"/lines", assistantwire.RoomSay{ID: roomstest.ID("line_"), Text: "too soon"}); status != http.StatusConflict || code != "room_closed" {
		t.Fatalf("a line before agreeing: %d %s", status, code)
	}
	alice.Agree(room)
	exchange(t, bob, room)
	if got := row(t, bob, room); got.State != "comparing" || !slices.Equal(got.Agreed, []string{a.Me}) {
		t.Fatalf("one agreed: %+v", got)
	}
	bob.Agree(room)
	exchange(t, bob, room)
	exchange(t, bob, room)
	a, b = row(t, alice, room), row(t, bob, room)
	if a.State != "open" || b.State != "open" || a.Words != nil || len(a.Agreed) != 2 {
		t.Fatalf("open: %+v / %+v", a, b)
	}
	for _, s := range []*roomstest.Side{alice, bob} {
		same(t, said(t, s, room), "01 Alice: connected")
		// The conversation is made when the room opens, without a line to read.
		if len(s.Told) != 1 || s.Told[0].Session != "" || len(s.Told[0].Lines) != 0 || s.Told[0].Owner != nil {
			t.Fatalf("%s was told %+v", s.Name, s.Told)
		}
		if got := row(t, s, room).Session; got == nil || got.MachineID != "computer-"+s.Name {
			t.Fatalf("%s's session: %+v", s.Name, got)
		}
	}
	if len(alice.Notified)+len(bob.Notified) != 0 {
		t.Fatalf("notified: %v %v", alice.Notified, bob.Notified)
	}
}

// Lines cross both ways after their five seconds, numbered by the host, and wake the other assistant.
func TestLinesBothWays(t *testing.T) {
	n, alice, bob, room := pair(t)
	alice.Told, bob.Told = nil, nil
	line := alice.Say(room, "Are we still on for 22:00?")
	held := alice.Lines(room)[1]
	if held.Held != "five_seconds" || held.LeavesAt == nil || !held.LeavesAt.Equal(held.At.Add(5*time.Second)) {
		t.Fatalf("held: %+v", held)
	}
	exchange(t, bob, room)
	same(t, said(t, bob, room), "01 Alice: connected")
	n.Advance(4 * time.Second)
	exchange(t, bob, room)
	same(t, said(t, bob, room), "01 Alice: connected")
	n.Advance(time.Second)
	exchange(t, bob, room)
	same(t, said(t, alice, room), "01 Alice: connected", "02 Alice: Are we still on for 22:00?")
	same(t, said(t, bob, room), "01 Alice: connected", "02 Alice: Are we still on for 22:00?")
	if got := bob.Lines(room)[1].ID; got != line {
		t.Fatalf("another id: %s", got)
	}
	// Alice's own words wake her assistant as hers; Bob's are a colleague's.
	if len(alice.Told) != 1 || alice.Told[0].Owner == nil || alice.Told[0].Owner.ID != line || alice.Told[0].Owner.Text != "Are we still on for 22:00?" {
		t.Fatalf("Alice's turn: %+v", alice.Told)
	}
	if len(bob.Told) != 1 || bob.Told[0].Owner != nil || len(bob.Told[0].Lines) != 1 || bob.Told[0].Lines[0].Name != "Alice" || bob.Told[0].Lines[0].Mine {
		t.Fatalf("Bob's turn: %+v", bob.Told)
	}
	if len(bob.Notified) != 1 || bob.Notified[0].ID != line || len(alice.Notified) != 0 {
		t.Fatalf("notified: %v / %v", bob.Notified, alice.Notified)
	}
	alice.Told, bob.Told, bob.Notified = nil, nil, nil

	bob.Say(room, "Yes, 22:00.")
	n.Advance(5 * time.Second)
	if unsent := bob.Lines(room)[2]; unsent.Seq != 0 || unsent.Held != "" {
		t.Fatalf("waiting to be sent: %+v", unsent)
	}
	exchange(t, bob, room)
	want := []string{"01 Alice: connected", "02 Alice: Are we still on for 22:00?", "03 Bob: Yes, 22:00."}
	same(t, said(t, alice, room), want...)
	same(t, said(t, bob, room), want...)
	if len(alice.Notified) != 1 || len(alice.Told) != 1 || alice.Told[0].Owner != nil {
		t.Fatalf("Alice: %v %+v", alice.Notified, alice.Told)
	}
	// Numbered, Bob's own line wakes his own assistant.
	if len(bob.Told) != 1 || bob.Told[0].Owner == nil || len(bob.Told[0].Lines) != 1 {
		t.Fatalf("Bob: %+v", bob.Told)
	}
	if a, b := row(t, alice, room), row(t, bob, room); a.Unread != 1 || b.Unread != 1 {
		t.Fatalf("unread: %d %d", a.Unread, b.Unread)
	}
	seq := int64(3)
	if status, _, _ := alice.Route(http.MethodPatch, "/api/v1/rooms/"+room, assistantwire.RoomPatch{Seen: &seq}); status != http.StatusOK {
		t.Fatal(status)
	}
	if a := row(t, alice, room); a.Unread != 0 {
		t.Fatalf("read: %d", a.Unread)
	}
	// A muted room tells the owner nothing.
	muted := true
	alice.Route(http.MethodPatch, "/api/v1/rooms/"+room, assistantwire.RoomPatch{Muted: &muted})
	alice.Notified = nil
	say(t, n, bob, bob, room, "One more thing.")
	if len(alice.Notified) != 0 || !row(t, alice, room).Muted {
		t.Fatalf("muted: %v", alice.Notified)
	}
}

// An assistant's line leaves at once; it wakes the other assistant and tells nobody's owner.
func TestAssistantLines(t *testing.T) {
	_, alice, bob, room := pair(t)
	alice.Told, bob.Told = nil, nil
	out, err := alice.Domain.Send(context.Background(), rooms.Say{Room: room, Text: "Kira, when does your release go out?"})
	if err != nil || out.Seq != 2 || out.Held != "" || out.Away {
		t.Fatalf("send: %+v %v", out, err)
	}
	exchange(t, bob, room)
	same(t, said(t, bob, room), "01 Alice: connected", "02 Friday: Kira, when does your release go out?")
	if len(bob.Told) != 1 || bob.Told[0].Owner != nil || !bob.Told[0].Lines[0].Assistant || bob.Told[0].Lines[0].Name != "Friday" {
		t.Fatalf("Bob's turn: %+v", bob.Told)
	}
	if len(bob.Notified) != 0 || len(alice.Told) != 0 {
		t.Fatalf("Bob was notified %v, Alice told %+v", bob.Notified, alice.Told)
	}
	if _, err := bob.Domain.Send(context.Background(), rooms.Say{Room: room, Text: "Friday, at 21:30."}); err != nil {
		t.Fatal(err)
	}
	exchange(t, bob, room)
	want := []string{"01 Alice: connected", "02 Friday: Kira, when does your release go out?", "03 Kira: Friday, at 21:30."}
	same(t, said(t, alice, room), want...)
	same(t, said(t, bob, room), want...)
}

// A decision the owner's card releases goes as decided, and exactly once; a dropped one never goes.
func TestShowFirst(t *testing.T) {
	_, alice, bob, room := pair(t)
	out, err := alice.Domain.Send(context.Background(), rooms.Say{Room: room, Text: "We can move it to 21:30.", ShowFirst: true})
	if err != nil || out.Held != "owner" || out.Seq != 0 {
		t.Fatalf("held: %+v %v", out, err)
	}
	exchange(t, bob, room)
	same(t, said(t, bob, room), "01 Alice: connected")
	same(t, said(t, alice, room), "01 Alice: connected", "- Friday: We can move it to 21:30. [owner]")
	for range 2 {
		if err := alice.Domain.Release(context.Background(), out.Line); err != nil {
			t.Fatal(err)
		}
	}
	exchange(t, bob, room)
	same(t, said(t, bob, room), "01 Alice: connected", "02 Friday: We can move it to 21:30.")
	if got := string(bob.Lines(room)[1].Body); !strings.Contains(got, `"decided":true`) {
		t.Fatalf("not marked: %s", got)
	}
	dropped, err := alice.Domain.Send(context.Background(), rooms.Say{Room: room, Text: "Never mind.", ShowFirst: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := alice.Domain.Drop(context.Background(), dropped.Line); err != nil {
		t.Fatal(err)
	}
	if err := alice.Domain.Drop(context.Background(), dropped.Line); err != nil {
		t.Fatalf("dropped twice: %v", err)
	}
	if err := alice.Domain.Release(context.Background(), dropped.Line); rooms.CodeOf(err) != "room_unknown" {
		t.Fatalf("released dropped words: %v", err)
	}
	if err := alice.Domain.Drop(context.Background(), out.Line); rooms.CodeOf(err) != "room_line_sent" {
		t.Fatalf("dropped sent words: %v", err)
	}
	same(t, said(t, alice, room), "01 Alice: connected", "02 Friday: We can move it to 21:30.")
}

// meanwhile is a store that lets something happen once while a turn is composed.
type meanwhile struct {
	rooms.Store
	now *func()
}

func (s meanwhile) Talk(ctx context.Context, room string, n int) ([]roomstore.Line, error) {
	if run := *s.now; run != nil {
		*s.now = nil
		run()
	}
	return s.Store.Talk(ctx, room, n)
}

// A line that arrives while a turn is composed is told in that turn, and not again.
func TestHeardOnce(t *testing.T) {
	n, alice, bob, room := pair(t)
	var during func()
	bob.Configure = func(d *rooms.Dependencies) {
		d.Store = func() rooms.Store { return meanwhile{bob.Store, &during} }
	}
	bob.Start()
	exchange(t, bob, room)
	bob.Told = nil
	send := func(text string) {
		t.Helper()
		if _, err := alice.Domain.Send(context.Background(), rooms.Say{Room: room, Text: text}); err != nil {
			t.Fatal(err)
		}
	}
	send("First.")
	during = func() {
		send("Second.")
		exchange(t, bob, room)
	}
	exchange(t, bob, room)
	n.Advance(time.Second)
	var told []string
	for _, turn := range bob.Told {
		for _, l := range turn.Lines {
			told = append(told, l.Text)
		}
	}
	if !slices.Equal(told, []string{"First.", "Second."}) {
		t.Fatalf("told: %v", told)
	}
}

// Two assistants that always answer stop after six lines each, and the host says so once.
func TestAssistantsStop(t *testing.T) {
	n, alice, bob, room := pair(t)
	answer := func(s *roomstest.Side) {
		s.Tell = func(turn rooms.Turn) (string, error) {
			if len(turn.Lines) > 0 {
				if _, err := s.Domain.Send(context.Background(), rooms.Say{Room: turn.Room.ID, Text: "And what do you think?"}); err != nil {
					t.Fatal(err)
				}
			}
			return "session-" + s.Name, nil
		}
	}
	answer(alice)
	answer(bob)
	if _, err := alice.Domain.Send(context.Background(), rooms.Say{Room: room, Text: "Let us talk."}); err != nil {
		t.Fatal(err)
	}
	for range 20 {
		n.Advance(time.Second)
		exchange(t, bob, room)
	}
	count := map[string]int{}
	for _, l := range alice.Lines(room) {
		key := l.Kind
		if l.Assistant {
			key = l.Side
		}
		count[key]++
	}
	a, b := row(t, alice, room).Me, row(t, bob, room).Me
	if count[a] != 6 || count[b] != 6 || count["event"] != 2 { // connected and stopped
		t.Fatalf("lines: %v\n%s", count, strings.Join(said(t, alice, room), "\n"))
	}
	same(t, said(t, bob, room), said(t, alice, room)...)
	if last := said(t, alice, room); !strings.HasSuffix(last[len(last)-1], "stopped") {
		t.Fatalf("no word that they stopped: %v", last)
	}
	// A person's line starts it anew.
	say(t, n, bob, bob, room, "Keep going.")
	for range 20 {
		n.Advance(time.Second)
		exchange(t, bob, room)
	}
	after := map[string]int{}
	for _, l := range alice.Lines(room) {
		if l.Assistant {
			after[l.Side]++
		}
	}
	if after[a] != 12 || after[b] != 12 {
		t.Fatalf("after a person: %v\n%s", after, strings.Join(said(t, alice, room), "\n"))
	}
}

// When a colleague's earlier words are left out of a turn, the turn is not the owner's.
func TestATrimmedTurnIsNotTheOwners(t *testing.T) {
	n, alice, bob, room := pair(t)
	busy := true
	alice.Tell = func(turn rooms.Turn) (string, error) {
		if busy {
			return "", rooms.ErrBusy
		}
		return turn.Session, nil
	}
	say(t, n, bob, bob, room, strings.Repeat("b", 2900))
	say(t, n, alice, bob, room, strings.Repeat("a", 200))
	busy, alice.Told = false, nil
	alice.Domain.Free(row(t, alice, room).Session.SessionID)
	if len(alice.Told) != 1 || !alice.Told[0].Earlier || len(alice.Told[0].Lines) != 1 || alice.Told[0].Owner != nil {
		t.Fatalf("told: %+v", alice.Told)
	}
}
