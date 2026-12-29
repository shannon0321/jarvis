package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/assistant/causality"
	"github.com/shannon0321/jarvis/server/internal/assistant/taskleader"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// seatNode is the computer of a task's Agent. It answers session.start outside the fake hub's lock, as a real one does:
// what the start changes there reaches the Manager by itself, before or after the answer.
type seatNode struct {
	*fakeHub
	start func(args map[string]any) (proto.Session, error)
}

func (h *seatNode) DeviceCall(ctx context.Context, p DeviceCall) (json.RawMessage, error) {
	if p.Method != DeviceSessionStart {
		return h.fakeHub.DeviceCall(ctx, p)
	}
	var args map[string]any
	if err := json.Unmarshal(p.Params, &args); err != nil {
		return nil, err
	}
	h.mu.Lock()
	h.starts = append(h.starts, args)
	h.mu.Unlock()
	row, err := h.start(args)
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"session": row})
}

// holdSignals keeps the supervision signals of s in its outbox for the test, with the Manager running.
func holdSignals(t *testing.T, s *Service) {
	t.Helper()
	s.supervise.digestMu.Lock()
	t.Cleanup(s.supervise.digestMu.Unlock)
}

// seatedTask is a supervised task of conv1 on st whose Agent sits idle in /code/app on box.
func seatedTask(t *testing.T, st *managerstore.Store) (*Service, *seatNode, Todo, proto.Session) {
	t.Helper()
	s, f, task := newSupervisedServiceOn(t, st)
	holdSignals(t, s)
	requestTestIdle(t, s)
	old := workerRow(task.Agents[0], proto.StatusIdle, time.Now())
	old.Launcher, old.Model, old.PermissionMode = "codex", "old-model", proto.ModeBypass
	f.setSessions("box", old)
	f.mu.Lock()
	f.starts = nil
	f.mu.Unlock()
	node := &seatNode{fakeHub: f}
	setHub(s, node)
	return s, node, task, old
}

// otherModel plans task on its own to-do for another model, which its Agent cannot take.
func otherModel(task Todo) PlanTask {
	return PlanTask{Title: task.Title, Prompt: "Check the new build", Machine: "box", Cwd: "/code/app", ReuseTodo: task.ID,
		Model: "new-model", DoneWhen: []string{"The build result is recorded"}}
}

func shortSeatWindow(t *testing.T, budget time.Duration) {
	t.Helper()
	wait, poll, start := taskStartAdoptWait, taskStartAdoptPoll, nodeStartBudget
	taskStartAdoptWait, taskStartAdoptPoll, nodeStartBudget = 40*time.Millisecond, 5*time.Millisecond, budget
	t.Cleanup(func() { taskStartAdoptWait, taskStartAdoptPoll, nodeStartBudget = wait, poll, start })
}

