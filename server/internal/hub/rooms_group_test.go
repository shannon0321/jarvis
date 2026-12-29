package hub

// A group of installations on the evening of the shared chat's design: Alice starts it with colleagues Alice is connected
// with, some of those chats of two opened by their invitation, so that the group's host calls on links and answers on
// them. The evening is three tests that the gate runs side by side: what needs five installations in two of them, and
// who wakes and when the assistants stop in a group of three, as neither depends on how many there are. Each scene says
// what it proves; the rules themselves are the rooms' tables. The harness keeps everything that crossed and looks for
// anything private at the end.

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

func TestFiveInstallationsAskAndAgree(t *testing.T) {
	t.Parallel()
	e := newEvening(t, 4)
	n, alice, bob, carol, dan, eve := e.n, e.alice, e.bob, e.carol, e.dan, e.eve
	eveRoom := newRoomID("room_")
	alice.older.Store(eveRoom, true) // Eve's Persona is older and knows no groups yet
	e.credentials = append(e.credentials, n.connectAs(alice, eve, eveRoom))

	// Scene: somebody whose Persona knows no groups cannot be added, and can once it does.
	room := newRoomID("room_")
	start := assistantwire.RoomGroupCreate{ID: room, Name: "Release week", People: e.colleagues()}
	if _, code, _ := alice.ask(http.MethodPost, "/api/v1/rooms/groups", start); code != assistantwire.CodeRoomPeople {
		t.Fatalf("a group with an older side: %q", code)
	}
	alice.older.Delete(eveRoom)
	n.until("Alice sees that Eve's side knows groups now", func() bool { row, _ := alice.row(eveRoom); return row.Groups })
	alice.ok(nil, http.MethodPost, "/api/v1/rooms/groups", start)

	// Scene: the group reaches everybody with its name, its host and five people with their teams, and each assistant opens
	// a conversation of its own for it.
	g := e.group(room)
	chats := g.chats

	// Scene: Friday asks everybody. Kira and Otto answer by themselves; Echo and Milo ask their owners, whose picks come
	// back as a person's word. The host closes the question, and everybody reads the same answers and what was agreed.
	const settle, question, agreed = "Let us settle the date.", "Can you join the release on Thursday evening?",
		"The release is on Thursday at 18:00."
	g.write(alice, settle)
	g.woken(alice, func() {
		alice.must(chats[alice], "room_confirm", map[string]any{"ask": map[string]any{"question": question, "if_yes": agreed}})
	}, settle)
	ask := g.asked(question)
	const office = "From the office."
	for _, i := range []*installation{bob, carol} {
		note := ""
		if i == carol {
			note = office
		}
		if m := g.woken(i, func() {
			i.must(chats[i], "room_confirm", map[string]any{"answer": map[string]any{"ask": ask, "yes": true, "note": note}})
		}, question); !strings.Contains(m, ask) {
			t.Fatalf("%s's assistant was not told the question's line:\n%s", i.name, m)
		}
	}
	for _, i := range []*installation{dan, eve} {
		i.private["question to the owner"] = "Can " + i.name + " be there on Thursday evening?"
		g.woken(i, func() {
			i.must(chats[i], "decision_request", map[string]any{"question": i.private["question to the owner"],
				"options": []string{"Yes, I will be there", "No, I will not"}})
		}, question)
	}
	n.until("Alice sees Dan's assistant asking", func() bool { return alice.does(room, alice.sideOf(dan), assistantwire.RoomAsking) })
	for _, i := range []*installation{dan, eve} {
		picked := i.decision(room)
		i.press(picked, "o1")
		i.answered(picked)
		n.readsIn(i, chats[i], "Yes, I will be there")
		i.turn(chats[i], func() {
			i.must(chats[i], "room_confirm", map[string]any{"answer": map[string]any{"ask": ask, "yes": true, "note": "From home."}})
		})
	}
	g.woken(alice, nil, question) // the end of her question wakes Friday
	person := map[string]bool{alice.sideOf(bob): false, alice.sideOf(carol): false, alice.sideOf(dan): true, alice.sideOf(eve): true}
	for _, i := range e.all {
		n.until(i.name+" reads what was agreed", func() bool {
			page := i.page(room)
			state := askState(page.Lines, ask)
			return page.Top != nil && page.Top.Ask == ask && page.Top.Text == agreed && state != nil && state.Over && state.Agreed &&
				len(state.Missing) == 0 && len(state.Answers) == len(person) &&
				!slices.ContainsFunc(state.Answers, func(a assistantwire.RoomAskAnswer) bool {
					want, asked := person[a.Side]
					return !asked || !a.Yes || a.Person != want
				})
		})
	}

	// Scene: a check Friday starts for the group shows everybody its card, under what was agreed, and keeps the to-do, the
	// Agent's steps and its report at home.
	const asks, card = "Friday, could you look whether the notes cover a rollback?", "Checking the rollback notes"
	g.write(eve, asks)
	const too = "Milo looks at the runbook too."
	g.woken(eve, func() { eve.must(chats[eve], "room_send", map[string]any{"text": too}) }, asks)
	g.heard(too)
	for _, i := range e.all { // said after the owner's pick, it is the assistant's own word
		if _, body, ok := i.line(room, too); !ok || body.Decided {
			t.Errorf("%s reads %q as decided: %v, found %v", i.name, too, body.Decided, ok)
		}
	}
	alice.private["task's title"] = "Read the rollback runbook in my folder"
	alice.private["task's folder"] = "/home/me/private-alice/runbooks"
	g.woken(alice, func() {
		alice.must(chats[alice], "task_plan", map[string]any{"tasks": []any{map[string]any{
			"title": alice.private["task's title"], "public_title": card, "prompt": "Say whether the notes cover a rollback.",
			"machine": alice.node.m.cfg.ID, "cwd": alice.private["task's folder"], "done_when": []string{"the rollback is found or not"},
			"phase": "verify"}}})
	}, asks)
	agent := n.reads(alice, "Say whether the notes cover a rollback.")
	g.cards(card, assistantwire.RoomCardWorking)
	n.until("Dan sees the check under what was agreed", func() bool {
		top := dan.page(room).Top
		return top != nil && len(top.Cards) == 1 && top.Cards[0].Title == card && top.Cards[0].State == assistantwire.RoomCardWorking
	})
	task := alice.todoOf(room)
	alice.private["Agent's steps and report"] = "Step one: read the private runbook. Step two: it has no rollback."
	alice.turn(agent, func() {
		alice.must(agent, "report_to_supervisor", map[string]any{"kind": "done", "text": alice.private["Agent's steps and report"],
			"criteria": []any{map[string]any{"number": 1, "state": "met", "evidence": "the runbook"}}})
	})
	alice.turn(chats[alice], func() {
		alice.must(chats[alice], "task_review", map[string]any{"todo_id": task,
			"accept": map[string]any{"evidence": []any{map[string]any{"criterion": 1, "proof": "read the runbook"}}}})
	})
	g.cards(card, assistantwire.RoomCardDone)
	n.until("Dan sees the check done", func() bool {
		top := dan.page(room).Top
		return top != nil && len(top.Cards) == 0 && top.Done == 1 && top.All == 1
	})

	e.keptApart(g, office)
}

