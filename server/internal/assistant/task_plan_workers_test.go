package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/planwire/plandecode"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// teamPlan is a task_plan task for three Agents that share one to-do: the app side on box (the task's own Agent), the web
// side on mac in its own repository, and a reviewer with no criterion of its own.
func teamPlan() map[string]any {
	return map[string]any{
		"title": "登录修复联调", "prompt": "Shared context: the login flow spans the app and the web.", "machine": "box", "cwd": "/code/app",
		"done_when": []string{"App PR merged", "Web PR merged", "Both reviewed"},
		"workers": []map[string]any{
			{"title": "app side", "prompt": "Fix the app login.", "done_when": []string{"1"}},
			{"title": "web side", "prompt": "Fix the web login.", "machine": "mac", "cwd": "/code/web", "done_when": []string{"#2"}},
			{"title": "reviewer", "prompt": "Review both changes.", "done_when": []string{"Both reviewed"}},
		},
	}
}

func teamService(t *testing.T) (*Service, *fakeHub) {
	t.Helper()
	s, f := newQuietServiceOn(t, nil)
	f.startReply = func(_ map[string]any, sess *proto.Session) { sess.SessionID = fmt.Sprintf("agent-%06d", f.agents) }
	f.setSessions("mac", proto.Session{SessionID: "m0", MachineID: "mac", Status: proto.StatusIdle})
	return s, f
}

func TestContextPolicyMultiWorkerIsolation(t *testing.T) {
	task := teamPlan()
	task["context_policy"] = map[string]int{"context_window_tokens": 1000000}
	workers := task["workers"].([]map[string]any)
	workers[0]["context_policy"] = map[string]int{"auto_compact_tokens": 367000}
	workers[1]["context_policy"] = map[string]int{"context_window_tokens": 400000}
	raw, err := json.Marshal(map[string]any{"tasks": []any{task}})
	if err != nil {
		t.Fatal(err)
	}
	tasks, _, problems := plandecode.Decode(raw, prompts.Tool("task_plan").InputSchema, false)
	if len(problems) != 0 || len(tasks) != 1 {
		t.Fatalf("task plan: %v", problems)
	}
	plan := planTaskOf(tasks[0])
	if *plan.ContextPolicy.AutoCompactTokens != 367000 || *plan.ContextPolicy.ContextWindowTokens != 1000000 {
		t.Fatalf("first worker = %+v", plan.ContextPolicy)
	}
	if got := planWorkerTask(plan, plan.Workers[1]).ContextPolicy; got.AutoCompactTokens != nil || *got.ContextWindowTokens != 400000 {
		t.Fatalf("second worker inherited its sibling's settings: %+v", got)
	}
	if got := planWorkerTask(plan, plan.Workers[2]).ContextPolicy; got.AutoCompactTokens != nil || *got.ContextWindowTokens != 1000000 {
		t.Fatalf("third worker inherited its sibling's settings: %+v", got)
	}
	workers[1]["context_policy"] = map[string]string{"auto_compact_tokens": ""}
	raw, _ = json.Marshal(map[string]any{"tasks": []any{task}})
	_, _, problems = plandecode.Decode(raw, prompts.Tool("task_plan").InputSchema, false)
	if len(problems) != 1 {
		t.Fatalf("malformed worker override: %v", problems)
	}
	if code, _ := contextpolicy.ErrorDetails(problems[0]); code != contextpolicy.OutOfRange {
		t.Fatalf("malformed worker code = %q", code)
	}
}

