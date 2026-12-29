package assistant

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

func TestExpiredQuestionDeadlineStillNeedsOwnerDecision(t *testing.T) {
	for _, reversible := range []bool{true, false} {
		t.Run(map[bool]string{true: "reversible", false: "irreversible"}[reversible], func(t *testing.T) {
			database := todoTestDB(t)
			e := newAskTodoEnv(t, database)
			ix, _ := e.expireWith(askWithDefault("6h", reversible))
			todo := e.onlyAskTodo()
			e.s.sweepDecisionDeadlines(time.Now().Add(7 * time.Hour))
			a, _ := e.s.askTodoOf(context.Background(), todo.ID)
			if a.DueAt.IsZero() || !a.AnsweredAt.IsZero() {
				t.Fatalf("a deadline must only remind, not answer: %+v", a)
			}
			again := newAskTodoEnv(t, database)
			view := expiredQuestionPayload(again, todo.ID)
			if view.Ask == nil || view.DoneAt != nil || len(view.Ask.Questions[0].Options) != 2 {
				t.Fatalf("the reminded question must still offer its original choices after reload: %+v", view)
			}
			if code := answerExpiredQuestion(again, todo.ID, ix.CreatedAt, map[string]any{"option": "Wait"}); code != 200 {
				t.Fatalf("the owner must still decide an overdue question: HTTP %d", code)
			}
			waitFor(t, "the owner's complete answer is delivered", func() bool { return len(again.told("c1x1x1")) == 1 })
			rows, err := database.ListTodoDecisions(context.Background(), todo.ID, true)
			if err != nil || len(rows) != 1 || rows[0].Source != managerstore.DecisionManual || rows[0].Choice != "Wait" ||
				len(again.told("c1x1x1")) != 1 || again.get(todo.ID).DoneAt == nil {
				t.Fatalf("only the owner's decision may finish this question: rows=%+v err=%v", rows, err)
			}
		})
	}
}

func TestReopenedAskTodoManualDecisionStillReturns(t *testing.T) {
	database := todoTestDB(t)
	e := newAskTodoEnv(t, database)
	e.expire()
	todo := e.onlyAskTodo()
	path := "/api/v1/todos/" + todo.ID
	e.must(http.MethodPatch, path, `{"done":true}`)
	waitFor(t, "the drop notice", func() bool { return len(e.told("c1x1x1")) == 1 })
	e.must(http.MethodPatch, path, `{"done":false}`)
	e.must(http.MethodPost, path+"/decisions", `{"question":"Merge the release PR now?","choice":"Wait"}`)
	waitFor(t, "the reopened question to close after its manual answer", func() bool {
		return e.get(todo.ID).DoneAt != nil
	})
	if messages := e.told("c1x1x1"); len(messages) != 2 || !strings.Contains(messages[1], "Wait") {
		t.Fatalf("the explicit decision after reopening must reach the asker once: %q", messages)
	}
}
