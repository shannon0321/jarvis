package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/repository"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func seedRepoWorkflowBinding(t *testing.T, s *Service, id, rawURL, workflow string) {
	t.Helper()
	parsed, err := repository.Parse(rawURL, "")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := s.repositoryDocument(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for i := range doc.Repositories {
		if doc.Repositories[i].ID == id {
			doc.Repositories[i].Identity = parsed
			doc.Repositories[i].TaskWorkflow = workflow
			found = true
			break
		}
	}
	if !found {
		doc.Repositories = append(doc.Repositories, RepositoryBinding{
			Identity:     parsed,
			ID:           id,
			TaskWorkflow: workflow,
			VerifiedAt:   time.Now().UTC(),
		})
	}
	doc.Revision++
	if err := s.store().PutSetting(context.Background(), repositoriesKey, doc); err != nil {
		t.Fatal(err)
	}
}

type workflowPreferenceMemStore struct {
	*containerWorkspaceMemStore
}

func (m *workflowPreferenceMemStore) TaskPlansQueued(_ context.Context, _ time.Time) ([]db.TaskPlanRow, error) {
	m.memRepoStore.mu.Lock()
	defer m.memRepoStore.mu.Unlock()
	out := make([]db.TaskPlanRow, 0, len(m.memRepoStore.plans))
	for _, row := range m.memRepoStore.plans {
		if row.State == planStarted {
			out = append(out, row)
		}
	}
	return out, nil
}

func workflowPreferenceService(t *testing.T) (*Service, *fakeHub) {
	t.Helper()
	f := newFakeHub()
	f.devices = []Device{
		{ID: "server", Name: "Server", Home: "/home/me", Online: true, Reachable: true},
		{ID: "box", Name: "Box", Home: "/home/me", Online: true, Reachable: true},
	}
	f.sessions["server"], f.sessions["box"] = nil, nil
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
	}
	s := newServiceOn(t, f, &workflowPreferenceMemStore{newContainerWorkspaceMemStore()})
	s.briefsOptional = true
	setSettings(t, s, func(v *Settings) { v.Main = "conv1" })
	return s, f
}

func TestTaskPlanSharedBranchMultiRepoInfersContainerWorkspace(t *testing.T) {
	h := newContainerTestHarness(t)
	seedRepoWorkflowBinding(t, h.s, "repo_web", "https://github.com/example/web", repository.TaskWorkflowSharedBranch)
	seedRepoWorkflowBinding(t, h.s, "repo_api", "https://github.com/example/api", repository.TaskWorkflowSharedBranch)

	// Create an existing to-do bound to both repositories.
	todo, err := h.s.createTaskTodoWithRepositories(context.Background(),
		h.s.taskTodoRow(context.Background(), "todo_multi_shared", "Cross-repo feature", "Coordinate API and web", "conv1", "", ""), []string{"repo_web", "repo_api"})
	if err != nil {
		t.Fatal(err)
	}

	// Plan without workspace and without cwd: shared_branch infers workspace.container for the multi-repo to-do.
	raw, _ := json.Marshal(map[string]any{
		"tasks": []any{
			map[string]any{
				"title":     "Cross-repo feature",
				"prompt":    "Update API and web together",
				"role":      "worker",
				"machine":   "box",
				"todo_id":   todo.ID,
				"done_when": []string{"Both repos pass tests"},
			},
		},
	})
	if _, err := h.s.toolTaskPlan(context.Background(), "conv1", raw); err != nil {
		t.Fatalf("task_plan multi-repo shared_branch: %v", err)
	}
	waitFor(t, "container start finishes", func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.s.taskStarting.Load() == 0 && h.startCalls == 1
	})

	h.mu.Lock()
	defer h.mu.Unlock()
	if h.prepareCalls != 1 || h.resolveCalls == 0 {
		t.Fatalf("expected container resolve+prepare, got resolve=%d prepare=%d", h.resolveCalls, h.prepareCalls)
	}
	if h.lastPrepare.Plan.Source.Layout != repository.LayoutContainer || len(h.lastPrepare.Plan.Repositories) != 2 {
		t.Fatalf("expected 2-repo container prepare, got layout=%s repos=%d", h.lastPrepare.Plan.Source.Layout, len(h.lastPrepare.Plan.Repositories))
	}
}

func TestTaskPlanMultiRepoWithoutSharedBranchDoesNotInferContainer(t *testing.T) {
	h := newContainerTestHarness(t)
	todo, err := h.s.createTaskTodoWithRepositories(context.Background(),
		h.s.taskTodoRow(context.Background(), "todo_multi_default", "Default multi-repo", "No workflow preference", "conv1", "", ""), []string{"repo_web", "repo_api"})
	if err != nil {
		t.Fatal(err)
	}

	// Without shared_branch, omitting cwd + workspace keeps the existing validation refusal.
	raw, _ := json.Marshal(map[string]any{
		"tasks": []any{
			map[string]any{
				"title":     "Default multi-repo",
				"prompt":    "Work on default repos",
				"role":      "worker",
				"machine":   "box",
				"todo_id":   todo.ID,
				"done_when": []string{"Done"},
			},
		},
	})
	if _, err := h.s.toolTaskPlan(context.Background(), "conv1", raw); err == nil {
		t.Fatal("expected missing cwd error when repos do not opt into shared_branch")
	}
}
