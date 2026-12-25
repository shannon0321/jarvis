package assistant

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The owner's closed_todo_idle_close_minutes over the pass that stops the Agents of closed to-dos (tasks_close.go,
// idlereap.ClosedTodoPolicy).

// closedTodoAgent is a task opened from conv1 whose to-do closed two hours ago, its Agent s1 (edited by edit) still
// since then and seen running since then, with the owner's setting at minutes (nil: unset).
func closedTodoAgent(t *testing.T, minutes *int, edit func(*proto.Session)) (*Service, *fakeHub, Todo, taskCloseRefused, doneSeen) {
	t.Helper()
	ctx := context.Background()
	s, f := newTaskService(t)
	todo := startedTask(t, s, f)
	setSettings(t, s, func(v *Settings) { v.ClosedTodoIdleCloseMinutes = minutes })
	if ok, err := s.autoDoneTodo(ctx, todo.ID, "done", time.Time{}); err != nil || !ok {
		t.Fatalf("auto done: %v %v", ok, err)
	}
	s.tasks.outcomeRuns.Wait() // it logs through s.logf, which captureLogs replaces
	closed := time.Now().Add(-2 * time.Hour)
	todoEdit := s.todos.Edit()
	todoEdit.Item(todo.ID).DoneAt = &closed
	todoEdit.Close()
	c := idleAgent(closed)
	if edit != nil {
		edit(&c)
	}
	f.setSessions("box", c)
	return s, f, todo, taskCloseRefused{}, doneSeen{{"box", "s1"}: {Ended: closed, Running: closed}}
}

func intOf(n int) *int { return &n }

// captureLogs records what s logs.
func captureLogs(s *Service) func() []string {
	var mu sync.Mutex
	var lines []string
	s.logf = func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		lines = append(lines, fmt.Sprintf(format, args...))
	}
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(lines)
	}
}

// The setting times the stop: an Agent still for two hours stays under a three-hour setting and stops under a
// one-hour one, through session.stop with retire (its terminal and transcript stay, the to-do keeps it), logged
// with the to-do, how long it was idle and that it can be resumed.
func TestTheClosedTodoSettingTimesTheStop(t *testing.T) {
	ctx := context.Background()
	s, f, todo, refused, seen := closedTodoAgent(t, intOf(180), nil)
	logs := captureLogs(s)
	s.closeDoneTaskAgents(ctx, refused, seen)
	if got := f.retires(); len(got) != 0 {
		t.Fatalf("stopped before the owner's idle time: %v", got)
	}
	setSettings(t, s, func(v *Settings) { v.ClosedTodoIdleCloseMinutes = intOf(60) })
	s.closeDoneTaskAgents(ctx, refused, seen)
	if got := f.retires(); len(got) != 1 || got[0] != "s1" {
		t.Fatalf("not stopped past the owner's idle time: %v", got)
	}
	f.mu.Lock()
	args := f.retireArgs[0]
	f.mu.Unlock()
	if args["method"] != deviceSessionStop || args["retire"] != true {
		t.Fatalf("asked %v", args)
	}
	if a := todoNow(s, todo.ID).Agents; len(a) != 1 || a[0].SessionID != "s1" || a[0].ReleasedAt != nil {
		t.Fatalf("the to-do lost its Agent: %+v", a)
	}
	want := "closed to-do " + todo.ID + " (idle 2h0m0s, threshold 1h0m0s; transcript kept, a message resumes it): stopped agent box/s1 (its terminal stays)"
	if !slices.Contains(logs(), want) {
		t.Fatalf("no audit line %q in %q", want, logs())
	}
	if w := seen[[2]string{"box", "s1"}]; !w.Stopped || w.LastStop.IsZero() {
		t.Fatalf("the pass does not remember its stop: %+v", w)
	}
}

// 0 turns the pass off, however long the Agent has been still; unset, the built-in wait applies again.
func TestTheClosedTodoSettingTurnsThePassOff(t *testing.T) {
	ctx := context.Background()
	s, f, _, refused, seen := closedTodoAgent(t, intOf(0), nil)
	old := taskCloseIdle
	taskCloseIdle = 0
	t.Cleanup(func() { taskCloseIdle = old })
	for range 3 {
		s.closeDoneTaskAgents(ctx, refused, seen)
	}
	if got := f.retires(); len(got) != 0 {
		t.Fatalf("stopped with the pass off: %v", got)
	}
	setSettings(t, s, func(v *Settings) { v.ClosedTodoIdleCloseMinutes = nil })
	s.closeDoneTaskAgents(ctx, refused, seen)
	if got := f.retires(); len(got) != 1 {
		t.Fatalf("unset did not bring the built-in pass back: %v", got)
	}
}

