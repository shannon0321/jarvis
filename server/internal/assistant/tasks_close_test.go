package assistant

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/repositorystore"
	"github.com/shannon0321/jarvis/server/internal/idlereap"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// Closing the agents of finished tasks (tasks_close.go).

// idleAgent is s1 as a finished agent in a pane Persona started, last active at.
func idleAgent(at time.Time) proto.Session {
	return proto.Session{SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusIdle, PaneID: "w1:p1",
		StartedByPersona: true, UpdatedAt: at, LastText: "做完了"}
}

func (f *fakeHub) retires() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.retired...)
}

// A done task's agent closes once it has been still long enough; one working, waiting for the user, running
// something in the background, or not running is left as it is.
func TestRetirable(t *testing.T) {
	now := time.Now()
	done := now.Add(-time.Hour)
	old := now.Add(-time.Hour)
	cases := []struct {
		name string
		edit func(*proto.Session)
		done time.Time
		want bool
	}{
		{"idle long enough", func(*proto.Session) {}, done, true},
		{"done, unread", func(s *proto.Session) { s.State = proto.StateUnread }, done, true},
		{"codex", func(s *proto.Session) { s.Agent = "codex" }, done, true},
		{"agy in a pane", func(s *proto.Session) { s.Agent = "agy" }, done, true},
		{"agy run by its runtime", func(s *proto.Session) { s.Agent, s.SourceKind = "agy", "runtime" }, done, false},
		{"cursor", func(s *proto.Session) { s.Agent = "cursor" }, done, false},
		{"task done just now", func(*proto.Session) {}, now.Add(-time.Second), false},
		{"active just now", func(s *proto.Session) { s.UpdatedAt = now.Add(-time.Second) }, done, false},
		{"working", func(s *proto.Session) { s.Status = proto.StatusWorking }, done, false},
		{"blocked", func(s *proto.Session) { s.Status = proto.StatusBlocked }, done, false},
		{"unknown status", func(s *proto.Session) { s.Status = proto.StatusUnknown }, done, false},
		{"needs you", func(s *proto.Session) { s.State = proto.StateNeedsYou }, done, false},
		{"pending question", func(s *proto.Session) { s.PendingInteractions = 1 }, done, false},
		{"queued", func(s *proto.Session) { s.Queued = []string{"next"} }, done, false},
		{"background shell", func(s *proto.Session) { s.Background = []proto.BackgroundTask{{}} }, done, false},
		{"subagent running", func(s *proto.Session) { s.Subagents = []proto.Subagent{{Running: true}} }, done, false},
		{"subagent finished", func(s *proto.Session) { s.Subagents = []proto.Subagent{{}} }, done, true},
		{"workflow running", func(s *proto.Session) { s.Workflows = []proto.Workflow{{TaskID: "w", Running: true}} }, done, false},
		{"workflow ended", func(s *proto.Session) { s.Workflows = []proto.Workflow{{TaskID: "w", Status: proto.WorkflowCompleted}} }, done, true},
		{"loop", func(s *proto.Session) { s.Loop = &proto.LoopInfo{} }, done, false},
		{"serving a port", func(s *proto.Session) { s.Ports = []proto.Port{{}} }, done, false},
		{"offline", func(s *proto.Session) { s.Status, s.PaneID = proto.StatusOffline, "" }, done, false},
		{"starting", func(s *proto.Session) { s.Starting = true }, done, false},
		{"assistant", func(s *proto.Session) { s.Assistant = true }, done, false},
		{"another tool's", func(s *proto.Session) { s.SourceKind = "codex_app_server" }, done, false},
		{"not started by the hub", func(s *proto.Session) { s.StartedByPersona = false }, done, false},
		{"a runtime's agent", func(s *proto.Session) { s.Agent = "dsh" }, done, false},
	}
	for _, c := range cases {
		s := idleAgent(old)
		c.edit(&s)
		if got := retirableAfter(s, c.done, now, taskCloseIdle); got != c.want {
			t.Errorf("%s: retirable = %v, want %v", c.name, got, c.want)
		}
	}
}

