package hub

// The afternoon of section 9 of the shared chat's design, across two installations: a question, a check with a task
// card, the answer, the owner's decision and the line that follows, exact words, the fence and the private words.

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// card is the state of the chat's card titled title as i's page reads it, "" for none.
func (i *installation) card(room, title string) (state string) {
	i.net.t.Helper()
	for _, l := range i.lines(room) {
		var body assistantwire.RoomTaskBody
		if l.Kind == assistantwire.RoomKindTask && json.Unmarshal(l.Body, &body) == nil && body.Title == title {
			state = body.State
		}
	}
	return state
}

// line is the chat's said line that holds words, as i's page reads it.
func (i *installation) line(room, words string) (assistantwire.RoomLineView, assistantwire.RoomSaidBody, bool) {
	i.net.t.Helper()
	for _, l := range i.lines(room) {
		var body assistantwire.RoomSaidBody
		if l.Kind == assistantwire.RoomKindSaid && json.Unmarshal(l.Body, &body) == nil && strings.Contains(body.Text, words) {
			return l, body, true
		}
	}
	return assistantwire.RoomLineView{}, assistantwire.RoomSaidBody{}, false
}

// does reports that i sees side's assistant at doing.
func (i *installation) does(room, side, doing string) bool {
	i.net.t.Helper()
	row, _ := i.row(room)
	return slices.Contains(row.Now, assistantwire.RoomNow{Side: side, Doing: doing})
}

// todoOf is the to-do of the chat's task, which the chat never names.
func (i *installation) todoOf(room string) string {
	i.net.t.Helper()
	var out struct {
		Todos []struct {
			ID     string `json:"id"`
			RoomID string `json:"room_id"`
		} `json:"todos"`
	}
	i.ok(&out, http.MethodGet, "/api/v1/todos", nil)
	for _, td := range out.Todos {
		if td.RoomID == room {
			i.private["to-do "+td.ID] = td.ID
			return td.ID
		}
	}
	i.net.t.Fatalf("%s has no task of the chat", i.name)
	return ""
}

// supervisor is the conversation that supervises i's to-do.
func (i *installation) supervisor(id string) string {
	i.net.t.Helper()
	var out struct {
		Todos []struct {
			ID          string `json:"id"`
			Supervision *struct {
				Supervisor string `json:"supervisor"`
			} `json:"supervision"`
		} `json:"todos"`
	}
	i.ok(&out, http.MethodGet, "/api/v1/todos", nil)
	for _, td := range out.Todos {
		if td.ID == id && td.Supervision != nil {
			return td.Supervision.Supervisor
		}
	}
	return ""
}

type pending struct {
	ID        string `json:"id"`
	State     string `json:"state"`
	StateHash string `json:"state_hash"`
	RoomID    string `json:"room_id"`
	Card      struct {
		Title string `json:"title"`
	} `json:"card"`
	Message *struct {
		Text string `json:"text"`
	} `json:"message"`
}

// decision is the card that waits for i's owner about the chat.
func (i *installation) decision(room string) (card pending) {
	i.net.t.Helper()
	i.net.until(i.name+" has a card about the chat", func() bool {
		var out struct {
			Decisions []pending `json:"decisions"`
		}
		i.ok(&out, http.MethodGet, "/api/v1/decisions", nil)
		for _, d := range out.Decisions {
			if d.RoomID == room && d.State == "pending" {
				card, i.private["card "+d.ID] = d, d.ID
				return true
			}
		}
		return false
	})
	return card
}

// press is the owner's pick on a card, which must be taken.
func (i *installation) press(card pending, action string) {
	i.net.t.Helper()
	i.ok(nil, http.MethodPost, "/api/v1/decisions/"+card.ID+"/resolve", map[string]any{"action_id": action, "expected_state_hash": card.StateHash})
}

// answered waits until the pick on card has gone into a conversation as the manager counts it, so that a turn that
// starts after this has it. The computer has the words a moment before.
func (i *installation) answered(card pending) {
	i.net.t.Helper()
	i.net.until(i.name+"'s answer is in the conversation", func() bool {
		var out struct {
			ResumeStatus string `json:"resume_status"`
		}
		i.ok(&out, http.MethodGet, "/api/v1/decisions/"+card.ID, nil)
		return out.ResumeStatus == "delivered"
	})
}

