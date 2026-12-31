package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// A task whose agents have all stopped (read-only, #4754): the user's message on its card starts a new agent for it,
// on the same computer, in the same directory with the same launcher, the new Agent reads its task record. Automatic relays never start a replacement.
func TestStoppedTaskGoesOnWithANewAgent(t *testing.T) {
	s, f := newQuietService(t)
	secretary(f)
	ctx := context.Background()
	if _, err := giveTask(t, s, "conv1", "sec00001", "把周报数据拉一下", map[string]any{"title": "拉周报数据"}); err != nil {
		t.Fatal(err)
	}
	todo := onlyTodo(s)
	// Its agent stops: the node lists it read-only.
	f.setSessions("box", proto.Session{SessionID: "sec00001", MachineID: "box", Cwd: "/code/desk", Agent: "claude", Title: "秘书",
		Launcher: "work", PermissionMode: "acceptEdits", LastText: "表格在 /code/desk/out.xlsx",
		Status: proto.StatusOffline, State: proto.StateOffline, UpdatedAt: time.Now(),
		Capabilities: &proto.SessionCapabilities{Read: true, Terminal: true}, ReadOnlyReason: "stopped"})
	sent := len(sentToAgent(f))

	if _, err := s.sendToTask(ctx, todo, "（督办：返工）"); !errors.Is(err, errTaskAgentsStopped) {
		t.Fatalf("rework to a stopped task: %v", err)
	}
	if _, err := s.routeToTaskAs(ctx, "conv1", todo.ID, "接着把环比也算上", "acceptance", nil); err == nil {
		t.Fatal("a relayed answer went to a stopped task")
	}
	f.mu.Lock()
	starts := len(f.starts)
	f.mu.Unlock()
	if starts != 0 || len(sentToAgent(f)) != sent {
		t.Fatalf("Persona's follow-ups started %d agents, sent %d", starts, len(sentToAgent(f))-sent)
	}

	item, err := s.routeToTask(ctx, "conv1", todo.ID, "接着把环比也算上")
	if err != nil {
		t.Fatalf("the user's message: %v", err)
	}
	f.mu.Lock()
	if len(f.starts) != 1 {
		f.mu.Unlock()
		t.Fatalf("started %d agents", len(f.starts))
	}
	start := f.starts[0]
	f.mu.Unlock()
	prompt, _ := start["prompt"].(string)
	if start["cwd"] != "/code/desk" || start["launcher"] != "work" || start["permission_mode"] != "acceptEdits" ||
		!strings.Contains(prompt, "秘书") || !strings.Contains(prompt, "sec00001") ||
		!strings.Contains(prompt, "/code/desk/out.xlsx") || !strings.Contains(prompt, "接着把环比也算上") {
		t.Fatalf("start = %v", start)
	}
	var body struct {
		NewAgent string `json:"new_agent"`
	}
	_ = json.Unmarshal(item.Body, &body)
	if body.NewAgent == "" {
		t.Fatalf("the feed line does not name the new agent: %s", item.Body)
	}
	linked := false
	for _, a := range todoNow(s, todo.ID).Agents {
		linked = linked || a.SessionID == body.NewAgent
	}
	if !linked {
		t.Fatalf("the new agent %s is not on the task: %+v", body.NewAgent, todoNow(s, todo.ID).Agents)
	}
	if len(sentToAgent(f)) != sent {
		t.Fatal("the stopped agent was sent the message")
	}
}