// requireSeat checks, in the store and in memory, that next has task id's seat, that old was released with it, and that no
// launch is open. It answers when old was released.
func requireSeat(t *testing.T, s *Service, st *managerstore.Store, id, old, next string) time.Time {
	t.Helper()
	rows, err := st.ListAllTodoAgents(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var released time.Time
	seated := false
	for _, row := range rows {
		switch {
		case row.TodoID == id && row.SessionID == old:
			if row.ReleasedAt == nil || row.DismissedAt != nil {
				t.Fatalf("the replaced Agent is not released: %+v", row)
			}
			released = *row.ReleasedAt
		case row.TodoID == id && row.SessionID == next:
			seated = row.ReleasedAt == nil && row.Source == "manual" && row.Via == ""
		}
	}
	if !seated || released.IsZero() || s.activeTodoOf("box", next) != id || s.activeTodoOf("box", old) != "" {
		t.Fatalf("%s does not have the seat of %s alone: %+v, memory %+v", next, old, rows, todoNow(s, id).Agents)
	}
	if open, err := st.TaskSeatLaunches(t.Context()); err != nil || len(open) != 0 {
		t.Fatalf("open launches: %+v, %v", open, err)
	}
	return released
}

func TestTodoIDPlanCanReplaceARestingRuntime(t *testing.T) {
	st := todoTestDB(t)
	s, node, task, old := seatedTask(t, st)
	old.SourceKind, old.Status, old.State = proto.SourceRuntime, proto.StatusOffline, proto.StateOffline
	old.Capabilities = &proto.SessionCapabilities{Read: true, Send: true, StopCause: proto.StopIdle}
	node.setSessions("box", old)
	node.start = func(args map[string]any) (proto.Session, error) {
		return proto.Session{MachineID: "box", SessionID: args["session_id"].(string), Cwd: old.Cwd, Agent: old.Agent}, nil
	}
	if _, err := giveTask(t, s, "conv1", "", "Check the build", map[string]any{
		"todo_id": task.ID, "cwd": old.Cwd, "done_when": []string{"The build is checked"},
	}); err != nil {
		t.Fatal(err)
	}
	starts := startsOf(node.fakeHub)
	if len(starts) != 1 || starts[0]["resume_session_id"] != nil {
		t.Fatalf("expected one replacement, got %v, start error = %s", starts, todoNow(s, task.ID).StartError)
	}
	requireSeat(t, s, st, task.ID, old.SessionID, starts[0]["session_id"].(string))
}

func TestRestingSeatWithOutstandingWorkCannotBeReplaced(t *testing.T) {
	for _, row := range []proto.Session{
		{Status: proto.StatusOffline, Queued: []string{"next"}},
		{Status: proto.StatusOffline, PendingInteractions: 1},
		{Status: proto.StatusIdle, BackgroundWorking: true},
		{Status: proto.StatusIdle, Starting: true},
		{Status: proto.StatusWorking},
	} {
		if seatReplaceable(row, true) {
			t.Errorf("seat is still occupied: %+v", row)
		}
	}
}

func TestHeldOwnerInputKeepsTheRuntimeOnItsTask(t *testing.T) {
	s, node, task, old := seatedTask(t, todoTestDB(t))
	// The display row of an unlisted runtime carries its held input outside Queued.
	old.SourceKind, old.Status, old.State = proto.SourceRuntime, proto.StatusOffline, proto.StateOffline
	old.Capabilities = &proto.SessionCapabilities{Read: true}
	old.Undelivered = &[]proto.UndeliveredMessage{{State: proto.UndeliveredWaiting}}
	node.setSessions("box", old)
	if _, err := giveTask(t, s, "conv1", "", "Check the build", map[string]any{
		"todo_id": task.ID, "cwd": old.Cwd, "done_when": []string{"The build is checked"},
	}); err == nil || !strings.Contains(err.Error(), "already working on it") {
		t.Fatalf("plan with held input = %v", err)
	}
	if len(startsOf(node.fakeHub)) != 0 || s.activeTodoOf("box", old.SessionID) != task.ID {
		t.Fatal("lost the worker awaiting its input")
	}
}

// Continuing a task preserves its lineage across reuse and resume. The current permission mode
// determines whether an external send needs approval.
func TestTodoIDPlanKeepsItsLineageOnTheAgentThatGoesOn(t *testing.T) {
	for _, stopped := range []bool{false, true} {
		t.Run(map[bool]string{false: "running", true: "resumed"}[stopped], func(t *testing.T) {
			ctx, st := t.Context(), todoTestDB(t)
			s, node, task, old := seatedTask(t, st)
			s.causal = replayDomain(st)
			if _, err := reviewErr(s, task.ID, acceptEveryCriterion(task)); err != nil {
				t.Fatal(err)
			}
			if stopped {
				old.Status, old.Capabilities = proto.StatusOffline, &proto.SessionCapabilities{Read: true, StopCause: proto.StopTaskCompleted}
				node.setSessions("box", old)
			}
			// The Agent's only turn so far is the owner's, opened under the session's own ID.
			owner := hookwire.CausalContext{RootID: "own:first", Trust: hookwire.TrustOwner}
			if err := s.causal.Admit(ctx, "box", old.SessionID, old.SessionID, owner); err != nil {
				t.Fatal(err)
			}
			if err := s.causal.End(ctx, "box", old.SessionID, ""); err != nil {
				t.Fatal(err)
			}
			cause := hookwire.CausalContext{RootID: "demo", DispatchGen: 1, Trust: hookwire.TrustExternalUntrusted}
			if err := s.causal.Admit(ctx, "server", "conv1", cause.RootID, cause); err != nil {
				t.Fatal(err)
			}
			type input struct {
				id    string
				cause hookwire.CausalContext
				err   error
			}
			delivered := make(chan input, 4)
			reached := func(args map[string]any) {
				id, _ := args["client_msg_id"].(string)
				state, err := st.CausalState(ctx, "box", old.SessionID)
				delivered <- input{id: id, cause: causality.FromLineage(state.CausalLineage), err: err}
			}
			node.mu.Lock()
			node.onSend = func(_ *fakeHub, args map[string]any) {
				if args["session_id"] == old.SessionID {
					reached(args)
				}
			}
			node.mu.Unlock()
			node.start = func(args map[string]any) (proto.Session, error) {
				if args["resume_session_id"] != old.SessionID {
					return proto.Session{}, errors.New("a new Agent was started")
				}
				reached(args)
				return old, nil
			}
			plan := mustJSON(map[string]any{"tasks": []map[string]any{{"title": task.Title, "todo_id": task.ID, "agent": old.SessionID, "prompt": "Check the new evidence.",
				"machine": "box", "cwd": "/code/app", "done_when": []string{"The evidence is checked"}}}})
			if res := s.mcpCall(ctx, "server", "conv1", "task_plan", plan, true); res.IsError {
				t.Fatal(resultText(res))
			}
			requestTestIdle(t, s)
			if len(delivered) != 1 {
				t.Fatalf("the Agent got the plan %d times, starts %v", len(delivered), startsOf(node.fakeHub))
			}
			if got := <-delivered; got.id == "" || got.err != nil || got.cause != cause {
				t.Fatalf("lineage as the plan reached the Agent = %+v, want %+v", got, cause)
			}
			if _, allowed, err := s.causal.AdmitRuleWork(ctx, "box", old.SessionID); err != nil || allowed {
				t.Fatalf("another automated hop was admitted: %t, %v", allowed, err)
			}
			// Full access reaches peer lookup. The synthetic peer is deliberately unregistered.
			args := mustJSON(map[string]any{"session_id": "peer:demo", "text": "Review the sample"})
			if res := s.mcpCall(ctx, "box", old.SessionID, "a2a_send", args, false); !res.IsError ||
				!strings.Contains(resultText(res), "no such peer is registered") {
				t.Fatalf("full access did not reach peer lookup: %s", resultText(res))
			}
			old.PermissionMode = proto.ModeDefault
			node.setSessions("box", old)
			if res := s.mcpCall(ctx, "box", old.SessionID, "a2a_send", args, false); !res.IsError ||
				!strings.Contains(resultText(res), "requires live owner approval") {
				t.Fatalf("the continued Agent is not fenced: %s", resultText(res))
			}
		})
	}
}

// A seat in a linked worktree opens in the repository's main checkout. A follow-up on the same to-do can keep
// that worker by naming it, or launch a new one by omitting agent.
func TestTodoIDPlanSelectsTheWorkerExplicitly(t *testing.T) {
	const main, blue, green = "/code/main", "/code/.worktrees/blue", "/code/.worktrees/green"
	for _, tc := range []struct {
		name, cwd, model string
		stopped, reused  bool
	}{
		{name: "named on the unchanged worktree", cwd: blue, reused: true},
		{name: "unnamed on the unchanged worktree", cwd: blue},
		{name: "unchanged worktree of a stopped Agent", cwd: blue, stopped: true, reused: true},
		{name: "sibling worktree", cwd: green},
		{name: "main checkout", cwd: main},
		{name: "another model", cwd: blue, model: "new-model"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, st := t.Context(), todoTestDB(t)
			s, node, task, _ := seatedTask(t, st)
			node.answerNode("worktree.status", func(_ string, raw json.RawMessage) (any, error) {
				var p struct {
					Cwd string `json:"cwd"`
				}
				if err := json.Unmarshal(raw, &p); err != nil {
					return nil, err
				}
				if p.Cwd == blue || p.Cwd == green {
					return proto.WorktreeStatus{Worktree: true, Path: p.Cwd, Root: main}, nil
				}
				return proto.WorktreeStatus{Path: p.Cwd}, nil
			})
			node.start = func(args map[string]any) (proto.Session, error) {
				if id, _ := args["resume_session_id"].(string); id != "" {
					return proto.Session{MachineID: "box", SessionID: id, Cwd: main, Agent: "codex"}, nil
				}
				cwd, _ := args["cwd"].(string)
				id, _ := args["session_id"].(string)
				return proto.Session{MachineID: "box", SessionID: id, Cwd: cwd, RepoRoot: main, Agent: "codex"}, nil
			}
			plan := func(cwd, model, prompt, worker string) {
				t.Helper()
				next := otherModel(task)
				next.Cwd, next.Model, next.Prompt, next.who = cwd, model, prompt, worker
				if _, err := s.planTasksIn(ctx, "conv1", next); err != nil {
					t.Fatal(err)
				}
				requestTestIdle(t, s)
			}
			plan(blue, "first-model", "Build it in the worktree.", "")
			starts := startsOf(node.fakeHub)
			if len(starts) != 1 || starts[0]["cwd"] != main || !strings.Contains(starts[0]["prompt"].(string), blue) {
				t.Fatalf("the seat did not open in the main checkout for its worktree: %v", starts)
			}
			seat, _ := starts[0]["session_id"].(string)
			row := proto.Session{MachineID: "box", SessionID: seat, Cwd: main, RepoRoot: main, Agent: "codex", Launcher: "codex",
				Model: "first-model", PermissionMode: proto.ModeBypass, Status: proto.StatusIdle, UpdatedAt: time.Now()}
			if tc.stopped {
				row.Status, row.Capabilities = proto.StatusOffline, &proto.SessionCapabilities{Read: true, StopCause: proto.StopTaskCompleted}
			}
			node.setSessions("box", row)
			if _, err := reviewErr(s, task.ID, acceptEveryCriterion(todoNow(s, task.ID))); err != nil {
				t.Fatal(err)
			}

			var worker string
			if tc.reused {
				worker = seat
			}
			plan(tc.cwd, tc.model, "Check the figures again.", worker)
			starts = startsOf(node.fakeHub)[1:]
			fresh := slices.DeleteFunc(slices.Clone(starts), func(args map[string]any) bool { return args["resume_session_id"] == seat })
			if !tc.reused {
				if len(starts) != 1 || len(fresh) != 1 || fresh[0]["cwd"] != main || strings.Contains(toSession2(node.fakeHub, "box", seat), "Check the figures again.") {
					t.Fatalf("the plan did not take one new Agent: starts %v, sent %q", starts, toSession2(node.fakeHub, "box", seat))
				}
				next, _ := fresh[0]["session_id"].(string)
				requireSeat(t, s, st, task.ID, seat, next)
				return
			}
			got := toSession2(node.fakeHub, "box", seat)
			if tc.stopped {
				got, _ = starts[0]["prompt"].(string)
			}
			if len(fresh) != 0 || len(starts) != map[bool]int{false: 0, true: 1}[tc.stopped] || !strings.Contains(got, "Check the figures again.") || s.activeTodoOf("box", seat) != task.ID {
				t.Fatalf("the worktree's Agent did not go on: starts %v, got %q, links %+v", starts, got, todoNow(s, task.ID).Agents)
			}
		})
	}
}

