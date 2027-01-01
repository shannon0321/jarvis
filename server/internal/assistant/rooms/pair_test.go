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
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomagent"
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

func TestHumanMentionsAndQuoteAcrossAPair(t *testing.T) {
	n, alice, bob, room := pair(t)
	alice.Told, bob.Told = nil, nil
	target := say(t, n, alice, bob, room, "@Bob hello")
	if len(alice.Told)+len(bob.Told) != 0 || len(bob.Notified) != 1 {
		t.Fatalf("human-only calls %d, notifications %d", len(alice.Told)+len(bob.Told), len(bob.Notified))
	}
	path := "/api/v1/rooms/" + room + "/lines"
	id := roomstest.ID("line_")
	status, _, raw := bob.Route(http.MethodPost, path, map[string]string{"id": id, "text": "@Alice @Friday check this", "reply_to": target})
	var posted assistantwire.RoomLineView
	if status != http.StatusOK || json.Unmarshal(raw, &posted) != nil || posted.ReplyTo != target {
		t.Fatalf("post %d: %s", status, raw)
	}
	n.Advance(6 * time.Second)
	n.Sync()
	if len(alice.Told) != 1 || alice.Told[0].Call.ID != id || len(bob.Told) != 0 {
		t.Fatalf("mixed calls %d/%d", len(alice.Told), len(bob.Told))
	}
	for _, side := range []*roomstest.Side{alice, bob} {
		for _, person := range row(t, side, room).People {
			if person.HumanMention != "@"+person.Name {
				t.Errorf("%s missing address: %+v", side.Name, person)
			}
		}
		lines := side.Lines(room)
		if len(lines) != 3 || lines[2].ReplyTo != target || !slices.Equal(lines[1].HumanMentions, []string{alice.SideOf(bob)}) || !slices.Equal(lines[2].HumanMentions, []string{bob.SideOf(alice)}) {
			t.Errorf("%s missing quote or mentions: %+v", side.Name, lines)
		}
	}
}

func postReply(t *testing.T, from *roomstest.Side, room, target, text string) string {
	t.Helper()
	in := assistantwire.RoomSay{ID: roomstest.ID("line_"), Text: text, ReplyTo: target}
	status, _, raw := from.Route(http.MethodPost, "/api/v1/rooms/"+room+"/lines", in)
	var got assistantwire.RoomLineView
	if status != http.StatusOK || json.Unmarshal(raw, &got) != nil || got.ReplyTo != target || got.Held != assistantwire.RoomHeldFiveSeconds {
		t.Fatalf("reply %d: %s", status, raw)
	}
	return in.ID
}

