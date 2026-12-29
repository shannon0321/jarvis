package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestClosedTaskSettlesOnlyItsStoppedLegacyGoal(t *testing.T) {
	s, _, _ := newSupervisedService(t)
	start := time.Unix(1_800_000_000, 0).UTC()
	done := start.Add(time.Minute)
	criteria := []string{"Run the\nregression tests"}
	goal := &proto.GoalInfo{Objective: strings.Join(strings.Fields(prompts.RenderTaskGoal(criteria)), " "), Status: proto.GoalActive, UpdatedAt: start}
	for _, spec := range []struct{ id, verdict string }{{"accepted", managerstore.DoneByReview}, {"cancelled", managerstore.DoneByCancelled}, {"working", managerstore.DoneByReview}, {"unrelated", managerstore.DoneByReview}, {"new-goal", managerstore.DoneByReview}, {"claude", managerstore.DoneByReview}} {
		putTodo(s, Todo{ID: spec.id, CreatedAt: start, DoneAt: &done, DoneBy: spec.verdict,
			Agents: []TodoAgent{{MachineID: "box", SessionID: spec.id}}, Supervision: &Supervision{DoneWhen: criteria}})
	}
	putTodo(s, Todo{ID: "follow-up", CreatedAt: done.Add(time.Second),
		Agents: []TodoAgent{{MachineID: "box", SessionID: "accepted"}}})
	other, later := *goal, *goal
	other.Objective = "My own goal"
	later.UpdatedAt = done.Add(time.Second)
	rows := []proto.Session{
		{SessionID: "accepted", Agent: "codex", Status: proto.StatusIdle, Goal: goal},
		{SessionID: "cancelled", Agent: "codex", Status: proto.StatusIdle, Goal: goal},
		{SessionID: "working", Agent: "codex", Status: proto.StatusWorking, Goal: goal},
		{SessionID: "unrelated", Agent: "codex", Status: proto.StatusIdle, Goal: &other},
		{SessionID: "new-goal", Agent: "codex", Status: proto.StatusIdle, Goal: &later},
		{SessionID: "claude", Agent: "claude", Status: proto.StatusIdle, Goal: goal},
	}
	s.settleClosedTaskGoals("box", rows)
	if rows[0].Goal.Status != proto.GoalComplete || !rows[0].Goal.UpdatedAt.Equal(done) || rows[1].Goal != nil ||
		rows[2].Goal != goal || rows[3].Goal != &other || rows[4].Goal != &later || rows[5].Goal.Status != proto.GoalComplete || goal.Status != proto.GoalActive {
		t.Fatalf("unexpected goal projections: %+v %+v %+v %+v %+v", rows[0].Goal, rows[1].Goal, rows[2].Goal, rows[3].Goal, rows[4].Goal)
	}
}

// Cancellation is its own outcome in the API even though older rows store it as done_by=cancelled and newer clients
// still need done_by=review for compatibility (#5732).
func TestCancelledTodoCarriesItsTimeAndReason(t *testing.T) {
	s, _, todo := newSupervisedService(t)
	raw, _ := json.Marshal(withTodo(todo.ID, closeTaskArgs("unwanted", "用户改期，不再本轮做")))
	if _, err := s.runTool(context.Background(), "server", "conv1", "task_review", raw); err != nil {
		t.Fatal(err)
	}
	stored := todoNow(s, todo.ID)
	if stored.DoneBy != managerstore.DoneByCancelled || stored.DoneAt == nil {
		t.Fatalf("stored cancellation = %+v", stored)
	}
	got := listedTodos(t, s)[todo.ID]
	if got["done_by"] != managerstore.DoneByReview || got["cancelled_reason"] != "用户改期，不再本轮做" {
		t.Fatalf("listed cancellation = %+v", got)
	}
	if got["cancelled_at"] == nil || got["cancelled_at"] != got["done_at"] {
		t.Fatalf("cancelled_at %v, done_at %v", got["cancelled_at"], got["done_at"])
	}
}

// Legacy rows predate the stored completion marker: their supervision verdict still has to project the additive
// cancellation fields at the API boundary, including the existing review-note fallback (#5732).
func TestLegacyCancelledTodoCarriesItsTimeAndReason(t *testing.T) {
	s, _, _ := newSupervisedService(t)
	done := time.Date(2026, 11, 10, 8, 0, 0, 0, time.UTC)
	putTodo(s, Todo{ID: "legacy_cancelled", Title: "旧方案停止", Origin: "conv1", DoneAt: &done, DoneBy: managerstore.DoneByReview,
		Supervision: &Supervision{Supervisor: "conv1", State: reviewCancelled,
			Reviews: []TaskReview{{Verdict: reviewCancelled, Note: "由新方案接手"}}}})
	got := listedTodos(t, s)["legacy_cancelled"]
	if got["done_by"] != managerstore.DoneByReview || got["cancelled_reason"] != "由新方案接手" {
		t.Fatalf("legacy listed cancellation = %+v", got)
	}
	if got["cancelled_at"] == nil || got["cancelled_at"] != got["done_at"] {
		t.Fatalf("legacy cancelled_at %v, done_at %v", got["cancelled_at"], got["done_at"])
	}
}

// Reopening clears the completion marker but deliberately retains the supervision ledger. A later explicit completion
// must win over that old cancelled verdict; only a compatible legacy review marker may use the verdict as cancellation.
func TestCancelledReopenedAndCompletedIsNotCancelled(t *testing.T) {
	for _, tc := range []struct {
		name   string
		doneBy string
		finish func(*testing.T, *Service, string)
	}{
		{name: "user", doneBy: "", finish: func(t *testing.T, s *Service, id string) {
			done := true
			if _, err := s.editTodo(context.Background(), id, managerstore.TodoEdit{Done: &done}); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "automatic", doneBy: managerstore.DoneByAuto, finish: func(t *testing.T, s *Service, id string) {
			if ok, err := s.autoDoneTodo(context.Background(), id, "finished after reopening", time.Now()); err != nil || !ok {
				t.Fatalf("automatic completion: ok %v, err %v", ok, err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, todo := newSupervisedService(t)
			raw, _ := json.Marshal(withTodo(todo.ID, closeTaskArgs("unwanted", "先取消")))
			if _, err := s.runTool(context.Background(), "server", "conv1", "task_review", raw); err != nil {
				t.Fatal(err)
			}
			reopen := false
			if _, err := s.editTodo(context.Background(), todo.ID, managerstore.TodoEdit{Done: &reopen}); err != nil {
				t.Fatal(err)
			}
			if cur := todoNow(s, todo.ID); cur.DoneAt != nil || cur.DoneBy != "" || cur.Supervision.State != "" || cur.Supervision.LastReview().Verdict != reviewCancelled {
				t.Fatalf("the reopen fixture did not retain only the old supervision verdict: %+v", cur)
			}
			tc.finish(t, s, todo.ID)
			stored := todoNow(s, todo.ID)
			if stored.DoneAt == nil || stored.DoneBy != tc.doneBy {
				t.Fatalf("completion after reopening = %+v", stored)
			}
			if stored.Cancelled() {
				t.Errorf("the old cancelled verdict reclassified the new %s completion", tc.name)
			}
			got := listedTodos(t, s)[todo.ID]
			if got["cancelled_at"] != nil {
				t.Errorf("the API derived a stale cancelled_at after %s completion: %+v", tc.name, got)
			}
			if doneBy, _ := got["done_by"].(string); doneBy != tc.doneBy {
				t.Errorf("the API rewrote done_by after %s completion: got %q, want %q", tc.name, doneBy, tc.doneBy)
			}
		})
	}
}
