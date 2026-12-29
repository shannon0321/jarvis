package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// profileTaskStore adds only the plan operations needed by task dispatch to the existing settings fake.
type profileTaskStore struct {
	*memStore
	planMu sync.Mutex
	plans  map[string]managerstore.TaskPlanRow
}

func (st *profileTaskStore) CreateTaskPlanWithTodos(_ context.Context, p managerstore.TaskPlanRow, _ managerstore.TaskPlanTree) error {
	st.planMu.Lock()
	defer st.planMu.Unlock()
	p.Tasks = slices.Clone(p.Tasks)
	st.plans[p.ID] = p
	return nil
}

func (st *profileTaskStore) TaskPlan(_ context.Context, id string) (*managerstore.TaskPlanRow, error) {
	st.planMu.Lock()
	defer st.planMu.Unlock()
	p, ok := st.plans[id]
	if !ok {
		return nil, managerstore.ErrTaskPlanNotFound
	}
	p.Tasks = slices.Clone(p.Tasks)
	return &p, nil
}

func (st *profileTaskStore) UpdateTaskPlan(_ context.Context, id, from, to string, tasks json.RawMessage, at time.Time) (bool, error) {
	st.planMu.Lock()
	defer st.planMu.Unlock()
	p, ok := st.plans[id]
	if !ok || p.State != from {
		return false, nil
	}
	p.State, p.Tasks, p.UpdatedAt = to, slices.Clone(tasks), at
	st.plans[id] = p
	return true, nil
}

func (*profileTaskStore) AppendFeed(context.Context, managerstore.FeedRow) error { return nil }

func profileMCPCall(t *testing.T, s *Service, session, name string, args any, assistant, guest bool) proto.ToolResult {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"session_id": session, "name": name, "args": args, "assistant": assistant, "guest": guest})
	if err != nil {
		t.Fatal(err)
	}
	out, handled, err := s.NodeRequest(context.Background(), "server", "mcp.call", raw)
	if err != nil || !handled {
		t.Fatalf("%s: handled=%v err=%v", name, handled, err)
	}
	return out.(proto.ToolResult)
}

// useProfile makes the profile id the one in use, as a switch to it would for what these tests read of it.
func useProfile(t *testing.T, s *Service, id string) {
	t.Helper()
	if err := s.store().PutSetting(context.Background(), models.ProfileStateKey, models.ProfileState{Active: id}); err != nil {
		t.Fatal(err)
	}
}

func profileToolsDevices(s *Service) *fleetDevs {
	d := newFleetDevs()
	d.add("server", "Server")
	d.setSessions("server", []proto.Session{{SessionID: "main", Cwd: "/home/u/.persona/assistant"},
		{SessionID: "ordinary", Cwd: "/code/app", PaneID: "pane-1"}})
	s.devs = d
	return d
}

func newProfileTaskService(t *testing.T) (*Service, *fakeHub, *profileTaskStore) {
	t.Helper()
	f := newFakeHub().withMachine()
	f.sessions["box"] = nil
	f.ownModels = true
	f.settings = &Settings{MachineID: "server", Timezone: "UTC"}
	st := &profileTaskStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}}
	s := newServiceOn(t, f, st)
	d := profileToolsDevices(s)
	d.add("box", "Box")
	ps := models.ProfileSet{Revision: 1, Profiles: []ModelProfile{
		{ID: "economy", Name: "Economy", Tiers: map[string]ModelTier{"standard": {Launcher: "claude", Model: "test-economy", Effort: "low"}}},
		{ID: "performance", Name: "Performance", Tiers: map[string]ModelTier{"standard": {Launcher: "codex", Model: "test-performance", Effort: "high"}}},
		{ID: "empty", Name: "Empty"},
	}}
	if err := st.PutSetting(context.Background(), models.ProfilesKey, ps); err != nil {
		t.Fatal(err)
	}
	useProfile(t, s, "economy")
	return s, f, st
}

