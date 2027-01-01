package assistant

import (
	"strings"
	"testing"
	"testing/synctest"

	"github.com/shannon0321/jarvis/server/internal/assistant/taskleader"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func dispatchProfile(t *testing.T) (*Service, *fakeHub, map[string]ModelTier) {
	t.Helper()
	s, f := newQuietServiceOn(t, todoTestDB(t))
	return s, f, setDispatchTiers(t, s, f)
}

func setDispatchTiers(t *testing.T, s *Service, f *fakeHub) map[string]ModelTier {
	t.Helper()
	tiers := map[string]ModelTier{
		"simple":             {Launcher: "claude", Model: "personal-example", Effort: "high"},
		"project":            {Launcher: "project-relay", Model: "worker-example", Effort: "high"},
		"supervisor-project": {Launcher: "project-relay", Model: "review-example", Effort: "high"},
	}
	saveTiers(t, s, tiers)
	f.mu.Lock()
	f.zshrc = map[string][]proto.Launcher{"box": {{Name: "claude", Source: "path"}, {Name: "project-relay", Source: "zshrc"}}}
	f.mu.Unlock()
	return tiers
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
			// A dedicated pair follows the current profile. Unpaired work keeps its actual launch.
			want := tiers[tc.supervisorTier]
			want.Model = "current-example"
			tiers[tc.supervisorTier] = want
			saveTiers(t, s, tiers)
			if tc.workerTier == "simple" {
				want.Model = worker.Model
			}
			_, err := giveTask(t, s, "conv1", worker.SessionID, "Check the result", map[string]any{"title": "Check the result", "supervisor": true, "done_when": []string{"Return the result"}})
			if err != nil {
				t.Fatal(err)
			}
			todo := onlyTodo(s)
			if len(todo.Agents) == 0 || todo.Agents[0].SessionID != worker.SessionID {
				t.Fatalf("expected the existing session: %+v", todo)
			}
			reviewWaits(t, s, todo.ID) // a supervisor Agent starts once there is something to judge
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

func TestIncompatiblePairedSupervisorStaysWithMain(t *testing.T) {
	for name, existing := range map[string]ModelTier{
		"another launcher": {Launcher: "claude", Model: "review-example", Effort: "high"},
		"another model":    {Launcher: "project-relay", Model: "general-review-example", Effort: "high"},
		"another effort":   {Launcher: "project-relay", Model: "review-example", Effort: "low"},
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
			for _, kind := range []string{sigWorkerStopped, sigWorkerInput, sigTodoReady, sigWorkerFault} {
				g := s.currentSupervisorSignal(superviseSignal{Todo: own.ID, Kind: kind, Report: "blocked"})
				if _, _, attached := s.supervisorRoute(g); g.To != "conv1" || attached {
					t.Fatalf("paired work delivered to the wrong supervisor: %+v", g)
				}
			}
			checkPlanSupervisor(t, answer, own.ID, "You supervise this task")
			checkPlanSupervisor(t, answer, shared.ID, "A supervisor Agent supervises this task")
			waitFor(t, "the workers", func() bool { return len(todoNow(s, own.ID).Agents) == 1 && len(todoNow(s, shared.ID).Agents) == 1 })
			lead, _ := supervisorAgentOf(s, parent.ID)
			if got := leadCall(s, lead, "agent_read", map[string]any{"todo_id": own.ID}); !got.IsError || !strings.Contains(resultText(got), "not one of your workers") {
				t.Fatalf("an incompatible supervisor reached the worker: %s", resultText(got))
			}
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

func checkPlanSupervisor(t *testing.T, answer, id, want string) {
	t.Helper()
	for line := range strings.SplitSeq(answer, "\n") {
		if strings.Contains(line, "→ todo "+id+" ") && strings.Contains(line, want) && !strings.Contains(answer, "supervises them") {
			return
		}
	}
	t.Errorf("expected %q for %s in %s", want, id, answer)
}

func supervisorDispatchService(t *testing.T) (*Service, *fakeHub) {
	t.Helper()
	f := newFakeHub().withMachine()
	f.ownModels, f.known["conv1"] = true, true
	f.setSessions("server", proto.Session{MachineID: "server", SessionID: "conv1", Assistant: true, Status: proto.StatusIdle})
	f.setSessions("box")
	s := newServiceOn(t, f, todoTestDB(t))
	setSettings(t, s, func(v *Settings) { v.Main = "conv1" })
	return s, f
}

// holdSessionStarts releases one start per send and all remaining starts on close.
func holdSessionStarts(f *fakeHub) chan struct{} {
	start := make(chan struct{}, 1)
	f.mu.Lock()
	f.beforeNodeCall = map[string]func(){DeviceSessionStart: func() { <-start }}
	f.mu.Unlock()
	return start
}

func TestPairedSupervisorCandidatesRespectTheRootProfile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := supervisorDispatchService(t)
		tiers := setDispatchTiers(t, s, f)
		worker := boxAgent("parent-worker")
		worker.Launcher = tiers["simple"].Launcher
		f.setSessions("box", worker)
		root := onBoxTask(t, s, worker.SessionID, "conv1", false, "Check the package")
		var tasks []map[string]any
		for _, name := range []string{"build", "test", "docs", "report"} {
			tasks = append(tasks, part(root.ID, name, map[string]any{"tier": "project"}))
		}
		answer := pieceTool(t, s, "conv1", "task_plan", map[string]any{"tasks": tasks})
		synctest.Wait()
		if todoNow(s, root.ID).SupervisorChoice != "" || len(seatNotices(s, "conv1")) != 0 || f.agentCount() != 4 {
			t.Fatalf("incompatible workers triggered automatic supervision: %s", answer)
		}
		choose(t, s, root.ID, taskleader.ByAgent)
		answer = pieceTool(t, s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{
			part(root.ID, "qualified", map[string]any{"model": "project-relay/worker-example"}),
		}})
		synctest.Wait()
		child := mustTodo(t, s, "qualified")
		checkPlanSupervisor(t, answer, child.ID, "You supervise this task")
		if supervisorOf(child) != "conv1" || strings.Contains(answer, "supervisor Agent") {
			t.Fatalf("a mismatched supervisor was promised: %s", answer)
		}
	})
}

