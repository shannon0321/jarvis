package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/autosupervise"
	"github.com/shannon0321/jarvis/server/internal/assistant/taskleader"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// leaderCall is a tool call of the supervisor's (s1 on box) with args.
func leaderCall(s *Service, name string, args map[string]any) proto.ToolResult {
	raw, _ := json.Marshal(args)
	return s.mcpCall(context.Background(), "box", "s1", name, raw, false)
}

func TestASupervisorListsItsScopedToolsAndNoSideChannel(t *testing.T) {
	s, f := newQuietService(t)
	ctx := t.Context()
	root := startTaskLeader(t, s, f)
	ext := &privacyExt{}
	s.SetExtensions(ext)
	want := slices.Concat(assistantwire.ManagedSupervisorTools(), []string{"machine_exec"}, assistantwire.ConditionTools, assistantwire.DecisionTools)
	for _, tools := range [][]proto.Tool{
		s.sessionMCPTools(ctx, "box", "s1", false, false),
		s.sessionMCPTools(ctx, "box", "s1", true, false),
		s.runtimeLeaderTools(ctx, "box", "s1", false),
		s.runtimeLeaderTools(ctx, "box", "", false),
	} {
		if got := leaderToolNames(tools); !slices.Equal(got, want) {
			t.Fatalf("supervisor tools = %v, want %v", got, want)
		}
	}
	if got := s.mcpCallRun(ctx, "box", "s1", "task_plan", nil, true); !got.IsError || got.Content[0].Text != "unknown tool task_plan" {
		t.Fatalf("an assistant claim let the supervisor dispatch: %+v", got)
	}
	disabled := []string{"task_plan", "todo_update", "todo_list", "machines_list", "agents_list",
		"agent_archive", "schedule_followup", "schedule_update", "schedule_state_set", "schedule_cancel", "list_followups",
		"mail_search", "ask_user", "notify_user", "persona_call"}
	for _, name := range append(disabled, assistantwire.A2AToolNames...) {
		if got := leaderCall(s, name, nil); !got.IsError || got.Content[0].Text != "unknown tool "+name {
			t.Errorf("stale supervisor call of %s: %+v", name, got)
		}
	}
	if len(ext.called) != 0 {
		t.Fatalf("supervisor reached a connector: %v", ext.called)
	}
	if got := leaderCall(s, "todo_get", map[string]any{"id": root.ID}); got.IsError {
		t.Fatalf("the supervisor could not read its to-do: %+v", got)
	}
}