// A task found done: its agent, still for long enough, is stopped on its machine and keeps its terminal; the todo
// keeps it.
func TestDoneTaskAgentIsClosed(t *testing.T) {
	ctx := context.Background()
	s, f := newTaskService(t)
	todo := startedTask(t, s, f)
	f.setSessions("box", idleAgent(time.Now().Add(-time.Hour)))
	refused, seen := taskCloseRefused{}, doneSeen{}

	s.closeDoneTaskAgents(ctx, refused, seen)
	if got := f.retires(); len(got) != 0 {
		t.Fatalf("closed the agent of an open task: %v", got)
	}
	if ok, err := s.autoDoneTodo(ctx, todo.ID, "做完了", time.Time{}); err != nil || !ok {
		t.Fatalf("auto done: %v %v", ok, err)
	}
	s.closeDoneTaskAgents(ctx, refused, seen) // done just now: not yet
	if got := f.retires(); len(got) != 0 {
		t.Fatalf("closed at once: %v", got)
	}
	old := taskCloseIdle
	taskCloseIdle = 0
	t.Cleanup(func() { taskCloseIdle = old })
	s.closeDoneTaskAgents(ctx, refused, seen)
	if got := f.retires(); len(got) != 1 || got[0] != "s1" {
		t.Fatalf("retired %v", got)
	}
	f.mu.Lock()
	args := f.retireArgs[0]
	f.mu.Unlock()
	if args["method"] != deviceSessionStop || args["retire"] != true { // its terminal stays (#4754)
		t.Fatalf("asked %v", args)
	}
	if a := todoNow(s, todo.ID).Agents; len(a) != 1 || a[0].SessionID != "s1" || a[0].ReleasedAt != nil {
		t.Fatalf("the todo lost its agent: %+v", a)
	}

	// Closed, it is offline: not asked again.
	c := idleAgent(time.Now().Add(-time.Hour))
	c.Status, c.PaneID = proto.StatusOffline, ""
	f.setSessions("box", c)
	s.closeDoneTaskAgents(ctx, refused, seen)
	if got := f.retires(); len(got) != 1 {
		t.Fatalf("asked again: %v", got)
	}
}

// A node that will not stop an agent (another tool owns it, or the node is too old to know session.stop) is not asked
// again every pass, only once the agent changed or a while later (the node may have been updated since).
func TestRefusedRetireIsNotRepeated(t *testing.T) {
	ctx := context.Background()
	s, f := newTaskService(t)
	todo := startedTask(t, s, f)
	old := taskCloseIdle
	taskCloseIdle = 0
	t.Cleanup(func() { taskCloseIdle = old })
	f.mu.Lock()
	f.retireErr = &rpc.Error{Code: "not_retirable", Message: "this session belongs to another tool"}
	f.mu.Unlock()
	asked := 0
	count := func() int {
		f.mu.Lock()
		defer f.mu.Unlock()
		n := 0
		for _, c := range f.calls {
			if c.Method == deviceSessionStop {
				n++
			}
		}
		return n
	}
	at := time.Now().Add(-time.Hour)
	f.setSessions("box", idleAgent(at))
	if ok, err := s.autoDoneTodo(ctx, todo.ID, "做完了", time.Time{}); err != nil || !ok {
		t.Fatalf("auto done: %v %v", ok, err)
	}
	refused, seen := taskCloseRefused{}, doneSeen{}
	s.closeDoneTaskAgents(ctx, refused, seen)
	s.closeDoneTaskAgents(ctx, refused, seen)
	if asked = count(); asked != 1 {
		t.Fatalf("asked %d times", asked)
	}
	f.setSessions("box", idleAgent(at.Add(time.Minute))) // it did something since
	s.closeDoneTaskAgents(ctx, refused, seen)
	if asked = count(); asked != 2 {
		t.Fatalf("not asked again after a change: %d", asked)
	}

	// Its node is updated: the refusal it gave before does not stand for ever.
	f.mu.Lock()
	f.retireErr = nil
	f.mu.Unlock()
	s.closeDoneTaskAgents(ctx, refused, seen)
	if asked = count(); asked != 2 {
		t.Fatalf("asked again at once: %d", asked)
	}
	oldRetry := taskCloseRetry
	taskCloseRetry = 0
	t.Cleanup(func() { taskCloseRetry = oldRetry })
	s.closeDoneTaskAgents(ctx, refused, seen)
	if got := f.retires(); count() != 3 || len(got) != 1 {
		t.Fatalf("not asked again after a while: %d (%v closed)", count(), got)
	}
	if _, ok := refused[[2]string{"box", "s1"}]; ok {
		t.Fatal("the refusal outlived the close")
	}
}

