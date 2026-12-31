package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Non-supervised to-do completion and reopening run directly without a tool approval card, while a non-main private
// space still confirms outbound changes. A timeout turns an unexpected card in direct cases into a failure.
func TestTodoCompleteAgentlessSupervisor(t *testing.T) {
	direct := func(t *testing.T, e *todoEnv, self, state, id string) (string, error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		raw, _ := json.Marshal(map[string]any{"id": id})
		return e.s.toolTodoDone(ctx, "server", self, state == "done", raw)
	}

	done := time.Now().UTC()
	for _, tc := range []struct {
		name, state, want string
		todo              Todo
	}{
		{"originating conversation without a supervision ledger", "done", "Completed: ", Todo{ID: "todo_origin", Title: "Memo", Origin: "conv1"}},
		{"another originating conversation", "done", "Completed: ", Todo{ID: "todo_other_origin", Title: "Memo", Origin: "conv2"}},
		{"unsupervised Agent", "done", "Completed: ", Todo{ID: "todo_agent", Title: "Task", Origin: "conv1", Agents: []TodoAgent{{MachineID: "server", SessionID: "agent1"}}}},
		{"planned task without supervision", "done", "Completed: ", Todo{ID: "todo_planned", Title: "Task", Origin: "conv1", PlanID: "plan_1"}},
		{"reopen", "open", "Reopened: ", Todo{ID: "todo_reopened", Title: "Memo", Origin: "conv1", DoneAt: &done, Supervision: &Supervision{Supervisor: "conv1"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newTodoEnv(t, nil)
			putTodo(e.s, tc.todo)
			res, err := direct(t, e, "conv1", tc.state, tc.todo.ID)
			if err != nil || !strings.HasPrefix(res, tc.want) {
				t.Fatalf("direct state change: %s %v", res, err)
			}
			got := todoNow(e.s, tc.todo.ID)
			if tc.state == "done" && got.DoneAt == nil || tc.state == "open" && got.DoneAt != nil {
				t.Fatalf("unexpected done state: %+v", got)
			}
			if len(e.s.pendingQuestions()) != 0 {
				t.Fatal("direct state change showed a card")
			}
		})
	}

	t.Run("health-space outbound confirmation", func(t *testing.T) {
		e := newTodoEnv(t, nil)
		e.f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Space: testSpace})
		putTodo(e.s, Todo{ID: "todo_health", Title: "Memo", Origin: "conv1"})
		shown := make(chan proto.Interaction, 1)
		go answerArchiveCard(t, e.s, false, shown)
		res, err := runJSON(t, e.s, "conv1", "todo_update", map[string]any{"id": "todo_health", "state": "done"})
		if err != nil || !strings.Contains(res, "nothing changed") {
			t.Fatalf("declined change: %s %v", res, err)
		}
		if card := <-shown; card.ToolName != "todo_update" {
			t.Fatalf("card: %+v", card)
		}
		if got := todoNow(e.s, "todo_health"); got.DoneAt != nil {
			t.Fatalf("done state changed after refusal: %+v", got)
		}
	})
}

func TestTodoUpdateRequiresTaskReviewToCloseSupervisedWork(t *testing.T) {
	s, _, todo := newSupervisedService(t)
	args := map[string]any{"id": todo.ID, "state": "done"}
	if _, err := runJSON(t, s, "conv1", "todo_update", args); err == nil ||
		!strings.Contains(err.Error(), "task_review") || !strings.Contains(err.Error(), "proof") ||
		!strings.Contains(err.Error(), "cannot") || !strings.Contains(err.Error(), "unwanted") {
		t.Fatalf("active supervised completion: %v", err)
	}
	if got := todoNow(s, todo.ID); got.DoneAt != nil || len(s.pendingQuestions()) != 0 {
		t.Fatalf("a refused completion altered the task: %+v", got)
	}
	args["done_when"], args["why"] = []string{"tests pass"}, "include the tests"
	if _, err := runJSON(t, s, "conv1", "todo_update", args); err == nil || !strings.Contains(err.Error(), "state change goes alone") {
		t.Fatalf("completion with scope edits: %v", err)
	}
	workerReportedDone(t, s, todo.ID)
	if out, err := runJSON(t, s, "conv1", "task_review", acceptByNumbers(todo.ID, 1, 2)); err != nil ||
		!strings.Contains(out, "accepted and closed") {
		t.Fatalf("task_review: %s %v", out, err)
	}
	if out, err := runJSON(t, s, "conv1", "todo_update", map[string]any{"id": todo.ID, "state": "done"}); err != nil ||
		!strings.Contains(out, "already is") {
		t.Fatalf("already closed: %s %v", out, err)
	}
}