func TestSupervisorToolsStayInsideTheOwnedSubtree(t *testing.T) {
	s, f := newQuietService(t)
	ctx := t.Context()
	root := startTaskLeader(t, s, f)
	worker := planWorker(t, s, f, nil)
	foreign, err := s.createTaskTodo(ctx, "Unrelated task", "", "conv1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	owned := boxAgent(worker.Agents[0].SessionID)
	other := boxAgent("foreign-worker")
	if err := s.linkTodoAgentWithSource(ctx, foreign.ID, "box", other.SessionID, "Other", "/code/app", "claude", "", "manual", ""); err != nil {
		t.Fatal(err)
	}
	f.setSessions("box", boxAgent("s1"), owned, other)
	for _, id := range []string{root.ID, worker.ID} {
		if got := leaderCall(s, "todo_get", map[string]any{"id": id}); got.IsError || !strings.Contains(got.Content[0].Text, id) {
			t.Errorf("todo_get %s: %+v", id, got)
		}
	}
	for name, args := range map[string]map[string]any{
		"todo_get":           {"id": foreign.ID},
		"ask_escalate":       {"todo_id": foreign.ID, "why": "Needs an answer"},
		"interaction_answer": {"session_id": other.SessionID, "interaction_id": "ix-foreign", "answers": map[string]string{}},
	} {
		if got := leaderCall(s, name, args); !got.IsError {
			t.Errorf("%s crossed the task boundary: %+v", name, got)
		}
	}
}

// The supervisor can inspect and steer its existing workers.
func TestTheSupervisorReachesOnlyItsOwnWorkers(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	root := startTaskLeader(t, s, f)
	w := planWorker(t, s, f, nil)
	other, err := s.createTaskTodo(ctx, "别的任务", "", "conv1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]map[string]any{
		"agent_read": {"todo_id": other.ID},
		"agent_send": {"todo_id": other.ID, "text": "hi"},
	}
	for _, name := range []string{"agent_read", "agent_send"} {
		res := leaderCall(s, name, args[name])
		if !res.IsError || !strings.Contains(res.Content[0].Text, "not one of your workers") {
			t.Errorf("%s on another task: %+v", name, res)
		}
		res = s.mcpCall(ctx, "box", w.Agents[0].SessionID, name, json.RawMessage(`{"todo_id":"`+root.ID+`"}`), false)
		if !res.IsError || !strings.Contains(res.Content[0].Text, "unknown tool") {
			t.Errorf("a worker called the supervisor's %s: %+v", name, res)
		}
	}
	if res := leaderCall(s, "agent_send", map[string]any{"todo_id": w.ID, "text": "x", "task": map[string]any{"title": "new"}}); !res.IsError {
		t.Fatalf("agent_send took new work: %+v", res)
	}
	res := leaderCall(s, "agent_send", map[string]any{"todo_id": w.ID, "text": "测试先跑一遍再报告"})
	if res.IsError {
		t.Fatalf("a nudge to its worker: %+v", res)
	}
	waitFor(t, "the nudge in the worker's session", func() bool {
		return slices.ContainsFunc(sendsTo(f, "box", w.Agents[0].SessionID), func(m string) bool { return strings.Contains(m, "测试先跑一遍再报告") })
	})
	f.mu.Lock()
	f.items = []proto.Item{{Seq: 1, Role: "user", Kind: proto.KindText, Text: "改登录页"}, {Seq: 2, Role: "assistant", Kind: proto.KindText, Text: "布局改好了，测试全绿"}}
	f.mu.Unlock()
	if res := leaderCall(s, "agent_read", map[string]any{"todo_id": w.ID}); res.IsError || !strings.Contains(res.Content[0].Text, "测试全绿") {
		t.Fatalf("reading its worker: %+v", res)
	}
	if got := f.notices(); len(got) != 0 {
		t.Fatalf("the main conversation was told: %q", got)
	}
}

func TestSupervisorCanInterruptAnOwnedWorker(t *testing.T) {
	s, f := newQuietService(t)
	startTaskLeader(t, s, f)
	w := planWorker(t, s, f, nil)
	a := boxAgent(w.Agents[0].SessionID)
	a.Status, a.State = proto.StatusWorking, proto.StateWorking
	f.setSessions("box", boxAgent("s1"), a)
	before := len(sendsTo(f, "box", a.SessionID))
	if res := leaderCall(s, "agent_send", map[string]any{"todo_id": w.ID, "interrupt": true}); res.IsError {
		t.Fatalf("pure interrupt: %+v", res)
	}
	if got := f.interrupted(); !slices.Equal(got, []string{"box/" + a.SessionID}) {
		t.Fatalf("pure interrupted sessions: %v", got)
	}
	if got := len(sendsTo(f, "box", a.SessionID)); got != before {
		t.Fatalf("pure interrupt added %d messages", got-before)
	}
	if res := leaderCall(s, "agent_send", map[string]any{"todo_id": w.ID, "interrupt": true, "text": "Continue with the unit test"}); res.IsError {
		t.Fatalf("interrupt: %+v", res)
	}
	if got := f.interrupted(); !slices.Equal(got, []string{"box/" + a.SessionID, "box/" + a.SessionID}) {
		t.Fatalf("interrupted sessions: %v", got)
	}
	if got := strings.Join(sendsTo(f, "box", a.SessionID), "\n"); !strings.Contains(got, "Continue with the unit test") {
		t.Fatalf("follow-on instruction: %q", got)
	}
}

// Routine signals of a supervised to-do stay with its supervisor.
func TestASupervisedTodosRoutineSignalsNeverReachMain(t *testing.T) {
	s, f := newQuietService(t)
	root := startTaskLeader(t, s, f)
	if skip := autoDoneSkip(root, time.Now(), true); skip != "supervisor" {
		t.Fatalf("the judge would judge a supervisor's pause: %q", skip)
	}
	due := time.Now().Add(-time.Second)
	if _, _, err := s.updateSupervision(t.Context(), root.ID, func(v *Supervision) bool {
		v.NextCheckAt, v.CheckNote = &due, "Check the release."
		return true
	}); err != nil {
		t.Fatal(err)
	}
	signals := watchSignals(todoNow(s, root.ID), nil, time.Now())
	if len(signals) != 1 {
		t.Fatalf("expected one due wake, got %+v", signals)
	}
	s.signal(signals[0])
	gotMessage(t, f, "check_due", "Check the release.")
	if got := f.notices(); len(got) != 0 {
		t.Fatalf("the main conversation was told of the supervisor's own to-do: %q", got)
	}
	for _, kind := range []string{sigWorkerStopped, sigWorkerInput, sigWorkerFault, sigCheckDue} {
		if taskleader.Route(kind, "", "") == taskleader.ToMain {
			t.Fatalf("%s goes to main", kind)
		}
	}
}

// The main conversation accepts a supervised to-do only once its workers are closed, and cancelling it cancels them.
func TestASupervisedTodoClosesWithItsWorkers(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	root := startTaskLeader(t, s, f)
	w := planWorker(t, s, f, nil)
	raw, _ := json.Marshal(withTodo(root.ID, acceptArgs(todoNow(s, root.ID))))
	if _, err := s.toolTaskReview(ctx, "conv1", raw); err == nil || !strings.Contains(err.Error(), "open worker") {
		t.Fatalf("accepted with an open worker: %v", err)
	}
	raw, _ = json.Marshal(withTodo(root.ID, closeTaskArgs("unwanted", "不做了")))
	if _, err := s.toolTaskReview(ctx, "conv1", raw); err != nil {
		t.Fatal(err)
	}
	s.rehomeLeaderlessWorkers(ctx)
	if cur := todoNow(s, w.ID); cur.DoneAt == nil || cur.Supervision.State != reviewCancelled || !strings.Contains(cur.CancelledReason+cur.DoneReason, "cancelled") {
		t.Fatalf("the worker of a cancelled to-do: %+v", cur)
	}
	if cur := todoNow(s, w.ID); cur.Supervision.Supervisor == "conv1" {
		t.Fatal("the worker was handed to the main conversation instead of cancelled")
	}
}

func TestMainDispatchesOnASupervisedTodo(t *testing.T) {
	s, f := newQuietService(t)
	ctx := t.Context()
	root := startTaskLeader(t, s, f)
	task := map[string]any{"title": "Review the docs", "prompt": "Check the docs", "machine": "box", "cwd": "/code/app",
		"done_when": []string{"Docs are verified"}, "todo_id": root.ID}
	out, err := runJSON(t, s, "conv1", "task_plan", map[string]any{"tasks": []any{task}})
	if err != nil {
		t.Fatalf("Main planning on a supervised to-do: %v", err)
	}
	plan, err := s.loadPlan(ctx, planIDRe.FindString(out))
	if err != nil || plan == nil || plan.Tasks[0].TodoID != root.ID {
		t.Fatalf("start on %s: %+v %v", root.ID, plan, err)
	}
	waitFor(t, "the dispatched worker on the existing to-do", func() bool { return len(todoWorkingMembers(todoNow(s, root.ID))) == 1 })
	if lead, ok := todoSupervisorAgent(todoNow(s, root.ID)); !ok || lead.SessionID != "s1" {
		t.Fatalf("dispatch displaced the supervisor: %+v", lead)
	}
}

func TestMainAttachesAnotherWorkerToASupervisedTodo(t *testing.T) {
	s, f := newQuietService(t)
	root := startTaskLeader(t, s, f)
	f.setSessions("box", proto.Session{SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusIdle},
		proto.Session{SessionID: "free0001", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusIdle, UpdatedAt: time.Now()})
	res, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": "free0001", "text": "接着把测试补完",
		"task": map[string]any{"title": "补测试", "done_when": []string{"测试通过"}, "todo_id": root.ID}})
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	if !strings.Contains(res, "is now worker") {
		t.Fatalf("attach answer: %s", res)
	}
	var w Todo
	for _, o := range todosOpenedBy(s, "box/s1") {
		for _, a := range o.Agents {
			if a.SessionID == "free0001" {
				w = o
			}
		}
	}
	if w.ID == "" || w.Supervision == nil || w.Supervision.Supervisor != "box/s1" || w.Agents[0].Source != sourceWorker || w.Agents[0].Via != root.ID {
		t.Fatalf("the attached worker: %+v %+v", w, w.Supervision)
	}
}

