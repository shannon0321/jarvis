package rooms_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomstest"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// keyOf catches the member's key as it crosses.
func keyOf(t *testing.T, n *roomstest.Net, member *roomstest.Side, room string) string {
	t.Helper()
	var key string
	n.Tamper = func(answer bool, s *assistantwire.RoomSync) {
		if !answer && s.Key != "" {
			key = s.Key
		}
	}
	exchange(t, member, room)
	n.Tamper = nil
	if key == "" {
		t.Fatal("no key crossed")
	}
	return key
}

func text(words string) json.RawMessage {
	raw, _ := json.Marshal(assistantwire.RoomSaidBody{Text: words})
	return raw
}

func frame(room string, lines ...assistantwire.RoomLine) []assistantwire.RoomFrame {
	return []assistantwire.RoomFrame{{ID: room, Lines: lines}}
}

func forged(id, kind, side string, seq int64, body json.RawMessage) assistantwire.RoomLine {
	return assistantwire.RoomLine{ID: id, Kind: kind, Side: side, Seq: seq, At: time.Date(2030, 5, 6, 9, 0, 0, 0, time.UTC), Body: body}
}

// What a member sends is its own, numbered by the host, whatever it says it is.
func TestAForgedMember(t *testing.T) {
	net, alice, bob, room := pair(t)
	a := row(t, alice, room).Me
	key := keyOf(t, net, bob, room)
	b := row(t, bob, room).Me
	call := func(s assistantwire.RoomSync) (int, string) {
		t.Helper()
		raw, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		status, code, _ := alice.Call(room, string(raw))
		return status, code
	}

	// In the host's name, with a number of its own, an event, a long text, a bad id and a frame of another room.
	sync := assistantwire.RoomSync{V: 1, Key: key, Rooms: frame(room,
		forged("line_0000000000000000000000a1", "said", a, 999, text("I speak as Alice")),
		forged("line_0000000000000000000000a2", "event", b, 0, json.RawMessage(`{"what":"stopped"}`)),
		forged("line_0000000000000000000000a3", "said", b, 0, text(strings.Repeat("x", assistantwire.RoomTextMax+1))),
		forged("line_bad", "said", b, 0, text("a bad id")),
		forged("line_0000000000000000000000a4", "Said!", b, 0, text("a bad kind")),
		forged("line_0000000000000000000000a5", "said", b, 0, json.RawMessage(`[1]`)),
		forged("line_0000000000000000000000a6", "poll_v9", b, 0, json.RawMessage(`{"question":"Lunch?","choices":[1,2]}`)),
		forged("line_0000000000000000000000a7", "said", b, 0, json.RawMessage(`{"text":"extra","admin":true}`)),
	)}
	sync.Rooms = append(sync.Rooms, assistantwire.RoomFrame{ID: "room_000000000000000000000fff", Lines: []assistantwire.RoomLine{
		forged("line_0000000000000000000000a8", "said", b, 0, text("elsewhere"))}})
	if status, code := call(sync); status != http.StatusOK {
		t.Fatalf("%d %s", status, code)
	}
	lines := alice.Lines(room)
	var got []string
	for _, l := range lines[1:] {
		got = append(got, fmt.Sprintf("%d %s %s %s", l.Seq, l.Kind, l.Side, l.Body))
	}
	want := []string{
		`2 said ` + b + ` {"text":"I speak as Alice"}`,
		`3 poll_v9 ` + b + ` {"question":"Lunch?","choices":[1,2]}`,
		`4 said ` + b + ` {"text":"extra"}`,
	}
	same(t, got, want...)

	// A wrong key, an old version, a body over the limit: nothing is kept.
	bad := assistantwire.RoomSync{V: 1, Key: strings.Repeat("0", len(key)), Rooms: frame(room,
		forged("line_0000000000000000000000b1", "said", b, 0, text("let me in")))}
	if status, code := call(bad); status != http.StatusForbidden || code != "room_key" {
		t.Fatalf("wrong key: %d %s", status, code)
	}
	bad.Key, bad.V = key, 2
	if status, code := call(bad); status != http.StatusBadRequest || code != "room_invitation" {
		t.Fatalf("another version: %d %s", status, code)
	}
	if status, _, _ := alice.Call(room, `{"v":1,"key":"`+key+`","pad":"`+strings.Repeat("x", 1100<<10)+`"}`); status != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized: %d", status)
	}
	if len(alice.Lines(room)) != 4 {
		t.Fatalf("kept: %+v", alice.Lines(room))
	}
	// Right after a restart, before the host has the key at hand, the store's copy judges it.
	alice.Start()
	bad.V, bad.Key = 1, strings.Repeat("1", len(key))
	if status, code := call(bad); status != http.StatusForbidden || code != "room_key" || len(alice.Lines(room)) != 4 {
		t.Fatalf("a wrong key after a restart: %d %s", status, code)
	}
	// The sync route opens only for the room's own credential.
	if status, code, _ := alice.Route(http.MethodPost, "/api/v1/a2a/rooms/"+room+"/sync", `{"v":1,"key":"`+key+`"}`); status != http.StatusForbidden || code != "room_key" {
		t.Fatalf("without the scope: %d %s", status, code)
	}
}

