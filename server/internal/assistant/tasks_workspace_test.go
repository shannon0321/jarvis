package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/planwire"
	"github.com/shannon0321/jarvis/server/internal/assistant/planwire/plandecode"
	"github.com/shannon0321/jarvis/server/internal/assistant/repository"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func workspaceTaskService(t *testing.T) (*Service, *fakeHub) {
	t.Helper()
	s, f := dispatchTestService(t)
	f.nodes = map[string]nodeAnswer{
		"worktree.status": func(string, json.RawMessage) (any, error) {
			return proto.WorktreeStatus{Path: "/code/app", Branch: "main"}, nil
		},
		"workspace.resolve": func(_ string, raw json.RawMessage) (any, error) {
			var in struct{ Path string }
			_ = json.Unmarshal(raw, &in)
			return proto.Workspace{Cwd: strings.TrimSuffix(in.Path, "/"), Available: true}, nil
		},
		"workspaces.list": func(string, json.RawMessage) (any, error) {
			return proto.WorkspacesResponse{Workspaces: []proto.Workspace{
				{ID: "ws-one", Source: "herdr", SourceID: "ws-one", Cwd: "/code/other", Branch: "fix/login", Available: true},
			}}, nil
		},
	}
	return s, f
}

// chooseWorkspace is plan p with the workspace choices (a TaskWorkspace's JSON each, one per task; the last serves the
// tasks after it) its card edit made, resolved as the card's Start resolves them: task_plan itself takes no workspace, so
// a choice reaches the plan the way the owner's does. The error is a choice's own refusal.
func chooseWorkspace(s *Service, p *TaskPlan, choices ...string) (*TaskPlan, error) {
	ctx := context.Background()
	for i := range p.Tasks {
		choice := choices[min(i, len(choices)-1)]
		if choice == "" {
			continue
		}
		var w TaskWorkspace
		if err := json.Unmarshal([]byte(choice), &w); err != nil {
			return nil, err
		}
		task := &p.Tasks[i]
		task.Workspace, task.WorkspaceResolved, task.WorkspaceInferred = &w, nil, false
		if err := s.validateTaskWorkspace(ctx, task); err != nil {
			return nil, err
		}
	}
	if ok, err := s.movePlan(ctx, p, planOpen); err != nil || !ok {
		return nil, fmt.Errorf("keep the plan with its workspace: %v %v", ok, err)
	}
	return p, nil
}

// prepareWorkspacePlan seeds an unstarted plan from task_plan wire JSON args and applies optional workspace choices
// without starting agents yet, so workspace resolution and admission can be tested independently.
func prepareWorkspacePlan(t testing.TB, s *Service, conversation, args string, choices ...string) (*TaskPlan, error) {
	t.Helper()
	ctx := context.Background()
	wire, _, problems := plandecode.Decode(json.RawMessage(args), prompts.Tool("task_plan").InputSchema, true)
	if err := planwire.Rejected(problems); err != nil {
		return nil, err
	}
	tasks := make([]PlanTask, 0, len(wire))
	for _, w := range wire {
		pt := planTaskOf(w)
		pt.ReservedTodoID = firstNonEmpty(pt.ReuseTodo, "todo_"+randomHex(8))
		if err := pt.normalizeMachinePolicy(); err != nil {
			return nil, err
		}
		if !s.placeTask(ctx, &pt) {
			return nil, fmt.Errorf("unknown machine %q", pt.Machine)
		}
		if err := s.validateTaskWorkspace(ctx, &pt); err != nil {
			return nil, err
		}
		tasks = append(tasks, pt)
	}
	id := saveStoredPlan(t, s, conversation, tasks...)
	p, err := s.loadPlan(ctx, id)
	if err != nil {
		return nil, err
	}
	if len(choices) > 0 {
		return chooseWorkspace(s, p, choices...)
	}
	return p, nil
}

