package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Another Agent for an existing task (task_plan's continues, the owner's Retry) runs on what that call names, else on the
// task's own launch as its plan named it, else on the current default: a tier the task names resolves against the
// model profile in use now, and a task that names neither a launcher nor a tier gets Model configuration › Agents as
// it is now. What an earlier start resolved for the task is not a choice of this call (#12618). Launcher, model and
// tier names are placeholders.

// restartHistoryStore is profileTaskStore that lists every plan as the plans' history, as the database does, so a
// continuation's failed start is retried through the plan that binds its to-do now (currentPlanAssignment).
type restartHistoryStore struct{ *profileTaskStore }

func (st restartHistoryStore) TaskPlansMadeSince(context.Context, time.Time) ([]managerstore.TaskPlanRow, error) {
	st.planMu.Lock()
	defer st.planMu.Unlock()
	out := make([]managerstore.TaskPlanRow, 0, len(st.plans))
	for _, p := range st.plans {
		p.Tasks = slices.Clone(p.Tasks)
		out = append(out, p)
	}
	return out, nil
}

// restartHub: box has Claude Code and launchers of its own, first and second (Claude Code) and other (another agent);
// conv1 is the main conversation. Model configuration › Agents starts first with model-one at high effort.
func restartHub(t *testing.T) (*Service, *fakeHub) {
	t.Helper()
	f := newFakeHub().withMachine()
	f.sessions["box"] = nil
	f.devices = []Device{
		{ID: "server", Name: "server", Home: "/home/me", Online: true, Reachable: true},
		{ID: "box", Name: "box", Home: "/Users/me", Online: true, Reachable: true, ClaudeVersion: "2.1.0"},
	}
	f.zshrc = map[string][]proto.Launcher{"box": {
		{Name: "first", Source: "zshrc"}, {Name: "second", Source: "zshrc"}, {Name: "other", Source: "zshrc", Agent: "codex"},
	}}
	s := newServiceOn(t, f, restartHistoryStore{&profileTaskStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}}})
	setSettings(t, s, func(v *Settings) { v.MachineID, v.Main = "server", "conv1" })
	setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.first", Model: "model-one", Effort: "high"})
	return s, f
}

// restartTask is a writable task on box with extra (its launcher, tier, model or effort) merged in.
func restartTask(extra map[string]any) PlanTask {
	task := PlanTask{Title: "Fix the build", Prompt: "Fix the build", Machine: "box", Cwd: "/Users/me/code/app", DoneWhen: []string{"CI is green"}}
	for k, v := range extra {
		value, _ := v.(string)
		switch k {
		case "launcher":
			task.Launcher = value
		case "tier":
			task.Tier = value
		case "model":
			task.Model = value
		case "effort":
			task.Effort = value
		}
	}
	return task
}

// dispatchRestartTask dispatches task in conv1 with the node answering failure (nil: the agent starts), waits
// until its start is over, and answers the plan id, the to-do and what its session.start carried.
func dispatchRestartTask(t *testing.T, s *Service, f *fakeHub, extra map[string]any, failure error) (string, string, map[string]any) {
	t.Helper()
	f.mu.Lock()
	f.failStart = failure
	before := len(f.starts)
	f.mu.Unlock()
	res, err := s.planTasksIn(context.Background(), "conv1", restartTask(extra))
	if err != nil {
		t.Fatal(err)
	}
	id := planID(t, res)
	todo := todoIDOfPlan(t, s, id)
	waitFor(t, "the start to be over", func() bool {
		cur := todoNow(s, todo)
		over := len(cur.Agents) == 1 || failure != nil && cur.StartError != ""
		return over && len(startsOf(f)) > before && s.taskStarting.Load() == 0
	})
	f.mu.Lock()
	f.failStart = nil
	f.mu.Unlock()
	return id, todo, startsOf(f)[before]
}