// retiredAgent is s1 stopped, its terminal kept: offline, in no pane.
func retiredAgent(at time.Time) proto.Session {
	c := idleAgent(at)
	c.Status, c.PaneID = proto.StatusOffline, ""
	return c
}

// doneTaskAgentClosed is a task done with its agent s1 stopped by the pass, still listed as running (the next list has
// not caught up), and the pass's memory.
func doneTaskAgentClosed(t *testing.T) (*Service, *fakeHub, Todo, taskCloseRefused, doneSeen) {
	t.Helper()
	ctx := context.Background()
	s, f := newTaskService(t)
	todo := startedTask(t, s, f)
	old := taskCloseIdle
	taskCloseIdle = 0
	t.Cleanup(func() { taskCloseIdle = old })
	f.setSessions("box", idleAgent(time.Now().Add(-time.Hour)))
	if ok, err := s.autoDoneTodo(ctx, todo.ID, "做完了", time.Time{}); err != nil || !ok {
		t.Fatalf("auto done: %v %v", ok, err)
	}
	refused, seen := taskCloseRefused{}, doneSeen{}
	s.closeDoneTaskAgents(ctx, refused, seen)
	if got := f.retires(); len(got) != 1 || got[0] != "s1" {
		t.Fatalf("retired %v", got)
	}
	return s, f, todo, refused, seen
}

// The owner resumes a done task's stopped agent and types for a while (#10311): the resume adds no step, so its last
// step and the task's completion are both old, yet it is not stopped again. It runs until the idle rule stops it, or
// until its task, reopened, is done again: then it stops as before.
func TestResumedDoneTaskAgentIsLeftRunning(t *testing.T) {
	ctx := context.Background()
	s, f, todo, refused, seen := doneTaskAgentClosed(t)
	old := time.Now().Add(-time.Hour)
	f.setSessions("box", retiredAgent(old))
	s.closeDoneTaskAgents(ctx, refused, seen)

	f.setSessions("box", idleAgent(old)) // Resume: running again, its last step unchanged
	for range 3 {
		s.closeDoneTaskAgents(ctx, refused, seen)
	}
	if got := f.retires(); len(got) != 1 {
		t.Fatalf("stopped the resumed agent again: %v", got)
	}

	if err := s.reopenTodo(ctx, todo.ID); err != nil {
		t.Fatal(err)
	}
	s.closeDoneTaskAgents(ctx, refused, seen)
	if ok, err := s.autoDoneTodo(ctx, todo.ID, "又做完了", time.Now()); err != nil || !ok {
		t.Fatalf("done again: %v %v", ok, err)
	}
	s.closeDoneTaskAgents(ctx, refused, seen)
	if got := f.retires(); len(got) != 2 {
		t.Fatalf("the agent of a task done again was not stopped: %v", got)
	}
}

// Resumed before any list showed it stopped: the pass stopped it itself, so running again is a resume all the same.
func TestResumeBeforeTheNextPassIsAResume(t *testing.T) {
	ctx := context.Background()
	s, f, _, refused, seen := doneTaskAgentClosed(t)
	for range 3 {
		s.closeDoneTaskAgents(ctx, refused, seen)
	}
	if got := f.retires(); len(got) != 1 {
		t.Fatalf("stopped the resumed agent again: %v", got)
	}
}

