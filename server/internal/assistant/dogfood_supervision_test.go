package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/conditions"
	"github.com/shannon0321/jarvis/server/internal/assistant/repository"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestScheduledAndRoomReviewsLeaveRootDecisionsToMain(t *testing.T) {
	for _, origin := range []string{OriginTask, OriginRoom} {
		for _, shape := range []string{"leaf", "root", "child added during review"} {
			t.Run(origin+"/"+shape, func(t *testing.T) {
				ctx := t.Context()
				st := newMemRepoStore()
				s, f := newQuietServiceOn(t, st)
				const owner = "side"
				f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle},
					proto.Session{SessionID: owner, MachineID: "server", Assistant: true, Status: proto.StatusIdle})
				s.originSet(ctx, "server", owner, origin, "routine", "")
				root := createRequestAndPiece(t, s, owner, "Verify release", "", "", nil)
				if err := s.superviseTodo(ctx, root.ID, owner, []string{"Tests passed"}, 0, "plan"); err != nil {
					t.Fatal(err)
				}
				addChild := func() {
					child := createRequestAndPiece(t, s, owner, "Run tests", "", root.ID, nil)
					if _, err := s.editTodo(ctx, child.ID, dbTodoDoneEdit(true)); err != nil {
						t.Fatal(err)
					}
				}
				switch shape {
				case "root":
					addChild()
				case "child added during review":
					// Delivery is checked between admission and the ledger write.
					bindRepos(st, root.ID, "o/r")
					if _, err := st.SetTodoRepositoryLinks(ctx, root.ID, "repo_o_r", repository.LinksInput{Links: []repository.LinkInput{{URL: "https://github.com/o/r/issues/9"}}}); err != nil {
						t.Fatal(err)
					}
					s.issueForge = testIssueState(func(context.Context, string, int) (string, error) {
						addChild()
						return "closed", nil
					})
				}
				args := acceptEveryCriterion(todoNow(s, root.ID))
				_, err := runJSON(t, s, owner, "task_review", args)
				got := todoNow(s, root.ID)
				switch shape {
				case "leaf":
					if err != nil || got.DoneAt == nil {
						t.Fatalf("owner could not accept its leaf: %v", err)
					}
				case "child added during review":
					if err == nil || !strings.Contains(err.Error(), "review authority changed") || got.DoneAt != nil || len(got.Supervision.Reviews) != 0 {
						t.Fatalf("stale acceptance: closed=%v reviews=%d err=%v", got.DoneAt != nil, len(got.Supervision.Reviews), err)
					}
				case "root":
					if err != nil || got.DoneAt != nil || !got.AwaitingMain() {
						t.Fatalf("root: closed=%v awaiting Main=%v err=%v", got.DoneAt != nil, got.AwaitingMain(), err)
					}
					cfg := s.settings(ctx)
					signal := s.mainCloseoutSignal(ctx, got, *got.Supervision.LastReview())
					if s.closeoutTarget(ctx, got) != cfg.Main || s.routeTo(ctx, cfg, signal, nil) != cfg.Main || s.recheckDigestTo(ctx, cfg, signal) != cfg.Main {
						t.Fatal("the displayed reviewer, initial delivery and queued delivery must all point to Main")
					}
					if _, err := runJSON(t, s, "conv1", "task_review", args); err != nil || todoNow(s, root.ID).DoneAt == nil {
						t.Fatalf("Main could not accept the root: %v", err)
					}
				}
			})
		}
	}
}

