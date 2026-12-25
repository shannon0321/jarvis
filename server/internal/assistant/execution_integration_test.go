package assistant

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/execution"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestExecutionPauseFencesInputAndPreservesWatch(t *testing.T) {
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
	result := s.mcpCallRun(ctx, "box", "worker", "watch_register",
		json.RawMessage(`{"kind":"event","subject":"todo_id","subject_id":"todo_missing","target":"missing"}`), false)
	if result.IsError {
		t.Fatal(result)
	}
	stamp := time.Now().UTC()
	var items []proto.Item
	for i := range execution.HardLimit {
		id := fmt.Sprint(i)
		items = append(items,
			proto.Item{Seq: 2 * i, TS: stamp, Kind: proto.KindToolUse, ToolUseID: id, ToolName: "Read", ToolInput: json.RawMessage(`{"file_path":"/code/log.txt"}`)},
			proto.Item{Seq: 2*i + 1, TS: stamp, Kind: proto.KindToolResult, ToolUseID: id, Text: "unchanged"})
	}
	s.observeExecution("box", "worker", "generation", items)
	held := formatTodo(todoNow(s, task.ID))
	if held.Supervision.ControlPhase != supervision.WaitingHuman || len(held.Supervision.ExecutionPauses) != 1 {
		t.Fatalf("pause was not projected: %+v", held.Supervision)
	}
	if err := s.call(ctx, "box", DeviceSessionSend, sendParamsWithInputID("worker", "poll again", "example"), nil); err == nil {
		t.Fatal("manager admitted input while paused")
	}
	if _, err := s.SendParams(ctx, SendParams{MachineID: "box", SessionID: "worker"}); err == nil {
		t.Fatal("owner input bypassed the task gate")
	}
	if len(f.sentOnce) != 0 {
		t.Fatalf("wake escaped closed admission: %+v", f.sentOnce)
	}
	pause := held.Supervision.ExecutionPauses[0]
	input := assistantwire.ResumeExecution{Machine: pause.Machine, Session: pause.Session, At: pause.At, Raise: true}
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	post := func(role string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/todos/"+task.ID+"/execution/resume", bytes.NewReader(body))
		req.Header.Set(RoleHeader, role)
		res := httptest.NewRecorder()
		s.ServeHTTP(res, req)
		return res.Code
	}
	if res := post(roleExtension); res != http.StatusForbidden {
		t.Fatalf("extension crossed owner gate: %d", res)
	}
	if res := post(roleFull); res != http.StatusNoContent {
		t.Fatalf("resume status: %d", res)
	}
	if res := post(roleFull); res != http.StatusConflict {
		t.Fatalf("stale action status: %d", res)
	}
	current := todoNow(s, task.ID)
	if got := current.Supervision.ControlPhaseFor(current); got != supervision.WaitingExternal {
		t.Fatalf("resume touched the live watch: %s", got)
	}
	if got := current.Supervision.Control.ExecutionFor("box", "worker").Limit; got != 2*execution.HardLimit {
		t.Fatalf("raised limit = %d", got)
	}
	for range 3 {
		if err := s.conditions.Step(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.sentOnce) != 1 {
		t.Fatalf("the continued watch should wake exactly once: %+v", f.sentOnce)
	}
}