// A task done while its agent was still launching (#2954): the launch is no stop, so the agent that comes up is the
// task's, not a resumed one, and stops once still as before.
func TestLaunchingAgentOfDoneTaskIsNoResume(t *testing.T) {
	ctx := context.Background()
	s, f := newTaskService(t)
	todo := startedTask(t, s, f)
	old := taskCloseIdle
	taskCloseIdle = 0
	t.Cleanup(func() { taskCloseIdle = old })
	at := time.Now().Add(-time.Hour)
	launching := idleAgent(at)
	launching.Starting, launching.PaneID = true, ""
	f.setSessions("box", launching)
	if ok, err := s.autoDoneTodo(ctx, todo.ID, "做完了", time.Time{}); err != nil || !ok {
		t.Fatalf("auto done: %v %v", ok, err)
	}
	refused, seen := taskCloseRefused{}, doneSeen{}
	s.closeDoneTaskAgents(ctx, refused, seen)
	f.setSessions("box", idleAgent(at))
	s.closeDoneTaskAgents(ctx, refused, seen)
	if got := f.retires(); len(got) != 1 || got[0] != "s1" {
		t.Fatalf("the launched agent of a done task was not stopped: %v", got)
	}
}

// With nothing seen yet (a manager restart: the owner may have resumed the agent meanwhile), the agent's stillness
// counts from when the pass first saw it running, never from its old last step alone.
func TestFirstSightHoldsOffTheStop(t *testing.T) {
	ctx := context.Background()
	s, f := newTaskService(t)
	todo := startedTask(t, s, f)
	at := time.Now().Add(-time.Hour)
	f.setSessions("box", idleAgent(at))
	if ok, err := s.autoDoneTodo(ctx, todo.ID, "做完了", time.Time{}); err != nil || !ok {
		t.Fatalf("auto done: %v %v", ok, err)
	}
	todoEdit := s.todos.Edit()
	todoEdit.Item(todo.ID).DoneAt = &at
	todoEdit.Close()
	refused, seen := taskCloseRefused{}, doneSeen{}
	s.closeDoneTaskAgents(ctx, refused, seen)
	if got := f.retires(); len(got) != 0 {
		t.Fatalf("stopped on first sight: %v", got)
	}
	old := taskCloseIdle
	taskCloseIdle = 0
	t.Cleanup(func() { taskCloseIdle = old })
	s.closeDoneTaskAgents(ctx, refused, seen)
	if got := f.retires(); len(got) != 1 {
		t.Fatalf("not stopped once still since first sight: %v", got)
	}
}

// Regression: after a node restart/recovery, an interrupted session or a no-op stop response (stopped=false)
// must never poison seen.Resumed permanently and skip future retirement passes.
func TestRecoveryAndNoOpStopNeverPermanentlySkipRetirement(t *testing.T) {
	ctx := context.Background()
	s, f := newTaskService(t)
	todo := startedTask(t, s, f)
	old := taskCloseIdle
	taskCloseIdle = 0
	t.Cleanup(func() { taskCloseIdle = old })
	if ok, err := s.autoDoneTodo(ctx, todo.ID, "done", time.Time{}); err != nil || !ok {
		t.Fatalf("auto done: %v %v", ok, err)
	}
	at := time.Now().Add(-time.Hour)
	refused, seen := taskCloseRefused{}, doneSeen{}

	// Pass 1: session transiently interrupted during node restart/recovery.
	interrupted := idleAgent(at)
	interrupted.Status, interrupted.PaneID = proto.StatusInterrupted, ""
	f.setSessions("box", interrupted)
	s.closeDoneTaskAgents(ctx, refused, seen)

	// Pass 2: session recovers; first stop RPC returns stopped=false (no-op).
	f.setSessions("box", idleAgent(at))
	stopCalls := 0
	f.answerNode(deviceSessionStop, func(_ string, _ json.RawMessage) (any, error) {
		stopCalls++
		return map[string]any{"stopped": stopCalls >= 2}, nil
	})
	s.closeDoneTaskAgents(ctx, refused, seen)
	if stopCalls != 1 {
		t.Fatalf("recovered session was skipped after interrupted state: stopCalls=%d", stopCalls)
	}
	if w := seen[[2]string{"box", "s1"}]; w.Stopped || w.Resumed {
		t.Fatalf("no-op stop (stopped=false) poisoned sightings: %+v", w)
	}

	// Pass 3: retries cleanly instead of permanently skipping, and succeeds.
	s.closeDoneTaskAgents(ctx, refused, seen)
	if stopCalls != 2 {
		t.Fatalf("did not retry after no-op stop: stopCalls=%d", stopCalls)
	}
	if w := seen[[2]string{"box", "s1"}]; !w.Stopped || w.Resumed {
		t.Fatalf("confirmed stop was not recorded: %+v", w)
	}
}