func TestScheduledConversationAgentSendAndTaskPlanKeepSupervisionOutOfMain(t *testing.T) {
	ctx := context.Background()
	s, f := newQuietService(t)
	sched := proto.Session{SessionID: "sched-conv-1", MachineID: "server", Assistant: true, Agent: "codex", Status: proto.StatusIdle}
	f.known[sched.SessionID] = true
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle}, sched)
	s.originSet(ctx, "server", sched.SessionID, OriginTask, "routine-1", "")
	secretary(f)

	// 1. agent_send(..., task=...) from a scheduled non-main conversation assigns supervision to that conversation.
	res, err := giveTask(t, s, sched.SessionID, "sec00001", "Run the nightly health check", map[string]any{"title": "Nightly check", "done_when": []string{"Report posted"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res, "main conversation") {
		t.Fatalf("scheduled conversation told Main supervises its task: %s", res)
	}
	todo := onlyTodo(s)
	if todo.Origin != sched.SessionID || todo.Supervision == nil || todo.Supervision.Supervisor != sched.SessionID || todo.Supervision.SupervisorSource != "plan" {
		t.Fatalf("scheduled agent_send todo = %+v, supervision = %+v", todo, todo.Supervision)
	}

	// check_due, worker_stopped, worker_input, worker_fault, and ready_for_main_closeout all route back to sched-conv-1.
	now := time.Now().UTC()
	dueAt := now.Add(-time.Minute)
	if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool {
		v.NextCheckAt = &dueAt
		return true
	}); err != nil {
		t.Fatal(err)
	}
	cur := todoNow(s, todo.ID)
	s.signal(superviseSignal{Todo: todo.ID, Kind: sigCheckDue, Key: supervisionCheckKey(cur.Supervision, cur), At: now})
	s.signal(superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "turn-stop-1", Detail: "Checks finished", At: now})
	s.signal(superviseSignal{Todo: todo.ID, Kind: sigWorkerInput, Report: "question", Key: "ask-1", Detail: "Need clarification", At: now})
	s.workerTurnFault(ctx, cur, "box", "sec00001", "Upstream error")
	s.sendDigest(ctx)
	waitFor(t, "scheduled conversation received supervision signals", func() bool {
		joined := strings.Join(f.noticesTo(sched.SessionID), "\n")
		return strings.Contains(joined, sigCheckDue) && strings.Contains(joined, sigWorkerStopped) &&
			strings.Contains(joined, sigWorkerInput) && strings.Contains(joined, sigWorkerFault)
	})
	if got := f.noticesTo("conv1"); len(got) != 0 {
		t.Fatalf("main conversation received non-main supervision signals: %q", got)
	}

	// ready_for_main_closeout routes back to the owning scheduled conversation while it is alive,
	// and the owning scheduled conversation can accept/close it directly without polluting Main.
	review := TaskReview{Verdict: sigMainCloseout, At: now, By: "hub", Checks: []assistantwire.ReviewCheck{{Criterion: "Report posted", Evidence: "verified"}}}
	if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool {
		v.State = supervision.MainCloseout
		v.Reviews = append(v.Reviews, review)
		v.Control.Closeout = supervision.NewCloseout(sched.SessionID, v.SpecRev, "", nil)
		return true
	}); err != nil {
		t.Fatal(err)
	}
	s.signal(superviseSignal(supervision.CloseoutSignal(todo.ID, review)))
	s.sendDigest(ctx)
	waitFor(t, "scheduled conversation received closeout signal", func() bool {
		return strings.Contains(strings.Join(f.noticesTo(sched.SessionID), "\n"), sigMainCloseout)
	})
	if got := f.noticesTo("conv1"); len(got) != 0 {
		t.Fatalf("main conversation received non-main closeout signal: %q", got)
	}
	if _, err := runJSON(t, s, sched.SessionID, "task_review", map[string]any{
		"todo_id": todo.ID,
		"accept":  map[string]any{"evidence": []map[string]any{{"criterion": 1, "proof": "verified by routine"}}},
	}); err != nil {
		t.Fatalf("scheduled owner closeout review failed: %v", err)
	}
	waitFor(t, "scheduled owner closed its own task", func() bool {
		return todoNow(s, todo.ID).DoneAt != nil
	})
	if got := f.noticesTo("conv1"); len(got) != 0 {
		t.Fatalf("main conversation received notice from scheduled closeout: %q", got)
	}

	// 2. task_plan from a scheduled conversation also isolates supervision from Main until the owner is deleted.
	raw, _ := json.Marshal(map[string]any{"tasks": []map[string]any{{
		"title": "Routine audit", "prompt": "Audit logs",
		"machine": "box", "cwd": "/code/app", "done_when": []string{"Audit done"},
	}}})
	if _, err := s.toolTaskPlan(ctx, sched.SessionID, raw); err != nil {
		t.Fatal(err)
	}
	var planned Todo
	waitFor(t, "planned routine task linked", func() bool {
		for _, item := range s.todosOf(ctx, "*") {
			if item.ID != todo.ID && len(item.Agents) == 1 {
				planned = item
				return true
			}
		}
		return false
	})
	if planned.Origin != sched.SessionID || planned.Supervision == nil ||
		planned.Supervision.Supervisor != sched.SessionID || planned.Supervision.SupervisorSource != "plan" {
		t.Fatalf("scheduled task_plan todo = %+v, supervision = %+v", planned, planned.Supervision)
	}
	s.signal(superviseSignal{Todo: planned.ID, Kind: sigWorkerStopped, Key: "planned-stop-1", Detail: "Audit finished", At: now.Add(time.Second)})
	s.sendDigest(ctx)
	waitFor(t, "scheduled conversation received task_plan worker_stopped", func() bool {
		return strings.Contains(strings.Join(f.noticesTo(sched.SessionID), "\n"), "Audit finished")
	})
	if got := f.noticesTo("conv1"); len(got) != 0 {
		t.Fatalf("main conversation received scheduled task_plan signal: %q", got)
	}

	// Once the owning scheduled conversation is deleted, supervision falls back to Main Chat.
	s.deletedConversations.mu.Lock()
	s.deletedConversations.loaded = true
	if s.deletedConversations.rows == nil {
		s.deletedConversations.rows = map[string]deletedConversation{}
	}
	s.deletedConversations.rows[runtimeListID("server", sched.SessionID)] = deletedConversation{Machine: "server", ID: sched.SessionID}
	s.deletedConversations.mu.Unlock()
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle})
	s.signal(superviseSignal{Todo: planned.ID, Kind: sigWorkerFault, FaultKind: "turn_error", Key: "fault-after-delete", Detail: "Owner deleted", At: now.Add(2 * time.Second)})
	s.sendDigest(ctx)
	waitFor(t, "main conversation received fallback signal after owner deletion", func() bool {
		return strings.Contains(strings.Join(f.noticesTo("conv1"), "\n"), "Owner deleted")
	})
}

