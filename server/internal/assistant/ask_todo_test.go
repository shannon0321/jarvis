package assistant

import (
	"context"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/ownerfence"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A native question nobody answers in time becomes a to-do that waits for the owner's call, and the call goes back to the
// conversation that asked (#1617, ask_todo.go). All ids are placeholders.

const askTodoArgs = `{"questions":[{"question":"Merge the release PR now?","options":[` +
	`{"label":"Merge (Recommended)","description":"CI is green"},{"label":"Wait","description":"until the review is in"}]}]}`

// ownerTurnCtx is ctx as a tool call of a turn the owner's own message started carries it.
func ownerTurnCtx(ctx context.Context) context.Context {
	return ownerfence.WithAction(ctx, ownerfence.Action{Owner: ownerfence.Input{Seq: 1}})
}

// askTodoEnv is threadEnv (a paired bot, the main conversation m1 and the conversation c1x1x1 on server) where c1x1x1 asks.
type askTodoEnv struct{ *threadEnv }

func newAskTodoEnv(t *testing.T, st Store) *askTodoEnv {
	t.Helper()
	e := &askTodoEnv{newThreadEnv(t, st)}
	e.f.mu.Lock()
	e.f.known["c1x1x1"], e.f.known["m1"] = true, true
	e.f.mu.Unlock()
	e.sessions("server", proto.Session{SessionID: "m1", Assistant: true, Status: proto.StatusIdle},
		proto.Session{SessionID: "c1x1x1", Title: "Release chat", Assistant: true, Status: proto.StatusIdle})
	return e
}

func (e *askTodoEnv) question(args string) proto.Interaction {
	e.t.Helper()
	return testNativeQuestion(e.t, "server", "c1x1x1", "Release chat", args)
}

func (e *askTodoEnv) expire() (proto.Interaction, string) {
	return e.expireWith(askTodoArgs)
}

func (e *askTodoEnv) expireWith(args string) (proto.Interaction, string) {
	e.t.Helper()
	ix := e.question(args)
	ix.ExpiresAt = ix.CreatedAt
	r, err := e.s.nativeQuestion(ownerTurnCtx(e.t.Context()), ix)
	if err != nil || r.Reason != proto.DismissedExpired {
		e.t.Fatalf("expire native question: %+v, %v", r, err)
	}
	return ix, r.Message
}

// askTodos are the to-dos that came from a question.
func (e *askTodoEnv) askTodos() []Todo {
	var out []Todo
	for _, t := range e.list() {
		if isAskTodo(t.ID) {
			out = append(out, t)
		}
	}
	return out
}

func (e *askTodoEnv) onlyAskTodo() Todo {
	e.t.Helper()
	list := e.askTodos()
	if len(list) != 1 {
		e.t.Fatalf("%d to-dos from the question, want 1: %+v", len(list), list)
	}
	return list[0]
}

// told are the messages sent into conversation id (through the relay queue, assistant.send).
func (e *askTodoEnv) told(id string) []string {
	e.f.mu.Lock()
	defer e.f.mu.Unlock()
	var out []string
	for _, a := range e.f.sends {
		if a["session_id"] == id {
			text, _ := a["text"].(string)
			out = append(out, text)
		}
	}
	return out
}

// A native question whose card expires unanswered becomes one to-do: the question its title, the options (descriptions and the
// recommended one as written), when and where it was asked in its notes, no Agent and no origin (it is no task of the
// asking conversation, #1852). The tool says it is that to-do now and that the answer comes as a new message.
func TestExpiredNativeQuestionBecomesATodo(t *testing.T) {
	e := newAskTodoEnv(t, nil)
	ix, text := e.expire()
	todo := e.onlyAskTodo()
	if todo.Title != "Merge the release PR now?" || len(todo.Agents) != 0 || todo.DoneAt != nil || todo.Origin != "" {
		t.Fatalf("to-do %+v", todo)
	}
	for _, want := range []string{"Merge (Recommended)", "CI is green", "Wait", "until the review is in", "Release chat",
		ix.CreatedAt.In(e.s.location(context.Background())).Format("01-02 15:04")} {
		if !strings.Contains(todo.Notes, want) {
			t.Errorf("notes lack %q:\n%s", want, todo.Notes)
		}
	}
	if !strings.Contains(text, todo.ID) || !strings.Contains(text, "new message") || strings.Contains(text, "did not answer") {
		t.Fatalf("tool result: %q", text)
	}
	if got := e.told("c1x1x1"); len(got) != 0 {
		t.Fatalf("the conversation was told something already: %q", got)
	}
}

// The same card's expiry handled again (handed over twice, or by an assistant started again on the same store) makes no
// second to-do.
func TestExpiredNativeQuestionMakesOneTodoAcrossARestart(t *testing.T) {
	database := todoTestDB(t)
	e := newAskTodoEnv(t, database)
	ix, _ := e.expire()
	first := e.onlyAskTodo()
	if _, err := e.s.askExpired(context.Background(), ix); err != nil {
		t.Fatal(err)
	}
	again := newAskTodoEnv(t, database) // a new assistant on the same database
	got, err := again.s.askExpired(context.Background(), ix)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != first.ID {
		t.Fatalf("the restarted assistant made %s, want %s again", got.ID, first.ID)
	}
	if list := again.askTodos(); len(list) != 1 {
		t.Fatalf("%d to-dos after the restart: %+v", len(list), list)
	}
}

// Only an expiry makes a to-do: a dismissed card, one withdrawn because the user wrote in the chat, and an answered one
// do not.
func TestOnlyAnExpiredNativeQuestionBecomesATodo(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer proto.Resolution
		inChat bool
	}{
		{"dismissed", proto.Resolution{Dismiss: true}, false},
		{"withdrawn", proto.Resolution{Dismiss: true, Reason: proto.DismissedInChat}, true},
		{"answered", proto.Resolution{Answers: map[string]string{"Merge the release PR now?": "Wait"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newAskTodoEnv(t, nil)
			ix := e.question(askTodoArgs)
			done := waitForTestNativeQuestion(t, t.Context(), e.s, ix)
			if tc.inChat {
				e.s.UserSpoke(t.Context(), SessionRef{MachineID: ix.MachineID, SessionID: ix.SessionID})
			} else if err := e.s.resolve(ix.ID, tc.answer); err != nil {
				t.Fatal(err)
			}
			r := nativeQuestionResult(t, done)
			if r.Dismiss != tc.answer.Dismiss || r.Reason != tc.answer.Reason || !maps.Equal(r.Answers, tc.answer.Answers) {
				t.Fatalf("native result %+v, want %+v", r, tc.answer)
			}
			if list := e.askTodos(); len(list) != 0 {
				t.Fatalf("to-dos: %+v", list)
			}
		})
	}
}

// The to-do waits for the owner's call where they look: the next briefing's "Can wait" rows.

// A decision recorded on it (the apps' decision form) goes to the asking conversation as one message, saying when it
// asked what, and what the user chose; the to-do closes, and a second decision sends nothing.
func TestAskTodoDecisionGoesBackToTheConversationOnce(t *testing.T) {
	e := newAskTodoEnv(t, todoTestDB(t))
	ix, _ := e.expire()
	todo := e.onlyAskTodo()
	e.must("POST", "/api/v1/todos/"+todo.ID+"/decisions", `{"question":"Merge the release PR now?","choice":"Merge","reason":"CI is green"}`)
	waitFor(t, "the to-do closed", func() bool { cur := e.get(todo.ID); return cur != nil && cur.DoneAt != nil })
	got := e.told("c1x1x1")
	if len(got) != 1 {
		t.Fatalf("%d messages to the conversation, want 1: %q", len(got), got)
	}
	when := ix.CreatedAt.In(e.s.location(context.Background())).Format("01-02 15:04")
	for _, want := range []string{when, "Merge the release PR now?", "Merge", "CI is green", todo.ID} {
		if !strings.Contains(got[0], want) {
			t.Errorf("message lacks %q:\n%s", want, got[0])
		}
	}
	e.must("POST", "/api/v1/todos/"+todo.ID+"/decisions", `{"question":"Merge the release PR now?","choice":"Wait"}`)
	time.Sleep(100 * time.Millisecond) // a second message would have gone by now
	if got := e.told("c1x1x1"); len(got) != 1 {
		t.Fatalf("a second decision was sent too: %q", got)
	}
	if got := e.told("m1"); len(got) != 0 {
		t.Fatalf("the main conversation was told: %q", got)
	}
}

// An answer claimed but never sent (the assistant restarted right then) does not hold the to-do for good: once the
// claim has lapsed, the next decision goes back.
func TestAskTodoAnswerLostInARestartLetsTheNextOneGo(t *testing.T) {
	old := askClaimHold
	askClaimHold = 50 * time.Millisecond
	t.Cleanup(func() { askClaimHold = old })
	database := todoTestDB(t)
	e := newAskTodoEnv(t, database)
	e.expire()
	todo := e.onlyAskTodo()
	if _, ok := e.s.claimAskTodo(context.Background(), todo.ID, true); !ok { // claimed, then the process went away
		t.Fatal("no claim")
	}
	again := newAskTodoEnv(t, database)
	time.Sleep(100 * time.Millisecond)
	again.must("POST", "/api/v1/todos/"+todo.ID+"/decisions", `{"question":"Merge the release PR now?","choice":"Wait"}`)
	waitFor(t, "the to-do closed", func() bool { cur := again.get(todo.ID); return cur != nil && cur.DoneAt != nil })
	if got := again.told("c1x1x1"); len(got) != 1 || !strings.Contains(got[0], "Wait") {
		t.Fatalf("told %q", got)
	}
}

// A question's to-do is no task (#1852, #1909): no origin, so no app counts it among the asking conversation's tasks, and
// an agent handed it works on it as on a to-do of the owner's own. Its turn ending posts no receipt and no judgment
// closes it: the question still waits for the owner's call, who closing it tells the conversation once.
func TestAskTodoHandedToAnAgentIsNoTask(t *testing.T) {
	e := newAskTodoEnv(t, nil)
	e.f.judge = `{"verdict":"done","reason":"the options are compared"}`
	e.expire()
	todo := e.onlyAskTodo()
	ctx := context.Background()
	e.must("PUT", "/api/v1/todos/"+todo.ID+"/agents/server/a1", "")
	agent := func(status, state, text string) {
		e.sessions("server", proto.Session{SessionID: "m1", Assistant: true, Status: proto.StatusIdle},
			proto.Session{SessionID: "c1x1x1", Title: "Release chat", Assistant: true, Status: proto.StatusIdle},
			proto.Session{SessionID: "a1", Agent: "claude", Cwd: "/code/app", Status: status, State: state, LastText: text, UpdatedAt: time.Now()})
	}
	agent(proto.StatusWorking, proto.StateWorking, "")
	e.s.taskWorking(ctx, "server", "a1")
	if got, ok := e.s.taskOf(ctx, "server", "a1"); ok {
		t.Fatalf("the agent counts as working on task %+v", got)
	}
	agent(proto.StatusDone, proto.StateUnread, "Merging is safe: CI is green and the review is in.")
	e.s.taskTurnEnded(ctx, "server", "a1") // a receipt and a judgment would be done when it returns
	if cur := e.get(todo.ID); cur == nil || cur.DoneAt != nil || len(cur.Agents) != 1 {
		t.Fatalf("the to-do after the agent's turn: %+v", cur)
	}
	if kinds := feedKinds(e.s, "c1x1x1"); strings.Contains(kinds, "receipt") {
		t.Fatalf("a task receipt in the asking conversation: %s", kinds)
	}
	e.must("PATCH", "/api/v1/todos/"+todo.ID, `{"done":true}`)
	waitFor(t, "the dropped notice", func() bool { return len(e.told("c1x1x1")) > 0 })
	if got := e.told("c1x1x1"); len(got) != 1 || !strings.Contains(got[0], "without giving an answer in it") {
		t.Fatalf("told %q, want one dropped notice", got)
	}
}

// Handled on its "Can wait" row (the button of the web app's brief item, and of the Lark briefing card) ends the question as
// closing its to-do does (#1854): the to-do closes, the snapshot stops holding the question, and the conversation that
// asked is told once that it was dropped. Pressed again, it is "already handled" and tells nothing more.

// Closing it without a decision tells the conversation once that the question was dropped; closing it again after a
// reopen, or deleting it then, says nothing more.
func TestAskTodoClosedWithoutADecisionTellsOnce(t *testing.T) {
	e := newAskTodoEnv(t, nil)
	e.expire()
	todo := e.onlyAskTodo()
	e.must("PATCH", "/api/v1/todos/"+todo.ID, `{"done":true}`)
	waitFor(t, "the dropped notice", func() bool { return len(e.told("c1x1x1")) > 0 })
	got := e.told("c1x1x1")
	if len(got) != 1 || !strings.Contains(got[0], "Merge the release PR now?") || !strings.Contains(got[0], "without giving an answer in it") {
		t.Fatalf("told %q, want one dropped notice", got)
	}
	e.must("PATCH", "/api/v1/todos/"+todo.ID, `{"done":false}`)
	e.must("PATCH", "/api/v1/todos/"+todo.ID, `{"done":true}`)
	e.must("DELETE", "/api/v1/todos/"+todo.ID, "")
	time.Sleep(100 * time.Millisecond) // a second notice would have gone by now
	if got := e.told("c1x1x1"); len(got) != 1 {
		t.Fatalf("told again: %q", got)
	}
}

// Deleting it unanswered is closing it without a decision.
func TestAskTodoDeletedTellsTheConversation(t *testing.T) {
	e := newAskTodoEnv(t, nil)
	e.expire()
	todo := e.onlyAskTodo()
	e.must("DELETE", "/api/v1/todos/"+todo.ID, "")
	waitFor(t, "the dropped notice", func() bool { return len(e.told("c1x1x1")) > 0 })
	if got := e.told("c1x1x1"); len(got) != 1 || !strings.Contains(got[0], "without giving an answer in it") {
		t.Fatalf("told %q, want one dropped notice", got)
	}
}

func TestGoldenAskTodo(t *testing.T) {
	golden(t, "ask_todo.tool_result", prompts.RenderQuestionMovedToTodo(prompts.QuestionMovedToTodo{TodoID: "todo_ask_0a1b2c", Title: "Merge the release PR now?"}))
	at := time.Date(2026, 11, 8, 15, 4, 0, 0, time.UTC)
	golden(t, "ask_todo.answer_manual", renderAskAnswer(askTodo{TodoID: "todo_ask_0a1b2c", Questions: []string{"Merge the release PR now?"}, AskedAt: at},
		time.UTC, []askChoice{{Question: "Merge the release PR now?", Choice: "Merge", Reason: "CI is green"}}, false, false))
	golden(t, "ask_todo.answer_thread", renderAskAnswer(askTodo{TodoID: "todo_ask_0a1b2c", Questions: []string{"Merge the release PR now?", "Tag it?"}, AskedAt: at},
		time.UTC, []askChoice{{Choice: "Merge it, no tag"}}, true, false))
	golden(t, "ask_todo.dropped", renderAskAnswer(askTodo{TodoID: "todo_ask_0a1b2c", Questions: []string{"Merge the release PR now?"}, AskedAt: at},
		time.UTC, nil, false, true))
}