// Regression: after a manager restart with persisted closed to-dos, closeDoneTaskAgents loads them on demand
// instead of skipping forever while s.todosLoaded() is false.
func TestCloseDoneTaskAgentsLoadsPersistedTodosAfterRestart(t *testing.T) {
	ctx := context.Background()
	store := todoTestDB(t)
	s1, f1 := newQuietServiceOn(t, store)
	todo, err := s1.createTaskTodo(ctx, "Restarted close", "check", "conv1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s1.linkTodoAgent(ctx, todo.ID, "box", "s1", "work", "/code/app", "claude"); err != nil {
		t.Fatal(err)
	}
	if ok, err := s1.autoDoneTodo(ctx, todo.ID, "done", time.Now().Add(-time.Hour)); err != nil || !ok {
		t.Fatalf("auto done: %v %v", ok, err)
	}
	_ = f1

	// Fresh service simulating restart: todos have not been loaded in memory yet.
	f2 := newFakeHub()
	f2.devices = []Device{{ID: "box", Name: "box", Online: true, Reachable: true}}
	f2.setSessions("box", idleAgent(time.Now().Add(-time.Hour)))
	s2 := New(Options{Hub: f2, Store: func() Store { return repositorystore.New(store) }, Logf: testLogf(t)})
	old := taskCloseIdle
	taskCloseIdle = 0
	t.Cleanup(func() { taskCloseIdle = old })
	if s2.todosLoaded() {
		t.Fatal("expected todos to start unloaded after restart")
	}
	s2.closeDoneTaskAgents(ctx, taskCloseRefused{}, doneSeen{})
	if !s2.todosLoaded() {
		t.Fatal("closeDoneTaskAgents did not load persisted todos after restart")
	}
	if got := f2.retires(); len(got) != 1 || got[0] != "s1" {
		t.Fatalf("persisted closed todo agent was not retired after restart: %v", got)
	}
}