// Whatever the setting, an Agent of a closed to-do with anything going on keeps running: a turn, the owner's
// attention, a queued message, background work, a /loop, a served port, a launch.
func TestAClosedTodoAgentWithAnythingGoingOnStays(t *testing.T) {
	for name, edit := range map[string]func(*proto.Session){
		"working":           func(c *proto.Session) { c.Status = proto.StatusWorking },
		"needs you":         func(c *proto.Session) { c.State = proto.StateNeedsYou },
		"pending question":  func(c *proto.Session) { c.PendingInteractions = 1 },
		"queued message":    func(c *proto.Session) { c.Queued = []string{"next"} },
		"background shell":  func(c *proto.Session) { c.Background = []proto.BackgroundTask{{}} },
		"running subagent":  func(c *proto.Session) { c.Subagents = []proto.Subagent{{Running: true}} },
		"running workflow":  func(c *proto.Session) { c.Workflows = []proto.Workflow{{TaskID: "w", Running: true}} },
		"loop":              func(c *proto.Session) { c.Loop = &proto.LoopInfo{} },
		"serving a port":    func(c *proto.Session) { c.Ports = []proto.Port{{}} },
		"started by hand":   func(c *proto.Session) { c.StartedByPersona = false },
		"another tool owns": func(c *proto.Session) { c.SourceKind = "codex_app_server" },
	} {
		t.Run(name, func(t *testing.T) {
			s, f, _, refused, seen := closedTodoAgent(t, intOf(1), edit)
			s.closeDoneTaskAgents(context.Background(), refused, seen)
			if got := f.retires(); len(got) != 0 {
				t.Fatalf("stopped a busy Agent: %v", got)
			}
		})
	}
}

// An Agent whose to-do is still open is never this pass's, however long it has been still.
func TestAnOpenTodoKeepsItsAgentWhateverTheSetting(t *testing.T) {
	ctx := context.Background()
	s, f := newTaskService(t)
	startedTask(t, s, f)
	setSettings(t, s, func(v *Settings) { v.ClosedTodoIdleCloseMinutes = intOf(1) })
	f.setSessions("box", idleAgent(time.Now().Add(-24*time.Hour)))
	refused, seen := taskCloseRefused{}, doneSeen{}
	for range 3 {
		s.closeDoneTaskAgents(ctx, refused, seen)
	}
	if got := f.retires(); len(got) != 0 {
		t.Fatalf("stopped the Agent of an open to-do: %v", got)
	}
}

// Unset, only to-dos opened from an assistant conversation are covered, as before; set, every closed to-do is.
func TestTheSettingWidensThePassToEveryClosedTodo(t *testing.T) {
	ctx := context.Background()
	s, f, todo, refused, seen := closedTodoAgent(t, nil, nil)
	todoEdit := s.todos.Edit()
	todoEdit.Item(todo.ID).Origin = "" // a to-do no conversation opened
	todoEdit.Close()
	old := taskCloseIdle
	taskCloseIdle = 0
	t.Cleanup(func() { taskCloseIdle = old })
	s.closeDoneTaskAgents(ctx, refused, seen)
	if got := f.retires(); len(got) != 0 {
		t.Fatalf("the built-in pass stopped the Agent of a to-do no conversation opened: %v", got)
	}
	key := [2]string{"box", "s1"}
	if _, kept := seen[key]; kept {
		t.Fatal("the pass kept watching an Agent it does not cover")
	}
	setSettings(t, s, func(v *Settings) { v.ClosedTodoIdleCloseMinutes = intOf(30) })
	s.closeDoneTaskAgents(ctx, refused, seen) // first sight: its stillness counts from now
	if got := f.retires(); len(got) != 0 {
		t.Fatalf("stopped on first sight: %v", got)
	}
	w := seen[key]
	w.Running = w.Ended // seen running since the closing
	seen[key] = w
	s.closeDoneTaskAgents(ctx, refused, seen)
	if got := f.retires(); len(got) != 1 {
		t.Fatalf("the owner's setting did not cover every closed to-do: %v", got)
	}
}

// The settings route checks the value, keeps it when a write leaves it out, and answers it.
func TestTheClosedTodoSettingIsCheckedOnWrite(t *testing.T) {
	s, _ := defaultsHub(t)
	put := func(body string) (int, string) {
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v1/assistant", strings.NewReader(body)))
		return rec.Code, rec.Body.String()
	}
	for _, bad := range []string{`{"closed_todo_idle_close_minutes":-1}`, `{"closed_todo_idle_close_minutes":10081}`} {
		if code, body := put(bad); code != http.StatusBadRequest || !strings.Contains(body, "closed_todo_idle_close_minutes") {
			t.Fatalf("%s: %d %s", bad, code, body)
		}
	}
	if code, body := put(`{"closed_todo_idle_close_minutes":30}`); code != http.StatusOK || !strings.Contains(body, `"closed_todo_idle_close_minutes":30`) {
		t.Fatalf("a valid value: %d %s", code, body)
	}
	if code, _ := put(`{"idle_close_hours":6}`); code != http.StatusOK {
		t.Fatal(code)
	}
	if got := s.settings(context.Background()).ClosedTodoIdleCloseMinutes; got == nil || *got != 30 {
		t.Fatalf("a write without it changed it: %v", got)
	}
	if code, _ := put(`{"closed_todo_idle_close_minutes":0}`); code != http.StatusOK {
		t.Fatal(code)
	}
	if got := s.settings(context.Background()).ClosedTodoIdleCloseMinutes; got == nil || *got != 0 {
		t.Fatalf("0 (off) was not stored: %v", got)
	}
}
