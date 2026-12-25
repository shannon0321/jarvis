package assistant

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/autosupervise"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func planWithTool(t *testing.T, s *Service, f *fakeHub, task map[string]any) Todo {
	t.Helper()
	ctx := t.Context()
	before := len(s.todosOf(ctx, "*"))
	if _, err := runJSON(t, s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{task}}); err != nil {
		t.Fatalf("task_plan: %v", err)
	}
	waitFor(t, "new planned task with linked worker", func() bool {
		todos := s.todosOf(ctx, "*")
		if len(todos) <= before {
			return false
		}
		for _, td := range todos {
			if td.Title == task["title"] && len(td.Agents) > 0 {
				return true
			}
		}
		return false
	})
	listAutoAgents(s, f)
	for _, td := range s.todosOf(ctx, "*") {
		if td.Title == task["title"] {
			return td
		}
	}
	t.Fatalf("planned todo %q not found", task["title"])
	return Todo{}
}

func TestTaskPlanSupervisorFalseRoutesDirectlyToMainAndReviews(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "manager.sqlite")
	store, err := db.Open(ctx, dbPath, db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	s, f := newQuietServiceOn(t, store)
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle})

	todo := planWithTool(t, s, f, map[string]any{
		"title":      "Count open items",
		"prompt":     "Count open items and summarize the totals.",
		"machine":    "box",
		"cwd":        "/code/app",
		"supervisor": false,
		"done_when":  []string{"Totals are reported"},
	})
	if todo.Supervision == nil || todo.Supervision.AutoSupervisor {
		t.Fatalf("expected auto_supervisor=false, got %+v", todo.Supervision)
	}
	if list, err := s.listedTodos(ctx, false); err != nil || len(list) != 1 || list[0].SupervisorPending {
		t.Fatalf("expected SupervisorPending=false, got %+v, %v", list, err)
	}
	worker := todo.Agents[0]

	// Worker question report goes directly to Main without launching a supervisor.
	qArgs, _ := json.Marshal(map[string]any{"kind": "question", "text": "Should archived rows be excluded?"})
	if res := s.agentTool(ctx, worker.MachineID, worker.SessionID, "report_to_supervisor", qArgs); res.IsError {
		t.Fatalf("report question: %+v", res)
	}
	waitFor(t, "question notice in main", func() bool {
		return strings.Contains(strings.Join(f.noticesTo("conv1"), "\n"), "Should archived rows be excluded?")
	})
	if f.agentCount() != 1 {
		t.Fatalf("supervisor launched on question report: %d starts", f.agentCount())
	}

	// Worker done report + turn stop goes directly to Main without launching a supervisor.
	dArgs, _ := json.Marshal(map[string]any{"kind": "done", "text": "Total open items: 12", "evidence": []string{"count=12"}})
	if res := s.agentTool(ctx, worker.MachineID, worker.SessionID, "report_to_supervisor", dArgs); res.IsError {
		t.Fatalf("report done: %+v", res)
	}
	reviewWaits(t, s, todo.ID)
	waitFor(t, "worker_stopped notice in main", func() bool {
		return strings.Contains(strings.Join(f.noticesTo("conv1"), "\n"), "worker_stopped")
	})
	if _, hasSup := supervisorAgentOf(s, todo.ID); hasSup || f.agentCount() != 1 {
		t.Fatalf("supervisor launched on worker_stopped: has=%v starts=%d", hasSup, f.agentCount())
	}

	// Main sends rework directly, and the subsequent stop still routes to Main.
	if _, err := runJSON(t, s, "conv1", "task_review", reworkOneGap(todo.ID, "Include per-category breakdown")); err != nil {
		t.Fatalf("task_review rework: %v", err)
	}
	if sends := sendsTo(f, worker.MachineID, worker.SessionID); len(sends) != 1 || !strings.Contains(sends[0], "Include per-category breakdown") {
		t.Fatalf("worker did not receive rework: %q", sends)
	}
	s.reviewStoppedWorkers(ctx, todoNow(s, todo.ID))
	s.signal(superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "rework-turn@" + todo.ID})
	waitFor(t, "rework stop notice in main", func() bool {
		return strings.Count(strings.Join(f.noticesTo("conv1"), "\n"), "worker_stopped") >= 2
	})
	if _, hasSup := supervisorAgentOf(s, todo.ID); hasSup || f.agentCount() != 1 {
		t.Fatalf("supervisor launched after rework: has=%v starts=%d", hasSup, f.agentCount())
	}

	// Native worker question card routes directly to Main and Main answers it.
	ix := proto.Interaction{
		ID:        "ix_direct_q",
		Kind:      proto.IxQuestion,
		MachineID: worker.MachineID,
		SessionID: worker.SessionID,
		CreatedAt: time.Now().UTC(),
		ExpiresAt: time.Now().UTC().Add(time.Hour),
		Questions: []proto.Question{{Question: "Format as CSV or table?", Options: []proto.QuestionOption{{Label: "Table"}, {Label: "CSV"}}}},
	}
	q := f.withQueue(ix)
	s.fleet.mu.Lock()
	s.fleet.interactions = map[string]*pending{ix.ID: {ix: ix}}
	s.fleet.mu.Unlock()
	if !s.routeAsk(ctx, ix) {
		t.Fatal("worker question was not routed")
	}
	waitFor(t, "native question routed to main", func() bool {
		return strings.Contains(strings.Join(f.noticesTo("conv1"), "\n"), "Format as CSV or table?")
	})
	if _, hasSup := supervisorAgentOf(s, todo.ID); hasSup || f.agentCount() != 1 {
		t.Fatalf("supervisor launched on native question: has=%v starts=%d", hasSup, f.agentCount())
	}
	if _, err := runJSON(t, s, "conv1", "interaction_answer", map[string]any{
		"session_id": worker.SessionID, "interaction_id": ix.ID, "answers": map[string]string{"Format as CSV or table?": "Table"},
	}); err != nil {
		t.Fatalf("main interaction_answer: %v", err)
	}
	if got := q.answered[ix.ID]["Format as CSV or table?"]; got != "Table" {
		t.Fatalf("unexpected interaction answer: %+v", q.answered[ix.ID])
	}
	s.finishInteraction(ix.ID) // as the answered card's hook ends it

	// check_due routes directly to Main without launching a supervisor.
	dueAt := time.Now().UTC().Add(-time.Minute)
	if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool {
		v.NextCheckAt, v.CheckNote = &dueAt, "Verify report status"
		return true
	}); err != nil {
		t.Fatal(err)
	}
	s.superviseWatch(ctx, time.Now().UTC())
	waitFor(t, "check_due notice in main", func() bool {
		return strings.Contains(strings.Join(f.noticesTo("conv1"), "\n"), "check_due")
	})
	if _, hasSup := supervisorAgentOf(s, todo.ID); hasSup || f.agentCount() != 1 {
		t.Fatalf("supervisor launched on check_due: has=%v starts=%d", hasSup, f.agentCount())
	}

	// Verify persistence before closing, then accept from Main.
	restarted, err := db.Open(ctx, dbPath, db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	rows, err := restarted.ListTodoSupervision(ctx)
	if err != nil || len(rows) != 1 || rows[0].AutoSupervisor {
		t.Fatalf("reopened supervision rows = %+v, %v", rows, err)
	}

	if _, err := runJSON(t, s, "conv1", "task_review", acceptByNumbers(todo.ID, 1)); err != nil {
		t.Fatalf("task_review accept: %v", err)
	}
	closed := todoNow(s, todo.ID)
	if closed.DoneAt == nil || closed.DoneBy != db.DoneByReview {
		t.Fatalf("expected accepted closed todo, got %+v", closed)
	}
}

