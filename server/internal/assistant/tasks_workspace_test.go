package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/shannon0321/jarvis/server/internal/assistant/planwire"
	"github.com/shannon0321/jarvis/server/internal/assistant/planwire/plandecode"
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
		if err := s.resolveTaskWorkspace(ctx, task); err != nil {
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
		if err := pt.normalizeMachinePolicy(); err != nil {
			return nil, err
		}
		if !s.placeTask(ctx, &pt) {
			return nil, fmt.Errorf("unknown machine %q", pt.Machine)
		}
		if err := s.resolveTaskWorkspace(ctx, &pt); err != nil {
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

func TestTaskWorkspaceNewUsesEngineAndPersistsActualCwd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := workspaceTaskService(t)
		p := workspacePlan(t, s, `"new"`)
		if len(f.starts) != 0 {
			t.Fatal("preview started an agent")
		}
		p, err := dispatchStoredPlan(context.Background(), s, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		saved, _ := s.loadPlan(context.Background(), p.ID)
		wantBranch := "task/" + p.Tasks[0].TodoID
		if len(f.worktrees) < 2 {
			t.Fatalf("task did not use the machine engine: %v", f.worktrees)
		}
		create := f.worktrees[len(f.worktrees)-1]
		if create["branch"] != wantBranch || len(f.starts) != 1 || f.starts[0]["workspace_id"] != "ws-new" || f.starts[0]["reopen_worktree_workspace"] != true {
			t.Fatalf("create=%v starts=%v; want branch %s", create, f.starts, wantBranch)
		}
		path := create["path"].(string)
		if !strings.HasPrefix(path, "/wt/app/") || saved.Tasks[0].Cwd != path || onlyTodo(s).Agents[0].Cwd != path {
			t.Fatalf("actual path lost: plan=%+v todo=%+v", saved, onlyTodo(s))
		}
	})
}

func TestTaskWorkspaceCreateFailureStartsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := workspaceTaskService(t)
		f.failWorktree = errors.New("branch already checked out")
		p := workspacePlan(t, s, `"new"`)
		if _, err := dispatchStoredPlan(context.Background(), s, p.ID); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		saved, _ := s.loadPlan(context.Background(), p.ID)
		if len(f.starts) != 0 || !strings.Contains(saved.Tasks[0].Error, "branch already checked out") || onlyTodo(s).StartError == "" {
			t.Fatalf("failed creation was not a dispatch failure: starts=%v plan=%+v", f.starts, saved)
		}
	})
}

