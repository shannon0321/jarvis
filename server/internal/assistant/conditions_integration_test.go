package assistant

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestConditionMCPQuiescesAnAttachedTaskAndWakesItsSessionOnce(t *testing.T) {
	ctx := t.Context()
	s, f := newQuietServiceOn(t, todoTestDB(t))
	f.setSessions("box", proto.Session{MachineID: "box", SessionID: "worker", Status: proto.StatusIdle})
	task, err := s.createTodo(ctx, "Build preview", "", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.linkTodoAgent(ctx, task.ID, "box", "worker", "Worker", "/code", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.superviseTodo(ctx, task.ID, "conv1", nil, 0); err != nil {
		t.Fatal(err)
	}
	tools, _, err := s.sessionMCPToolsChecked(ctx, "box", "worker", false, false)
	if err != nil || !slices.ContainsFunc(tools, func(tool proto.Tool) bool { return tool.Name == "watch_register" }) {
		t.Fatalf("the channel did not advertise the watch tool: %v, %v", tools, err)
	}
	result := s.mcpCallRun(ctx, "box", "worker", "watch_register",
		json.RawMessage(`{"kind":"event","subject":"todo_id","subject_id":"todo_missing","target":"missing"}`), false)
	if result.IsError {
		t.Fatal(result)
	}
	var watch assistantwire.WatchSummary
	if err := json.Unmarshal([]byte(result.Content[0].Text), &watch); err != nil || watch.ID == "" {
		t.Fatalf("watch result %s: %v", result.Content[0].Text, err)
	}
	held, ok := s.todoNow(task.ID)
	if !ok || held.Supervision.ControlPhaseFor(held) != supervision.WaitingExternal {
		t.Fatalf("the live watch does not hold its task: %+v", held.Supervision)
	}
	projected := s.withConditions(ctx, formatTodo(held))
	if projected.Conditions == nil || len(projected.Conditions.Watches) != 1 {
		t.Fatalf("card missed the live watch: %+v", projected.Conditions)
	}
	stop := superviseSignal{Todo: task.ID, Kind: sigWorkerStopped, Key: "last-turn", At: time.Now(), Machine: "box", Session: "worker"}
	s.queueSignal(stop)
	s.supervise.mu.Lock()
	_, queued := s.supervise.Pending[stop.id()]
	s.supervise.mu.Unlock()
	if queued {
		t.Fatal("a stop during a condition wait entered the supervisor outbox")
	}
	if stop.currentEpoch(held) || len(watchSignals(held, nil, time.Now().Add(time.Hour))) != 0 || len(f.notices()) != 0 || len(f.sentOnce) != 0 {
		t.Fatalf("worker or supervisor admitted during wait: %v, %v", f.notices(), f.sentOnce)
	}
	for range 3 {
		if err := s.conditions.Step(ctx); err != nil {
			t.Fatal(err)
		}
	}
	current := todoNow(s, task.ID)
	if current.Supervision.ControlPhaseFor(current) != supervision.Running {
		t.Fatalf("the delivered watch still holds its task: %+v", current.Supervision)
	}
	if len(f.sentOnce) != 1 || f.sentOnce[0]["session_id"] != "worker" || f.sentOnce[0]["client_msg_id"] != watch.ID || len(f.notices()) != 0 {
		t.Fatalf("unexpected wake: %v, supervisor notices %v", f.sentOnce, f.notices())
	}
}