func TestTaskPlanWithoutASupervisorIsReviewedByMain(t *testing.T) {
	ctx := t.Context()
	s, f := newQuietServiceOn(t, todoTestDB(t))
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle})

	todo := planWithTool(t, s, f, map[string]any{
		"title":     "Patch log parser",
		"prompt":    "Fix the log parser bug and verify unit tests.",
		"machine":   "box",
		"cwd":       "/code/app",
		"done_when": []string{"Parser bug fixed", "Tests pass", "Logs checked", "Docs updated"},
	})
	if todo.Supervision == nil || todo.Supervision.AutoSupervisor {
		t.Fatalf("an omitted supervisor asked for one: %+v", todo.Supervision)
	}
	if list, err := s.listedTodos(ctx, false); err != nil || len(list) != 1 || list[0].SupervisorPending {
		t.Fatalf("expected SupervisorPending=false, got %+v, %v", list, err)
	}
	reviewWaits(t, s, todo.ID)
	waitFor(t, "worker_stopped notice in main", func() bool {
		return strings.Contains(strings.Join(f.noticesTo("conv1"), "\n"), "worker_stopped")
	})
	if _, hasSup := supervisorAgentOf(s, todo.ID); hasSup || f.agentCount() != 1 {
		t.Fatalf("a supervisor started unasked: has=%v starts=%d", hasSup, f.agentCount())
	}
}