func dispatchProfilePlan(t *testing.T, s *Service, st *profileTaskStore, task PlanTask) *TaskPlan {
	t.Helper()
	if task.Launcher != "" || task.Speed != "" { // no tool call names a launcher or a speed: the hub's own code plans it
		if _, err := s.planTasksIn(context.Background(), "main", task); err != nil {
			t.Fatalf("task_plan: %v", err)
		}
	} else if res := profileMCPCall(t, s, "main", "task_plan", map[string]any{"tasks": []map[string]any{wireTask(task)}}, true, false); res.IsError {
		t.Fatalf("task_plan: %+v", res)
	}
	st.planMu.Lock()
	var id string
	for key := range st.plans {
		id = key
	}
	n := len(st.plans)
	st.planMu.Unlock()
	if n != 1 {
		t.Fatalf("task_plan stored %d plans", n)
	}
	p, err := s.loadPlan(context.Background(), id)
	if err != nil || p.State != planStarted || len(p.Tasks) != 1 {
		t.Fatalf("task_plan: %+v err=%v", p, err)
	}
	return p
}

func profilePlanTask() PlanTask {
	return PlanTask{Title: "Fix the login crash", Prompt: "Fix the login crash and verify the change", Role: "worker", Machine: "box", Cwd: "/code/app", Tier: "standard", Permission: "bypassPermissions"}
}

func profileNodeStarts(f *fakeHub) []DeviceCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var calls []DeviceCall
	for _, call := range f.calls {
		if call.Method == DeviceSessionStart {
			calls = append(calls, call)
		}
	}
	return calls
}

func TestTaskPlanDispatchUsesCurrentProfileAndOverrides(t *testing.T) {
	tests := []struct {
		name, launcher, model, effort string
		override                      PlanTask
	}{
		{name: "tier", launcher: "codex", model: "test-performance", effort: "high"},
		{name: "launcher", override: PlanTask{Launcher: "other"}, launcher: "other"},
		{name: "same launcher", override: PlanTask{Launcher: "codex"}, launcher: "codex", model: "test-performance", effort: "high"},
		{name: "model", override: PlanTask{Model: "test-custom"}, launcher: "codex", model: "test-custom"},
		{name: "effort", override: PlanTask{Effort: "low"}, launcher: "codex", model: "test-performance", effort: "low"},
		{name: "all fields", override: PlanTask{Launcher: "other", Model: "test-custom", Effort: "medium"}, launcher: "other", model: "test-custom", effort: "medium"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, f, st := newProfileTaskService(t)
			useProfile(t, s, "performance")
			task := profilePlanTask()
			task.Launcher, task.Model, task.Effort = tt.override.Launcher, tt.override.Model, tt.override.Effort
			p := dispatchProfilePlan(t, s, st, task)
			if got := p.Tasks[0]; got.Tier != task.Tier || got.Launcher != task.Launcher || got.Model != task.Model || got.Effort != task.Effort {
				t.Fatalf("plan pinned tier fields on stored task: %+v", got)
			}
			waitFor(t, "the task dispatch", func() bool {
				todo := onlyTodo(s)
				return len(todo.Agents) != 0 || todo.StartError != ""
			})
			if todo := onlyTodo(s); len(todo.Agents) != 1 || todo.StartError != "" {
				t.Fatalf("task failed: %+v", todo)
			}
			calls := profileNodeStarts(f)
			if len(calls) != 1 || calls[0].Device != "box" {
				t.Fatalf("session.start calls: %+v", calls)
			}
			var params map[string]any
			if err := json.Unmarshal(calls[0].Params, &params); err != nil {
				t.Fatal(err)
			}
			for key, want := range map[string]string{"launcher": tt.launcher, "model": tt.model, "effort": tt.effort} {
				if got, _ := params[key].(string); got != want {
					t.Errorf("session.start %s=%q want %q", key, got, want)
				}
			}
			if _, ok := params["tier"]; ok {
				t.Fatal("tier leaked to session.start")
			}
		})
	}
}

