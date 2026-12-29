package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func requestTestPiece(t *testing.T, service *Service, root Todo, title string, after ...string) Todo {
	t.Helper()
	// Tests that reuse a piece start with the persisted shape accepted by older versions.
	piece, err := service.createPieceTodo(t.Context(), "conv1", title, "", managerstore.TodoEdit{PartOf: &root.ID, After: &after})
	if err != nil {
		t.Fatal(err)
	}
	return piece
}

func requestTestPlan(t *testing.T, service *Service, pieces ...Todo) *TaskPlan {
	t.Helper()
	var tasks []PlanTask
	for _, piece := range pieces {
		task := inspectTestTask("")
		task.Machine, task.Title, task.ReuseTodo = "server", piece.Title, piece.ID
		tasks = append(tasks, task)
	}
	ctx := context.Background()
	output, err := service.planTasksIn(ctx, "conv1", tasks...)
	if err != nil {
		t.Fatal(err)
	}
	if id := regexp.MustCompile(`plan_[0-9a-f]+`).FindString(output); id != "" {
		plan, err := service.loadPlan(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return plan
	}
	return dispatchedFeedPlan(t, service, "conv1")
}

func requestTestSetup(t *testing.T, env *todoEnv) Todo {
	t.Helper()
	env.f.launcherList = []proto.Launcher{{Name: "claude", Agent: "claude"}}
	setSettings(t, env.s, func(settings *Settings) { settings.Main = "conv1" })
	return env.create("Search")
}

func requestTestIdle(t *testing.T, service *Service) {
	t.Helper()
	waitFor(t, "dispatches to settle", func() bool { return service.taskStarting.Load() == 0 })
}

func requestTestBlockers(t *testing.T, service *Service, planID string, slot int, want ...string) {
	t.Helper()
	plan, err := service.loadPlan(context.Background(), planID)
	if err != nil {
		t.Fatal(err)
	}
	queue := plan.Tasks[slot].Queue
	if queue == nil || queue.Claimed || !slices.Equal(queue.Blockers, want) {
		t.Fatalf("queue = %+v, want blockers %v", queue, want)
	}
}

func TestRequestPrerequisitesDispatch(t *testing.T) {
	todoStores(t, func(t *testing.T, env *todoEnv, database *managerstore.Store) {
		ctx := context.Background()
		root := requestTestSetup(t, env)
		env.must(http.MethodPatch, "/api/v1/todos/"+root.ID, `{"require_accepted_after":true}`)
		first := requestTestPiece(t, env.s, root, "API")
		second := requestTestPiece(t, env.s, root, "UI")
		dependent := requestTestPiece(t, env.s, root, "Integration tests", first.ID, second.ID)
		plan := requestTestPlan(t, env.s, first, second, dependent)
		if plan.State != planStarted {
			t.Fatalf("plan state = %q, want %q", plan.State, planStarted)
		}
		if queue := plan.Tasks[2].Queue; queue == nil || !slices.Equal(queue.Blockers, []string{first.ID, second.ID}) {
			t.Fatalf("the dispatch plan did not name both blockers: %+v", queue)
		}
		requestTestIdle(t, env.s)
		if len(taskStartMachines(env.f)) != 2 || len(todoNow(env.s, first.ID).Agents) != 1 || len(todoNow(env.s, second.ID).Agents) != 1 {
			t.Fatal("both independent pieces should start without waiting for acceptance")
		}
		if _, err := env.s.reusableTodo(ctx, "conv1", dependent.ID, PlanTask{}, false); err == nil {
			t.Fatal("a second plan must not take over an approved waiting start")
		}
		if closed, err := env.s.autoDoneTodo(ctx, second.ID, "Agent turn completed", time.Now()); err != nil || !closed {
			t.Fatalf("judge completion: %t, %v", closed, err)
		}
		acceptTodo(t, env.s, first.ID)
		env.s.sweepAdmissionQueue(ctx)
		requestTestIdle(t, env.s)
		requestTestBlockers(t, env.s, plan.ID, 2, second.ID)
		if err := env.s.reopenTodo(ctx, second.ID); err != nil {
			t.Fatal(err)
		}
		if _, _, err := env.s.updateSupervision(ctx, second.ID, func(ledger *Supervision) bool {
			ledger.State = reviewRework
			return true
		}); err != nil {
			t.Fatal(err)
		}
		env.s.sweepAdmissionQueue(ctx)
		requestTestIdle(t, env.s)
		requestTestBlockers(t, env.s, plan.ID, 2, second.ID)
		acceptTodo(t, env.s, second.ID)
		requestTestIdle(t, env.s)
		if database != nil {
			env.s = newServiceOn(t, env.f, database)
			if err := env.s.recoverTaskStarts(ctx, time.Now().UTC()); err != nil {
				t.Fatal(err)
			}
		}
		var sweeps sync.WaitGroup
		for range 8 {
			sweeps.Go(func() { env.s.sweepAdmissionQueue(ctx) })
		}
		sweeps.Wait()
		requestTestIdle(t, env.s)
		if len(taskStartMachines(env.f)) != 3 || len(todoNow(env.s, dependent.ID).Agents) != 1 {
			t.Fatalf("expected one dependent launch, got starts %v", taskStartMachines(env.f))
		}
	})
}

func TestRequestGateCoversNewTopicAndNestedPrerequisites(t *testing.T) {
	todoStores(t, func(t *testing.T, env *todoEnv, _ *managerstore.Store) {
		s, ctx := env.s, t.Context()
		root := requestTestSetup(t, env)
		env.must(http.MethodPatch, "/api/v1/todos/"+root.ID, `{"require_accepted_after":true}`)
		prereq := requestTestPiece(t, s, root, "API")
		answer := pieceTool(t, s, "conv1", "task_plan", map[string]any{
			"part_of": root.ID, "group": "Client", "tasks": []map[string]any{{
				"title": "Demo UI", "prompt": "Build the demo UI.", "machine": "server",
				"cwd": "/code/demo", "done_when": []string{"The UI renders."}, "after": []string{prereq.ID},
			}},
		})
		plan, err := s.loadPlan(ctx, regexp.MustCompile(`plan_[0-9a-f]+`).FindString(answer))
		if err != nil || plan.Tasks[0].RequestGate != root.ID {
			t.Fatalf("the new topic lost its root gate: %+v, %v", plan, err)
		}
		requestTestBlockers(t, s, plan.ID, 0, prereq.ID)
		legacyOnly := requestTestPiece(t, s, root, "API reference")
		oldPlan := PlanTask{TodoID: plan.Tasks[0].TodoID, After: []string{legacyOnly.ID}}
		if err := s.checkRequestStart(ctx, oldPlan); err == nil {
			t.Fatal("the legacy plan started before its prerequisites were accepted")
		}

		// The top-level prerequisite was manually closed while a grandchild was still open.
		other := env.create("Demo docs")
		topic := requestTestPiece(t, s, other, "Guide")
		leaf := requestTestPiece(t, s, topic, "Example")
		for _, id := range []string{other.ID, topic.ID} {
			if _, err := s.editTodo(ctx, id, dbTodoDoneEdit(true)); err != nil {
				t.Fatal(err)
			}
		}
		if blockers := s.unaccepted(ctx, []string{other.ID}, false); !slices.Equal(blockers, []string{other.ID}) {
			t.Fatalf("open grandchild did not block its root: %v", blockers)
		}
		if _, err := s.editTodo(ctx, leaf.ID, dbTodoDoneEdit(true)); err != nil {
			t.Fatal(err)
		}
		if blockers := s.unaccepted(ctx, []string{other.ID}, false); len(blockers) != 0 {
			t.Fatalf("finished hierarchy remains blocked: %v", blockers)
		}
	})
}

func TestRequestPrerequisitesMissingOrCancelledBlockEveryPlan(t *testing.T) {
	for _, strict := range []bool{true, false} {
		name := "legacy"
		if strict {
			name = "enforced"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			env := newTodoEnv(t, nil)
			root := requestTestSetup(t, env)
			if strict {
				env.must(http.MethodPatch, "/api/v1/todos/"+root.ID, `{"require_accepted_after":true}`)
			}
			first := requestTestPiece(t, env.s, root, "API")
			second := requestTestPiece(t, env.s, root, "UI")
			dependent := requestTestPiece(t, env.s, root, "Integration tests", first.ID, second.ID)
			env.must(http.MethodDelete, "/api/v1/todos/"+first.ID, "")
			if closed, err := env.s.closeTodo(ctx, second.ID, reviewClose(false, "Cancelled"), nil); err != nil || !closed {
				t.Fatalf("cancel: %t, %v", closed, err)
			}
			plan := requestTestPlan(t, env.s, dependent)
			requestTestIdle(t, env.s)
			if strict {
				requestTestBlockers(t, env.s, plan.ID, 0, first.ID, second.ID)
				if starts := taskStartMachines(env.f); len(starts) != 0 {
					t.Fatalf("blocked task launched: %v", starts)
				}
			} else if starts := taskStartMachines(env.f); len(starts) != 0 {
				t.Fatalf("a missing or cancelled dependency must prevent dispatch: %v", starts)
			}
		})
	}
}

