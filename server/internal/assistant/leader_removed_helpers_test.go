package assistant

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// planMemStore is memStore with the task plans and the feed, in memory.
type planMemStore struct {
	*memStore
	pmu   sync.Mutex
	plans map[string]managerstore.TaskPlanRow
	feed  []managerstore.FeedRow
}

func (m *planMemStore) CreateTaskPlanWithTodos(_ context.Context, p managerstore.TaskPlanRow, _ managerstore.TaskPlanTree) error {
	m.pmu.Lock()
	defer m.pmu.Unlock()
	m.plans[p.ID] = p
	return nil
}

func (m *planMemStore) TaskPlan(_ context.Context, id string) (*managerstore.TaskPlanRow, error) {
	m.pmu.Lock()
	defer m.pmu.Unlock()
	p, ok := m.plans[id]
	if !ok {
		return nil, managerstore.ErrTaskPlanNotFound
	}
	return &p, nil
}

func (m *planMemStore) TaskPlans(_ context.Context, conversation string) ([]managerstore.TaskPlanRow, error) {
	m.pmu.Lock()
	defer m.pmu.Unlock()
	var out []managerstore.TaskPlanRow
	for _, p := range m.plans {
		if p.Conversation == conversation {
			out = append(out, p)
		}
	}
	return out, nil
}

func (m *planMemStore) TaskPlansByID(_ context.Context, ids []string) ([]managerstore.TaskPlanRow, error) {
	m.pmu.Lock()
	defer m.pmu.Unlock()
	var out []managerstore.TaskPlanRow
	for _, id := range ids {
		if p, ok := m.plans[id]; ok {
			out = append(out, p)
		}
	}
	return out, nil
}

func (m *planMemStore) TaskPlansMadeSince(_ context.Context, since time.Time) ([]managerstore.TaskPlanRow, error) {
	m.pmu.Lock()
	defer m.pmu.Unlock()
	var out []managerstore.TaskPlanRow
	for _, p := range m.plans {
		if p.CreatedAt.Before(since) || p.State != planStarted && p.State != planDismissed {
			continue
		}
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b managerstore.TaskPlanRow) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}

func (m *planMemStore) AppendFeed(_ context.Context, r managerstore.FeedRow) error {
	m.pmu.Lock()
	defer m.pmu.Unlock()
	m.feed = append(m.feed, r)
	return nil
}

func (m *planMemStore) FeedItem(_ context.Context, id string) (*managerstore.FeedRow, error) {
	m.pmu.Lock()
	defer m.pmu.Unlock()
	for i := len(m.feed) - 1; i >= 0; i-- {
		if m.feed[i].ID == id {
			r := m.feed[i]
			return &r, nil
		}
	}
	return nil, nil
}

func (m *planMemStore) Feed(_ context.Context, conversation string, since time.Time, limit int) ([]managerstore.FeedRow, error) {
	m.pmu.Lock()
	defer m.pmu.Unlock()
	var out []managerstore.FeedRow
	for _, r := range m.feed {
		if r.Conversation == conversation && r.At.After(since) && (limit <= 0 || len(out) < limit) {
			out = append(out, r)
		}
	}
	return out, nil
}

// noticesTo are the texts sent into assistant conversation id.
func (f *fakeHub) noticesTo(id string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, a := range f.sends {
		if a["session_id"] == id {
			text, _ := a["text"].(string)
			out = append(out, text)
		}
	}
	return out
}

func mustTodo(t *testing.T, s *Service, title string) Todo {
	t.Helper()
	td, ok := todoByTitle(s, title)
	if !ok {
		t.Fatalf("no to-do %q", title)
	}
	return td
}
