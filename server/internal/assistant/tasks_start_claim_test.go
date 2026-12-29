package assistant

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Retry, "Use <launcher> instead", and a plan taking over the to-do share one claim (claimTaskStart, #10365).
// The first holds the start and a conflicting launcher switch is refused. Machine and launcher names are placeholders.

// errDiskFull fails a start for a reason that is not its launcher's: no health record keeps work off box after it.
var errDiskFull = errors.New("the disk is full")

// storedTodoIDPlan seeds an unstarted plan on to-do id and answers the plan's id.
func storedTodoIDPlan(t *testing.T, s *Service, id string) string {
	t.Helper()
	return saveStoredPlan(t, s, "conv1", PlanTask{Title: "Inspect", Prompt: "Inspect the logs", Machine: "box", Cwd: "/code/app",
		Launcher: "work", Permission: "bypassPermissions", ReuseTodo: id})
}

// holdLaunchers makes every launchers.list wait until release (or the test's end), so a start that fits its launcher
// (work) stays on its way meanwhile.
func holdLaunchers(t *testing.T, f *fakeHub) (release func()) {
	t.Helper()
	gate := make(chan struct{})
	f.mu.Lock()
	f.launcherGate = gate
	f.mu.Unlock()
	var once sync.Once
	release = func() { once.Do(func() { close(gate) }) }
	t.Cleanup(release)
	return release
}

// dispatchPlanBounded dispatches stored plan id, failing the test rather than hanging when it waits on a held launcher list.
func dispatchPlanBounded(t *testing.T, s *Service, id string) *TaskPlan {
	t.Helper()
	type result struct {
		p   *TaskPlan
		err error
	}
	done := make(chan result, 1)
	go func() {
		p, err := dispatchStoredPlan(context.Background(), s, id)
		done <- result{p, err}
	}()
	select {
	case r := <-done:
		if r.err != nil {
			t.Fatal(r.err)
		}
		return r.p
	case <-time.After(30 * time.Second):
		t.Fatal("dispatchPlan did not return")
		return nil
	}
}

// Retry first: while its agent is still starting, dispatching a plan with todo_id on the same to-do is refused for
// that task (the to-do is starting again already), and only the Retry's agent starts.
func TestTodoIDPlanWhileARetryIsStarting(t *testing.T) {
	s, f := launcherRetryHub(t)
	todo, _ := failOnWork(t, s, f, errDiskFull)
	plan := storedTodoIDPlan(t, s, todo.ID)
	release := holdLaunchers(t, f)
	if _, err := s.retryTask(context.Background(), todo.ID); err != nil {
		t.Fatal(err)
	}
	if !s.taskStartOnWay(todo.ID) || todoNow(s, todo.ID).DoneAt != nil {
		t.Fatalf("the Retry is not on its way: %+v", todoNow(s, todo.ID))
	}
	// Planned while it was still a failed start, the waiting plan is refused only now, and at plan time too.
	if _, err := s.reusableTodo(context.Background(), "conv1", todo.ID, PlanTask{}, false); err == nil || !strings.Contains(err.Error(), "starting again") {
		t.Fatalf("todo_id while the Retry starts: %v", err)
	}
	p := dispatchPlanBounded(t, s, plan)
	if task := p.Tasks[0]; !strings.Contains(task.Error, "starting again") {
		t.Fatalf("the plan's task started beside the Retry: %+v", task)
	}
	if n := len(startsOf(f)); n != 1 {
		t.Fatalf("%d starts before the held start went on", n)
	}
	release()
	waitFor(t, "the starts to end", func() bool { return s.taskStarting.Load() == 0 })
	if n := len(startsOf(f)); n != 2 {
		t.Fatalf("%d starts, want the failed one and the Retry's", n)
	}
	if got := todoNow(s, todo.ID); len(got.Agents) != 1 || got.DoneAt != nil {
		t.Fatalf("the to-do after the Retry: %+v", got)
	}
}

// Start first: while the plan's agent taking the to-do over is still starting, it holds the to-do's start, so a Retry
// starts nothing, and "Use claude instead" is refused (409, nothing was started on claude) rather than answered as if it
// had; only the plan's agent starts.
func TestRetryWhileATodoIDPlanIsStarting(t *testing.T) {
	s, f := launcherRetryHub(t)
	todo, _ := failOnWork(t, s, f, errDiskFull)
	plan := storedTodoIDPlan(t, s, todo.ID)
	release := holdLaunchers(t, f)
	if p := dispatchPlanBounded(t, s, plan); p.Tasks[0].Error != "" {
		t.Fatalf("the plan's task: %+v", p.Tasks[0])
	}
	if !s.taskStartOnWay(todo.ID) {
		t.Fatal("the plan taking the to-do over does not hold its start")
	}
	if _, err := s.retryTask(context.Background(), todo.ID); err != nil {
		t.Fatal(err)
	}
	status, body := serveJSON(t, s, "POST", "/api/v1/todos/"+todo.ID+"/retry", "en", `{"launcher":"claude"}`)
	if text, _ := body["error"].(string); status != 409 || !strings.Contains(text, "Nothing was started on claude") {
		t.Fatalf("Use claude instead while the plan starts: %d %v", status, body)
	}
	if n := len(startsOf(f)); n != 1 {
		t.Fatalf("%d starts before the held start went on", n)
	}
	release()
	waitFor(t, "the starts to end", func() bool { return s.taskStarting.Load() == 0 && !s.taskStartOnWay(todo.ID) })
	if n := len(startsOf(f)); n != 2 {
		t.Fatalf("%d starts, want the failed one and the plan's", n)
	}
	if last := startsOf(f)[1]; last["launcher"] != "work" {
		t.Fatalf("the plan's start %v", last)
	}
}

// Another assistant sharing the store reopened the failed start first (its Retry): the plan taking it over through
// todo_id starts nothing beside it.
func TestTodoIDPlanAfterAnotherReopenedTheFailedStart(t *testing.T) {
	_, f := launcherRetryHub(t)
	database := todoTestDB(t)
	s := newServiceOn(t, f, database)
	todo, _ := failOnWork(t, s, f, errDiskFull)
	plan := storedTodoIDPlan(t, s, todo.ID)
	open := false
	if _, err := database.EditTodo(context.Background(), todo.ID, managerstore.TodoEdit{Done: &open, Retry: true}, time.Now()); err != nil {
		t.Fatalf("the other assistant's reopen: %v", err)
	}
	p := dispatchPlanBounded(t, s, plan)
	if task := p.Tasks[0]; !strings.Contains(task.Error, "starting again") {
		t.Fatalf("the plan's task started beside the other's Retry: %+v", task)
	}
	waitFor(t, "the starts to end", func() bool { return s.taskStarting.Load() == 0 })
	if n := len(startsOf(f)); n != 1 {
		t.Fatalf("%d starts, want only the failed one", n)
	}
}

// Switching launchers while a start is on its way records no move and leaves the task available after it ends.
func TestLauncherRetryWhileAnotherStartIsOnItsWay(t *testing.T) {
	s, f := launcherRetryHub(t)
	ctx := context.Background()
	setSettings(t, s, func(v *Settings) { v.Main = "conv1"; v.MachineID = "server" })
	todo, _ := failOnWork(t, s, f, terminalRefusal(proto.CodeLauncherMissing, "work"))
	st, ok := s.claimTaskStart(todo.ID) // another start on its way
	if !ok {
		t.Fatal("claimed already")
	}
	status, body := serveJSON(t, s, "POST", "/api/v1/todos/"+todo.ID+"/retry", "zh-Hans", `{"launcher":"claude"}`)
	if text, _ := body["error"].(string); status != 409 || !strings.Contains(text, "没有改用 claude 启动") {
		t.Fatalf("Use claude instead while a start is on its way: %d %v", status, body)
	}
	if retryMoves(s, "conv1", todo.ID, "work", "claude") {
		t.Fatal("a move that never happened is in the task's history")
	}
	s.endTaskStart(todo.ID, st, proto.Session{})
	if n := len(startsOf(f)); n != 1 {
		t.Fatalf("%d starts", n)
	}
	if _, err := s.reusableTodo(ctx, "conv1", todo.ID, PlanTask{}, false); err != nil {
		t.Fatalf("todo_id once that start ended: %v", err)
	}
}
