package assistant

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
)

// asksForAStart reports whether the apps show to-do id as a failed start that waits for the owner.
func asksForAStart(s *Service, id string) bool {
	v := projectedView(listedTodo{Todo: todoNow(s, id)}, time.Now())
	return v.Section == assistantwire.TodoListSectionNeedsYou && v.Reason == assistantwire.TodoReasonFailedStart
}

// An Agent sent to a to-do whose start failed has started it: from the same write on nothing asks the owner to start it
// again, also after a restart, and a Retry from a page that still showed the question brings no second Agent.
func TestAnAgentSentToAFailedStartTakesItUp(t *testing.T) {
	for _, withStore := range []bool{false, true} {
		t.Run(map[bool]string{false: "memory", true: "store"}[withStore], func(t *testing.T) {
			s, f, st := failedStartReviewService(t, withStore)
			todo := reviewTestTask(t, s, f, nil, errors.New("synthetic start failure"))
			if !asksForAStart(s, todo.ID) {
				t.Fatalf("precondition: the failed start waits for the owner: %+v", todoNow(s, todo.ID))
			}
			starts, id := startsSoFar(f), idleHelper(s, f, todo)
			if res, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": id, "text": "take it over",
				"task": map[string]any{"todo_id": todo.ID}}); err != nil || !strings.Contains(res, "now a member of to-do "+todo.ID) {
				t.Fatalf("join: %q %v", res, err)
			}
			check := func(when string) {
				t.Helper()
				got := todoNow(s, todo.ID)
				if got.StartError != "" || got.StartFailedAt != nil || got.ReopenedAt == nil || asksForAStart(s, todo.ID) {
					t.Fatalf("%s the to-do still reads as a failed start: %+v", when, got)
				}
				if on, ok := s.openTodoOfAgent("mac", id); !ok || on.ID != todo.ID {
					t.Fatalf("%s the Agent works on %q", when, on.ID)
				}
			}
			check("after the send")
			if database, ok := st.(*db.DB); ok {
				if row, err := database.GetTodo(context.Background(), todo.ID); err != nil || row.StartError != "" || row.StartFailedAt != nil || row.ReopenedAt == nil {
					t.Fatalf("stored = %+v, %v", row, err)
				}
				reloadTodos(t, s)
				check("after a restart")
			}
			if status, body := serveJSON(t, s, "POST", "/api/v1/todos/"+todo.ID+"/retry", "en", "{}"); status != 200 {
				t.Fatalf("a late Retry: %d %v", status, body)
			}
			if got := startsSoFar(f); got != starts || len(todoWorkingMembers(todoNow(s, todo.ID))) != 1 {
				t.Fatalf("a late Retry started another Agent: %d starts, then %d", starts, got)
			}
		})
	}
}

// A first message that does not go takes the Agent off the to-do again. Nobody is on it then, so its failed start is back:
// it must not wait in silence.
func TestAFailedStartIsBackWhenTheSendThatTookItUpDidNotGo(t *testing.T) {
	s, f, _ := failedStartReviewService(t, false)
	todo := reviewTestTask(t, s, f, nil, errors.New("synthetic start failure"))
	reason, id := todoNow(s, todo.ID).StartError, idleHelper(s, f, todo)
	f.mu.Lock()
	f.failSend = errors.New("synthetic send failure")
	f.mu.Unlock()
	if _, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": id, "text": "take it over",
		"task": map[string]any{"todo_id": todo.ID}}); err == nil || !strings.Contains(err.Error(), "it did not join the to-do") {
		t.Fatalf("precondition: the send does not go: %v", err)
	}
	if got := todoNow(s, todo.ID); got.StartError != reason || !asksForAStart(s, todo.ID) || todoHasActiveAgent(got) {
		t.Fatalf("the to-do nobody works on: %+v", got)
	}
}