// Closed tasks' isolated worktrees are auto-reclaimed ONLY when managed, clean, merged, and not used by open work.
func TestCloseDoneTaskAgentsReclaimsOnlyCleanMergedManagedWorktrees(t *testing.T) {
	ctx := context.Background()
	s, f := newTaskService(t)
	old := taskCloseIdle
	taskCloseIdle = 0
	t.Cleanup(func() { taskCloseIdle = old })

	addClosed := func(title, sid, cwd string) Todo {
		t.Helper()
		td, err := s.createTaskTodo(ctx, title, "notes", "conv1", "", "")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.linkTodoAgent(ctx, td.ID, "box", sid, title, cwd, "claude"); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.autoDoneTodo(ctx, td.ID, "done", time.Now().Add(-time.Hour)); err != nil || !ok {
			t.Fatalf("auto done %s: %v %v", title, ok, err)
		}
		return td
	}

	addClosed("Clean merged", "s-clean", "/wt/app/persona-clean")
	addClosed("Dirty tree", "s-dirty", "/wt/app/persona-dirty")
	addClosed("Unmerged branch", "s-unmerged", "/wt/app/persona-unmerged")
	addClosed("Main repo", "s-main", "/code/app")
	addClosed("Shared with open", "s-shared", "/wt/app/persona-shared")

	// Open task sharing /wt/app/persona-shared must protect it from reclaim.
	openTodo, err := s.createTaskTodo(ctx, "Still open", "notes", "conv1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.linkTodoAgent(ctx, openTodo.ID, "box", "s-open", "open", "/wt/app/persona-shared", "claude"); err != nil {
		t.Fatal(err)
	}

	// All closed tasks' agents are offline (stopped).
	f.setSessions("box")
	var removed []map[string]any
	f.nodes = map[string]nodeAnswer{
		"worktree.status": func(_ string, raw json.RawMessage) (any, error) {
			var p struct{ Cwd string }
			_ = json.Unmarshal(raw, &p)
			switch p.Cwd {
			case "/wt/app/persona-clean":
				return proto.WorktreeStatus{Worktree: true, Ours: true, Path: p.Cwd, Root: "/code/app", Branch: "persona/clean", MainBranch: "main"}, nil
			case "/wt/app/persona-dirty":
				return proto.WorktreeStatus{Worktree: true, Ours: true, Path: p.Cwd, Root: "/code/app", Branch: "persona/dirty", MainBranch: "main", Dirty: 1}, nil
			case "/wt/app/persona-unmerged":
				return proto.WorktreeStatus{Worktree: true, Ours: true, Path: p.Cwd, Root: "/code/app", Branch: "persona/unmerged", MainBranch: "main", Unmerged: 2}, nil
			case "/wt/app/persona-shared":
				return proto.WorktreeStatus{Worktree: true, Ours: true, Path: p.Cwd, Root: "/code/app", Branch: "persona/shared", MainBranch: "main"}, nil
			default:
				return proto.WorktreeStatus{Worktree: false, Ours: false, Path: p.Cwd}, nil
			}
		},
		"worktree.remove": func(_ string, raw json.RawMessage) (any, error) {
			var a map[string]any
			_ = json.Unmarshal(raw, &a)
			removed = append(removed, a)
			return proto.WorktreeRemoved{Removed: true, BranchDeleted: true}, nil
		},
	}

	s.closeDoneTaskAgents(ctx, taskCloseRefused{}, doneSeen{})
	if len(removed) != 1 || removed[0]["path"] != "/wt/app/persona-clean" || removed[0]["delete_branch"] != true || removed[0]["force"] != false {
		t.Fatalf("removed = %+v, want only /wt/app/persona-clean with delete_branch=true force=false", removed)
	}
}

// A machine whose session list cannot be read says nothing of what runs there, so a closed task's worktree stays until
// the list can be read.
func TestCloseDoneTaskAgentsKeepsAWorktreeWhileTheSessionListIsUnread(t *testing.T) {
	ctx := context.Background()
	s, f := newTaskService(t)
	old := taskCloseIdle
	taskCloseIdle = 0
	t.Cleanup(func() { taskCloseIdle = old })
	const cwd = "/wt/app/persona-clean"
	td, err := s.createTaskTodo(ctx, "Clean merged", "notes", "conv1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.linkTodoAgent(ctx, td.ID, "box", "s-clean", "Clean merged", cwd, "claude"); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.autoDoneTodo(ctx, td.ID, "done", time.Now().Add(-time.Hour)); err != nil || !ok {
		t.Fatalf("auto done: %v %v", ok, err)
	}
	f.setSessions("box") // once read, the list says the Agent is gone
	removed := 0
	f.answerNode("worktree.status", func(string, json.RawMessage) (any, error) {
		return proto.WorktreeStatus{Worktree: true, Ours: true, Path: cwd, Root: "/code/app", Branch: "persona/clean", MainBranch: "main"}, nil
	})
	f.answerNode("worktree.remove", func(string, json.RawMessage) (any, error) {
		removed++
		return proto.WorktreeRemoved{Removed: true}, nil
	})

	f.mu.Lock()
	f.sessionsFail["box"] = 100 // every try of every pass below
	f.mu.Unlock()
	s.closeDoneTaskAgents(ctx, taskCloseRefused{}, doneSeen{})
	if removed != 0 {
		t.Fatalf("removed %d worktrees while the session list was unread", removed)
	}
	f.mu.Lock()
	f.sessionsFail["box"] = 0
	f.mu.Unlock()
	s.closeDoneTaskAgents(ctx, taskCloseRefused{}, doneSeen{})
	if removed != 1 {
		t.Fatalf("removed %d worktrees once the list was read and had no such Agent, want 1", removed)
	}
}