func TestFiveInstallationsLastAndLeave(t *testing.T) {
	t.Parallel()
	e := newEvening(t, 4)
	n, alice, bob, carol, dan, eve := e.n, e.alice, e.bob, e.carol, e.dan, e.eve
	eveRoom, credential := n.connectKeyed(alice, eve)
	e.credentials = append(e.credentials, credential)
	room := newRoomID("room_")
	alice.ok(nil, http.MethodPost, "/api/v1/rooms/groups", assistantwire.RoomGroupCreate{ID: room, Name: "Release week", People: e.colleagues()})
	g := e.group(room)
	chats := g.chats

	// Scene: a line taken back within its five seconds, a word to Friday alone and words Alice holds back stay home.
	alice.private["line taken back"] = "The contractor's rate went up to nine hundred."
	var taken assistantwire.RoomLineView
	alice.ok(&taken, http.MethodPost, "/api/v1/rooms/"+room+"/lines", assistantwire.RoomSay{ID: newRoomID("line_"), Text: alice.private["line taken back"]})
	alice.ok(nil, http.MethodPost, "/api/v1/rooms/"+room+"/lines/"+taken.ID, assistantwire.RoomLineDo{Do: assistantwire.RoomTakeBack})
	n.clock.Advance(10 * time.Second)
	alice.tell(chats[alice], "Keep the budget question to yourself.")
	n.readsIn(alice, chats[alice], "Keep the budget question to yourself.")
	alice.private["words held back"] = "Draft only: the budget item could be dropped."
	alice.turn(chats[alice], func() {
		alice.must(chats[alice], "room_send", map[string]any{"text": alice.private["words held back"], "show_first": true})
	})
	alice.press(alice.decision(room), "keep")

	// Scene: Eve's computer is off for an hour and Alice's manager restarts meanwhile, and everybody gets each line once.
	const first, second = "Eve, the first thing you missed.", "And a second one."
	eve.off()
	g.write(alice, first, eve)
	n.clock.Advance(time.Hour)
	// The second line also has Alice's rows built anew: the manager plans that on the wall clock, not on the chats'.
	g.write(carol, second, eve)
	n.until("Alice sees Eve away", func() bool { row, _ := alice.row(eveRoom); return row.AwaySince != nil })
	alice.stop()
	alice.start()
	eve.on()
	g.same(e.all)
	g.woken(alice, nil, first)
	g.woken(carol, nil, second)
	g.woken(eve, nil, first, second)

	// Scene: everybody sets a picture; Eve, back after two more groups of everybody were made, gets more pictures than one
	// call carries, over several calls, none of which comes near the most a hub takes. Pictures come last: they weigh on
	// every read before.
	for k, i := range e.all {
		i.ok(nil, http.MethodPut, "/api/v1/assistant/owner", map[string]any{"name": i.name, "team": e.teams[k], "photo": picture(t, k)})
	}
	for _, i := range e.all {
		n.shown(i, room, "Release week", e.all, e.teams, true)
	}
	eve.off()
	more := map[string]string{newRoomID("room_"): "Launch party", newRoomID("room_"): "On call"}
	for id, name := range more {
		alice.ok(nil, http.MethodPost, "/api/v1/rooms/groups", assistantwire.RoomGroupCreate{ID: id, Name: name, People: e.colleagues()})
		for _, i := range []*installation{alice, bob, carol, dan} {
			n.shown(i, id, name, e.all, e.teams, true)
		}
	}
	before := n.wire.mark()
	eve.on()
	for id, name := range more {
		n.shown(eve, id, name, e.all, e.teams, true)
	}
	if calls := n.wire.answersSince(before, eveRoom, "data:image/jpeg"); calls < 2 {
		t.Errorf("Eve got every picture in %d answers", calls)
	}
	if request, answer := n.wire.largest(); request >= 1<<20 || answer >= 1<<20 {
		t.Errorf("the largest request was %d bytes and the largest answer %d", request, answer)
	} else {
		t.Logf("the largest request %d bytes, the largest answer %d", request, answer)
	}

	// Scene: Bob leaves the group, Carol ends the chat with Alice, and Alice's leaving ends the group for the rest.
	bobSide, carolSide := alice.sideOf(bob), alice.sideOf(carol)
	bob.ok(nil, http.MethodPost, "/api/v1/rooms/"+room+"/leave", nil)
	g.left(bobSide, alice, carol, dan, eve)
	const without = "Without Bob from here on."
	g.all = []*installation{alice, carol, dan, eve}
	g.write(alice, without)
	if row, _ := bob.row(room); row.State != assistantwire.RoomStateClosed || row.ClosedBy != "me" {
		t.Errorf("Bob, who left, sees %s by %q", row.State, row.ClosedBy)
	}
	if slices.ContainsFunc(bob.said(room), func(l string) bool { return strings.HasSuffix(l, without) }) {
		t.Error("Bob reads what was written after he left")
	}
	carol.ok(nil, http.MethodPost, "/api/v1/rooms/"+carol.links[alice]+"/leave", nil)
	g.left(carolSide, alice, dan, eve)
	n.until("Carol is out of every group of Alice's", func() bool {
		rooms := []string{room}
		for id := range more {
			rooms = append(rooms, id)
		}
		return !slices.ContainsFunc(rooms, func(id string) bool {
			row, ok := carol.row(id)
			return ok && row.State != assistantwire.RoomStateClosed
		})
	})
	alice.ok(nil, http.MethodPost, "/api/v1/rooms/"+room+"/leave", nil)
	n.until("the group is over for Dan and Eve", func() bool {
		return !slices.ContainsFunc([]*installation{dan, eve}, func(i *installation) bool {
			row, _ := i.row(room)
			return row.State != assistantwire.RoomStateClosed || row.ClosedBy != "them"
		})
	})
	e.keptApart(g, second)
}

