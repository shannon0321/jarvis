package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// startAgentKindPlanTask runs one ordinary planned start to its link and returns the resulting todo.
func startAgentKindPlanTask(t *testing.T, s *Service, task PlanTask) Todo {
	t.Helper()
	ctx := context.Background()
	todo, err := s.createTodo(ctx, task.Title, task.Prompt, "conv1", "plan_agent_kind")
	if err != nil {
		t.Fatal(err)
	}
	task.TodoID = todo.ID
	s.startPlanTask("plan_agent_kind", "conv1", 0, task, false)
	got := todoNow(s, todo.ID)
	if len(got.Agents) != 1 {
		t.Fatalf("planned task did not finish with one linked Agent: %+v", got)
	}
	return got
}

// The node's answer is authoritative even when the resolved launcher metadata says something else. Recording it must
// not add a node round trip or change the launch the plan asked for. A dispatched task brings the node's answer about its
// folder with it. One read back from its plan asks for that first, and for nothing else.
func TestPlannedTaskAgentKindUsesStartAnswerWithoutChangingStart(t *testing.T) {
	launch := []string{DeviceLaunchersList, assistantwire.DeviceLaunchersModels, "workspace.resolve", DeviceSessionsList, DeviceSessionStart}
	t.Run("dispatched", func(t *testing.T) { checkAgentKindStart(t, true, launch) })
	t.Run("read back from its plan", func(t *testing.T) { checkAgentKindStart(t, false, append([]string{"worktree.status"}, launch...)) })
}

func checkAgentKindStart(t *testing.T, dispatched bool, want []string) {
	s, f := newTaskService(t)
	const cwd, canonical = "/code/app", "/repos/app"
	f.launcherList = []proto.Launcher{{Name: "codex", Agent: "gemini"}}
	f.answerNode(assistantwire.DeviceLaunchersModels, func(string, json.RawMessage) (any, error) {
		return proto.LauncherModels{Agent: "gemini", Models: []proto.AgentModel{{ID: "model-from-plan", Efforts: []string{"high"}}}}, nil
	})
	f.answerNode("workspace.resolve", func(machine string, raw json.RawMessage) (any, error) {
		var in struct {
			Path     string `json:"path"`
			Terminal bool   `json:"terminal"`
		}
		if err := json.Unmarshal(raw, &in); err != nil || machine != "box" || in.Path != cwd || in.Terminal {
			t.Errorf("workspace.resolve on %s with %s, want a directory check for %s", machine, raw, cwd)
		}
		return proto.Workspace{ID: canonical, Source: "directory", SourceID: canonical, Title: "app", Cwd: canonical, Online: true, Available: true}, nil
	})
	f.startReply = func(_ map[string]any, sess *proto.Session) {
		sess.Agent = "codex"
	}
	task := PlanTask{
		Title: "Record the started kind", Prompt: "Inspect the regression", Machine: "box", Cwd: cwd,
		Permission: "plan", Launcher: "codex", Model: "model-from-plan", Effort: "high",
	}
	if dispatched {
		s.resolveTaskRepo(t.Context(), &task)
	}
	before := f.callCount()
	todo := startAgentKindPlanTask(t, s, task)
	f.mu.Lock()
	var methods []string
	for _, call := range f.calls[before:] {
		// devices.list reads Hub inventory, independent of the node start/link protocol.
		if call.Method != DeviceDevicesList {
			methods = append(methods, call.Method)
		}
	}
	f.mu.Unlock()
	starts := f.started()
	if len(starts) != 1 {
		t.Fatalf("session.start calls = %d, want one", len(starts))
	}
	start := starts[0]
	if start["cwd"] != cwd || start["launcher"] != "codex" || start["model"] != "model-from-plan" || start["effort"] != "high" || start["permission_mode"] != proto.ModePlan {
		t.Fatalf("recording the kind changed the planned start: %+v", start)
	}
	if _, added := start["agent"]; added {
		t.Fatalf("recording the kind added a session.start parameter: %+v", start)
	}
	// The asynchronous todo-token sync may also list the new task's machine after linking.
	if !slices.Equal(methods, want) && !slices.Equal(methods, append(slices.Clone(want), DeviceSessionsList)) {
		t.Fatalf("planned start and link node RPCs = %v, want %v with at most one post-link token sync", methods, want)
	}
	link := todo.Agents[0]
	if link.Source != "manual" || link.Agent != "codex" {
		t.Fatalf("ordinary planned link = %+v, want the start answer's agent codex", link)
	}
}

