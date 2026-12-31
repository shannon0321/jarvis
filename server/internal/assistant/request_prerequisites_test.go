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
	"testing/synctest"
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
		acceptTodo(t, env.s, first.ID)
		env.s.sweepAdmissionQueue(ctx)
		requestTestIdle(t, env.s)
		requestTestBlockers(t, env.s, plan.ID, 2, second.ID)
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

func TestNewTopicWaitsForNestedPrerequisites(t *testing.T) {
	todoStores(t, func(t *testing.T, env *todoEnv, _ *managerstore.Store) {
		s, ctx := env.s, t.Context()
		root := requestTestSetup(t, env)
		prereq := requestTestPiece(t, s, root, "API")
		answer := pieceTool(t, s, "conv1", "task_plan", map[string]any{
			"part_of": root.ID, "group": "Client", "tasks": []map[string]any{{
				"title": "Demo UI", "prompt": "Build the demo UI.", "machine": "server",
				"cwd": "/code/demo", "done_when": []string{"The UI renders."}, "after": []string{prereq.ID},
			}},
		})
		plan, err := s.loadPlan(ctx, regexp.MustCompile(`plan_[0-9a-f]+`).FindString(answer))
		if err != nil || plan.Tasks[0].PartOf == root.ID {
			t.Fatalf("new topic: %+v, %v", plan, err)
		}
		requestTestBlockers(t, s, plan.ID, 0, prereq.ID)
		// The top-level prerequisite was manually closed while a grandchild was still open.
		other := env.create("Demo docs")
		topic := requestTestPiece(t, s, other, "Guide")
		leaf := requestTestPiece(t, s, topic, "Example")
		for _, id := range []string{other.ID, topic.ID} {
			if _, err := s.editTodo(ctx, id, dbTodoDoneEdit(true)); err != nil {
				t.Fatal(err)
			}
		}
		if blockers := s.unfinished([]string{other.ID}); !slices.Equal(blockers, []string{other.ID}) {
			t.Fatalf("open grandchild did not block its root: %v", blockers)
		}
		if _, err := s.editTodo(ctx, leaf.ID, dbTodoDoneEdit(true)); err != nil {
			t.Fatal(err)
		}
		if blockers := s.unfinished([]string{other.ID}); len(blockers) != 0 {
			t.Fatalf("finished hierarchy remains blocked: %v", blockers)
		}
	})
}

func TestRequestPrerequisitesMissingOrCancelledBlockEveryPlan(t *testing.T) {
	ctx := context.Background()
	env := newTodoEnv(t, nil)
	root := requestTestSetup(t, env)
	first := requestTestPiece(t, env.s, root, "API")
	second := requestTestPiece(t, env.s, root, "UI")
	dependent := requestTestPiece(t, env.s, root, "Integration tests", first.ID, second.ID)
	env.must(http.MethodDelete, "/api/v1/todos/"+first.ID, "")
	if closed, err := env.s.closeTodo(ctx, second.ID, reviewClose(false, "Cancelled"), nil); err != nil || !closed {
		t.Fatalf("cancel: %t, %v", closed, err)
	}
	plan := requestTestPlan(t, env.s, dependent)
	requestTestIdle(t, env.s)
	requestTestBlockers(t, env.s, plan.ID, 0, first.ID, second.ID)
	if starts := taskStartMachines(env.f); len(starts) != 0 {
		t.Fatalf("blocked task launched: %v", starts)
	}
}

