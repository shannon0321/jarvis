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

// marker marks every word that must stay on its own side.
const marker = "zzmarkzz"

// A card changes in place: a new line with the same card only when its title or state differ, and gone takes it away.
func TestCards(t *testing.T) {
	n, alice, bob, room := pair(t)
	card := func(title, state string) {
		t.Helper()
		if err := alice.Domain.Task(context.Background(), rooms.Card{Room: room, Todo: "todo_1", Title: title, State: state}); err != nil {
			t.Fatal(err)
		}
		exchange(t, bob, room)
	}
	cards := func(s *roomstest.Side) []rooms.LineOf {
		t.Helper()
		page, err := s.Domain.Read(context.Background(), room, 0)
		if err != nil {
			t.Fatal(err)
		}
		return page.Cards
	}
	bob.Told = nil
	card("Check the rollout", "working")
	card("Check the rollout", "working")
	card("Check the rollout order", "working")
	if got := cards(bob); len(got) != 1 || got[0].Title != "Check the rollout order" || got[0].Name != "Friday" || got[0].Mine {
		t.Fatalf("cards: %+v", got)
	}
	card("Check the rollout order", "done")
	lines := bob.Lines(room)
	if len(lines) != 4 || lines[1].Kind != "task" || lines[1].TodoID != "" {
		t.Fatalf("lines: %+v", lines)
	}
	var first, last assistantwire.RoomTaskBody
	_ = json.Unmarshal(lines[1].Body, &first)
	_ = json.Unmarshal(lines[3].Body, &last)
	if first.Card == "" || first.Card != last.Card || last.State != "done" {
		t.Fatalf("one card: %+v %+v", first, last)
	}
	if mine := alice.Lines(room)[1]; mine.TodoID != "todo_1" {
		t.Fatalf("my own card names my to-do: %+v", mine)
	}
	card("Check the rollout order", "gone")
	card("Check the rollout order", "gone")
	if got := cards(bob); len(got) != 0 || len(bob.Lines(room)) != 5 {
		t.Fatalf("gone: %+v, %d lines", got, len(bob.Lines(room)))
	}
	if len(bob.Told) != 0 {
		t.Fatalf("a card woke an assistant: %+v", bob.Told)
	}
	// A to-do that never had a card gets none that is gone, and a title with a path never leaves.
	if err := alice.Domain.Task(context.Background(), rooms.Card{Room: room, Todo: "todo_2", State: "gone"}); err != nil {
		t.Fatal(err)
	}
	err := alice.Domain.Task(context.Background(), rooms.Card{Room: room, Todo: "todo_3", Title: "Read /home/alice/.ssh/id_rsa", State: "working"})
	if rooms.CodeOf(err) != "room_line_secret" || len(alice.Lines(room)) != 5 {
		t.Fatalf("a path on a card: %v", err)
	}
	_ = n
}

// A secret never leaves, whoever wrote it, and the owner cannot send it after all.
func TestRedLine(t *testing.T) {
	n, alice, bob, room := pair(t)
	secret := "the key is sk-proj-abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKLMNOP"
	line := alice.Say(room, secret)
	if got := alice.Lines(room)[1]; got.Held != "secret" || got.LeavesAt != nil {
		t.Fatalf("not held: %+v", got)
	}
	n.Advance(time.Minute)
	exchange(t, bob, room)
	status, code, _ := alice.Route(http.MethodPost, "/api/v1/rooms/"+room+"/lines/"+line, assistantwire.RoomLineDo{Do: "send"})
	if status != http.StatusConflict || code != "room_line_secret" {
		t.Fatalf("sent anyway: %d %s", status, code)
	}
	if _, err := alice.Domain.Send(context.Background(), rooms.Say{Room: room, Text: secret}); rooms.CodeOf(err) != "room_line_secret" {
		t.Fatalf("the assistant's: %v", err)
	}
	if _, err := bob.Domain.Send(context.Background(), rooms.Say{Room: room, Text: secret, OnceID: "reply"}); rooms.CodeOf(err) != assistantwire.CodeRoomLineSecret {
		t.Fatalf("public reply: %v", err)
	}
	for _, message := range n.Wire {
		if strings.Contains(message, "sk-proj") {
			t.Fatalf("it crossed: %s", message)
		}
	}
	// Taking it back removes it.
	alice.Route(http.MethodPost, "/api/v1/rooms/"+room+"/lines/"+line, assistantwire.RoomLineDo{Do: "take_back"})
	if len(alice.Lines(room)) != 1 {
		t.Fatalf("lines: %+v", alice.Lines(room))
	}
}

