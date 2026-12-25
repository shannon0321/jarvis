package todo

import (
	"context"
	"errors"
	"testing"
	"time"
)

type bindingStore struct {
	AgentLinkStore
	err          error
	cwd          string
	writes       int
	beforeCommit func()
}

func (s *bindingStore) LinkTodoAgentWithSource(_ context.Context, _, _, _, _, cwd, _, _, _, _ string, _ time.Time) ([]string, error) {
	s.writes++
	s.cwd = cwd
	if s.beforeCommit != nil {
		s.beforeCommit()
	}
	return nil, s.err
}

func TestAgentBindingPublishesAfterCommitAndRetainsWorkspace(t *testing.T) {
	var book Book
	q := book.Edit()
	key := [2]string{"machine", "session"}
	workspace := "/home/u/.persona/tracks/worker"
	old := TodoAgent{MachineID: key[0], SessionID: key[1], Cwd: workspace, Source: SourceLeader, LinkedAt: time.Unix(10, 0)}
	q.Put("from", &Todo{ID: "from", Agents: []TodoAgent{old}})
	q.Put("to", &Todo{ID: "to", Agents: []TodoAgent{old}})
	q.ActivateAgent(key, "from")
	q.Close()

	store := &bindingStore{err: errors.New("store rejected membership"), beforeCommit: func() {
		current := book.Read()
		defer current.Close()
		if current.ActiveOwner(key) != "from" || current.Item("from").Agents[0].ReleasedAt != nil {
			t.Fatal("membership published before the store committed")
		}
	}}
	agent := TodoAgent{MachineID: key[0], SessionID: key[1], Cwd: "/repo", Source: SourceLeader, LinkedAt: time.Unix(20, 0)}
	write := book.BeginWrite()
	if changed, supervisorChanged, err := book.BindAgent(t.Context(), store, "to", agent, MoveAgent); !errors.Is(err, store.err) || changed || supervisorChanged {
		t.Fatalf("failed write = %v, %v, %v", changed, supervisorChanged, err)
	}
	store.err = nil
	if changed, supervisorChanged, err := book.BindAgent(t.Context(), store, "to", agent, MoveAgent); err != nil || !changed || !supervisorChanged {
		t.Fatalf("successful write = %v, %v, %v", changed, supervisorChanged, err)
	}
	write()

	current := book.Read()
	defer current.Close()
	if current.ActiveOwner(key) != "to" || current.Item("from").Agents[0].ReleasedAt == nil || current.Item("to").Agents[0].Cwd != store.cwd || store.cwd != workspace {
		t.Fatalf("active owner = %q, stored workspace = %q", current.ActiveOwner(key), store.cwd)
	}
}

func TestWorkspaceBindingChecksTheLinkGenerationBeforeWriting(t *testing.T) {
	var book Book
	at := time.Unix(10, 0)
	key := SpaceKey("machine", "space")
	q := book.Edit()
	q.Put("todo", &Todo{ID: "todo", Spaces: []TodoSpace{{MachineID: "machine", Space: "space", LinkedAt: at}}})
	q.BindWorkspace(key, "todo")
	q.Close()

	store := &bindingStore{}
	link := TodoAgent{MachineID: "machine", SessionID: "session", Source: "space", Via: key}
	if linked, _, err := book.BindWorkspaceAgent(t.Context(), func() AgentLinkStore { return store }, "todo", link, at.Add(-time.Second)); err != nil || linked || store.writes != 0 {
		t.Fatalf("retired scan wrote %d times: %v, %v", store.writes, linked, err)
	}
	if linked, _, err := book.BindWorkspaceAgent(t.Context(), func() AgentLinkStore { return store }, "todo", link, at); err != nil || !linked || store.writes != 1 {
		t.Fatalf("current scan wrote %d times: %v, %v", store.writes, linked, err)
	}
}
