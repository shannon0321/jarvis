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

const third = "side_cccccccccccccccccccccccc"

// groupTalk builds a group's lines from letters, numbered by their place. Ours: "a" our owner, "A" our assistant, "Q" a
// question of ours to them, "y" our answer. Theirs: "b" a person, "B" an assistant, "n" a person naming our owner,
// "N" an assistant naming ours, "q" a question that asks us, "p" one that asks only the third side. "x" closes the
// newest question before it, "l" says that side left, "t" is a card of theirs that names us, "s" says stopped.
func groupTalk(letters string) (out []roomstore.Line) {
	asked := ""
	for i, w := range letters {
		l := roomstore.Line{ID: fmt.Sprintf("%c_%d", w, i), Seq: int64(i + 1), Side: them, Kind: assistantwire.RoomKindSaid}
		text := func(s string) { l.Body, _ = json.Marshal(assistantwire.RoomSaidBody{Text: s}) }
		ask := func(people ...string) {
			l.Kind, l.Assistant, asked = assistantwire.RoomKindAsk, true, l.ID
			l.Body, _ = json.Marshal(assistantwire.RoomAskBody{Question: "Ready?", People: people, Until: time.Now()})
		}
		switch w {
		case 'a':
			l.Side = us
			text("hi")
		case 'A':
			l.Side, l.Assistant = us, true
			text("hi Uma")
		case 'Q':
			l.Side = us
			ask(them, third)
		case 'y':
			l.Kind, l.Side, l.Assistant = assistantwire.RoomKindAnswer, us, true
			l.Body, _ = json.Marshal(assistantwire.RoomAnswerBody{Ask: asked, Yes: true})
		case 'b':
			text("hi all")
		case 'B':
			l.Assistant = true
			text("hi all")
		case 'n':
			text("Uma, look")
		case 'N':
			l.Assistant = true
			text("for Otto: look")
		case 'q':
			ask(us, third)
		case 'p':
			ask(third)
		case 'x':
			l.Kind = assistantwire.RoomKindEvent
			l.Body, _ = json.Marshal(assistantwire.RoomEventBody{What: assistantwire.RoomAskClosed, Ask: asked})
		case 'l':
			l.Kind = assistantwire.RoomKindEvent
			l.Body, _ = json.Marshal(assistantwire.RoomEventBody{What: assistantwire.RoomLeft, Side: us})
		case 't':
			l.Kind, l.Assistant = assistantwire.RoomKindTask, true
			l.Body, _ = json.Marshal(assistantwire.RoomTaskBody{Card: "c", Title: "Uma and Otto", State: "done"})
		case 's':
			l.Kind = assistantwire.RoomKindEvent
			l.Body, _ = json.Marshal(assistantwire.RoomEventBody{What: assistantwire.RoomStopped})
		}
		out = append(out, l)
	}
	return out
}

func sidesOf(sides ...string) (out []roomstore.Person) {
	for _, s := range sides {
		out = append(out, roomstore.Person{Side: s})
	}
	return out
}

func TestWhoWakesInAGroup(t *testing.T) {
	me := assistantwire.RoomPerson{Side: us, Name: "Uma", Assistant: "Otto"}
	twelve := "BBBBBBBBBBBB"
	for _, c := range []struct {
		talk  string
		heard int
		want  bool
	}{
		// Our owner's line, and nothing else of ours.
		{"a", 0, true},
		{"A", 0, false},
		{"Q", 0, false},
		// Somebody else's, only when it names us.
		{"b", 0, false},
		{"B", 0, false},
		{"n", 0, true},
		{"N", 0, true},
		{"t", 0, false}, // a card wakes nobody
		{"qy", 1, false},
		// A question that waits for our answer.
		{"q", 0, true},
		{"p", 0, false},
		{"qx", 0, false}, // over: it waits for nobody
		{"qyx", 1, false},
		// The end of one ours asked.
		{"Qx", 1, true},
		{"qx", 1, false},
		// What was read before wakes nobody again.
		{"n", 1, false},
		{"Qx", 2, false},
		// From the twelfth assistant line since a person's, theirs wake nobody; the eleventh still does.
		{twelve[:10] + "N", 10, true},
		{twelve[:10] + "q", 10, true},
		{twelve[:11] + "N", 11, false},
		{twelve[:11] + "q", 11, false},
		{twelve + "N", 12, false},
		{twelve + "q", 12, false},
		// A person's line starts anew.
		{twelve + "bN", 13, true},
		{twelve + "a" + "N", 13, true},
		// The question of the silenced ones wakes once a person writes, the named line does not.
		{twelve[:11] + "qb", 11, true},
		{twelve[:11] + "Nb", 11, false},
		{twelve + "qb", 12, true},
		{twelve + "Nb", 12, false},
		{twelve + "Nn", 13, true}, // the person's line names us itself
		{twelve + "qxb", 12, false},
		{twelve + "Qx", 13, true}, // the end of ours wakes whatever was written
	} {
		lines := groupTalk(c.talk)
		qs := questions(lines, sidesOf(us, them, third))
		if got := wakes(lines, qs, me, true, int64(c.heard)); got != c.want {
			t.Errorf("wakes(%q after %d) = %v", c.talk, c.heard, got)
		}
	}
	// In a chat of two, as before, plus the questions.
	for _, c := range []struct {
		talk  string
		heard int
		want  bool
	}{
		{"b", 0, true},
		{"B", 0, true},
		{"q", 0, true},
		{"Qx", 1, true},
		{"AAAAAAq", 6, false}, // six of ours since a person: theirs are silent, a question too
		{"AAAAAAqb", 6, true},
		{"AAAAAAqx", 6, false},
		{"AAAAAA" + "Qx", 7, true},
	} {
		lines := groupTalk(c.talk)
		qs := questions(lines, sidesOf(us, them))
		if got := wakes(lines, qs, me, false, int64(c.heard)); got != c.want {
			t.Errorf("chat of two: wakes(%q after %d) = %v", c.talk, c.heard, got)
		}
	}
}

