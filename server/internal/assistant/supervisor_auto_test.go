package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/autosupervise"
	"github.com/shannon0321/jarvis/server/internal/assistant/sessioncap"
	"github.com/shannon0321/jarvis/server/internal/assistant/taskleader"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// autoRequest is newSupervisedService with a supervisor Agent asked for: a task of the main conversation conv1, its Agent
// s1 on box at work. The next Agent the fake hub starts is s2.
func autoRequest(t *testing.T) (*Service, *fakeHub, Todo) {
	t.Helper()
	s, f, todo := newSupervisedService(t)
	wantSupervisors(t, s)
	listAutoAgents(s, f)
	return s, f, todoNow(s, todo.ID)
}

// wantSupervisors chooses a supervisor Agent for every request, as a plan with supervisor: true does, and starts none yet.
func wantSupervisors(t *testing.T, s *Service) {
	t.Helper()
	for _, todo := range s.todosOf(t.Context(), "*") {
		if todo.Supervision != nil {
			choose(t, s, cmp.Or(todo.PartOf, todo.ID), taskleader.ByAgent)
		}
	}
}

// choose records who is to supervise to-do id, and changes nothing else.
func choose(t *testing.T, s *Service, id string, choice taskleader.Choice) {
	t.Helper()
	if _, err := s.editTodo(t.Context(), id, managerstore.TodoEdit{SupervisorChoice: new(string(choice))}); err != nil {
		t.Fatal(err)
	}
}

// listAutoAgents lists every Agent a to-do holds as a running session on its computer.
func listAutoAgents(s *Service, f *fakeHub) {
	byMachine := map[string][]proto.Session{"server": {{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle}}}
	for _, t := range s.todosOf(context.Background(), "*") {
		for _, a := range t.Agents {
			byMachine[a.MachineID] = append(byMachine[a.MachineID], proto.Session{SessionID: a.SessionID, MachineID: a.MachineID, Cwd: a.Cwd,
				Agent: "claude", Status: proto.StatusWorking, UpdatedAt: time.Now()})
		}
	}
	for machine, list := range byMachine {
		f.setSessions(machine, list...)
	}
}

// reviewWaits puts the to-do in front of its supervisor's review and raises the signal for it.
func reviewWaits(t *testing.T, s *Service, id string) {
	t.Helper()
	s.reviewStoppedWorkers(t.Context(), todoNow(s, id))
	s.signal(superviseSignal{Todo: id, Kind: sigWorkerStopped, Key: "test-worker-turn@" + id})
}

// supervisorAgentOf is the supervisor Agent row of to-do id, once it has one.
func supervisorAgentOf(s *Service, id string) (TodoAgent, bool) {
	t, _ := s.todoNow(id)
	return todoSupervisorAgent(t)
}

// toSession joins the texts sent into the Agent's actual session.
func toSession(f *fakeHub, agent TodoAgent) string {
	return strings.Join(sendsTo(f, agent.MachineID, agent.SessionID), "\n---\n")
}

func hideListedAgent(f *fakeHub, agent TodoAgent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sessions[agent.MachineID] = slices.DeleteFunc(f.sessions[agent.MachineID], func(s proto.Session) bool {
		return s.SessionID == agent.SessionID
	})
}

func TestTheFirstReviewStartsOneSupervisorAndTellsTheMainConversationNothing(t *testing.T) {
	s, f, todo := autoRequest(t)
	reviewWaits(t, s, todo.ID)
	waitFor(t, "the supervisor Agent", func() bool { _, ok := supervisorAgentOf(s, todo.ID); return ok })
	lead, _ := supervisorAgentOf(s, todo.ID)
	if lead.SessionID != "s2" || lead.MachineID != "box" || lead.Source != sourceLeader || f.agentCount() != 2 {
		t.Fatalf("supervisor row %+v after %d starts", lead, f.agentCount())
	}
	listAutoAgents(s, f)
	waitFor(t, "the review in the supervisor's session", func() bool { return strings.Contains(toSession(f, lead), "the worker ended its turn") })
	cur, _ := s.todoNow(todo.ID)
	v := cur.Supervision
	if !isMemberSupervised(cur) || v.Supervisor != leaderRef(lead.MachineID, lead.SessionID) || v.SupervisorSource != autosupervise.Auto || v.Above != "conv1" {
		t.Fatalf("not adopted: %+v", v)
	}
	if got := f.notices(); len(got) != 0 {
		t.Fatalf("the main conversation was told: %q", got)
	}
	if got := sendsTo(f, "box", "s1"); len(got) != 0 {
		t.Fatalf("the Agent already working was told something: %q", got)
	}
	first := toSession(f, lead)
	for _, want := range []string{"Persona · supervision", "修登录崩溃", "worker_stopped"} {
		if !strings.Contains(first, want) {
			t.Errorf("the supervisor's messages lack %q:\n%s", want, first)
		}
	}
	f.mu.Lock()
	start := f.starts[len(f.starts)-1]
	f.mu.Unlock()
	if start["cwd"] == nil {
		t.Fatalf("start: %v", start)
	}
	if strings.Contains(start["prompt"].(string), "hand its parts to workers") || start["permission_mode"] != "bypassPermissions" {
		t.Fatalf("the supervisor's start: %v", start)
	}
}

