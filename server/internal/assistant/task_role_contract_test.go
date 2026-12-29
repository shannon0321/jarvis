package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func roleContractGeneralTask(role string) map[string]any {
	task := map[string]any{
		"title": "Role contract", "prompt": "Exercise the existing task dispatch path", "machine": "box", "cwd": "/code/app",
		"done_when": []string{"the existing dispatch path ran"},
	}
	if role != "" {
		task["role"] = role
	}
	return task
}

func roleContractGeneralCall(t *testing.T, s *Service, self string, task map[string]any) proto.ToolResult {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"tasks": []any{task}})
	if err != nil {
		t.Fatal(err)
	}
	return s.mcpCall(context.Background(), "server", self, "task_plan", raw, true)
}

func roleContractStoredService(t *testing.T) (*Service, *fakeHub, *profileTaskStore) {
	t.Helper()
	st := &profileTaskStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}}
	s, f := newQuietServiceOn(t, st)
	return s, f, st
}

func roleContractStoredPlanCount(st *profileTaskStore) int {
	st.planMu.Lock()
	defer st.planMu.Unlock()
	return len(st.plans)
}

func roleContractStartGeneral(t *testing.T, s *Service, self, role, model string) (*TaskPlan, Todo) {
	t.Helper()
	task := roleContractGeneralTask(role)
	if model != "" {
		task["model"] = model
	}
	res := roleContractGeneralCall(t, s, self, task)
	if res.IsError {
		t.Fatalf("task_plan with explicit role %q was rejected: %s", role, res.Content[0].Text)
	}
	planID := planIDRe.FindString(res.Content[0].Text)
	if planID == "" {
		t.Fatalf("task_plan with explicit role %q returned no plan id: %+v", role, res)
	}
	plan, err := s.loadPlan(context.Background(), planID)
	if err != nil || plan == nil || len(plan.Tasks) != 1 {
		t.Fatalf("loading the started %s plan: %+v, %v", role, plan, err)
	}
	todoID := plan.Tasks[0].TodoID
	waitFor(t, "the explicit "+role+" agent link", func() bool { return len(todoNow(s, todoID).Agents) == 1 })
	return plan, todoNow(s, todoID)
}

// Reject removed and unknown roles at the MCP entry before a plan, to-do, or start is recorded.
func TestTaskPlanRejectsNonWorkerRolesWithoutDurableEffects(t *testing.T) {
	s, f, st := roleContractStoredService(t)
	for _, role := range []string{"leader", "boss"} {
		res := roleContractGeneralCall(t, s, "conv1", roleContractGeneralTask(role))
		if !res.IsError || !strings.Contains(res.Content[0].Text, "role") {
			t.Fatalf("task_plan role %q: %+v", role, res)
		}
	}
	if got := roleContractStoredPlanCount(st); got != 0 {
		t.Fatalf("the refused role stored %d plans", got)
	}
	if got := todoCount(s); got != 0 {
		t.Fatalf("the refused role created %d to-dos", got)
	}
	if got := len(f.started()); got != 0 {
		t.Fatalf("the refused role started %d Agents", got)
	}
}

func TestTaskPlanRoleLeftOutIsAWorker(t *testing.T) {
	s, _, _ := roleContractStoredService(t)
	res := roleContractGeneralCall(t, s, "conv1", roleContractGeneralTask(""))
	if res.IsError {
		t.Fatalf("a task with no role was refused: %+v", res)
	}
	p, err := s.loadPlan(context.Background(), planIDRe.FindString(res.Content[0].Text))
	if err != nil || p.Tasks[0].Role != "worker" {
		t.Fatalf("a task with no role is stored as %+v (%v), want a worker", p, err)
	}
}

func TestTaskPlanExplicitWorkerKeepsDispatchOrigin(t *testing.T) {
	s, f := newQuietService(t)
	f.known["conv2"] = true
	f.setSessions("server",
		proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle},
		proto.Session{SessionID: "conv2", MachineID: "server", Assistant: true, Status: proto.StatusIdle})
	const model = "synthetic-leader-named-71c4"
	plan, todo := roleContractStartGeneral(t, s, "conv2", "worker", model)
	if plan.Tasks[0].Role != "worker" || todo.Origin != "conv2" || todo.Supervision == nil || todo.Supervision.Supervisor != "conv1" {
		t.Fatalf("worker dispatch: task=%+v, to-do=%+v", plan.Tasks[0], todo)
	}
	if len(todo.Agents) != 1 || todo.Agents[0].Source != "manual" || todo.Agents[0].Via != "" {
		t.Fatalf("worker link: %+v", todo.Agents)
	}
	if starts := f.started(); len(starts) != 1 || starts[0]["model"] != model {
		t.Fatalf("worker start: %+v", starts)
	}
}