// judge is a look that answers by the words: "private" or "for you".
func judge(seen *[]rooms.Draft) func(*rooms.Dependencies) {
	return func(d *rooms.Dependencies) {
		d.Judge = func(_ context.Context, draft rooms.Draft) rooms.Slip {
			*seen = append(*seen, draft)
			switch {
			case strings.Contains(draft.Text, "private"):
				return rooms.Private
			case strings.Contains(draft.Text, "for you"):
				return rooms.ForAssistant
			}
			return rooms.Fine
		}
	}
}

// The look keeps a line back; the owner lets it go after all or takes it back. A taken back line never crosses.
func TestTheLook(t *testing.T) {
	t.Parallel()
	n := roomstest.New(t)
	alice, bob := n.Side("Alice", "Friday"), n.Side("Bob", "Kira")
	var seen []rooms.Draft
	alice.Configure = judge(&seen)
	alice.Start()
	room := n.Connect(alice, bob)
	say(t, n, alice, bob, room, "Morning.")
	kept := alice.Say(room, "Friday, for you: check the order "+marker)
	mine := alice.Say(room, "a private "+marker+" thought")
	back := alice.Say(room, "Oops "+marker)
	draft := seen[len(seen)-3]
	if draft.Text == "" || len(draft.Before) != 1 || draft.Before[0].Text != "Morning." || draft.Room.Others[0].Name != "Bob" { // not the event
		t.Fatalf("draft: %+v", draft)
	}
	if status, _, _ := alice.Route(http.MethodPost, "/api/v1/rooms/"+room+"/lines/"+back, assistantwire.RoomLineDo{Do: "take_back"}); status != http.StatusOK {
		t.Fatal(status)
	}
	n.Advance(time.Minute)
	exchange(t, bob, room)
	held := map[string]string{}
	for _, l := range alice.Lines(room) {
		held[l.ID] = l.Held
	}
	if held[kept] != "for_assistant" || held[mine] != "private" || len(alice.Lines(room)) != 4 {
		t.Fatalf("held: %v", held)
	}
	for _, message := range n.Wire {
		if strings.Contains(message, marker) {
			t.Fatalf("it crossed: %s", message)
		}
	}
	if n := alice.Domain.Looked(room); n != 0 {
		t.Fatalf("%d lines are still noted as looked at", n)
	}
	// Letting one go after all.
	if status, code, _ := alice.Route(http.MethodPost, "/api/v1/rooms/"+room+"/lines/"+mine, assistantwire.RoomLineDo{Do: "send"}); status != http.StatusOK {
		t.Fatal(status, code)
	}
	exchange(t, bob, room)
	if got := said(t, bob, room); len(got) != 3 || !strings.Contains(got[2], "private "+marker+" thought") {
		t.Fatalf("after sending: %v", got)
	}
}

func TestOnlyRepliesToAssistantsSkipTheLook(t *testing.T) {
	n, alice, bob, room := pair(t)
	var judged []string
	alice.Configure = func(d *rooms.Dependencies) {
		d.Judge = func(_ context.Context, draft rooms.Draft) rooms.Slip {
			judged = append(judged, draft.Text)
			return rooms.ForAssistant
		}
	}
	alice.Start()
	human := say(t, n, bob, bob, room, "The report is ready.")
	assistant, err := bob.Domain.Send(t.Context(), rooms.Say{Room: room, Text: "The export is ready."})
	if err != nil {
		t.Fatal(err)
	}
	n.Sync()
	alice.Told, bob.Told = nil, nil

	reply := postReply(t, alice, room, assistant.Line, "Check the export")
	held := postReply(t, alice, room, human, "Check the report")
	n.Advance(5 * time.Second)
	n.Sync()
	if !slices.Equal(judged, []string{"Check the report"}) {
		t.Errorf("judged %q, want only the reply to the person", judged)
	}
	if line, ok, err := alice.Store.Line(t.Context(), held); err != nil || !ok || line.Held != assistantwire.RoomHeldForAssistant || line.Seq != 0 {
		t.Errorf("reply to the person: held=%q seq=%d err=%v", line.Held, line.Seq, err)
	}
	if turns := bob.Turns(room); len(turns) != 1 || turns[0].Call.ID != reply || turns[0].Call.Seq == 0 ||
		turns[0].Quote == nil || turns[0].Quote.ID != assistant.Line || len(alice.Turns(room)) != 0 {
		t.Errorf("want one numbered follow-up for the quoted assistant, got %+v", turns)
	}
}