func workspacePlan(t *testing.T, s *Service, choice string) *TaskPlan {
	t.Helper()
	args := `{"tasks":[{"title":"Fix login","prompt":"Fix login and add tests","machine":"box","cwd":"/code/app"}]}`
	p, err := prepareWorkspacePlan(t, s, "workspace-chat", args, choice)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestConcurrentTaskPlansKeepSharedRepositoryDirectory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeHub()
		f.sessions["box"] = nil
		f.launcherList = []proto.Launcher{{Name: "claude", Agent: "claude"}}
		f.ownModels = true
		f.nodes = map[string]nodeAnswer{
			"worktree.status": func(string, json.RawMessage) (any, error) {
				return proto.WorktreeStatus{Path: "/code/app", Branch: "main"}, nil
			},
			"workspace.resolve": func(_ string, raw json.RawMessage) (any, error) {
				var in struct{ Path string }
				_ = json.Unmarshal(raw, &in)
				return proto.Workspace{Cwd: strings.TrimSuffix(in.Path, "/"), Available: true}, nil
			},
			"git.status": func(string, json.RawMessage) (any, error) {
				return proto.RepositoryIdentity{Version: 1, IsRepo: true, Root: "/code/app", Origin: "github.com/example/app"}, nil
			},
		}
		s := newServiceOn(t, f, newMemRepoStore())
		parsed, err := repository.Parse("https://github.com/example/app", "")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.store().PutSetting(t.Context(), repositoriesKey, repositoryDocument{
			Revision: 1,
			Repositories: []RepositoryBinding{{
				Identity:     parsed,
				ID:           "repo_app",
				TaskWorkflow: repository.TaskWorkflowSharedBranch,
				VerifiedAt:   time.Now().UTC(),
			}},
		}); err != nil {
			t.Fatal(err)
		}
		goTogether := make(chan struct{})
		results := make(chan error, 2)
		for conversation, title := range map[string]string{"first-plan": "Inspect repository", "second-plan": "Write the changelog"} {
			args := json.RawMessage(`{"tasks":[{"title":"` + title + `","prompt":"Read the documentation","machine":"box","cwd":"/code/app","done_when":["Documented"]}]}`)
			go func() {
				<-goTogether
				_, err := s.toolTaskPlanFrom(t.Context(), "box", conversation, args)
				results <- err
			}()
		}
		close(goTogether)
		for range 2 {
			if err := <-results; err != nil {
				t.Fatal(err)
			}
		}
		synctest.Wait()
		starts := f.started()
		if len(starts) != 2 {
			t.Fatalf("expected both plans to start in the shared directory, got %v", starts)
		}
		for _, start := range starts {
			if start["cwd"] != "/code/app" {
				t.Fatalf("dispatch changed the selected directory: %v", start)
			}
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, call := range f.calls {
			switch call.Method {
			case "worktree.prepare", "worktree.create", "worktree.add":
				t.Errorf("task_plan called %s", call.Method)
			}
		}
	})
}

func TestLateWorkspaceStartFailureLeavesClosedTodoAlone(t *testing.T) {
	for _, state := range []string{"cancelled", "done"} {
		t.Run(state, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := context.Background()
				s, f := workspaceTaskService(t)
				p := workspacePlan(t, s, "")
				setSettings(t, s, func(v *Settings) { v.Main = p.Conversation })
				creating, reply := make(chan struct{}), make(chan struct{})
				defer close(reply)
				f.answerNode(DeviceSessionStart, func(string, json.RawMessage) (any, error) {
					f.mu.Unlock()
					defer f.mu.Lock()
					close(creating)
					<-reply
					return nil, errors.New("session launch was refused")
				})
				if _, err := dispatchStoredPlan(ctx, s, p.ID); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				select {
				case <-creating:
				default:
					t.Fatal("dispatch did not reach session start")
				}
				todo := onlyTodo(s)
				s.superviseTodo(ctx, todo.ID, p.Conversation, nil, 0)
				if state == "cancelled" {
					args, err := json.Marshal(closeTaskArgsFor(todo.ID, "unwanted", "no longer needed"))
					if err != nil {
						t.Fatal(err)
					}
					if _, err := s.toolTaskReview(ctx, p.Conversation, args); err != nil {
						t.Fatal(err)
					}
				} else if _, err := s.editTodo(ctx, todo.ID, db.TodoEdit{Done: new(true)}); err != nil {
					t.Fatal(err)
				}
				closed := todoNow(s, todo.ID)
				if closed.DoneAt == nil || closed.Cancelled() != (state == "cancelled") {
					t.Fatalf("fixture did not close as %s: %+v", state, closed)
				}
				// Keep the outbox from draining before the test checks what was enqueued.
				stopped, cancel := context.WithCancel(ctx)
				cancel()
				s.running.Store(&stopped)
				reply <- struct{}{}
				synctest.Wait()

				got := todoNow(s, todo.ID)
				if got.StartError != "" || got.DoneAt == nil || !got.DoneAt.Equal(*closed.DoneAt) || got.DoneBy != closed.DoneBy ||
					got.DoneReason != closed.DoneReason || got.Cancelled() != closed.Cancelled() || !got.UpdatedAt.Equal(closed.UpdatedAt) {
					t.Errorf("late failure changed the %s todo: doneBy=%q, doneAt=%v, startError=%q", state, got.DoneBy, got.DoneAt, got.StartError)
				}
				s.supervise.mu.Lock()
				fault, queued := s.supervise.Pending[(superviseSignal{Todo: todo.ID, Kind: sigWorkerFault}).id()]
				s.supervise.mu.Unlock()
				if queued {
					t.Errorf("late failure queued a worker_fault: %+v", fault)
				}
				saved, err := s.loadPlan(ctx, p.ID)
				if err != nil {
					t.Fatal(err)
				}
				if saved.Tasks[0].Error != "" || strings.Contains(feedKinds(s, p.Conversation), feedReceipt) {
					t.Errorf("late failure recorded a failed dispatch: plan error=%q, feed=%q", saved.Tasks[0].Error, feedKinds(s, p.Conversation))
				}
			})
		})
	}
}

