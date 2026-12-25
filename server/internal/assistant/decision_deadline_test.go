package assistant

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// Decision deadlines (#3127, decision_deadline.go): a decision for the owner may carry a recommended default and a
// deadline; past it unanswered, a reversible one takes the default and records so on its to-do, one that cannot be
// undone is only reminded. Without a deadline nothing changes. All ids are placeholders.

// ---- ask_user ----

// askWithDefault describes a native question with decision metadata. The question of an irreversible one has risky words (merge,
// release: Persona never takes it by default); the reversible one has none.
func askWithDefault(deadline string, reversible bool) string {
	question, label := lateAskQuestion, "Merge"
	if reversible {
		question, label = safeAskQuestion, "Compact"
	}
	return `{"default_after":"` + deadline + `","reversible":` + strconv.FormatBool(reversible) + `,"questions":[{"question":"` + question + `","recommend":"` + label + `",` +
		`"options":[{"label":"` + label + `","description":"CI is green"},{"label":"Wait"}]}]}`
}

const safeAskQuestion = "Use the compact layout now?"

// A reversible question whose deadline is after the card's wait becomes a to-do as before; at the deadline the sweep
// records the default on it, closes it and tells the asking conversation it was taken by default.
func TestAskTodoTakesTheDefaultAtALaterDeadline(t *testing.T) {
	e := newAskTodoEnv(t, nil)
	_, text := e.expireWith(askWithDefault("6h", true))
	if !strings.Contains(text, "taken by default") || !strings.Contains(text, "new message") {
		t.Fatalf("tool result %q", text)
	}
	todo := e.onlyAskTodo()
	e.s.sweepDecisionDeadlines(time.Now())
	if cur := e.get(todo.ID); cur == nil || cur.DoneAt != nil {
		t.Fatal("closed before its deadline")
	}
	e.s.sweepDecisionDeadlines(time.Now().Add(7 * time.Hour))
	waitFor(t, "the to-do closed", func() bool { cur := e.get(todo.ID); return cur != nil && cur.DoneAt != nil })
	got := e.told("c1x1x1")
	if len(got) != 1 || !strings.Contains(got[0], "your recommended options were taken by default") || !strings.Contains(got[0], "Compact") {
		t.Fatalf("told %q", got)
	}
	e.s.sweepDecisionDeadlines(time.Now().Add(8 * time.Hour))
	if got := e.told("c1x1x1"); len(got) != 1 {
		t.Fatalf("told twice: %q", got)
	}
}

// On the store the default is a decision on the question's to-do, saying it was taken at the deadline.
func TestAskTodoDefaultIsADecision(t *testing.T) {
	database := todoTestDB(t)
	e := newAskTodoEnv(t, database)
	e.expireWith(askWithDefault("6h", true))
	todo := e.onlyAskTodo()
	e.s.sweepDecisionDeadlines(time.Now().Add(7 * time.Hour))
	waitFor(t, "the to-do closed", func() bool { cur := e.get(todo.ID); return cur != nil && cur.DoneAt != nil })
	list, err := database.ListTodoDecisions(context.Background(), todo.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Choice != "Compact" || list[0].Source != db.DecisionAgent || !strings.Contains(list[0].Reason, "到期按默认执行") {
		t.Fatalf("decisions %+v", list)
	}
	if got := e.told("c1x1x1"); len(got) != 1 {
		t.Fatalf("told %q", got)
	}
}

// Without a deadline an expired question waits as a to-do however long, as before.
func TestAskTodoWithoutDeadlineWaits(t *testing.T) {
	e := newAskTodoEnv(t, nil)
	e.expire()
	todo := e.onlyAskTodo()
	e.s.sweepDecisionDeadlines(time.Now().Add(29 * 24 * time.Hour))
	if cur := e.get(todo.ID); cur == nil || cur.DoneAt != nil {
		t.Fatal("closed")
	}
	if got := e.told("c1x1x1"); len(got) != 0 {
		t.Fatalf("told %q", got)
	}
}

func TestGoldenDecisionDeadline(t *testing.T) {
	at := time.Date(2026, 11, 8, 15, 4, 0, 0, time.UTC)
	golden(t, "ask_todo.tool_result_default_later", prompts.RenderQuestionMovedToTodo(prompts.QuestionMovedToTodo{TodoID: "todo_ask_0a1b2c",
		Title: "Merge the release PR now?", DefaultAt: "11-08 21:04"}))
	golden(t, "ask_todo.tool_result_overdue", prompts.RenderQuestionMovedToTodo(prompts.QuestionMovedToTodo{TodoID: "todo_ask_0a1b2c",
		Title: "Merge the release PR now?", Overdue: true}))
	golden(t, "ask_todo.tool_result_defaulted", prompts.RenderQuestionDefaulted(prompts.QuestionDefaulted{Deadline: "11-08 16:04",
		TodoID: "todo_ask_0a1b2c", Choices: []prompts.AskTodoChoice{{Question: "Merge the release PR now?", Choice: "Merge"}}}))
	golden(t, "ask_todo.answer_default", renderAskDefault(askTodo{TodoID: "todo_ask_0a1b2c", Questions: []string{"Merge the release PR now?"},
		AskedAt: at, Deadline: at.Add(6 * time.Hour)}, time.UTC, []askChoice{{Question: "Merge the release PR now?", Choice: "Merge"}}))
}