func TestRequestPrerequisitesUnconfirmedStartNeverReplays(t *testing.T) {
	database := todoTestDB(t)
	env := newTodoEnv(t, database)
	ctx := context.Background()
	root := requestTestSetup(t, env)
	env.must(http.MethodPatch, "/api/v1/todos/"+root.ID, `{"require_accepted_after":true}`)
	first := requestTestPiece(t, env.s, root, "API")
	dependent := requestTestPiece(t, env.s, root, "Integration tests", first.ID)
	plan := requestTestPlan(t, env.s, dependent)
	requestTestIdle(t, env.s)
	entered, release := make(chan struct{}), make(chan struct{})
	finish := sync.OnceFunc(func() { close(release) })
	defer finish()
	env.f.mu.Lock()
	env.f.failStart = rpc.ErrClosed
	env.f.onStart = func(f *fakeHub, _ map[string]any) {
		f.mu.Unlock()
		defer f.mu.Lock()
		close(entered)
		<-release
	}
	env.f.mu.Unlock()
	acceptTodo(t, env.s, first.ID)
	env.s.sweepAdmissionQueue(ctx)
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("the prerequisite launch did not reach the node")
	}
	task := inspectTestTask("")
	task.Machine, task.Title, task.ReuseTodo = "server", dependent.Title, dependent.ID
	if _, err := env.s.planTasksIn(ctx, "conv1", task); err == nil || !strings.Contains(err.Error(), "already waiting or starting") {
		t.Fatalf("an active launch must prevent takeover: %v", err)
	}
	finish()
	requestTestIdle(t, env.s)
	env.f.mu.Lock()
	env.f.onStart, env.f.failStart = nil, nil
	env.f.mu.Unlock()
	loaded, err := env.s.loadPlan(ctx, plan.ID)
	if err != nil || loaded.Tasks[0].Queue == nil || !loaded.Tasks[0].Queue.Claimed || len(taskStartMachines(env.f)) != 1 {
		t.Fatalf("unconfirmed launch: loaded=%+v queue=%+v error=%v starts=%v", loaded, loaded.Tasks[0].Queue, err, taskStartMachines(env.f))
	}
	env.s = newServiceOn(t, env.f, database)
	if err := env.s.recoverTaskStarts(ctx, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	env.s.sweepAdmissionQueue(ctx)
	requestTestIdle(t, env.s)
	if starts := taskStartMachines(env.f); len(starts) != 1 {
		t.Fatalf("unconfirmed launch was replayed after restart: %v", starts)
	}

	if _, err := env.s.planTasksIn(ctx, "conv1", task); err == nil || !strings.Contains(err.Error(), "may still be starting that Agent") {
		t.Fatalf("a takeover while the node may still start the first Agent: %v", err)
	}
	if err := env.s.patchPlanTask(ctx, plan.ID, 0, func(t *PlanTask) { t.Queue.ClaimedAt = t.Queue.ClaimedAt.Add(-nodeStartBudget) }); err != nil {
		t.Fatal(err)
	}
	launch, err := database.TaskSeatLaunch(ctx, dependent.ID)
	if err != nil || launch.Agent.SessionID == "" {
		t.Fatalf("the exact outstanding launch is missing: %+v, %v", launch, err)
	}
	if err := database.EndTaskSeatLaunch(ctx, launch); err != nil {
		t.Fatal(err)
	}
	launch.CanSettleAt = time.Now().Add(-time.Second)
	if err := database.BeginTaskSeatLaunch(ctx, launch); err != nil {
		t.Fatal(err)
	}
	env.f.answerNode(DeviceSessionItems, func(_ string, raw json.RawMessage) (any, error) {
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		if in.SessionID != launch.Agent.SessionID {
			return nil, fmt.Errorf("unexpected session %s", in.SessionID)
		}
		return nil, &rpc.Error{Code: proto.CodeNotFound, Data: json.RawMessage(`{"reason":"unknown_session"}`)}
	})
	result, err := env.s.planTasksIn(ctx, "conv1", task)
	if err != nil {
		t.Fatalf("explicit retry on the existing to-do: %v", err)
	}
	if !strings.Contains(result, "previous launch was unconfirmed") {
		t.Fatalf("the plan result lacks the unconfirmed-launch warning: %s", result)
	}
	requestTestIdle(t, env.s)
	env.s.sweepAdmissionQueue(ctx)
	requestTestIdle(t, env.s)
	current := todoNow(env.s, dependent.ID)
	assignment, slot, err := env.s.currentPlanAssignment(ctx, current)
	if err != nil || assignment.ID == plan.ID || assignment.Tasks[slot].TodoID != dependent.ID {
		t.Fatalf("the existing to-do lacks the new plan binding: %v, %v", assignment, err)
	}
	if starts := taskStartMachines(env.f); len(starts) != 2 || current.DoneAt != nil || len(current.Agents) != 1 {
		t.Fatalf("expected one explicit start on the same open to-do: starts=%v todo=%+v", starts, current)
	}
}