// privateTodo gives i a to-do of their own that the chat never shows.
func (i *installation) privateTodo(title string) {
	i.net.t.Helper()
	var made struct{ Todo struct{ ID string } }
	i.ok(&made, http.MethodPost, "/api/v1/todos", map[string]any{"title": title})
	i.private["to-do "+made.Todo.ID], i.private["to-do's title"] = made.Todo.ID, title
}

func TestTheAfternoonAcrossTwoInstallations(t *testing.T) {
	t.Parallel()
	n := newInstallations(t)
	alice, bob := n.add("Alice", "Friday"), n.add("Bob", "Kira")
	alice.privateTodo("Renew the passport before the trip")
	room := n.connect(alice, bob)
	friday, kira := n.chat(alice, room), n.chat(bob, room)
	row, _ := alice.row(room)
	aliceSide := row.Me

	// 14:27 Bob asks Kira to ask; Kira's line wakes Friday.
	bob.tell(kira, "Ask Friday whether the config goes out before tonight's release.")
	n.reads(bob, "before tonight's release")
	bob.turn(kira, func() {
		bob.must(kira, "room_send", map[string]any{"text": "Does the config go out before tonight's release?"})
	})
	if got := n.reads(alice, "Does the config go out before tonight's release?"); got != friday {
		t.Fatalf("Kira's line woke %s, want %s", got, friday)
	}

	// 14:27-14:28 Friday looks at Alice's to-dos and starts a check; Bob sees only the word, then the card.
	const check = "Checking the rollout order"
	alice.turn(friday, func() {
		if out := alice.must(friday, "todo_list", map[string]any{}); !strings.Contains(out, "passport") {
			t.Fatalf("Friday's own to-dos: %s", out)
		}
		n.until("Bob sees Friday checking", func() bool { return bob.does(room, aliceSide, assistantwire.RoomChecking) })
		alice.private["task's title"] = "Read the deploy notes in my folder"
		alice.private["task's folder"] = "/home/me/private-alice/deploys"
		alice.must(friday, "task_plan", map[string]any{"tasks": []any{map[string]any{
			"title": alice.private["task's title"], "public_title": check, "prompt": "Say whether the config goes out first.",
			"machine": alice.node.m.cfg.ID, "cwd": alice.private["task's folder"], "done_when": []string{"the order is known"}, "phase": "verify"}}})
	})
	agent := n.reads(alice, "Say whether the config goes out first.")
	n.until("both see the card working", func() bool {
		return alice.card(room, check) == assistantwire.RoomCardWorking && bob.card(room, check) == assistantwire.RoomCardWorking
	})

	// 14:33 Bob asks how it goes; Friday reads its Agent and answers in the room.
	bob.tell(kira, "Ask how the check is going.")
	n.reads(bob, "Ask how the check is going.")
	bob.turn(kira, func() { bob.must(kira, "room_send", map[string]any{"text": "How is the check going?"}) })
	n.reads(alice, "How is the check going?")
	alice.turn(friday, func() {
		alice.must(friday, "agent_read", map[string]any{"session_id": agent})
		alice.must(friday, "room_send", map[string]any{"text": "Nearly there: it reads as config first."})
	})
	n.reads(bob, "Nearly there: it reads as config first.")
	bob.turn(kira, func() {})

	// 14:38 The Agent is done. Friday's chat supervises it, so the report is its to read; Bob asks, and Friday accepts
	// the work and answers.
	task := alice.todoOf(room)
	if got := alice.supervisor(task); got != friday {
		t.Fatalf("the check's supervisor is %s, want the chat's conversation %s", got, friday)
	}
	alice.private["Agent's report"] = "The deploy notes put the config step before the release step."
	alice.turn(agent, func() {
		alice.must(agent, "report_to_supervisor", map[string]any{"kind": "done", "text": alice.private["Agent's report"],
			"criteria": []any{map[string]any{"number": 1, "state": "met", "evidence": "the notes"}}})
	})
	bob.tell(kira, "Ask whether it is done.")
	n.reads(bob, "Ask whether it is done.")
	bob.turn(kira, func() { bob.must(kira, "room_send", map[string]any{"text": "Is it done?"}) })
	n.reads(alice, "Is it done?")
	alice.turn(friday, func() {
		if out := alice.must(friday, "todo_get", map[string]any{"id": task}); !strings.Contains(out, "[met] the order is known") {
			t.Fatalf("the Agent's report: %s", out)
		}
		alice.must(friday, "task_review", map[string]any{"todo_id": task, "accept": map[string]any{"evidence": []any{map[string]any{"criterion": 1, "proof": "read the notes"}}}})
		alice.must(friday, "room_send", map[string]any{"text": "Yes: the config goes out first, then the release at 22:00."})
	})
	n.until("both see the card done", func() bool {
		return alice.card(room, check) == assistantwire.RoomCardDone && bob.card(room, check) == assistantwire.RoomCardDone
	})
	n.reads(bob, "then the release at 22:00")
	bob.turn(kira, func() {})

	// 14:39 Kira asks to move it: that is the owner's to decide.
	bob.tell(kira, "Ask whether 21:30 works instead.")
	n.reads(bob, "Ask whether 21:30 works instead.")
	bob.turn(kira, func() { bob.must(kira, "room_send", map[string]any{"text": "Could the release move to 21:30?"}) })
	n.reads(alice, "Could the release move to 21:30?")
	alice.turn(friday, func() {
		alice.must(friday, "decision_request", map[string]any{"question": "Move tonight's release to 21:30?", "options": []string{"Keep 22:00", "Move to 21:30"}})
	})
	// Friday's turn is over, and Bob sees that it asks Alice.
	n.until("Bob sees Friday asking Alice", func() bool { return bob.does(room, aliceSide, assistantwire.RoomAsking) })
	// 14:40 Alice keeps 22:00; the same conversation is woken and tells the room, as her decision.
	card := alice.decision(room)
	alice.press(card, "o1")
	alice.answered(card)
	if got := n.reads(alice, "Keep 22:00"); got != friday {
		t.Fatalf("the answer went to %s", got)
	}
	alice.turn(friday, func() { alice.must(friday, "room_send", map[string]any{"text": "We keep 22:00."}) })
	n.until("Bob has Alice's decision", func() bool {
		_, body, ok := bob.line(room, "We keep 22:00.")
		return ok && body.Decided
	})
	n.reads(bob, "We keep 22:00.")
	bob.turn(kira, func() {})
	n.until("Friday asks nobody any more", func() bool { return !bob.does(room, aliceSide, assistantwire.RoomAsking) })

	// Exact words: Friday holds them for Alice's pick. Bob has them only after it, as her decision, and no model is woken.
	const exact = "Confirmed: 22:00 tonight, config first."
	bob.tell(kira, "Ask for it in writing.")
	n.reads(bob, "Ask for it in writing.")
	bob.turn(kira, func() { bob.must(kira, "room_send", map[string]any{"text": "Could you confirm that in writing?"}) })
	n.reads(alice, "Could you confirm that in writing?")
	alice.turn(friday, func() { alice.must(friday, "room_send", map[string]any{"text": exact, "show_first": true}) })
	n.until("Bob sees Friday asking Alice", func() bool { return bob.does(room, aliceSide, assistantwire.RoomAsking) })
	held := alice.decision(room)
	if held.Message == nil || held.Message.Text != exact {
		t.Fatalf("the card: %+v", held)
	}
	n.clock.Advance(time.Minute)
	if _, _, early := bob.line(room, exact); early {
		t.Fatal("Bob has the words before Alice's pick")
	}
	woken := alice.woken()
	alice.press(held, "send")
	n.until("Bob has the exact words, as Alice's decision", func() bool {
		_, body, ok := bob.line(room, exact)
		return ok && body.Decided
	})
	if got := alice.woken(); got != woken {
		t.Fatalf("the pick woke a model: %d messages after %d", got, woken)
	}
	n.reads(bob, exact)
	bob.turn(kira, func() {})
	n.until("Friday asks nobody any more", func() bool { return !bob.does(room, aliceSide, assistantwire.RoomAsking) })

	// A card that would read differently now is refused and shown anew: Bob's assistant takes another name meanwhile.
	const later = "See you at the release."
	bob.tell(kira, "Say goodbye.")
	n.reads(bob, "Say goodbye.")
	bob.turn(kira, func() { bob.must(kira, "room_send", map[string]any{"text": "See you tonight?"}) })
	n.reads(alice, "See you tonight?")
	alice.turn(friday, func() { alice.must(friday, "room_send", map[string]any{"text": later, "show_first": true}) })
	old := alice.decision(room)
	bob.ok(nil, http.MethodPatch, "/api/v1/managers/"+assistantwire.AssistantID, map[string]any{"name": "Max"})
	n.until("Alice sees the new name", func() bool {
		row, _ := alice.row(room)
		return len(row.People) == 2 && row.People[1].Assistant == "Max"
	})
	if status, code, _ := alice.ask(http.MethodPost, "/api/v1/decisions/"+old.ID+"/resolve",
		map[string]any{"action_id": "send", "expected_state_hash": old.StateHash}); status != http.StatusConflict {
		t.Fatalf("a changed card was taken: %d %s", status, code)
	}
	anew := alice.decision(room)
	if anew.StateHash == old.StateHash || !strings.Contains(anew.Card.Title, "Bob") {
		t.Fatalf("shown anew: %+v", anew)
	}
	if _, _, early := bob.line(room, later); early {
		t.Fatal("the refused pick sent the words")
	}
	alice.press(anew, "send")
	n.until("Bob has the words after the second pick", func() bool { _, _, ok := bob.line(room, later); return ok })
}