// A plan that loses the answer to its start looks as long as any plan start does. Then it tells that the start is
// unconfirmed and keeps it reserved: the Agent takes the seat once its computer shows it, under whichever ID it runs, and a
// launch that never came up is told as a failed start. None of it starts a second Agent.
func TestPlanSeatSettlesALostStartAnswer(t *testing.T) {
	for _, tc := range []struct {
		name   string
		settle func(t *testing.T, s *Service, node *seatNode, st *managerstore.Store, late func() proto.Session) *Service
	}{
		{"its computer lists it later", func(t *testing.T, s *Service, node *seatNode, _ *managerstore.Store, late func() proto.Session) *Service {
			late()
			node.mu.Lock()
			list := slices.Clone(node.sessions["box"])
			node.mu.Unlock()
			s.SessionsChanged(t.Context(), DeviceSessions{MachineID: "box", Sessions: list})
			return s
		}},
		{"the Manager restarted meanwhile", func(t *testing.T, _ *Service, node *seatNode, st *managerstore.Store, late func() proto.Session) *Service {
			restarted := newServiceOn(t, node.fakeHub, st)
			holdSignals(t, restarted)
			if err := restarted.recoverTaskStarts(t.Context(), time.Now()); err != nil {
				t.Fatal(err)
			}
			late()
			restarted.settleSeatLaunches(t.Context())
			return restarted
		}},
		{"the same plan runs again", func(t *testing.T, s *Service, _ *seatNode, _ *managerstore.Store, late func() proto.Session) *Service {
			late()
			plan, i, err := s.currentPlanAssignment(t.Context(), onlyTodo(s))
			if err != nil {
				t.Fatal(err)
			}
			s.startPlanTaskAsync(plan.ID, plan.Conversation, i, plan.Tasks[i], true, nil)
			return s
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			shortSeatWindow(t, time.Minute)
			ctx, st := t.Context(), todoTestDB(t)
			s, node, task, old := seatedTask(t, st)
			node.start = func(map[string]any) (proto.Session, error) { return proto.Session{}, relayedDeadline }
			if _, err := s.planTasksIn(ctx, "conv1", otherModel(task)); err != nil {
				t.Fatal(err)
			}
			requestTestIdle(t, s)
			launch := requireUnconfirmed(t, s, st, task.ID, old.SessionID)

			settled := tc.settle(t, s, node, st, func() proto.Session {
				late := proto.Session{MachineID: "box", SessionID: "own-id", Cwd: "/code/app", Agent: "codex", Status: proto.StatusWorking,
					UpdatedAt: time.Now(), Hierarchy: &proto.SessionHierarchy{CreationID: launch.Agent.SessionID}}
				node.setSessions("box", old, late)
				return late
			})
			requestTestIdle(t, settled)
			released := requireSeat(t, settled, st, task.ID, old.SessionID, "own-id")
			if got := storedSupervisePending(t, settled)[task.ID+"|"+sigWorkerFault]; got.Key != "" {
				t.Fatalf("the confirmed start is still told as unconfirmed: %+v", got)
			}
			plan, i, err := settled.currentPlanAssignment(ctx, todoNow(settled, task.ID))
			if err != nil || !slices.Contains(plan.Tasks[i].StartedAgents, agents.Ref{Machine: "box", Session: "own-id"}) || plan.Tasks[i].Error != "" {
				t.Fatalf("the plan does not name the Agent it started: %+v, %v", plan, err)
			}
			settled.settleSeatLaunches(ctx)
			settled.settleTaskSeat(ctx, task.ID)
			if again := requireSeat(t, settled, st, task.ID, old.SessionID, "own-id"); !again.Equal(released) {
				t.Fatalf("the old Agent was released again at %s, first at %s", again, released)
			}
			if starts, again := startsOf(node.fakeHub), toSession2(node.fakeHub, "box", "own-id"); len(starts) != 1 || again != "" {
				t.Fatalf("%d Agents were started, and the late one was sent its text again: %q", len(starts), again)
			}
		})
	}
}