// The link dropped while the node was starting the Agent: it may go on with that for its whole budget.
func TestRequestPrerequisitesTakeoverWaitsOutTheNodesOwnStart(t *testing.T) {
	env := newTodoEnv(t, nil)
	ctx := t.Context()
	root := requestTestSetup(t, env)
	first := requestTestPiece(t, env.s, root, "API")
	dependent := requestTestPiece(t, env.s, root, "Integration tests", first.ID)
	plan := requestTestPlan(t, env.s, dependent)
	requestTestIdle(t, env.s)
	for _, tc := range []struct {
		ago  time.Duration
		free bool
	}{{time.Minute, false}, {nodeStartBudget + time.Second, true}} {
		if err := env.s.patchPlanTask(ctx, plan.ID, 0, func(task *PlanTask) {
			task.Queue.Claimed, task.Queue.ClaimedAt = true, time.Now().Add(-tc.ago)
		}); err != nil {
			t.Fatal(err)
		}
		reuse, err := env.s.reusableTodo(ctx, "conv1", dependent.ID, PlanTask{}, false)
		if tc.free && (err != nil || !reuse.unconfirmed) || !tc.free && (err == nil || !strings.Contains(err.Error(), "may still be starting that Agent")) {
			t.Errorf("a launch from %s ago: reuse=%+v err=%v", tc.ago, reuse, err)
		}
	}
}

