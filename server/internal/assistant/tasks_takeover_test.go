package assistant

import (
	"context"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A handover carries on in the to-do it hands on (#6427): a new agent after the first one stopped works on the same
// to-do, not a new one; a to-do another open to-do already carries on is not continued a second time.

// stoppedAgent01 lists box's agent01 as stopped: its agent quit and its terminal stayed (tasks_close.go).
func (e *threadEnv) stoppedAgent01() {
	e.sessions("box", proto.Session{SessionID: "agent01", Title: "修发版", Status: proto.StatusOffline})
}

// newAgentOn waits for an agent other than agent01 to be linked to todo id and answers agent01's link.
func newAgentOn(t *testing.T, e *threadEnv, id string) TodoAgent {
	t.Helper()
	var old TodoAgent
	waitFor(t, "a new agent on "+id, func() bool {
		fresh := false
		for _, a := range todoNow(e.s, id).Agents {
			if a.SessionID == "agent01" {
				old = a
			} else if a.ReleasedAt == nil && a.DismissedAt == nil {
				fresh = true
			}
		}
		return fresh
	})
	return old
}

// The conversation supervising a to-do another conversation opened may run a new agent on it once its agent stopped:
// the stopped agent is let go (kept in the to-do's history, not dismissed) and no to-do is made.
func TestTaskPlanTodoIDSupervisorTakesOverAStoppedAgent(t *testing.T) {
	e := newThreadEnv(t, nil)
	e.stoppedAgent01()
	putTodo(e.s, Todo{ID: "todo_x", Title: "发版", Origin: "c1x1x1", Supervision: &Supervision{Supervisor: "m1"},
		Agents: []TodoAgent{{MachineID: "box", SessionID: "agent01"}}})
	if _, err := e.s.toolTaskPlan(context.Background(), "m1", reuseArgs("todo_x")); err != nil {
		t.Fatal(err)
	}
	old := newAgentOn(t, e, "todo_x")
	if old.ReleasedAt == nil || old.DismissedAt != nil {
		t.Fatalf("the stopped agent: %+v, want let go and kept", old)
	}
	if todoCount(e.s) != 1 {
		t.Fatalf("%d todos, want only todo_x", todoCount(e.s))
	}
}

// Plain todo_id refuses a live Agent: the refusal points at agent_send.
func TestTodoIDRefusesAWorkingAgent(t *testing.T) {
	e := newThreadEnv(t, nil) // agent01 is listed as running
	putTodo(e.s, Todo{ID: "todo_x", Title: "发版", Origin: "m1", Supervision: &Supervision{Supervisor: "m1"},
		Agents: []TodoAgent{{MachineID: "box", SessionID: "agent01"}}})
	// The refusal points at the working Agent, not only at a to-do of its own that would split the work.
	if _, err := e.s.toolTaskPlan(context.Background(), "m1", reuseArgs("todo_x")); err == nil || !strings.Contains(err.Error(), "already working on it") ||
		!strings.Contains(err.Error(), "agent_send") {
		t.Fatalf("todo_id: %v", err)
	}
	if todoCount(e.s) != 1 || len(e.f.stopped) != 0 {
		t.Fatalf("a refused plan changed things: todos=%d, stopped=%v", todoCount(e.s), e.f.stopped)
	}
}
