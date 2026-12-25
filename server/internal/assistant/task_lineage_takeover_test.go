package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A newly titled agent_send task is new work, not an explicit takeover. It gets its own brief and acceptance criteria,
// leaves the closed card's result and scope alone, and creates no lineage in either direction (#5732).
func TestAgentSendAfterCloseStartsAnIndependentBrief(t *testing.T) {
	s, f, old := newSupervisedService(t)
	agentTurn(s, f, proto.StatusWorking, "", 0)
	raw, _ := json.Marshal(acceptEveryCriterion(todoNow(s, old.ID)))
	if _, err := s.runTool(context.Background(), "server", "conv1", "task_review", raw); err != nil {
		t.Fatal(err)
	}
	agent, ok := s.session(context.Background(), "box", "s1")
	if !ok {
		t.Fatal("closed task agent is missing")
	}
	agent.SessionID = "s1000000"
	f.setSessions("box", agent)
	todoEdit := s.todos.Edit()
	todoEdit.Item(old.ID).Agents[0].SessionID = agent.SessionID
	todoEdit.Close()
	if _, err := runJSON(t, s, "conv1", "agent_send", map[string]any{
		"session_id": "s1000000", "text": "整理一份独立周报",
		"task": map[string]any{"title": "整理周报", "part_of": "", "done_when": []string{"周报链接贴回来"}},
	}); err != nil {
		t.Fatal(err)
	}
	var current Todo
	for _, td := range s.todosOf(context.Background(), "*") {
		if td.DoneAt == nil {
			current = td
		}
	}
	if current.ID == "" || current.ID == old.ID || current.Supervision == nil ||
		len(current.Supervision.DoneWhen) != 1 || current.Supervision.DoneWhen[0] != "周报链接贴回来" {
		t.Fatalf("independent task = %+v", current)
	}
	oldBrief, oldOK := s.briefOfTodo(old.ID)
	newBrief, newOK := s.briefOfTodo(current.ID)
	if !oldOK || !newOK || oldBrief.ID == newBrief.ID {
		t.Fatalf("the new task inherited the closed task's brief: old=%+v new=%+v", oldBrief, newBrief)
	}
	if len(oldBrief.Criteria) != 2 || oldBrief.Criteria[0] != "PR 合并到 master" || oldBrief.Criteria[1] != "浅色 / 深色截图贴进 PR" {
		t.Fatalf("the closed brief's criteria changed: %+v", oldBrief.Criteria)
	}
	listed := listedTodos(t, s)
	oldLineage, _ := json.Marshal(listed[old.ID]["lineage"])
	newLineage, _ := json.Marshal(listed[current.ID]["lineage"])
	if strings.Contains(string(oldLineage), "superseded_by") || strings.Contains(string(newLineage), "continues") {
		t.Fatalf("unrelated work formed lineage: old=%s new=%s", oldLineage, newLineage)
	}
}

// outOfOrderBriefStore holds the first armed durable write while the second one completes, exposing whether changeBrief
// allows an older writer to overwrite a newer committed state.
type outOfOrderBriefStore struct {
	*db.DB
	arm     atomic.Bool
	calls   atomic.Int32
	first   chan struct{}
	second  chan struct{}
	release chan struct{}
}

func (s *outOfOrderBriefStore) PutTaskBriefState(ctx context.Context, id string, state json.RawMessage, at time.Time) (bool, error) {
	if !s.arm.Load() {
		return s.DB.PutTaskBriefState(ctx, id, state, at)
	}
	if s.calls.Add(1) == 1 {
		close(s.first)
		<-s.release
	} else {
		close(s.second)
	}
	return s.DB.PutTaskBriefState(ctx, id, state, at)
}

func mustBriefOfTodo(t *testing.T, s *Service, id string) TaskBrief {
	t.Helper()
	brief, ok := s.briefOfTodo(id)
	if !ok {
		t.Fatalf("task %s has no brief", id)
	}
	return brief
}

