package assistant

import (
	"strings"
	"testing"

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
			_, err := runJSON(t, s, "conv1", "agent_send", map[string]any{
				"session_id": worker.SessionID, "text": "Check the result",
				"task": map[string]any{"title": "Check the result", "supervisor": true, "done_when": []string{"Return the result"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			todo := onlyTodo(s)
			if todo.PlanID != "" || len(todo.Agents) != 1 || todo.Agents[0].SessionID != worker.SessionID {
				t.Fatalf("expected the existing session without a plan: %+v", todo)
			}
			// Read the current tier at dispatch time even if its model changed after adoption.
			want := tiers[tc.supervisorTier]
			want.Model = "current-example"
			tiers[tc.supervisorTier] = want
			saveTiers(t, s, tiers)
			if err := s.attachSupervisor(todo.ID, todo.ID, "conv1"); err != nil {
				t.Fatal(err)
			}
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

func TestPlanPieceUsesOnlyACompatibleSupervisorAndKeepsItsParent(t *testing.T) {
	for _, tc := range []struct {
		name     string
		existing ModelTier
		reuse    bool
	}{
		{"different launcher", ModelTier{Launcher: "claude", Model: "review-example", Effort: "high"}, false},
		{"different model", ModelTier{Launcher: "project-relay", Model: "general-review-example", Effort: "high"}, false},
		{"different effort", ModelTier{Launcher: "project-relay", Model: "review-example", Effort: "low"}, false},
		{"matching settings", ModelTier{Launcher: "project-relay", Model: "review-example", Effort: "high"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) { checkPieceSupervisor(t, tc.existing, tc.reuse) })
	}
}

func checkPieceSupervisor(t *testing.T, existing ModelTier, reuse bool) {
	t.Helper()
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
	ref := leaderRef("box", old.SessionID)
	if _, _, err := s.updateSupervision(ctx, parent.ID, func(v *Supervision) bool {
		v.Supervisor, v.Above = ref, "conv1"
		return true
	}); err != nil {
		t.Fatal(err)
	}
	_, err := runJSON(t, s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{{
		"title": "Review the result", "prompt": "Read and review the result", "machine": "box", "cwd": "/code/app",
		"tier": "project", "part_of": parent.ID, "supervisor": true, "done_when": []string{"Return the review"},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	children := s.todosWhere(ctx, "*", func(t *Todo) bool { return t.PartOf == parent.ID })
	want := "conv1"
	if reuse {
		want = ref
	}
	if len(children) != 1 || children[0].Supervision == nil || children[0].Supervision.Supervisor != want {
		t.Fatalf("piece supervision = %+v, want %s", children, want)
	}
	child := children[0]
	waitFor(t, "the child worker", func() bool { return len(todoNow(s, child.ID).Agents) == 1 })
	if want == ref {
		if len(f.started()) != 1 || f.started()[0]["launcher"] != existing.Launcher {
			t.Fatalf("compatible supervisor was not reused: %v", f.started())
		}
		return
	}
	if root := s.requestOf(ctx, todoNow(s, child.ID), "conv1"); root.ID != child.ID {
		t.Fatalf("automatic supervision walked across the incompatible boundary: %s", root.ID)
	}
	if err := s.attachSupervisor(child.ID, child.ID, "conv1"); err != nil {
		t.Fatal(err)
	}
	started := f.started()
	if len(started) != 2 || started[0]["launcher"] != "project-relay" || started[0]["model"] != "worker-example" ||
		started[1]["launcher"] != "project-relay" || started[1]["model"] != "review-example" || started[1]["effort"] != "high" {
		t.Fatalf("worker and supervisor starts: %v", started)
	}
	if cur := todoNow(s, child.ID); cur.PartOf != parent.ID || !isMemberSupervised(cur) || cur.Supervision.Supervisor == ref {
		t.Fatalf("piece lost its parent or gained the wrong supervisor: %+v", cur)
	}
	if cur := todoNow(s, parent.ID); cur.Supervision.Supervisor != ref || len(toSession(f, TodoAgent{MachineID: "box", SessionID: old.SessionID})) != 0 {
		t.Fatalf("the old supervisor or its assignment changed: %+v", cur.Supervision)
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

func TestAutomaticSupervisorStartsOnTheChildsPairedTierWithAnUnknownParentLauncher(t *testing.T) {
	s, f, tiers := dispatchProfile(t)
	ctx := t.Context()
	parentRun := boxAgent("existing-parent-worker")
	f.setSessions("box", parentRun) // Older inventory identifies the agent type but has no launcher.
	parent := onBoxTask(t, s, parentRun.SessionID, "conv1", false, "Return the result")
	_, err := runJSON(t, s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{{
		"title": "Review the original result", "prompt": "Read the result and return a review", "machine": "box", "cwd": "/code/app",
		"tier": "project", "part_of": parent.ID, "supervisor": true, "done_when": []string{"Return the review"},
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
	if !s.superviseAuto(ctx, s.settings(ctx), superviseSignal{Todo: childID, Kind: sigWorkerStopped}) {
		t.Fatal("automatic supervision did not take the child's signal")
	}
	waitFor(t, "the supervisor session.start", func() bool { return len(f.started()) >= 2 })
	started, want := f.started(), tiers["supervisor-project"]
	if len(started) != 2 || started[1]["launcher"] != want.Launcher || started[1]["model"] != want.Model || started[1]["effort"] != want.Effort {
		t.Fatalf("supervisor execution = %v/%v/%v (%d total starts), want %s/%s/%s",
			started[1]["launcher"], started[1]["model"], started[1]["effort"], len(started), want.Launcher, want.Model, want.Effort)
	}
	waitFor(t, "the child's supervisor link", func() bool { return isMemberSupervised(todoNow(s, childID)) })
	if child := todoNow(s, childID); child.PartOf != parent.ID {
		t.Fatalf("the subtask moved out of its parent: %+v", child)
	}
	if after := todoNow(s, parent.ID); after.Supervision.Supervisor != "conv1" || len(after.Agents) != 1 || after.Agents[0].SessionID != parentRun.SessionID {
		t.Fatalf("the parent was reassigned: %+v", after)
	}
}

// attachSupervisor gives the request root a supervisor Agent (the one it has, else a new one) and moves the ledgers of
// the to-dos it takes over to it (adoptUnder). It fails when trigger, the to-do whose signal asked, stays with above.
func (s *Service) attachSupervisor(rootID, triggerID, above string) error {
	return s.attachSupervisorFrom(rootID, triggerID, above, above)
}
