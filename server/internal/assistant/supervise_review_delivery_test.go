package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/repository"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

func setDeliveryGate(t *testing.T, s *Service, gate string) {
	t.Helper()
	if _, err := s.updateSettings(context.Background(), func(v *Settings) error {
		v.DeliveryGate = &gate
		v.DoneNeedsDelivery = nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// acceptReview accepts the to-do with a proof for each of its current criteria; extra {"outcome": "cannot", "reason": …}
// closes it as not doable instead.
func acceptReview(s *Service, todo string, extra map[string]any) (string, error) {
	args := acceptEveryCriterion(todoNow(s, todo))
	if extra["outcome"] == "cannot" {
		args = map[string]any{"todo_id": todo, "close": map[string]any{"outcome": "cannot", "why": extra["reason"]}}
	}
	raw, _ := json.Marshal(args)
	return s.runTool(context.Background(), "server", "conv1", "task_review", raw)
}

// memRepoStore adds in-memory todoRepositoryStore and task_plan/feed support to memStore so repository-linked
// delivery gate tests run without requiring PostgreSQL.
type memRepoStore struct {
	*memStore
	sets         map[string]repository.TaskSet
	plans        map[string]managerstore.TaskPlanRow
	todoReposErr error
}

func newMemRepoStore() *memRepoStore {
	return &memRepoStore{memStore: &memStore{}, sets: map[string]repository.TaskSet{}, plans: map[string]managerstore.TaskPlanRow{}}
}

func (m *memRepoStore) CreateTaskPlanWithTodos(_ context.Context, row managerstore.TaskPlanRow, _ managerstore.TaskPlanTree) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.plans[row.ID] = row
	return nil
}

func (m *memRepoStore) TaskPlan(_ context.Context, id string) (*managerstore.TaskPlanRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	row, ok := m.plans[id]
	if !ok {
		return nil, nil
	}
	cp := row
	return &cp, nil
}

func (m *memRepoStore) TaskPlans(_ context.Context, conv string) ([]managerstore.TaskPlanRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []managerstore.TaskPlanRow
	for _, row := range m.plans {
		if conv == "" || row.Conversation == conv {
			out = append(out, row)
		}
	}
	return out, nil
}

func (m *memRepoStore) TaskPlansByID(_ context.Context, ids []string) ([]managerstore.TaskPlanRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []managerstore.TaskPlanRow
	for _, id := range ids {
		if row, ok := m.plans[id]; ok {
			out = append(out, row)
		}
	}
	return out, nil
}

func (m *memRepoStore) UpdateTaskPlan(_ context.Context, id, from, to string, body json.RawMessage, at time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	row, ok := m.plans[id]
	if !ok || (from != "" && row.State != from) {
		return false, nil
	}
	row.State, row.Tasks, row.UpdatedAt = to, body, at
	m.plans[id] = row
	return true, nil
}

func (m *memRepoStore) AppendFeed(context.Context, managerstore.FeedRow) error { return nil }
func (m *memRepoStore) Feed(context.Context, string, time.Time, int) ([]managerstore.FeedRow, error) {
	return nil, nil
}
func (m *memRepoStore) FeedItem(context.Context, string) (*managerstore.FeedRow, error) {
	return nil, nil
}
func (m *memRepoStore) FeedByRef(context.Context, string, []string, int) ([]managerstore.FeedRow, error) {
	return nil, nil
}

func (m *memRepoStore) TodoRepositories(_ context.Context, id string) (repository.TaskSet, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.todoReposErr != nil {
		return repository.TaskSet{}, m.todoReposErr
	}
	if set, ok := m.sets[id]; ok {
		set.Repositories = slices.Clone(set.Repositories)
		for i := range set.Repositories {
			set.Repositories[i].Links = slices.Clone(set.Repositories[i].Links)
		}
		return set, nil
	}
	return repository.TaskSet{SchemaVersion: 1, TodoID: id, Repositories: []repository.TaskRepository{}}, nil
}

func (m *memRepoStore) CreateTodoWithRepositories(context.Context, managerstore.TodoRow, repository.CreateBindings) error {
	return nil
}

func (m *memRepoStore) SetTodoRepositories(_ context.Context, id string, in repository.SetInput) (repository.TaskSet, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur := m.sets[id]
	cur.SchemaVersion, cur.TodoID, cur.Revision = 1, id, cur.Revision+1
	cur.Repositories = make([]repository.TaskRepository, 0, len(in.Repositories))
	for _, r := range in.Repositories {
		row := repository.TaskRepository{RepoID: r.RepoID}
		for _, l := range r.Links {
			if l.Resolved != nil {
				row.Links = append(row.Links, l.Resolved.Link)
			} else if _, link, err := repository.ParseTaskLinkInput(l); err == nil {
				row.Links = append(row.Links, link)
			}
		}
		cur.Repositories = append(cur.Repositories, row)
	}
	m.sets[id] = cur
	return cur, nil
}

func (m *memRepoStore) SetTodoRepositoryLinks(_ context.Context, id, repoID string, in repository.LinksInput) (repository.TaskSet, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur := m.sets[id]
	cur.SchemaVersion, cur.TodoID, cur.Revision = 1, id, cur.Revision+1
	var links []repository.TaskLink
	for _, l := range in.Links {
		if l.Resolved != nil {
			links = append(links, l.Resolved.Link)
		} else if _, link, err := repository.ParseTaskLinkInput(l); err == nil {
			links = append(links, link)
		}
	}
	for i := range cur.Repositories {
		if cur.Repositories[i].RepoID == repoID {
			cur.Repositories[i].Links = links
			m.sets[id] = cur
			return cur, nil
		}
	}
	cur.Repositories = append(cur.Repositories, repository.TaskRepository{RepoID: repoID, Links: links})
	m.sets[id] = cur
	return cur, nil
}

// Under merged (default) and live, linked repository issues must be CLOSED and repository PR links must be MERGED;
// under off, neither blocks.
func TestDeliveryGateChecksLinkedRepositoryIssues(t *testing.T) {
	linkTodo := func(t *testing.T, st *memRepoStore, todoID string, urls ...string) {
		t.Helper()
		var links []repository.LinkInput
		for _, u := range urls {
			links = append(links, repository.LinkInput{URL: u})
		}
		if _, err := st.SetTodoRepositoryLinks(context.Background(), todoID, "repo_o_r", repository.LinksInput{Links: links}); err != nil {
			t.Fatalf("link todo repositories: %v", err)
		}
	}

	t.Run("open linked issue is refused until it closes", func(t *testing.T) {
		st := newMemRepoStore()
		s, _ := newQuietServiceOn(t, st)
		ctx := context.Background()
		raw, _ := json.Marshal(map[string]any{"tasks": []map[string]any{{
			"title": "Fix bug #42", "prompt": "Fix issue #42",
			"machine": "box", "cwd": "/code/app",
			"done_when": []string{"Issue #42 closed"},
		}}})
		if _, err := s.toolTaskPlan(ctx, "conv1", raw); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "agent", func() bool { return len(onlyTodo(s).Agents) == 1 })
		todo := onlyTodo(s)
		linkTodo(t, st, todo.ID, "https://github.com/o/r/issues/42", "https://github.com/o/r/pull/9")
		forge := &fakeIssueForge{issueStates: map[string]string{"o/r#42": "open"}}
		s.issueForge = forge

		_, err := acceptReview(s, todo.ID, nil)
		if err == nil || !strings.Contains(err.Error(), "https://github.com/o/r/issues/42") || !strings.Contains(err.Error(), "still open") {
			t.Fatalf("open linked issue did not block acceptance: %v", err)
		}
		if got := todoNow(s, todo.ID); got.DoneAt != nil {
			t.Fatal("task closed while linked issue remained open")
		}

		// Close the issue -> now acceptance succeeds.
		forge.mu.Lock()
		forge.issueStates["o/r#42"] = "closed"
		forge.mu.Unlock()
		workerReportedDone(t, s, todo.ID)
		if _, err := acceptReview(s, todo.ID, nil); err != nil {
			t.Fatalf("closed issue still blocked acceptance: %v", err)
		}
		if got := todoNow(s, todo.ID); got.DoneAt == nil {
			t.Fatal("task did not close after the issue closed")
		}
	})

	t.Run("legacy read-only task is not blocked under merged", func(t *testing.T) {
		st := newMemRepoStore()
		s, _ := newQuietServiceOn(t, st)
		ctx := context.Background()
		roTodo := dispatchLegacyReadonlyTask(t, s, PlanTask{
			Title: "Investigate issue #42", Prompt: "Investigate issue #42",
			DoneWhen: []string{"Root cause of #42"},
		})
		linkTodo(t, st, roTodo.ID, "https://github.com/o/r/issues/42")
		s.issueForge = &fakeIssueForge{issueStates: map[string]string{"o/r#42": "open"}}

		workerReportedDone(t, s, roTodo.ID)
		if _, err := s.review(ctx, "conv1", reviewRequest{TodoID: roTodo.ID, Verdict: reviewAccepted, Outcome: outcomeDone,
			Checks: []ReviewCheck{{Number: 1, Met: true, Evidence: "the root cause is named"}}}); err != nil {
			t.Fatalf("read-only task was blocked under default merged: %v", err)
		}

	})

	t.Run("a task whose words say PR only is still blocked under merged", func(t *testing.T) {
		st := newMemRepoStore()
		s, _ := newQuietServiceOn(t, st)
		ctx := context.Background()
		raw, _ := json.Marshal(map[string]any{"tasks": []map[string]any{{
			"title": "Fix bug #42, PR only", "prompt": "Fix issue #42; only open a PR, do not merge",
			"machine": "box", "cwd": "/code/app", "done_when": []string{"PR opened for #42"},
		}}})
		if _, err := s.toolTaskPlan(ctx, "conv1", raw); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "agent", func() bool { return len(onlyTodo(s).Agents) == 1 })
		todo := onlyTodo(s)
		linkTodo(t, st, todo.ID, "https://github.com/o/r/issues/42")
		s.issueForge = &fakeIssueForge{issueStates: map[string]string{"o/r#42": "open"}}
		if _, err := acceptReview(s, todo.ID, nil); err == nil || !strings.Contains(err.Error(), "still open") {
			t.Fatalf("words opened the gate: %v", err)
		}
	})

	t.Run("unconfigured GitHub linked issue is non-blocking under merged but fails closed under live", func(t *testing.T) {
		st := newMemRepoStore()
		s, _ := newQuietServiceOn(t, st)
		ctx := context.Background()
		raw, _ := json.Marshal(map[string]any{"tasks": []map[string]any{{
			"title": "Fix bug #42", "prompt": "Fix issue #42",
			"machine": "box", "cwd": "/code/app",
			"done_when": []string{"Issue #42 closed"},
		}}})
		if _, err := s.toolTaskPlan(ctx, "conv1", raw); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "agent", func() bool { return len(onlyTodo(s).Agents) == 1 })
		todo := onlyTodo(s)
		linkTodo(t, st, todo.ID, "https://github.com/o/r/issues/42")
		s.issueForge = &fakeIssueForge{issueStateErr: fmt.Errorf("%w: no gh auth", errGitHubUnconfigured)}

		// Under live, unconfigured GitHub issue check must fail closed with delivery_verification_unavailable.
		setDeliveryGate(t, s, deliveryGateLive)
		if res, err := acceptReview(s, todo.ID, nil); err == nil ||
			(!strings.Contains(err.Error(), "暂时无法验证") && !strings.Contains(err.Error(), "temporarily cannot be verified")) {
			t.Fatalf("live gate did not fail closed on unconfigured GitHub issue: res=%q err=%v", res, err)
		}
		if got := todoNow(s, todo.ID); got.DoneAt != nil {
			t.Fatal("task closed under live gate despite unconfigured GitHub issue check")
		}

		// Under merged, unconfigured GitHub issue check degrades to a non-blocking reply note.
		setDeliveryGate(t, s, deliveryGateMerged)
		workerReportedDone(t, s, todo.ID)
		res, err := acceptReview(s, todo.ID, nil)
		if err != nil {
			t.Fatalf("merged gate blocked unconfigured GitHub issue: %v", err)
		}
		if !strings.Contains(res, "github.com") {
			t.Fatalf("merged gate reply missing host-not-connected note: %q", res)
		}
		if got := todoNow(s, todo.ID); got.DoneAt == nil {
			t.Fatal("task did not close under merged gate with unconfigured GitHub note")
		}
	})

	t.Run("repository link store failure fails closed as temporary verification error", func(t *testing.T) {
		st := newMemRepoStore()
		s, _ := newQuietServiceOn(t, st)
		ctx := context.Background()
		raw, _ := json.Marshal(map[string]any{"tasks": []map[string]any{{
			"title": "Fix bug #42", "prompt": "Fix issue #42",
			"machine": "box", "cwd": "/code/app",
			"done_when": []string{"Fix merged"},
		}}})
		if _, err := s.toolTaskPlan(ctx, "conv1", raw); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "agent", func() bool { return len(onlyTodo(s).Agents) == 1 })
		todo := onlyTodo(s)

		st.mu.Lock()
		st.todoReposErr = errors.New("db connection reset")
		st.mu.Unlock()

		res, err := acceptReview(s, todo.ID, nil)
		if err == nil || !strings.Contains(err.Error(), "db connection reset") ||
			(!strings.Contains(err.Error(), "暂时无法验证") && !strings.Contains(err.Error(), "temporarily cannot be verified")) {
			t.Fatalf("repository store failure did not fail closed: res=%q err=%v", res, err)
		}
		if got := todoNow(s, todo.ID); got.DoneAt != nil {
			t.Fatal("task closed despite repository link store failure")
		}

		// Once store recovers, acceptance succeeds.
		st.mu.Lock()
		st.todoReposErr = nil
		st.mu.Unlock()
		workerReportedDone(t, s, todo.ID)
		if _, err := acceptReview(s, todo.ID, nil); err != nil {
			t.Fatalf("acceptance failed after repository store recovery: %v", err)
		}
		if got := todoNow(s, todo.ID); got.DoneAt == nil {
			t.Fatal("task did not close after repository store recovery")
		}
	})
}