// The durable write is part of a brief state's ordered transition, not something an older concurrent writer may finish
// after a newer one. The last committed memory and Postgres state must both be the second scope.
func TestBriefWritesSerializeDurableCommitOrder(t *testing.T) {
	st := &outOfOrderBriefStore{DB: todoTestDB(t), first: make(chan struct{}), second: make(chan struct{}), release: make(chan struct{})}
	defer func() {
		select {
		case <-st.release:
		default:
			close(st.release)
		}
	}()
	s, _, old := newSupervisedServiceOn(t, st)
	brief := mustBriefOfTodo(t, s, old.ID)
	st.arm.Store(true)
	firstDone := make(chan struct{})
	go func() {
		_, _, _ = s.changeBrief(context.Background(), brief.ID, func(tb *taskBrief) bool {
			tb.st.Log = append(tb.st.Log, BriefEvent{At: time.Now().UTC(), Kind: briefEventScope, Todo: old.ID, DoneWhen: []string{"older blocked scope"}})
			return true
		})
		close(firstDone)
	}()
	<-st.first
	secondDone := make(chan struct{})
	go func() {
		_, _, _ = s.changeBrief(context.Background(), brief.ID, func(tb *taskBrief) bool {
			tb.st.Log = append(tb.st.Log, BriefEvent{At: time.Now().UTC(), Kind: briefEventScope, Todo: old.ID, DoneWhen: []string{"newer committed scope"}})
			return true
		})
		close(secondDone)
	}()
	waitFor(t, "the second writer to enter Postgres or wait for the brief write lock", func() bool {
		select {
		case <-st.second:
			return true
		default:
		}
		for _, stack := range goroutineStacks() {
			if strings.Contains(stack, "(*Service).changeBrief(") && strings.Contains(stack, "[sync.Mutex.Lock]") {
				return true
			}
		}
		return false
	})
	close(st.release)
	<-firstDone
	<-secondDone
	rows, _, err := st.ListTaskBriefs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ID != brief.ID {
			continue
		}
		var stored briefState
		if err := json.Unmarshal(row.State, &stored); err != nil {
			t.Fatal(err)
		}
		if len(stored.Log) == 0 || !slices.Equal(stored.Log[len(stored.Log)-1].DoneWhen, []string{"newer committed scope"}) {
			t.Fatalf("an older writer overwrote the newer durable scope: %+v", stored.Log)
		}
		return
	}
	t.Fatalf("brief %s is missing from Postgres", brief.ID)
}

// Committing a brief and propagating that scope to its ledgers is one ordered transition. An older writer paused after
// its commit must not write its older criteria after a newer scope has already reached the ledgers.
func TestScopeLedgerPropagationFollowsBriefCommitOrder(t *testing.T) {
	s, _, old := newSupervisedServiceOn(t, todoTestDB(t))
	entered := make(chan struct{})
	release := make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	firstDone := make(chan struct{})
	go func() {
		_, _ = s.applyScope(context.Background(), old, scopeChange{DoneWhen: []string{"older propagated scope"}, Effects: []string{}, afterCommit: func() {
			close(entered)
			<-release
		}})
		close(firstDone)
	}()
	<-entered
	secondDone := make(chan struct{})
	go func() {
		_, _ = s.applyScope(context.Background(), old, scopeChange{DoneWhen: []string{"newer propagated scope"}, Effects: []string{}})
		close(secondDone)
	}()
	waitFor(t, "the second scope to finish or wait for the propagation boundary", func() bool {
		select {
		case <-secondDone:
			return true
		default:
		}
		for _, stack := range goroutineStacks() {
			if strings.Contains(stack, "(*Service).applyScope(") && strings.Contains(stack, "[sync.Mutex.Lock]") {
				return true
			}
		}
		return false
	})
	close(release)
	<-firstDone
	<-secondDone
	got := todoNow(s, old.ID).Supervision
	if got == nil || !slices.Equal(got.DoneWhen, []string{"newer propagated scope"}) {
		t.Fatalf("an older scope propagated after the newer scope: %+v", got)
	}
	if brief := mustBriefOfTodo(t, s, old.ID); !slices.Equal(brief.Criteria, got.DoneWhen) {
		t.Fatalf("brief and ledger diverged after ordered propagation: brief %+v, ledger %+v", brief, got)
	}
}