// What the host sends never changes our own words, and a line in our name that we do not know is dropped.
func TestAForgedHost(t *testing.T) {
	net, alice, bob, room := pair(t)
	b := row(t, bob, room).Me
	bob.Say(room, "My real words.")
	net.Clock.Advance(5 * time.Second)
	bob.Domain.Tick(context.Background())
	net.Tamper = func(answer bool, s *assistantwire.RoomSync) {
		if !answer {
			return
		}
		for i := range s.Rooms {
			for j := range s.Rooms[i].Lines {
				if s.Rooms[i].Lines[j].Side == b {
					s.Rooms[i].Lines[j].Body = text("Words Bob never wrote.")
				}
			}
			s.Rooms[i].Lines = append(s.Rooms[i].Lines,
				forged("line_0000000000000000000000c1", "said", b, 50, text("In Bob's name")),
				forged("line_0000000000000000000000c2", "said", "side_000000000000000000000abc", 51, text("From a stranger")),
				forged("line_0000000000000000000000c3", "said", row(t, alice, room).Me, 0, text("Without a number")))
		}
	}
	exchange(t, bob, room)
	net.Tamper = nil
	same(t, said(t, bob, room), "01 Alice: connected", "02 Bob: My real words.")
	// Alice's words come once: a second time with other words changes nothing.
	alice.Say(room, "Good.")
	net.Advance(5 * time.Second)
	exchange(t, bob, room)
	first := bob.Lines(room)[2]
	net.Tamper = func(answer bool, s *assistantwire.RoomSync) {
		if answer {
			s.Rooms[0].Lines = append(s.Rooms[0].Lines, forged(first.ID, "said", first.Side, first.Seq, text("Changed.")))
		}
	}
	exchange(t, bob, room)
	net.Tamper = nil
	same(t, said(t, bob, room), "01 Alice: connected", "02 Bob: My real words.", "03 Alice: Good.")
}

// An invitation is taken once, by one side, and a second colleague, ourselves, or a connected side is refused.
func TestOneUseOfAnInvitation(t *testing.T) {
	t.Parallel()
	n := roomstest.New(t)
	alice, bob, carol := n.Side("Alice", "Friday"), n.Side("Bob", "Kira"), n.Side("Carol", "Otto")
	refused := func(s *roomstest.Side, invitation, want string) {
		t.Helper()
		status, code, raw := s.Route(http.MethodPost, "/api/v1/rooms/join", assistantwire.RoomInvitationText{Invitation: invitation})
		if code != want || status == http.StatusOK {
			t.Fatalf("%s: %d %s %s, want %s", s.Name, status, code, raw, want)
		}
	}
	room, invitation := alice.Invite()
	refused(alice, invitation, "room_invitation")
	refused(bob, "persona-connect:bm90IGpzb24", "room_invitation")
	refused(bob, "nothing here", "room_invitation")
	bob.Join(invitation)
	refused(carol, invitation, "room_taken")
	// Nor can anybody skip to the second call with a nonce of their own.
	body := `{"v":1,"hello":{"nonce":"` + strings.Repeat("cd", 32) + `","side":"side_000000000000000000000ccc"}}`
	if status, code, _ := alice.Call(room, body); status != http.StatusConflict || code != "room_taken" {
		t.Fatalf("a second call on a used invitation: %d %s", status, code)
	}
	refused(bob, invitation, "room_connected")
	if _, ok := carol.Row(room); ok {
		t.Fatal("Carol keeps a room")
	}
	_, second := alice.Invite()
	refused(bob, second, "room_connected")
	if rows, _, _ := bob.Domain.Rows(context.Background()); len(rows) != 1 {
		t.Fatalf("Bob's rooms: %d", len(rows))
	}
}

// The second call of a handshake must show the nonce committed to, and no line is kept before both owners agreed.
func TestAForgedHandshakeAndAnEarlyLine(t *testing.T) {
	t.Parallel()
	n := roomstest.New(t)
	alice, bob := n.Side("Alice", "Friday"), n.Side("Bob", "Kira")
	room, invitation := alice.Invite()
	n.Tamper = func(answer bool, s *assistantwire.RoomSync) {
		if !answer && s.Hello != nil && s.Hello.Nonce != "" {
			s.Hello.Nonce = strings.Repeat("ab", 32)
		}
	}
	status, code, _ := bob.Route(http.MethodPost, "/api/v1/rooms/join", assistantwire.RoomInvitationText{Invitation: invitation})
	if status == http.StatusOK || code != "room_key" || row(t, alice, room).State != "invited" {
		t.Fatalf("another nonce: %d %s, %s", status, code, row(t, alice, room).State)
	}
	n.Tamper = nil
	bob.Join(invitation)
	alice.Agree(room)
	key := keyOf(t, n, bob, room) // Bob has not agreed
	early := assistantwire.RoomSync{V: 1, Key: key, Rooms: frame(room, forged("line_0000000000000000000000d1", "said", row(t, bob, room).Me, 0, text("early")))}
	raw, err := json.Marshal(early)
	if err != nil {
		t.Fatal(err)
	}
	if status, code, _ := alice.Call(room, string(raw)); status != http.StatusOK {
		t.Fatalf("%d %s", status, code)
	}
	if len(alice.Lines(room)) != 0 {
		t.Fatalf("kept before both agreed: %+v", alice.Lines(room))
	}
}
