package assistant

import (
	"context"
	"encoding/json"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/taskleader"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Open tasks nobody works on (tasks_orphan.go).

// closedAgent is s1 on box with its tab closed, last active at.
func closedAgent(at time.Time) proto.Session {
	return proto.Session{SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusOffline,
		State: proto.StateOffline, StartedByPersona: true, UpdatedAt: at, LastText: "API Error: 400"}
}

func TestAgentGone(t *testing.T) {
	now := time.Now()
	wake, reset := now.Add(time.Hour), now.Add(2*time.Hour)
	cases := []struct {
		name string
		edit func(*orphanAgent)
		want string
	}{
		{"closed", func(*orphanAgent) {}, orphanClosed},
		{"closed after a model error", func(a *orphanAgent) { a.c.TurnError = "API Error: 400 invalid request" }, orphanError},
		// The hub's own word on a turn with no output is no error that ended it (#10187).
		{"closed after a turn with no output", func(a *orphanAgent) {
			a.c.TurnError, a.c.TurnErrorKind = "This turn had no output", proto.TurnErrorNoOutput
		}, orphanClosed},
		{"closed after Persona's Stop", func(a *orphanAgent) {
			a.c.TurnError, a.c.TurnErrorKind = "Stopped with its conversation", proto.TurnErrorStopped
		}, orphanClosed},
		{"computer offline", func(a *orphanAgent) { a.reachable = false }, orphanOffline},
		{"no longer listed", func(a *orphanAgent) { a.listed = false }, orphanClosed},
		{"open in a tab, stopped", func(a *orphanAgent) { a.c.Status, a.c.PaneID = proto.StatusIdle, "w1:p1" }, ""},
		{"in a host without a pane", func(a *orphanAgent) { a.c.Status, a.c.State, a.c.Host = proto.StatusIdle, proto.StateIdle, "paseo" }, ""},
		{"state unknown in a pane", func(a *orphanAgent) {
			a.c.Status, a.c.State, a.c.PaneID = proto.StatusUnknown, proto.StateUnknown, "w1:p1"
		}, ""},
		// Closed is no host and no pane, whatever the status says (sessionClosed).
		{"hostless, interrupted / unknown", func(a *orphanAgent) { a.c.Status, a.c.State = proto.StatusInterrupted, proto.StateUnknown }, orphanClosed},
		{"hostless, idle / idle", func(a *orphanAgent) { a.c.Status, a.c.State = proto.StatusIdle, proto.StateIdle }, orphanClosed},
		{"hostless, unknown / unknown", func(a *orphanAgent) { a.c.Status, a.c.State = proto.StatusUnknown, proto.StateUnknown }, orphanClosed},
		{"hostless, interrupted, after a model error", func(a *orphanAgent) {
			a.c.Status, a.c.State, a.c.TurnError = proto.StatusInterrupted, proto.StateUnknown, "API Error: 400 invalid request"
		}, orphanError},
		{"hostless, interrupted, a wake is due", func(a *orphanAgent) {
			a.c.Status, a.c.State = proto.StatusInterrupted, proto.StateUnknown
			a.c.Work = &proto.WorkState{Phase: proto.WorkDone, WakeAt: &wake}
		}, ""},
		{"hostless, interrupted, a continue is pending", func(a *orphanAgent) {
			a.c.Status, a.c.State, a.c.TurnError = proto.StatusInterrupted, proto.StateUnknown, "overloaded"
			a.c.Work = &proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitTransient, WakeAt: &wake}
		}, ""},
		{"working", func(a *orphanAgent) { a.c.Status, a.c.State = proto.StatusWorking, proto.StateWorking }, ""},
		{"offline runtime with a working child", func(a *orphanAgent) {
			a.c.SourceKind = proto.SourceRuntime
			a.c.SetFold("", "", "", &proto.SessionChildren{Total: 1, Working: 1})
		}, ""},
		{"offline runtime with a child waiting for an answer", func(a *orphanAgent) {
			a.c.SourceKind = proto.SourceRuntime
			a.c.SetFold("", "", "", &proto.SessionChildren{Total: 1, NeedsYou: 1})
		}, ""},
		{"offline runtime after its child stops", func(a *orphanAgent) {
			a.c.SourceKind = proto.SourceRuntime
			a.c.SetFold("", "", "", &proto.SessionChildren{Total: 1})
		}, orphanClosed},
		{"starting", func(a *orphanAgent) { a.c.Starting = true }, ""},
		{"assistant conversation", func(a *orphanAgent) { a.c.Assistant = true }, ""},
		{"a card waits", func(a *orphanAgent) { a.c.PendingInteractions = 1 }, ""},
		{"needs you", func(a *orphanAgent) { a.c.State = proto.StateNeedsYou }, ""},
		{"queued input", func(a *orphanAgent) { a.c.Queued = []string{"go on"} }, ""},
		{"a wake is due", func(a *orphanAgent) { a.c.Work = &proto.WorkState{Phase: proto.WorkDone, WakeAt: &wake} }, ""},
		{"a continue is pending", func(a *orphanAgent) {
			a.c.TurnError = "overloaded"
			a.c.Work = &proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitTransient, WakeAt: &wake}
		}, ""},
		{"waits for CI", func(a *orphanAgent) { a.c.Work = &proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitExternal} }, ""},
		{"waits out a usage limit", func(a *orphanAgent) {
			a.c.TurnError, a.c.TurnErrorKind, a.c.TurnErrorResetsAt = "usage limit", proto.TurnErrorUsageLimit, &reset
		}, ""},
		{"work done, nothing pending", func(a *orphanAgent) { a.c.Work = &proto.WorkState{Phase: proto.WorkDone} }, orphanClosed},
		// A node that connected again a moment ago may not list the agent yet, or list it as it is.
		{"not listed, its node just connected again", func(a *orphanAgent) { a.listed, a.connected = false, now.Add(-30*time.Second) }, ""},
		{"closed, its node just connected again", func(a *orphanAgent) { a.connected = now.Add(-30 * time.Second) }, ""},
		{"not listed, its node connected a while ago", func(a *orphanAgent) {
			a.listed, a.connected = false, now.Add(-orphanReconnectWait-time.Minute)
		}, orphanClosed},
		{"offline, its node connected a moment before", func(a *orphanAgent) { a.reachable, a.connected = false, now.Add(-30*time.Second) }, orphanOffline},
	}
	for _, c := range cases {
		a := orphanAgent{machine: "box", session: "s1", reachable: true, listed: true, c: closedAgent(now.Add(-time.Hour))}
		c.edit(&a)
		if got := agentGone(a, now); got != c.want {
			t.Errorf("%s: agentGone = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestTaskOrphan(t *testing.T) {
	now := time.Now()
	done := now.Add(-time.Hour)
	gone := func(session string, edit func(*orphanAgent)) orphanAgent {
		a := orphanAgent{machine: "box", session: session, reachable: true, listed: true, c: closedAgent(now.Add(-time.Hour))}
		a.c.SessionID = session
		if edit != nil {
			edit(&a)
		}
		return a
	}
	failed := gone("s2", func(a *orphanAgent) { a.c.TurnError = "API Error: 400 invalid request" })
	away := gone("s3", func(a *orphanAgent) { a.reachable = false })
	open := gone("s4", func(a *orphanAgent) { a.c.Status, a.c.PaneID = proto.StatusIdle, "w1:p1" })
	cases := []struct {
		name   string
		todo   Todo
		agents []orphanAgent
		want   string // "": not orphaned
	}{
		{"its only agent is closed", Todo{}, []orphanAgent{gone("s1", nil)}, orphanClosed},
		{"its only agent ended on an error", Todo{}, []orphanAgent{failed}, orphanError},
		{"its computer is away", Todo{}, []orphanAgent{away}, orphanOffline},
		{"the error is said before the rest", Todo{}, []orphanAgent{gone("s1", nil), away, failed}, orphanError},
		{"away is said before closed", Todo{}, []orphanAgent{gone("s1", nil), away}, orphanOffline},
		{"one agent is still open", Todo{}, []orphanAgent{failed, open}, ""},
		{"no agent yet", Todo{}, nil, ""},
		{"done", Todo{DoneAt: &done}, []orphanAgent{failed}, ""},
		{"waits for its review", Todo{Supervision: &Supervision{State: reviewPending}}, []orphanAgent{failed}, ""},
		{"in rework", Todo{Supervision: &Supervision{State: reviewRework}}, []orphanAgent{failed}, orphanError},
	}
	for _, c := range cases {
		o, ok := taskOrphan(c.todo, c.agents, now)
		if ok != (c.want != "") || o.Reason != c.want {
			t.Errorf("%s: taskOrphan = %q %v, want %q", c.name, o.Reason, ok, c.want)
		}
	}

	// The stretch is named by the agents and their last step, not by why they are gone: a closed agent whose
	// computer then goes away is the same stretch, a new step is another.
	a, _ := taskOrphan(Todo{}, []orphanAgent{gone("s1", nil)}, now)
	b, _ := taskOrphan(Todo{}, []orphanAgent{gone("s1", func(a *orphanAgent) { a.c.TurnError = "API Error: 400" })}, now)
	moved, _ := taskOrphan(Todo{}, []orphanAgent{gone("s1", func(a *orphanAgent) { a.c.UpdatedAt = now })}, now)
	if a.key == "" || a.key != b.key || a.key == moved.key {
		t.Fatalf("keys: %q %q %q", a.key, b.key, moved.key)
	}
	if b.detail == "" || b.session != "s1" {
		t.Fatalf("the error's agent: %+v", b)
	}
}

// orphanTask is a supervised task of conv1 with its agent s1 on box.
func orphanTask(t *testing.T, s *Service) Todo {
	t.Helper()
	ctx := context.Background()
	todo, err := s.createTodo(ctx, "Example task", "Collect task evidence.", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	s.superviseTodo(ctx, todo.ID, "conv1", []string{"Tests pass"}, 30)
	if err := s.linkTodoAgent(ctx, todo.ID, "box", "s1", "Example task", "/code/app", "claude"); err != nil {
		t.Fatal(err)
	}
	linkedLongAgo(s, todo.ID)
	return todoNow(s, todo.ID)
}

// linkedLongAgo has to-do id's agents linked hours ago, before anything their sessions show.
func linkedLongAgo(s *Service, id string) {
	edit := s.todos.Edit()
	defer edit.Close()
	for i := range edit.Item(id).Agents {
		edit.Item(id).Agents[i].LinkedAt = time.Now().Add(-6 * time.Hour)
	}
}

// listedOrphan is what GET /api/v1/todos says of to-do id's `orphaned`.
func listedOrphan(t *testing.T, s *Service, id string) *TodoOrphan {
	t.Helper()
	w := serve(s, "GET", "/api/v1/todos", "")
	var body struct {
		Todos []struct {
			ID       string      `json:"id"`
			Orphaned *TodoOrphan `json:"orphaned"`
		} `json:"todos"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("todos: %d %s: %v", w.Code, w.Body, err)
	}
	for _, td := range body.Todos {
		if td.ID == id {
			return td.Orphaned
		}
	}
	t.Fatalf("todo %s not listed: %s", id, w.Body)
	return nil
}

// An open task whose only agent closed after a model error is orphaned. Its supervisor is told once for that stretch.
func TestOrphanedTaskIsFlaggedAndToldOnce(t *testing.T) {
	ctx := context.Background()
	s, f := newQuietService(t)
	s.supervise.digestMu.Lock() // no message goes out while the test looks: a worker fault is due at once, whatever the timings
	defer s.supervise.digestMu.Unlock()
	todo := orphanTask(t, s)
	now := time.Now()

	working := closedAgent(now.Add(-time.Hour))
	working.Status, working.State, working.PaneID = proto.StatusWorking, proto.StateWorking, "w1:p1"
	f.setSessions("box", working)
	s.orphanWatch(ctx, now)
	if o := listedOrphan(t, s, todo.ID); o != nil {
		t.Fatalf("a task with a working agent is orphaned: %+v", o)
	}

	failed := closedAgent(now.Add(-time.Hour))
	failed.TurnError = "API Error: 400 invalid request"
	f.setSessions("box", failed)
	s.orphanWatch(ctx, now)
	o := listedOrphan(t, s, todo.ID)
	if o == nil || o.Reason != orphanError || o.Since.IsZero() {
		t.Fatalf("orphaned = %+v", o)
	}
	id := todo.ID + "|" + sigWorkerFault
	pending := func() (superviseSignal, bool) {
		s.supervise.mu.Lock()
		defer s.supervise.mu.Unlock()
		g, ok := s.supervise.Pending[id]
		return g, ok
	}
	g, ok := s.orphanSignal(todoNow(s, todo.ID))
	if !ok || g.Orphan != orphanError || g.Session != "s1" || !strings.Contains(g.Detail, "400") {
		t.Fatalf("signal = %+v %v", g, ok)
	}
	e, ok := s.digestEntry(ctx, g, "")
	if !ok || e.FaultKind != "session_gone" {
		t.Fatalf("digest entry = %+v %v", e, ok)
	}
	if text := prompts.RenderSupervise(prompts.Supervise{Entries: []prompts.SuperviseEntry{e}}); !strings.Contains(text, "session_gone") { // i18n-ignore: the supervisor's prompt
		t.Fatalf("the message does not say it:\n%s", text)
	}
	// Told: the same stretch is not told again, whatever the later passes find.
	s.supervise.mu.Lock()
	delete(s.supervise.Pending, id)
	s.supervise.Sent[id] = g.Key
	s.supervise.mu.Unlock()
	for range 3 {
		s.orphanWatch(ctx, now.Add(time.Minute))
		s.superviseWatch(ctx, now.Add(time.Minute))
	}
	if g, ok := pending(); ok {
		t.Fatalf("told again within the stretch: %+v", g)
	}

	// Resumed, it is no longer orphaned, and what waited no longer holds.
	f.setSessions("box", working)
	s.orphanWatch(ctx, now.Add(2*time.Minute))
	if o := listedOrphan(t, s, todo.ID); o != nil {
		t.Fatalf("still orphaned with its agent back: %+v", o)
	}
	if _, ok := s.digestEntry(ctx, g, ""); ok {
		t.Fatal("the signal still holds with its agent back")
	}
	// Closed again after new work: another stretch, told again.
	again := closedAgent(now.Add(3 * time.Minute))
	f.setSessions("box", again)
	s.orphanWatch(ctx, now.Add(4*time.Minute))
	s.superviseWatch(ctx, now.Add(4*time.Minute))
	if g2, ok := pending(); !ok || g2.Key == g.Key || g2.Orphan != orphanClosed {
		t.Fatalf("the next stretch: %+v %v", g2, ok)
	}
}

// A computer that drops for a moment orphans nothing; one away for long does. A task not supervised is flagged on the
// to-do; with no supervisor to wake, its lost worker goes straight to Main, once (stallWatch), never as session_gone.
func TestOrphanedByAnOfflineComputer(t *testing.T) {
	ctx := context.Background()
	s, f := newQuietService(t)
	todo, err := s.createTodo(ctx, "Example task", "", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.linkTodoAgent(ctx, todo.ID, "box", "s1", "Example task", "/code/app", "claude"); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.devices = []Device{{ID: "box", Name: "box"}} // not reachable
	f.mu.Unlock()
	now := time.Now()
	s.orphanWatch(ctx, now)
	if o := listedOrphan(t, s, todo.ID); o != nil {
		t.Fatalf("orphaned the moment its computer dropped: %+v", o)
	}
	s.orphanWatch(ctx, now.Add(orphanOfflineAfter+time.Minute))
	if o := listedOrphan(t, s, todo.ID); o == nil || o.Reason != orphanOffline {
		t.Fatalf("orphaned = %+v", o)
	}
	s.superviseWatch(ctx, now.Add(orphanOfflineAfter+time.Minute))
	s.superviseWatch(ctx, now.Add(orphanOfflineAfter+2*time.Minute))
	s.supervise.mu.Lock()
	var told []superviseSignal
	for _, g := range s.supervise.Pending {
		told = append(told, g)
	}
	s.supervise.mu.Unlock()
	if len(told) != 1 || told[0].FaultKind != supervision.FaultTaskStalled || told[0].To != "conv1" || !told[0].SupervisorUp {
		t.Fatalf("signals for a task nobody supervises = %+v, want one task_stalled line to Main", told)
	}
	// Done, it is not listed as orphaned even before the next pass.
	if ok, err := s.autoDoneTodo(ctx, todo.ID, "done", time.Time{}); err != nil || !ok {
		t.Fatalf("auto done: %v %v", ok, err)
	}
	if o := listedOrphan(t, s, todo.ID); o != nil {
		t.Fatalf("a done to-do is orphaned: %+v", o)
	}
}

// #5124: a supervised task whose agent waits on its background work reads "waiting". Its process is then killed (with
// its tab and its background command): the node lists it as cut off (interrupted, no pane, nothing running). Within one
// pass the task reads stopped, not waiting, and its supervisor is told nobody works on it.
func TestWaitingTaskWhoseAgentDiedIsToldStopped(t *testing.T) {
	ctx := context.Background()
	s, f := newQuietService(t)
	s.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour} // nothing goes out while the test looks
	todo := orphanTask(t, s)
	now := time.Now()
	turnAt := now.Add(-time.Hour)
	// What triageRules reported when its turn ended with a background command running.
	reported := proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitExternal, Line: "1 background task running", TurnAt: turnAt}
	listed := func(c proto.Session) proto.Session { // as the hub's list decorates the node's row (fleet_sessions.go)
		c.Work = workOf(i18n.En, c, &reported, nil)
		return c
	}

	alive := listed(proto.Session{SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "claude", StartedByPersona: true,
		Status: proto.StatusDone, State: proto.StateWorking, BackgroundWorking: true, PaneID: "w1:p1", UpdatedAt: turnAt,
		Background: []proto.BackgroundTask{{ID: "b1", Kind: "shell", Command: "sleep 3600"}}})
	f.setSessions("box", alive)
	if st := taskState(todoNow(s, todo.ID), []proto.Session{alive}); st != "waiting" {
		t.Fatalf("alive, waiting on its background command: %q", st)
	}
	s.orphanWatch(ctx, now)
	if o := listedOrphan(t, s, todo.ID); o != nil {
		t.Fatalf("orphaned while its agent waits on its background command: %+v", o)
	}

	killed := listed(proto.Session{SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "claude", StartedByPersona: true,
		Status: proto.StatusInterrupted, State: proto.StateUnknown, UpdatedAt: turnAt})
	if killed.Work != nil {
		t.Fatalf("a dead agent keeps a wait only its process could end: %+v", killed.Work)
	}
	f.setSessions("box", killed)
	if st := taskState(todoNow(s, todo.ID), []proto.Session{killed}); st != "followup" {
		t.Fatalf("killed: %q, want stopped (followup)", st)
	}
	s.orphanWatch(ctx, now.Add(time.Minute)) // one pass
	if o := listedOrphan(t, s, todo.ID); o == nil || o.Reason != orphanClosed {
		t.Fatalf("killed, orphaned = %+v", o)
	}
	g, ok := s.orphanSignal(todoNow(s, todo.ID))
	if !ok || g.Orphan != orphanClosed || g.Session != "s1" || !g.urgent() {
		t.Fatalf("supervision signal = %+v %v", g, ok)
	}
	e, ok := s.digestEntry(ctx, g, "")
	if !ok {
		t.Fatal("the signal does not make it into the message")
	}
	if text := prompts.RenderSupervise(prompts.Supervise{Entries: []prompts.SuperviseEntry{e}}); !strings.Contains(text, "session_gone") { // i18n-ignore: the supervisor's prompt
		t.Fatalf("the message does not say it:\n%s", text)
	}
}

// What the lists keep of a stopped turn's wait on an agent the node lists as cut off by a restart (#5124): a wait only
// its own process ends is dropped; one the manager wakes, or one that names what it waits for, stays.
func TestWorkOfInterrupted(t *testing.T) {
	now := time.Now()
	wake := now.Add(time.Hour)
	sess := proto.Session{SessionID: "s1", Status: proto.StatusInterrupted, State: proto.StateUnknown, UpdatedAt: now}
	for _, c := range []struct {
		name string
		w    proto.WorkState
		kept bool
	}{
		{"background running", proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitExternal}, false},
		{"its CLI goes on after a limit", proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitExternal, ResetsAt: &wake, Line: "limit resets at 10:00"}, true}, // no TurnErrorResumes: names its wait
		{"the manager wakes it", proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitExternal, WakeAt: &wake}, true},
		{"waits for CI", proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitExternal, Wait: "CI"}, true},
		{"waits for the user", proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitUser}, true},
		{"done", proto.WorkState{Phase: proto.WorkDone}, true},
	} {
		c.w.TurnAt = now
		if got := workOf(i18n.En, sess, &c.w, nil); (got != nil) != c.kept {
			t.Errorf("%s: %+v, kept %v", c.name, got, c.kept)
		}
		alive := sess
		alive.Status = proto.StatusDone
		if got := workOf(i18n.En, alive, &c.w, nil); got == nil {
			t.Errorf("%s: dropped for a live agent", c.name)
		}
	}
}

// An ssh node whose link dropped starts over, and its first lists do not have the task's agent yet: the supervisor is
// not told nobody works on the task until the node has had a reconnect window to list it.
func TestOrphanWaitsForAReconnectedNodeToListItsAgents(t *testing.T) {
	ctx := context.Background()
	ft := newFleetTest(t)
	s := ft.s
	ft.f.devices = []Device{{ID: "mac", Name: "Mac", Online: true, Reachable: true}}
	todo, err := s.createTodo(ctx, "Example task", "Collect task evidence.", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	s.superviseTodo(ctx, todo.ID, "conv1", []string{"Tests pass"}, 30)
	if err := s.linkTodoAgent(ctx, todo.ID, "mac", "s1", "Example task", "/code/app", "codex"); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	ft.d.mu.Lock()
	ft.d.machines["mac"].connected = now.Add(-20 * time.Second) // the node is back after a dropped link
	ft.d.mu.Unlock()
	ft.sessions("mac", proto.Session{SessionID: "other", Status: proto.StatusIdle, PaneID: "w1:p1"})

	s.orphanWatch(ctx, now)
	if g, ok := s.orphanSignal(todoNow(s, todo.ID)); ok {
		t.Fatalf("orphaned the moment its node connected again: %+v", g)
	}
	later := now.Add(max(orphanReconnectWait, supervision.UnlistedStartGrace))
	s.orphanWatch(ctx, later)
	if g, ok := s.orphanSignal(todoNow(s, todo.ID)); ok {
		t.Fatalf("one pass without the session reported it gone: %+v", g)
	}
	s.orphanWatch(ctx, later.Add(supervision.UnlistedConfirmAfter))
	if g, ok := s.orphanSignal(todoNow(s, todo.ID)); !ok || g.Orphan != orphanClosed {
		t.Fatalf("still not listed a reconnect window and a confirmation later: %+v %v", g, ok)
	}
}

// A worker linked a minute ago that a runtime's late snapshot leaves out of its computer's list is not reported gone,
// nor is one missing from a single list; a listed session that ended is still reported at once.
func TestAFreshlyStartedWorkerMissingFromOneListIsNotReportedGone(t *testing.T) {
	ctx := context.Background()
	ft := newFleetTest(t)
	s := ft.s
	ft.f.devices = []Device{{ID: "mac", Name: "Mac", Online: true, Reachable: true}}
	todo, err := s.createTodo(ctx, "Fresh agy task", "Collect task evidence.", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	s.superviseTodo(ctx, todo.ID, "conv1", []string{"Tests pass"}, 30)
	if err := s.linkTodoAgent(ctx, todo.ID, "mac", "agy-1", "Fresh agy task", "/code/app", "agy"); err != nil {
		t.Fatal(err)
	}
	linked := todoNow(s, todo.ID).Agents[0].LinkedAt
	ft.sessions("mac", proto.Session{SessionID: "other", Status: proto.StatusIdle, PaneID: "w1:p1"}) // a stale snapshot
	for _, at := range []time.Duration{time.Minute, 2 * time.Minute} {
		s.orphanWatch(ctx, linked.Add(at))
		if g, ok := s.orphanSignal(todoNow(s, todo.ID)); ok {
			t.Fatalf("%s after its start: reported gone: %+v", at, g)
		}
	}
	ft.sessions("mac", proto.Session{SessionID: "agy-1", Status: proto.StatusWorking, State: proto.StateWorking, PaneID: "w1:p2"})
	s.orphanWatch(ctx, linked.Add(4*time.Minute))
	ft.sessions("mac", proto.Session{SessionID: "other", Status: proto.StatusIdle, PaneID: "w1:p1"}) // one list without it
	s.orphanWatch(ctx, linked.Add(5*time.Minute))
	s.orphanWatch(ctx, linked.Add(5*time.Minute+time.Minute)) // 60s: below the confirmation window
	if g, ok := s.orphanSignal(todoNow(s, todo.ID)); ok {
		t.Fatalf("reported gone before a confirmation window: %+v", g)
	}
	// One its computer lists as ended since the link is gone at once, however new.
	fresh := time.Now()
	ended := orphanAgent{machine: "mac", session: "agy-1", reachable: true, listed: true, linked: fresh, c: closedAgent(fresh)}
	ended.c.TurnError = "API Error: 500"
	if got := agentGone(ended, fresh.Add(time.Second)); got != orphanError {
		t.Fatalf("a just-started session listed as ended on an error = %q, want %q", got, orphanError)
	}
	missing := orphanAgent{machine: "mac", session: "agy-1", reachable: true, linked: fresh}
	if got := agentGone(missing, fresh.Add(time.Minute)); got != "" {
		t.Fatalf("a just-started session missing from its computer's list = %q, want not gone", got)
	}
	if got := agentGone(missing, fresh.Add(supervision.UnlistedStartGrace)); got != orphanClosed {
		t.Fatalf("a session missing past its start grace = %q, want %q", got, orphanClosed)
	}
}

func TestAcceptedWorkersRearmOrphanedLeader(t *testing.T) {
	now := time.Now().UTC()
	root := &Todo{ID: "root"}
	a := &Todo{ID: "a", PartOf: "root", DoneAt: &now, Supervision: &Supervision{State: reviewAccepted}}
	b := &Todo{ID: "b", Agents: []TodoAgent{{Source: sourceWorker, Via: "root"}}, Supervision: &Supervision{State: reviewAccepted}}
	todos := map[string]*Todo{"root": root, "a": a, "b": b}
	key := func() string {
		return completedWorkerSets(maps.All(todos), func(id string) *Todo { return todos[id] })["root"].key()
	}
	if key() != "" {
		t.Fatal("woke before last worker finished")
	}
	b.DoneAt = &now
	first := key()
	if first == "" || first != key() {
		t.Fatal("accepted worker generation was not stable")
	}
	b.Supervision.State = reviewCancelled
	if key() != "" {
		t.Fatal("cancellation counted as acceptance")
	}
	b.Supervision.State = reviewAccepted
	later := now.Add(time.Minute)
	b.DoneAt = &later
	if key() == first {
		t.Fatal("new acceptance did not rearm the wake")
	}
	root.DoneAt = &now
	if key() != "" {
		t.Fatal("completed parent generated a wake")
	}
}

func TestOrphanedLeaderReceivesAcceptedWorkerGeneration(t *testing.T) {
	s, f := newQuietService(t)
	setAgentLanguage(f, "zh-Hans")
	root := startTaskLeader(t, s, f)
	child := planWorker(t, s, f, nil)
	ctx := t.Context()
	now := time.Now().UTC()
	linkedLongAgo(s, root.ID)
	leader := proto.Session{SessionID: root.Agents[0].SessionID, MachineID: "box", Host: "herdr", Agent: "claude",
		Status: proto.StatusInterrupted, UpdatedAt: now.Add(-time.Hour),
		Capabilities: &proto.SessionCapabilities{Read: true, Terminal: true}}
	f.setSessions("box", leader)
	s.orphanWatch(ctx, now)
	before, ok := s.orphanSignal(root)
	if !ok || before.WorkerSet != "" {
		t.Fatalf("open worker: %+v", before)
	}
	if _, _, err := s.updateSupervision(ctx, child.ID, func(v *Supervision) bool { v.State = reviewAccepted; return true }); err != nil {
		t.Fatal(err)
	}
	if _, err := s.closeTodo(ctx, child.ID, reviewClose(true, "accepted"), nil); err != nil {
		t.Fatal(err)
	}
	s.orphanWatch(ctx, now.Add(time.Minute))
	after, ok := s.orphanSignal(root)
	if !ok || after.WorkerSet == "" || after.Key == before.Key {
		t.Fatalf("last worker did not rearm supervision: %+v", after)
	}
	if entry, ok := s.digestEntry(ctx, after, ""); !ok || !strings.Contains(entry.Detail, "All 1 workers were accepted.") {
		t.Fatalf("the completed generation must reach the supervisor in English: %+v", entry)
	}
	if _, dest, ok := s.supervisorRoute(after); !ok || dest != taskleader.ToMain {
		t.Fatalf("lost leader routed to %q", dest)
	}
	if _, handled, _ := s.leaderRoute(after); handled {
		t.Fatal("orphan wake returned to the lost leader")
	}
	if _, _, err := s.updateSupervision(ctx, root.ID, func(v *Supervision) bool { v.State = reviewPending; return true }); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.digestEntry(ctx, after, ""); ok {
		t.Fatal("wake overrode a review that waits")
	}
}

// A wake queued for an accepted worker generation is dropped once another worker joins the leader's task before it is
// told: the queued signal names a worker set that no longer stands, and digestEntry rechecks it (#13084).
func TestQueuedOrphanWakeYieldsToANewWorker(t *testing.T) {
	s, f := newQuietService(t)
	root := startTaskLeader(t, s, f)
	child := planWorker(t, s, f, nil)
	ctx := t.Context()
	now := time.Now().UTC()
	linkedLongAgo(s, root.ID)
	leader := proto.Session{SessionID: root.Agents[0].SessionID, MachineID: "box", Host: "herdr", Agent: "claude",
		Status: proto.StatusInterrupted, UpdatedAt: now.Add(-time.Hour),
		Capabilities: &proto.SessionCapabilities{Read: true, Terminal: true}}
	f.setSessions("box", leader)
	if _, _, err := s.updateSupervision(ctx, child.ID, func(v *Supervision) bool { v.State = reviewAccepted; return true }); err != nil {
		t.Fatal(err)
	}
	if _, err := s.closeTodo(ctx, child.ID, reviewClose(true, "accepted"), nil); err != nil {
		t.Fatal(err)
	}
	s.orphanWatch(ctx, now)
	queued, ok := s.orphanSignal(root)
	if !ok || queued.WorkerSet == "" {
		t.Fatalf("the accepted generation queued no wake: %+v", queued)
	}
	if _, ok := s.digestEntry(ctx, queued, ""); !ok {
		t.Fatal("the queued wake cannot reach the supervisor")
	}
	planWorker(t, s, f, nil)
	f.setSessions("box", leader) // the leader is still interrupted: only the worker set changed
	if _, ok := s.digestEntry(ctx, queued, ""); ok {
		t.Fatal("a wake queued for the earlier worker set reached the supervisor after a new worker joined")
	}
}

// An acceptance puts the row it wrote into memory, DoneAt with the nanoseconds of the moment, while a store may keep
// microseconds. After a restart the same accepted worker must give the same generation and orphan key, or the
// orphaned leader's supervisor is woken again (#13084).
func TestAcceptedWorkerGenerationSurvivesAReload(t *testing.T) {
	s, f := newQuietServiceOn(t, todoTestDB(t))
	root := startTaskLeader(t, s, f)
	child := planWorker(t, s, f, nil)
	ctx := t.Context()
	now := time.Now().UTC()
	linkedLongAgo(s, root.ID)
	leader := proto.Session{SessionID: root.Agents[0].SessionID, MachineID: "box", Host: "herdr", Agent: "claude",
		Status: proto.StatusInterrupted, UpdatedAt: now.Add(-time.Hour),
		Capabilities: &proto.SessionCapabilities{Read: true, Terminal: true}}
	f.setSessions("box", leader)
	if _, err := s.closeTodo(ctx, child.ID, reviewClose(true, "accepted"), nil); err != nil {
		t.Fatal(err)
	}
	s.orphanWatch(ctx, now)
	before, ok := s.orphanSignal(root)
	if !ok || before.WorkerSet == "" {
		t.Fatalf("the accepted worker gave the orphaned leader no generation: %+v", before)
	}
	reloadTodos(t, s) // a restart: every DoneAt as Postgres keeps it
	linkedLongAgo(s, root.ID)
	s.orphanWatch(ctx, now.Add(time.Minute))
	after, ok := s.orphanSignal(root)
	if !ok || after.WorkerSet != before.WorkerSet || after.Key != before.Key {
		t.Fatalf("the same accepted worker gave another generation after a reload:\n%s\n%s", before.Key, after.Key)
	}
}

// A closed session resumed for a task still shows how it ended until its computer lists it anew. That old row is not the
// session's end: it gets the time a new session has, then counts.
func TestAResumedSessionsOldRowIsNotItsEnd(t *testing.T) {
	ctx := t.Context()
	s, f := newQuietService(t)
	todo, err := s.createTodo(ctx, "Resumed task", "Collect task evidence.", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	s.superviseTodo(ctx, todo.ID, "conv1", []string{"Tests pass"}, 30)
	stale := closedAgent(time.Now().Add(-time.Hour))
	stale.TurnError = "API Error: 500"
	f.setSessions("box", stale)
	if err := s.linkTodoAgent(ctx, todo.ID, "box", "s1", "Resumed task", "/code/app", "claude"); err != nil {
		t.Fatal(err)
	}
	linked := todoNow(s, todo.ID).Agents[0].LinkedAt
	gone := func(after time.Duration) bool {
		s.orphanWatch(ctx, linked.Add(after))
		_, ok := s.orphanSignal(todoNow(s, todo.ID))
		return ok
	}
	for _, after := range []time.Duration{time.Second, supervision.UnlistedStartGrace - time.Second} {
		if gone(after) {
			t.Fatalf("%s after the resume its old row was taken for its end", after)
		}
	}
	if !gone(supervision.UnlistedStartGrace) {
		t.Fatal("a session that never came back is never reported")
	}
}

// A session at work again since the pass that found it gone is not reported: the digest looks once more as it goes out.
func TestSessionGoneIsCheckedAgainAsItIsReported(t *testing.T) {
	ctx := t.Context()
	s, f := newQuietService(t)
	todo := orphanTask(t, s)
	closed := closedAgent(time.Now().Add(-time.Hour))
	f.setSessions("box", closed)
	s.orphanWatch(ctx, time.Now())
	g, ok := s.orphanSignal(todoNow(s, todo.ID))
	if !ok {
		t.Fatal("the closed session was not found gone")
	}
	if _, ok := s.digestEntry(ctx, g, ""); !ok {
		t.Fatal("a session that is gone was not reported")
	}
	working := closed
	working.Status, working.State, working.PaneID = proto.StatusWorking, proto.StateWorking, "w1:p1"
	f.setSessions("box", working)
	if _, ok := s.digestEntry(ctx, g, ""); ok {
		t.Fatal("a working session was reported gone")
	}
}