// An older node omits session.agent. The launcher kind already resolved for this start is the fallback, not a fresh
// probe and not a guess from the launcher's name.
func TestPlannedTaskAgentKindFallsBackToResolvedLauncher(t *testing.T) {
	s, f := newTaskService(t)
	f.launcherList = []proto.Launcher{{Name: "cx", Agent: "codex"}}
	f.startReply = func(_ map[string]any, sess *proto.Session) {
		sess.Agent = ""
	}
	todo := startAgentKindPlanTask(t, s, PlanTask{
		Title: "Use the resolved kind", Prompt: "Inspect the regression", Machine: "box", Cwd: "/code/app",
		Permission: "plan", Launcher: "cx",
	})
	if got := todo.Agents[0].Agent; got != "codex" {
		t.Fatalf("linked agent = %q, want resolved launcher kind codex when the start answer is empty", got)
	}
}

// Neither the start answer nor the launcher list identifies a kind: the snapshot stays unknown rather than inheriting
// the fake node's usual claude default or inferring one from the launcher name.
func TestPlannedTaskAgentKindStaysEmptyWhenBothSourcesAreUnknown(t *testing.T) {
	s, f := newTaskService(t)
	f.launcherList = nil // no list came, and none was seen before
	f.startReply = func(_ map[string]any, sess *proto.Session) {
		sess.Agent = ""
	}
	todo := startAgentKindPlanTask(t, s, PlanTask{
		Title: "Keep an unknown kind", Prompt: "Inspect the regression", Machine: "box", Cwd: "/code/app",
		Permission: "plan", Launcher: "mystery",
	})
	if got := todo.Agents[0].Agent; got != "" {
		t.Fatalf("linked agent = %q, want empty when neither source names a kind", got)
	}
}

// The retry used when the owner finishes a todo during its start must carry the same kind as the ordinary link.
func TestPlannedTaskAgentKindOnTaskFinishedDuringStart(t *testing.T) {
	s, f := newTaskService(t)
	f.launcherList = []proto.Launcher{{Name: "codex", Agent: "codex"}}
	f.startReply = func(_ map[string]any, sess *proto.Session) {
		sess.Agent = "codex"
	}
	ctx := context.Background()
	todo, err := s.createTodo(ctx, "Finished during start", "Inspect the regression", "conv1", "plan_agent_kind")
	if err != nil {
		t.Fatal(err)
	}
	f.onStart = func(_ *fakeHub, _ map[string]any) {
		todoEdit := s.todos.Edit()
		now := time.Now().UTC()
		todoEdit.Item(todo.ID).DoneAt = &now
		todoEdit.Close()
	}
	s.startPlanTask("plan_agent_kind", "conv1", 0, PlanTask{
		TodoID: todo.ID, Title: todo.Title, Prompt: "Inspect the regression", Machine: "box", Cwd: "/code/app",
		Permission: "plan", Launcher: "codex",
	}, false)
	got := todoNow(s, todo.ID)
	if got.DoneAt == nil || len(got.Agents) != 1 {
		t.Fatalf("the Agent did not link to the todo finished during its start: %+v", got)
	}
	if kind := got.Agents[0].Agent; kind != "codex" {
		t.Fatalf("Agent linked to the finished todo has kind %q, want codex", kind)
	}
}

// Leaders and workers can run different launchers and models. Each row records its own start answer, not the leader's
// kind, and recording it leaves the worker's requested launcher and model alone.
func TestTaskLeaderAndWorkerAgentKindsComeFromTheirOwnStarts(t *testing.T) {
	s, f := newQuietServiceOn(t, &profileTaskStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}})
	f.launcherList = []proto.Launcher{{Name: "codex-leader", Agent: "codex"}, {Name: "gemini-worker", Agent: "gemini"}}
	saveTiers(t, s, map[string]ModelTier{"standard": {Launcher: "gemini-worker", Model: "worker-model"}})
	f.startReply = func(params map[string]any, sess *proto.Session) {
		switch params["launcher"] {
		case "codex-leader":
			sess.Agent = "codex"
		case "gemini-worker":
			sess.Agent = "gemini"
		}
	}
	ctx := context.Background()
	task := storedSupervisorTask()
	task.Launcher = "codex-leader"
	id := saveStoredPlan(t, s, "conv1", task)
	if _, err := dispatchStoredPlan(ctx, s, id); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the leader's link", func() bool { return len(onlyTodo(s).Agents) == 1 })
	leader := onlyTodo(s)
	if a := leader.Agents[0]; a.Source != sourceLeader || a.Agent != "codex" {
		t.Errorf("leader link = %+v, want source leader and start answer codex", a)
	}

	worker := planWorker(t, s, f, map[string]any{"tier": "standard"})
	if a := worker.Agents[0]; a.Source != sourceWorker || a.Agent != "gemini" {
		t.Errorf("worker link = %+v, want source worker and its own start answer gemini", a)
	}
	starts := f.started()
	if len(starts) != 2 || starts[1]["launcher"] != "gemini-worker" || starts[1]["model"] != "worker-model" {
		t.Fatalf("worker launcher/model changed while recording its kind: %+v", starts)
	}
}

// supervisedAgentKindReview starts an independent reviewer whose node answer reports codex.

// The reviewer is released from the working set but remains in the todo's in-memory history with its own kind.