func TestRequestPrerequisitesUnconfirmedStartNeverReplays(t *testing.T) {
	database := todoTestDB(t)
	env := newTodoEnv(t, database)
	ctx := context.Background()
	root := requestTestSetup(t, env)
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

func TestQueuedPlanDispatchesTheCurrentTodoSpec(t *testing.T) {
	for _, target := range []string{"new", "named", "continuation"} {
		t.Run(target, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, f := dispatchTestService(t)
				setSettings(t, s, func(settings *Settings) { settings.Main = "conv1" })
				f.setSessions("box", boxAgent("work0001"))
				plan := func(task map[string]any) {
					t.Helper()
					pieceTool(t, s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{task}})
					synctest.Wait()
				}
				plan(map[string]any{
					"title": "Build the package", "prompt": "Build a release package.",
					"done_when": []string{"The release package builds."}, "machine": "box", "cwd": "/code/app",
				})
				prereq := mustTodo(t, s, "Build the package")
				const originalNotes = "Verify the package from the local build."
				const originalCriterion = "The build log is attached."
				const continuation = "Check the package without uploading any files."
				task := map[string]any{
					"title": "Check the package", "prompt": originalNotes, "done_when": []string{originalCriterion},
					"after": []string{prereq.ID}, "machine": "box", "cwd": "/code/app",
				}
				if target == "named" {
					task["agent"] = "work0001"
				}
				if target == "continuation" {
					todo, err := s.createTodo(t.Context(), "Check the package", originalNotes, "conv1", "")
					if err != nil {
						t.Fatal(err)
					}
					task["todo_id"] = todo.ID
					task["prompt"] = continuation
				}
				plan(task)
				dependent := mustTodo(t, s, "Check the package")
				if q := onlyPlanOf(t, s, dependent.Title).Queue; q == nil || !slices.Equal(q.Blockers, []string{prereq.ID}) {
					t.Fatalf("dependent is not waiting for its prerequisite: %+v", q)
				}
				specRev := dependent.Supervision.SpecRevision()
				const notes = "Use the verified package from the release manifest."
				const criterion = "The release manifest checksum matches."
				pieceTool(t, s, "conv1", "todo_update", map[string]any{
					"id": dependent.ID, "notes": notes, "done_when": []string{criterion},
					"why": "Verify the released artifact.",
				})
				synctest.Wait()
				current := todoNow(s, dependent.ID)
				if current.Notes != notes || !slices.Equal(current.Supervision.DoneWhen, []string{criterion}) ||
					current.Supervision.SpecRevision() <= specRev {
					t.Fatalf("spec edit was not saved: notes %q, criteria %q, revision %d",
						current.Notes, current.Supervision.DoneWhen, current.Supervision.SpecRevision())
				}
				if len(f.started()) != 1 || len(sentToAgent(f)) != 0 {
					t.Fatal("dependent dispatched before acceptance")
				}

				acceptTodo(t, s, prereq.ID)
				s.sweepAdmissionQueue(t.Context())
				synctest.Wait()
				s.sweepAdmissionQueue(t.Context())
				synctest.Wait()
				starts, sends := f.started(), sentToAgent(f)
				var prompt string
				if target != "named" && len(starts) == 2 && len(sends) == 0 {
					prompt, _ = starts[1]["prompt"].(string)
				} else if target == "named" && len(starts) == 1 && len(sends) == 1 {
					prompt = sends[0]
				} else {
					t.Fatalf("expected one dependent dispatch, got %d starts and %d sends", len(starts), len(sends))
				}
				if !strings.Contains(prompt, notes) || !strings.Contains(prompt, criterion) ||
					strings.Contains(prompt, originalNotes) || strings.Contains(prompt, originalCriterion) {
					t.Errorf("dispatched stale spec: %q", prompt)
				}
				if target == "continuation" && !strings.Contains(prompt, continuation) {
					t.Error("the new round's assignment did not reach the worker")
				}
			})
		})
	}
}

func TestCompletedParentAfterSubtaskReplacementReleasesFollowup(t *testing.T) {
	env := newTodoEnv(t, todoTestDB(t))
	s, ctx := env.s, t.Context()
	root := requestTestSetup(t, env)
	failed := requestTestPiece(t, s, root, "Build the package")
	if err := s.failTodo(ctx, failed.ID, "synthetic start failure"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.editTodo(ctx, root.ID, managerstore.TodoEdit{Done: new(true)}); err != nil {
		t.Fatal(err)
	}
	if got := s.unfinished([]string{root.ID}); !slices.Equal(got, []string{root.ID}) {
		t.Fatalf("a parent with an unresolved failure released its dependent: %v", got)
	}
	if err := s.reopenTaskParent(ctx, root.ID); err != nil {
		t.Fatal(err)
	}
	replacement := requestTestPiece(t, s, root, "Build the package")
	if _, err := s.editTodo(ctx, replacement.ID, managerstore.TodoEdit{Done: new(true)}); err != nil {
		t.Fatal(err)
	}
	s.sweepParentCloseout(ctx)
	if todoNow(s, root.ID).DoneAt != nil {
		t.Fatal("the replacement closed its parent")
	}
	if _, err := s.editTodo(ctx, root.ID, dbTodoDoneEdit(true)); err != nil {
		t.Fatal(err)
	}
	followup := batchTask("Check the package")
	followup["after"] = []string{root.ID}
	pieceTool(t, s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{followup}})
	requestTestIdle(t, s)
	if got := mustTodo(t, s, "Check the package"); len(got.Agents) != 1 {
		t.Fatalf("closed parent still blocks the ordinary follow-up: %v", s.unmetPrerequisites(ctx, PlanTask{TodoID: got.ID}))
	}
}