func TestThreeInstallationsWakeAndStop(t *testing.T) {
	t.Parallel()
	e := newEvening(t, 2)
	n, alice, bob, carol := e.n, e.alice, e.bob, e.carol
	room := newRoomID("room_")
	alice.ok(nil, http.MethodPost, "/api/v1/rooms/groups", assistantwire.RoomGroupCreate{ID: room, Name: "Release week", People: e.colleagues()})
	g := e.group(room)
	chats := g.chats

	// Scene: a line wakes its writer's own assistant and whom it names, nobody else. What did not wake an assistant is in
	// the first message that does, so it had not been brought to it before.
	const morning, notes, takes, list = "Morning: the release goes out this week.", "Could somebody check the deploy notes?",
		"Kira, could you take the notes?", "Friday, Kira, Otto: the list is ready."
	g.write(alice, morning)
	g.woken(alice, nil, morning)
	g.write(bob, notes)
	g.woken(bob, nil, morning, notes)
	g.write(carol, takes)
	g.woken(carol, nil, morning, notes, takes)
	g.woken(bob, nil, takes)
	g.write(bob, list)
	g.woken(alice, nil, notes, takes, list)
	g.woken(bob, nil, list)
	g.woken(carol, nil, list)

	// Scene: a question nobody answers is over when its time is up, and names who did not answer.
	const who, pager = "Who carries the pager this weekend?", "Will you carry the pager this weekend?"
	g.write(alice, who)
	g.woken(alice, func() {
		alice.must(chats[alice], "room_confirm", map[string]any{"ask": map[string]any{"question": pager, "people": []string{"Carol"}, "hours": 1}})
	}, who)
	open := g.asked(pager)
	g.woken(carol, nil, pager)
	n.clock.Advance(2 * time.Hour)
	g.woken(alice, nil, pager)
	for _, i := range e.all {
		n.until(i.name+" reads who did not answer", func() bool {
			state := askState(i.lines(room), open)
			return state != nil && state.Over && !state.Agreed && len(state.Answers) == 0 && slices.Equal(state.Missing, []string{alice.sideOf(carol)})
		})
	}

	// Scene: assistants that keep answering each other by name are stopped after twelve lines without a person, which the
	// host says once and as the last word; none of their lines reads as decided by an owner.
	ring := []*installation{bob, carol, alice}
	const talk = "Talk the release through, one after the other."
	g.write(bob, talk)
	last, written := talk, 0
	for !slices.ContainsFunc(after(alice.lines(room), talk), func(l assistantwire.RoomLineView) bool {
		return eventWhat(l).What == assistantwire.RoomStopped
	}) {
		if written == 13 {
			t.Fatal("they go on")
		}
		who, next := ring[written%len(ring)], ring[(written+1)%len(ring)]
		written++
		words := fmt.Sprintf("%s, point %d is yours.", next.assistant, written)
		g.woken(who, func() { who.must(chats[who], "room_send", map[string]any{"text": words}) }, last)
		g.heard(words)
		last = words
	}
	const thanks = "Thanks, Friday, Kira and Otto."
	g.write(carol, thanks)
	for _, i := range e.all {
		n.readsIn(i, chats[i], thanks)
		i.turn(chats[i], func() {})
	}
	for _, i := range e.all {
		byAssistants, stops := 0, []int{} // the assistants' lines, and how many of them each word that they stopped follows
		for _, l := range after(i.lines(room), talk) {
			var said assistantwire.RoomSaidBody
			switch {
			case l.Kind == assistantwire.RoomKindSaid && l.Assistant:
				byAssistants++
				if _ = json.Unmarshal(l.Body, &said); said.Decided {
					t.Errorf("%s reads %q as decided", i.name, said.Text)
				}
			case eventWhat(l).What == assistantwire.RoomStopped:
				stops = append(stops, byAssistants)
			}
		}
		if byAssistants > 12 || !slices.Equal(stops, []int{byAssistants}) {
			t.Errorf("%s reads %d lines by assistants and that they stopped after %v", i.name, byAssistants, stops)
		}
	}

	e.keptApart(g, takes)
}