func TestLateWorkspaceStartFailureLeavesClosedTodoAlone(t *testing.T) {
	for _, state := range []string{"cancelled", "done"} {
		t.Run(state, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := context.Background()
				s, f := workspaceTaskService(t)
				p := workspacePlan(t, s, `"new"`)
				setSettings(t, s, func(v *Settings) { v.Main = p.Conversation })
				creating, reply := make(chan struct{}), make(chan struct{})
				defer close(reply)
				f.answerNode(DeviceWorktreeCreate, func(string, json.RawMessage) (any, error) {
					f.mu.Unlock()
					defer f.mu.Lock()
					close(creating)
					<-reply
					return nil, errors.New("workspace creation timed out")
				})
				if _, err := dispatchStoredPlan(ctx, s, p.ID); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				select {
				case <-creating:
				default:
					t.Fatal("dispatch did not reach workspace creation")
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

func TestTaskWorkspaceUsesReturnedEnginePathNotPreview(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := workspaceTaskService(t)
		f.nodes[DeviceWorktreeCreate] = func(_ string, raw json.RawMessage) (any, error) {
			var in struct{ Branch string }
			_ = json.Unmarshal(raw, &in)
			return proto.WorktreeCreateResult{Path: "/engine/actual-checkout", Branch: in.Branch, WorkspaceID: "engine-id"}, nil
		}
		p := workspacePlan(t, s, `"new"`)
		if p.Tasks[0].WorkspaceResolved.Path == "/engine/actual-checkout" {
			t.Fatal("fixture preview must differ from the final engine answer")
		}
		if _, err := dispatchStoredPlan(context.Background(), s, p.ID); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		saved, _ := s.loadPlan(context.Background(), p.ID)
		if saved.Tasks[0].Cwd != "/engine/actual-checkout" || onlyTodo(s).Agents[0].Cwd != "/engine/actual-checkout" ||
			f.starts[0]["cwd"] != "/engine/actual-checkout" || f.starts[0]["workspace_id"] != "engine-id" {
			t.Fatalf("engine answer lost: plan=%+v starts=%v", saved, f.starts)
		}
	})
}

func TestTaskWorkspaceOwnershipIsMachineLocalAndOnlyActiveLinks(t *testing.T) {
	s, _ := workspaceTaskService(t)
	ctx := context.Background()
	owner, _ := s.createTodo(ctx, "Writer", "", "other-chat", "")
	if err := s.linkTodoAgent(ctx, owner.ID, "box", "writer", "", "/code/app", ""); err != nil {
		t.Fatal(err)
	}
	if s.taskWorkspaceOwner(ctx, "another-machine", "/code/app", "", false) != nil ||
		s.taskWorkspaceOwner(ctx, "box", "/code/other", "", false) != nil ||
		s.taskWorkspaceOwner(ctx, "box", "/code/app", owner.ID, false) != nil {
		t.Fatal("ownership leaked across machine, path, or the same task")
	}
	if s.taskWorkspaceOwner(ctx, "box", "/code/app/", "", false) == nil {
		t.Fatal("active canonical path was not occupied")
	}
	todoEdit := s.todos.Edit()
	todoEdit.Item(owner.ID).Agents[0].ReleasedAt = &owner.CreatedAt
	todoEdit.Close()
	if s.taskWorkspaceOwner(ctx, "box", "/code/app", "", false) != nil {
		t.Fatal("released task still occupies the checkout")
	}
}

func TestTaskWorkspaceExistingBusyRefusesWithOwner(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := workspaceTaskService(t)
		ctx := context.Background()
		owner, err := s.createTodo(ctx, "Existing writer", "", "other-chat", "")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.linkTodoAgent(ctx, owner.ID, "box", "writer", owner.Title, "/code/app", ""); err != nil {
			t.Fatal(err)
		}
		p := workspacePlan(t, s, `{"existing":"/code/app/"}`)
		_, err = dispatchStoredPlan(ctx, s, p.ID)
		synctest.Wait()
		saved, _ := s.loadPlan(ctx, p.ID)
		reason := saved.Tasks[0].Error
		if err != nil {
			reason = err.Error()
		}
		if len(f.starts) != 0 || !strings.Contains(reason, owner.ID) || !strings.Contains(reason, owner.Title) {
			t.Fatalf("busy workspace was not refused with owner: err=%v plan=%+v starts=%v", err, saved, f.starts)
		}
	})
}

func TestTaskWorkspaceNoneDoesNotCreate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := workspaceTaskService(t)
		p := workspacePlan(t, s, `"none"`)
		if _, err := dispatchStoredPlan(context.Background(), s, p.ID); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if len(f.worktrees) != 0 || len(f.starts) != 1 || f.starts[0]["cwd"] != "/code/app" {
			t.Fatalf("none created a workspace: %v %v", f.worktrees, f.starts)
		}
	})
}