// Every tool the supervisor's brief, its messages and their rules name is one it lists: nothing sends it to a tool it
// lacks.
func TestTheSupervisorsTextsNameOnlyItsOwnTools(t *testing.T) {
	listed := map[string]bool{}
	for _, tool := range leaderToolList() {
		listed[tool.Name] = true
	}
	known := append(slices.Clone(toolNames), "machine_exec", "schedule_", "role: \"leader\"")
	known = append(known, assistantwire.A2AToolNames...)
	for _, tool := range (&Service{}).AgentTools() {
		known = append(known, tool.Name)
	}
	texts := []string{prompts.RenderTaskLeader("English"),
		prompts.RenderTaskSupervisorAttached(prompts.TaskSupervisorAttached{Todos: []prompts.SupervisedTodo{{ID: "todo_x", Title: "x", Criteria: []string{"merged"}}}})}
	for _, kind := range taskleader.Kinds {
		for _, own := range []bool{false, true} {
			texts = append(texts, prompts.RenderWorkerSupervise([]prompts.SuperviseEntry{{ID: "todo_x", Title: "x", Kind: kind, Own: own}}))
		}
	}
	for _, text := range texts {
		text = strings.Replace(text, "Never repeat the result via report_to_supervisor or a2a_send.", "", 1)
		for _, name := range known {
			if strings.Contains(text, name) && !listed[name] {
				t.Errorf("the supervisor is told of %s, which it does not list:\n%.300s", name, text)
			}
		}
	}
}

