package claude

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// finishFirstTurn completes the opening turn so the conversation is native and idle.
func finishFirstTurn(t *testing.T, f fixture, child *childFake) {
	t.Helper()
	_ = take(t, f.ctx, child.received)
	child.emit(t, `{"type":"assistant","uuid":"a0000000-0000-4000-8000-000000000101","message":{"content":[{"type":"text","text":"done"}]}}`,
		`{"type":"result","subtype":"success","result":"done"}`)
	settle(t, f)
}

// settle waits for the turn in flight to end: events are buffered in order, so idle after working is its end.
func settle(t *testing.T, f fixture) {
	t.Helper()
	f.next(t, "runtime.sessions", has(`"status":"working"`))
	f.next(t, "runtime.sessions", has(`"status":"idle"`))
}

func TestAnIdleClosedCatalogSessionResumesOnTheNewModel(t *testing.T) {
	t.Parallel()
	f := catalogFixture(t, nil)
	old := f.start(t, "hello", nil)
	finishFirstTurn(t, f, old)
	f.call(t, "session.modes", map[string]any{"session_id": sid, "model": "example-long"}, nil)
	next := take(t, f.ctx, f.process)
	argv := strings.Join(next.spec.Args, " ")
	if !strings.Contains(argv, "--resume "+sid) || !strings.Contains(argv, "--model example-long") ||
		strings.Contains(argv, "--effort") || strings.Contains(argv, "--session-id") {
		t.Fatalf("relaunch argv %q", argv)
	}
	f.next(t, "runtime.sessions", has(`"model":"example-long"`, `"status":"idle"`))
	f.call(t, "session.send", map[string]any{"session_id": sid, "text": "continue"}, nil)
	if msg := take(t, f.ctx, next.received); !strings.Contains(string(msg), "continue") {
		t.Fatalf("follow-up went elsewhere: %s", msg)
	}
	if _, err := old.input.Write([]byte("{}\n")); err == nil {
		t.Fatal("the replaced worker is still running")
	}
}

func TestAClosedCatalogModelChangeKeepsTheWorkerWhenRefused(t *testing.T) {
	t.Parallel()
	f := catalogFixture(t, nil)
	child := f.start(t, "hello", nil)
	_ = take(t, f.ctx, child.received)
	err := f.peer.Call(f.ctx, "session.modes", map[string]any{"session_id": sid, "model": "example-long"}, nil)
	if err == nil || !strings.Contains(err.Error(), "agent_busy") {
		t.Fatalf("busy relaunch: %v", err)
	}
	child.emit(t, `{"type":"result","subtype":"success","result":"done"}`)
	settle(t, f)
	for _, args := range []map[string]any{
		{"model": "example-long", "effort": "high"}, {"model": "other"},
	} {
		args["session_id"] = sid
		if err := f.peer.Call(f.ctx, "session.modes", args, nil); err == nil {
			t.Fatalf("refused selection accepted: %v", args)
		}
	}
	if len(f.process) != 0 {
		t.Fatal("a refused change started a worker")
	}
	f.call(t, "session.send", map[string]any{"session_id": sid, "text": "still here"}, nil)
	if msg := take(t, f.ctx, child.received); !strings.Contains(string(msg), "still here") {
		t.Fatalf("worker replaced: %s", msg)
	}
}

func TestARejectedLiveModelSwitchResumesTheIdleSession(t *testing.T) {
	t.Parallel()
	f := connect(t)
	old := f.start(t, "hello", nil)
	finishFirstTurn(t, f, old)
	done := make(chan error, 1)
	go func() {
		done <- f.peer.Call(f.ctx, "session.modes", map[string]any{"session_id": sid, "model": "example-custom"}, nil)
	}()
	var control struct {
		ID string `json:"request_id"`
	}
	if err := json.Unmarshal(take(t, f.ctx, old.received), &control); err != nil || control.ID == "" {
		t.Fatalf("control %v", err)
	}
	old.emit(t, fmt.Sprintf(`{"type":"control_response","response":{"subtype":"error","request_id":%q,"error":"unknown model"}}`, control.ID))
	next := take(t, f.ctx, f.process)
	if err := take(t, f.ctx, done); err != nil {
		t.Fatal(err)
	}
	argv := strings.Join(next.spec.Args, " ")
	if !strings.Contains(argv, "--resume "+sid) || !strings.Contains(argv, "--model example-custom") || !strings.Contains(argv, "--effort high") {
		t.Fatalf("relaunch argv %q", argv)
	}
}
