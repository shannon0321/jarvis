package assistant

import (
	"context"
	"errors"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type ambiguousSaveStore struct {
	Store
	fail bool
}

type compareGateStore struct {
	Store
	calls  int
	before func(int) error
}

func (st *compareGateStore) CompareSetting(ctx context.Context, key string, revision int64, value any) (bool, error) {
	st.calls++
	if st.before != nil {
		if err := st.before(st.calls); err != nil {
			return false, err
		}
	}
	return st.Store.(delayedWaitCAS).CompareSetting(ctx, key, revision, value)
}

func TestReceiptRecheckNewGenerationSupersedesPending(t *testing.T) {
	now := time.Now()
	first, f, st, _ := newReceiptWaitFixture(t, now.Add(-2*time.Second))
	id := onlyTodo(first).ID
	todoEditfirst := first.todos.Edit()
	reopened := now
	todoEditfirst.Item(id).ReopenedAt = &reopened
	todoEditfirst.Close()
	newer := first.newReceiptRecheck(context.Background(), "box", "s1", now.Add(-time.Second))
	selected, arm, err := first.persistReceiptRecheck(context.Background(), newer)
	if err != nil || !arm {
		t.Fatalf("persist reopened recheck = %v, %v", arm, err)
	}
	doc, err := first.readDelayedWaits(context.Background())
	if err != nil || len(doc.Waits) != 1 || doc.Waits[0].ID != selected.ID {
		t.Fatalf("reopened recheck did not supersede its old generation: %+v, %v", doc.Waits, err)
	}
	second := newServiceOn(t, f, st)
	copyReceiptFixtureTasks(first, second)
	second.restoreDelayedWaits(context.Background())
	waitFor(t, "the reopened task's receipt", func() bool {
		return strings.Count(feedKinds(second, "conv1"), "receipt") == 1
	})
}

type failOnePutStore struct {
	Store
	key    string
	failed bool
}

func newReceiptWaitFixtureOn(t *testing.T, st Store, at time.Time) (*Service, *fakeHub, Store, delayedWait) {
	t.Helper()
	first, f := newTaskServiceOn(t, st)
	startedTask(t, first, f)
	first.taskWorking(context.Background(), "box", "s1")
	f.judge = `{"verdict":"done","reason":"Delivery verified"}`
	f.setItems(proto.Item{ID: "answer-1", Kind: proto.KindText, Role: "assistant", Text: "Delivery verified", TS: time.Now()})
	f.setSessions("box", proto.Session{MachineID: "box", SessionID: "s1", Agent: "codex", Status: proto.StatusDone,
		State: proto.StateIdle, LastText: "Delivery verified", UpdatedAt: time.Now(), Rev: 1})
	w := first.newReceiptRecheck(context.Background(), "box", "s1", at)
	selected, arm, err := first.persistReceiptRecheck(context.Background(), w)
	if err != nil || !arm {
		t.Fatalf("persist receipt recheck = %v, %v", arm, err)
	}
	return first, f, st, selected
}

type compareValueGate struct {
	Store
	before func(delayedWaitDoc) error
}

func TestReceiptRecheckClaimErrorReplacesOlderTimer(t *testing.T) {
	first, f, st, w := newReceiptWaitFixture(t, time.Now().Add(-time.Second))
	gate := &compareGateStore{Store: st}
	gate.before = func(call int) error {
		if call == 1 {
			return errors.New("claim store unavailable")
		}
		return nil
	}
	second := newServiceOn(t, f, gate)
	copyReceiptFixtureTasks(first, second)
	ref := SessionRef{MachineID: "box", SessionID: "s1"}
	second.tasks.mu.Lock()
	second.tasks.limitLooks = map[SessionRef]time.Time{ref: time.Now().Add(-time.Hour)}
	second.tasks.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	second.running.Store(&ctx)
	second.runReceiptRecheck(ctx, w, true)
	doc, err := second.readDelayedWaits(context.Background())
	if err != nil || len(doc.Waits) != 1 || !doc.Waits[0].At.After(w.At) {
		t.Fatalf("claim error did not persist the retry deadline: %+v, %v", doc.Waits, err)
	}
	second.tasks.mu.Lock()
	localAt := second.tasks.limitLooks[ref]
	second.tasks.mu.Unlock()
	if !localAt.Equal(doc.Waits[0].At) {
		t.Fatalf("older map entry suppressed the rearm: local=%v durable=%v", localAt, doc.Waits[0].At)
	}
	if err := second.updateDelayedWaits(context.Background(), func(doc *delayedWaitDoc) (bool, error) {
		doc.Waits[0].At = time.Now().Add(-time.Second)
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	doc, err = second.readDelayedWaits(context.Background())
	if err != nil || len(doc.Waits) != 1 {
		t.Fatal(err)
	}
	second.armReceiptRecheck(doc.Waits[0], true)
	waitFor(t, "the receipt after the claim store recovers", func() bool {
		return strings.Count(feedKinds(second, "conv1"), "receipt") == 1
	})
}

func newReceiptWaitFixture(t *testing.T, at time.Time) (*Service, *fakeHub, Store, delayedWait) {
	t.Helper()
	st := withDelayedWaitCAS(planUpdateStore{&planMemStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}}})
	return newReceiptWaitFixtureOn(t, st, at)
}

func TestRestoredReceiptRecheckRejectsStaleBinding(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(todo.Edit, string)
	}{
		{name: "closed", change: func(inventory todo.Edit, id string) {
			now := time.Now()
			inventory.Item(id).DoneAt = &now
		}},
		{name: "deleted", change: func(inventory todo.Edit, id string) {
			inventory.Delete(id)
			for ref, todoID := range inventory.ActiveOwners() {
				if todoID == id {
					inventory.DeactivateAgent(ref)
				}
			}
		}},
		{name: "reopened", change: func(inventory todo.Edit, id string) {
			now := time.Now()
			inventory.Item(id).ReopenedAt = &now
		}},
		{name: "relinked", change: func(inventory todo.Edit, id string) {
			for i := range inventory.Item(id).Agents {
				inventory.Item(id).Agents[i].LinkedAt = inventory.Item(id).Agents[i].LinkedAt.Add(time.Minute)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first, f, st, w := newReceiptWaitFixture(t, time.Now().Add(-time.Second))
			todoEditfirst := first.todos.Edit()
			tc.change(todoEditfirst, w.Receipt.TodoID)
			todoEditfirst.Close()
			second := newServiceOn(t, f, st)
			copyReceiptFixtureTasks(first, second)
			second.restoreDelayedWaits(context.Background())
			waitFor(t, "the stale recheck to be consumed", func() bool {
				doc, err := second.readDelayedWaits(context.Background())
				return err == nil && len(doc.Waits) == 0
			})
			if got := strings.Count(feedKinds(second, "conv1"), "receipt"); got != 0 {
				t.Fatalf("stale recheck produced %d receipts", got)
			}
		})
	}
}

func TestRestoredReceiptRecheckKeepsDeadline(t *testing.T) {
	at := time.Now().Add(500 * time.Millisecond)
	first, f, st, _ := newReceiptWaitFixture(t, at)
	second := newServiceOn(t, f, st)
	copyReceiptFixtureTasks(first, second)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	second.running.Store(&ctx)
	second.restoreDelayedWaits(ctx)
	select {
	case <-time.After(75 * time.Millisecond):
	}
	if got := strings.Count(feedKinds(second, "conv1"), "receipt"); got != 0 {
		t.Fatalf("recheck ran before its deadline and produced %d receipts", got)
	}
	doc, err := second.readDelayedWaits(context.Background())
	if err != nil || len(doc.Waits) != 1 || !doc.Waits[0].At.Equal(at) {
		t.Fatalf("receipt deadline changed: %+v, %v", doc.Waits, err)
	}
}

func TestReceiptRecheckRetainsUnreachableAgent(t *testing.T) {
	first, f, st, w := newReceiptWaitFixture(t, time.Now().Add(-time.Second))
	second := newServiceOn(t, f, st)
	copyReceiptFixtureTasks(first, second)
	second.agentReach = agentReachPolicy{1, time.Millisecond, 50 * time.Millisecond}
	f.mu.Lock()
	f.sessionsFail["box"] = second.agentReach.attempts
	f.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	second.running.Store(&ctx)
	second.runReceiptRecheck(ctx, w, true)
	doc, err := second.readDelayedWaits(context.Background())
	if err != nil || len(doc.Waits) != 1 || doc.Waits[0].Claim != "" || !doc.Waits[0].At.After(w.At) {
		t.Fatalf("unreachable agent was not left retryable: %+v, %v", doc.Waits, err)
	}
	if got := strings.Count(feedKinds(second, "conv1"), "receipt"); got != 0 {
		t.Fatalf("unreachable agent produced %d receipts", got)
	}
}