// requireUnconfirmed checks that a plan's launch on task id is told as unconfirmed and stays reserved, with old in the seat.
func requireUnconfirmed(t *testing.T, s *Service, st *managerstore.Store, id, old string) managerstore.TaskSeatLaunch {
	t.Helper()
	launch, err := st.TaskSeatLaunch(t.Context(), id)
	if err != nil || launch.Agent.SessionID == "" || launch.PlanID == "" {
		t.Fatalf("the launch is not reserved: %+v, %v", launch, err)
	}
	if got := todoNow(s, id); got.StartError != "" || s.activeTodoOf("box", old) != id {
		t.Fatalf("an unconfirmed launch changed the seat: %+v", got)
	}
	text := i18n.T(s.lang(t.Context()), "assistant-tasks.request_unconfirmed")
	got := storedSupervisePending(t, s)[id+"|"+sigWorkerFault]
	if got.Key != "start-unknown@"+id || got.FaultKind != taskleader.FaultStartUnknown || got.Detail != text {
		t.Fatalf("its supervisor is not told: %+v", got)
	}
	items, _, err := s.feed(t.Context(), "conv1", time.Time{})
	if err != nil || !slices.ContainsFunc(items, func(it FeedItem) bool {
		return it.Kind == feedRouted && it.Ref == id && strings.Contains(string(it.Body), text)
	}) {
		t.Fatalf("the task's card does not say it: %+v, %v", items, err)
	}
	return launch
}