// Somebody took the to-do while its start still waited for room on the computer: the start is dropped, whether it would go
// now or has waited too long. It brings no second Agent, and no question to the owner.
func TestAQueuedStartEndsWhenAnAgentTakesTheTodo(t *testing.T) {
	for name, tc := range map[string]struct {
		attempts int
		waited   time.Duration
	}{"would go now": {attempts: 1, waited: time.Minute}, "waited too long": {attempts: admissionQueueMaxAttempts, waited: admissionQueueMaxWait + time.Minute}} {
		t.Run(name, func(t *testing.T) {
			s, f, d := admissionHub(t)
			busyOverloaded(d)
			p, todo := queuedStart(t, s, "busy")
			if err := s.patchPlanTask(t.Context(), p.ID, 0, func(pt *PlanTask) {
				pt.Queue.Attempt, pt.Queue.QueuedAt, pt.Queue.NextAt = tc.attempts, time.Now().Add(-tc.waited), time.Now().Add(-time.Second)
			}); err != nil {
				t.Fatal(err)
			}
			if err := s.linkTodoAgent(t.Context(), todo.ID, "idle", "helper-1", "", "/code/web", "claude"); err != nil {
				t.Fatal(err)
			}
			busyHealthy(d)
			s.sweepAdmissionQueue(t.Context())
			waitFor(t, "no start on its way", func() bool { return s.taskStarting.Load() == 0 })
			loaded, err := s.loadPlan(t.Context(), p.ID)
			if err != nil || loaded.Tasks[0].Queue != nil || loaded.Tasks[0].Error != "" {
				t.Fatalf("the start still waits, or failed: %+v, %v", loaded.Tasks[0], err)
			}
			if got := todoNow(s, todo.ID); got.FailedStart() || len(taskStartMachines(f)) != 0 || strings.Contains(feedKinds(s, "conv1"), "receipt") {
				t.Fatalf("starts %v, to-do %+v", taskStartMachines(f), got)
			}
		})
	}
}

// The same for a start already on its way to the computer when somebody took the to-do.
func TestAStartThatFailsAfterAnAgentTookTheTodoIsNoFailedStart(t *testing.T) {
	s, f, _ := failedStartReviewService(t, false)
	f.mu.Lock()
	f.onStart = func(*fakeHub, map[string]any) {
		f.mu.Unlock() // the fake calls this with its lock held, and linking asks it for sessions
		defer f.mu.Lock()
		if err := s.linkTodoAgent(context.Background(), onlyTodo(s).ID, "mac", "helper-1", "", "/code/web", "claude"); err != nil {
			t.Error(err)
		}
	}
	f.failStart = errors.New("synthetic start failure")
	f.mu.Unlock()
	raw := map[string]any{"title": "fix the login crash", "prompt": "fix it", "role": "worker", "machine": "box", "cwd": "/code/app", "done_when": []string{"a test covers it"}}
	if _, err := runJSON(t, s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{raw}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the start's end", func() bool { return startsSoFar(f) == 1 && s.taskStarting.Load() == 0 })
	todo := onlyTodo(s)
	if on, ok := s.openTodoOfAgent("mac", "helper-1"); todo.FailedStart() || asksForAStart(s, todo.ID) || !ok || on.ID != todo.ID {
		t.Fatalf("the Agent works on %q, to-do %+v", on.ID, todo)
	}
}

// An Agent that is only in the to-do's workspace was not put on it: the start that failed still waits for the owner.
func TestAWorkspacesAgentLeavesAFailedStart(t *testing.T) {
	todoStores(t, func(t *testing.T, e *todoEnv, database *db.DB) {
		todo := e.create("Release")
		if err := e.s.failTodo(t.Context(), todo.ID, "synthetic start failure"); err != nil {
			t.Fatal(err)
		}
		link := func(session, source string) {
			t.Helper()
			if err := e.s.linkTodoAgentWithSource(t.Context(), todo.ID, "m1", session, "", "/code/web", "claude", "", source, ""); err != nil {
				t.Fatal(err)
			}
			if database != nil {
				reloadTodos(t, e.s)
			}
		}
		link("bystander", "space")
		if got := todoNow(e.s, todo.ID); !got.FailedStart() || got.StartFailedAt == nil {
			t.Fatalf("an Agent in the workspace ended it: %+v", got)
		}
		link("worker", "manual")
		if got := todoNow(e.s, todo.ID); got.FailedStart() || got.StartFailedAt != nil || got.ReopenedAt == nil {
			t.Fatalf("the Agent put on it did not: %+v", got)
		}
	})
}