func TestTaskWorkspaceDefaultsAndPreference(t *testing.T) {
	for _, tc := range []struct {
		name, preference, explicit, want string
		git, busy                        bool
	}{
		{name: "default reuses free cwd", git: true, want: `"existing":"/code/app"`},
		{name: "prefer new isolates", preference: preferNew, git: true, want: `"workspace":"new"`},
		{name: "busy defaults new", git: true, busy: true, want: `"workspace":"new"`},
		{name: "non git needs none", preference: preferNew, want: `"workspace":"none"`},
		{name: "explicit existing wins", preference: preferNew, git: true, explicit: `{"existing":"/code/other"}`, want: `"existing":"/code/other"`},
		{name: "explicit none wins", preference: preferNew, git: true, explicit: `"none"`, want: `"workspace":"none"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f := workspaceTaskService(t)
			ctx := context.Background()
			if tc.preference != "" {
				setSettings(t, s, func(v *Settings) { v.TaskWorkspacePreference = tc.preference })
			}
			if !tc.git {
				f.nodes["worktree.status"] = func(string, json.RawMessage) (any, error) { return proto.WorktreeStatus{}, nil }
			}
			if tc.busy {
				owner, _ := s.createTodo(ctx, "writer", "", "owner-chat", "")
				if err := s.linkTodoAgent(ctx, owner.ID, "box", "writer", "", "/code/app", ""); err != nil {
					t.Fatal(err)
				}
			}
			task := PlanTask{Machine: "box", Cwd: "/code/app"}
			if tc.explicit != "" {
				if err := json.Unmarshal([]byte(tc.explicit), &task.Workspace); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.resolveTaskWorkspace(ctx, &task); err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal(task)
			if !strings.Contains(string(raw), tc.want) {
				t.Fatalf("got %s, want %s", raw, tc.want)
			}
		})
	}
}

func TestTaskWorkspacePreferenceIsRecheckedWhenDispatching(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := workspaceTaskService(t)
		p := workspacePlan(t, s, "")
		if p.Tasks[0].Workspace.Mode != workspaceExisting {
			t.Fatal("default preference did not reuse the free checkout")
		}
		setSettings(t, s, func(v *Settings) { v.TaskWorkspacePreference = preferNew })
		if _, err := dispatchStoredPlan(context.Background(), s, p.ID); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		saved, _ := s.loadPlan(context.Background(), p.ID)
		if !saved.Tasks[0].WorkspaceResolved.Created || len(f.starts) != 1 || f.starts[0]["cwd"] == "/code/app" {
			t.Fatalf("dispatch ignored the saved preference: plan=%+v starts=%v", saved, f.starts)
		}
	})
}

func TestTaskWorkspaceExistingCatalogIDsAndCanonicalPath(t *testing.T) {
	for _, id := range []string{"ws-one", qualifyWorkspace("box", proto.Workspace{ID: "ws-one", Source: "herdr", SourceID: "ws-one"}).ID} {
		t.Run(id, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, f := workspaceTaskService(t)
				p := workspacePlan(t, s, `{"existing":"`+id+`"}`)
				if p.Tasks[0].WorkspaceResolved.Path != "/code/other" {
					t.Fatalf("catalog ID did not resolve: %+v", p.Tasks[0])
				}
				if _, err := dispatchStoredPlan(context.Background(), s, p.ID); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if len(f.starts) != 1 || f.starts[0]["cwd"] != "/code/other" || f.starts[0]["workspace_id"] != "ws-one" {
					t.Fatalf("catalog selection lost: %v", f.starts)
				}
				if len(f.worktrees) != 0 {
					t.Fatalf("existing created a tree: %v", f.worktrees)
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

func TestTaskWorkspaceRetryKeepsCreatedCheckout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := workspaceTaskService(t)
		f.failStart = errors.New("launcher failed")
		p := workspacePlan(t, s, `{"new":{"branch":"fix/Login"}}`)
		if _, err := dispatchStoredPlan(context.Background(), s, p.ID); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		saved, _ := s.loadPlan(context.Background(), p.ID)
		if !saved.Tasks[0].WorkspaceResolved.Created {
			t.Fatalf("checkout was not recorded after failed launch: %+v", saved)
		}
		f.failStart = nil
		if _, err := s.retryTask(context.Background(), saved.Tasks[0].TodoID); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		creates := 0
		for _, call := range f.worktrees {
			if call["method"] == DeviceWorktreeCreate {
				creates++
			}
		}
		if creates != 1 || len(f.starts) != 2 || f.starts[1]["cwd"] != "/wt/app/fix-login" || len(onlyTodo(s).Agents) != 1 {
			t.Fatalf("retry made another checkout or lost cwd: creates=%d starts=%v", creates, f.starts)
		}
	})
}

func TestTaskWorkspaceConcurrentExistingStartsCannotBothWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := workspaceTaskService(t)
		args := `{"tasks":[
			{"title":"Writer one","prompt":"Write one","machine":"box","cwd":"/code/app"},
			{"title":"Writer two","prompt":"Write two","machine":"box","cwd":"/code/app"}
		]}`
		p, err := prepareWorkspacePlan(t, s, "workspace-chat", args, `{"existing":"/code/app"}`)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := dispatchStoredPlan(context.Background(), s, p.ID); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		saved, _ := s.loadPlan(context.Background(), p.ID)
		failures := 0
		for _, task := range saved.Tasks {
			if strings.Contains(task.Error, "occupied by task") {
				failures++
			}
		}
		if failures != 1 || len(f.starts) != 1 {
			t.Fatalf("writers were not serialized: starts=%v plan=%+v", f.starts, saved)
		}
	})
}

func TestTaskWorkspaceSettingsHTTPAndApproval(t *testing.T) {
	s, f := workspaceTaskService(t)
	f.settings = nil
	s = newTestService(t, f)
	if s.view(context.Background(), false).TaskWorkspacePreference != preferExisting {
		t.Fatal("default is not prefer-existing")
	}
	for _, v := range []string{preferNew, preferExisting} {
		w := request(s, http.MethodPut, "/api/v1/assistant", `{"task_workspace_preference":"`+v+`"}`)
		if w.Code != http.StatusOK || s.settings(context.Background()).taskWorkspacePreference() != v {
			t.Fatalf("PUT %s: %d %s", v, w.Code, w.Body.String())
		}
	}
	w := request(s, http.MethodPut, "/api/v1/assistant", `{"task_workspace_preference":"invented-root"}`)
	if w.Code != http.StatusBadRequest || s.settings(context.Background()).taskWorkspacePreference() != preferExisting {
		t.Fatalf("invalid preference changed settings: %d %s", w.Code, w.Body.String())
	}
	change, err := s.setTaskWorkspacePreference(context.Background(), json.RawMessage(`"prefer-new"`))
	if err != nil {
		t.Fatal(err)
	}
	if s.settings(context.Background()).taskWorkspacePreference() != preferExisting {
		t.Fatal("tool changed preference before approval")
	}
	if _, err := change.apply(context.Background()); err != nil {
		t.Fatal(err)
	}
	task := PlanTask{Machine: "box", Cwd: "/code/app"}
	if err := s.resolveTaskWorkspace(context.Background(), &task); err != nil || task.Workspace.Mode != workspaceNew {
		t.Fatalf("saved preference did not affect dispatch: %+v, %v", task, err)
	}
}

// cannotPrepare is the node's answer to worktree.prepare on an engine without checkouts, as it crosses the wire:
// the default engine is a runtime such as Paseo (no terminal host on the node) or a host without checkout support.
func cannotPrepare(kind string) error {
	return &rpc.Error{Code: "worktree_unsupported", Message: "unsupported: " + kind + " cannot do this"}
}

// busyCwdService is a machine whose worktree.prepare answers prepareErr (nil: it prepares checkouts), with /code/app
// already written in by another task.
func busyCwdService(t *testing.T, prepareErr error) (*Service, *fakeHub) {
	t.Helper()
	s, f := workspaceTaskService(t)
	if prepareErr != nil {
		f.nodes[DeviceWorktreePrepare] = func(string, json.RawMessage) (any, error) { return nil, prepareErr }
	}
	owner, err := s.createTodo(context.Background(), "Other writer", "", "other-chat", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.linkTodoAgent(context.Background(), owner.ID, "box", "writer", owner.Title, "/code/app", ""); err != nil {
		t.Fatal(err)
	}
	return s, f
}

func TestTaskWorkspaceInferredFallsBackToCwdWhenEngineCannotPrepare(t *testing.T) {
	for _, kind := range []string{"paseo", "herdr-core"} {
		t.Run(kind, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, f := busyCwdService(t, cannotPrepare(kind))
				p := workspacePlan(t, s, "")
				if _, err := dispatchStoredPlan(context.Background(), s, p.ID); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				saved, _ := s.loadPlan(context.Background(), p.ID)
				task := saved.Tasks[0]
				if task.Error != "" || len(f.starts) != 1 || f.starts[0]["cwd"] != "/code/app" {
					t.Fatalf("inferred task did not start in its cwd: error=%q starts=%v", task.Error, f.starts)
				}
				if task.Workspace.Mode != workspaceNone || task.WorkspaceResolved == nil || !task.WorkspaceResolved.Shared ||
					task.WorkspaceResolved.Path != "/code/app" || task.WorkspaceResolved.Created {
					t.Fatalf("fallback not recorded as a shared cwd: workspace=%+v resolved=%+v", task.Workspace, task.WorkspaceResolved)
				}
				for _, call := range f.worktrees {
					if call["method"] == DeviceWorktreeCreate {
						t.Fatalf("created a checkout on an engine that cannot: %v", f.worktrees)
					}
				}
			})
		})
	}
}

func TestTaskWorkspaceSharedFallbackPersistsWhenBusyAppearsAtAdmission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := workspaceTaskService(t)
		f.nodes[DeviceWorktreePrepare] = func(string, json.RawMessage) (any, error) {
			return nil, cannotPrepare("paseo")
		}
		args := `{"tasks":[
			{"title":"Writer one","prompt":"Write one","machine":"box","cwd":"/code/app"},
			{"title":"Writer two","prompt":"Write two","machine":"box","cwd":"/code/app"}
		]}`
		if _, err := s.toolTaskPlan(context.Background(), "workspace-chat", json.RawMessage(args)); err != nil {
			t.Fatal(err)
		}
		p := dispatchedFeedPlan(t, s, "workspace-chat")
		synctest.Wait()
		saved, _ := s.loadPlan(context.Background(), p.ID)
		if len(f.starts) != 2 {
			t.Fatalf("starts=%v", f.starts)
		}
		shared := 0
		for i, task := range saved.Tasks {
			t.Logf("saved task %d: mode=%s resolved=%+v", i, task.Workspace.Mode, task.WorkspaceResolved)
			if task.WorkspaceResolved != nil && task.WorkspaceResolved.Shared {
				shared++
				if task.Workspace.Mode != workspaceNone {
					t.Fatalf("shared task is not none: %+v", task)
				}
			}
		}
		if shared != 1 {
			t.Fatalf("one task actually shared the cwd, but saved plans mark %d shared: tasks=%+v", shared, saved.Tasks)
		}
	})
}

func TestTaskWorkspaceInferredPreferNewFallsBackToFreeCwd(t *testing.T) {
	s, f := workspaceTaskService(t)
	f.nodes[DeviceWorktreePrepare] = func(string, json.RawMessage) (any, error) { return nil, cannotPrepare("paseo") }
	setSettings(t, s, func(v *Settings) { v.TaskWorkspacePreference = preferNew })
	task := PlanTask{Machine: "box", Cwd: "/code/app"}
	if err := s.resolveTaskWorkspace(context.Background(), &task); err != nil {
		t.Fatal(err)
	}
	if task.Workspace.Mode != workspaceExisting || task.Workspace.Existing != "/code/app" ||
		task.WorkspaceResolved.Path != "/code/app" || task.WorkspaceResolved.Shared {
		t.Fatalf("free cwd not reused: workspace=%+v resolved=%+v", task.Workspace, task.WorkspaceResolved)
	}
}

// Only the node's "cannot" code falls back: any other failure to prepare (a host missing from the machine, an old node
// that sends no code) still stops the task rather than silently sharing a directory.
func TestTaskWorkspaceInferredOtherPrepareFailuresStillFail(t *testing.T) {
	for _, prepareErr := range []error{errors.New("no orca host on this machine"), errors.New("unsupported: herdr-core cannot do this")} {
		s, f := workspaceTaskService(t)
		f.nodes[DeviceWorktreePrepare] = func(string, json.RawMessage) (any, error) { return nil, prepareErr }
		setSettings(t, s, func(v *Settings) { v.TaskWorkspacePreference = preferNew })
		task := PlanTask{Machine: "box", Cwd: "/code/app"}
		if err := s.resolveTaskWorkspace(context.Background(), &task); err == nil || !strings.Contains(err.Error(), prepareErr.Error()) {
			t.Fatalf("%v: fell back instead of failing: err=%v workspace=%+v", prepareErr, err, task.Workspace)
		}
	}
}

func TestTaskWorkspaceNewTheCardPicksStillFailsWhenEngineCannotPrepare(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := busyCwdService(t, cannotPrepare("paseo"))
		args := `{"tasks":[{"title":"Fix login","prompt":"Fix login and add tests","machine":"box","cwd":"/code/app"}]}`
		reason := ""
		p, err := prepareWorkspacePlan(t, s, "workspace-chat", args, `"new"`)
		if err != nil {
			reason = err.Error()
		} else {
			if _, err := dispatchStoredPlan(context.Background(), s, p.ID); err != nil {
				reason = err.Error()
			}
			synctest.Wait()
			saved, _ := s.loadPlan(context.Background(), p.ID)
			reason += saved.Tasks[0].Error
		}
		if len(f.starts) != 0 || !strings.Contains(reason, "unsupported: paseo cannot do this") {
			t.Fatalf("new did not refuse: reason=%q starts=%v", reason, f.starts)
		}
	})
}

func TestTaskWorkspaceInferredBusyStillCreatesWhenEngineCanPrepare(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := busyCwdService(t, nil)
		p := workspacePlan(t, s, "")
		if _, err := dispatchStoredPlan(context.Background(), s, p.ID); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		saved, _ := s.loadPlan(context.Background(), p.ID)
		task := saved.Tasks[0]
		if task.Workspace.Mode != workspaceNew || !task.WorkspaceResolved.Created || task.WorkspaceResolved.Shared ||
			!strings.HasPrefix(task.WorkspaceResolved.Path, "/wt/app/") || len(f.starts) != 1 || f.starts[0]["cwd"] != task.WorkspaceResolved.Path {
			t.Fatalf("supported engine lost its new checkout: workspace=%+v resolved=%+v starts=%v", task.Workspace, task.WorkspaceResolved, f.starts)
		}
	})
}

// noCommits is the node's answer to worktree.prepare in a repository nobody has committed to (#5548).
func noCommits() error {
	return &rpc.Error{Code: "worktree_no_commits", Message: "/code/app has no commits yet, so a new worktree cannot be made from it"}
}

// An occupied folder without commits cannot get a checkout: the task is refused with the owner named, never with
// git's "invalid reference", and nothing starts or shares the folder.
func TestTaskWorkspaceInferredBusyWithoutCommitsNamesTheOwner(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := busyCwdService(t, noCommits())
		args := `{"tasks":[{"title":"Fix login","prompt":"Fix login and add tests","machine":"box","cwd":"/code/app"}]}`
		_, err := s.toolTaskPlan(context.Background(), "workspace-chat", json.RawMessage(args))
		reason := ""
		if err != nil {
			reason = err.Error()
		} else {
			synctest.Wait()
			saved := dispatchedFeedPlan(t, s, "workspace-chat")
			reason += saved.Tasks[0].Error
		}
		if len(f.starts) != 0 || !strings.Contains(reason, "is in use by task") || !strings.Contains(reason, "Other writer") ||
			!strings.Contains(reason, "/code/app") || strings.Contains(reason, "invalid reference") {
			t.Fatalf("busy folder without commits: reason=%q starts=%v", reason, f.starts)
		}
	})
}

// A free folder without commits is used as it is, even when new checkouts are preferred.
func TestTaskWorkspaceInferredPreferNewWithoutCommitsUsesFreeCwd(t *testing.T) {
	s, f := workspaceTaskService(t)
	f.nodes[DeviceWorktreePrepare] = func(string, json.RawMessage) (any, error) { return nil, noCommits() }
	setSettings(t, s, func(v *Settings) { v.TaskWorkspacePreference = preferNew })
	task := PlanTask{Machine: "box", Cwd: "/code/app"}
	if err := s.resolveTaskWorkspace(context.Background(), &task); err != nil {
		t.Fatal(err)
	}
	if task.Workspace.Mode != workspaceExisting || task.WorkspaceResolved.Path != "/code/app" ||
		task.WorkspaceResolved.Branch != "" || task.WorkspaceResolved.Shared {
		t.Fatalf("free folder without commits not reused: workspace=%+v resolved=%+v", task.Workspace, task.WorkspaceResolved)
	}
}

func TestTaskWorkspaceExplicitNewWithoutCommitsSaysWhy(t *testing.T) {
	s, f := workspaceTaskService(t)
	f.nodes[DeviceWorktreePrepare] = func(string, json.RawMessage) (any, error) { return nil, noCommits() }
	task := PlanTask{Machine: "box", Cwd: "/code/app", Workspace: &TaskWorkspace{Mode: workspaceNew}}
	err := s.resolveTaskWorkspace(context.Background(), &task)
	// The manager's own sentence, not the node's text passed through.
	if err == nil || !strings.Contains(err.Error(), "a new task workspace cannot be made from it") {
		t.Fatalf("explicit new in a folder without commits: %v", err)
	}
}

// Only the node's "no commits" code falls back to the folder: a failure to look at the repository (git missing or
// timing out, a corrupt HEAD) stops an inferred task instead of quietly reusing the folder.
func TestTaskWorkspaceInferredGitFailureIsNotNoCommits(t *testing.T) {
	s, f := workspaceTaskService(t)
	f.nodes[DeviceWorktreePrepare] = func(string, json.RawMessage) (any, error) {
		return nil, &rpc.Error{Message: "git rev-list: signal: killed"}
	}
	setSettings(t, s, func(v *Settings) { v.TaskWorkspacePreference = preferNew })
	task := PlanTask{Machine: "box", Cwd: "/code/app"}
	if err := s.resolveTaskWorkspace(context.Background(), &task); err == nil || !strings.Contains(err.Error(), "signal: killed") {
		t.Fatalf("a git failure fell back instead of failing: err=%v workspace=%+v", err, task.Workspace)
	}
}

func TestTaskPlanRejectsMissingDirectoryBeforeCreatingTodo(t *testing.T) {
	t.Run("new node worktree.status returns no_folder", func(t *testing.T) {
		s, f := dispatchTestService(t)
		f.nodes = map[string]nodeAnswer{
			"worktree.status": func(_ string, raw json.RawMessage) (any, error) {
				var in struct{ Cwd string }
				_ = json.Unmarshal(raw, &in)
				return nil, &rpc.Error{Code: proto.CodeNoFolder, Message: "missing " + in.Cwd}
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

	t.Run("older node empty worktree.status dispatches as before", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s, f := dispatchTestService(t)
			f.nodes = map[string]nodeAnswer{
				"worktree.status": func(string, json.RawMessage) (any, error) {
					return proto.WorktreeStatus{}, nil
				},
			}
			args := `{"tasks":[{"title":"Check","prompt":"Inspect repo","machine":"box","cwd":"/code/non-git","done_when":["verified"]}]}`
			if _, err := s.toolTaskPlanFrom(context.Background(), "box", "conv1", json.RawMessage(args)); err != nil {
				t.Fatalf("older node empty worktree.status should dispatch as before, got %v", err)
			}
			synctest.Wait()
		})
	})

	t.Run("workerPlacementProblems rejects missing worker directory and tolerates uncheckable errors", func(t *testing.T) {
		s, f := dispatchTestService(t)
		f.nodes = map[string]nodeAnswer{
			"worktree.status": func(_ string, raw json.RawMessage) (any, error) {
				var in struct{ Cwd string }
				_ = json.Unmarshal(raw, &in)
				switch in.Cwd {
				case "/code/worker-missing":
					return nil, &rpc.Error{Code: proto.CodeNoFolder, Message: "missing"}
				case "/code/worker-uncheckable":
					return nil, errors.New("unknown method worktree.status")
				default:
					return proto.WorktreeStatus{}, nil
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
			"worktree.status": func(_ string, raw json.RawMessage) (any, error) {
				var in struct{ Cwd string }
				_ = json.Unmarshal(raw, &in)
				if existing[in.Cwd] {
					return proto.WorktreeStatus{}, nil
				}
				return nil, &rpc.Error{Code: proto.CodeNoFolder, Message: "missing " + in.Cwd}
			},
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