func TestAgySilentMidToolChainStopWakesSupervisorWithoutWaitingForCheckDue(t *testing.T) {
	ctx := context.Background()
	s, f := newQuietService(t)
	s.tasks.awaitingGrace = 20 * time.Millisecond

	raw, _ := json.Marshal(map[string]any{"tasks": []map[string]any{{
		"title": "Fix flaky build", "prompt": "Inspect logs and fix the build",
		"machine": "box", "cwd": "/code/app", "done_when": []string{"Build passes"},
	}}})
	if _, err := s.toolTaskPlan(ctx, "conv1", raw); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the worker to link", func() bool { return len(onlyTodo(s).Agents) == 1 })
	todo := onlyTodo(s)

	// Arm a 20-minute next check so check_due will not fire during the test.
	checkAhead := time.Now().UTC().Add(20 * time.Minute)
	if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool {
		v.NextCheckAt = &checkAhead
		return true
	}); err != nil {
		t.Fatal(err)
	}

	// Simulate AGY worker running tools, then silently dropping to idle (unread) with empty LastText,
	// empty TurnError, Open=true Turn.ID="t0", and no KindTurnDuration.
	s.taskWorking(ctx, "box", "s1")
	idle := proto.Session{
		SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "agy", Launcher: "agy",
		SourceKind: proto.SourceRuntime, Status: proto.StatusIdle, State: proto.StateUnread,
		Rev: 1, UpdatedAt: time.Now().UTC(),
		Facets: &proto.SessionFacets{Turn: &proto.TurnState{ID: "t0", Open: true}},
	}
	f.setSessions("box", idle)
	f.setItems(
		proto.Item{Kind: proto.KindText, Role: "user", Text: "Inspect logs and fix the build"},
		proto.Item{Kind: proto.KindToolUse, Role: "assistant", ToolName: "run_command", ToolUseID: "cmd1"},
		proto.Item{Kind: proto.KindToolResult, Role: "user", ToolUseID: "cmd1", Text: "exit 0"},
	)

	// Initial settle enters bounded grace without waking immediately.
	if got := s.settleTurn(ctx, "box", "s1", ""); got != settleLater {
		t.Fatalf("first settleTurn = %v, want settleLater", got)
	}

	// After the bounded grace window expires, supervision wakes Main once with worker_fault (turn_error)
	// and cancels the stale 20-minute NextCheckAt.
	waitFor(t, "supervisor woken on silent mid-tool-chain stop", func() bool {
		return len(supervisionTo(f, "conv1", sigWorkerFault)) == 1
	})
	waitFor(t, "next check cleared on wake delivery", func() bool {
		v := todoNow(s, todo.ID).Supervision
		return v != nil && v.NextCheckAt == nil
	})

	// Repeated refreshes for the same idle stretch must not emit duplicate wake spam.
	for range 3 {
		s.setSessions("box", []proto.Session{idle})
		s.settleTurn(ctx, "box", "s1", "")
		s.sendDigest(ctx)
	}
	if n := len(supervisionTo(f, "conv1", sigWorkerFault)); n != 1 {
		t.Fatalf("duplicate wakes emitted: got %d, want 1", n)
	}

	// Resuming the worker starts a fresh stretch with the same native Turn.ID="t0"; a second silent drop wakes cleanly again.
	time.Sleep(5 * time.Millisecond)
	s.taskWorking(ctx, "box", "s1")
	idle2 := idle
	idle2.Rev = 2
	idle2.UpdatedAt = time.Now().UTC()
	f.setSessions("box", idle2)
	s.settleTurn(ctx, "box", "s1", "")
	waitFor(t, "second silent mid-tool-chain stop wakes supervisor again", func() bool {
		return len(supervisionTo(f, "conv1", sigWorkerFault)) == 2
	})
}