func TestTaskPlanSupervisorTrueLaunchesASupervisorAgent(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "manager.sqlite")
	store, err := db.Open(ctx, dbPath, db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	s, f := newQuietServiceOn(t, store)
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle})

	todo := planWithTool(t, s, f, map[string]any{
		"title":      "Refactor auth",
		"prompt":     "Refactor authentication handlers across modules and verify tests.",
		"machine":    "box",
		"cwd":        "/code/app",
		"supervisor": true,
		"done_when":  []string{"Auth tests pass"},
	})
	if todo.Supervision == nil || !todo.Supervision.AutoSupervisor {
		t.Fatalf("expected auto_supervisor=true, got %+v", todo.Supervision)
	}
	if list, err := s.listedTodos(ctx, false); err != nil || len(list) != 1 || !list[0].SupervisorPending {
		t.Fatalf("expected SupervisorPending=true, got %+v, %v", list, err)
	}

	reviewWaits(t, s, todo.ID)
	waitFor(t, "on-demand supervisor attached", func() bool { _, ok := supervisorAgentOf(s, todo.ID); return ok })
	lead, _ := supervisorAgentOf(s, todo.ID)
	listAutoAgents(s, f)
	waitFor(t, "supervisor receives worker_stopped", func() bool {
		return strings.Contains(toSession(f, lead), "worker_stopped")
	})
	if got := f.noticesTo("conv1"); len(got) != 0 {
		t.Fatalf("main conversation was notified although supervisor:true attached: %q", got)
	}

	restarted, err := db.Open(ctx, dbPath, db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	rows, err := restarted.ListTodoSupervision(ctx)
	if err != nil || len(rows) != 1 || !rows[0].AutoSupervisor {
		t.Fatalf("reopened supervision rows = %+v, %v", rows, err)
	}
}

func TestTaskPlanSupervisorTrueAdoptsAWorkerQuestion(t *testing.T) {
	ctx := t.Context()
	s, f := newQuietServiceOn(t, todoTestDB(t))
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle})

	todo := planWithTool(t, s, f, map[string]any{
		"title":      "Migrate schema",
		"prompt":     "Prepare and verify database schema migration.",
		"machine":    "box",
		"cwd":        "/code/app",
		"supervisor": true,
		"done_when":  []string{"Migration verified"},
	})
	worker := todo.Agents[0]
	ix := proto.Interaction{
		ID:        "ix_explicit_sup",
		Kind:      proto.IxQuestion,
		MachineID: worker.MachineID,
		SessionID: worker.SessionID,
		CreatedAt: time.Now().UTC(),
		Questions: []proto.Question{{Question: "Run backfill in batches?", Options: []proto.QuestionOption{{Label: "Yes"}, {Label: "No"}}}},
	}
	s.fleet.mu.Lock()
	s.fleet.interactions = map[string]*pending{ix.ID: {ix: ix}}
	s.fleet.mu.Unlock()
	if !s.routeAsk(ctx, ix) {
		t.Fatal("worker question was not routed")
	}
	waitFor(t, "supervisor attached on worker question", func() bool { _, ok := supervisorAgentOf(s, todo.ID); return ok })
	lead, _ := supervisorAgentOf(s, todo.ID)
	listAutoAgents(s, f)
	waitFor(t, "question forwarded to supervisor", func() bool {
		return strings.Contains(toSession(f, lead), "Run backfill in batches?")
	})
	if got := f.noticesTo("conv1"); len(got) != 0 {
		t.Fatalf("main conversation received question meant for supervisor: %q", got)
	}
}