// retryRestart posts the owner's retry, then waits for the start.
func retryRestart(t *testing.T, s *Service, f *fakeHub, todo string, extra map[string]any) map[string]any {
	t.Helper()
	before := len(startsOf(f))
	args := []byte("{}")
	if extra != nil {
		var err error
		args, err = json.Marshal(extra)
		if err != nil {
			t.Fatal(err)
		}
	}
	if status, body := serveJSON(t, s, "POST", "/api/v1/todos/"+todo+"/retry", "en", string(args)); status != 200 {
		t.Fatalf("owner retry: %d %v", status, body)
	}
	waitFor(t, "the retry's start", func() bool { return len(startsOf(f)) > before && s.taskStarting.Load() == 0 })
	return startsOf(f)[before]
}

// launchOf is what a session.start carried: launcher, model, effort ("" for one it did not carry).
func launchOf(st map[string]any) [3]string {
	l, _ := st["launcher"].(string)
	m, _ := st["model"].(string)
	e, _ := st["effort"].(string)
	return [3]string{l, m, e}
}

// failedOnceOnFirst plans a task with extra (nothing of its launch when nil) while Model configuration › Agents runs
// the other agent, then starts it after the default moved to first (model-one, high): Claude Code runs with Allow all,
// so the start settles the task's permission again and writes the task back to its plan (as a health or admission
// detour, a launcher swap or a policy's note would). The start fails for good.
func failedOnceOnFirst(t *testing.T, s *Service, f *fakeHub, extra map[string]any) string {
	t.Helper()
	setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.first", Model: "model-one", Effort: "high"})
	id, todo, first := dispatchRestartTask(t, s, f, extra, errors.New("the example start failed"))
	if got := launchOf(first); got != [3]string{"first", "model-one", "high"} {
		t.Fatalf("first start %v", got)
	}
	p, err := s.loadPlan(context.Background(), id)
	if err != nil || p.Tasks[0].Permission != "bypassPermissions" {
		t.Fatalf("the start did not write the task back: %+v %v", p, err)
	}
	return todo
}

// The owner's Retry with no launcher, after a start that wrote the task back: the retry runs on the current Agents default,
// not on what the failed start resolved, which stays only as the failed start's record (its launcher).
func TestTaskRetryFollowsTheCurrentDefault(t *testing.T) {
	s, f := restartHub(t)
	todo := failedOnceOnFirst(t, s, f, nil)
	_, p, i, err := s.remedyOf(context.Background(), todo)
	if err != nil {
		t.Fatal(err)
	}
	if pt := p.Tasks[i]; pt.Launcher != "" || pt.Model != "" || pt.Effort != "" || pt.Tier != "" || pt.ErrorArgs["launcher"] != "first" {
		t.Fatalf("the plan keeps %q/%q/%q/%q (failed on %q), want the task's own launch and the failed start's launcher",
			pt.Launcher, pt.Model, pt.Effort, pt.Tier, pt.ErrorArgs["launcher"])
	}
	setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.second", Model: "model-two", Effort: "low"})
	if got := launchOf(retryRestart(t, s, f, todo, nil)); got != [3]string{"second", "model-two", "low"} {
		t.Fatalf("owner retry started %v, want the current default [second model-two low]", got)
	}
}

// A tier the task named is resolved again against the model profile in use when the retry starts.
func TestTaskRetryResolvesTheTaskTierNow(t *testing.T) {
	s, f := restartHub(t)
	saveTier(t, s, "deep", ModelTier{Launcher: "first", Model: "model-one", Effort: "high"})
	_, todo, first := dispatchRestartTask(t, s, f, map[string]any{"tier": "deep"}, errors.New("the example start failed"))
	if got := launchOf(first); got != [3]string{"first", "model-one", "high"} {
		t.Fatalf("first start %v", got)
	}
	saveTier(t, s, "deep", ModelTier{Launcher: "second", Model: "model-two", Effort: "low"})
	if got := launchOf(retryRestart(t, s, f, todo, nil)); got != [3]string{"second", "model-two", "low"} {
		t.Fatalf("owner retry started %v, want tier deep as it is now [second model-two low]", got)
	}
}