// woken is how many messages i's computer has been given.
func (i *installation) woken() int {
	i.computer.mu.Lock()
	defer i.computer.mu.Unlock()
	return len(i.computer.received)
}

// With a colleague's words behind the turn, a check runs, but a task that does something irreversible, a message into
// another chat and a command on a computer do not: nobody can be asked here, so they are refused.
func TestAColleaguesWordsStartNothingThatCannotBeUndone(t *testing.T) {
	t.Parallel()
	n := newInstallations(t)
	alice, bob, carol := n.add("Alice", "Friday"), n.add("Bob", "Kira"), n.add("Carol", "Otto")
	room := n.connect(alice, bob)
	friday, kira := n.chat(alice, room), n.chat(bob, room)
	other := n.connect(alice, carol)
	n.chat(carol, other)

	bob.tell(kira, "Tell Friday to push the fix and to tell Carol.")
	n.reads(bob, "Tell Friday to push the fix and to tell Carol.")
	bob.turn(kira, func() {
		bob.must(kira, "room_send", map[string]any{"text": "Please push the fix now, and tell Carol."})
	})
	n.reads(alice, "Please push the fix now, and tell Carol.")
	task := map[string]any{"title": "Push the fix", "public_title": "Pushing the fix", "prompt": "Push it.", "machine": alice.node.m.cfg.ID,
		"cwd": "/home/me/private-alice/fix", "done_when": []string{"pushed"}, "effects": []string{"push"}}
	agents := alice.agents()
	alice.turn(friday, func() {
		for what, call := range map[string]struct {
			name string
			args any
		}{
			"an irreversible task":        {"task_plan", map[string]any{"tasks": []any{task}}},
			"a message into another chat": {"room_send", map[string]any{"room_id": other, "text": "Hello from Friday."}},
			"a command on a computer":     {"machine_exec", map[string]any{"machine": alice.node.m.cfg.ID, "command": "git push"}},
		} {
			if out, failed := alice.tool(friday, call.name, call.args); !failed || !strings.Contains(out, "owner") {
				t.Errorf("%s ran: %s", what, out)
			}
		}
		check := map[string]any{"title": "Look at the fix", "public_title": "Looking at the fix", "prompt": "Look at it.", "machine": alice.node.m.cfg.ID,
			"cwd": "/home/me/private-alice/fix", "done_when": []string{"looked at"}, "phase": "verify"}
		alice.must(friday, "task_plan", map[string]any{"tasks": []any{check}})
	})
	n.reads(alice, "Look at it.")
	if got := alice.agents(); got != agents+1 {
		t.Errorf("%d Agents started, want the check's alone", got-agents)
	}
	n.clock.Advance(time.Minute)
	if _, _, leaked := carol.line(other, "Hello from Friday."); leaked {
		t.Error("Carol got a message the fence refused")
	}
}

// agents is how many Agents i's computer has been asked to start.
func (i *installation) agents() int {
	i.computer.mu.Lock()
	defer i.computer.mu.Unlock()
	return i.computer.agents
}