func TestTaskWorkspaceJSONValidationRejectsInvalidChoices(t *testing.T) {
	for _, choice := range []string{`"invalid"`, `{}`, `{"existing":""}`, `{"existing":"x","new":{}}`} {
		var ws TaskWorkspace
		if err := json.Unmarshal([]byte(choice), &ws); err == nil {
			t.Fatalf("%s was accepted: %+v", choice, ws)
		}
	}
}

func TestTaskPlanRejectsMissingDirectoryBeforeCreatingTodo(t *testing.T) {
	t.Run("new node workspace.resolve returns no_folder", func(t *testing.T) {
		s, f := dispatchTestService(t)
		f.nodes = map[string]nodeAnswer{
			"workspace.resolve": func(_ string, raw json.RawMessage) (any, error) {
				var in struct{ Path string }
				_ = json.Unmarshal(raw, &in)
				return nil, &rpc.Error{Code: proto.CodeNoFolder, Message: "missing " + in.Path}
			},
		}
		args := `{"tasks":[{"title":"Check","prompt":"Inspect repo","machine":"box","cwd":"/srv/other-device/missing","done_when":["verified"]}]}`
		_, err := s.toolTaskPlanFrom(context.Background(), "box", "conv1", json.RawMessage(args))
		if err == nil || !strings.Contains(err.Error(), "written=false") || !strings.Contains(err.Error(), "/srv/other-device/missing") {
			t.Fatalf("expected fail-fast rejection, got %v", err)
		}
		if todos := s.todosOf(context.Background(), "*"); len(todos) != 0 {
			t.Fatalf("rejected task_plan created todos: %+v", todos)
		}
		if len(f.started()) != 0 {
			t.Fatalf("rejected task_plan started agents: %+v", f.started())
		}
	})

	t.Run("older node empty workspace.resolve dispatches as before", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s, f := dispatchTestService(t)
			f.nodes = map[string]nodeAnswer{
				"workspace.resolve": func(string, json.RawMessage) (any, error) {
					return proto.Workspace{}, nil
				},
			}
			args := `{"tasks":[{"title":"Check","prompt":"Inspect repo","machine":"box","cwd":"/code/non-git","done_when":["verified"]}]}`
			if _, err := s.toolTaskPlanFrom(context.Background(), "box", "conv1", json.RawMessage(args)); err != nil {
				t.Fatalf("older node empty workspace.resolve should dispatch as before, got %v", err)
			}
			synctest.Wait()
		})
	})

	t.Run("workerPlacementProblems rejects missing worker directory and tolerates uncheckable errors", func(t *testing.T) {
		s, f := dispatchTestService(t)
		f.nodes = map[string]nodeAnswer{
			"workspace.resolve": func(_ string, raw json.RawMessage) (any, error) {
				var in struct{ Path string }
				_ = json.Unmarshal(raw, &in)
				switch in.Path {
				case "/code/worker-missing":
					return nil, &rpc.Error{Code: proto.CodeNoFolder, Message: "missing"}
				case "/code/worker-uncheckable":
					return nil, errors.New("unknown method workspace.resolve")
				default:
					return proto.Workspace{}, nil
				}
			},
		}
		problems := s.workerPlacementProblems(context.Background(), 0, PlanTask{
			Title: "Team", Prompt: "Build", Machine: "box", Cwd: "/code/ok",
			Workers: []planwire.Worker{
				{Title: "Primary", Prompt: "Main", Machine: "box", Cwd: "/code/ok"},
				{Title: "Helper", Prompt: "Help", Machine: "box", Cwd: "/code/worker-missing"},
			},
		})
		if len(problems) == 0 || !strings.Contains(problems[0].Error(), "/code/worker-missing") {
			t.Fatalf("expected worker placement missing-dir problem, got %v", problems)
		}
		if problems := s.workerPlacementProblems(context.Background(), 0, PlanTask{
			Title: "Team", Prompt: "Build", Machine: "box", Cwd: "/code/ok",
			Workers: []planwire.Worker{
				{Title: "Primary", Prompt: "Main", Machine: "box", Cwd: "/code/ok"},
				{Title: "Helper", Prompt: "Help", Machine: "box", Cwd: "/code/worker-uncheckable"},
			},
		}); len(problems) != 0 {
			t.Fatalf("uncheckable worker status should not refuse dispatch, got %v", problems)
		}
	})
}