// The owner's choice of launcher and model takes precedence; the rest is not what the failed
// start resolved: the launcher's own default model, no effort of the earlier default.
func TestTaskRetryCallerLauncherAndModelWin(t *testing.T) {
	for _, c := range []struct {
		name  string
		extra map[string]any
		want  [3]string
	}{
		{"launcher", map[string]any{"launcher": "second"}, [3]string{"second", "", ""}},
		{"launcher and model", map[string]any{"launcher": "second", "model": "model-three"}, [3]string{"second", "model-three", ""}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, f := restartHub(t)
			todo := failedOnceOnFirst(t, s, f, nil)
			if got := launchOf(retryRestart(t, s, f, todo, c.extra)); got != c.want {
				t.Fatalf("owner retry %v started %v, want %v", c.extra, got, c.want)
			}
		})
	}
}

// What the task's own plan named stays the task's: a retry with no launcher keeps it, whatever the default is now.
func TestTaskRetryKeepsWhatThePlanNamed(t *testing.T) {
	s, f := restartHub(t)
	_, todo, _ := dispatchRestartTask(t, s, f, map[string]any{"launcher": "second", "model": "model-three", "effort": "medium"}, errors.New("the example start failed"))
	setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.first", Model: "model-two", Effort: "low"})
	if got := launchOf(retryRestart(t, s, f, todo, nil)); got != [3]string{"second", "model-three", "medium"} {
		t.Fatalf("owner retry started %v, want the plan's own [second model-three medium]", got)
	}
}

// What one try put in place of the task's launch is that try's own: a flexible task moved to another computer between
// tries, whose later try runs the default there (its launch went back to the task's own after a policy's effort), keeps
// the task's own launch in the plan, not that default.
func TestAnEarlierTrysSwapIsNotALaterTrysDefault(t *testing.T) {
	s, f := defaultsHub(t) // Model configuration › Agents runs gateway (gw-model, high), which box has and l4 lacks
	stubStartDefaults(s, func(StartFacts) (StartDefaults, bool) { return StartDefaults{Effort: "max"}, true })
	ctx := context.Background()
	task := defaultsTask()
	task.Machine, task.Cwd = "l4", "/home/me/code/app"
	if _, _, err := s.startTaskAgent(ctx, &task, false); err != nil {
		t.Fatal(err)
	}
	if st := startsOf(f)[0]; st["launcher"] != "claude" {
		t.Fatalf("l4 started %v", st)
	}
	task.Machine, task.Cwd = "box", "/Users/me/code/app"
	if _, _, err := s.startTaskAgent(ctx, &task, true); err != nil {
		t.Fatal(err)
	}
	if st := startsOf(f)[1]; st["launcher"] != "gateway" || st["model"] != "gw-model" {
		t.Fatalf("box started %v", st)
	}
	if kept := task.storedLaunch(); kept.launcher != "" || kept.model != "" || kept.effort != "" || kept.tier != "" {
		t.Fatalf("the plan keeps %+v, want the task's own launch (none)", kept)
	}
}

// A launcher the computer has, swapped in at dispatch for a default it lacks (#2661), runs its own default model, not
// the model the task named for the default: the plan names the swapped launcher with no model, as the card shows it, so
// a later retry does not hand that model to the swapped launcher.
func TestDispatchSwapDropsTheTasksModel(t *testing.T) {
	s, f := launcherFitHub(t)
	ctx := context.Background()
	l4 := f.zshrc["l4"]
	f.mu.Lock()
	delete(f.zshrc, "l4") // no list from l4 while the plan was saved
	f.mu.Unlock()
	id := saveStoredPlan(t, s, "conv9", PlanTask{Title: "Ping", Prompt: "Reply with pong", Machine: "l4", Cwd: "/home/me/code/app", Model: "model-three"})
	f.mu.Lock()
	f.zshrc["l4"] = l4
	f.mu.Unlock()
	if _, err := dispatchStoredPlan(ctx, s, id); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the start's bookkeeping", func() bool { return len(startsOf(f)) == 1 && s.taskStarting.Load() == 0 })
	if st := startsOf(f)[0]; st["launcher"] != "claude" || !unset(st["model"]) {
		t.Fatalf("started %v", st)
	}
	p, err := s.loadPlan(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if pt := p.Tasks[0]; pt.Launcher != "claude" || pt.Model != "" || !strings.Contains(pt.Why, "gateway") {
		t.Fatalf("the plan keeps %q/%q (%q), want the swapped launcher with its own default model", pt.Launcher, pt.Model, pt.Why)
	}
}
