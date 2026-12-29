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

	"github.com/shannon0321/jarvis/server/internal/assistant/planwire"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

type historyStore struct {
	*planMemStore
	id, version uint64
	reads       int
	afterRead   func()
	err         error
}

func (st *historyStore) PlanStoreID() uint64 { return st.id }
func (st *historyStore) PlanVersion() uint64 { return st.version }
func (st *historyStore) TaskPlansMadeSince(ctx context.Context, since time.Time) ([]managerstore.TaskPlanRow, error) {
	st.reads++
	if st.err != nil {
		return nil, st.err
	}
	rows, err := st.planMemStore.TaskPlansMadeSince(ctx, since)
	if st.afterRead != nil {
		st.afterRead()
	}
	return rows, err
}

func newHistoryStore() *historyStore {
	return &historyStore{planMemStore: &planMemStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}}, id: 1}
}

func BenchmarkPlanHistoryAssignment(b *testing.B) {
	for _, size := range []int{1, 256} {
		b.Run(fmt.Sprintf("%d", size), func(b *testing.B) {
			st := newHistoryStore()
			var target Todo
			var row managerstore.TaskPlanRow
			for i := range size {
				tasks := make([]PlanTask, 4)
				for j := range tasks {
					target.ID = fmt.Sprintf("todo_%d_%d", i, j)
					tasks[j] = PlanTask{
						TodoID: target.ID, Title: "Check startup", Prompt: strings.Repeat("Exercise startup and report the result. ", 12),
						Machine: "box", Cwd: "/code/app", DoneWhen: []string{"ready", "tests pass"},
						Effects: []string{"push"}, After: []string{"prior"},
						Workers: []planwire.Worker{{Title: "Verify", DoneWhen: []string{"ready"}}},
						Brief:   &TaskBrief{Log: []BriefEvent{{Kind: briefEventScope, Added: []string{"tests"}}}},
						Queue:   &supervision.TaskQueue{Blockers: []string{"prior"}},
					}
				}
				raw, err := json.Marshal(tasks)
				if err != nil {
					b.Fatal(err)
				}
				row = managerstore.TaskPlanRow{ID: fmt.Sprintf("plan_%d", i), Conversation: fmt.Sprintf("chat_%d", i%8),
					Tasks: raw, State: planStarted, CreatedAt: time.Unix(int64(i), 0)}
				if i%4 == 1 {
					row.State = planDismissed
				}
				st.plans[row.ID] = row
			}
			s := newServiceOn(b, newFakeHub(), st)
			ctx := b.Context()
			if _, _, err := s.currentPlanAssignment(ctx, target); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				p, at, err := s.currentPlanAssignment(ctx, target)
				if err != nil || at != 3 || p.ID != row.ID || p.Tasks[at].Workers[0].DoneWhen[0] != "ready" {
					b.Fatalf("assignment %v slot %d err %v", p, at, err)
				}
				p.Tasks[at].Workers[0].DoneWhen[0] = "changed"
			}
			if st.reads != 1 {
				b.Fatalf("history reads %d", st.reads)
			}
		})
	}
}