// The hub marks the supervisor's message as supervision, as it marks a conversation's (its chat folds it); the
// earlier shape is read too, and a line that only starts alike is not.
func TestASupervisorsMessageIsMarkedAsSupervision(t *testing.T) {
	text := prompts.RenderWorkerSupervise([]prompts.SuperviseEntry{{ID: "todo_x", Title: "x", Kind: "review"}})
	if in := prompts.ParseInjected(text); in == nil || in.State != "supervise" || in.Level != "triage" {
		t.Fatalf("the supervisor's message: %+v", in)
	}
	legacy := "Persona · supervision: 2 of the worker tasks you handed out with task_plan need you. This message is not from the user.\n\n1. x"
	if in := prompts.ParseInjected(legacy); in == nil || in.State != "supervise" {
		t.Fatalf("the earlier shape: %+v", in)
	}
	if in := prompts.ParseInjected("Persona · supervision: what does it mean?"); in != nil {
		t.Fatalf("a look-alike line: %+v", in)
	}
}

// A supervisor main hands out with no computer or directory runs on the assistant's own computer, in a home
// directory, writable and in bypassPermissions (a plan mode would stop each of its tool calls on a card), on the
// light preset when the profile in use has it and no start-defaults rule decides a leader's start.
func TestASupervisorStartsHereOnItsOwnPreset(t *testing.T) {
	s, _ := newQuietServiceOn(t, &memStore{})
	ctx := context.Background()
	t1 := PlanTask{Role: roleLeader, Permission: "plan"}
	s.leaderDefaults(ctx, &t1, nil)
	if t1.Machine != s.settings(ctx).MachineID || t1.Machine == "" || t1.Cwd == "" || t1.Permission != "bypassPermissions" || t1.Tier != "" {
		t.Fatalf("defaults without a preset: %+v", t1)
	}
	saveTier(t, s, "simple", ModelTier{Launcher: "agy", Model: "gemini-example"})
	t2 := PlanTask{Role: roleLeader, Machine: "box", Cwd: "/code/app"}
	s.leaderDefaults(ctx, &t2, nil)
	if t2.Machine != "box" || t2.Cwd != "/code/app" || t2.Tier != "simple" {
		t.Fatalf("defaults with the light preset: %+v", t2)
	}
	t3 := PlanTask{Role: roleLeader, Tier: "architect"}
	s.leaderDefaults(ctx, &t3, nil)
	if t3.Tier != "architect" {
		t.Fatalf("the caller's tier was replaced: %+v", t3)
	}
	s.startDefaultsFor = func(context.Context, StartFacts) (StartDefaults, bool, error) {
		return StartDefaults{Presets: []PresetChoice{{Name: "owner-pick"}}}, true, nil
	}
	t4 := PlanTask{Role: roleLeader}
	s.leaderDefaults(ctx, &t4, nil)
	if t4.Tier != "" {
		t.Fatalf("a start-defaults rule for leaders was overridden: %+v", t4)
	}
}