// Three-tier delivery_gate setting works via HTTP PUT/GET and persona_settings, and a stored legacy
// done_needs_delivery boolean still reads as its tier.
func TestDeliveryGateSettingsAndBackwardCompat(t *testing.T) {
	ctx := context.Background()
	s := newTestService(t, newFakeHub().withMachine())

	// Default: delivery_gate=merged, done_needs_delivery=false.
	if v := s.view(ctx, false); v.DeliveryGate != deliveryGateMerged || v.DoneNeedsDelivery {
		t.Fatalf("default view = %q / %v, want merged / false", v.DeliveryGate, v.DoneNeedsDelivery)
	}

	// Legacy boolean true -> live; explicit false -> off.
	on, off := true, false
	if _, err := s.updateSettings(ctx, func(v *Settings) error { v.DoneNeedsDelivery = &on; v.DeliveryGate = nil; return nil }); err != nil {
		t.Fatal(err)
	}
	if v := s.view(ctx, false); v.DeliveryGate != deliveryGateLive || !v.DoneNeedsDelivery {
		t.Fatalf("legacy true view = %q / %v, want live / true", v.DeliveryGate, v.DoneNeedsDelivery)
	}
	if _, err := s.updateSettings(ctx, func(v *Settings) error { v.DoneNeedsDelivery = &off; v.DeliveryGate = nil; return nil }); err != nil {
		t.Fatal(err)
	}
	if v := s.view(ctx, false); v.DeliveryGate != deliveryGateOff || v.DoneNeedsDelivery {
		t.Fatalf("legacy false view = %q / %v, want off / false", v.DeliveryGate, v.DoneNeedsDelivery)
	}

	// persona_settings get/set for assistant.delivery_gate.
	tool := func(args string) (string, bool) {
		r := s.Tool(ctx, ToolCall{Name: "persona_settings", Arguments: json.RawMessage(args), MachineID: "server", SessionID: "c1"})
		return r.Content[0].Text, r.IsError
	}
	if out, _ := tool(`{"action":"get","key":"assistant.delivery_gate"}`); out != deliveryGateOff {
		t.Fatalf("get delivery_gate = %q, want off", out)
	}
	if out, isErr := tool(`{"action":"set","key":"assistant.delivery_gate","value":"invalid"}`); !isErr || !strings.Contains(out, "off, merged or live") {
		t.Fatalf("invalid tier not refused: %v %s", isErr, out)
	}
	wantSummary := i18n.T(i18n.En, "assistant-settings_tool.change_delivery_gate", i18n.Args{
		"before": i18n.T(i18n.En, "assistant-settings_tool.delivery_gate_off"),
		"after":  i18n.T(i18n.En, "assistant-settings_tool.delivery_gate_merged"),
	})
	if out, isErr := tool(`{"action":"set","key":"assistant.delivery_gate","value":"merged"}`); isErr || !strings.Contains(out, wantSummary) || !strings.Contains(out, "assistant.delivery_gate is merged") || len(s.pendingQuestions()) != 0 {
		t.Fatalf("set delivery_gate merged failed: %v %s (pending=%d)", isErr, out, len(s.pendingQuestions()))
	}
	if out, _ := tool(`{"action":"get","key":"assistant.delivery_gate"}`); out != deliveryGateMerged {
		t.Fatalf("after set, get = %q, want merged", out)
	}

	// The legacy boolean is read from stored settings (above) but no longer offered: delivery_gate is the one switch.
	for _, o := range s.ownSettings() {
		if o.Key == "assistant.done_needs_delivery" {
			t.Fatal("persona_settings still offers the legacy done_needs_delivery")
		}
	}

	// Repository provider non-GitHub issue check does not block when host is unknown.
	if _, ok := repository.RemoteHost("https://github.com/o/r/issues/1"); !ok {
		t.Fatal("expected valid host")
	}
}