func TestTaskPlanPerTaskSupervisorIsolationAcrossParentAndPieces(t *testing.T) {
	t.Run("skip child does not join root supervisor", func(t *testing.T) {
		s, f, root := adoptedRequest(t)
		lead, _ := supervisorAgentOf(s, root.ID)

		child := planWithTool(t, s, f, map[string]any{
			"title":      "Quick status check",
			"prompt":     "Check whether the staging health endpoint returns 200.",
			"machine":    "box",
			"cwd":        "/code/app",
			"part_of":    root.ID,
			"supervisor": false,
			"done_when":  []string{"Health status reported"},
		})
		if child.Supervision.Supervisor != "conv1" {
			t.Fatalf("child supervisor = %q, want conv1", child.Supervision.Supervisor)
		}
		reviewWaits(t, s, child.ID)
		waitFor(t, "child stop routed to main", func() bool {
			return strings.Contains(strings.Join(f.noticesTo("conv1"), "\n"), child.ID)
		})
		if cur := todoNow(s, child.ID); cur.Supervision.Supervisor != "conv1" {
			t.Fatalf("child was adopted by root supervisor: %+v", cur.Supervision)
		}
		if strings.Contains(toSession(f, lead), child.ID) {
			t.Fatalf("root supervisor received skipped child's signal: %s", toSession(f, lead))
		}
	})

	t.Run("supervised child does not attach to skipped parent", func(t *testing.T) {
		s, f := newQuietServiceOn(t, todoTestDB(t))
		f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle})

		parent := planWithTool(t, s, f, map[string]any{
			"title":      "Coordinate notes",
			"prompt":     "Collect summary notes.",
			"machine":    "box",
			"cwd":        "/code/app",
			"supervisor": false,
			"done_when":  []string{"Summary ready"},
		})
		child := planWithTool(t, s, f, map[string]any{
			"title":      "Deep audit",
			"prompt":     "Perform full audit and verify invariants.",
			"machine":    "box",
			"cwd":        "/code/app",
			"part_of":    parent.ID,
			"supervisor": true,
			"done_when":  []string{"Audit verified"},
		})
		reviewWaits(t, s, child.ID)
		waitFor(t, "supervisor assigned to child", func() bool {
			cur := todoNow(s, child.ID)
			return s.isLeaderRef(supervisorOf(cur))
		})
		if _, parentHasSup := supervisorAgentOf(s, parent.ID); parentHasSup {
			t.Fatal("skipped parent unexpectedly received a supervisor Agent")
		}
		reviewWaits(t, s, parent.ID)
		waitFor(t, "parent stop routed directly to main", func() bool {
			return strings.Contains(strings.Join(f.noticesTo("conv1"), "\n"), parent.ID)
		})
	})

	t.Run("only a piece that asks for a supervisor is adopted", func(t *testing.T) {
		ctx := t.Context()
		s, f := newQuietServiceOn(t, todoTestDB(t))
		f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle})

		parent, err := s.createTodo(ctx, "Release checklist", "Track release pieces", "conv1", "")
		if err != nil {
			t.Fatal(err)
		}
		optedIn := planWithTool(t, s, f, map[string]any{
			"title":      "Release build",
			"prompt":     "Run release build and verify artifacts.",
			"machine":    "box",
			"cwd":        "/code/app",
			"part_of":    parent.ID,
			"supervisor": true,
			"done_when":  []string{"Artifacts verified"},
		})
		defaultChild := planWithTool(t, s, f, map[string]any{
			"title":     "Post summary",
			"prompt":    "Draft a short status summary.",
			"machine":   "box",
			"cwd":       "/code/app",
			"part_of":   parent.ID,
			"done_when": []string{"Summary drafted"},
		})
		reviewWaits(t, s, optedIn.ID)
		waitFor(t, "supervisor attached to parent for opted-in child", func() bool {
			return todoNow(s, optedIn.ID).Supervision.SupervisorSource == autosupervise.Auto
		})
		if cur := todoNow(s, defaultChild.ID); cur.Supervision.Supervisor != "conv1" {
			t.Fatalf("non-opted-in child was adopted: %+v", cur.Supervision)
		}
	})
}