// The Agent of a lost answer that shows up while the plan still looks takes the seat at once: nothing is told.
func TestPlanSeatFindsItsAgentWhileItLooks(t *testing.T) {
	shortSeatWindow(t, time.Minute)
	ctx, st := t.Context(), todoTestDB(t)
	s, node, task, old := seatedTask(t, st)
	node.start = func(args map[string]any) (proto.Session, error) {
		id, _ := args["session_id"].(string)
		lists := 0
		node.mu.Lock()
		node.onList = func(f *fakeHub, _ string) {
			if lists++; lists == 3 {
				f.sessions["box"] = []proto.Session{old, {MachineID: "box", SessionID: id, Cwd: "/code/app", Agent: "codex", Status: proto.StatusWorking, UpdatedAt: time.Now()}}
			}
		}
		node.mu.Unlock()
		return proto.Session{}, context.DeadlineExceeded
	}
	if _, err := s.planTasksIn(ctx, "conv1", otherModel(task)); err != nil {
		t.Fatal(err)
	}
	requestTestIdle(t, s)
	starts := startsOf(node.fakeHub)
	next, _ := starts[0]["session_id"].(string)
	requireSeat(t, s, st, task.ID, old.SessionID, next)
	if got := storedSupervisePending(t, s)[task.ID+"|"+sigWorkerFault]; len(starts) != 1 || got.Key != "" {
		t.Fatalf("an answered launch: %d starts, signal %+v", len(starts), got)
	}
}

