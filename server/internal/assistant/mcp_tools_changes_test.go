package assistant

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestLeaderToolWatchDoesNotCacheStateReadFailure(t *testing.T) {
	ft := newFleetTest(t)
	s := ft.s
	ctx := context.Background()
	cursor, _ := s.mcpChanges.snapshot()
	s.mcpChanges.notify()
	ft.st.setFailSetting(errors.New("database down"))
	failed := s.sessionMCPToolsSince(ctx, "mac", "leader", false, false, cursor)
	if failed["error"] == nil || failed["revision"] != nil || failed["tools"] != nil {
		t.Fatalf("failed state read became a cacheable empty list: %+v", failed)
	}
	ft.st.setFailSetting(nil)
	// No further task-link change: retrying the unconsumed cursor must recover.
	recovered := s.sessionMCPToolsSince(ctx, "mac", "leader", false, false, cursor)
	if recovered["error"] != nil || recovered["revision"] == nil || recovered["unchanged"] == true {
		t.Fatalf("state recovery needs another link change: %+v", recovered)
	}
}

func TestLeaderToolWatchCancellationAndRestart(t *testing.T) {
	s, _ := newQuietService(t)
	cursor, changed := s.mcpChanges.snapshot()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got := s.sessionMCPToolsSince(ctx, "box", "unknown", false, false, cursor)
	if got["unchanged"] != true || got["revision"] != cursor {
		t.Fatalf("cancelled watch: %+v", got)
	}
	select {
	case <-changed:
		t.Fatal("cancellation changed rights")
	default:
	}
	other, _ := newQuietService(t)
	restarted := other.sessionMCPToolsSince(context.Background(), "box", "unknown", false, false, cursor)
	if restarted["revision"] == cursor || restarted["unchanged"] == true {
		t.Fatalf("restart did not invalidate the old cursor: %+v", restarted)
	}
}

func TestLeaderWatchRegisteredBeforeLink(t *testing.T) {
	s, _ := newQuietService(t)
	ctx := context.Background()
	todo, err := s.createTaskTodo(ctx, "Leader", "", "conv1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	cursor, _ := s.mcpChanges.snapshot()
	watchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	result := make(chan map[string]any, 1)
	go func() { result <- s.sessionMCPToolsSince(watchCtx, "box", "leader", false, false, cursor) }()
	if err := s.linkPlanAgent(ctx, PlanTask{TodoID: todo.ID, Role: roleLeader}, "box", "leader", false); err != nil {
		t.Fatal(err)
	}
	got := <-result
	if !slices.Contains(leaderToolNames(got["tools"].([]proto.Tool)), "task_review") {
		t.Fatalf("watch result: %+v", got)
	}
}

func TestTodoLinkChangesNeverWakeAssistantAndOnlyWakeSupervisorRightsChanges(t *testing.T) {
	s, _ := newQuietService(t)
	ctx := t.Context()

	asstInit := s.sessionMCPToolsSince(ctx, "box", "main-1", true, false, "")
	asstRev := asstInit["revision"].(string)
	workerInit := s.sessionMCPToolsSince(ctx, "box", "worker-1", false, false, "")
	workerRev := workerInit["revision"].(string)

	events := guardHeartbeatEvents(t)
	asstWatch := make(chan map[string]any, 1)
	go func() { asstWatch <- s.sessionMCPToolsSince(ctx, "box", "main-1", true, false, asstRev) }()
	workerWatch := make(chan map[string]any, 1)
	go func() { workerWatch <- s.sessionMCPToolsSince(ctx, "box", "worker-1", false, false, workerRev) }()
	requireWatchEvent(t, events, "wait")
	requireWatchEvent(t, events, "wait")

	todo, err := s.createTaskTodo(ctx, "Worker task", "", "main-1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.linkPlanAgent(ctx, PlanTask{TodoID: todo.ID}, "box", "worker-1", false); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.autoDoneTodo(ctx, todo.ID, "done", time.Now()); err != nil || !ok {
		t.Fatalf("close worker-only todo: %v %v", ok, err)
	}

	if got := <-asstWatch; got["unchanged"] != true {
		t.Fatalf("worker todo changes woke assistant watch: %+v", got)
	}
	if got := <-workerWatch; got["unchanged"] != true {
		t.Fatalf("worker-only todo changes woke worker watch: %+v", got)
	}
	requireWatchEvent(t, events, "heartbeat")
	requireWatchEvent(t, events, "heartbeat")

	// Real supervisor binding MUST wake the supervisor watch immediately while leaving assistant untouched.
	supTodo, err := s.createTaskTodo(ctx, "Supervised task", "", "main-1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	supInit := s.sessionMCPToolsSince(ctx, "box", "sup-1", false, false, "")
	supRev := supInit["revision"].(string)

	asstWatch2 := make(chan map[string]any, 1)
	go func() { asstWatch2 <- s.sessionMCPToolsSince(ctx, "box", "main-1", true, false, asstRev) }()
	supWatch := make(chan map[string]any, 1)
	go func() { supWatch <- s.sessionMCPToolsSince(ctx, "box", "sup-1", false, false, supRev) }()
	requireWatchEvent(t, events, "wait")
	requireWatchEvent(t, events, "wait")

	if err := s.linkPlanAgent(ctx, PlanTask{TodoID: supTodo.ID, Role: roleLeader}, "box", "sup-1", false); err != nil {
		t.Fatal(err)
	}
	supOut := <-supWatch
	if supOut["unchanged"] == true || !slices.Contains(leaderToolNames(supOut["tools"].([]proto.Tool)), "task_review") {
		t.Fatalf("supervisor binding did not grant leader tools: %+v", supOut)
	}
	if got := <-asstWatch2; got["unchanged"] != true {
		t.Fatalf("supervisor binding woke assistant watch: %+v", got)
	}
	requireWatchEvent(t, events, "heartbeat")
}
