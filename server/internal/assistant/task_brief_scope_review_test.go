package assistant

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestTaskScopePersistsInvalidatedReview(t *testing.T) {
	database := todoTestDB(t)
	s, _, todo := newSupervisedServiceOn(t, database)
	ctx := context.Background()
	brief, err := s.ensureTaskBrief(ctx, todo)
	if err != nil {
		t.Fatal(err)
	}
	prior := TaskReview{At: time.Now().Add(-time.Hour), Verdict: reviewAccepted, Note: "Earlier report accepted"}
	if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool {
		v.State, v.Reviews = reviewAccepted, []TaskReview{prior}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	todo = todoNow(s, todo.ID)
	if _, err := s.applyScope(ctx, todo, scopeChange{
		By: "conv1", Why: "The task now includes implementation",
		DoneWhen: append(slices.Clone(brief.Criteria), "An additional regression test passes"), Effects: []string{},
	}); err != nil {
		t.Fatal(err)
	}
	rows, err := database.ListTodoSupervision(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.TodoID != todo.ID {
			continue
		}
		v := supervisionFromRow(row)
		if v.State != "" || len(v.Reviews) != 1 || v.Reviews[0].Verdict != reviewAccepted ||
			len(v.DoneWhen) != len(brief.Criteria)+1 {
			t.Fatalf("persisted supervision still uses the old acceptance: %+v", v)
		}
		return
	}
	t.Fatal("the task's supervision row was not persisted")
}

func TestTodoUpdateScopeRestoresMainSupervision(t *testing.T) {
	s, f := newQuietServiceOn(t, todoTestDB(t))
	ctx := context.Background()
	secretary(f)
	if _, err := runJSON(t, s, "conv1", "agent_send", map[string]any{
		"session_id": "sec00001", "text": "go on", "task": map[string]any{"title": "Investigate a regression",
			"done_when": []string{"The investigation report is delivered"}, "expect_minutes": 30},
	}); err != nil {
		t.Fatal(err)
	}
	todo := onlyTodo(s)
	agent := todo.Agents[0]
	turn := func(status, reply string) {
		state := proto.StateUnread
		if status == proto.StatusWorking {
			state = proto.StateWorking
		}
		f.setSessions(agent.MachineID, proto.Session{
			SessionID: agent.SessionID, MachineID: agent.MachineID, Cwd: "/code/desk", Agent: "claude",
			Status: status, State: state, LastText: reply, UpdatedAt: time.Now(),
		})
		if status == proto.StatusWorking {
			s.taskWorking(ctx, agent.MachineID, agent.SessionID)
		} else {
			s.taskTurnEnded(ctx, agent.MachineID, agent.SessionID)
		}
	}
	f.pageTurns = true
	f.judge = `{"verdict":"done","reason":"Investigation complete"}`
	f.setItems(text("assistant", "The investigation report is complete"))
	turn(proto.StatusWorking, "")
	turn(proto.StatusDone, "The investigation report is complete")
	waitFor(t, "the original review message", func() bool { return len(f.noticesTo("conv1")) == 1 })
	if _, err := runJSON(t, s, "conv1", "task_review", map[string]any{
		"todo_id": todo.ID,
		"accept": map[string]any{"evidence": []map[string]any{{
			"criterion": 1, "proof": "The investigation report is complete",
		}}},
	}); err != nil {
		t.Fatal(err)
	}
	if got := todoNow(s, todo.ID); got.DoneAt == nil {
		t.Fatal("the original task was not accepted and closed")
	}
	if err := s.reopenTodo(ctx, todo.ID); err != nil {
		t.Fatal(err)
	}
	todo = todoNow(s, todo.ID)
	if _, err := runJSON(t, s, "conv1", "todo_update", map[string]any{
		"id": todo.ID, "why": "Cover the regression.", "done_when": append(slices.Clone(todo.Supervision.DoneWhen), "An additional regression test passes"), "effects": []string{},
	}); err != nil {
		t.Fatal(err)
	}
	if v := todoNow(s, todo.ID).Supervision; v.State != "" || len(v.Reviews) != 1 {
		t.Fatalf("todo_update retained the old terminal state or discarded history: %+v", v)
	}
	f.judge = `{"verdict":"not_done","reason":"The new regression test is pending"}`
	f.setItems(text("user", "Implement the follow-up"), text("assistant", "The regression test is still pending"))
	turn(proto.StatusWorking, "")
	turn(proto.StatusDone, "The regression test is still pending")
	waitFor(t, "the new main supervision message", func() bool { return len(f.noticesTo("conv1")) == 2 })
	if got := f.noticesTo("conv1")[1]; !strings.Contains(got, todo.ID) ||
		!strings.Contains(got, "The regression test is still pending") {
		t.Fatalf("main did not receive the new unfinished work: %s", got)
	}
	if len(conversationStarts(f)) != 0 {
		t.Fatal("the follow-up started an unrelated conversation")
	}
}