// A launch its computer never had ends as a failed start everyone can see, and frees the seat for an explicit retry.
func TestPlanSeatThatNeverStartedIsAFailedStart(t *testing.T) {
	for _, tc := range []struct {
		name string
		lost error // how the answer was lost
		told bool  // unconfirmed is told first; the dropped link has the plan look until the computer can say
	}{
		{"the computer can say only later", relayedDeadline, true},
		{"the link dropped and came back", rpc.ErrDropped, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			shortSeatWindow(t, 60*time.Millisecond)
			ctx, st := t.Context(), todoTestDB(t)
			s, node, task, old := seatedTask(t, st)
			unknown := func(string, json.RawMessage) (any, error) {
				return nil, &rpc.Error{Code: proto.CodeNotFound, Data: json.RawMessage(`{"reason":"unknown_session"}`)}
			}
			node.answerNode(DeviceSessionItems, unknown)
			if tc.told {
				node.answerNode(DeviceSessionItems, func(string, json.RawMessage) (any, error) { return nil, errors.New("records are still loading") })
			}
			node.start = func(map[string]any) (proto.Session, error) { return proto.Session{}, tc.lost }
			if _, err := s.planTasksIn(ctx, "conv1", otherModel(task)); err != nil {
				t.Fatal(err)
			}
			requestTestIdle(t, s)
			if tc.told {
				launch := requireUnconfirmed(t, s, st, task.ID, old.SessionID)
				time.Sleep(time.Until(launch.CanSettleAt))
				node.answerNode(DeviceSessionItems, unknown)
				s.settleSeatLaunches(ctx)
			}
			reason := i18n.T(s.lang(ctx), "assistant-tasks.start_not_recorded", i18n.Args{"machine": "box"})
			got := todoNow(s, task.ID)
			if !got.FailedStart() || got.StartError != reason || !strings.Contains(feedKinds(s, "conv1"), feedReceipt) {
				t.Fatalf("the failed start is not told: %+v, feed %s", got, feedKinds(s, "conv1"))
			}
			if signal := storedSupervisePending(t, s)[task.ID+"|"+sigWorkerFault]; signal.FaultKind != taskleader.FaultStartFailed {
				t.Fatalf("its supervisor heard %+v", signal)
			}
			if open, err := st.TaskSeatLaunches(ctx); err != nil || len(open) != 0 {
				t.Fatalf("the seat is still reserved: %+v, %v", open, err)
			}
			s.settleSeatLaunches(ctx)
			if starts := startsOf(node.fakeHub); len(starts) != 1 {
				t.Fatalf("a second Agent was started by itself: %v", starts)
			}

			node.start = func(args map[string]any) (proto.Session, error) {
				id, _ := args["session_id"].(string)
				return proto.Session{MachineID: "box", SessionID: id, Cwd: "/code/app", Agent: "codex"}, nil
			}
			if _, err := s.retryTaskWith(ctx, task.ID, retryWith{by: "user"}); err != nil {
				t.Fatal(err)
			}
			requestTestIdle(t, s)
			starts := startsOf(node.fakeHub)
			if len(starts) != 2 || todoNow(s, task.ID).StartError != "" {
				t.Fatalf("the retry did not start one Agent: %v, %+v", starts, todoNow(s, task.ID))
			}
			next, _ := starts[1]["session_id"].(string)
			requireSeat(t, s, st, task.ID, old.SessionID, next)
		})
	}
}

