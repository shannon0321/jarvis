package rooms

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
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
		for _, m := range addressesIn(text, us, false, people).calls {
			got = append(got, m.Side)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: %v want %v", text, got, want)
		}
	}
	if len(addressesIn("@Blue", us, true, people).calls) != 0 || len(addressesIn("@Blue", third, false, people).calls) != 0 {
		t.Fatal("self or ambiguous call")
	}
}

func TestHumanNameCannotCallAShorterAssistant(t *testing.T) {
	t.Parallel()
	people := []assistantwire.RoomPerson{
		{Side: us, Name: "Alice", Assistant: "Blue"},
		{Side: them, Name: "Blue Sky", Assistant: "Kira"},
	}
	if got := addressesIn("@Blue Sky, hello", us, false, people).calls; len(got) != 0 {
		t.Fatalf("human address called %v", got)
	}
}

func TestMixedHumanAndAssistantNamesUseWordBoundaries(t *testing.T) {
	t.Parallel()
	people := []assistantwire.RoomPerson{{Side: us, Name: "\u5c0f\u7f8e", Assistant: "\u5c0f\u660e"}}
	got := addressesIn("＠\u5c0f\u7f8e @\u5c0f\u660e!", them, false, people)
	if !slices.Equal(got.humans, []string{us}) || !slices.Equal(got.calls, []Mention{{Side: us, Name: people[0].Assistant}}) {
		t.Fatalf("mixed addresses: %+v", got)
	}
	if got := addressesIn("mail@\u5c0f\u7f8e @\u5c0f\u7f8e2", them, false, people); len(got.humans) != 0 {
		t.Fatalf("partial addresses: %+v", got)
	}
}

func TestHumanPickerAddressesResolveOnlyToTheirPeople(t *testing.T) {
	t.Parallel()
	people := []assistantwire.RoomPerson{
		{Side: us, Name: "Blue", Assistant: "Blue"},
		{Side: them, Name: "Blue Sky", Assistant: "Kira"},
		{Side: third, Name: "Blue Sky", Assistant: "Echo"},
		{Side: "gone", Name: "Gone", Assistant: "Otto", Left: true},
	}
	for _, p := range people[:3] {
		insert := humanMention(p, people)
		got := addressesIn(insert+" hello "+insert, us, false, people)
		if !strings.HasPrefix(insert, "@ ") || len(got.calls) != 0 || !slices.Equal(got.humans, []string{p.Side}) {
			t.Errorf("%q for %s: %+v", insert, p.Side, got)
		}
	}
	if humanMention(people[3], people) != "" {
		t.Fatal("a departed member was offered")
	}
	got := addressesIn("@Blue @ Blue @Gone @Otto", us, false, people)
	if !slices.Equal(got.humans, []string{us}) || !slices.Equal(got.calls, []Mention{{Side: us, Name: "Blue"}}) {
		t.Fatalf("namesakes: %+v", got)
	}
}

func TestHumanAddressesStayDistinctFromFollowingWordsAndOtherCalls(t *testing.T) {
	t.Parallel()
	people := []assistantwire.RoomPerson{
		{Side: us, Name: "Will", Assistant: "Will Do"},
		{Side: them, Name: "Bob", Assistant: "Kira"},
		{Side: third, Name: "Carol", Assistant: "Echo"},
	}
	got := addressesIn(humanMention(people[0], people)+" do you agree?", them, false, people)
	if !slices.Equal(got.humans, []string{us}) || len(got.calls) != 0 {
		t.Fatalf("typed words redirected an address: %+v", got)
	}
	got = addressesIn("@Bob @Kira (cc @Echo)", us, false, people)
	if !slices.Equal(got.humans, []string{them}) || !slices.Equal(got.calls, []Mention{{Side: third, Name: "Echo"}}) {
		t.Fatalf("unrecognized qualifier swallowed an address: %+v", got)
	}
	people[2].Name, people[2].Assistant = "Bob", "Kira"
	for _, p := range people[1:] {
		got := addressesIn(humanMention(p, people), us, false, people)
		if !slices.Equal(got.humans, []string{p.Side}) || len(got.calls) != 0 {
			t.Fatalf("identical names on %s: %+v", p.Side, got)
		}
	}
}