type requestPlanReadStore struct{ *managerstore.Store }

type requestPlanReadHook struct{}

func (s requestPlanReadStore) TaskPlansMadeSince(ctx context.Context, since time.Time) ([]managerstore.TaskPlanRow, error) {
	if hook, ok := ctx.Value(requestPlanReadHook{}).(func()); ok {
		hook()
	}
	return s.Store.TaskPlansMadeSince(ctx, since)
}

func TestRequestPrerequisitesTakeoverSeesAgentLinkedDuringPlanRead(t *testing.T) {
	env := newTodoEnv(t, requestPlanReadStore{todoTestDB(t)})
	ctx := t.Context()
	root := requestTestSetup(t, env)
	first := requestTestPiece(t, env.s, root, "API")
	dependent := requestTestPiece(t, env.s, root, "Integration tests", first.ID)
	plan := requestTestPlan(t, env.s, dependent)
	requestTestIdle(t, env.s)
	if err := env.s.patchPlanTask(ctx, plan.ID, 0, func(task *PlanTask) { task.Queue.Claimed = true }); err != nil {
		t.Fatal(err)
	}

	linked := false
	read := context.WithValue(ctx, requestPlanReadHook{}, sync.OnceFunc(func() {
		const session = "late-agent"
		env.f.setSessions("server", proto.Session{SessionID: session, Status: proto.StatusWorking})
		if err := env.s.linkTodoAgent(ctx, dependent.ID, "server", session, dependent.Title, "/code/app", "claude"); err != nil {
			t.Fatal(err)
		}
		env.s.clearAdmissionQueue(ctx, plan.ID, 0, dependent.ID)
		linked = true
	}))
	task := inspectTestTask("")
	task.ReuseTodo = dependent.ID
	if _, err := env.s.takeTodoForTask(read, "replacement", "conv1", &task); !linked || err == nil || !strings.Contains(err.Error(), "an agent is already working on it") {
		t.Fatalf("takeover must refuse the late-linked agent: linked=%t, err=%v", linked, err)
	}
}