// Stop the dispatcher after the durable claim, before it can ask the node.
type interruptedClaimStore struct{ *managerstore.Store }

func (st interruptedClaimStore) CompareTaskQueue(ctx context.Context, plan string, index int, todo string, before, after json.RawMessage, at time.Time) (bool, error) {
	_, err := st.Store.CompareTaskQueue(ctx, plan, index, todo, before, after, at)
	return false, err
}

func TestRequestPrerequisitesRecoverOnlyUnadmittedUnnamedClaims(t *testing.T) {
	for _, reuse := range []bool{false, true} {
		t.Run(fmt.Sprintf("reuse=%v", reuse), func(t *testing.T) {
			db := todoTestDB(t)
			env := newTodoEnv(t, interruptedClaimStore{db})
			s, ctx := env.s, t.Context()
			root := requestTestSetup(t, env)
			first := requestTestPiece(t, s, root, "API")
			var plan *TaskPlan
			if reuse {
				plan = requestTestPlan(t, s, requestTestPiece(t, s, root, "Integration", first.ID))
			} else {
				task := inspectTestTask("")
				task.Machine, task.Title, task.PartOf, task.After = "server", "Integration", root.ID, []string{first.ID}
				if _, err := s.planTasksIn(ctx, "conv1", task); err != nil {
					t.Fatal(err)
				}
				plan = dispatchedFeedPlan(t, s, "conv1")
			}
			requestTestIdle(t, s)
			// Closing the prerequisite dispatches the start. Stop at that first claim.
			acceptTodo(t, s, first.ID)
			requestTestIdle(t, s)
			current, err := s.loadPlan(ctx, plan.ID)
			if err != nil {
				t.Fatal(err)
			}
			pt := current.Tasks[0]
			if pt.Queue == nil || !pt.Queue.Claimed {
				t.Fatalf("missing durable claim: %s %+v", current.State, pt.Queue)
			}
			restarted := newServiceOn(t, env.f, db)
			if err := restarted.ensureTodosLoaded(ctx); err != nil {
				t.Fatal(err)
			}
			if restarted.requestStartQueued(ctx, todoNow(restarted, pt.TodoID)) {
				t.Error("orphaned claim still suppresses the stall watch")
			}
			stop := restarted.tasks.launches.Track(pt.TodoID)
			restarted.sweepAdmissionQueue(ctx)
			requestTestIdle(t, restarted)
			stop()
			if len(taskStartMachines(env.f)) != 0 {
				t.Fatal("active attempt launched again")
			}
			env.f.mu.Lock()
			env.f.onStart = func(*fakeHub, map[string]any) {
				if !restarted.taskStartOnWay(pt.TodoID) {
					t.Error("inventory could settle this launch while the node was starting")
				}
			}
			env.f.mu.Unlock()
			for range 2 {
				restarted.sweepAdmissionQueue(ctx)
				requestTestIdle(t, restarted)
			}
			got := todoNow(restarted, pt.TodoID)
			if starts := taskStartMachines(env.f); len(starts) != 1 || len(got.Agents) != 1 || restarted.requestStartQueue(ctx, got) != nil {
				t.Fatalf("recovery: %d starts, %d linked agents, queue=%+v", len(starts), len(got.Agents), restarted.requestStartQueue(ctx, got))
			}
		})
	}
}