func TestHumanRepliesCallOnlyTheIntendedAssistant(t *testing.T) {
	n, alice, bob, room := pair(t)
	n.Sync()
	ctx := t.Context()
	main := roomagent.New(roomagent.Dependencies{
		Rooms:    func() roomagent.Rooms { return alice.Domain },
		Outgoing: func(_ context.Context, _, _, text string) (string, error) { return text, nil },
	})
	if _, err := main.Tool(ctx, "main", "room_send", json.RawMessage(`{"room_id":"`+room+`","text":"Preview ready","outcome":"message"}`)); err != nil {
		t.Fatal(err)
	}
	n.Sync()
	preview := bob.Lines(room)[1]
	if !preview.Assistant {
		t.Fatal("Main post lost its author")
	}
	question := say(t, n, alice, bob, room, "@Kira what time?")
	answer, err := bob.Domain.Send(ctx, rooms.Say{Room: room, Text: "Noon", Answers: question, Outcome: "conclusion"})
	if err != nil {
		t.Fatal(err)
	}
	n.Sync()
	for _, tc := range []struct {
		from, want *roomstest.Side
		target     string
		text       string
	}{
		{alice, alice, preview.ID, "Show me the preview"},
		{bob, alice, preview.ID, "Where is it?"},
		{bob, bob, answer.Line, "Is noon confirmed?"},
		{alice, bob, answer.Line, "Which timezone?"},
		{alice, bob, answer.Line, "@Kira please confirm @Kira"},
		{alice, alice, answer.Line, "@Friday add it to my list"},
		{bob, nil, preview.ID, "@Alice thanks"},
		{bob, nil, preview.ID, "@Kira (Unknown) please check"},
		{bob, nil, question, "Thanks for asking"},
	} {
		alice.Told, bob.Told = nil, nil
		id := postReply(t, tc.from, room, tc.target, tc.text)
		n.Advance(5 * time.Second)
		n.Sync()
		for _, s := range []*roomstest.Side{alice, bob} {
			turns := s.Turns(room)
			if s != tc.want {
				if len(turns) != 0 {
					t.Errorf("%q unexpectedly woke %s", tc.text, s.Name)
				}
				continue
			}
			if len(turns) != 1 {
				t.Errorf("%q woke %s %d times, want once", tc.text, s.Name, len(turns))
				continue
			}
			turn := turns[0]
			if turn.Call.ID != id || turn.Call.Text != tc.text || turn.Quote == nil || turn.Quote.ID != tc.target ||
				(turn.Owner != nil) != (tc.from == s) || turn.OnceID != rooms.DeliveryID(room, id, "") || turn.Returned {
				t.Errorf("wrong request, quote or authority: %+v", turn)
			}
		}
	}
}

func TestAssistantQuotesNeverCallByThemselves(t *testing.T) {
	n, alice, bob, room := pair(t)
	first, err := alice.Domain.Send(t.Context(), rooms.Say{Room: room, Text: "Ready"})
	if err != nil {
		t.Fatal(err)
	}
	n.Sync()
	alice.Told, bob.Told = nil, nil
	for _, s := range []*roomstest.Side{bob, alice} {
		post, err := s.Domain.Send(t.Context(), rooms.Say{Room: room, ReplyTo: first.Line, Text: "Noted"})
		if err != nil || len(post.Wakes) != 0 {
			t.Fatalf("quote: %+v, %v", post, err)
		}
		n.Sync()
	}
	if len(alice.Told)+len(bob.Told) != 0 {
		t.Fatal("assistant quote started another turn")
	}
}

func TestLegacyHostNumbersAReplyWithoutItsReference(t *testing.T) {
	n, alice, bob, room := pair(t)
	target := say(t, n, alice, bob, room, "first")
	n.Tamper = func(answer bool, sync *assistantwire.RoomSync) {
		for _, frame := range sync.Rooms {
			for i := range frame.Lines {
				frame.Lines[i].ReplyTo = "" // An older peer decodes only the original fields.
			}
		}
	}
	sent, err := bob.Domain.Send(t.Context(), rooms.Say{Room: room, Text: "quoted", ReplyTo: target})
	if err != nil {
		t.Fatal(err)
	}
	n.Sync()
	host, member := alice.Lines(room)[2], bob.Lines(room)[2]
	if host.ID != sent.Line || host.ReplyTo != "" || member.Seq != host.Seq || member.ReplyTo != target || !slices.Equal(host.Body, member.Body) {
		t.Fatalf("legacy host %+v, writer %+v", host, member)
	}
}