func TestTheFirstReviewLaunchesTheSupervisorOnTheWorkersPreset(t *testing.T) {
	for _, tc := range []struct {
		name, workerTier, model, effort string
		noSupervisor, rule              bool
	}{
		{name: "dedicated preset", workerTier: "custom", model: "custom-leader", effort: "high"},
		{name: "default supervisor", workerTier: "simple", model: "general-leader"},
		{name: "matching worker launch", workerTier: "simple", noSupervisor: true, model: "simple-model"},
		{name: "paired settings take precedence over the start default", workerTier: "custom", rule: true, model: "custom-leader", effort: "high"},
		{name: "leader rule without a pair", workerTier: "simple", rule: true, model: "owner-leader", effort: "low"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			s, f := newQuietServiceOn(t, todoTestDB(t))
			f.mu.Lock()
			f.zshrc = map[string][]proto.Launcher{"box": {{Name: "example-relay", Source: "zshrc"}}}
			f.mu.Unlock()
			tiers := map[string]ModelTier{
				"custom":            {Launcher: "example-relay", Model: "custom-worker"},
				"supervisor-custom": {Launcher: "example-relay", Model: "custom-leader", Effort: "high"},
				"simple":            {Launcher: "example-relay", Model: "simple-model"},
				"owner":             {Launcher: "example-relay", Model: "owner-leader", Effort: "low"},
			}
			if !tc.noSupervisor {
				tiers["supervisor"] = ModelTier{Launcher: "example-relay", Model: "general-leader"}
			}
			saveTiers(t, s, tiers)
			if tc.rule {
				s.startDefaultsFor = func(_ context.Context, facts StartFacts) (StartDefaults, bool, error) {
					if facts.Role == roleLeader {
						return StartDefaults{Presets: []PresetChoice{{Name: "owner"}}}, true, nil
					}
					return StartDefaults{}, false, nil
				}
			}
			task := PlanTask{Title: "Update the tests", Prompt: "Cover the regression", Machine: "box", Cwd: "/code/app",
				Tier: tc.workerTier, DoneWhen: []string{"The regression test passes"}}
			if _, err := s.planTasksIn(ctx, "conv1", task); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the worker link", func() bool { return len(onlyTodo(s).Agents) == 1 })
			todo := onlyTodo(s)
			wantSupervisors(t, s)
			listAutoAgents(s, f)
			reviewWaits(t, s, todo.ID)
			waitFor(t, "the supervisor link", func() bool { return isMemberSupervised(todoNow(s, todo.ID)) })
			starts := startsOf(f)
			if len(starts) != 2 {
				t.Fatalf("got %d starts, want a worker and a supervisor", len(starts))
			}
			leader := starts[1]
			effort, _ := leader["effort"].(string)
			if leader["launcher"] != "example-relay" || leader["model"] != tc.model || effort != tc.effort {
				t.Fatalf("supervisor start = %v/%v/%q, want example-relay/%s/%q", leader["launcher"], leader["model"], effort, tc.model, tc.effort)
			}
		})
	}
}

func TestATaskThatAsksForNoSupervisorSendsEverythingToTheMainConversation(t *testing.T) {
	s, f, todo := newSupervisedService(t)
	listAutoAgents(s, f)
	reviewWaits(t, s, todo.ID)
	waitFor(t, "the main conversation's message", func() bool { return len(f.notices()) == 1 })
	if _, ok := supervisorAgentOf(s, todo.ID); ok || f.agentCount() != 1 {
		t.Fatalf("a supervisor was started unasked (%d starts)", f.agentCount())
	}
}

type supervisorContractDevices struct {
	*fleetDevs
	manager                 *Service
	launcher, agent, prefix string
	legacy                  bool
	ready                   atomic.Bool
	firstInput              atomic.Pointer[string]
}

type supervisorContractHub struct {
	*fakeHub
	devices *supervisorContractDevices
}

func (d *supervisorContractDevices) NodeAnnounced(_, capability string) bool {
	return capability == nodeproto.SessionToolPreparation
}

func (d *supervisorContractDevices) verifyCatalog(ctx context.Context, machine, sid string, prepared bool) error {
	p, _ := json.Marshal(map[string]any{"session_id": sid, "prepared_catalog": prepared})
	out, handled, err := d.manager.NodeRequest(ctx, machine, "mcp.tools", p)
	if err != nil {
		return err
	}
	if !handled {
		return errors.New("the session catalog was not handled")
	}
	var names []string
	for _, tool := range out.(map[string]any)["tools"].([]proto.Tool) {
		names = append(names, tool.Name)
	}
	if !slices.Equal(names, sessioncap.SupervisorProfile().AllowTools) {
		return errors.New("the runtime did not receive the supervisor's scoped catalog")
	}
	return nil
}