// currentFleet is fleetDevs that also say, as devices.Devices does, whether a computer's session list is current: the
// one of its present connection, past the reconnect wait.
type currentFleet struct {
	*fleetDevs
	current atomic.Bool
	wait    atomic.Int64 // the reconnect wait it was last asked about
}

func (d *currentFleet) SessionInventoryCurrent(_ string, wait time.Duration) bool {
	d.wait.Store(int64(wait))
	return d.current.Load()
}

// With the fleet in process, a computer is reachable before its session list arrives, and may still show the one of its
// last connection: a closed task's worktree stays until the list is current, whether its Agent is on it or not.
func TestCloseDoneTaskAgentsKeepsAWorktreeUntilTheFleetsListIsCurrent(t *testing.T) {
	old := taskCloseIdle
	taskCloseIdle = 0
	t.Cleanup(func() { taskCloseIdle = old })
	const cwd = "/wt/app/persona-clean"
	for name, listed := range map[string][]proto.Session{
		"no list yet":    nil,
		"the last one's": {{SessionID: "s-clean", Cwd: cwd, Agent: "claude", Status: proto.StatusOffline}},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			f, d := newFakeHub(), &currentFleet{fleetDevs: newFleetDevs()}
			d.add("box", "Box")
			d.setSessions("box", listed)
			f.setSessions("box") // the hub knows the computer for its node calls; the list is the fleet's
			f.devices = []Device{{ID: "box", Name: "Box", Online: true, Reachable: true}}
			store := repositorystore.New(todoTestDB(t))
			s := withSettings(t, f, New(Options{Hub: f, Store: func() Store { return store }, Devices: d, Logf: testLogf(t)}))
			td, err := s.createTaskTodo(ctx, "Clean merged", "notes", "conv1", "", "")
			if err != nil {
				t.Fatal(err)
			}
			if err := s.linkTodoAgent(ctx, td.ID, "box", "s-clean", "Clean merged", cwd, "claude"); err != nil {
				t.Fatal(err)
			}
			if ok, err := s.autoDoneTodo(ctx, td.ID, "done", time.Now().Add(-time.Hour)); err != nil || !ok {
				t.Fatalf("auto done: %v %v", ok, err)
			}
			removed := 0
			f.answerNode("worktree.status", func(string, json.RawMessage) (any, error) {
				return proto.WorktreeStatus{Worktree: true, Ours: true, Path: cwd, Root: "/code/app", Branch: "persona/clean", MainBranch: "main"}, nil
			})
			f.answerNode("worktree.remove", func(string, json.RawMessage) (any, error) {
				removed++
				return proto.WorktreeRemoved{Removed: true}, nil
			})

			s.closeDoneTaskAgents(ctx, taskCloseRefused{}, doneSeen{})
			if removed != 0 {
				t.Fatalf("removed %d worktrees while the computer's list was not current", removed)
			}
			d.current.Store(true)
			s.closeDoneTaskAgents(ctx, taskCloseRefused{}, doneSeen{})
			if removed != 1 || time.Duration(d.wait.Load()) != orphanReconnectWait {
				t.Fatalf("removed %d worktrees once it was, after a wait of %v", removed, time.Duration(d.wait.Load()))
			}
		})
	}
}

// doneTaskAgents returns agents of closed to-dos covered by p, excluding any active on an open to-do.
func (s *Service) doneTaskAgents(p idlereap.ClosedTodo) []doneTaskAgent {
	agents, _ := s.doneTaskSnapshot(p)
	return agents
}