// A task's new Agent opens in the task's workspace, and its computer lists it before it answers the start. The workspace
// scan leaves it to its launch, which has the seat's only write and retires the Agent it replaces. A session the owner
// opens there joins the task as ever.
func TestWorkspaceScanLeavesAReservedSeatToItsLaunch(t *testing.T) {
	for _, tc := range []struct {
		name    string
		ownID   bool // only the answer names the session: the scan cannot know whose it is
		refused bool // the start is answered as failed, yet the Agent runs and can have its first input
	}{
		{name: "listed under the reserved identity"},
		{name: "listed under an ID only the answer names", ownID: true},
		{name: "listed though the start is answered as failed", refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, st := t.Context(), todoTestDB(t)
			s, node, task, old := seatedTask(t, st)
			if _, err := s.linkTodoSpace(ctx, task.ID, "box", "blue"); err != nil {
				t.Fatal(err)
			}
			owners := proto.Session{MachineID: "box", SessionID: "owner-opened", SpaceName: "blue", Cwd: "/code/app", Agent: "codex",
				Status: proto.StatusWorking, UpdatedAt: time.Now()}
			next, scanned := owners, ""
			list := func() {
				rows := []proto.Session{old, owners, next}
				node.setSessions("box", rows...)
				s.SessionsChanged(ctx, DeviceSessions{MachineID: "box", Sessions: rows})
			}
			node.start = func(args map[string]any) (proto.Session, error) {
				if next.SessionID, _ = args["session_id"].(string); tc.ownID {
					next.SessionID = "own-id"
				}
				list()
				scanned = s.activeTodoOf("box", next.SessionID)
				if tc.refused {
					return proto.Session{}, &rpc.Error{Code: "internal", Message: "the terminal did not answer"}
				}
				return next, nil
			}
			if _, err := s.planTasksIn(ctx, "conv1", otherModel(task)); err != nil {
				t.Fatal(err)
			}
			requestTestIdle(t, s)
			if (scanned != "") != tc.ownID {
				t.Fatalf("the workspace scan put %s on %q before its launch answered", next.SessionID, scanned)
			}
			if tc.refused {
				requireUnconfirmed(t, s, st, task.ID, old.SessionID)
				list()
				requestTestIdle(t, s)
			}
			released := requireSeat(t, s, st, task.ID, old.SessionID, next.SessionID)
			list()
			requestTestIdle(t, s)
			s.settleSeatLaunches(ctx)
			if again := requireSeat(t, s, st, task.ID, old.SessionID, next.SessionID); !again.Equal(released) {
				t.Fatalf("the old Agent was released again at %s, first at %s", again, released)
			}
			if starts := startsOf(node.fakeHub); len(starts) != 1 || todoNow(s, task.ID).StartError != "" {
				t.Fatalf("the launch was repeated or told as failed: %v, %+v", starts, todoNow(s, task.ID))
			}
			waitFor(t, "the owner's session on the task through its workspace", func() bool {
				rows, err := st.ListAllTodoAgents(ctx)
				return err == nil && slices.ContainsFunc(rows, func(row managerstore.TodoAgentRow) bool {
					return row.TodoID == task.ID && row.SessionID == "owner-opened" && row.Source == "space" && row.ReleasedAt == nil
				})
			})
		})
	}
}

// preparedDevs is a computer whose supervisors start without their first input and keep the launch's ID beside their own.
type preparedDevs struct{ *fleetDevs }

func (preparedDevs) NodeAnnounced(_, capability string) bool {
	return capability == nodeproto.SessionToolPreparation || capability == nodeproto.CreationReceipt
}