func TestPairedSupervisorSharesFollowUpAndTakesItBackWithoutRestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := supervisorDispatchService(t)
		tiers := setDispatchTiers(t, s, f)
		root := createRequestAndPiece(t, s, "conv1", "Publish notes", "", "", nil)
		plan := func(title string, more map[string]any) (Todo, string) {
			t.Helper()
			more["title"], more["tier"], more["prompt"] = title, "project", "Check the release notes"
			args := briefTask(more)
			args["part_of"] = root.ID
			answer := pieceTool(t, s, "conv1", "task_plan", args)
			synctest.Wait()
			return mustTodo(t, s, title), answer
		}
		// Hold both starts so the receipt precedes the worker binding, then let only the worker bind.
		start := holdSessionStarts(f)
		queued, initial := plan("Draft notes", map[string]any{"supervisor": true})
		started, err := s.loadPlan(t.Context(), queued.PlanID)
		start <- struct{}{}
		synctest.Wait()
		prior := todoNow(s, queued.ID)
		_, seated := supervisorAgentOf(s, root.ID)
		close(start)
		synctest.Wait()
		if err != nil {
			t.Fatal(err)
		}
		checkPlanSupervisor(t, initial, queued.ID, "You supervise this task")
		if len(queued.Agents) != 0 || supervisorOf(queued) != "conv1" || !strings.Contains(initial, "supervisor Agent is pending") ||
			!strings.Contains(initial, "Main directly supervises 1 open piece") {
			t.Fatalf("queued owner %q, agents %v: %s", supervisorOf(queued), queued.Agents, initial)
		}
		if len(prior.Agents) != 1 || seated || supervisorOf(prior) != "conv1" {
			t.Fatalf("worker binding changed supervision: owner %q, seated %v, agents %v", supervisorOf(prior), seated, prior.Agents)
		}
		lead, active := supervisorAgentOf(s, root.ID)
		ref := leaderRef(lead.MachineID, lead.SessionID)
		if !active || supervisorOf(todoNow(s, prior.ID)) != ref {
			t.Fatalf("paired supervisor %q did not take over the worker", ref)
		}
		// Project the same dispatch if its supervisor finished starting before the receipt.
		receipt, _ := s.planReceipts(t.Context(), "conv1", started, nil, nil)
		confirmed := prompts.RenderPlanReceipt(receipt)
		checkPlanSupervisor(t, confirmed, prior.ID, "A supervisor Agent supervises this task")
		if strings.Contains(confirmed, "pending") || !strings.Contains(confirmed, "Main directly supervises 0 open piece") {
			t.Fatalf("confirmed handoff: %s", confirmed)
		}
		// The session inventory has not caught up with the successful start.
		if err := s.startSeat(root.ID); err != nil {
			t.Fatal(err)
		}
		starts, want := f.started(), tiers["supervisor-project"]
		if len(starts) != 2 || starts[1]["launcher"] != want.Launcher || starts[1]["model"] != want.Model || starts[1]["effort"] != want.Effort || supervisorOf(todoNow(s, prior.ID)) != ref {
			t.Fatalf("initial worker did not keep its paired supervisor: %q, starts %v", ref, starts)
		}
		row := boxAgent(lead.SessionID)
		row.Launcher, row.Model, row.Effort = starts[1]["launcher"].(string), starts[1]["model"].(string), starts[1]["effort"].(string)
		f.setSessions("box", row, boxAgent(prior.Agents[0].SessionID))
		child, answer := plan("Verify notes", map[string]any{"supersedes": prior.ID, "on_done": "wake"})
		if child.PartOf != root.ID || s.successorOf(prior.ID) != child.ID || supervisorOf(child) != ref || len(child.Agents) != 1 {
			t.Fatalf("follow-up %s under %s supervised by %q, want %q: %s", child.ID, child.PartOf, supervisorOf(child), ref, answer)
		}
		checkPlanSupervisor(t, answer, child.ID, "A supervisor Agent supervises this task")
		f.setSessions("box", row, boxAgent(child.Agents[0].SessionID))
		read := func() proto.ToolResult { return leadCall(s, lead, "agent_read", map[string]any{"todo_id": child.ID}) }
		if res := read(); res.IsError {
			t.Fatal(resultText(res))
		}
		if res := leadCall(s, lead, "agent_send", map[string]any{"todo_id": child.ID, "text": "Check the version"}); res.IsError {
			t.Fatal(resultText(res))
		}
		synctest.Wait()
		if !strings.Contains(toSession(f, child.Agents[0]), "Check the version") {
			t.Fatal("the worker did not receive the supervisor's message")
		}
		update := func(choice string) string {
			t.Helper()
			said := pieceTool(t, s, "conv1", "todo_update", map[string]any{"id": child.ID, "supervisor": choice})
			synctest.Wait()
			return said
		}
		update("main")
		if supervisorOf(todoNow(s, child.ID)) != "conv1" || !read().IsError {
			t.Fatal("Main did not take back supervision")
		}
		said := update("parent")
		cur := todoNow(s, child.ID)
		if supervisorOf(cur) != ref || !strings.Contains(said, "supervises 1 open to-do") || read().IsError ||
			f.agentCount() != 3 || len(cur.Agents) != 1 || cur.Agents[0].SessionID != child.Agents[0].SessionID {
			t.Fatalf("parent handoff: %s, supervisor %q, agents %+v", said, supervisorOf(cur), cur.Agents)
		}
		s.reviewStoppedWorkers(t.Context(), cur)
		leadAccepts(t, s, lead, child.ID)
		if todoNow(s, child.ID).DoneAt == nil {
			t.Fatal("the supervisor did not close the reviewed subtask")
		}
	})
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
