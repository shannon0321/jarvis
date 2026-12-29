package assistant

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/prompts"
)

func askWithDefault(deadline string, reversible bool) string {
	question, label := lateAskQuestion, "Merge"
	if reversible {
		question, label = safeAskQuestion, "Compact"
	}
	return `{"default_after":"` + deadline + `","reversible":` + strconv.FormatBool(reversible) + `,"questions":[{"question":"` + question + `","recommend":"` + label + `",` +
		`"options":[{"label":"` + label + `","description":"CI is green"},{"label":"Wait"}]}]}`
}

const safeAskQuestion = "Use the compact layout now?"

func TestAskTodoDeadlineOnlyRemindsOnce(t *testing.T) {
	e := newAskTodoEnv(t, nil)
	_, text := e.expireWith(askWithDefault("6h", true))
	todo := e.onlyAskTodo()
	if !strings.Contains(text, todo.ID) || strings.Contains(text, "taken by default") {
		t.Fatalf("tool result %q", text)
	}
	now := time.Now()
	e.s.sweepDecisionDeadlines(now)
	if a, _ := e.s.askTodoOf(t.Context(), todo.ID); !a.DueAt.IsZero() {
		t.Fatal("early reminder")
	}
	e.s.sweepDecisionDeadlines(now.Add(7 * time.Hour))
	e.s.sweepDecisionDeadlines(now.Add(8 * time.Hour))
	a, _ := e.s.askTodoOf(t.Context(), todo.ID)
	if !a.DueAt.Equal(now.Add(7*time.Hour)) || !a.AnsweredAt.IsZero() || e.get(todo.ID).DoneAt != nil || len(e.told("c1x1x1")) != 0 {
		t.Fatalf("deadline changed answer or reminder: %+v", a)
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
	golden(t, "ask_todo.tool_result_overdue", prompts.RenderQuestionMovedToTodo(prompts.QuestionMovedToTodo{TodoID: "todo_ask_0a1b2c",
		Title: "Merge the release PR now?", Overdue: true}))
}
