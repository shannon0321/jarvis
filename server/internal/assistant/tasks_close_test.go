package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/repositorystore"
	"github.com/shannon0321/jarvis/server/internal/idlereap"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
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

func (s *Service) doneTaskAgents(p idlereap.ClosedTodo) []doneTaskAgent {
	return s.doneTaskSnapshot(p)
}

type reclaimFleet struct{ *fleetDevs }

func (reclaimFleet) NodeAnnounced(machine, capability string) bool {
	return machine != "old" && capability == nodeproto.WorktreeReclaim
}

func TestWorktreeReclaimSendsOnlyLocalTodoReferencesToEachCapableMachine(t *testing.T) {
	fleet := reclaimFleet{newFleetDevs()}
	answer := func(string, json.RawMessage) (any, error) { return []string{}, nil }
	work := fleet.add("box", "box")
	work.trust, work.call = "work", answer
	fleet.add("personal", "personal").call = answer
	fleet.add("away", "away").away = true
	fleet.add("old", "old")
	service := New(Options{Hub: newFakeHub(), Devices: fleet, Logf: testLogf(t)})
	ctx := t.Context()
	now := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	edit := service.todos.Edit()
	for _, todo := range []Todo{
		{ID: "open", Spaces: []TodoSpace{{MachineID: "box", Space: "workspace-id"}},
			Agents: []TodoAgent{{MachineID: "box", Cwd: "/checkouts/open/subdir"}}},
		{ID: "recent", DoneAt: new(now.Add(-23 * time.Hour)),
			Agents: []TodoAgent{{MachineID: "box", Cwd: "/checkouts/recent"}}},
		{ID: "old", DoneAt: new(now.Add(-24 * time.Hour)),
			Agents: []TodoAgent{{MachineID: "box", Cwd: "/checkouts/old"}}},
		{ID: "personal", Agents: []TodoAgent{{MachineID: "personal", Cwd: "/personal/checkout"}}},
	} {
		edit.Put(todo.ID, &todo)
	}
	edit.Close()
	service.reclaimOrphanWorktrees(ctx, now)
	for _, test := range []struct {
		id                     string
		directories, protected []string
	}{
		{"box", []string{"/checkouts/old", "/checkouts/open/subdir", "/checkouts/recent", "workspace-id"},
			[]string{"/checkouts/open/subdir", "/checkouts/recent", "workspace-id"}},
		{"personal", []string{"/personal/checkout"}, []string{"/personal/checkout"}},
		{"away", nil, nil},
		{"old", nil, nil},
	} {
		calls := fleet.callsTo(test.id, proto.MethodWorktreeReclaim)
		if test.directories == nil {
			if len(calls) != 0 {
				t.Errorf("%s received reclaim with no reachable capable node: %s", test.id, calls)
			}
			continue
		}
		if len(calls) != 1 {
			t.Errorf("%s received %d reclaim calls, want 1", test.id, len(calls))
			continue
		}
		var req proto.WorktreeReclaim
		if err := json.Unmarshal(calls[0], &req); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(req.Directories, test.directories) || !slices.Equal(req.Protected, test.protected) {
			t.Errorf("%s received wrong reclaim inventory: %+v", test.id, req)
		}
	}
}