func TestLeaderDefaultsUseTheRecordedWorkerTier(t *testing.T) {
	ctx := t.Context()
	for _, tc := range []struct {
		name, root, want    string
		workerTiers         []string
		hasSupervisor, rule bool
	}{
		{name: "matching tier", root: "worker-0", workerTiers: []string{"custom"}, hasSupervisor: true, want: "supervisor-custom"},
		{name: "simple worker", root: "worker-0", workerTiers: []string{"simple"}, hasSupervisor: true, want: "supervisor"},
		{name: "simple fallback", workerTiers: []string{"other"}, want: "simple"},
		{name: "root takes precedence", root: "worker-0", workerTiers: []string{"custom", "simple"}, hasSupervisor: true, want: "supervisor-custom"},
		{name: "pieces agree", workerTiers: []string{"custom", "custom"}, hasSupervisor: true, want: "supervisor-custom"},
		{name: "pieces disagree", workerTiers: []string{"custom", "simple"}, hasSupervisor: true, want: "supervisor"},
		{name: "piece tier unknown", workerTiers: []string{"custom", ""}, hasSupervisor: true, want: "supervisor"},
		{name: "leader rule without a pair", workerTiers: []string{"simple"}, hasSupervisor: true, rule: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newQuietServiceOn(t, todoTestDB(t))
			tiers := map[string]ModelTier{
				"supervisor-custom": {Launcher: "claude", Model: "custom-leader"},
				"simple":            {Launcher: "claude", Model: "simple-model"},
			}
			if tc.hasSupervisor {
				tiers["supervisor"] = ModelTier{Launcher: "claude", Model: "general-leader"}
			}
			saveTiers(t, s, tiers)
			var seen StartFacts
			if tc.rule {
				s.startDefaultsFor = func(_ context.Context, facts StartFacts) (StartDefaults, bool, error) {
					seen = facts
					return fullDefaults("owner-leader"), true, nil
				}
			}
			plan := TaskPlan{ID: "worker-plan", Conversation: "conv1", State: planStarted}
			var workers []Todo
			for i, tier := range tc.workerTiers {
				id := fmt.Sprintf("worker-%d", i)
				workers = append(workers, Todo{ID: id, Origin: plan.Conversation, PlanID: plan.ID})
				plan.Tasks = append(plan.Tasks, PlanTask{TodoID: id, Tier: tier})
			}
			if err := s.savePlan(ctx, &plan); err != nil {
				t.Fatal(err)
			}
			leader := PlanTask{Role: roleLeader, TodoID: tc.root, Machine: "box", Cwd: "/code/app"}
			s.leaderDefaults(ctx, &leader, workers)
			if leader.Tier != tc.want || tc.rule && seen.Role != roleLeader {
				t.Fatalf("leader tier = %q, want %q (rule facts: %+v)", leader.Tier, tc.want, seen)
			}
		})
	}
}