// A task planned for several Agents is one to-do with one supervisor: its own Agent and the others are its members, each
// with its role and the criteria it answers for, each told first that it joins the to-do with the others and what its part is.
func TestTaskPlanWorkersShareOneTodoAndOneSupervisor(t *testing.T) {
	s, f := teamService(t)
	ctx := context.Background()
	raw, _ := json.Marshal(map[string]any{"tasks": []map[string]any{teamPlan()}})
	res, err := s.toolTaskPlanFrom(ctx, "server", "conv1", raw)
	if err != nil {
		t.Fatal(err)
	}
	if r := workReceipt(t, "task_plan", res); r.Count != 1 || len(r.TodoIDs) != 1 {
		t.Fatalf("one task, one to-do: %+v", r)
	}
	todos := s.todosOf(ctx, "*")
	if len(todos) != 1 {
		t.Fatalf("%d to-dos for one task", len(todos))
	}
	id := todos[0].ID
	waitFor(t, "three members", func() bool {
		members := todoWorkingMembers(todoNow(s, id))
		return len(members) == 3 && members[0].Assignment != nil && members[1].Assignment != nil && members[2].Assignment != nil
	})
	todo := todoNow(s, id)
	if todo.Supervision == nil || todo.Supervision.Supervisor != "conv1" {
		t.Fatalf("one ledger, supervised by the planning conversation: %+v", todo.Supervision)
	}
	parts := map[string][]string{}
	where := map[string]string{}
	for _, a := range todo.Agents {
		if a.Assignment == nil {
			t.Fatalf("a member without its part: %+v", a)
		}
		parts[a.Assignment.Title] = a.Assignment.Criteria
		where[a.Assignment.Title] = a.MachineID + ":" + a.Cwd
	}
	if want := map[string][]string{"app side": {"App PR merged"}, "web side": {"Web PR merged"}, "reviewer": {"Both reviewed"}}; fmt.Sprint(parts) != fmt.Sprint(want) {
		t.Fatalf("parts = %v, want %v", parts, want)
	}
	if where["web side"] != "mac:/code/web" || !strings.HasPrefix(where["app side"], "box:") {
		t.Fatalf("where the members run: %v", where)
	}
	starts := f.started()
	if len(starts) != 3 {
		t.Fatalf("%d starts for three workers", len(starts))
	}
	for _, start := range starts {
		prompt, _ := start["prompt"].(string)
		if !strings.Contains(prompt, "(Persona: you join to-do "+id) || !strings.Contains(prompt, "Shared context: the login flow") {
			t.Fatalf("a worker's first prompt lacks its member brief or the shared task:\n%s", prompt)
		}
	}
	web := starts[slices.IndexFunc(starts, func(p map[string]any) bool { return p["cwd"] == "/code/web" })]
	if prompt := web["prompt"].(string); !strings.Contains(prompt, "Your part: web side") || !strings.Contains(prompt, "  2. Web PR merged") ||
		!strings.Contains(prompt, "Fix the web login.") || strings.Contains(prompt, "Fix the app login.") {
		t.Fatalf("the web side's prompt:\n%s", prompt)
	}
	// A second start of the task (a retry) does not start its other workers again.
	plan, err := s.loadPlan(ctx, todo.PlanID)
	if err != nil || plan == nil {
		t.Fatalf("plan: %v", err)
	}
	s.startPlanWorkers(plan.ID, "conv1", 0, plan.Tasks[0], todo.Agents[0].MachineID, todo.Agents[0].SessionID)
	time.Sleep(20 * time.Millisecond)
	if got := len(f.started()); got != 3 {
		t.Fatalf("%d starts after the task started again", got)
	}
}

// What a task's workers say is checked when the plan is made, and a plan with a problem writes and starts nothing.
func TestTaskPlanWorkersAreCheckedBeforeAnythingStarts(t *testing.T) {
	for name, c := range map[string]struct {
		edit func(map[string]any)
		want string
	}{
		"one worker": {func(task map[string]any) { task["workers"] = task["workers"].([]map[string]any)[:1] }, "workers lists 2 to"},
		"a criterion the task lacks": {func(task map[string]any) {
			task["workers"].([]map[string]any)[1]["done_when"] = []string{"7"}
		}, "none of the to-do's"},
		"one role twice": {func(task map[string]any) {
			task["workers"].([]map[string]any)[2]["title"] = "app side"
		}, "another worker's too"},
		"an existing to-do": {func(task map[string]any) { task["todo_id"] = "todo_00000001" }, "workers make a new to-do"},
		"an unknown computer": {func(task map[string]any) {
			task["workers"].([]map[string]any)[1]["machine"] = "nowhere"
		}, `worker 2: unknown machine "nowhere"`},
	} {
		t.Run(name, func(t *testing.T) {
			s, f := teamService(t)
			task := teamPlan()
			c.edit(task)
			raw, _ := json.Marshal(map[string]any{"tasks": []map[string]any{task}})
			_, err := s.toolTaskPlanFrom(context.Background(), "server", "conv1", raw)
			if err == nil || !strings.Contains(err.Error(), "Task plan rejected") || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want a rejection with %q", err, c.want)
			}
			if len(s.todosOf(context.Background(), "*")) != 0 || len(f.started()) != 0 {
				t.Fatal("a rejected plan wrote or started something")
			}
		})
	}
}