func TestTaskPlanDispatchRejectsUnknownTier(t *testing.T) {
	t.Run("plan", func(t *testing.T) {
		s, f, st := newProfileTaskService(t)
		task := profilePlanTask()
		before, puts := profileStoreSnapshot(st.memStore)
		task.Tier = "missing"
		res := profileMCPCall(t, s, "main", "task_plan", map[string]any{"tasks": []map[string]any{wireTask(task)}}, true, false)
		if !res.IsError || len(res.Content) != 1 || !strings.Contains(res.Content[0].Text, "missing") {
			t.Fatalf("unknown tier: %+v", res)
		}
		requireProfileStoreUnchanged(t, st.memStore, before, puts)
		st.planMu.Lock()
		n := len(st.plans)
		st.planMu.Unlock()
		if n != 0 || onlyTodo(s).ID != "" {
			t.Fatal("unknown tier created a plan or todo")
		}
		if calls := profileNodeStarts(f); len(calls) != 0 {
			t.Fatalf("unknown tier sent %d session.start calls", len(calls))
		}
	})
	t.Run("legacy stored plan after profile switch", func(t *testing.T) {
		s, f, _ := newProfileTaskService(t)
		useProfile(t, s, "empty")
		id := saveStoredPlan(t, s, "main", profilePlanTask())
		if _, err := dispatchStoredPlan(context.Background(), s, id); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the failed plan", func() bool {
			current, err := s.loadPlan(context.Background(), id)
			return err == nil && current.Tasks[0].Error != ""
		})
		current, err := s.loadPlan(context.Background(), id)
		if err != nil || !strings.Contains(current.Tasks[0].Error, "no tier standard") {
			t.Fatalf("unknown tier plan error: %+v err=%v", current, err)
		}
		if todo := onlyTodo(s); !todo.FailedStart() || !strings.Contains(todo.StartError, "no tier standard") || len(todo.Agents) != 0 {
			t.Fatalf("unknown tier not recorded as a failed task: %+v", todo)
		}
		if calls := profileNodeStarts(f); len(calls) != 0 {
			t.Fatalf("unknown tier sent %d session.start calls", len(calls))
		}
	})
}

func TestStartTierOverrideAndUnknown(t *testing.T) {
	s, _, st := modelService(t)
	ctx := context.Background()
	ps := models.ProfileSet{Revision: 1, Profiles: []ModelProfile{{ID: "economy", Name: "Economy", Tiers: map[string]ModelTier{"standard": {Launcher: "codex", Model: "test-standard", Effort: "high"}}}}}
	if err := st.PutSetting(ctx, models.ProfilesKey, ps); err != nil {
		t.Fatal(err)
	}
	if err := st.PutSetting(ctx, models.ProfileStateKey, models.ProfileState{Active: "economy"}); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name                    string
		params                  map[string]any
		launcher, model, effort string
	}{
		{"default", map[string]any{"tier": "standard"}, "codex", "test-standard", "high"},
		{"other launcher", map[string]any{"tier": "standard", "launcher": "other"}, "other", "", ""},
		{"other model", map[string]any{"tier": "standard", "model": "test-custom"}, "codex", "test-custom", ""},
		{"explicit effort", map[string]any{"tier": "standard", "effort": "low"}, "codex", "test-standard", "low"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := s.applyStartTier(ctx, tt.params); err != nil {
				t.Fatal(err)
			}
			for key, want := range map[string]string{"launcher": tt.launcher, "model": tt.model, "effort": tt.effort} {
				got, _ := tt.params[key].(string)
				if got != want {
					t.Fatalf("%s=%q want %q", key, got, want)
				}
			}
			if _, ok := tt.params["tier"]; ok {
				t.Fatal("tier leaked to node")
			}
		})
	}
	if err := s.applyStartTier(ctx, map[string]any{"tier": "missing"}); err == nil {
		t.Fatal("unknown tier accepted")
	}
}

// wireTask is task as task_plan's arguments say it: only what the contract carries (planwire), whatever else task has.
func wireTask(task PlanTask) map[string]any {
	in := map[string]any{"title": task.Title, "prompt": task.Prompt, "machine": task.Machine, "cwd": task.Cwd,
		"role": "worker", "done_when": []string{"done"}}
	for key, value := range map[string]string{"tier": task.Tier, "model": task.Model, "effort": task.Effort} {
		if value != "" {
			in[key] = value
		}
	}
	return in
}