func TestSupervisorPlacementResolvesTheWorkersSourceWorktree(t *testing.T) {
	s, f := newQuietService(t)
	ctx := t.Context()
	f.devices = []Device{
		{ID: "server", Home: "/home/owner", Online: true},
		{ID: "box", Home: "/home/worker", Online: true},
	}
	f.nodes = map[string]nodeAnswer{
		"worktree.status": func(machine string, raw json.RawMessage) (any, error) {
			var request struct{ Cwd string }
			if err := json.Unmarshal(raw, &request); err != nil {
				return nil, err
			}
			if machine == "box" && request.Cwd == "/work/.worktrees/app/task" {
				return proto.WorktreeStatus{Worktree: true, Root: "/work/app", Path: request.Cwd}, nil
			}
			return proto.WorktreeStatus{}, nil
		},
	}
	root, err := s.createTaskTodo(ctx, "Review the app", "", "conv1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	todoEdit := s.todos.Edit()
	todoEdit.Item(root.ID).Agents = []TodoAgent{{MachineID: "box", SessionID: "worker", Cwd: "/work/.worktrees/app/task", Source: "manual"}}
	todoEdit.Close()
	task := PlanTask{Role: roleLeader, ReuseTodo: root.ID}
	s.leaderDefaults(ctx, &task, nil)
	if task.Machine != "box" || task.Cwd != "/work/app" || task.Workspace.Mode != workspaceNone {
		t.Fatalf("placement = %+v", task)
	}
}

func TestTheSupervisorDoesNotPreventAWorkerFromAcquiringItsDirectory(t *testing.T) {
	s, f := newQuietService(t)
	ctx := t.Context()
	root := startTaskLeader(t, s, f)
	if !slices.ContainsFunc(root.Agents, func(a TodoAgent) bool {
		return a.Source == sourceLeader && a.MachineID == "box" && a.Cwd == "/code/app"
	}) {
		t.Fatalf("expected a supervisor in the test directory: %+v", root.Agents)
	}
	todo, err := s.createTaskTodo(ctx, "Write the planned patch", "", "conv1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	task := PlanTask{TodoID: todo.ID, Machine: "box", Cwd: "/code/app",
		Workspace: &TaskWorkspace{Mode: workspaceExisting, Existing: "/code/app", Queue: true}}
	if err := s.admitTaskWorkspace(ctx, &task); err != nil {
		t.Fatalf("worker failed to acquire the shared directory: %v", err)
	}
	if owner := s.taskWorkspaceOwner(ctx, "box", "/code/app", "", false); owner == nil || owner.ID != todo.ID {
		t.Fatalf("workspace owner is %+v, expected the worker", owner)
	}
}

func TestSupervisorUsesItsRootTitleFromStart(t *testing.T) {
	s, f := newQuietService(t)
	root := startTaskLeader(t, s, f)
	waitFor(t, "the supervisor's dispatch to finish", func() bool { return s.taskStarting.Load() == 0 })
	ctx := t.Context()
	want := s.supervisorSessionTitle(ctx, root.Title)
	f.mu.Lock()
	got := f.starts[0]["tab_name"]
	f.mu.Unlock()
	if got != want {
		t.Fatalf("native start title = %q, want %q", got, want)
	}
	row := proto.Session{SessionID: "s1", Title: "Unnamed"}
	if got := s.agentDisplayName("box", row); got != want {
		t.Fatalf("display title = %q, want %q", got, want)
	}
}

func TestSupervisorTitleRepairRequiresOpenAutomaticOwnershipAndNamingProvenance(t *testing.T) {
	s, f := newQuietService(t)
	root := startTaskLeader(t, s, f)
	ctx := t.Context()
	key := agentNameKey("box", "s1")
	legacy := "Persona 工作报告格式规范"
	rec := agentNameRecord{Machine: "box", Session: "s1", Title: legacy, NamedAt: time.Now().UTC()}
	setRecord := func(value agentNameRecord) {
		t.Helper()
		s.agentNames.mu.Lock()
		defer s.agentNames.mu.Unlock()
		if !s.agentNamesLocked(ctx) {
			t.Fatal("could not load the naming ledger")
		}
		if err := s.putAgentNameLocked(ctx, key, value); err != nil {
			t.Fatal(err)
		}
	}
	setRecord(rec)
	row := proto.Session{SessionID: "s1", Title: legacy}
	if s.repairSupervisorTitle(ctx, "box", row) {
		t.Fatal("an explicit supervisor was repaired as an automatic one")
	}
	if _, _, err := s.updateSupervision(ctx, root.ID, func(v *Supervision) bool {
		v.Supervisor = leaderRef("box", "s1")
		v.SupervisorSource = autosupervise.Auto
		return true
	}); err != nil {
		t.Fatal(err)
	}
	manual := rec
	manual.Manual = true
	setRecord(manual)
	if s.repairSupervisorTitle(ctx, "box", row) {
		t.Fatal("a manually named session was changed")
	}
	setRecord(rec)
	if !s.repairSupervisorTitle(ctx, "box", row) {
		t.Fatal("the open automatically named supervisor was not repaired")
	}
	if got, want := s.agentDisplayName("box", row), s.supervisorSessionTitle(ctx, root.Title); got != want {
		t.Fatalf("repaired title = %q, want %q", got, want)
	}
}

// What done means changing reaches the Agents working on the task as a message carrying the whole new list, whether
// the main conversation's todo_update changed it; an estimate alone says nothing.
func TestScopeChangeReachesTheWorkerWithTheWholeList(t *testing.T) {
	s, f := newQuietService(t)
	startTaskLeader(t, s, f)
	w := planWorker(t, s, f, nil)
	agent := w.Agents[0].SessionID
	scoped := func(texts []string) []string {
		return slices.DeleteFunc(slices.Clone(texts), func(m string) bool { return !strings.Contains(m, "changed what done means") })
	}
	if _, err := runJSON(t, s, "conv1", "todo_update", map[string]any{"id": w.ID, "why": "the work changed", "done_when": []string{"tests pass", "docs updated"}, "effects": []string{}}); err != nil {
		t.Fatal(err)
	}
	got := scoped(sendsTo(f, "box", agent))
	if len(got) != 1 || !strings.Contains(got[0], "1. tests pass\n2. docs updated\n") || !strings.Contains(got[0], "whole list") {
		t.Fatalf("the Agent was told %q", got)
	}
	// The same list again changes nothing and says nothing; the main conversation's change is told the same way.
	if _, err := runJSON(t, s, "conv1", "todo_update", map[string]any{"id": w.ID, "why": "again", "done_when": []string{"tests pass", "docs updated"}}); err != nil {
		t.Fatal(err)
	}
	if got := scoped(sendsTo(f, "box", agent)); len(got) != 1 {
		t.Fatalf("an unchanged list was told again: %q", got)
	}
	if _, err := runJSON(t, s, "conv1", "todo_update", map[string]any{"id": w.ID, "why": "owner narrowed it", "done_when": []string{"tests pass"}}); err != nil {
		t.Fatal(err)
	}
	got = scoped(sendsTo(f, "box", agent))
	if len(got) != 2 || !strings.Contains(got[1], "1. tests pass\n") || strings.Contains(got[1], "docs updated") {
		t.Fatalf("the narrowed list was told %q", got)
	}
}

func TestSupervisorReportsWakeTheOriginWithoutAnInteraction(t *testing.T) {
	s, f := newQuietServiceOn(t, todoTestDB(t))
	ctx := t.Context()
	root := startTaskLeader(t, s, f)
	worker := planWorker(t, s, f, nil)
	// Move the global Main elsewhere. This task's Origin still owns the report.
	setSettings(t, s, func(v *Settings) {
		batch := 60
		v.Main, v.SupervisionBatchMinutes = "unrelated", &batch
	})
	f.setSessions("server",
		proto.Session{SessionID: root.Origin, MachineID: "server", Assistant: true, Status: proto.StatusIdle},
		proto.Session{SessionID: "unrelated", MachineID: "server", Assistant: true, Status: proto.StatusIdle})
	for _, kind := range []string{"blocked", "question"} {
		body := "Origin needs to see this " + kind + " report."
		res := leaderCall(s, "report_to_supervisor", map[string]any{"kind": kind, "text": body, "evidence": []string{"build evidence"}, "todo_id": root.ID})
		if res.IsError {
			t.Fatalf("%s: %s", kind, resultText(res))
		}
		s.sendDigest(ctx)
		waitFor(t, "the origin's "+kind+" wake", func() bool {
			for _, delivered := range f.notices() {
				if strings.Contains(delivered, "📋 Supervision") && strings.Contains(delivered, "signal=worker_input") &&
					strings.Contains(delivered, root.ID) && strings.Contains(delivered, body) && strings.Contains(delivered, "build evidence") {
					return true
				}
			}
			return false
		})
	}
	before := len(f.notices())
	if res := leaderCall(s, "report_to_supervisor", map[string]any{"kind": "progress", "text": "Still validating."}); res.IsError {
		t.Fatal(resultText(res))
	}
	s.sendDigest(ctx)
	if len(f.notices()) != before {
		t.Fatal("progress woke the origin")
	}
	workerBody := "Only the immediate supervisor should see this worker report."
	res := s.mcpCall(ctx, "box", worker.Agents[0].SessionID, "report_to_supervisor",
		json.RawMessage(`{"kind":"blocked","text":"`+workerBody+`"}`), false)
	if res.IsError {
		t.Fatal(resultText(res))
	}
	g := superviseSignal{Todo: worker.ID, Kind: sigWorkerInput, Report: upReportBlocked}
	lead, destination, ok := s.supervisorRoute(g)
	if !ok || destination != taskleader.ToSupervisor || lead.SessionID != root.Agents[0].SessionID {
		t.Fatalf("worker routed to %v %v", lead, destination)
	}
	for _, text := range f.notices() {
		if strings.Contains(text, workerBody) {
			t.Fatal("a worker's blocked report reached the origin")
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, send := range f.sends {
		if send["session_id"] == "unrelated" && strings.Contains(fmt.Sprint(send["text"]), "Origin needs to see") {
			t.Fatalf("report leaked to another conversation: %v", send)
		}
	}
}