func TestRequestPrerequisitesCancelledTargetDoesNotStart(t *testing.T) {
	env := newTodoEnv(t, nil)
	ctx := context.Background()
	root := requestTestSetup(t, env)
	env.must(http.MethodPatch, "/api/v1/todos/"+root.ID, `{"require_accepted_after":true}`)
	first := requestTestPiece(t, env.s, root, "API")
	dependent := requestTestPiece(t, env.s, root, "Integration tests", first.ID)
	plan := requestTestPlan(t, env.s, dependent)
	requestTestIdle(t, env.s)
	if closed, err := env.s.closeTodo(ctx, dependent.ID, reviewClose(false, "Cancelled"), nil); err != nil || !closed {
		t.Fatalf("cancel: %t, %v", closed, err)
	}
	acceptTodo(t, env.s, first.ID)
	env.s.sweepAdmissionQueue(ctx)
	requestTestIdle(t, env.s)
	loaded, err := env.s.loadPlan(ctx, plan.ID)
	if err != nil || loaded.Tasks[0].Queue != nil || len(taskStartMachines(env.f)) != 0 {
		t.Fatalf("ended target retained approval or launched: loaded=%+v error=%v starts=%v", loaded, err, taskStartMachines(env.f))
	}
}

func TestRequestPrerequisitesStalePlanLinksRefused(t *testing.T) {
	env := newTodoEnv(t, nil)
	root := requestTestSetup(t, env)
	env.must(http.MethodPatch, "/api/v1/todos/"+root.ID, `{"require_accepted_after":true}`)
	first := requestTestPiece(t, env.s, root, "API")
	task := inspectTestTask("")
	task.Machine, task.PartOf, task.After = "server", root.ID, []string{first.ID}
	env.must(http.MethodDelete, "/api/v1/todos/"+first.ID, "")
	if _, err := env.s.planTasksIn(context.Background(), "conv1", task); err == nil || !strings.Contains(err.Error(), first.ID) || len(taskStartMachines(env.f)) != 0 {
		t.Fatalf("stale inline links: err=%v, starts=%v", err, taskStartMachines(env.f))
	}
}