// Lines cross both ways after their five seconds, numbered by the host, and wake the other assistant.
func TestLinesBothWays(t *testing.T) {
	n, alice, bob, room := pair(t)
	alice.Told, bob.Told = nil, nil
	line := alice.Say(room, "@Friday @Kira Are we still on for 22:00?")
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
	same(t, said(t, alice, room), "01 Alice: connected", "02 Alice: @Friday @Kira Are we still on for 22:00?")
	same(t, said(t, bob, room), "01 Alice: connected", "02 Alice: @Friday @Kira Are we still on for 22:00?")
	if got := bob.Lines(room)[1].ID; got != line {
		t.Fatalf("another id: %s", got)
	}
	// Alice's own words wake her assistant as hers; Bob's are a colleague's.
	if len(alice.Told) != 1 || alice.Told[0].Owner == nil || alice.Told[0].Owner.ID != line || alice.Told[0].Owner.Text != "@Friday @Kira Are we still on for 22:00?" {
		t.Fatalf("Alice's turn: %+v", alice.Told)
	}
	if len(bob.Told) != 1 || bob.Told[0].Owner != nil || bob.Told[0].Call.ID == "" || bob.Told[0].Call.Name != "Alice" || bob.Told[0].Call.Mine {
		t.Fatalf("Bob's turn: %+v", bob.Told)
	}
	if len(bob.Notified) != 1 || bob.Notified[0].ID != line || len(alice.Notified) != 0 {
		t.Fatalf("notified: %v / %v", bob.Notified, alice.Notified)
	}
	alice.Told, bob.Told, bob.Notified = nil, nil, nil

	bob.Say(room, "@Friday @Kira Yes, 22:00.")
	n.Advance(5 * time.Second)
	if unsent := bob.Lines(room)[2]; unsent.Seq != 0 || unsent.Held != "" {
		t.Fatalf("waiting to be sent: %+v", unsent)
	}
	exchange(t, bob, room)
	want := []string{"01 Alice: connected", "02 Alice: @Friday @Kira Are we still on for 22:00?", "03 Bob: @Friday @Kira Yes, 22:00."}
	same(t, said(t, alice, room), want...)
	same(t, said(t, bob, room), want...)
	if len(alice.Notified) != 1 || len(alice.Told) != 1 || alice.Told[0].Owner != nil {
		t.Fatalf("Alice: %v %+v", alice.Notified, alice.Told)
	}
	// Numbered, Bob's own line wakes his own assistant.
	if len(bob.Told) != 1 || bob.Told[0].Owner == nil || bob.Told[0].Call.ID == "" {
		t.Fatalf("Bob: %+v", bob.Told)
	}
	if a, b := row(t, alice, room), row(t, bob, room); a.Unread != 1 || b.Unread != 1 {
		t.Fatalf("unread: %d %d", a.Unread, b.Unread)
	}
	seq := int64(3)
	if status, _, _ := alice.Route(http.MethodPatch, "/api/v1/rooms/"+room, assistantwire.RoomPatch{Seen: &seq}); status != http.StatusOK {
		t.Fatal(status)
	}
	a := row(t, alice, room)
	raw, _ := json.Marshal(a)
	var cursor struct {
		Seq int64 `json:"last_read_seq"`
	}
	if json.Unmarshal(raw, &cursor) != nil || a.Unread != 0 || cursor.Seq != seq {
		t.Fatalf("read: %d, cursor: %d", a.Unread, cursor.Seq)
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
	n, alice, bob, room := pair(t)
	alice.Told, bob.Told = nil, nil
	out, err := alice.Domain.Send(context.Background(), rooms.Say{Room: room, Text: "@Kira, when does your release go out?"})
	if err != nil || out.Seq != 2 || out.Away {
		t.Fatalf("send: %+v %v", out, err)
	}
	exchange(t, bob, room)
	same(t, said(t, bob, room), "01 Alice: connected", "02 Friday: @Kira, when does your release go out?")
	if len(bob.Told) != 1 || bob.Told[0].Owner != nil || !bob.Told[0].Call.Assistant || bob.Told[0].Call.Name != "Friday" {
		t.Fatalf("Bob's turn: %+v", bob.Told)
	}
	if len(bob.Notified) != 0 || len(alice.Told) != 0 {
		t.Fatalf("Bob was notified %v, Alice told %+v", bob.Notified, alice.Told)
	}
	if due := alice.Domain.Tick(t.Context()); !due.IsZero() {
		t.Errorf("unanswered call scheduled a wake in %s", due.Sub(n.Clock.Now()))
	}
	for _, elapsed := range []time.Duration{2*time.Minute + time.Second, 8 * time.Minute} {
		n.Advance(elapsed)
		exchange(t, bob, room)
		if len(alice.Told) != 0 || len(bob.Told) != 1 || len(alice.Lines(room)) != 2 {
			t.Fatalf("silence: turns %d/%d, lines %v", len(alice.Told), len(bob.Told), said(t, alice, room))
		}
	}
	if _, err := bob.Domain.Send(context.Background(), rooms.Say{Room: room, Text: "Friday, at 21:30.", Answers: out.Line}); err != nil {
		t.Fatal(err)
	}
	exchange(t, bob, room)
	n.Advance(time.Minute)
	if len(alice.Told) != 1 || !alice.Told[0].Returned || alice.Told[0].Call.ID != out.Line ||
		len(alice.Told[0].Lines) != 1 || alice.Told[0].Lines[0].Text != "Friday, at 21:30." {
		t.Fatalf("late answer: %+v", alice.Told)
	}
	want := []string{"01 Alice: connected", "02 Friday: @Kira, when does your release go out?", "03 Kira: Friday, at 21:30."}
	same(t, said(t, alice, room), want...)
	same(t, said(t, bob, room), want...)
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
	send("@Kira First.")
	during = func() {
		send("@Kira Second.")
		exchange(t, bob, room)
	}
	exchange(t, bob, room)
	n.Advance(time.Second)
	var told []string
	for _, turn := range bob.Told {
		told = append(told, turn.Call.Text)
	}
	if !slices.Equal(told, []string{"@Kira First.", "@Kira Second."}) {
		t.Fatalf("told: %v", told)
	}
}

func TestAssistantsCallEachOtherWithoutHumanInput(t *testing.T) {
	n, alice, bob, room := pair(t)
	alice.Told, bob.Told = nil, nil
	from, to := alice, bob
	var previous string
	want := map[*roomstest.Side][]string{}
	const calls = 12
	for range calls {
		out, err := from.Domain.Send(t.Context(), rooms.Say{Room: room, Text: "@" + to.Profile.Assistant + " check", Answers: previous})
		if err != nil {
			t.Fatal(err)
		}
		want[to] = append(want[to], out.Line)
		n.Sync()
		previous = out.Line
		from, to = to, from
	}
	for _, s := range []*roomstest.Side{alice, bob} {
		var got []string
		for _, turn := range s.Told {
			if !turn.Returned {
				got = append(got, turn.Call.ID)
			}
		}
		lines := s.Lines(room)
		stops := 0
		for _, l := range lines {
			if l.Kind == assistantwire.RoomKindEvent {
				var event assistantwire.RoomEventBody
				if err := json.Unmarshal(l.Body, &event); err != nil {
					t.Fatal(err)
				}
				if event.What == assistantwire.RoomStopped {
					stops++
				}
			} else if l.Kind != assistantwire.RoomKindSaid || !l.Assistant {
				t.Fatalf("unexpected line %+v", l)
			}
		}
		t.Logf("%s received %d/%d calls in %d lines, stopped events=%d", s.Name, len(got), len(want[s]), len(lines), stops)
		if !slices.Equal(got, want[s]) || len(lines) != calls+1 || stops != 0 || row(t, s, room).Paused != "" {
			t.Errorf("%s: expected all calls in order without a pause", s.Name)
		}
	}
}

func TestLegacyRoomPauseLinesAreOnlyHistory(t *testing.T) {
	n, alice, bob, room := pair(t)
	host := row(t, alice, room).Me
	write := func(kind string, body any) string {
		t.Helper()
		raw, _ := json.Marshal(body)
		l := roomstore.Line{ID: roomstest.ID("line_"), Room: room, Side: host, At: n.Clock.Now(), Kind: kind, Body: raw}
		if _, _, err := alice.Store.Write(t.Context(), l, true); err != nil {
			t.Fatal(err)
		}
		exchange(t, bob, room)
		return l.ID
	}
	bob.Told = nil
	stop := write(assistantwire.RoomKindEvent, assistantwire.RoomEventBody{What: assistantwire.RoomStopped})
	if row(t, bob, room).Paused != "" {
		t.Error("a legacy event advertised a pause")
	}
	call, err := alice.Domain.Send(t.Context(), rooms.Say{Room: room, Text: "@Kira check"})
	if err != nil {
		t.Fatal(err)
	}
	exchange(t, bob, room)
	if len(bob.Told) != 1 || bob.Told[0].Call.ID != call.Line {
		t.Fatal("the call did not arrive before continue")
	}
	resume := write(assistantwire.RoomKindContinue, assistantwire.RoomContinue{Pause: stop})
	bob.Start()
	n.Sync()
	lines := bob.Lines(room)
	if len(lines) != 4 || lines[1].ID != stop || lines[1].Kind != assistantwire.RoomKindEvent ||
		lines[3].ID != resume || lines[3].Kind != assistantwire.RoomKindContinue {
		t.Fatalf("legacy history after restart: %+v", lines)
	}
	var event assistantwire.RoomEventBody
	var action assistantwire.RoomContinue
	if json.Unmarshal(lines[1].Body, &event) != nil || event.What != assistantwire.RoomStopped ||
		json.Unmarshal(lines[3].Body, &action) != nil || action.Pause != stop {
		t.Fatalf("legacy bodies: %s, %s", lines[1].Body, lines[3].Body)
	}
	if status, _, _ := bob.Route(http.MethodPost, "/api/v1/rooms/"+room+"/lines/"+stop, assistantwire.RoomLineDo{Do: assistantwire.RoomProceed}); status != http.StatusOK {
		t.Errorf("stale Continue returned %d", status)
	}
	if len(bob.Told) != 1 || len(bob.Lines(room)) != 4 || row(t, bob, room).Paused != "" {
		t.Error("replaying legacy history changed the conversation")
	}
}

func TestRestartKeepsSupersededCallsBehindTheCursor(t *testing.T) {
	n, alice, bob, room := pair(t)
	host, peer := row(t, alice, room).Me, row(t, bob, room).Me
	write := func(side string, assistant bool, kind string, body any) roomstore.Line {
		t.Helper()
		raw, _ := json.Marshal(body)
		line, _, err := alice.Store.Write(t.Context(), roomstore.Line{ID: roomstest.ID("line_"), Room: room,
			Side: side, Assistant: assistant, Kind: kind, Body: raw, At: n.Clock.Now()}, true)
		if err != nil {
			t.Fatal(err)
		}
		return line
	}
	call := func() roomstore.Line {
		return write(peer, true, assistantwire.RoomKindSaid, assistantwire.RoomSaidBody{Text: "@Friday check"})
	}
	write(host, false, assistantwire.RoomKindEvent, assistantwire.RoomEventBody{What: assistantwire.RoomStopped})
	const stale = 17
	for range stale {
		call()
	}
	completion := write(host, false, assistantwire.RoomKindEvent, assistantwire.RoomEventBody{
		What: assistantwire.RoomAskClosed, Ask: roomstest.ID("line_"),
	})
	if err := alice.Store.SetHeard(t.Context(), room, completion.Seq); err != nil {
		t.Fatal(err)
	}
	// An independent send pins the history for a possible return, without an answers ID.
	write(host, true, assistantwire.RoomKindSaid, assistantwire.RoomSaidBody{Text: "@Kira handled"})
	write(host, false, assistantwire.RoomKindSaid, assistantwire.RoomSaidBody{Text: "Next topic"})
	alice.Told = nil
	alice.Start()
	alice.Domain.Tick(t.Context())
	if len(alice.Told) != 0 {
		t.Fatalf("replayed call %d with the cursor still at the completion", alice.Told[0].Call.Seq)
	}

	if err := alice.Store.SetHeard(t.Context(), room, call().Seq); err != nil {
		t.Fatal(err)
	}
	fresh := call()

	alice.Start()
	for range stale + 1 {
		alice.Domain.Tick(t.Context())
	}
	alice.Start()
	alice.Domain.Tick(t.Context())
	var got []int64
	for _, turn := range alice.Told {
		got = append(got, turn.Call.Seq)
	}
	if !slices.Equal(got, []int64{fresh.Seq}) {
		t.Fatalf("delivered %v, want only the missed call [%d]", got, fresh.Seq)
	}
}

func TestUpgradeDeliversAnOvertakenCallOnce(t *testing.T) {
	n, alice, bob, room := pair(t)
	host := row(t, alice, room).Me
	member := row(t, bob, room)
	var history []roomstore.Line
	add := func(kind string, body any) roomstore.Line {
		raw, _ := json.Marshal(body)
		l := roomstore.Line{ID: roomstest.ID("line_"), Seq: int64(len(history) + 2), Side: host, At: n.Clock.Now(),
			Kind: kind, Assistant: kind == assistantwire.RoomKindSaid, Body: raw}
		history = append(history, l)
		return l
	}
	call := func() roomstore.Line {
		return add(assistantwire.RoomKindSaid, assistantwire.RoomSaidBody{Text: "@Kira check"})
	}
	for range 3 {
		call()
	}
	stop := add(assistantwire.RoomKindEvent, assistantwire.RoomEventBody{What: assistantwire.RoomStopped})
	missed := call()
	closed := add(assistantwire.RoomKindEvent, assistantwire.RoomEventBody{What: assistantwire.RoomAskClosed, Ask: roomstest.ID("line_")})
	add(assistantwire.RoomKindContinue, assistantwire.RoomContinue{Pause: stop.ID})
	if _, err := bob.Store.Follow(t.Context(), room, member.Me, history); err != nil {
		t.Fatal(err)
	}
	if err := bob.Store.SetHeard(t.Context(), room, closed.Seq); err != nil {
		t.Fatal(err)
	}

	bob.Told = nil
	for range 2 {
		bob.Start()
		bob.Domain.Tick(t.Context())
	}
	if len(bob.Told) != 1 || bob.Told[0].Call.ID != missed.ID || bob.Told[0].Session != member.Session.SessionID {
		t.Fatalf("wanted just the missed call, got %+v", bob.Told)
	}
	stored, _, err := bob.Store.Room(t.Context(), room)
	if err != nil || stored.Heard != closed.Seq {
		t.Fatalf("cursor after recovery = %d, want %d: %v", stored.Heard, closed.Seq, err)
	}
}

// An earlier line cannot change who called.
func TestATrimmedTurnKeepsTheCaller(t *testing.T) {
	n, alice, bob, room := pair(t)
	busy := true
	alice.Tell = func(turn rooms.Turn) (string, error) {
		if busy {
			return "", rooms.ErrBusy
		}
		return turn.Session, nil
	}
	say(t, n, bob, bob, room, strings.Repeat("b", 3100))
	say(t, n, alice, bob, room, "@Friday "+strings.Repeat("a", 200))
	busy, alice.Told = false, nil
	alice.Domain.Free(row(t, alice, room).Session.SessionID)
	if len(alice.Told) != 1 || !alice.Told[0].Earlier || len(alice.Told[0].Lines) != 1 || alice.Told[0].Owner == nil {
		t.Fatalf("told: %+v", alice.Told)
	}
}

func TestMultipleAssistantsReplyOnceEach(t *testing.T) {
	n, alice, bob, room := pair(t)
	say(t, n, alice, bob, room, "@Friday @Kira ready?")
	replies := map[string]bool{}
	for _, s := range []*roomstest.Side{alice, bob} {
		turns := s.Turns(room)
		turn := turns[len(turns)-1]
		in := rooms.Say{Room: room, OnceID: turn.OnceID, Answers: turn.Call.ID, Text: "Ready."}
		first, err := s.Domain.Send(t.Context(), in)
		if err != nil || replies[first.Line] {
			t.Fatalf("reply %v: %v", first, err)
		}
		replies[first.Line] = true
		again, err := s.Domain.Send(t.Context(), in)
		if err != nil || first.Line != again.Line {
			t.Fatalf("replayed reply %v: %v", again, err)
		}
	}
	exchange(t, bob, room)
	for _, s := range []*roomstest.Side{alice, bob} {
		if got := s.Lines(room); len(got) != 4 || !replies[got[2].ID] || !replies[got[3].ID] {
			t.Fatalf("replies on %s: %v", s.Name, got)
		}
	}
}

func TestAnAddressSurvivesRenamingAndLongOfflineHistory(t *testing.T) {
	n, alice, bob, room := pair(t)
	alice.Told = nil
	busy := true
	alice.Tell = func(turn rooms.Turn) (string, error) {
		if busy {
			return "", rooms.ErrBusy
		}
		return turn.Session, nil
	}
	say(t, n, bob, bob, room, "@Friday please check")
	s := alice.Store
	me := row(t, alice, room).Me
	raw, _ := json.Marshal(assistantwire.RoomProfile{Name: "Alice", Assistant: "River"})
	if _, err := s.SetProfile(t.Context(), room, me, raw); err != nil {
		t.Fatal(err)
	}
	for range 110 {
		if _, _, err := s.Write(t.Context(), roomstore.Line{ID: roomstest.ID("line_"), Room: room, Side: me, Kind: "said", At: n.Clock.Now(), Body: json.RawMessage(`{"text":"background"}`)}, true); err != nil {
			t.Fatal(err)
		}
	}
	busy = false
	alice.Told = nil
	alice.Domain.Free(row(t, alice, room).Session.SessionID)
	if len(alice.Told) != 1 || alice.Told[0].Call.Text != "@Friday please check" {
		t.Fatalf("queued call: %v", alice.Told)
	}
}

// A direct answer can commit before admission. A member's answer has no
// sequence until the host acknowledges it, including across a lost exchange.
func TestRoomReplyBeforeAdmissionSurvivesReconnect(t *testing.T) {
	n, alice, bob, room := pair(t)
	ctx := t.Context()
	call, err := bob.Domain.Send(ctx, rooms.Say{Room: room, Text: "@Friday check"})
	if err != nil {
		t.Fatal(err)
	}
	exchange(t, bob, room)
	if _, err := alice.Domain.Send(ctx, rooms.Say{Room: room, Answers: call.Line, Text: "ready"}); err != nil {
		t.Fatal(err)
	}
	bob.Tell = func(turn rooms.Turn) (string, error) {
		if !turn.Returned || turn.Call.ID != call.Line {
			t.Fatalf("unexpected turn %+v", turn)
		}
		reply, err := bob.Domain.Send(ctx, rooms.Say{Room: room, OnceID: turn.OnceID, Answers: call.Line, Text: "noted"})
		if err != nil || reply.Seq != 0 {
			t.Fatalf("early reply %+v: %v", reply, err)
		}
		return turn.Session, rooms.ErrBusy // no Admit before restart
	}
	bob.Told = nil
	exchange(t, bob, room)
	if len(bob.Told) != 1 {
		t.Fatal("missing original return")
	}
	bob.Tell, bob.Told = nil, nil
	bob.Start()
	bob.Domain.Tick(ctx)
	exchange(t, bob, room)
	bob.Start()
	n.Sync()
	if len(bob.Told) != 0 {
		t.Fatalf("replayed %d published turns", len(bob.Told))
	}
}
