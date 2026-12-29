package todo

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/todorecord"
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

type seatStore struct{ previous [][]managerstore.TodoAgentRow }

func (s *seatStore) ReplaceTodoAgent(_ context.Context, _ managerstore.TodoAgentRow, previous []managerstore.TodoAgentRow, _ bool) error {
	s.previous = append(s.previous, previous)
	return nil
}

func TestSeatReplacementReleasesEachGenerationOnce(t *testing.T) {
	var book Book
	old := TodoAgent{MachineID: "box", SessionID: "old", Source: "manual", LinkedAt: time.Unix(10, 0), Assignment: &todorecord.Assignment{Title: "API"}}
	scanned := TodoAgent{MachineID: "box", SessionID: "next", Source: "space", Via: "box/blue", LinkedAt: time.Unix(20, 0)}
	q := book.Edit()
	q.Put("task", &Todo{ID: "task", Agents: []TodoAgent{old, scanned}})
	q.Put("other", &Todo{ID: "other", Agents: []TodoAgent{{MachineID: "box", SessionID: "busy", LinkedAt: time.Unix(5, 0)}}})
	q.ActivateAgent([2]string{"box", "old"}, "task")
	q.ActivateAgent([2]string{"box", "next"}, "task")
	q.ActivateAgent([2]string{"box", "busy"}, "other")
	q.Close()
	store := &seatStore{}
	seat := func(session string, at int64) (TodoAgent, error) {
		next := TodoAgent{MachineID: "box", SessionID: session, Source: "manual", LinkedAt: time.Unix(at, 0)}
		_, err := book.ReplaceAgent(t.Context(), store, "task", next, []TodoAgent{old}, false)
		return next, err
	}
	if _, err := seat("busy", 25); !errors.Is(err, managerstore.ErrTodoAgentAssigned) || len(store.previous) != 0 {
		t.Fatalf("another to-do's Agent: %v, %v", err, store.previous)
	}
	next, err := seat("next", 30)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := book.Snapshot("task")
	if len(got.Agents) != 2 || got.Agents[0].ReleasedAt == nil || !got.Agents[0].ReleasedAt.Equal(time.Unix(30, 0)) ||
		!got.Agents[1].Active() || got.Agents[1].Source != "manual" || got.Agents[1].Via != "" || got.Agents[1].Assignment == nil {
		t.Fatalf("handoff = %+v", got.Agents)
	}
	if !got.HoldsSeat(next, []TodoAgent{old}) {
		t.Fatal("the seated Agent is not recognized")
	}
	if _, err := seat("next", 40); err != nil {
		t.Fatal(err)
	}
	again, _ := book.Snapshot("task")
	if len(store.previous) != 2 || len(store.previous[0]) != 1 || len(store.previous[1]) != 0 || !again.Agents[0].ReleasedAt.Equal(time.Unix(30, 0)) {
		t.Fatalf("the old generation was released again: %v, %+v", store.previous, again.Agents)
	}
}