func TestLegacyRecoveryNeedsAnOpenPauseAtACompletion(t *testing.T) {
	t.Parallel()
	names, _ := json.Marshal([]assistantwire.RoomPerson{{Side: us, Assistant: "Blue"}})
	stop := roomstore.Line{ID: "stop", Seq: 1, Kind: assistantwire.RoomKindEvent, Body: json.RawMessage(`{"what":"stopped"}`)}
	call := saidLine("call", "room", them, assistantwire.RoomSaidBody{Text: "@Blue check"})
	call.Seq, call.Assistant, call.Names = 2, true, names
	later := call
	later.ID, later.Seq = "later", 3
	person := roomstore.Line{Seq: 3, Kind: assistantwire.RoomKindSaid}
	resume := roomstore.Line{Seq: 3, Kind: assistantwire.RoomKindContinue, Body: json.RawMessage(`{"pause":"stop"}`)}
	result := roomstore.Line{Seq: 4, Kind: assistantwire.RoomKindTask, Side: us, Call: "task-call"}
	reply := saidLine("reply", "room", us, assistantwire.RoomSaidBody{Text: "Done", Answers: call.ID})
	reply.Seq, reply.Assistant = 3, true
	nextTopic := roomstore.Line{Seq: 6, Kind: assistantwire.RoomKindSaid}
	lateResume := resume
	lateResume.Seq = 5
	for _, tc := range []struct {
		name  string
		log   []roomstore.Line
		heard int64
		want  string
	}{
		{"later admission", []roomstore.Line{stop, call, later}, later.Seq, ""},
		{"person resumed", []roomstore.Line{stop, call, person, result}, result.Seq, ""},
		{"person after release", []roomstore.Line{stop, call, result, lateResume, nextTopic}, result.Seq, ""},
		{"continue accepted", []roomstore.Line{stop, call, resume, result}, result.Seq, ""},
		{"check overtook call", []roomstore.Line{stop, call, result}, result.Seq, call.ID},
		{"already answered", []roomstore.Line{stop, call, reply, result}, result.Seq, ""},
		{"reply before admission", []roomstore.Line{call, reply}, 0, ""},
	} {
		turn, heard := classify(tc.log).nextTurn(nil, roomstore.Room{Heard: tc.heard}, us)
		if turn.Call.ID != tc.want || heard != tc.heard {
			t.Errorf("%s: got call %q at cursor %d, want %q at %d", tc.name, turn.Call.ID, heard, tc.want, tc.heard)
		}
	}
}