func TestDynamicPrerequisiteClaimsReserveTheSeat(t *testing.T) {
	db := todoTestDB(t)
	env := newTodoEnv(t, db)
	ctx, s := t.Context(), env.s
	root := requestTestSetup(t, env)
	first := requestTestPiece(t, s, root, "API")
	child := requestTestPiece(t, s, root, "Integration", first.ID)
	pt := inspectTestTask("")
	pt.Machine, pt.TodoID = "server", child.ID
	now := time.Now().UTC()
	// The live graph acquired After while this original plan was queued for capacity.
	pt.Queue = &TaskQueue{Key: "assistant-tasks.admission_load", Attempt: 1, QueuedAt: now, NextAt: now}
	p := &TaskPlan{ID: "plan_capacity", Conversation: "conv1", State: planStarted, Tasks: []PlanTask{pt}, CreatedAt: now, UpdatedAt: now}
	if err := s.savePlan(ctx, p); err != nil {
		t.Fatal(err)
	}
	s.sweepAdmissionQueue(ctx)
	requestTestIdle(t, s)
	requestTestBlockers(t, s, p.ID, 0, first.ID)
	env.f.mu.Lock()
	env.f.failStart = rpc.ErrClosed
	env.f.onStart = func(*fakeHub, map[string]any) {
		if !s.taskStartOnWay(child.ID) {
			t.Error("no start lock before dispatch")
		}
	}
	env.f.mu.Unlock()
	acceptTodo(t, s, first.ID)
	requestTestIdle(t, s)
	launch, err := db.TaskSeatLaunch(ctx, child.ID)
	if err != nil || launch.Agent.SessionID == "" || launch.PlanID != p.ID {
		t.Fatalf("unreserved launch %+v, %v", launch, err)
	}
	restarted := newServiceOn(t, env.f, db)
	restarted.sweepAdmissionQueue(ctx)
	requestTestIdle(t, restarted)
	if got := len(taskStartMachines(env.f)); got != 1 {
		t.Fatalf("uncertain launch started %d times", got)
	}
}

func TestQueuedStartSurvivesRunnerDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := dispatchTestService(t)
		setSettings(t, s, func(settings *Settings) { settings.Main = "conv1" })
		ctx := t.Context()
		first, err := s.createTodo(ctx, "Build", "Build the package.", "conv1", "")
		if err != nil {
			t.Fatal(err)
		}
		pieceTool(t, s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{{
			"title": "Check package", "prompt": "Verify the package.", "done_when": []string{"The package works."},
			"after": []string{first.ID}, "machine": "box", "cwd": "/code/app",
		}}})
		synctest.Wait()
		task := mustTodo(t, s, "Check package")
		if len(f.started()) != 0 {
			t.Fatal("started before the prerequisite")
		}
		f.failStart = &rpc.Error{Code: "draining", Message: "draining"}
		acceptTodo(t, s, first.ID)
		for attempt := 1; attempt <= 2; attempt++ {
			s.sweepAdmissionQueue(ctx)
			synctest.Wait()
			current := todoNow(s, task.ID)
			p, i, err := s.currentPlanAssignment(ctx, current)
			if err != nil {
				t.Fatal(err)
			}
			q := p.Tasks[i].Queue
			if q == nil || q.Claimed || q.Attempt != attempt || !q.NextAt.After(time.Now()) || current.FailedStart() || len(current.Agents) != 0 {
				t.Fatalf("attempt %d: queue=%+v error=%q agents=%d", attempt, q, current.StartError, len(current.Agents))
			}
			cards, err := s.taskCards(ctx, []FeedItem{{Kind: feedPlan, Ref: p.ID}}, map[string]*TaskPlan{p.ID: p})
			if err != nil || len(cards) != 1 || cards[0].State != "waiting" || strings.Contains(feedKinds(s, "conv1"), "receipt") {
				t.Fatalf("cards=%+v feed=%s err=%v", cards, feedKinds(s, "conv1"), err)
			}
			s.sweepAdmissionQueue(ctx)
			synctest.Wait()
			if got := len(f.started()); got != attempt {
				t.Fatalf("starts before retry due: %d", got)
			}
			<-time.After(time.Until(q.NextAt))
		}
		f.failStart = nil
		for range 2 {
			s.sweepAdmissionQueue(ctx)
			synctest.Wait()
		}
		got := todoNow(s, task.ID)
		if len(f.started()) != 3 || len(got.Agents) != 1 || got.FailedStart() || onlyPlanOf(t, s, task.Title).Queue != nil {
			t.Fatalf("after recovery: starts=%d agents=%d start error=%q", len(f.started()), len(got.Agents), got.StartError)
		}
	})
}