func (h supervisorContractHub) DeviceCall(ctx context.Context, call DeviceCall) (json.RawMessage, error) {
	d := h.devices
	raw, machine := call.Params, call.Device
	switch call.Method {
	case assistantwire.DeviceDriverCapabilities:
		var target assistantwire.DriverTarget
		if err := json.Unmarshal(raw, &target); err != nil {
			return nil, err
		}
		if target.ManagedRole != roleLeader || target.Launcher != d.launcher {
			return nil, errors.New("capabilities were not queried for the selected managed role")
		}
		if d.legacy {
			return json.Marshal(assistantwire.DriverCapabilities{ResumeExisting: true})
		}
		return json.Marshal(assistantwire.DriverCapabilities{ManagedRoles: []string{roleLeader}, ManagedIDPrefix: d.prefix})
	case DeviceSessionStart:
		var p struct {
			ID       string                         `json:"session_id"`
			Cwd      string                         `json:"cwd"`
			Prompt   string                         `json:"prompt"`
			Deferred bool                           `json:"first_input_deferred"`
			Role     assistantwire.ManagedRoleStart `json:"managed_role"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		roleIsBound := p.Role.LaunchID == p.ID && p.Role.Role == roleLeader
		if d.legacy {
			roleIsBound = p.Role.Role == ""
		}
		if p.ID == "" || !strings.HasPrefix(p.ID, d.prefix) || !roleIsBound || !p.Deferred || p.Prompt != "" {
			return nil, errors.New("native startup lacked a reserved supervisor role or carried input")
		}
		// Native discovery runs on another goroutine before session.start can return.
		listed := make(chan error, 1)
		go func() { listed <- d.verifyCatalog(ctx, machine, p.ID, !d.legacy) }()
		if err := <-listed; err != nil {
			return nil, err
		}
		_, err := h.fakeHub.DeviceCall(ctx, call)
		if err != nil {
			return nil, err
		}
		row := proto.Session{SessionID: p.ID, MachineID: machine, Cwd: p.Cwd, Agent: d.agent, Launcher: d.launcher, Status: proto.StatusIdle}
		row.SetStartPhase(proto.StartToolsReady)
		rows, _ := d.Sessions(machine)
		d.setSessions(machine, append(rows, row))
		if d.legacy {
			d.ready.Store(true)
		}
		return json.Marshal(map[string]any{"session": row})
	case assistantwire.DeviceSessionPrepareTools:
		if d.legacy {
			return nil, errors.New("legacy prepare_tools would rotate a live MCP ticket")
		}
		var req assistantwire.PrepareToolsRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		if req.Role != roleLeader || req.SessionID != req.LaunchID {
			return nil, errors.New("the running session was not matched to the reserved role")
		}
		if err := d.verifyCatalog(ctx, machine, req.SessionID, false); err != nil {
			return nil, err
		}
		d.ready.Store(true)
		return json.Marshal(assistantwire.PrepareToolsResult{Reachable: "mcp"})
	case assistantwire.DeviceSessionSendOnce:
		var p struct{ Text string }
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if !d.ready.Load() {
			return nil, errors.New("first input arrived before the supervisor tools were ready")
		}
		d.firstInput.CompareAndSwap(nil, &p.Text)
	}
	return h.fakeHub.DeviceCall(ctx, call)
}

func TestSupervisorContractAllHarnesses(t *testing.T) {
	for _, tc := range []struct {
		launcher, agent, prefix string
		legacy                  bool
	}{
		{"claude", "claude", "", false},
		{"agy", "agy", "agy-", false},
		{"codex", "codex", "", false},
		{"codex-relay", "codex", "", false},
		{"custom-gateway", "codex", "", false},
		{"legacy-codex", "codex", "", true},
	} {
		t.Run(tc.launcher, func(t *testing.T) {
			s, f, todo := newSupervisedServiceOn(t, todoTestDB(t))
			wantSupervisors(t, s)
			listAutoAgents(s, f)
			saveTiers(t, s, map[string]ModelTier{"supervisor": {Launcher: tc.launcher}})
			f.mu.Lock()
			f.launcherList = []proto.Launcher{{Name: tc.launcher, Agent: tc.agent, Source: "zshrc",
				Harness: &proto.HarnessCapabilities{PersonaMcp: true, PromptOptional: tc.legacy, InlineFirstPrompt: tc.legacy}}}
			f.mu.Unlock()
			devices := &supervisorContractDevices{fleetDevs: newFleetDevs(), manager: s,
				launcher: tc.launcher, agent: tc.agent, prefix: tc.prefix, legacy: tc.legacy}
			for _, id := range []string{"box", "server"} {
				devices.add(id, id)
				f.mu.Lock()
				devices.setSessions(id, slices.Clone(f.sessions[id]))
				f.mu.Unlock()
			}
			requestTestIdle(t, s)
			tokenSendDone(t, s, "box")
			tokenSendDone(t, s, "server")
			todosTold(t, s)
			s.devs, s.hub = devices, supervisorContractHub{fakeHub: f, devices: devices}
			reviewWaits(t, s, todo.ID)
			waitFor(t, "the tier supervisor", func() bool {
				return devices.firstInput.Load() != nil || len(f.notices()) > 0
			})
			current := todoNow(s, todo.ID)
			lead, ok := todoSupervisorAgent(current)
			if !ok || current.Supervision.Supervisor != leaderRef(lead.MachineID, lead.SessionID) || lead.Source != sourceLeader {
				t.Fatalf("the tier did not attach a supervisor: %+v, main notices: %v", current.Supervision, f.notices())
			}
			starts := startsOf(f)
			if len(starts) != 2 || starts[1]["launcher"] != tc.launcher {
				t.Fatalf("the supervisor did not start with the selected launcher: %v", starts)
			}
			prompt := devices.firstInput.Load()
			if prompt == nil || !strings.Contains(*prompt, prompts.RenderTaskLeader(prompts.TaskLeader{Language: s.replyLang(t.Context(), s.hello(t.Context()).Locale), CanPlan: true})) ||
				strings.Contains(*prompt, "Run `tool <name>`") {
				t.Fatal("the supervisor did not get the MCP role instructions after readiness")
			}
			var names []string
			for _, tool := range s.sessionMCPTools(t.Context(), lead.MachineID, lead.SessionID, false, false) {
				names = append(names, tool.Name)
			}
			if !slices.Equal(names, sessioncap.SupervisorProfile().AllowTools) {
				t.Fatalf("the supervisor's MCP catalog is %v", names)
			}
			get, _ := json.Marshal(map[string]string{"id": todo.ID})
			if tc.legacy {
				now := time.Now().UTC()
				child, err := s.insertTodo(t.Context(), managerstore.TodoRow{ID: "todo_review_piece", Title: "Check the deployment",
					Origin: "conv1", PartOf: todo.ID, CreatedAt: now, UpdatedAt: now})
				if err != nil {
					t.Fatal(err)
				}
				if err := s.superviseTodo(t.Context(), child.ID, leaderRef(lead.MachineID, lead.SessionID), []string{"Check the release"}, 15); err != nil {
					t.Fatal("could not assign the worker's to-do to the supervisor")
				}
				for _, kind := range []string{sigCheckDue, sigWorkerInput, sigCheckDue} {
					signal := superviseSignal{Todo: child.ID, Kind: kind}
					if got, handled, reachable := s.leaderRoute(signal); !handled || !reachable || got.SessionID != lead.SessionID {
						t.Fatalf("%s routed to %s (handled=%v, reachable=%v)", kind, got.SessionID, handled, reachable)
					}
					if err := devices.verifyCatalog(t.Context(), lead.MachineID, lead.SessionID, false); err != nil {
						t.Fatal(err)
					}
					if read := contractToolCall(t, s, lead, "todo_get", get); read.IsError {
						t.Fatalf("the supervisor's todo_get failed after %s: %+v", kind, read)
					}
				}
				childReview, _ := json.Marshal(map[string]any{"todo_id": child.ID, "accept": map[string]any{
					"evidence": []map[string]any{{"criterion": 1, "proof": "Release checked"}},
				}})
				if review := contractToolCall(t, s, lead, "task_review", childReview); review.IsError || todoNow(s, child.ID).DoneBy != "review" {
					t.Fatalf("the supervisor did not close the reviewed piece: %+v", review)
				}
			} else if read := contractToolCall(t, s, lead, "todo_get", get); read.IsError {
				t.Fatalf("the supervisor's todo_get failed: %+v", read)
			}
			workerReportedDone(t, s, todo.ID)
			args, err := json.Marshal(map[string]any{"todo_id": todo.ID, "accept": map[string]any{
				"evidence": []map[string]any{{"criterion": 1, "proof": "Change merged"}, {"criterion": 2, "proof": "Both cases checked"}},
			}})
			if err != nil {
				t.Fatal(err)
			}
			if review := contractToolCall(t, s, lead, "task_review", args); review.IsError {
				t.Fatalf("the supervisor's task_review failed: %+v", review)
			}
			if cur := todoNow(s, todo.ID); !cur.AwaitingMain() {
				t.Fatalf("task_review did not submit the to-do: %+v", cur.Supervision)
			}
		})
	}
}

func contractToolCall(t *testing.T, s *Service, lead TodoAgent, name string, args json.RawMessage) proto.ToolResult {
	t.Helper()
	p, err := json.Marshal(map[string]any{"session_id": lead.SessionID, "name": name, "args": args})
	if err != nil {
		t.Fatal(err)
	}
	result, handled, err := s.NodeRequest(t.Context(), lead.MachineID, "mcp.call", p)
	if err != nil || !handled {
		t.Fatalf("call %s: handled=%v, err=%v", name, handled, err)
	}
	return result.(proto.ToolResult)
}

func TestPreparedSupervisorCanDiscoverToolsBeforeItCanCallThem(t *testing.T) {
	s, _, todo := newSupervisedServiceOn(t, todoTestDB(t))
	requestTestIdle(t, s)
	tokenSendDone(t, s, "box")
	tokenSendDone(t, s, "server")
	todosTold(t, s)
	devs := newFleetDevs()
	devs.add("box", "Box")
	devs.add("server", "Server")
	s.devs = devs
	ctx := t.Context()
	task := PlanTask{TodoID: todo.ID, Role: roleLeader}
	if err := s.prepareTaskSession(ctx, &task, "box", map[string]any{"prompt": "Review this to-do."}, "", false); err != nil {
		t.Fatal(err)
	}
	sid := task.preparedSession.LogicalID
	p, err := json.Marshal(map[string]any{"session_id": sid})
	if err != nil {
		t.Fatal(err)
	}
	catalog := func(machine string) []proto.Tool {
		result, handled, err := s.NodeRequest(ctx, machine, "mcp.tools", p)
		if err != nil || !handled {
			t.Fatalf("list the prepared catalog: handled=%v, err=%v", handled, err)
		}
		tools, _ := result.(map[string]any)["tools"].([]proto.Tool)
		return tools
	}
	var names []string
	for _, tool := range catalog("box") {
		names = append(names, tool.Name)
	}
	if !slices.Equal(names, sessioncap.SupervisorProfile().AllowTools) {
		t.Fatalf("the prepared catalog is %v", names)
	}
	hasReview := func(tool proto.Tool) bool { return tool.Name == "task_review" }
	if slices.ContainsFunc(catalog("server"), hasReview) {
		t.Fatal("a different machine discovered the prepared catalog")
	}
	if review := s.mcpCall(ctx, "box", sid, "task_review", json.RawMessage(`{}`), false); !review.IsError {
		t.Fatal("an unlinked session could call task_review")
	}
	if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool {
		v.DoneWhen = []string{"Revised criterion"}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(catalog("box"), hasReview) {
		t.Fatal("an obsolete scope could still discover the prepared catalog")
	}
}

func TestRestartLetsAnOpenTodoInSupervisorCooldownUseItsManagedLauncher(t *testing.T) {
	store := todoTestDB(t)
	previous, _, todo := newSupervisedServiceOn(t, store)
	wantSupervisors(t, previous)
	previous.autoGate().Fail(todo.ID)
	if !previous.autoGate().Cooling(todo.ID) {
		t.Fatal("the initial Manager did not record its failed start")
	}

	restarted, f := newQuietServiceOn(t, store)
	saveTiers(t, restarted, map[string]ModelTier{"supervisor": {Launcher: "codex"}})
	f.mu.Lock()
	f.agents = 1 // the running worker retains its original ID
	f.launcherList = []proto.Launcher{{Name: "codex", Agent: "codex", Source: "zshrc",
		Harness: &proto.HarnessCapabilities{PersonaMcp: true}}}
	f.mu.Unlock()
	reloadTodos(t, restarted)
	listAutoAgents(restarted, f)
	reviewWaits(t, restarted, todo.ID)
	waitFor(t, "the restarted Manager's supervisor", func() bool {
		return isMemberSupervised(todoNow(restarted, todo.ID))
	})
	if restarted.autoGate().Cooling(todo.ID) || len(f.notices()) != 0 {
		t.Fatalf("the open to-do fell back to the main conversation: %v", f.notices())
	}
	starts := startsOf(f)
	if len(starts) != 1 || starts[0]["launcher"] != "codex" {
		t.Fatalf("the next signal did not start a single Codex supervisor: %v", starts)
	}
}

func TestAFailedSupervisorStartFallsBackToMainAndIsNotTriedForThirtyMinutes(t *testing.T) {
	s, f, todo := autoRequest(t)
	clock := time.Now()
	s.supervise.autoNow = func() time.Time { return clock }
	f.mu.Lock()
	f.failStart = errors.New("no launcher")
	f.mu.Unlock()
	reviewWaits(t, s, todo.ID)
	waitFor(t, "the review in the main conversation", func() bool { return len(f.notices()) == 1 })
	starts := len(f.starts)
	if _, ok := supervisorAgentOf(s, todo.ID); ok {
		t.Fatal("a supervisor row after a failed start")
	}
	if s.superviseAuto(context.Background(), superviseSignal{Todo: todo.ID, Kind: sigCheckDue, Key: "estimate@1"}) {
		t.Fatal("a signal was held for a supervisor within the cooldown")
	}
	f.mu.Lock()
	again := len(f.starts)
	f.failStart = nil
	f.mu.Unlock()
	if again != starts {
		t.Fatalf("a new start within the cooldown: %d starts, %d before", again, starts)
	}
	clock = clock.Add(autosupervise.Cooldown + time.Second)
	s.signal(superviseSignal{Todo: todo.ID, Kind: sigCheckDue, Key: "overdue@1", Minutes: 90})
	waitFor(t, "the supervisor Agent after the cooldown", func() bool { _, ok := supervisorAgentOf(s, todo.ID); return ok })
}

func TestTwoSignalsOfOneRequestStartOneSupervisor(t *testing.T) {
	s, f, todo := autoRequest(t)
	ctx := context.Background()
	g1 := superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "r1"}
	g2 := superviseSignal{Todo: todo.ID, Kind: sigCheckDue, Key: "e1"}
	if !s.superviseAuto(ctx, g1) || !s.superviseAuto(ctx, g2) {
		t.Fatal("a signal was not held for the supervisor")
	}
	waitFor(t, "the supervisor Agent", func() bool { _, ok := supervisorAgentOf(s, todo.ID); return ok })
	waitFor(t, "the gate to be free", func() bool {
		return !s.autoGate().Cooling(todo.ID) && s.autoGate().Begin(todo.ID) != autosupervise.Wait
	})
	if f.agentCount() != 2 {
		t.Fatalf("%d Agents started, want the worker and one supervisor", f.agentCount())
	}
}

// A to-do whose supervisor Agent judges what its Agents raise sends the owner's decisions to the conversation above it
// and never to the Agent.
func TestADecisionKindOfAMemberSupervisedTodoGoesToTheConversationAbove(t *testing.T) {
	s, f, todo := autoRequest(t)
	reviewWaits(t, s, todo.ID)
	waitFor(t, "the supervisor Agent", func() bool { cur, _ := s.todoNow(todo.ID); return isMemberSupervised(cur) })
	listAutoAgents(s, f)
	lead, _ := supervisorAgentOf(s, todo.ID)
	waitFor(t, "the review in the supervisor's session", func() bool { return strings.Contains(toSession(f, lead), "the worker ended its turn") })
	before := len(sendsTo(f, lead.MachineID, lead.SessionID))
	s.signal(superviseSignal{Todo: todo.ID, Kind: sigWorkerInput, Report: upReportQuestion, SupervisorUp: true, To: "conv1", Key: "escalated@1", Detail: "Which branch?"})
	waitFor(t, "the main conversation's message", func() bool { return len(f.notices()) == 1 })
	if got := sendsTo(f, lead.MachineID, lead.SessionID); len(got) != before {
		t.Fatalf("the supervisor was told a kind that goes up: %q", got[before:])
	}
}

// The supervisor's agent_read of its to-do reads the Agent that works on it, never its own session.
func TestTheSupervisorReadsTheWorkAgentNeverItself(t *testing.T) {
	s, f, todo := autoRequest(t)
	reviewWaits(t, s, todo.ID)
	waitFor(t, "the supervisor Agent", func() bool { cur, _ := s.todoNow(todo.ID); return isMemberSupervised(cur) })
	listAutoAgents(s, f)
	lead, _ := supervisorAgentOf(s, todo.ID)
	res := s.mcpCall(context.Background(), lead.MachineID, lead.SessionID, "agent_read", json.RawMessage(`{"todo_id":"`+todo.ID+`"}`), false)
	if res.IsError {
		t.Fatal(res)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	read := map[string]bool{}
	for _, c := range f.calls {
		if c.Method == DeviceSessionItems {
			raw, _ := json.Marshal(c.Params)
			var p struct {
				SessionID string `json:"session_id"`
			}
			_ = json.Unmarshal(raw, &p)
			read[p.SessionID] = true
		}
	}
	if read[lead.SessionID] || !read["s1"] {
		t.Fatalf("sessions read: %v (result %+v)", read, res)
	}
}

// The conversation above keeps todo_update, task_review and a plain agent_send on a to-do it handed out.
func TestTheConversationAboveKeepsItsToolsOnTheToDoItHandedOut(t *testing.T) {
	s, f, todo := autoRequest(t)
	ctx := context.Background()
	reviewWaits(t, s, todo.ID)
	waitFor(t, "the supervisor Agent", func() bool { cur, _ := s.todoNow(todo.ID); return isMemberSupervised(cur) })
	listAutoAgents(s, f)
	if _, err := s.toolTodoUpdate(ctx, "server", "conv1", json.RawMessage(`{"id":"`+todo.ID+`","why":"slow tests","done_when":["tests are fast"],"effects":[]}`)); err != nil {
		t.Fatalf("todo_update: %v", err)
	}
	cur, _ := s.todoNow(todo.ID)
	lead, _ := todoSupervisorAgent(cur)
	other := Todo{ID: "t", Origin: "side", Supervision: &Supervision{Supervisor: leaderRef(lead.MachineID, lead.SessionID), Above: "main2"}}
	if err := othersTask(proto.Session{}, other, "main2"); err != nil {
		t.Fatalf("the conversation above is refused the Agent: %v", err)
	}
	if err := othersTask(proto.Session{}, other, "third"); err == nil {
		t.Fatal("a stranger is let in")
	}
	if _, err := s.sendToTask(ctx, cur, "please also update the docs"); err != nil {
		t.Fatalf("a plain send to the to-do: %v", err)
	}
	// The scope change reached its working Agent first; the plain send then went there too, and not to the supervisor.
	if got := sendsTo(f, "box", "s1"); len(got) != 2 || !strings.Contains(got[0], "1. tests are fast") || got[1] != "please also update the docs" ||
		len(sendsTo(f, lead.MachineID, lead.SessionID)) > 1 {
		t.Fatalf("the send went to the wrong Agent: s1 %q", got)
	}
	if _, err := s.toolTaskReview(ctx, "conv1", json.RawMessage(`{"todo_id":"`+cur.ID+`","close":{"outcome":"unwanted","why":"not needed"}}`)); err != nil {
		t.Fatalf("task_review: %v", err)
	}
}

// A request's pieces share one supervisor, and a piece the main conversation plans later is its worker.
func TestPiecesOfOneRequestShareOneSupervisorAndLaterPiecesJoinIt(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	root, err := s.createTodo(ctx, "login rework", "all of it", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	plan := func(title string) {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"tasks": []map[string]any{{"title": title, "prompt": title, "machine": "box", "cwd": "/code/app",
			"role": "worker", "part_of": root.ID, "supervisor": true, "done_when": []string{title + " done"}}}})
		if _, err := s.toolTaskPlan(ctx, "conv1", raw); err != nil {
			t.Fatal(err)
		}
	}
	plan("page")
	plan("tests")
	waitFor(t, "both pieces to run", func() bool { return f.agentCount() >= 2 })
	waitFor(t, "both links", func() bool {
		n := 0
		for _, c := range s.todosOf(ctx, "*") {
			if c.PartOf == root.ID && len(c.Agents) == 1 {
				n++
			}
		}
		return n == 2
	})
	listAutoAgents(s, f)
	var piece Todo
	for _, c := range s.todosOf(ctx, "*") {
		if c.PartOf == root.ID && c.Title == "page" {
			piece = c
		}
	}
	reviewWaits(t, s, piece.ID)
	waitFor(t, "the request's supervisor", func() bool { _, ok := supervisorAgentOf(s, root.ID); return ok })
	if _, ok := supervisorAgentOf(s, piece.ID); ok {
		t.Fatal("a piece got a supervisor of its own")
	}
	lead, _ := supervisorAgentOf(s, root.ID)
	waitFor(t, "both pieces adopted", func() bool {
		n := 0
		for _, c := range s.todosOf(ctx, "*") {
			if c.PartOf == root.ID && c.Supervision != nil && c.Supervision.Supervisor == leaderRef(lead.MachineID, lead.SessionID) && c.Supervision.Above == "conv1" {
				n++
			}
		}
		return n == 2
	})
	// A piece planned afterwards names the supervisor from its creation.
	listAutoAgents(s, f)
	plan("docs")
	waitFor(t, "the late piece", func() bool {
		for _, c := range s.todosOf(ctx, "*") {
			if c.Title == "docs" && c.Supervision != nil && c.Supervision.Supervisor == leaderRef(lead.MachineID, lead.SessionID) {
				return true
			}
		}
		return false
	})
	waitFor(t, "the late piece's Agent", func() bool { return f.agentCount() == 4 })
	if f.agentCount() != 4 {
		t.Fatalf("%d Agents started: three pieces and one supervisor", f.agentCount())
	}

}

func TestGoldenTaskSupervisorAttached(t *testing.T) {
	golden(t, "task_supervisor_attached", prompts.RenderTaskSupervisorAttached(prompts.TaskSupervisorAttached{Todos: []prompts.SupervisedTodo{
		{ID: "todo_example1", Title: "Example task", Machine: "box", Criteria: []string{"The change is merged", "The checks pass"}},
		{ID: "todo_example2", Title: "Another task"},
	}}))
}

// Main can revise the scope before the supervisor submits its proof.
func TestTheSupervisorSubmitsAMemberSupervisedTodoAfterAScopeChange(t *testing.T) {
	s, _, todo, lead := supervisedRequest(t)
	ctx := context.Background()
	if _, err := s.toolTodoUpdate(ctx, "server", "conv1", json.RawMessage(`{"id":"`+todo.ID+`","why":"owner said so","done_when":[`+strconv.Quote(todo.Supervision.DoneWhen[0])+`]}`)); err != nil {
		t.Fatalf("Main changes the to-do scope: %v", err)
	}
	if read := s.mcpCall(ctx, lead.MachineID, lead.SessionID, "todo_get", json.RawMessage(`{"id":"`+todo.ID+`"}`), false); read.IsError {
		t.Fatalf("read the revised scope: %+v", read)
	}
	workerReportedDone(t, s, todo.ID)
	review := s.mcpCall(ctx, lead.MachineID, lead.SessionID, "task_review", json.RawMessage(`{"todo_id":"`+todo.ID+`","accept":{"evidence":[{"criterion":1,"proof":"PR 9 merged"}]}}`), false)
	if review.IsError {
		t.Fatalf("task_review accepted: %+v", review)
	}
	if cur, _ := s.todoNow(todo.ID); !cur.AwaitingMain() {
		t.Fatalf("not submitted: %+v", cur)
	}
}

// A side conversation that handed a to-do out keeps todo_update and task_review on it after a supervisor Agent took it
// over (its Above), and a stranger does not.
func TestASideConversationAboveASupervisorKeepsScopeAndReview(t *testing.T) {
	ctx := context.Background()
	s, f := newQuietService(t)
	side := proto.Session{SessionID: "agy-side", MachineID: "server", Assistant: true, SourceKind: proto.SourceRuntime,
		Agent: "agy", Launcher: "agy", Status: proto.StatusIdle}
	f.setSessions("server", side)
	f.mu.Lock()
	f.known[side.SessionID] = true
	f.mu.Unlock()
	setSettings(t, s, func(v *Settings) { v.Main = "" })
	plan := json.RawMessage(`{"tasks":[{"title":"Check the build","prompt":"Check the build result","machine":"box","cwd":"/code/app","done_when":["The build result is checked"]}]}`)
	if _, err := s.toolTaskPlan(ctx, side.SessionID, plan); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the worker to link", func() bool { return len(onlyTodo(s).Agents) == 1 })
	task := onlyTodo(s)
	if err := s.linkTodoAgentWithSource(ctx, task.ID, "server", "sup1", "supervisor", "/", "claude", "", sourceLeader, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.updateSupervision(ctx, task.ID, func(v *Supervision) bool {
		v.Supervisor, v.SupervisorSource, v.Above = leaderRef("server", "sup1"), autosupervise.Auto, side.SessionID
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if cur, _ := s.todoNow(task.ID); !isMemberSupervised(cur) {
		t.Fatalf("not member-supervised: %+v", cur.Supervision)
	}
	scope := map[string]any{"id": task.ID, "why": "slow tests", "done_when": []string{"the tests are fast"}, "effects": []string{}}
	if _, err := runJSON(t, s, "stranger", "todo_update", scope); err == nil || !strings.Contains(err.Error(), "supervised by another conversation") {
		t.Fatalf("a stranger's todo_update: %v", err)
	}
	if _, err := runJSON(t, s, side.SessionID, "todo_update", scope); err != nil {
		t.Fatalf("todo_update of the conversation above: %v", err)
	}
	if _, err := runJSON(t, s, "stranger", "task_review", withTodo(task.ID, closeTaskArgs("unwanted", "no"))); err == nil {
		t.Fatal("a stranger's task_review went through")
	}
	workerReportedDone(t, s, task.ID)
	if _, err := runJSON(t, s, side.SessionID, "task_review", map[string]any{"todo_id": task.ID,
		"accept": map[string]any{"evidence": []map[string]any{{"criterion": 1, "proof": "verified"}}}}); err != nil {
		t.Fatalf("task_review of the conversation above: %v", err)
	}
	if !todoNow(s, task.ID).AwaitingMain() {
		t.Fatal("side review bypassed Main")
	}
	if _, err := runJSON(t, s, side.SessionID, "task_review", withTodo(task.ID, closeTaskArgs("cannot", "blocked"))); err == nil {
		t.Fatal("side conversation closed a task")
	}
}

// A piece that joins a request whose supervisor Agent cannot be reached goes to the main conversation as before, and the
// request is not tried again at once.
func TestALaterPieceOfAnUnreachableSupervisorComesBackToMainWithTheRest(t *testing.T) {
	s, f, todo, lead := supervisedRequest(t)
	ctx := context.Background()
	piece, err := s.createTodo(ctx, "late piece", "more", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.editTodo(ctx, piece.ID, managerstore.TodoEdit{PartOf: &todo.ID}); err != nil {
		t.Fatal(err)
	}
	s.superviseTodo(ctx, piece.ID, "conv1", []string{"merged"}, 0)
	wantSupervisors(t, s)
	if err := s.linkTodoAgent(ctx, piece.ID, "box", "late-worker", piece.Title, "/code/app", "claude"); err != nil {
		t.Fatal(err)
	}
	listAutoAgents(s, f)
	hideListedAgent(f, lead)
	ref := leaderRef(lead.MachineID, lead.SessionID)
	if s.reseat(ctx, todo.ID, ""); supervisorOf(todoNow(s, piece.ID)) != ref {
		t.Fatalf("the later piece did not join: %+v", todoNow(s, piece.ID).Supervision)
	}
	reviewWaits(t, s, piece.ID)
	if !s.supervisorGone(ctx, ref, false) {
		t.Fatal("nothing came back")
	}
	waitFor(t, "both in the main conversation, with where they stand", func() bool {
		s.sendDigest(ctx)
		return slices.ContainsFunc(f.notices(), func(n string) bool {
			return strings.Contains(n, "Where each stands:") && strings.Contains(n, piece.ID+` "late piece" on box: delivered`) && strings.Contains(n, "- "+todo.ID)
		})
	})
	if !s.autoGate().Cooling(todo.ID) || f.agentCount() != 2 {
		t.Fatalf("cooling %v, %d starts", s.autoGate().Cooling(todo.ID), f.agentCount())
	}
}

func TestSupervisorUsesAnExplicitWorkerLaunchOnAThreeTierProfile(t *testing.T) {
	ctx := t.Context()
	s, f := newQuietServiceOn(t, todoTestDB(t))
	const model = "gpt-6.3-astra"
	f.mu.Lock()
	f.zshrc = map[string][]proto.Launcher{"box": {{Name: "codex", Source: "path"}}}
	f.agentModels = map[string][]proto.AgentModel{"codex": {{ID: model, ExplicitOnly: true, Default: true, Efforts: []string{"xhigh"}}}}
	f.mu.Unlock()
	saveTiers(t, s, map[string]ModelTier{
		"easy":    {Launcher: "codex", Model: "small"},
		"complex": {Launcher: "codex", Model: model, Effort: "xhigh"},
		"browser": {Launcher: "agy", Model: "browser-model"},
	})
	setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.codex", Model: model, Effort: "xhigh"})
	if _, _, err := s.fitPlanTask(ctx, &PlanTask{Machine: "box"}); proto.WorkRefusalCode(err) != proto.WorkErrorInvalidArguments {
		t.Fatalf("implicit restricted model was admitted: %v", err)
	}
	todo := planWithTool(t, s, f, part("", "review", map[string]any{"tier": "complex"}))
	choose(t, s, todo.ID, taskleader.ByAgent)
	if err := s.startSeat(todo.ID); err != nil {
		t.Fatalf("supervisor start: %v", err)
	}
	started := f.started()
	if len(started) != 2 || started[1]["launcher"] != "codex" || started[1]["model"] != model || started[1]["effort"] != "xhigh" {
		t.Fatalf("expected two matching explicit launches: %v", started)
	}
}

func TestSupervisorStartupStopsAndTellsMainOnceAcrossRestart(t *testing.T) {
	for _, tc := range []struct {
		name  string
		err   error
		tries int
	}{
		{"invalid", proto.RefuseWork(proto.WorkErrorInvalidArguments, errors.New("invalid selection")), 1},
		{"transient", errors.New("unavailable launcher"), 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			store := todoTestDB(t)
			s, f, todo := newSupervisedServiceOn(t, store)
			wantSupervisors(t, s)
			listAutoAgents(s, f)
			at := time.Now()
			s.supervise.autoNow = func() time.Time { return at }
			f.mu.Lock()
			f.failStart = tc.err
			f.mu.Unlock()
			starts := len(f.started())
			for i := 0; i < tc.tries; i++ {
				s.reseat(ctx, todo.ID, "")
				waitFor(t, "startup attempt", func() bool { return s.taskStarting.Load() == 0 })
				at = at.Add(autosupervise.Cooldown + time.Second)
			}
			cur := todoNow(s, todo.ID)
			if n := len(f.started()) - starts; n != tc.tries || cur.SupervisorChoice != "main" || s.awaitsSupervisor(ctx, cur) || len(seatNotices(s, "conv1")) != 0 {
				t.Fatalf("attempts=%d choice=%q pending=%v chat=%q", n, cur.SupervisorChoice, s.awaitsSupervisor(ctx, cur), seatNotices(s, "conv1"))
			}
			s.sendDigest(ctx)
			waitFor(t, "Main's fault signal", func() bool { return len(f.noticesTo("conv1")) > 0 })
			notices := f.noticesTo("conv1")
			if len(notices) != 1 || !strings.Contains(notices[0], "Where each stands:") || !strings.Contains(notices[0], "supervisor_start_failed") || !strings.Contains(notices[0], tc.err.Error()) || !strings.Contains(notices[0], "todo_update") || !strings.Contains(notices[0], todo.ID) {
				t.Fatalf("Main's fault signal: %q", notices)
			}
			next, hub := newQuietServiceOn(t, store)
			reloadTodos(t, next)
			listAutoAgents(next, hub)
			next.reseat(ctx, "", "")
			if rows, err := next.listedTodos(ctx, false); err != nil || len(rows) != 1 || rows[0].SupervisorPending {
				t.Fatalf("restart pending projection: %+v, err=%v", rows, err)
			}
			next.sendDigest(ctx)
			if todoNow(next, todo.ID).SupervisorChoice != "main" || next.taskStarting.Load() != 0 || len(hub.started()) != 0 || len(hub.notices()) != 0 || len(seatNotices(next, "conv1")) != 0 {
				t.Fatal("restart repeated a supervisor launch or message")
			}
		})
	}
}

func TestGoldenPlanGroupReceipt(t *testing.T) {
	receipt := prompts.PlanReceipt{Plan: "plan_example", MainOpen: new(4)}
	for i, title := range []string{"Build", "Verify", "Document"} {
		receipt.Tasks = append(receipt.Tasks, prompts.PlanReceiptTask{
			TodoID: "todo_piece" + strconv.Itoa(i+1), Title: title, Machine: "box", Group: "todo_example",
			Parent: prompts.RenderTaskParentReceipt("todo_example", "Release"), Supervisor: "self", Pending: true,
		})
	}
	golden(t, "plan_receipt.group", prompts.RenderPlanReceipt(receipt))
}