// evening is Alice's installation and the colleagues'.
type evening struct {
	t                           *testing.T
	n                           *installations
	alice, bob, carol, dan, eve *installation // dan and eve only with four colleagues
	all                         []*installation
	teams                       []string // each side's, in all's order
	credentials                 []string // of the chats of two with Alice
}

// newEvening adds Alice and two or four colleagues, each with a team and a private errand, and connects Alice with all
// but Eve: the chats with Bob and Dan are opened by their invitations.
func newEvening(t *testing.T, colleagues int) *evening {
	t.Helper()
	n := newInstallations(t)
	n.patience = time.Minute        // several hubs, managers and computers, under -race too
	n.step = 500 * time.Millisecond // the five seconds before a line leaves are ten steps
	e := &evening{t: t, n: n, alice: n.add("Alice", "Friday"), bob: n.add("Bob", "Kira"), carol: n.add("Carol", "Otto"),
		teams: []string{"Billing", "Order storage", "Payments", "Platform", "Support"}}
	e.all = []*installation{e.alice, e.bob, e.carol}
	if colleagues == 4 {
		e.dan, e.eve = n.add("Dan", "Echo"), n.add("Eve", "Milo")
		e.all = append(e.all, e.dan, e.eve)
	}
	e.teams = e.teams[:len(e.all)]
	for k, i := range e.all {
		i.ok(nil, http.MethodPut, "/api/v1/assistant/owner", map[string]any{"name": i.name, "team": e.teams[k]})
		i.privateTodo(i.name + "'s errand at the " + []string{"bank", "garage", "dentist", "notary", "pharmacy"}[k])
	}
	links := [][2]*installation{{e.bob, e.alice}, {e.alice, e.carol}}
	if e.dan != nil {
		links = append(links, [2]*installation{e.dan, e.alice})
	}
	for _, l := range links {
		_, credential := n.connectKeyed(l[0], l[1])
		e.credentials = append(e.credentials, credential)
	}
	return e
}