// A line the member released may have reached the host when the owner takes it back: then the host's number brings it
// back, so that both sides read the same.
func TestTakeBackAfterItMayHaveArrived(t *testing.T) {
	n, alice, bob, room := pair(t)
	back := bob.Say(room, "Wait, not that.")
	n.Advance(5 * time.Second)
	lost := true
	n.Lose = func() (bool, bool) { return false, lost }
	if _, err := bob.Exchange(room); err == nil {
		t.Fatal("the answer arrived")
	}
	lost = false
	if status, code, _ := bob.Route(http.MethodPost, "/api/v1/rooms/"+room+"/lines/"+back, assistantwire.RoomLineDo{Do: "take_back"}); status != http.StatusOK {
		t.Fatal(status, code)
	}
	if len(bob.Lines(room)) != 1 {
		t.Fatalf("still shown: %+v", bob.Lines(room))
	}
	exchange(t, bob, room)
	want := []string{"01 Alice: connected", "02 Bob: Wait, not that."}
	same(t, said(t, alice, room), want...)
	same(t, said(t, bob, room), want...)
	// One that never left stays gone.
	never := bob.Say(room, "Nor this.")
	n.Advance(5 * time.Second)
	bob.Route(http.MethodPost, "/api/v1/rooms/"+room+"/lines/"+never, assistantwire.RoomLineDo{Do: "take_back"})
	exchange(t, bob, room)
	same(t, said(t, alice, room), want...)
	same(t, said(t, bob, room), want...)
	if status, code, _ := bob.Route(http.MethodPost, "/api/v1/rooms/"+room+"/lines/"+back, assistantwire.RoomLineDo{Do: "take_back"}); status != http.StatusConflict || code != "room_line_sent" {
		t.Fatalf("taking back a numbered line: %d %s", status, code)
	}
}

// Everything that crosses in a working day holds no to-do id, private title, computer, session id, private word, held
// line or counter of what was read.
func TestNothingPrivateCrosses(t *testing.T) {
	t.Parallel()
	n := roomstest.New(t)
	alice, bob := n.Side("Alice", "Friday"), n.Side("Bob", "Kira")
	var seen []rooms.Draft
	for _, s := range []*roomstest.Side{alice, bob} {
		s.Configure = func(d *rooms.Dependencies) {
			judge(&seen)(d)
			d.Where = func(context.Context, string) string { return "computer-" + marker }
		}
		s.Tell = func(rooms.Turn) (string, error) { return "session-" + marker + "-" + s.Name, nil }
		s.Start()
	}
	room := n.Connect(alice, bob)
	ctx := context.Background()
	for _, s := range []*roomstest.Side{alice, bob} {
		if _, err := s.Domain.Send(ctx, rooms.Say{Room: room, Text: "I am checking the rollout."}); err != nil {
			t.Fatal(err)
		}
		if err := s.Domain.Task(ctx, rooms.Card{Room: room, Todo: "todo_" + marker, Title: "Check the rollout", State: "working"}); err != nil {
			t.Fatal(err)
		}
		s.Domain.Doing("session-"+marker+"-"+s.Name, "checking")
		exchange(t, bob, room)
		kept := s.Say(room, "a private "+marker+" word")
		s.Say(room, "for you only "+marker)
		s.Say(room, "my token is ghp_abcdefghijklmnopqrstuvwxyz0123456789 "+marker)
		n.Advance(time.Minute)
		seq := int64(3)
		muted := true
		s.Route(http.MethodPatch, "/api/v1/rooms/"+room, assistantwire.RoomPatch{Seen: &seq, Muted: &muted})
		s.Route(http.MethodPost, "/api/v1/rooms/"+room+"/lines/"+kept, assistantwire.RoomLineDo{Do: "take_back"})
		exchange(t, bob, room)
		s.Domain.Free("session-" + marker + "-" + s.Name)
		exchange(t, bob, room)
	}
	if len(n.Wire) < 10 || len(seen) == 0 {
		t.Fatalf("nothing happened: %d messages", len(n.Wire))
	}
	all := strings.Join(n.Wire, "\n")
	for _, word := range []string{marker, "todo_", "todo_id", `"held"`, "session", "computer", "seen", "unread", "muted", "heard", `"rev"`, "ghp_"} {
		if i := strings.Index(all, word); i >= 0 {
			t.Errorf("%q crossed: …%s…", word, all[max(0, i-100):min(len(all), i+100)])
		}
	}
	if !slices.ContainsFunc(n.Wire, func(m string) bool { return strings.Contains(m, "checking") }) {
		t.Error("what an assistant is at never crossed")
	}
}