func TestLegacyRecoveryKeepsTheUnreleasedCalls(t *testing.T) {
	t.Parallel()
	names, _ := json.Marshal([]assistantwire.RoomPerson{{Side: us, Assistant: "Blue"}})
	call := func(seq int64) roomstore.Line {
		l := saidLine(fmt.Sprint(seq), "room", them, assistantwire.RoomSaidBody{Text: "@Blue check"})
		l.Seq, l.Assistant, l.Names = seq, true, names
		return l
	}
	first := roomstore.Line{Seq: 4, ID: "first", Kind: assistantwire.RoomKindEvent, Body: json.RawMessage(`{"what":"stopped"}`)}
	resume := roomstore.Line{Seq: 9, Kind: assistantwire.RoomKindContinue, Body: json.RawMessage(`{"pause":"first"}`)}
	second := roomstore.Line{Seq: 10, ID: "second", Kind: assistantwire.RoomKindEvent, Body: first.Body}
	result := roomstore.Line{Seq: 11, Kind: assistantwire.RoomKindTask, Side: us, Call: "task-call"}
	for name, log := range map[string][]roomstore.Line{
		"partial release": {call(1), call(2), call(3), first, call(5), call(6), call(7), call(8), resume, second, result},
		"no stop event":   {call(1), call(2), call(3), call(8), result},
	} {
		room := roomstore.Room{Heard: result.Seq}
		turn, heard := classify(log).nextTurn(nil, room, us)
		if turn.Call.Seq != 8 || heard != room.Heard {
			t.Errorf("%s: got call %d at %d, want 8 at %d", name, turn.Call.Seq, heard, room.Heard)
		}
		log[slices.IndexFunc(log, func(l roomstore.Line) bool { return l.Seq == 8 })].Collected = true
		if turn, _ := classify(log).nextTurn(nil, room, us); turn.Call.ID != "" {
			t.Errorf("%s: replayed call %d after admission", name, turn.Call.Seq)
		}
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
		l := saidLine(fmt.Sprintf("line_%024x", n), "room", side, assistantwire.RoomSaidBody{Text: text, Answers: answer})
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
		if turn, _ := classify(log).nextTurn(nil, room, side); turn.Call.ID != "" {
			t.Fatal("plain line woke", side)
		}
	}
	first := add(us, "@Friday what time?", "", false)
	second := add(them, "@Friday another request", "", false)
	turn, heard := classify(log).nextTurn(nil, room, us)
	if turn.Call.ID != first || turn.Owner == nil || len(turn.Lines) != 23 {
		t.Fatalf("wrong request or background %+v", turn)
	}
	room.Heard = heard
	turn, room.Heard = classify(log).nextTurn(nil, room, us)
	if turn.Call.ID != second || turn.Owner != nil {
		t.Fatal("queued call lost or trusted")
	}
	at := len(log)
	call := add(us, "@Kira @Echo ready?", first, true)
	add(them, "yes", call, true)
	add(them, "another answer", call, true)
	add(third, "unrelated", "", true)
	now = now.Add(10 * time.Minute)
	if turn, _ := classify(log).nextTurn(nil, room, us); turn.Call.ID != "" {
		t.Fatal("partial answers woke the caller", turn)
	}
	owner := add(us, "@Friday check again", "", false)
	peer := add(third, "@Friday are you there?", "", true)
	turn, room.Heard = classify(log).nextTurn(nil, room, us)
	if turn.Call.ID != owner || turn.Owner == nil {
		t.Fatal("pending answers blocked the owner", turn)
	}
	turn, room.Heard = classify(log).nextTurn(nil, room, us)
	if turn.Call.ID != peer || turn.Owner != nil {
		t.Fatal("pending answers blocked the peer", turn)
	}
	add(third, "no", call, true)
	turn, heard = classify(log).nextTurn(nil, room, us)
	if !turn.Returned || turn.Call.ID != call || heard != room.Heard ||
		len(turn.Lines) != 2 || turn.Lines[0].Text != "yes" || turn.Lines[1].Text != "no" {
		t.Fatal("answers", turn)
	}
	log[at].Collected = true
	if turn, _ := classify(log).nextTurn(nil, room, us); turn.Call.ID != "" {
		t.Fatal("duplicate")
	}
}

func TestTypedCallsSettleWithoutAnotherTurn(t *testing.T) {
	t.Parallel()
	names, _ := json.Marshal([]assistantwire.RoomPerson{{Side: us, Assistant: "Blue", Name: "Alice"}, {Side: them, Assistant: "Green", Name: "Bob"}, {Side: third, Assistant: "Indigo"}})
	var log []roomstore.Line
	add := func(side, text, outcome, answers string) string {
		n := len(log) + 1
		l := saidLine(fmt.Sprintf("line_%024x", n), "room", side, assistantwire.RoomSaidBody{Text: text, Outcome: outcome, Answers: answers})
		l.Assistant, l.Names, l.Seq = true, names, int64(n)
		log = append(log, l)
		return l.ID
	}
	r := roomstore.Room{}
	for i := range 7 {
		want := add(them, fmt.Sprintf("@Blue check %d", i), "message", "")
		turn, heard := classify(log).nextTurn(nil, r, us)
		if turn.Call.ID != want {
			t.Fatalf("call %d: got %s", i, turn.Call.ID)
		}
		r.Heard = heard
		log[len(log)-1].Collected = true
	}
	add(them, "@Alice all clear", "message", "")
	add(them, "@Blue", "conclusion", "")
	if turn, _ := classify(log).nextTurn(nil, r, us); turn.Call.ID != "" {
		t.Errorf("terminal or human mention started %s", turn.Call.ID)
	}
	log = log[:0]
	r.Heard = 0
	call := add(us, "@Green @Indigo review", "message", "")
	add(them, "Received", "conclusion", call)
	add(them, "Second answer", "message", call)
	add(third, "Ready", "conclusion", call)
	if turn, _ := classify(log).nextTurn(nil, r, us); turn.Call.ID != "" {
		t.Errorf("aggregate woke sender on %s", turn.Call.ID)
	}
	if replies := classify(log).answersFor(call); len(replies) != 2 || saidBody(replies[0]).Text != "Received" {
		t.Errorf("lost first answer: %v", replies)
	}
	overlap := add(them, "@Blue check the result", "message", call)
	if turn, _ := classify(log).nextTurn(nil, r, us); turn.Call.ID != overlap || turn.Returned {
		t.Errorf("answer/call delivered %s, returned=%t", turn.Call.ID, turn.Returned)
	}
}