// This is old stored JSON, not a newly admitted plan: its omitted role remains readable and both stored-plan start and
// retry take the pre-existing ordinary-worker path.
func TestTaskPlanRoleContractLegacyStoredPlanStartAndRetry(t *testing.T) {
	ctx := context.Background()
	s, f, st := roleContractStoredService(t)
	now := time.Now().UTC()
	legacyJSON := json.RawMessage(`[{"title":"Legacy worker","prompt":"Start and retry the old stored task","machine":"box","cwd":"/code/app","readonly":false,"permission":"bypassPermissions","done_when":["old plan starts and retries"]}]`)
	if err := st.CreateTaskPlanWithTodos(ctx, managerstore.TaskPlanRow{
		ID: "plan_legacy_without_role", Conversation: "conv1", Tasks: legacyJSON, State: planOpen, CreatedAt: now, UpdatedAt: now,
	}, managerstore.TaskPlanTree{}); err != nil {
		t.Fatal(err)
	}
	loaded, err := s.loadPlan(ctx, "plan_legacy_without_role")
	if err != nil || len(loaded.Tasks) != 1 || loaded.Tasks[0].Role != "" {
		t.Fatalf("legacy stored plan is not readable with an empty role: %+v, %v", loaded, err)
	}
	startedPlan, err := s.dispatchPlan(ctx, loaded)
	if err != nil || startedPlan == nil || len(startedPlan.Tasks) != 1 {
		t.Fatalf("starting legacy stored plan: %+v, %v", startedPlan, err)
	}
	if startedPlan.Tasks[0].Role != "" {
		t.Fatalf("starting rewrote the legacy task's role: %+v", startedPlan.Tasks[0])
	}
	todoID := startedPlan.Tasks[0].TodoID
	waitFor(t, "the legacy ordinary worker link", func() bool { return len(todoNow(s, todoID).Agents) == 1 })
	if agent := todoNow(s, todoID).Agents[0]; agent.Source != "manual" || agent.Via != "" {
		t.Fatalf("legacy start was not ordinary-worker dispatch: %+v", agent)
	}
	if err := s.failTodo(ctx, todoID, "synthetic failed start for legacy retry"); err != nil {
		t.Fatal(err)
	}
	if w := request(s, http.MethodPost, "/api/v1/todos/"+todoID+"/retry", `{}`); w.Code != http.StatusOK {
		t.Fatalf("retrying legacy stored plan: %d %s", w.Code, w.Body.String())
	}
	waitFor(t, "the legacy ordinary worker retry", func() bool {
		return len(f.started()) == 2 && todoNow(s, todoID).DoneAt == nil
	})
	agents := todoNow(s, todoID).Agents
	if len(agents) == 0 {
		t.Fatal("legacy retry has no ordinary-worker agent link")
	}
	for _, agent := range agents {
		if agent.Source != "manual" || agent.Via != "" {
			t.Fatalf("legacy retry was not ordinary-worker dispatch: %+v", agents)
		}
	}
	stored, err := s.loadPlan(ctx, "plan_legacy_without_role")
	if err != nil || stored.Tasks[0].Role != "" {
		t.Fatalf("legacy retry rewrote or lost the empty role: %+v, %v", stored, err)
	}
}

// Role admission does not alter tier resolution. Both explicit roles, and the empty role found only in legacy stored
// data, resolve exactly the same arbitrary synthetic tier defaults through the existing tier function.
func TestTaskPlanRoleContractTierDefaultsUnchanged(t *testing.T) {
	ctx := context.Background()
	s, _, st := newProfileTaskService(t)
	const model = "synthetic-tier-default-6bf2"
	profiles := modelProfiles{Revision: 2, Profiles: []ModelProfile{{
		ID: "economy", Name: "Economy",
		Tiers: map[string]ModelTier{"standard": {Launcher: "claude", Model: model, Effort: "low"}},
	}}}
	if err := st.PutSetting(ctx, modelProfilesKey, profiles); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"worker", "leader", ""} {
		t.Run("role_"+role, func(t *testing.T) {
			task := PlanTask{Role: role, Tier: "standard"}
			if err := s.applyTaskTier(ctx, &task); err != nil {
				t.Fatal(err)
			}
			if task.Launcher != "claude" || task.Model != model || task.Effort != "low" || task.Tier != "standard" {
				t.Fatalf("role %q changed tier defaults: %+v", role, task)
			}
		})
	}
}

func TestTaskPlanSchemaOmitsRole(t *testing.T) {
	var schema struct {
		Properties struct {
			Tasks struct {
				Items struct {
					Required   []string                   `json:"required"`
					Properties map[string]json.RawMessage `json:"properties"`
				} `json:"items"`
			} `json:"tasks"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(toolsNamed([]string{"task_plan"})[0].InputSchema, &schema); err != nil {
		t.Fatal(err)
	}
	item := schema.Properties.Tasks.Items
	if _, ok := item.Properties["role"]; ok || slices.Contains(item.Required, "role") {
		t.Fatalf("task_plan still advertises a role: %+v", item)
	}
}