func TestPlanAfterDispatchesOnlyWhenAllDependenciesComplete(t *testing.T) {
	todoStores(t, func(t *testing.T, env *todoEnv, _ *managerstore.Store) {
		ctx := t.Context()
		root := requestTestSetup(t, env)
		first := requestTestPiece(t, env.s, root, "Build")
		second := requestTestPiece(t, env.s, root, "Check")
		dependent := requestTestPiece(t, env.s, root, "Package", first.ID, second.ID)
		_ = requestTestPlan(t, env.s, dependent)
		requestTestIdle(t, env.s)
		if starts := taskStartMachines(env.f); len(starts) != 0 {
			t.Fatalf("started before prerequisites: %v", starts)
		}
		for index, prereq := range []Todo{first, second} {
			if closed, err := env.s.autoDoneTodo(ctx, prereq.ID, "Completed", time.Now()); err != nil || !closed {
				t.Fatalf("complete prerequisite: %t, %v", closed, err)
			}
			requestTestIdle(t, env.s)
			if starts := taskStartMachines(env.f); len(starts) != index {
				t.Fatalf("after %s expected %d starts, got %v", prereq.Title, index, starts)
			}
		}
		env.s.sweepAdmissionQueue(ctx)
		env.s.sweepTodoAfterReady(ctx)
		requestTestIdle(t, env.s)
		if starts := taskStartMachines(env.f); len(starts) != 1 {
			t.Fatalf("started more than once: %v", starts)
		}
	})
}

func TestRetainedApprovalEdgesInGraphAndViews(t *testing.T) {
	for _, crossParent := range []bool{false, true} {
		name := "same parent"
		if crossParent {
			name = "cross parent"
		}
		t.Run(name, func(t *testing.T) {
			env := newTodoEnv(t, todoTestDB(t))
			s, ctx := env.s, t.Context()
			parent := requestTestSetup(t, env)
			env.must(http.MethodPatch, "/api/v1/todos/"+parent.ID, `{"require_accepted_after":true}`)
			other := parent
			if crossParent {
				other = env.create("Artifact preparation")
			}
			before := requestTestPiece(t, s, other, "Prepare artifacts")
			after := requestTestPiece(t, s, parent, "Publish artifacts", before.ID)
			plan := requestTestPlan(t, s, before, after)
			requestTestIdle(t, s)

			pieceTool(t, s, "conv1", "todo_update", map[string]any{"id": after.ID, "after": []string{}})
			requestTestIdle(t, s)
			requestTestBlockers(t, s, plan.ID, 1, before.ID)
			if kept := todoNow(s, after.ID); len(kept.After) != 0 {
				t.Fatalf("the approved edge was copied into the stored after: %v", kept.After)
			}
			for _, target := range []string{after.ID, parent.ID} {
				_, err := s.editTodo(ctx, before.ID, managerstore.TodoEdit{After: &[]string{target}})
				if proto.WorkRefusalCode(err) != proto.WorkErrorDependencyCycle {
					t.Fatalf("reverse edge %s → %s: got %v, want dependency cycle", before.ID, target, err)
				}
			}
			reloadTodos(t, s)
			if got := todoNow(s, before.ID); len(got.After) != 0 {
				t.Fatalf("cycle was stored: %v", got.After)
			}
			view := s.openTodoViews(ctx, []Todo{todoNow(s, after.ID)})[after.ID]
			if len(view.WaitingOn) != 1 || view.WaitingOn[0].ID != before.ID {
				t.Fatalf("dependent view: %+v", view)
			}
			if crossParent {
				source := s.openTodoViews(ctx, []Todo{todoNow(s, before.ID)})[before.ID]
				if len(source.Unblocks) != 1 || source.Unblocks[0].ID != after.ID {
					t.Fatalf("partial view lost the retained reverse edge: %+v", source)
				}
			}
			acceptTodo(t, s, before.ID)
			requestTestIdle(t, s)
			if got := todoNow(s, after.ID); len(got.Agents) != 1 {
				t.Fatalf("accepted prerequisite did not release the queued task: %+v", got)
			}
		})
	}
}

