package assistant

import (
	"context"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
)

// #11553: a plan's task that takes a to-do over (task_plan continues, or its todo_id) starts a new round of the
// to-do's supervision: the earlier round's verdict is history, and its rework rounds no longer count against the new
// Agent.
func TestTodoIDTakeoverStartsANewSupervisionRound(t *testing.T) {
	e := newThreadEnv(t, nil)
	e.stoppedAgent01()
	accepted := TaskReview{At: time.Now().Add(-time.Hour), Verdict: reviewAccepted, Note: "Released 1.2"}
	reopened := accepted.At.Add(time.Minute)
	putTodo(e.s, Todo{ID: "todo_x", Title: "发版", Origin: "m1", ReopenedAt: &reopened,
		Supervision: &Supervision{Supervisor: "m1", State: reviewRework, Round: 2, Reviews: []TaskReview{accepted}},
		Agents:      []TodoAgent{{MachineID: "box", SessionID: "agent01"}}})
	if _, err := e.s.toolTaskPlan(context.Background(), "m1", reuseArgs("todo_x")); err != nil {
		t.Fatal(err)
	}
	newAgentOn(t, e, "todo_x")
	got := todoNow(e.s, "todo_x")
	if got.Supervision.State != "" || got.Supervision.Round != 0 {
		t.Fatalf("the takeover's new Agent works under the earlier round: %+v", got.Supervision)
	}
	if len(got.Supervision.Reviews) != 1 || got.Supervision.Reviews[0].Verdict != reviewAccepted {
		t.Fatalf("the earlier acceptance left the history: %+v", got.Supervision.Reviews)
	}
}

func TestTodoIDTakeoverKeepsTheOpenReworkBudgetAndQuestion(t *testing.T) {
	e := newThreadEnv(t, nil)
	e.stoppedAgent01()
	at := time.Now().Add(-time.Hour)
	question := &supervision.Escalation{At: at, Kind: "question", From: "m1", ReworkRound: 10, Text: "Keep reworking?"}
	putTodo(e.s, Todo{ID: "todo_x", Title: "Verify the integration", Origin: "m1",
		Supervision: &Supervision{Supervisor: "m1", State: supervision.MainCloseout, Round: 10,
			Reviews: []TaskReview{{At: at, Verdict: supervision.MainCloseout}}, Escalation: question},
		Agents: []TodoAgent{{MachineID: "box", SessionID: "agent01"}}})
	if _, err := e.s.toolTaskPlan(t.Context(), "m1", reuseArgs("todo_x")); err != nil {
		t.Fatal(err)
	}
	newAgentOn(t, e, "todo_x")
	current := todoNow(e.s, "todo_x")
	if current.Supervision.Round != 10 || current.Supervision.Escalation == nil || !current.Supervision.Escalation.At.Equal(at) {
		t.Fatalf("a replacement worker bypassed the rework budget or owner hold: %+v", current.Supervision)
	}
}

// More work sent to an accepted task's Agent reopens the task, and a reopened to-do is at work: its acceptance is
// history, so what the Agent does now is supervised and accepted anew.
func TestMoreWorkForAnAcceptedTaskIsSupervisedAgain(t *testing.T) {
	s, f, accepted := acceptedPlanTask(t, nil)
	if err := sendTo(t, s, "send", "conv1", "Also attach the dark screenshot"); err != nil {
		t.Fatal(err)
	}
	longTurn(s, f, "working", "")
	waitFor(t, "the reopen", func() bool { return todoNow(s, accepted.ID).DoneAt == nil })
	got := todoNow(s, accepted.ID)
	if got.Supervision.State != "" || got.Supervision.LastReview().Verdict != reviewAccepted {
		t.Fatalf("the reopened task still counts as accepted: %+v", got.Supervision)
	}
}
