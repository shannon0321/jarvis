package assistant

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/conditions"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type fixedConditionClock struct{ at time.Time }

func (c fixedConditionClock) Now() time.Time                     { return c.at }
func (fixedConditionClock) After(time.Duration) <-chan time.Time { return nil }

func pinConditionClock(s *Service) {
	s.conditions = conditions.New(conditions.Dependencies{
		Store: storeOf[conditions.Store](s), Host: conditionHost{s},
		Clock: fixedConditionClock{time.Now()}, Logf: s.logf,
	})
}

func stepConditions(t *testing.T, s *Service) {
	t.Helper()
	if err := s.conditions.Step(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestConditionSessionAddressesWakeOnAnUnreadTurnEnd(t *testing.T) {
	ctx := t.Context()
	s, f := newQuietServiceOn(t, todoTestDB(t))
	pinConditionClock(s)
	f.devices = []Device{{ID: "server", Online: true}, {ID: "box", Online: true}}
	peer := proto.Session{MachineID: "box", SessionID: "peer", Status: proto.StatusWorking}
	f.setSessions("box", peer)
	register := func(id, machine, target string) proto.ToolResult {
		t.Helper()
		return s.mcpCallRun(ctx, "server", "conv1", "watch_register", mustJSON(map[string]any{
			"kind": "event", "subject": "session_id", "subject_id": id, "machine": machine, "target": target, "wake_on_change": true,
		}), true)
	}
	for _, bad := range []struct{ id, machine, want string }{
		{"box/absent", "", "session subject not found"},
		{"box/", "", "session_id is required"},
		{"box/nested/peer", "", "not a session id"},
		{"box/peer", "server", "machine conflicts"},
	} {
		res := register(bad.id, bad.machine, "idle")
		if !res.IsError || !strings.Contains(resultText(res), bad.want) {
			t.Fatalf("register %s on %s: %+v", bad.id, bad.machine, res)
		}
	}
	var ids []string
	for _, address := range []struct{ id, machine string }{{"box/peer", ""}, {"peer", "box"}} {
		res := register(address.id, address.machine, "idle")
		var watch assistantwire.WatchSummary
		if res.IsError || json.Unmarshal([]byte(resultText(res)), &watch) != nil || watch.Observation != proto.StatusWorking {
			t.Fatalf("register %s: %+v", address.id, res)
		}
		ids = append(ids, watch.ID)
	}
	stepConditions(t, s) // Both watches now have a scheduled backoff.
	peer.Status, peer.State = proto.StatusDone, proto.StateUnread
	f.setSessions("box", peer)
	s.SessionsChanged(ctx, DeviceSessions{MachineID: "box", Sessions: []proto.Session{peer}})
	stepConditions(t, s)
	if pending := s.conditions.Watches(ctx, conditions.Ref{Machine: "server", Session: "conv1"}, ""); len(pending) != 0 {
		t.Fatalf("completion did not advance both watches at the same clock instant: %+v", pending)
	}
	stepConditions(t, s)
	stepConditions(t, s)
	sends := sendOnces(f)
	if len(sends) != 2 {
		t.Fatalf("want one wake per watch, got %v", sends)
	}
	for _, id := range ids {
		if !slices.ContainsFunc(sends, func(p map[string]any) bool {
			msg, _ := p["text"].(string)
			return p["client_msg_id"] == id && p["session_id"] == "conv1" && strings.Contains(msg, "Session: box/peer. Observed: done.")
		}) {
			t.Fatalf("missing addressed completion for %s: %v", id, sends)
		}
	}

	for _, check := range []struct {
		status   string
		archived bool
		target   string
	}{
		{proto.StatusDone, false, "finished"},
		{proto.StatusIdle, false, "finished"},
		{proto.StatusOffline, false, "finished"},
		{proto.StatusInterrupted, false, "finished"},
		{proto.StatusIdle, true, "finished"},
		{proto.StatusOffline, false, "ended"},
		{proto.StatusIdle, true, "ended"},
	} {
		peer.Status, peer.Archived = check.status, check.archived
		f.setSessions("box", peer)
		res := register("box/peer", "", check.target)
		if res.IsError || !strings.Contains(resultText(res), `"state":"matched"`) {
			t.Fatalf("register %s against %+v: %+v", check.target, check, res)
		}
	}
	// Already-matched session registrations resolve in the tool answer and do not send duplicate wakes later.
	stepConditions(t, s)
	stepConditions(t, s)
	if got := sendOnces(f); len(got) != 2 {
		t.Fatalf("already-matched registrations emitted duplicate wakes: %v", got)
	}
}

func TestA2ACreateOpeningWatchFollowsMainHandoverAndAbnormalEnd(t *testing.T) {
	ctx := t.Context()
	store := &a2aLaunchTestStore{Store: todoTestDB(t)}
	s, f := newQuietServiceOn(t, store)
	store.process = s.agents.ProcessMessage
	pinConditionClock(s)
	f.devices = []Device{{ID: "server", Online: true}, {ID: "box", Online: true}}
	f.launcherList = []proto.Launcher{{Name: "codex", Agent: "codex"}}
	f.agentModels = map[string][]proto.AgentModel{"codex": {{ID: "demo-model"}}}
	f.startReply = func(args map[string]any, row *proto.Session) {
		row.MachineID, row.SessionID, row.Launcher = "box", args["session_id"].(string), "codex"
		row.Status, row.Starting = proto.StatusIdle, true
		f.sessions["box"] = []proto.Session{*row}
	}
	f.setSessions("server",
		proto.Session{MachineID: "server", SessionID: "conv1", Assistant: true, Status: proto.StatusIdle},
		proto.Session{MachineID: "server", SessionID: "conv2", Assistant: true, Status: proto.StatusIdle},
	)

	res := s.mcpCallRun(ctx, "server", "conv1", "a2a_create", json.RawMessage(
		`{"machine_id":"box","cwd":"/project","launcher":"codex","model":"demo-model","prompt":"Audit the module."}`), true)
	var created struct {
		Session string `json:"session_id"`
	}
	if res.IsError || json.Unmarshal([]byte(resultText(res)), &created) != nil || created.Session == "" {
		t.Fatalf("a2a_create: %+v", res)
	}
	stepConditions(t, s)
	s.handOverMainTasks(ctx, "conv1", "conv2")
	peer := proto.Session{MachineID: "box", SessionID: created.Session, Status: proto.StatusInterrupted}
	f.setSessions("box", peer)
	s.SessionsChanged(ctx, DeviceSessions{MachineID: "box", Sessions: []proto.Session{peer}})
	stepConditions(t, s)
	stepConditions(t, s)
	if got := sendOnces(f); len(got) != 1 || got[0]["session_id"] != "conv2" ||
		!strings.Contains(got[0]["text"].(string), "Session: box/"+created.Session+". Observed: interrupted.") {
		t.Fatalf("want interrupted completion wake on successor Main conv2, got %v", got)
	}
}

func TestA2ACreateWakesMainOnceWhenItsStandalonePeerFinishes(t *testing.T) {
	ctx := t.Context()
	store := &a2aLaunchTestStore{Store: todoTestDB(t)}
	s, f := newQuietServiceOn(t, store)
	store.process = s.agents.ProcessMessage
	pinConditionClock(s)
	f.devices = []Device{{ID: "server", Online: true}, {ID: "box", Online: true}}
	f.launcherList = []proto.Launcher{{Name: "codex", Agent: "codex"}}
	f.agentModels = map[string][]proto.AgentModel{"codex": {{ID: "demo-model"}}}
	f.startReply = func(args map[string]any, row *proto.Session) {
		row.MachineID, row.SessionID, row.Launcher = "box", args["session_id"].(string), "codex"
		row.Status, row.Starting = proto.StatusIdle, true
		f.sessions["box"] = []proto.Session{*row}
	}
	f.setSessions("server", proto.Session{MachineID: "server", SessionID: "conv1", Assistant: true, Status: proto.StatusWorking})

	res := s.mcpCallRun(ctx, "server", "conv1", "a2a_create", json.RawMessage(
		`{"machine_id":"box","cwd":"/project","launcher":"codex","model":"demo-model","prompt":"Inspect the design without editing."}`), true)
	var created struct {
		Session string `json:"session_id"`
	}
	if res.IsError || json.Unmarshal([]byte(resultText(res)), &created) != nil || created.Session == "" {
		t.Fatalf("a2a_create: %+v", res)
	}
	if todo := s.activeTodoOf("box", created.Session); todo != "" {
		t.Fatalf("standalone peer acquired a to-do: %s", todo)
	}
	stepConditions(t, s)
	watches := s.conditions.Watches(ctx, conditions.Ref{Machine: "server", Session: "conv1"}, "")
	if len(watches) != 1 || watches[0].State != "waiting" || watches[0].Observation != proto.StatusWorking {
		t.Fatalf("launch did not arm a watch for its opening turn: %+v", watches)
	}
	pinConditionClock(s) // The completion watch survives a Manager replacement.
	peer := proto.Session{MachineID: "box", SessionID: created.Session, Status: proto.StatusDone, State: proto.StateUnread}
	f.setSessions("box", peer)
	s.SessionsChanged(ctx, DeviceSessions{MachineID: "box", Sessions: []proto.Session{peer}})
	stepConditions(t, s)
	stepConditions(t, s)
	if len(sendOnces(f)) != 0 {
		t.Fatal("the watch interrupted a busy Main")
	}
	main := proto.Session{MachineID: "server", SessionID: "conv1", Assistant: true, Status: proto.StatusIdle}
	f.setSessions("server", main)
	s.SessionsChanged(ctx, DeviceSessions{MachineID: "server", Sessions: []proto.Session{main}})
	stepConditions(t, s)
	s.SessionsChanged(ctx, DeviceSessions{MachineID: "box", Sessions: []proto.Session{peer}})
	stepConditions(t, s)
	if got := sendOnces(f); len(got) != 1 || got[0]["session_id"] != "conv1" || got[0]["client_msg_id"] != watches[0].ID ||
		!strings.Contains(got[0]["text"].(string), "Session: box/"+created.Session+". Observed: done.") {
		t.Fatalf("want one peer completion wake to Main, got %v", got)
	}
}

func TestLeaseWakeAdmissionAfterSessionLookup(t *testing.T) {
	for _, scenario := range []string{"release during lookup", "idle after unrelated signal", "handover during send"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			s, f := newQuietServiceOn(t, todoTestDB(t))
			pinConditionClock(s)
			owner := conditions.Ref{Machine: "server", Session: "conv1"}
			row := proto.Session{MachineID: owner.Machine, SessionID: owner.Session, Status: proto.StatusIdle}
			successor := proto.Session{MachineID: owner.Machine, SessionID: "conv2", Status: proto.StatusIdle}
			f.setSessions("server", row, successor)
			acquire := func(ref conditions.Ref) conditions.Lease {
				t.Helper()
				l, err := s.conditions.Acquire(ctx, ref, assistantwire.ResourceRequest{Key: "build", Mode: "exclusive"}, time.Second, time.Minute)
				if err != nil {
					t.Fatal(err)
				}
				return l
			}
			first := acquire(conditions.Ref{Machine: "server", Session: "builder"})
			next := acquire(owner)
			if err := s.conditions.Release(ctx, first.Owner, first.ID); err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "release during lookup":
				released := false
				f.mu.Lock()
				f.beforeSessionGet = func() {
					if err := s.conditions.Release(ctx, owner, next.ID); err != nil {
						t.Fatal(err)
					}
					released = true
				}
				f.mu.Unlock()
				stepConditions(t, s)
				if !released || len(sendOnces(f)) != 0 {
					t.Fatalf("released=%v, sends=%v", released, sendOnces(f))
				}
			case "idle after unrelated signal":
				row.Status = proto.StatusWorking
				f.setSessions("server", row)
				stepConditions(t, s)
				s.conditions.SessionsChanged()
				stepConditions(t, s)
				if len(sendOnces(f)) != 0 {
					t.Fatal("busy owner was interrupted")
				}
				row.Status = proto.StatusIdle
				f.setSessions("server", row)
				s.conditions.SessionsChanged()
				stepConditions(t, s)
				if got := sendOnces(f); len(got) != 1 || got[0]["client_msg_id"] != next.Wait {
					t.Fatalf("idle edge before expiry: %v", got)
				}
			case "handover during send":
				f.mu.Lock()
				f.onSendOnce = func(f *fakeHub, _ map[string]any) {
					f.onSendOnce = nil
					if err := s.conditions.ReassignSession(ctx, owner.Session, successor.MachineID, successor.SessionID); err != nil {
						t.Error(err)
					}
				}
				f.mu.Unlock()
				stepConditions(t, s)
				stepConditions(t, s)
				stepConditions(t, s)
				got := sendOnces(f)
				if len(got) != 2 || got[0]["client_msg_id"] != next.Wait || got[1]["client_msg_id"] == next.Wait ||
					got[1]["session_id"] != successor.SessionID || !strings.Contains(got[1]["text"].(string), next.Wait) {
					t.Fatalf("send-once bindings: %v", got)
				}
			}
		})
	}
}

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

