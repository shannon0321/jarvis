package assistant

import (
	"context"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// A plan task must not start without its supervision ledger, on either the ordinary main-supervised path or a task
// leader's worker path (#5732).
func TestPlanSupervisionFailureDoesNotStart(t *testing.T) {
	for _, tc := range []struct {
		name, parent string
	}{
		{"main supervised", ""},
		{"task leader worker", "todo_leader"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := failingSupervisionStore{Store: todoTestDB(t)}
			s, f := newQuietServiceOn(t, st)
			ctx := context.Background()
			p := &TaskPlan{ID: "plan_" + randomHex(8), State: planOpen, Conversation: "conv1", Tasks: []PlanTask{{
				Title: "Check the build", Prompt: "Check the build", Machine: "box", Cwd: "/code/app",
				DoneWhen: []string{"A checked build"}, ExpectMinutes: 5, Parent: tc.parent,
			}}}
			if err := s.savePlan(ctx, p); err != nil {
				t.Fatal(err)
			}
			started, err := s.dispatchPlan(ctx, p)
			if err == nil && started.Tasks[0].Error == "" {
				waitFor(t, "the unguarded session.start", func() bool { return len(f.started()) != 0 })
			}
			if err == nil && started.Tasks[0].Error == "" {
				t.Fatalf("dispatchPlan returned no supervision failure: %+v", started.Tasks[0])
			}
			if got := len(f.started()); got != 0 {
				t.Fatalf("session.start ran %d times without a supervision ledger", got)
			}
			todos := s.todosOf(ctx, "*")
			if len(todos) != 1 || !todos[0].FailedStart() || todos[0].Supervision != nil || len(todos[0].Agents) != 0 {
				t.Fatalf("failed admission left a running unsupervised task: %+v", todos)
			}
		})
	}
}

// The start itself deliberately outlives the caller, so a definite refusal's bookkeeping must too. Unknown outcomes keep
// their separate neutral/adoption path; this is the definite coded-refusal path only (#5732).
func TestTaskStartDefiniteFailureSurvivesCallerCancellation(t *testing.T) {
	st := todoTestDB(t)
	s, f := newTaskServiceOn(t, st)
	p := &TaskPlan{ID: "plan_" + randomHex(8), State: planOpen, Conversation: "conv1", Tasks: []PlanTask{{
		Title: "Check CI", Prompt: "Check CI", Machine: "box", Cwd: "/code/app",
		DoneWhen: []string{"CI status verified"},
	}}}
	if err := s.savePlan(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.onStart = func(_ *fakeHub, _ map[string]any) { cancel() }
	f.failStart = &rpc.Error{Code: "open_elsewhere", Message: "open elsewhere"}
	started, err := s.dispatchPlan(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	id := started.Tasks[0].TodoID
	waitFor(t, "the recorded start failure", func() bool {
		todo := todoNow(s, id)
		return ctx.Err() != nil && todo.StartError != ""
	})
	todos := s.todosOf(context.Background(), "*")
	if len(todos) != 1 || !todos[0].FailedStart() || len(todos[0].Agents) != 0 {
		t.Fatalf("caller cancellation lost the failed-start bookkeeping: %+v", todos)
	}
	row, err := st.GetTodo(context.Background(), todos[0].ID)
	if err != nil || row == nil || row.DoneAt != nil || row.StartError == "" {
		t.Fatalf("the store did not record the definite failure: %+v (%v)", row, err)
	}
}