func TestWhenAGroupsAssistantsStop(t *testing.T) {
	for _, c := range []struct {
		talk string
		want bool
	}{
		{"bBBBBBBBBBBB", false},
		{"bBBBBBBBBBBBA", true}, // everybody's lines count
		{"bBBBBBBBBBBBq", true}, // questions too
		{"bBBBBBBBBBBBy", false},
		{"bBBBBBBBBBBBAs", false}, // said once
		{"bBBBBBBBBBBBAsb", false},
		{"bBBBBBBBBBBBAsbBBBBBBBBBBBB", true},
	} {
		if got := stops(groupTalk(c.talk), "", groupStopAfter); got != c.want {
			t.Errorf("stops(%q) = %v", c.talk, got)
		}
	}
}

// The state of a question: the newest answer of each side asked counts until the host closes it, who left before that is
// asked no more, and who leaves afterwards changes nothing.
func TestTheStateOfAQuestion(t *testing.T) {
	answer := func(i int, ask, side string, yes bool) roomstore.Line {
		body, _ := json.Marshal(assistantwire.RoomAnswerBody{Ask: ask, Yes: yes})
		return roomstore.Line{ID: fmt.Sprintf("y_%d", i), Seq: int64(i), Side: side, Kind: assistantwire.RoomKindAnswer, Body: body}
	}
	event := func(i int, what, ask, side string) roomstore.Line {
		body, _ := json.Marshal(assistantwire.RoomEventBody{What: what, Ask: ask, Side: side})
		return roomstore.Line{ID: fmt.Sprintf("e_%d", i), Seq: int64(i), Side: us, Kind: assistantwire.RoomKindEvent, Body: body}
	}
	ask := func(ifYes string, people ...string) roomstore.Line {
		body, _ := json.Marshal(assistantwire.RoomAskBody{Question: "Ready?", IfYes: ifYes, People: people, Until: time.Now()})
		return roomstore.Line{ID: "q", Seq: 1, Side: us, Assistant: true, Kind: assistantwire.RoomKindAsk, Body: body}
	}
	closed := func(i int) roomstore.Line { return event(i, assistantwire.RoomAskClosed, "q", "") }
	left := func(i int, side string) roomstore.Line { return event(i, assistantwire.RoomLeft, "", side) }
	const fourth = "side_dddddddddddddddddddddddd"
	people := sidesOf(us, them, third, fourth)
	for name, c := range map[string]struct {
		lines []roomstore.Line
		want  string // missing / yes / no / over / agreed
	}{
		"open":                 {[]roomstore.Line{ask("go", them, third)}, "b,c///false/false"},
		"all yes":              {[]roomstore.Line{ask("go", them, third), answer(2, "q", them, true), answer(3, "q", third, true), closed(4)}, "/b,c//true/true"},
		"the newest counts":    {[]roomstore.Line{ask("go", them), answer(2, "q", them, false), answer(3, "q", them, true), closed(4)}, "/b//true/true"},
		"one said no":          {[]roomstore.Line{ask("go", them, third), answer(2, "q", them, true), answer(3, "q", third, false), closed(4)}, "/b/c/true/false"},
		"one is missing":       {[]roomstore.Line{ask("go", them, third), answer(2, "q", them, true), closed(3)}, "c/b//true/false"},
		"nothing to agree":     {[]roomstore.Line{ask("", them), answer(2, "q", them, true), closed(3)}, "/b//true/false"},
		"after the end":        {[]roomstore.Line{ask("go", them), closed(2), answer(3, "q", them, true)}, "b///true/false"},
		"not asked":            {[]roomstore.Line{ask("go", them), answer(2, "q", third, false), answer(3, "q", them, true), closed(4)}, "/b//true/true"},
		"the asker's own":      {[]roomstore.Line{ask("go", us, them), answer(2, "q", us, false)}, "b///false/false"},
		"no such question":     {[]roomstore.Line{ask("go", them), answer(2, "other", them, true)}, "b///false/false"},
		"left before":          {[]roomstore.Line{ask("go", them, third), answer(2, "q", them, true), left(3, third), closed(4)}, "/b//true/true"},
		"left, then asked":     {[]roomstore.Line{left(1, third), ask("go", them, third), answer(2, "q", them, true), closed(3)}, "/b//true/true"},
		"left after the end":   {[]roomstore.Line{ask("go", them, third), answer(2, "q", them, true), closed(3), left(4, third)}, "c/b//true/false"},
		"everybody asked left": {[]roomstore.Line{ask("go", them), left(2, them), closed(3)}, "///true/false"},
		"waiting our number":   {[]roomstore.Line{ask("go", them), {ID: "y", Side: them, Kind: assistantwire.RoomKindAnswer, Body: answer(0, "q", them, true).Body}}, "/b//false/false"},
		"waiting after the end": {[]roomstore.Line{ask("go", them), closed(2),
			{ID: "y", Side: them, Kind: assistantwire.RoomKindAnswer, Body: answer(0, "q", them, true).Body}}, "b///true/false"},
		"a side nobody knows": {[]roomstore.Line{ask("go", them, "side_eeeeeeeeeeeeeeeeeeeeeeee"), answer(2, "q", them, true), closed(3)}, "/b//true/true"},
	} {
		qs := questions(c.lines, people)
		if len(qs) != 1 {
			t.Fatalf("%s: %d questions", name, len(qs))
		}
		q := qs[0]
		letter := func(sides []string) string {
			out := ""
			for i, s := range sides {
				if i > 0 {
					out += ","
				}
				out += s[5:6]
			}
			return out
		}
		var yes, no []string
		for _, side := range q.asked {
			if l, ok := q.answers[side]; ok {
				if answerBody(l).Yes {
					yes = append(yes, side)
				} else {
					no = append(no, side)
				}
			}
		}
		got := fmt.Sprintf("%s/%s/%s/%v/%v", letter(q.missing()), letter(yes), letter(no), q.closed != nil, q.agreed())
		if got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}

// The agreed strip: the latest agreed question with the cards that came of it, while one is open or for a day.
func TestWhatWasAgreedLast(t *testing.T) {
	now := time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)
	agreed := func(id string, seq, closedSeq int64, at time.Time) *question {
		body, _ := json.Marshal(assistantwire.RoomAnswerBody{Yes: true})
		return &question{line: roomstore.Line{ID: id, Seq: seq}, body: assistantwire.RoomAskBody{IfYes: "go " + id}, asked: []string{them},
			answers: map[string]roomstore.Line{them: {Body: body}}, closed: &roomstore.Line{Seq: closedSeq, At: at}}
	}
	card := func(seq int64, side, name, state string) roomstore.Line {
		body, _ := json.Marshal(assistantwire.RoomTaskBody{Card: name, Title: name, State: state})
		return roomstore.Line{Seq: seq, Side: side, Kind: assistantwire.RoomKindTask, Body: body}
	}
	refused := agreed("no", 20, 21, now)
	refused.body.IfYes = ""
	qs := []*question{agreed("old", 1, 2, now.Add(-72*time.Hour)), agreed("new", 10, 12, now.Add(-time.Hour)), refused}
	tasks := []roomstore.Line{
		card(3, us, "before and done", "done"),
		card(4, them, "before and open", "waiting"),
		card(11, them, "after and done", "working"),
		card(13, them, "after and done", "done"),
		card(14, us, "after and gone", "working"),
		card(15, us, "after and gone", "gone"),
		card(16, us, "after and open", "working"),
		card(0, us, "not sent yet", "working"),
	}
	got := top(qs, tasks, now)
	var titles []string
	for _, c := range got.Cards {
		titles = append(titles, c.Title)
	}
	if got.Ask != "new" || got.Text != "go new" || got.Done != 1 || got.All != 4 ||
		!slices.Equal(titles, []string{"before and open", "after and open", "not sent yet"}) {
		t.Fatalf("%+v %v", got, titles)
	}
	done := []roomstore.Line{card(11, them, "a", "done")}
	if got := top(qs, done, now); got == nil || got.All != 1 || got.Done != 1 {
		t.Fatalf("agreed an hour ago: %+v", got)
	}
	if got := top(qs, done, now.Add(23*time.Hour)); got != nil {
		t.Fatalf("agreed a day ago with nothing open: %+v", got)
	}
	if got := top(qs, tasks, now.Add(48*time.Hour)); got == nil {
		t.Fatal("cards are still open")
	}
	if got := top([]*question{refused}, tasks, now); got != nil {
		t.Fatalf("nothing agreed: %+v", got)
	}
}
