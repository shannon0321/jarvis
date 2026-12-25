package assistant

import (
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/taskleader"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func dispatchProfile(t *testing.T) (*Service, *fakeHub, map[string]ModelTier) {
	t.Helper()
	s, f := newQuietServiceOn(t, todoTestDB(t))
	tiers := map[string]ModelTier{
		"simple":             {Launcher: "claude", Model: "personal-example", Effort: "high"},
		"project":            {Launcher: "project-relay", Model: "worker-example", Effort: "high"},
		"supervisor-project": {Launcher: "project-relay", Model: "review-example", Effort: "high"},
	}
	saveTiers(t, s, tiers)
	f.mu.Lock()
	f.zshrc = map[string][]proto.Launcher{"box": {{Name: "claude", Source: "path"}, {Name: "project-relay", Source: "zshrc"}}}
	f.mu.Unlock()
	return s, f, tiers
}

func TestReusedWorkerGetsTheSupervisorFromItsActiveProfile(t *testing.T) {
	for _, tc := range []struct{ name, workerTier, supervisorTier string }{
		{"project worker using an earlier model", "project", "supervisor-project"},
		{"personal worker", "simple", "simple"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f, tiers := dispatchProfile(t)
			worker := boxAgent("existing-worker")
			worker.Launcher, worker.Model, worker.Effort = tiers[tc.workerTier].Launcher, "earlier-example", "high"
			f.setSessions("box", worker)
			// The supervisor runs on the tier as it is now, whatever the worker was started with.
			want := tiers[tc.supervisorTier]
			want.Model = "current-example"
			tiers[tc.supervisorTier] = want
			saveTiers(t, s, tiers)
			_, err := runJSON(t, s, "conv1", "agent_send", map[string]any{
				"session_id": worker.SessionID, "text": "Check the result",
				"task": map[string]any{"title": "Check the result", "supervisor": true, "done_when": []string{"Return the result"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			todo := onlyTodo(s)
			if todo.PlanID != "" || len(todo.Agents) == 0 || todo.Agents[0].SessionID != worker.SessionID {
				t.Fatalf("expected the existing session without a plan: %+v", todo)
			}
			waitFor(t, "its supervisor Agent", func() bool { return isMemberSupervised(todoNow(s, todo.ID)) })
			started := f.started()
			if len(started) != 1 || started[0]["launcher"] != want.Launcher || started[0]["model"] != want.Model || started[0]["effort"] != want.Effort {
				t.Fatalf("supervisor start = %v, want %+v", started, want)
			}
			cur := todoNow(s, todo.ID)
			if !isMemberSupervised(cur) {
				t.Fatalf("new supervisor was not assigned: %+v", cur.Supervision)
			}
		})
	}
}

// A subtask whose model profile has a supervisor of its own is not supervised with the others, whatever the request's
// supervisor runs on: it stays with Main, until it is given that supervisor itself.
func TestASubtaskWithASupervisorProfileOfItsOwnIsNotShared(t *testing.T) {
	for name, existing := range map[string]ModelTier{
		"another model":  {Launcher: "claude", Model: "review-example", Effort: "high"},
		"the paired one": {Launcher: "project-relay", Model: "review-example", Effort: "high"},
	} {
		t.Run(name, func(t *testing.T) {
			s, f, tiers := dispatchProfile(t)
			ctx := t.Context()
			// The generic and paired supervisors share a launcher, with distinct settings.
			tiers["supervisor"] = ModelTier{Launcher: "project-relay", Model: "general-review-example", Effort: "low"}
			saveTiers(t, s, tiers)
			old := boxAgent("old-supervisor")
			old.Launcher, old.Model, old.Effort = existing.Launcher, existing.Model, existing.Effort
			f.setSessions("box", old)
			parent := onBoxTask(t, s, "parent-worker", "conv1", false, "Return the result")
			if err := s.linkTodoAgentWithSource(ctx, parent.ID, "box", old.SessionID, old.Title, old.Cwd, old.Agent, "", sourceLeader, ""); err != nil {
				t.Fatal(err)
			}
			answer, err := runJSON(t, s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{
				{"title": "Review the result", "prompt": "Read and review the result", "machine": "box", "cwd": "/code/app",
					"tier": "project", "part_of": parent.ID, "supervisor": true, "done_when": []string{"Return the review"}},
				{"title": "Write the notes", "prompt": "Write the release notes", "machine": "box", "cwd": "/code/app",
					"part_of": parent.ID, "done_when": []string{"Notes written"}}}})
			if err != nil {
				t.Fatal(err)
			}
			ref := leaderRef("box", old.SessionID)
			var own, shared Todo
			for _, c := range s.todosWhere(ctx, "*", func(t *Todo) bool { return t.PartOf == parent.ID }) {
				if c.Title == "Review the result" {
					own = c
				} else {
					shared = c
				}
			}
			if supervisorOf(own) != "conv1" || supervisorOf(shared) != ref || supervisorOf(todoNow(s, parent.ID)) != ref {
				t.Fatalf("own %s, shared %s, request %s: %s", supervisorOf(own), supervisorOf(shared), supervisorOf(todoNow(s, parent.ID)), answer)
			}
			waitFor(t, "the workers", func() bool { return len(todoNow(s, own.ID).Agents) == 1 && len(todoNow(s, shared.ID).Agents) == 1 })
			said, err := runJSON(t, s, "conv1", "todo_update", map[string]any{"id": parent.ID, "supervisor": "agent"})
			if err != nil || !strings.Contains(said, "supervises 2 open to-dos") || !strings.Contains(said, "You keep supervising "+own.ID) {
				t.Fatalf("which ones stay is not said: %s %v", said, err)
			}

			choose(t, s, own.ID, taskleader.ByAgent)
			if err := s.startSeat(own.ID); err != nil {
				t.Fatal(err)
			}
			started, want := f.started(), tiers["supervisor-project"]
			if last := started[len(started)-1]; len(started) != 3 || last["launcher"] != want.Launcher || last["model"] != want.Model || last["effort"] != want.Effort {
				t.Fatalf("its own supervisor: %v", started)
			}
			if cur := todoNow(s, own.ID); cur.PartOf != parent.ID || !isMemberSupervised(cur) || supervisorOf(cur) == ref {
				t.Fatalf("the subtask lost its parent or got the wrong supervisor: %+v", cur)
			}
			if supervisorOf(todoNow(s, shared.ID)) != ref || len(toSession(f, TodoAgent{MachineID: "box", SessionID: old.SessionID})) != 0 {
				t.Fatal("the request's supervisor lost a subtask or was told something")
			}
		})
	}
}

func TestIdleModelOverrideCannotUseAnotherProfilesLauncher(t *testing.T) {
	s, f, tiers := dispatchProfile(t)
	idle := boxAgent("existing-supervisor")
	idle.Launcher = "claude"
	f.setSessions("box", idle)
	_, err := runJSON(t, s, "conv1", "agent_send", map[string]any{
		"session_id": idle.SessionID, "text": "", "model": tiers["supervisor-project"].Model, "effort": "high",
	})
	if err == nil || !strings.Contains(err.Error(), "different launcher") || len(modeCalls(f, idle.SessionID)) != 0 {
		t.Fatalf("settings-only cross-launcher change = %v, calls=%v", err, modeCalls(f, idle.SessionID))
	}
}

func TestNewMainReusesTheSameAgentSessionAfterHandover(t *testing.T) {
	s, f := newQuietService(t)
	worker := boxAgent("stable-worker")
	worker.SourceKind, worker.SourceThreadID = proto.SourceRuntime, "existing-native-thread"
	worker.Capabilities = &proto.SessionCapabilities{Send: true}
	f.setSessions("box", worker)
	todo := onBoxTask(t, s, worker.SessionID, "conv1", false, "Return the result")
	setSettings(t, s, func(v *Settings) { v.Main = "next-main" })
	f.setSessions("server", proto.Session{SessionID: "next-main", MachineID: "server", Assistant: true, Status: proto.StatusIdle})
	if got := s.handOverMainTasks(t.Context(), "conv1", "next-main"); got != 1 {
		t.Fatalf("handover moved %d tasks", got)
	}
	if _, err := runJSON(t, s, "next-main", "agent_send", map[string]any{
		"session_id": worker.SessionID, "text": "Continue the same review",
	}); err != nil {
		t.Fatal(err)
	}
	sent := sendsTo(f, "box", worker.SessionID)
	if len(sent) != 1 || sent[0] != "Continue the same review" || len(f.started()) != 0 {
		t.Fatalf("agent was replaced or input was misplaced: sends=%q starts=%v", sent, f.started())
	}
	cur := todoNow(s, todo.ID)
	if cur.Origin != "next-main" || cur.Supervision.Supervisor != "next-main" || cur.Agents[0].SessionID != worker.SessionID {
		t.Fatalf("handover changed the worker binding: %+v", cur)
	}
}

// The first signal of a subtask that chose a supervisor Agent itself starts it on the profile its model tier is paired with.
func TestASubtasksOwnSupervisorStartsOnItsPairedTier(t *testing.T) {
	s, f, tiers := dispatchProfile(t)
	ctx := t.Context()
	parentRun := boxAgent("existing-parent-worker")
	f.setSessions("box", parentRun) // Older inventory identifies the agent type but has no launcher.
	parent := onBoxTask(t, s, parentRun.SessionID, "conv1", false, "Return the result")
	_, err := runJSON(t, s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{{
		"title": "Review the original result", "prompt": "Read the result and return a review", "machine": "box", "cwd": "/code/app",
		"tier": "project", "part_of": parent.ID, "done_when": []string{"Return the review"},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	children := s.todosWhere(ctx, "*", func(t *Todo) bool { return t.PartOf == parent.ID })
	if len(children) != 1 {
		t.Fatalf("planned pieces = %v", children)
	}
	childID := children[0].ID
	waitFor(t, "the child worker link", func() bool { return len(todoNow(s, childID).Agents) == 1 })
	choose(t, s, childID, taskleader.ByAgent)
	if !s.superviseAuto(ctx, superviseSignal{Todo: childID, Kind: sigWorkerStopped}) {
		t.Fatal("automatic supervision did not take the child's signal")
	}
	waitFor(t, "the child's supervisor link", func() bool { return isMemberSupervised(todoNow(s, childID)) })
	started, want := f.started(), tiers["supervisor-project"]
	if len(started) != 2 || started[1]["launcher"] != want.Launcher || started[1]["model"] != want.Model || started[1]["effort"] != want.Effort {
		t.Fatalf("supervisor execution = %v, want %+v", started, want)
	}
	if child := todoNow(s, childID); child.PartOf != parent.ID {
		t.Fatalf("the subtask moved out of its parent: %+v", child)
	}
	if after := todoNow(s, parent.ID); after.Supervision.Supervisor != "conv1" || len(after.Agents) != 1 || after.Agents[0].SessionID != parentRun.SessionID {
		t.Fatalf("the parent was reassigned: %+v", after)
	}
}