func TestTaskPlanSupervisorSchemaValidationAndLegacyDeserialization(t *testing.T) {
	ctx := t.Context()
	s, _ := newQuietServiceOn(t, todoTestDB(t))

	// Non-boolean supervisor is rejected by strict decoding.
	if _, err := s.runTool(ctx, "server", "conv1", "task_plan", json.RawMessage(`{"tasks":[{"title":"Bad","prompt":"x","machine":"box","cwd":"/code/app","supervisor":"none","done_when":["done"]}]}`)); err == nil {
		t.Fatal("accepted non-boolean supervisor in task_plan")
	}

	// Legacy TaskPlan JSON without auto_supervisor asks for none.
	var legacyPlan TaskPlan
	if err := json.Unmarshal([]byte(`{"id":"plan_old","conversation":"conv1","state":"open","tasks":[{"title":"Old","prompt":"Do old work","machine":"box","cwd":"/code/app","readonly":true,"done_when":["done"]}]}`), &legacyPlan); err != nil {
		t.Fatal(err)
	}
	if len(legacyPlan.Tasks) != 1 || legacyPlan.Tasks[0].AutoSupervisor {
		t.Fatalf("legacy plan AutoSupervisor = %+v", legacyPlan.Tasks)
	}
}

func TestAgentSendTaskSupervisorOverride(t *testing.T) {
	t.Run("skip supervisor", func(t *testing.T) {
		ctx := t.Context()
		s, f := newQuietServiceOn(t, todoTestDB(t))
		f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle})
		f.setSessions("box", boxAgent("w1000001"))

		res, err := s.runTool(ctx, "server", "conv1", "agent_send",
			sendArgs("w1000001", "Check service status.", `{"title":"Check status","done_when":["Status reported"],"supervisor":false}`))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(res, "close it with task_review") {
			t.Fatalf("receipt should reflect direct Main supervision: %q", res)
		}
		todo := onlyTodo(s)
		if todo.Supervision == nil || todo.Supervision.AutoSupervisor {
			t.Fatalf("auto_supervisor = %+v", todo.Supervision)
		}
		reviewWaits(t, s, todo.ID)
		waitFor(t, "stop routed to main", func() bool { return len(f.noticesTo("conv1")) == 1 })
		if _, hasSup := supervisorAgentOf(s, todo.ID); hasSup || f.agentCount() != 0 {
			t.Fatalf("supervisor launched despite agent_send supervisor:false (starts=%d)", f.agentCount())
		}
	})

	t.Run("require supervisor", func(t *testing.T) {
		ctx := t.Context()
		s, f := newQuietServiceOn(t, todoTestDB(t))
		f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle})
		f.setSessions("box", boxAgent("w2000001"))

		res, err := s.runTool(ctx, "server", "conv1", "agent_send",
			sendArgs("w2000001", "Refactor storage layer.", `{"title":"Refactor storage","done_when":["Tests pass"],"supervisor":true}`))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(res, "Supervisor Agent follows up") {
			t.Fatalf("receipt should reflect Supervisor Agent follow-up: %q", res)
		}
		todo := onlyTodo(s)
		reviewWaits(t, s, todo.ID)
		waitFor(t, "supervisor launched for agent_send task", func() bool { _, ok := supervisorAgentOf(s, todo.ID); return ok })
	})

	t.Run("matches supervisor with todo_id and treats null as reply", func(t *testing.T) {
		ctx := t.Context()
		s, f := newQuietServiceOn(t, todoTestDB(t))
		f.setSessions("box", boxAgent("w3000001"), boxAgent("w3000002"))
		existing := onBoxTask(t, s, "w3000001", "conv1", false, "Existing done")

		if _, err := s.runTool(ctx, "server", "conv1", "agent_send",
			sendArgs("w3000002", "Help out.", `{"todo_id":"`+existing.ID+`","supervisor":true}`)); err == nil || !strings.Contains(err.Error(), "task.supervisor conflicts") || len(sendsTo(f, "box", "w3000002")) != 0 {
			t.Fatalf("conflicting supervisor: %v", err)
		}
		if _, err := s.runTool(ctx, "server", "conv1", "agent_send", sendArgs("w3000002", "Help out.", `{"todo_id":"`+existing.ID+`","supervisor":false}`)); err != nil {
			t.Fatalf("matching supervisor: %v", err)
		}
		if givenTask(json.RawMessage(`{"supervisor":null}`)) != nil {
			t.Fatal("null supervisor should be treated as an empty reply task")
		}
	})
}