// A helper started by a worker with a2a_create answers to that worker (even across computers) rather than waking Main:
// - when the helper finishes or dies without replying, the worker is woken and Main hears nothing;
// - when the helper already sent an a2a_send back to the worker, the opening watch does not wake the worker a second time;
// - while the helper runs, the worker is not treated as stopped;
// - once the worker is released, the helper counts as a worker and reports to Main.
func TestWorkerHelperAnswersToItsAskerNotMain(t *testing.T) {
	setup := func(t *testing.T) (*Service, *fakeHub, Todo, string) {
		t.Helper()
		ctx := t.Context()
		store := &a2aLaunchTestStore{Store: todoTestDB(t)}
		s, f := newQuietServiceOn(t, store)
		store.process = s.agents.ProcessMessage
		pinConditionClock(s)
		f.devices = []Device{{ID: "server", Online: true}, {ID: "box-a", Online: true}, {ID: "box-b", Online: true}}
		f.launcherList = []proto.Launcher{{Name: "codex", Agent: "codex"}}
		f.agentModels = map[string][]proto.AgentModel{"codex": {{ID: "demo-model"}}}
		f.startReply = func(args map[string]any, row *proto.Session) {
			row.MachineID, row.SessionID, row.Launcher = "box-b", args["session_id"].(string), "codex"
			row.Status, row.Starting = proto.StatusWorking, false
			f.sessions["box-b"] = []proto.Session{*row}
		}
		f.setSessions("server", proto.Session{MachineID: "server", SessionID: "conv1", Assistant: true, Status: proto.StatusIdle})
		f.setSessions("box-a", proto.Session{MachineID: "box-a", SessionID: "worker-1", Cwd: "/project", Agent: "codex", Status: proto.StatusIdle})
		f.setSessions("box-b")
		task, err := s.createTodo(ctx, "Audit module", "", "conv1", "")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.linkTodoAgent(ctx, task.ID, "box-a", "worker-1", "Worker", "/project", "codex"); err != nil {
			t.Fatal(err)
		}
		if err := s.superviseTodo(ctx, task.ID, "conv1", []string{"Audit complete"}, 0); err != nil {
			t.Fatal(err)
		}
		res := s.mcpCallRun(ctx, "box-a", "worker-1", "a2a_create", json.RawMessage(
			`{"machine_id":"box-b","cwd":"/project","launcher":"codex","model":"demo-model","prompt":"Review the diff."}`), false)
		var created struct {
			Session string `json:"session_id"`
			Note    string `json:"note"`
		}
		if res.IsError || json.Unmarshal([]byte(resultText(res)), &created) != nil || created.Session == "" || !strings.Contains(created.Note, "instead of polling") {
			t.Fatalf("a2a_create: %+v", res)
		}
		// Link helper onto the same to-do as a spawned helper (Via: box-a/worker-1).
		if err := s.linkTodoAgentWithSource(ctx, task.ID, "box-b", created.Session, "Reviewer", "/project", "codex", "", "spawned", "box-a/worker-1"); err != nil {
			t.Fatal(err)
		}
		stepConditions(t, s)
		return s, f, task, created.Session
	}

	t.Run("helper finishes without replying wakes worker across computers and never Main", func(t *testing.T) {
		s, f, task, helperID := setup(t)
		ctx := t.Context()
		// While helper runs on box-b, worker-1 resting on box-a must not count as stopped.
		workerIdle := proto.Session{MachineID: "box-a", SessionID: "worker-1", Cwd: "/project", Agent: "codex", Status: proto.StatusDone,
			Facets: &proto.SessionFacets{Turn: &proto.TurnState{ID: "turn-w1", StartedAt: time.Now().Add(time.Second)}}}
		if s.workerTurnSettled(ctx, "box-a", workerIdle) {
			t.Fatal("worker was treated as stopped while its helper is still running")
		}
		// Helper finishes its turn without calling a2a_send.
		helperDone := proto.Session{MachineID: "box-b", SessionID: helperID, Cwd: "/project", Agent: "codex", Status: proto.StatusDone, State: proto.StateUnread,
			Facets: &proto.SessionFacets{Turn: &proto.TurnState{ID: "turn-h1", StartedAt: time.Now().Add(time.Second)}}}
		f.setSessions("box-b", helperDone)
		if s.workerTurnSettled(ctx, "box-b", helperDone) {
			t.Fatal("helper turn triggered supervisor worker_stopped while its asker is active")
		}
		s.SessionsChanged(ctx, DeviceSessions{MachineID: "box-b", Sessions: []proto.Session{helperDone}})
		stepConditions(t, s)
		stepConditions(t, s)
		if got := sendOnces(f); len(got) != 1 || got[0]["session_id"] != "worker-1" ||
			!strings.Contains(got[0]["text"].(string), "Session: box-b/"+helperID+". Observed: done.") {
			t.Fatalf("want one helper completion wake to worker-1, got %v", got)
		}
		if len(f.noticesTo("conv1")) != 0 || stopPending(s, task.ID) {
			t.Fatalf("Main was woken by helper: notices=%v pending=%v", f.noticesTo("conv1"), stopPending(s, task.ID))
		}
	})

	t.Run("helper already replied via a2a_send does not double-wake worker", func(t *testing.T) {
		s, f, _, helperID := setup(t)
		ctx := t.Context()
		replyRes := s.mcpCallRun(ctx, "box-b", helperID, "a2a_send", json.RawMessage(
			`{"machine_id":"box-a","session_id":"worker-1","text":"Review passed: 0 P0/P1."}`), false)
		if replyRes.IsError {
			t.Fatalf("a2a_send reply failed: %+v", replyRes)
		}
		before := len(sendOnces(f))
		// Opening watch must be deleted cleanly from State.Watches (zero zombie leak).
		if leftover := s.conditions.Watches(ctx, conditions.Ref{Machine: "box-a", Session: "worker-1"}, ""); len(leftover) != 0 {
			t.Fatalf("CancelOpeningFor leaked opening watch entries: %+v", leftover)
		}
		helperDone := proto.Session{MachineID: "box-b", SessionID: helperID, Cwd: "/project", Agent: "codex", Status: proto.StatusDone, State: proto.StateUnread}
		f.setSessions("box-b", helperDone)
		s.SessionsChanged(ctx, DeviceSessions{MachineID: "box-b", Sessions: []proto.Session{helperDone}})
		stepConditions(t, s)
		stepConditions(t, s)
		if after := sendOnces(f); len(after) != before {
			t.Fatalf("worker was woken again after helper already sent a2a_send: %v", after[before:])
		}
	})

	t.Run("when asker is released helper reports to supervisor", func(t *testing.T) {
		s, f, task, helperID := setup(t)
		ctx := t.Context()
		edit := s.todos.Edit()
		now := time.Now().UTC()
		cur := edit.Item(task.ID)
		for i := range cur.Agents {
			if cur.Agents[i].SessionID == "worker-1" {
				cur.Agents[i].ReleasedAt = &now
			}
		}
		edit.Close()
		helperDone := proto.Session{MachineID: "box-b", SessionID: helperID, Cwd: "/project", Agent: "codex", Status: proto.StatusDone, State: proto.StateUnread,
			Facets: &proto.SessionFacets{Turn: &proto.TurnState{ID: "turn-h2", StartedAt: time.Now().Add(time.Second)}}}
		f.setSessions("box-b", helperDone)
		if !s.workerTurnSettled(ctx, "box-b", helperDone) {
			t.Fatal("helper did not wake supervisor once its asker was released")
		}
	})
}