func TestFinishedTaskCardResumesOrHandsOffTheSameRecord(t *testing.T) {
	for _, missingWorktree := range []bool{false, true} {
		name := "archive resumes in place"
		if missingWorktree {
			name = "missing worktree replaces at main checkout"
		}
		t.Run(name, func(t *testing.T) {
			st := todoTestDB(t)
			s, f, task := newSupervisedServiceOn(t, st)
			holdDigests(s)
			worker := task.Agents[0]
			row := workerRow(worker, proto.StatusIdle, time.Now())
			row.Cwd, row.RepoRoot, row.Launcher, row.Agent = "/code/.worktrees/blue", "/code/main", "codex", "codex"
			f.setSessions("box", row)
			if _, err := reviewErr(s, task.ID, acceptEveryCriterion(task)); err != nil {
				t.Fatal(err)
			}
			finished := todoNow(s, task.ID)
			row.Archived, row.Status = true, proto.StatusOffline
			row.Capabilities = &proto.SessionCapabilities{Read: true, StopCause: proto.StopTaskCompleted}
			f.setSessions("box", row)
			f.answerNode("session.info", func(string, json.RawMessage) (any, error) {
				return map[string]any{"stop_cause": proto.StopTaskCompleted}, nil
			})
			f.answerNode("worktree.status", func(string, json.RawMessage) (any, error) {
				return nil, &rpc.Error{Code: proto.CodeNoFolder, Message: "checkout removed"}
			})
			var starts []map[string]any
			f.answerNode(DeviceSessionStart, func(_ string, raw json.RawMessage) (any, error) {
				var args map[string]any
				if err := json.Unmarshal(raw, &args); err != nil {
					return nil, err
				}
				starts = append(starts, args)
				if args["resume_session_id"] == row.SessionID {
					if missingWorktree {
						return nil, &rpc.Error{Code: proto.CodeWorkdirGone, Message: "checkout removed"}
					}
					return map[string]any{"session": row}, nil
				}
				id, _ := args["session_id"].(string)
				if id == "" {
					id = "replacement"
				}
				return map[string]any{"session": proto.Session{MachineID: "box", SessionID: id, Agent: "codex", Cwd: "/code/main"}}, nil
			})

			item, err := s.routeToTask(t.Context(), finished.Origin, task.ID, "Check the new build evidence.")
			if err != nil {
				t.Fatal(err)
			}
			got := todoNow(s, task.ID)
			if got.DoneAt != nil || got.ReopenedAt == nil || got.Title != finished.Title || got.Notes != finished.Notes ||
				got.Supervision == nil || len(got.Supervision.Reviews) != len(finished.Supervision.Reviews) || taskCount(s) != 1 {
				t.Fatalf("task record changed: %+v", got)
			}
			if len(starts) == 0 || starts[0]["resume_session_id"] != row.SessionID {
				t.Fatalf("original Agent was not tried first: %+v", starts)
			}
			stored, err := st.ListAllTodoAgents(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if !missingWorktree {
				if len(starts) != 1 || len(stored) != 1 || newAgentOf(item) != "" {
					t.Fatalf("resume changed the seat: starts=%+v, links=%+v, feed=%s", starts, stored, item.Body)
				}
				return
			}
			replacement := newAgentOf(item)
			if len(starts) != 2 || replacement == "" || s.activeTodoOf("box", replacement) != task.ID || len(stored) != 2 {
				t.Fatalf("replacement did not fill the old seat: starts=%+v, links=%+v, feed=%s", starts, stored, item.Body)
			}
			for _, link := range stored {
				if (link.SessionID == row.SessionID) != (link.ReleasedAt != nil) || link.DismissedAt != nil {
					t.Fatalf("stored membership after seat replacement: %+v", link)
				}
			}
			prompt, _ := starts[1]["prompt"].(string)
			for _, want := range []string{task.ID, row.SessionID, row.Cwd, "a2a_read", "Check the new build evidence."} {
				if !strings.Contains(prompt, want) {
					t.Fatalf("handoff missing %q in %q", want, prompt)
				}
			}
			if starts[1]["cwd"] != row.RepoRoot {
				t.Fatalf("replacement opened in %v, want %s", starts[1]["cwd"], row.RepoRoot)
			}
			f.setSessions("box", proto.Session{MachineID: "box", SessionID: replacement, Cwd: "/code/main", RepoRoot: "/code/main",
				Agent: "codex", Launcher: "codex", Status: proto.StatusOffline,
				Capabilities: &proto.SessionCapabilities{Read: true, StopCause: proto.StopUser}})
			if _, err := s.routeToTask(t.Context(), finished.Origin, task.ID, "Check the figures again."); err != nil {
				t.Fatal(err)
			}
			if len(starts) != 3 {
				t.Fatalf("expected one more replacement: %+v", starts)
			}
			prompt, _ = starts[2]["prompt"].(string)
			if starts[2]["cwd"] != row.RepoRoot || !strings.Contains(prompt, row.Cwd) {
				t.Fatalf("second replacement lost its requested checkout: %+v", starts)
			}

		})
	}
}

func TestTodoIDModelChangeKeepsTaskAndPreviousLink(t *testing.T) {
	for _, finished := range []bool{false, true} {
		name := "open"
		if finished {
			name = "finished"
		}
		t.Run(name, func(t *testing.T) { checkTodoIDModelChange(t, finished) })
	}
}

func checkTodoIDModelChange(t *testing.T, finished bool) {
	e := newThreadEnv(t, nil)
	todo := e.openedTodo()
	if err := e.s.linkTodoAgent(t.Context(), todo.ID, "box", "agent01", todo.Title, "/code/app", "codex"); err != nil {
		t.Fatal(err)
	}
	if finished {
		if ok, err := e.s.autoDoneTodo(t.Context(), todo.ID, "finished", time.Now()); !ok || err != nil {
			t.Fatalf("complete task: %v, %v", ok, err)
		}
	}
	e.sessions("box", proto.Session{MachineID: "box", SessionID: "agent01", Status: proto.StatusIdle,
		Cwd: "/code/app", Launcher: "codex", Agent: "codex", Model: "old-model"})
	args := map[string]any{"tasks": []map[string]any{{"title": todo.Title, "todo_id": todo.ID, "prompt": "Check the new build",
		"done_when": []string{"Record the build result"}, "machine": "box", "cwd": "/code/app", "model": "new-model"}}}
	if _, err := runJSON(t, e.s, "m1", "task_plan", args); err != nil {
		t.Fatal(err)
	}
	old := newAgentOn(t, e, todo.ID)
	got := todoNow(e.s, todo.ID)
	if old.ReleasedAt == nil || old.DismissedAt != nil || got.DoneAt != nil || got.Thread == nil || todoCount(e.s) != 1 {
		t.Fatalf("model change did not keep the task: %+v", got)
	}
	e.f.mu.Lock()
	defer e.f.mu.Unlock()
	if len(e.f.starts) != 1 || e.f.starts[0]["model"] != "new-model" {
		t.Fatalf("expected one launch on the requested model: %+v", e.f.starts)
	}
}

func TestTaskSeatReconcilesLostLaunchAcrossManagerRestart(t *testing.T) {
	st := todoTestDB(t)
	s, f, task := newSupervisedServiceOn(t, st)
	holdDigests(s)
	old := task.Agents[0]
	f.setSessions("box", proto.Session{MachineID: "box", SessionID: old.SessionID, Cwd: "/code/app",
		Agent: "codex", Launcher: "codex", Status: proto.StatusOffline,
		Capabilities: &proto.SessionCapabilities{StopCause: proto.StopUser}})
	var reserved string
	var starts int
	f.answerNode(DeviceSessionStart, func(_ string, raw json.RawMessage) (any, error) {
		var start struct {
			ID string `json:"session_id"`
		}
		if err := json.Unmarshal(raw, &start); err != nil {
			return nil, err
		}
		starts++
		reserved = start.ID
		return nil, relayedDeadline
	})
	if _, err := s.routeToTask(t.Context(), task.Origin, task.ID, "Continue the existing task."); err == nil || reserved == "" {
		t.Fatalf("lost reply: reserved %q, error %v", reserved, err)
	}
	pending, err := st.TaskSeatLaunch(t.Context(), task.ID)
	if err != nil || pending.Agent.SessionID != reserved {
		t.Fatalf("the outstanding launch was lost: %+v, %v", pending, err)
	}

	// The replacement appears after the original Manager has given up on the reply.
	restarted := newServiceOn(t, f, st)
	f.setSessions("box", proto.Session{MachineID: "box", SessionID: reserved, Cwd: "/code/app",
		Agent: "codex", Launcher: "codex", Status: proto.StatusIdle})
	if _, err := restarted.routeToTask(t.Context(), task.Origin, task.ID, "Also check the new evidence."); err != nil {
		t.Fatal(err)
	}
	if starts != 1 || restarted.activeTodoOf("box", reserved) != task.ID ||
		!strings.Contains(toSession2(f, "box", reserved), "new evidence") {
		t.Fatalf("late launch was replayed or not seated: starts=%d, links=%+v", starts, todoNow(restarted, task.ID).Agents)
	}
	if pending, err := st.TaskSeatLaunch(t.Context(), task.ID); err != nil || pending.Agent.SessionID != "" {
		t.Fatalf("resolved seat launch left a pending record: %+v, %v", pending, err)
	}
}

func TestTaskSeatRespectsRequestedDerivedRole(t *testing.T) {
	e := newThreadEnv(t, nil)
	todo := e.openedTodo()
	if err := e.s.linkTodoAgent(t.Context(), todo.ID, "box", "agent01", todo.Title, "/code/app", "codex"); err != nil {
		t.Fatal(err)
	}
	e.sessions("box", proto.Session{MachineID: "box", SessionID: "agent01", Status: proto.StatusIdle,
		Cwd: "/code/app", Agent: "codex"})
	id := saveStoredPlan(t, e.s, "m1", PlanTask{Title: todo.Title, Prompt: "Verify using a restricted role",
		Cwd: "/code/app", Machine: "box", ReuseTodo: todo.ID, AssignedRole: "restricted"})
	if _, err := dispatchStoredPlan(t.Context(), e.s, id); err != nil {
		t.Fatal(err)
	}
	old := newAgentOn(t, e, todo.ID)
	if old.Active() || strings.Contains(toSession2(e.f, "box", "agent01"), "restricted role") {
		t.Fatalf("restricted work reached the previous role: %+v", old)
	}
	for _, occupant := range todoNow(e.s, todo.ID).Agents {
		if occupant.Active() {
			role, err := e.s.roles.Of(t.Context(), occupant.MachineID, occupant.SessionID)
			if err != nil || role != "restricted" {
				t.Fatalf("replacement role = %q, %v", role, err)
			}
		}
	}
}

func TestTaskSeatRespectsPrerequisitesOfFinishedCard(t *testing.T) {
	s, f, task := newSupervisedServiceOn(t, todoTestDB(t))
	holdDigests(s)
	ctx := t.Context()
	dependency, err := s.createTaskTodo(ctx, "Build the release", "", task.Origin, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.autoDoneTodo(ctx, dependency.ID, "built", time.Now()); !ok || err != nil {
		t.Fatalf("finish prerequisite: %v, %v", ok, err)
	}
	if _, err := s.editTodo(ctx, task.ID, managerstore.TodoEdit{After: &[]string{dependency.ID}}); err != nil {
		t.Fatal(err)
	}
	workerReportedDone(t, s, task.ID)
	if _, err := reviewErr(s, task.ID, acceptEveryCriterion(task)); err != nil {
		t.Fatal(err)
	}
	old := task.Agents[0]
	f.setSessions("box", proto.Session{MachineID: "box", SessionID: old.SessionID, Cwd: "/code/app",
		Agent: "codex", Launcher: "codex", Status: proto.StatusOffline,
		Capabilities: &proto.SessionCapabilities{StopCause: proto.StopUser}})
	line, err := s.routeToTask(ctx, task.Origin, task.ID, "Check the release once more.")
	if err != nil || newAgentOf(line) == "" {
		t.Fatalf("card reply did not replace its Agent: %s, %v", line.Body, err)
	}
	got := todoNow(s, task.ID)
	if got.DoneAt != nil || len(got.After) != 1 || got.After[0] != dependency.ID {
		t.Fatalf("reopened task lost its prerequisite: %+v", got)
	}
}

func TestReworkReplacementReceiptSurvivesLostLaunchReply(t *testing.T) {
	db := todoTestDB(t)
	s, f, task := newSupervisedServiceOn(t, db)
	holdDigests(s)
	requestTestIdle(t, s)
	old := task.Agents[0]
	f.setSessions("box", proto.Session{MachineID: "box", SessionID: old.SessionID, Cwd: "/code/app", Agent: "codex", Launcher: "codex", Status: proto.StatusOffline, Capabilities: &proto.SessionCapabilities{StopCause: proto.StopUser}})
	var start struct {
		Session string `json:"session_id"`
		Input   string `json:"client_msg_id"`
	}
	f.answerNode(DeviceSessionStart, func(_ string, raw json.RawMessage) (any, error) {
		if err := json.Unmarshal(raw, &start); err != nil {
			return nil, err
		}
		return nil, relayedDeadline
	})
	before := len(taskStartMachines(f))
	if _, err := reviewErr(s, task.ID, reworkOneGap(task.ID, "Check the latest result")); err == nil {
		t.Fatal("lost launch reply was confirmed")
	}
	v := storedReworkLedger(t, s, task.ID)
	launch, err := db.TaskSeatLaunch(t.Context(), task.ID)
	if err != nil || start.Session == "" || start.Input == "" || launch.LaunchID != start.Input || v.LastReview().Handoff.ID != start.Input || v.Round != 0 {
		t.Fatalf("launch %+v, input %+v, review %+v, err %v", launch, start, v.LastReview(), err)
	}
	f.setSessions("box", proto.Session{MachineID: "box", SessionID: start.Session, Cwd: "/code/app", Agent: "codex", Launcher: "codex", Status: proto.StatusIdle})
	restarted := newServiceOn(t, f, db)
	if err := restarted.ensureTodosLoaded(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Loading must leave the reservation to the Manager's seat settlement pass.
	restarted.settleSeatLaunches(t.Context())
	got := storedReworkLedger(t, restarted, task.ID)
	if got.Round != 1 || len(got.Reviews) != 1 || got.LastReview().Handoff.Session != start.Session || len(taskStartMachines(f)) != before+1 || sessionSends(f) != 0 {
		t.Fatalf("replacement: %+v, starts %d, sends %d", got.LastReview(), len(taskStartMachines(f))-before, sessionSends(f))
	}
	requireSeat(t, restarted, db, task.ID, old.SessionID, start.Session)
}

func TestExpiredReworkReservationSettlesOnExplicitRetry(t *testing.T) {
	ctx, db := t.Context(), todoTestDB(t)
	s, f, task := newSupervisedServiceOn(t, db)
	holdDigests(s)
	requestTestIdle(t, s)
	old := task.Agents[0]
	args := reworkOneGap(task.ID, "Verify the result")
	f.setSessions("box", proto.Session{MachineID: "box", SessionID: old.SessionID, Cwd: "/code/app", Agent: "codex", Launcher: "codex", Status: proto.StatusOffline, Capabilities: &proto.SessionCapabilities{StopCause: proto.StopUser}})
	f.answerNode(DeviceSessionStart, func(string, json.RawMessage) (any, error) { return nil, relayedDeadline })
	if _, err := reviewErr(s, task.ID, args); err == nil {
		t.Fatal("lost launch reply was confirmed")
	}
	launch, err := db.TaskSeatLaunch(ctx, task.ID)
	if err != nil || launch.Agent.SessionID == "" {
		t.Fatalf("launch %+v, %v", launch, err)
	}
	agent := proto.Session{MachineID: "box", SessionID: launch.Agent.SessionID, Cwd: "/code/app", Agent: "codex", Status: proto.StatusIdle}
	f.setSessions("box", agent)
	// The first Manager linked the replacement but never recorded the round.
	_, pt, err := s.launchedTask(ctx, todoNow(s, task.ID), launch, agent)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.linkPlanAgent(ctx, pt, "box", agent.SessionID, true); err != nil {
		t.Fatal(err)
	}
	if err := db.EndTaskSeatLaunch(ctx, launch); err != nil {
		t.Fatal(err)
	}
	launch.CanSettleAt = time.Now().Add(-seatSettleWindow - time.Minute)
	if err := db.BeginTaskSeatLaunch(ctx, launch); err != nil {
		t.Fatal(err)
	}
	restarted := newServiceOn(t, f, db)
	setSettings(t, restarted, func(cfg *Settings) { cfg.Main = "conv1" })
	holdDigests(restarted)
	restarted.settleSeatLaunches(ctx)
	before := len(taskStartMachines(f))
	if _, err := reviewErr(restarted, task.ID, args); err != nil {
		t.Fatal(err)
	}
	v := storedReworkLedger(t, restarted, task.ID)
	if v.Round != 1 || len(v.Reviews) != 1 || v.LastReview().Handoff.Session != agent.SessionID || len(taskStartMachines(f)) != before || sessionSends(f) != 0 {
		t.Fatalf("expired launch replayed: %+v", v.Reviews)
	}
	requireSeat(t, restarted, db, task.ID, old.SessionID, agent.SessionID)
}

func TestPreparedReplacementKeepsTheReworkInput(t *testing.T) {
	ctx, db := t.Context(), todoTestDB(t)
	s, f := newQuietServiceOn(t, db)
	holdDigests(s)
	task, err := s.createTodo(ctx, "Release", "Review the result", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	const input = "rework-input"
	if _, _, err := s.updateSupervision(ctx, task.ID, func(v *Supervision) bool {
		v.Supervisor, v.State = "conv1", reviewRework
		v.Reviews = []TaskReview{{Verdict: reviewRework, At: time.Now(), Round: 1, Handoff: &supervision.TaskHandoff{ID: input, Machine: "box", Session: "old"}}}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	task = todoNow(s, task.ID)
	pt := PlanTask{TodoID: task.ID, ReuseTodo: task.ID, Role: roleLeader, Title: task.Title}
	pt.seatLaunch.LaunchID = input
	if err := s.prepareTaskSession(ctx, &pt, "box", map[string]any{"prompt": "Verify the result"}, "managed-", false); err != nil {
		t.Fatal(err)
	}
	b := pt.preparedSession
	if b.Intent.ID != input || b.LaunchID == input || b.LaunchID != b.LogicalID {
		t.Fatalf("wrong binding: %+v", b)
	}
	agent := proto.Session{MachineID: "box", SessionID: b.LogicalID, Agent: "codex", Status: proto.StatusIdle}
	f.setSessions("box", agent)
	launch := s.seatLaunchRecord(ctx, pt, "box", agent.SessionID, agent.Agent)
	if err := db.BeginTaskSeatLaunch(ctx, launch); err != nil {
		t.Fatal(err)
	}
	// The prepared input was accepted before the Manager recorded the rework round.
	b.State, b.NativeID = assistantwire.SessionAccepted, agent.SessionID
	if err := db.UpdateTaskSession(ctx, *b, assistantwire.SessionPrepared); err != nil {
		t.Fatal(err)
	}
	if err := s.fillLaunchedSeat(ctx, task, launch, agent); err != nil {
		t.Fatal(err)
	}
	v := storedReworkLedger(t, s, task.ID)
	if v.Round != 1 || v.LastReview().Handoff.ID != input || v.LastReview().Handoff.Session != agent.SessionID || sessionSends(f) != 0 || len(f.sentOnce) != 0 {
		t.Fatalf("lost or repeated the prepared input: %+v", v.LastReview())
	}
}