// colleagues are the others' sides as Alice knows them.
func (e *evening) colleagues() []string {
	var sides []string
	for _, i := range e.all[1:] {
		sides = append(sides, e.alice.sideOf(i))
	}
	return sides
}

// group waits until everybody has the group with its people, and each assistant a conversation of its own for it.
func (e *evening) group(room string) *groupScene {
	e.t.Helper()
	g := &groupScene{n: e.n, room: room, chats: map[*installation]string{}, all: e.all}
	for _, i := range e.all {
		g.chats[i] = e.n.chat(i, room)
		e.n.shown(i, room, "Release week", e.all, e.teams, false)
	}
	return g
}

// keptApart looks at the end at what crossed to Bob of Carol, and at what the hubs logged: Bob's side got of Carol her
// profile and what she wrote in the group, heard among it, and nothing of her chat with Alice; no hub logged a
// credential or a word of the group.
func (e *evening) keptApart(g *groupScene, heard string) {
	e.t.Helper()
	seen := e.n.wire.link(e.bob.links[e.alice])
	hidden := map[string]string{"Carol's chat with Alice": e.alice.links[e.carol], "Carol's hub": "carol.example.test"}
	for what, words := range e.carol.private {
		hidden["Carol's "+what] = words
	}
	for _, found := range leaked(seen, hidden) {
		e.t.Errorf("on Bob's link: %s", found)
	}
	for _, words := range []string{heard, `"name":"Carol"`} {
		if !strings.Contains(seen, words) {
			e.t.Errorf("Bob's link does not hold %q: the look for Carol's things saw too little", words)
		}
	}
	for _, i := range e.all {
		logged := i.hubLog.String()
		secrets := map[string]string{"owner's credential": i.owner, "manager's credential": i.manager.token}
		for k, credential := range e.credentials {
			secrets[fmt.Sprintf("chat %d's credential", k)] = credential
		}
		for k, words := range g.said {
			secrets[fmt.Sprintf("line %d", k)] = words
		}
		for _, found := range leaked(logged, secrets) {
			e.t.Errorf("%s's hub logged: %s", i.name, found)
		}
		e.t.Logf("%s's hub logged %d lines", i.name, strings.Count(logged, "\n"))
	}
}