// A supervisor's session and the launch its first input waits for have different IDs. A reservation keeps both, so a late
// answer still seats that session and gives it that input, once and under the plan's lineage.
func TestLateSupervisorSeatGetsItsPreparedInputOnce(t *testing.T) {
	shortSeatWindow(t, time.Minute)
	ctx, st := t.Context(), todoTestDB(t)
	s, f := newQuietServiceOn(t, st)
	holdSignals(t, s)
	s.causal = replayDomain(st)
	root, err := s.createTodo(ctx, "Ship the release", "Keep this brief.", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	s.superviseTodo(ctx, root.ID, "conv1", []string{"The release is out"}, 15)
	if err := s.linkTodoAgentWithSource(ctx, root.ID, "box", "leader01", "Leader", "/code/app", "claude", "", sourceLeader, ""); err != nil {
		t.Fatal(err)
	}
	devices := preparedDevs{newFleetDevs()}
	for _, id := range []string{"box", "server"} {
		devices.add(id, id)
	}
	old := proto.Session{MachineID: "box", SessionID: "leader01", Cwd: "/code/app", Agent: "claude", Launcher: "claude", Status: proto.StatusOffline,
		Capabilities: &proto.SessionCapabilities{Read: true, StopCause: proto.StopUser}}
	devices.setSessions("box", []proto.Session{old})
	f.setSessions("box", old)
	f.answerNode(assistantwire.DeviceDriverCapabilities, func(string, json.RawMessage) (any, error) {
		return assistantwire.DriverCapabilities{SeparateFirstInput: true, ModelReadback: true}, nil
	})
	f.answerNode(assistantwire.DeviceSessionPrepareTools, func(string, json.RawMessage) (any, error) {
		return assistantwire.PrepareToolsResult{Reachable: "mcp"}, nil
	})
	node := &seatNode{fakeHub: f, start: func(map[string]any) (proto.Session, error) { return proto.Session{}, relayedDeadline }}
	setHub(s, node)
	s.devs = devices

	cause := hookwire.CausalContext{RootID: "demo", DispatchGen: 1, Trust: hookwire.TrustExternalUntrusted}
	id := saveStoredPlan(t, s, "conv1", PlanTask{Title: root.Title, Prompt: "Supervise the release.", Machine: "box", Cwd: "/code/app",
		Launcher: "claude", Role: roleLeader, ReuseTodo: root.ID, Causal: cause, DoneWhen: []string{"The release is out"}})
	if _, err := dispatchStoredPlan(ctx, s, id); err != nil {
		t.Fatal(err)
	}
	requestTestIdle(t, s)
	starts := startsOf(f)
	if len(starts) != 1 || starts[0]["first_input_deferred"] != true {
		t.Fatalf("the supervisor was not prepared once: %v", starts)
	}
	native, _ := starts[0]["session_id"].(string)
	prepared, _ := starts[0]["creation_id"].(string)
	launch, err := st.TaskSeatLaunch(ctx, root.ID)
	if err != nil || native == "" || prepared == "" || native == prepared || launch.Agent.SessionID != native || launch.LaunchID != prepared {
		t.Fatalf("the reservation does not keep both IDs: session %q, launch %q, %+v, %v", native, prepared, launch, err)
	}

	late := proto.Session{MachineID: "box", SessionID: native, Cwd: "/code/app", Agent: "claude", Launcher: "claude", Status: proto.StatusIdle,
		UpdatedAt: time.Now(), Hierarchy: &proto.SessionHierarchy{CreationID: prepared}}
	devices.setSessions("box", []proto.Session{old, late})
	f.setSessions("box", old, late)
	for range 2 {
		s.settleSeatLaunches(ctx)
		s.retryTaskFirstInputs(ctx)
	}
	f.mu.Lock()
	inputs := slices.Clone(f.sentOnce)
	f.mu.Unlock()
	if len(inputs) != 1 || inputs[0]["session_id"] != native || inputs[0]["client_msg_id"] != "first-input-"+prepared ||
		!strings.Contains(inputs[0]["text"].(string), "Supervise the release.") {
		t.Fatalf("the prepared input: %v", inputs)
	}
	state, err := st.CausalState(ctx, "box", native)
	if err != nil || causality.FromLineage(state.CausalLineage) != cause {
		t.Fatalf("the late input's lineage = %+v, %v", state, err)
	}
	lead, ok := todoSupervisorAgent(todoNow(s, root.ID))
	if open, err := st.TaskSeatLaunches(ctx); err != nil || len(open) != 0 || !ok || lead.SessionID != native || len(startsOf(f)) != 1 {
		t.Fatalf("supervisor %+v, open launches %+v, %v", lead, open, err)
	}
}
