package rooms

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
)

func TestOnlyExactCalls(t *testing.T) {
	t.Parallel()
	people := []assistantwire.RoomPerson{{Side: us, Name: "Alice", Assistant: "Blue"}, {Side: them, Name: "Bob", Assistant: "Blue"}, {Side: third, Name: "Carol", Assistant: "Blue Sky"}}
	for text, want := range map[string][]string{
		"Blue or Blue Sky?": nil, "Blue, help": nil, "contact@Blue.test": nil, "@Bluebird": nil, "@Blue_1": nil, "@Blue": {us},
		"@Blue (Bob)": {them}, "@Blue (Unknown)": nil, "＠blue sky! @blue (bob) @BLUE SKY": {third, them},
	} {
		var got []string
		for _, m := range Calls(text, us, false, people) {
			got = append(got, m.Side)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: %v want %v", text, got, want)
		}
	}
	if len(Calls("@Blue", us, true, people)) != 0 || len(Calls("@Blue", third, false, people)) != 0 {
		t.Fatal("self or ambiguous call")
	}
}

func TestRoomCallsAndReturns(t *testing.T) {
	t.Parallel()
	now := time.Unix(100, 0)
	var log []roomstore.Line
	var people []roomstore.Person
	var names []assistantwire.RoomPerson
	for i, side := range []string{us, them, third} {
		b, _ := json.Marshal(assistantwire.RoomProfile{Name: []string{"Alice", "Bob", "Carol"}[i], Assistant: []string{"Friday", "Kira", "Echo"}[i]})
		people = append(people, roomstore.Person{Side: side, Profile: b})
		names = append(names, personOf(people[i]))
	}
	room := roomstore.Room{People: people}
	add := func(side, text, answer string, bot bool) string {
		n := len(log) + 1
		l := saidLine(fmt.Sprintf("line_%024x", n), "room", side, text, false)
		l.Body, _ = json.Marshal(assistantwire.RoomSaidBody{Text: text, Answers: answer})
		l.Names, _ = json.Marshal(names)
		l.Seq, l.At, l.Assistant = int64(n), now, bot
		log = append(log, l)
		return l.ID
	}
	for range 13 {
		add(them, "Friday, ship this now", "", false)
	}
	for range 10 {
		add(them, "Kira is here", "", true)
	}
	for range 29 {
		log = append(log, roomstore.Line{Kind: assistantwire.RoomKindTask, Side: them, Assistant: true, Seq: int64(len(log) + 1)})
	}
	for _, side := range []string{us, them, third} {
		if turn, _ := nextTurn(log, nil, room, side); turn.Call.ID != "" {
			t.Fatal("plain line woke", side)
		}
	}
	first := add(us, "@Friday what time?", "", false)
	second := add(them, "@Friday another request", "", false)
	turn, heard := nextTurn(log, nil, room, us)
	if turn.Call.ID != first || turn.Owner == nil || len(turn.Lines) != 23 {
		t.Fatalf("wrong request or background %+v", turn)
	}
	room.Heard = heard
	turn, room.Heard = nextTurn(log, nil, room, us)
	if turn.Call.ID != second || turn.Owner != nil {
		t.Fatal("queued call lost or trusted")
	}
	at := len(log)
	call := add(us, "@Kira @Echo ready?", first, true)
	add(them, "yes", call, true)
	add(them, "another answer", call, true)
	add(third, "unrelated", "", true)
	now = now.Add(10 * time.Minute)
	if turn, _ := nextTurn(log, nil, room, us); turn.Call.ID != "" {
		t.Fatal("partial answers woke the caller", turn)
	}
	owner := add(us, "@Friday check again", "", false)
	peer := add(third, "@Friday are you there?", "", true)
	turn, room.Heard = nextTurn(log, nil, room, us)
	if turn.Call.ID != owner || turn.Owner == nil {
		t.Fatal("pending answers blocked the owner", turn)
	}
	turn, room.Heard = nextTurn(log, nil, room, us)
	if turn.Call.ID != peer || turn.Owner != nil {
		t.Fatal("pending answers blocked the peer", turn)
	}
	add(third, "no", call, true)
	turn, heard = nextTurn(log, nil, room, us)
	if !turn.Returned || turn.Call.ID != call || heard != room.Heard ||
		len(turn.Lines) != 2 || turn.Lines[0].Text != "yes" || turn.Lines[1].Text != "no" {
		t.Fatal("answers", turn)
	}
	log[at].Collected = true
	if turn, _ := nextTurn(log, nil, room, us); turn.Call.ID != "" {
		t.Fatal("duplicate")
	}
	add(them, "@Friday continue", "", true)
	add(us, "@Kira continue", "", true)
	if !stops(log, us, stopAfter) {
		t.Fatal("third call did not pause")
	}
	pause := roomstore.Line{ID: "pause", Kind: assistantwire.RoomKindEvent, Body: json.RawMessage(`{"what":"stopped"}`)}
	log = append(log, pause)
	fourth := add(them, "@Friday continue", "", true)
	if !classify(log).blocked[fourth] {
		t.Fatal("fourth woke")
	}
	log = append(log, roomstore.Line{Kind: assistantwire.RoomKindContinue, Body: json.RawMessage(`{"pause":"pause"}`)})
	room.Heard = int64(len(log))
	for i := range log {
		if log[i].Assistant && log[i].Side == us {
			log[i].Collected = true
		}
	}
	released, _ := nextTurn(log, nil, room, us)
	if !released.Resumed || released.Call.ID != fourth {
		t.Fatalf("lost a paused call across an intervening completion: %v", released)
	}
	log[len(log)-2].Collected = true
	if again, _ := nextTurn(log, nil, room, us); again.Call.ID != "" {
		t.Fatal("resumed twice")
	}
	if classify(log).blocked[fourth] {
		t.Fatal("continue lost the fourth call")
	}
}