// groupScene is one group of the suite: its conversations, and what was written in it so far.
type groupScene struct {
	n     *installations
	room  string
	chats map[*installation]string
	all   []*installation // who reads the group
	said  []string
}

// heard notes a line that was written and waits until everybody who reads the group, but not the away ones, has it.
func (g *groupScene) heard(words string, away ...*installation) {
	g.n.t.Helper()
	g.said = append(g.said, words)
	lacks := slices.DeleteFunc(slices.Clone(g.all), func(i *installation) bool { return slices.Contains(away, i) })
	g.n.until("everybody has "+words, func() bool {
		lacks = slices.DeleteFunc(lacks, func(i *installation) bool {
			return slices.ContainsFunc(i.said(g.room), func(l string) bool { return strings.HasSuffix(l, " "+words) })
		})
		return len(lacks) == 0
	})
}

// write is by's owner writing words in the group.
func (g *groupScene) write(by *installation, words string, away ...*installation) {
	g.n.t.Helper()
	by.say(g.room, words)
	g.heard(words, away...)
}

// asked waits until everybody who reads the group has the question, and answers its line.
func (g *groupScene) asked(question string) (line string) {
	g.n.t.Helper()
	g.said = append(g.said, question)
	g.n.until("everybody has the question "+question, func() bool {
		return !slices.ContainsFunc(g.all, func(i *installation) bool {
			lines := i.lines(g.room)
			k := slices.IndexFunc(lines, func(l assistantwire.RoomLineView) bool {
				return l.Kind == assistantwire.RoomKindAsk && lineWords(l, nil) == question
			})
			if k < 0 || line != "" && lines[k].ID != line {
				return true
			}
			line = lines[k].ID
			return false
		})
	})
	return line
}

// woken takes the message that woke i's assistant in the group, which holds every one of words, runs its turn with act
// and answers the message. Lines of the group tell such a message from the others a conversation gets.
func (g *groupScene) woken(i *installation, act func(), words ...string) string {
	g.n.t.Helper()
	session := g.chats[i]
	var m message
	g.n.until(i.name+"'s assistant is woken for "+words[len(words)-1], func() bool {
		i.list()
		var ok bool
		m, ok = i.computer.take(func(m message) bool {
			return m.session == session && slices.ContainsFunc(g.said, func(l string) bool { return strings.Contains(m.text, l) })
		})
		return ok
	})
	for _, want := range words {
		if !strings.Contains(m.text, want) {
			g.n.t.Fatalf("%s's assistant was woken without %q:\n%s", i.name, want, m.text)
		}
	}
	i.counted(session, words[len(words)-1])
	if act == nil {
		act = func() {}
	}
	i.turn(session, act)
	return m.text
}

// same waits until everybody reads the same lines, each of those written once.
func (g *groupScene) same(sides []*installation) {
	g.n.t.Helper()
	g.n.until("everybody reads the same lines", func() bool {
		want := sides[0].said(g.room)
		return !slices.ContainsFunc(sides[1:], func(i *installation) bool { return !slices.Equal(i.said(g.room), want) })
	})
	var written []string // what was said and asked, as sides[0] reads it
	for _, l := range sides[0].lines(g.room) {
		if l.Kind == assistantwire.RoomKindSaid || l.Kind == assistantwire.RoomKindAsk {
			written = append(written, lineWords(l, nil))
		}
	}
	for _, words := range g.said {
		if times := len(slices.DeleteFunc(slices.Clone(written), func(w string) bool { return w != words })); times != 1 {
			g.n.t.Errorf("%q is in the group %d times", words, times)
		}
	}
}