func TestStoppedCheckCannotHoldUnrelatedCalls(t *testing.T) {
	t.Parallel()
	names, _ := json.Marshal([]assistantwire.RoomPerson{{Side: us, Assistant: "Blue"}, {Side: them, Assistant: "Green"}, {Side: third, Assistant: "Indigo"}})
	first := saidLine("initial", "room", them, assistantwire.RoomSaidBody{Text: "@Blue please check", Outcome: "message"})
	first.Seq, first.Names, first.Assistant, first.Stopped, first.Collected = 1, names, true, true, true
	check := roomstore.Line{ID: "check", Kind: assistantwire.RoomKindTask, Seq: 2, Side: us, Call: first.ID, Todo: "local"}
	fresh := saidLine("other", "room", third, assistantwire.RoomSaidBody{Text: "@Blue next"})
	fresh.Seq, fresh.Names = 3, names
	r := roomstore.Room{Heard: 1}
	turn, until := classify([]roomstore.Line{first, check, fresh}).nextTurn(nil, r, us)
	if turn.Call.ID != fresh.ID || until != 1 {
		t.Fatalf("skipped gap: %+v until %d", turn, until)
	}
	first.Stopped = false
	fresh.Collected = true
	turn, until = classify([]roomstore.Line{first, check, fresh}).nextTurn(nil, r, us)
	if turn.Result != "local" || turn.Answers != first.ID || until != 2 {
		t.Fatalf("check lost on resume: %+v", turn)
	}
}

func TestLaterEvidenceAfterCallbackNeedsPrivateReview(t *testing.T) {
	t.Parallel()
	c := conversation{calls: map[string][]Mention{"callback": {{Side: us}}}}
	reply := saidLine("callback", "room", them, assistantwire.RoomSaidBody{Text: "@Blue review", Outcome: "message"})
	reply.Seq = 3
	other := saidLine("answer", "room", third, assistantwire.RoomSaidBody{Text: "Evidence attached", Outcome: "message"})
	other.Seq = 4
	if c.needsReview([]roomstore.Line{reply}, us) || !c.needsReview([]roomstore.Line{other, reply}, us) {
		t.Fatal("callback swallowed later evidence or caused a double wake")
	}
}

func TestEarlierTaskEvidenceIsNotCoveredByAnotherRecipientsCallback(t *testing.T) {
	t.Parallel()
	names, _ := json.Marshal([]assistantwire.RoomPerson{{Side: us, Assistant: "Blue"}, {Side: them, Assistant: "Green"}, {Side: third, Assistant: "Indigo"}})
	call := saidLine("call", "room", us, assistantwire.RoomSaidBody{Text: "@Green @Indigo review", Outcome: "message"})
	call.Names, call.Seq, call.Assistant = names, 1, true
	body, _ := json.Marshal(assistantwire.RoomTaskAction{Op: "update", Answers: call.ID, Text: "Evidence attached"})
	note := roomstore.Line{ID: "update", Kind: assistantwire.RoomKindRoomTask, Seq: 2, Side: them, Assistant: true, Body: body}
	reply := saidLine("callback", "room", third, assistantwire.RoomSaidBody{Text: "@Blue check", Outcome: "message", Answers: call.ID})
	reply.Names, reply.Seq, reply.Assistant = names, 3, true
	c := classify([]roomstore.Line{call, note, reply})
	if !c.needsReview(c.answersFor(call.ID), us) {
		t.Fatal("lost task evidence outside the callback background")
	}
	if turn, _ := c.nextTurn(nil, roomstore.Room{}, us); turn.Call.ID != reply.ID || turn.Returned {
		t.Fatal("expected only the explicit public callback")
	}
}