func TestPlanHistoryKeepsBindingsSeparateFromDeclarations(t *testing.T) {
	ctx := t.Context()
	st := newHistoryStore()
	s := newServiceOn(t, newFakeHub(), st)
	for _, plan := range []*TaskPlan{
		{ID: "prior", Conversation: "previous", State: planDismissed, Tasks: []PlanTask{
			{TodoID: "work", Effects: []string{"deploy"}},
			{ReuseTodo: "work", Phase: "effect"},
		}},
		{ID: "next", Conversation: "owner", State: planStarted, CreatedAt: time.Unix(1, 0), Tasks: []PlanTask{
			{TodoID: "other", ReuseTodo: "work", Effects: []string{"push"}},
			{TodoID: "work", ReuseTodo: "work", Effects: []string{"deploy"}},
		}},
	} {
		if err := s.savePlan(ctx, plan); err != nil {
			t.Fatal(err)
		}
	}
	todo := Todo{ID: "work", Origin: "previous", PlanID: "prior"}
	p, i, err := s.currentPlanAssignment(ctx, todo)
	if err != nil || p.ID != "prior" || i != 0 || st.reads != 0 {
		t.Fatalf("direct: %v, %d, %v, reads %d", p, i, err, st.reads)
	}
	todo.Supervision = &Supervision{Supervisor: "owner"}
	p, i, err = s.currentPlanAssignment(ctx, todo)
	if err != nil || p.ID != "next" || i != 1 || st.reads != 1 {
		t.Fatalf("handoff: %v, %d, %v, reads %d", p, i, err, st.reads)
	}
	history, err := s.planExecutionHistory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var bindings []string
	for id, slot := range history.Bindings(todo.ID) {
		bindings = append(bindings, fmt.Sprintf("%s/%d", id, slot))
	}
	if !slices.Equal(bindings, []string{"prior/0", "next/1"}) {
		t.Fatalf("takeover bindings: %v", bindings)
	}
	effects, read := s.everDeclared(todo, history)
	if !read || !slices.Equal(effects, []string{"deploy", "effect", "push"}) {
		t.Fatalf("effects %v, read %t", effects, read)
	}
	effects[0] = "changed"
	todo.PlanID = "absent"
	if effects, read = s.everDeclared(todo, history); read || !slices.Equal(effects, []string{"deploy", "effect", "push"}) {
		t.Fatalf("missing plan: %v, read %t", effects, read)
	}
	if err := s.savePlan(ctx, &TaskPlan{ID: "duplicate", State: planStarted, Tasks: []PlanTask{{TodoID: "work"}}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.currentPlanAssignment(ctx, todo); !errors.Is(err, errTaskNotInPlan) {
		t.Fatalf("ambiguous assignment: %v", err)
	}
}

func TestPlanHistoryFencesReadsAndSharesFailuresOnlyWithinSweep(t *testing.T) {
	ctx := t.Context()
	st := newHistoryStore()
	s := newServiceOn(t, newFakeHub(), st)
	target := Todo{ID: "work"}
	put := func(st *historyStore, id string) {
		st.plans[id] = managerstore.TaskPlanRow{ID: id, State: planStarted, Tasks: json.RawMessage(`[{"todo_id":"work"}]`)}
	}
	put(st, "first")
	p, _, err := s.currentPlanAssignment(ctx, target)
	if err != nil || p.ID != "first" {
		t.Fatalf("first: %v, %v", p, err)
	}
	st.version++
	st.err = errors.New("cannot read history")
	sweep := s.planHistoryOnce()
	for range 2 {
		if _, _, err := s.currentPlanAssignmentIn(ctx, target, sweep); err != st.err {
			t.Fatalf("failed read: %v", err)
		}
	}
	if st.reads != 2 {
		t.Fatalf("reads with failed sweep: %d", st.reads)
	}
	st.err = nil
	p, _, err = s.currentPlanAssignmentIn(ctx, target, s.planHistoryOnce())
	if err != nil || p.ID != "first" || st.reads != 3 {
		t.Fatalf("recovery: %v, %v, reads %d", p, err, st.reads)
	}
	// The store retains a copy of its row. Its buffer must not back the published snapshot.
	clear(st.plans["first"].Tasks)
	p, _, err = s.currentPlanAssignment(ctx, target)
	if err != nil || p.Tasks[0].TodoID != target.ID || st.reads != 3 {
		t.Fatalf("shared store row: %v, %v, reads %d", p, err, st.reads)
	}
	other := newHistoryStore()
	other.id, other.version = 2, st.version
	put(other, "second")
	s.store = func() Store { return other }
	p, _, err = s.currentPlanAssignment(ctx, target)
	if err != nil || p.ID != "second" || other.reads != 1 {
		t.Fatalf("switched store: %v, %v, reads %d", p, err, other.reads)
	}
}

func TestPlanHistoryKeepsInMemoryTaskFields(t *testing.T) {
	s := newStorelessService(t, newFakeHub())
	ctx := t.Context()
	task := PlanTask{TodoID: "work", inPane: "pane", legacyReadonly: true}
	if err := s.savePlan(ctx, &TaskPlan{ID: "active", State: planStarted, Tasks: []PlanTask{task}}); err != nil {
		t.Fatal(err)
	}
	if err := s.savePlan(ctx, &TaskPlan{ID: "open", State: planOpen, Tasks: []PlanTask{task}}); err != nil {
		t.Fatal(err)
	}
	p, i, err := s.currentPlanAssignment(ctx, Todo{ID: "work"})
	if err != nil || p.ID != "active" || p.Tasks[i].inPane != "pane" || !p.Tasks[i].legacyReadonly {
		t.Fatalf("storeless: %v, %v", p, err)
	}
}

func TestPlanHistoryDelayedReadCannotEvictNewStore(t *testing.T) {
	ctx := t.Context()
	prior, current := newHistoryStore(), newHistoryStore()
	current.id = 2
	s := newServiceOn(t, newFakeHub(), prior)
	target := Todo{ID: "work"}
	selectFrom := func(want string) {
		t.Helper()
		plan, _, err := s.currentPlanAssignment(ctx, target)
		if err != nil || plan.ID != want {
			t.Fatalf("want %s, got %v, %v", want, plan, err)
		}
	}
	prior.plans["previous"] = managerstore.TaskPlanRow{ID: "previous", State: planStarted, Tasks: json.RawMessage(`[{"todo_id":"work"}]`)}
	current.plans["current"] = managerstore.TaskPlanRow{ID: "current", State: planStarted, Tasks: json.RawMessage(`[{"todo_id":"work"}]`)}
	prior.afterRead = func() {
		s.store = func() Store { return current }
		selectFrom("current")
	}
	selectFrom("previous")
	selectFrom("current")
	if current.reads != 1 {
		t.Fatalf("delayed read evicted the current store: %d reads", current.reads)
	}
}