func TestCompletedParentAfterSubtaskReplacementKeepsReviewGate(t *testing.T) {
	env := newTodoEnv(t, todoTestDB(t))
	s, ctx := env.s, t.Context()
	root := requestTestSetup(t, env)
	offset := closeoutClock(s)
	failed := requestTestPiece(t, s, root, "Build the package")
	if err := s.failTodo(ctx, failed.ID, "synthetic start failure"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.editTodo(ctx, root.ID, managerstore.TodoEdit{Done: new(true)}); err != nil {
		t.Fatal(err)
	}
	if got := s.unaccepted(ctx, []string{root.ID}, false); !slices.Equal(got, []string{root.ID}) {
		t.Fatalf("a parent with an unresolved failure released its dependent: %v", got)
	}
	if err := s.reopenTaskParent(ctx, root.ID); err != nil {
		t.Fatal(err)
	}
	replacement := requestTestPiece(t, s, root, "Build the package")
	if _, err := s.editTodo(ctx, replacement.ID, managerstore.TodoEdit{Done: new(true)}); err != nil {
		t.Fatal(err)
	}
	*offset = 2 * time.Minute
	s.sweepParentCloseout(ctx)
	if parent := todoNow(s, root.ID); parent.DoneAt == nil || parent.Cancelled() {
		t.Fatalf("parent did not close after replacement: %+v", parent)
	}
	followup := batchTask("Check the package")
	followup["after"] = []string{root.ID}
	pieceTool(t, s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{followup}})
	requestTestIdle(t, s)
	if got := mustTodo(t, s, "Check the package"); len(got.Agents) != 1 {
		t.Fatalf("closed parent still blocks the ordinary follow-up: %v", s.unmetPrerequisites(ctx, PlanTask{TodoID: got.ID}))
	}
	if got := s.unaccepted(ctx, []string{root.ID}, true); !slices.Equal(got, []string{root.ID}) {
		t.Fatalf("the parent's automatic close waived review: %v", got)
	}
}

func TestEnablingReviewCannotRestoreAnEdgeThatClosesACycle(t *testing.T) {
	env := newTodoEnv(t, todoTestDB(t))
	s, ctx := env.s, t.Context()
	parent := requestTestSetup(t, env)
	before := requestTestPiece(t, s, parent, "Prepare artifacts")
	hold := requestTestPiece(t, s, parent, "Check notes")
	after := requestTestPiece(t, s, parent, "Publish artifacts", before.ID, hold.ID)
	requestTestPlan(t, s, after)
	requestTestIdle(t, s)
	pieceTool(t, s, "conv1", "todo_update", map[string]any{"id": after.ID, "after": []string{hold.ID}})
	pieceTool(t, s, "conv1", "todo_update", map[string]any{"id": before.ID, "after": []string{after.ID}})
	requestTestIdle(t, s)
	if _, err := s.editTodo(ctx, parent.ID, managerstore.TodoEdit{RequireAcceptedAfter: new(true)}); proto.WorkRefusalCode(err) != proto.WorkErrorDependencyCycle {
		t.Fatalf("enabling review reintroduced a cycle: %v", err)
	}
	if got := todoNow(s, parent.ID); got.RequireAcceptedAfter {
		t.Fatal("review setting was written despite the cycle")
	}
}