// cards waits until everybody's card of title reads state.
func (g *groupScene) cards(title, state string) {
	g.n.t.Helper()
	g.n.until("everybody reads the card "+state, func() bool {
		return !slices.ContainsFunc(g.all, func(i *installation) bool { return i.card(g.room, title) != state })
	})
}

// left waits until each of sides reads that side left the group.
func (g *groupScene) left(side string, sides ...*installation) {
	g.n.t.Helper()
	g.n.until("everybody reads who left", func() bool {
		return !slices.ContainsFunc(sides, func(i *installation) bool {
			return !slices.ContainsFunc(i.lines(g.room), func(l assistantwire.RoomLineView) bool {
				b := eventWhat(l)
				return l.Kind == assistantwire.RoomKindEvent && b.What == assistantwire.RoomLeft && b.Side == side
			})
		})
	})
}

// after are the lines after the one that says words.
func after(lines []assistantwire.RoomLineView, words string) []assistantwire.RoomLineView {
	k := slices.IndexFunc(lines, func(l assistantwire.RoomLineView) bool { return lineWords(l, nil) == words })
	if k < 0 {
		return nil
	}
	return lines[k+1:]
}

// askState is what holds of the question of the ask line id among lines, nil without it.
func askState(lines []assistantwire.RoomLineView, id string) *assistantwire.RoomAskState {
	for _, l := range lines {
		if l.ID == id {
			return l.Ask
		}
	}
	return nil
}

func sorted(s []string) []string { return slices.Sorted(slices.Values(s)) }

func eventWhat(l assistantwire.RoomLineView) (b assistantwire.RoomEventBody) {
	if l.Kind == assistantwire.RoomKindEvent {
		_ = json.Unmarshal(l.Body, &b)
	}
	return b
}

// shown waits until i sees the group of name with its host and all of sides, each with their assistant and team, and
// with pictured their picture.
func (n *installations) shown(i *installation, room, name string, sides []*installation, teams []string, pictured bool) {
	n.t.Helper()
	n.until(i.name+" sees everybody in "+name, func() bool {
		row, ok := i.row(room)
		if !ok || row.Name != name || row.State != assistantwire.RoomStateOpen || len(row.People) != len(sides) {
			return false
		}
		return !slices.ContainsFunc(sides, func(side *installation) bool {
			k := slices.IndexFunc(sides, func(s *installation) bool { return s == side })
			return !slices.ContainsFunc(row.People, func(p assistantwire.RoomPerson) bool {
				return p.Name == side.name && p.Assistant == side.assistant && p.Team == teams[k] && (!pictured || p.Photo != "")
			})
		})
	})
}

// sideOf is other's side as i knows it from their chat of two.
func (i *installation) sideOf(other *installation) string {
	i.net.t.Helper()
	row, ok := i.row(i.links[other])
	if !ok || len(row.People) != 2 {
		i.net.t.Fatalf("%s has no chat with %s", i.name, other.name)
	}
	return row.People[1].Side
}

// picture is a photo as the apps upload one, its colours noise so that it weighs near the most a photo may.
func picture(t *testing.T, seed int) string {
	t.Helper()
	noise := rand.New(rand.NewPCG(uint64(seed), 1))
	img := image.NewRGBA(image.Rect(0, 0, 160, 160))
	for k := range img.Pix {
		img.Pix[k] = byte(noise.UintN(256))
	}
	for quality := 90; quality > 0; quality -= 5 {
		var b bytes.Buffer
		if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: quality}); err != nil {
			t.Fatal(err)
		}
		if b.Len() <= 32<<10 {
			return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(b.Bytes())
		}
	}
	t.Fatal("no picture small enough")
	return ""
}