func TestTaskPlanCreateDirGuardrails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := dispatchTestService(t)
		existing := map[string]bool{"/code": true}
		f.nodes = map[string]nodeAnswer{
			"workspace.resolve": func(_ string, raw json.RawMessage) (any, error) {
				var in struct{ Path string }
				_ = json.Unmarshal(raw, &in)
				if existing[in.Path] {
					return proto.Workspace{ID: in.Path, Cwd: in.Path, Available: true}, nil
				}
				return nil, &rpc.Error{Code: proto.CodeNoFolder, Message: "missing " + in.Path}
			},
		}

		// 1. Missing parent is rejected even with create_dir=true.
		badParent := `{"tasks":[{"title":"New","prompt":"Init","machine":"box","cwd":"/no-parent/sub/app","create_dir":true,"done_when":["done"]}]}`
		if _, err := s.toolTaskPlanFrom(context.Background(), "box", "conv1", json.RawMessage(badParent)); err == nil || !strings.Contains(err.Error(), "written=false") {
			t.Fatalf("missing parent should be rejected, got %v", err)
		}

		// 2. Managed/worktree path is rejected even if its parent exists and create_dir=true.
		existing["/home/me/.herdr/worktrees/repo"] = true
		badWT := `{"tasks":[{"title":"WT","prompt":"Init","machine":"box","cwd":"/home/me/.herdr/worktrees/repo/deleted-wt","create_dir":true,"done_when":["done"]}]}`
		if _, err := s.toolTaskPlanFrom(context.Background(), "box", "conv1", json.RawMessage(badWT)); err == nil || !strings.Contains(err.Error(), "written=false") {
			t.Fatalf("worktree path should be rejected, got %v", err)
		}
		if todos := s.todosOf(context.Background(), "*"); len(todos) != 0 {
			t.Fatalf("rejected plans created todos: %+v", todos)
		}

		// 3. Single-level under existing parent succeeds and forwards create_dir=true to session.start.
		okPlan := `{"tasks":[{"title":"Init","prompt":"Bootstrap project","machine":"box","cwd":"/code/new-app","create_dir":true,"done_when":["done"]}]}`
		if _, err := s.toolTaskPlanFrom(context.Background(), "box", "conv1", json.RawMessage(okPlan)); err != nil {
			t.Fatalf("valid create_dir task_plan failed: %v", err)
		}
		synctest.Wait()
		starts := f.started()
		if len(starts) != 1 || starts[0]["cwd"] != "/code/new-app" || starts[0]["create_dir"] != true {
			t.Fatalf("session.start params = %+v, want cwd=/code/new-app create_dir=true", starts)
		}
	})
}