func TestAgySilentMidToolChainStopRespectsActiveExternalWaitAndClosedTask(t *testing.T) {
	ctx := context.Background()
	s, f := newQuietServiceOn(t, todoTestDB(t))
	s.tasks.awaitingGrace = 15 * time.Millisecond

	raw, _ := json.Marshal(map[string]any{"tasks": []map[string]any{{
		"title": "Waiting task", "prompt": "Check deployment",
		"machine": "box", "cwd": "/code/app", "done_when": []string{"Deployment green"},
	}}})
	if _, err := s.toolTaskPlan(ctx, "conv1", raw); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the worker to link", func() bool { return len(onlyTodo(s).Agents) == 1 })
	todo := onlyTodo(s)

	// Register an active external wait on the task; silent stop must not wake supervisor while wait is active.
	until := time.Now().UTC().Add(time.Hour)
	if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool {
		v.State = reviewParked
		v.Parked = &Parked{Reason: "Waiting on CI", Until: until, WaitingOn: "someone_else"}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.conditions.Register(ctx, conditionHost{s}.owner("box", "s1"), conditions.Probe{ConditionProbe: proto.ConditionProbe{Kind: "webhook"}}, time.Hour, false); err != nil {
		t.Fatal(err)
	}
	s.taskWorking(ctx, "box", "s1")
	idle := proto.Session{
		SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "agy", Launcher: "agy",
		SourceKind: proto.SourceRuntime, Status: proto.StatusIdle, State: proto.StateUnread,
		Rev: 1, UpdatedAt: time.Now().UTC(),
		Facets: &proto.SessionFacets{Turn: &proto.TurnState{ID: "t0", Open: true}},
	}
	f.setSessions("box", idle)
	f.setItems(
		proto.Item{Kind: proto.KindToolUse, Role: "assistant", ToolName: "run_command", ToolUseID: "cmd1"},
		proto.Item{Kind: proto.KindToolResult, Role: "user", ToolUseID: "cmd1", Text: "queued"},
	)
	s.settleTurn(ctx, "box", "s1", "")
	time.Sleep(60 * time.Millisecond)
	s.sendDigest(ctx)
	if n := len(supervisionTo(f, "conv1", sigWorkerFault)); n != 0 {
		t.Fatalf("active external wait should suppress wake, got %d", n)
	}
}
