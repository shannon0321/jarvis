package agentqueue

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"
)

type memStore struct {
	mu   sync.Mutex
	data map[string][]byte
}

func (m *memStore) Setting(_ context.Context, key string, out any) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.data[key]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(b, out)
}

func (m *memStore) PutSetting(_ context.Context, key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.data == nil {
		m.data = map[string][]byte{}
	}
	m.data[key] = b
	return nil
}

var (
	a1 = Agent{"box", "s1"}
	a2 = Agent{"box", "s2"}
)

func ids(entries []Entry) []string {
	out := []string{}
	for _, e := range entries {
		out = append(out, e.TodoID)
	}
	return out
}

func all(Entry) bool { return true }

func TestEachAgentsTasksComeOutInArrivalOrderOneAtATime(t *testing.T) {
	t.Parallel()
	st := &memStore{}
	q := New(func() Store { return st }, func() time.Time { return time.Unix(100, 0) })
	ctx := t.Context()
	for i, a := range []Agent{a1, a2, a1, a1} {
		ahead, err := q.Push(ctx, Entry{TodoID: fmt.Sprintf("todo_%d", i), Agent: a})
		if want := []int{0, 0, 1, 2}[i]; err != nil || ahead != want {
			t.Fatalf("push %d: ahead %d, %v", i, ahead, err)
		}
	}
	first, _ := q.Claim(ctx, all)
	if got := ids(first); !slices.Equal(got, []string{"todo_0", "todo_1"}) {
		t.Fatalf("first claim %v", got)
	}
	if again, _ := q.Claim(ctx, all); len(again) != 0 {
		t.Fatalf("a claimed Agent gave another task: %v", ids(again))
	}
	q.Release(first[0])
	if again, _ := q.Claim(ctx, all); !slices.Equal(ids(again), []string{"todo_0"}) {
		t.Fatalf("a released head: %v", ids(again))
	}
	if ok, err := q.Drop(ctx, "todo_0"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if next, _ := q.Claim(ctx, all); !slices.Equal(ids(next), []string{"todo_2"}) {
		t.Fatalf("after drop: %v", ids(next))
	}
	// A manager that starts over reads the queue back, without the earlier one's claims.
	restarted := New(func() Store { return st }, time.Now)
	got, err := restarted.Claim(ctx, all)
	if err != nil || !slices.Equal(ids(got), []string{"todo_1", "todo_2"}) {
		t.Fatalf("after restart: %v %v", ids(got), err)
	}
	if !got[0].At.Equal(time.Unix(100, 0)) {
		t.Errorf("stamp %v", got[0].At)
	}
}

func TestPruneDropsOnlyUnclaimedEntriesThatAreGone(t *testing.T) {
	t.Parallel()
	q := New(nil, time.Now)
	ctx := t.Context()
	for _, id := range []string{"todo_a", "todo_b", "todo_c"} {
		if _, err := q.Push(ctx, Entry{TodoID: id, Agent: a1}); err != nil {
			t.Fatal(err)
		}
	}
	if claimed, _ := q.Claim(ctx, all); len(claimed) != 1 {
		t.Fatal(claimed)
	}
	dropped, err := q.Prune(ctx, func(e Entry) bool { return e.TodoID != "todo_c" })
	if err != nil || !slices.Equal(ids(dropped), []string{"todo_b"}) {
		t.Fatalf("dropped %v %v", ids(dropped), err)
	}
	if last, ok, _ := q.Last(ctx, a1); !ok || last.TodoID != "todo_c" {
		t.Fatalf("last %v %v", last.TodoID, ok)
	}
	if _, ok, _ := q.Last(ctx, a2); ok {
		t.Fatal("an Agent with nothing queued had a last task")
	}
}

func TestConcurrentPassesClaimEachHeadOnce(t *testing.T) {
	t.Parallel()
	q := New(nil, time.Now)
	ctx := t.Context()
	const n = 50
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := q.Push(ctx, Entry{TodoID: fmt.Sprintf("todo_%02d", i), Agent: a1}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	var mu sync.Mutex
	var order []string
	for len(order) < n {
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				claimed, err := q.Claim(ctx, all)
				if err != nil {
					t.Error(err)
				}
				for _, e := range claimed {
					mu.Lock()
					order = append(order, e.TodoID)
					mu.Unlock()
					if _, err := q.Drop(ctx, e.TodoID); err != nil {
						t.Error(err)
					}
				}
			}()
		}
		wg.Wait()
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(order) != n || len(q.entries) != 0 || len(q.claimed) != 0 {
		t.Fatalf("claimed %d of %d, %d left, %d held", len(order), n, len(q.entries), len(q.claimed))
	}
	if slices.Sort(order); len(slices.Compact(order)) != n {
		t.Fatal("a task was claimed twice")
	}
}

func TestAComputerAwayIsReportedForAllThatWaitsOnItFromWhenItLeft(t *testing.T) {
	t.Parallel()
	now := time.Unix(100, 0)
	q, ctx := New(nil, func() time.Time { return now }), t.Context()
	other := Agent{"laptop", "s9"}
	for i, a := range []Agent{a1, other, a1} {
		if _, err := q.Push(ctx, Entry{TodoID: fmt.Sprintf("todo_%d", i), Agent: a}); err != nil {
			t.Fatal(err)
		}
	}
	away := func(gone string) []string {
		held, err := q.HeldAway(ctx, 10*time.Minute, func(machine string) bool { return machine == gone })
		if err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, h := range held {
			out = append(out, h.TodoID)
		}
		return out
	}
	if got := away("box"); len(got) != 0 {
		t.Fatalf("at once: %v", got)
	}
	now = now.Add(9 * time.Minute)
	away("") // it was back for a moment
	if got := away("box"); len(got) != 0 {
		t.Fatalf("nine minutes, back in between: %v", got)
	}
	now = now.Add(10 * time.Minute)
	if got := away("box"); !slices.Equal(got, []string{"todo_0", "todo_2"}) {
		t.Fatalf("after ten minutes away: %v", got)
	}
}

func TestActivationKeepsTheHeadInOrderWithoutHoldingTheQueueLock(t *testing.T) {
	ctx := t.Context()
	q := New(nil, time.Now)
	agent := Agent{Machine: "box", Session: "worker"}
	activating := make(chan struct{})
	ready := make(chan struct{})
	released := false
	result := make(chan error, 1)
	go func() {
		_, err := q.PushBeforeDispatch(ctx, Entry{TodoID: "todo_first", Agent: agent}, func() error {
			close(activating)
			<-ready
			return nil
		})
		result <- err
	}()
	<-activating
	defer func() {
		if !released {
			close(ready)
			<-result
		}
	}()
	if _, err := q.Push(ctx, Entry{TodoID: "todo_second", Agent: agent}); err != nil {
		t.Fatal(err)
	}
	if claimed, err := q.Claim(ctx, func(Entry) bool { return true }); err != nil || len(claimed) != 0 {
		t.Fatalf("queue handed out a task while its head was activating: %v (%v)", claimed, err)
	}
	if dropped, err := q.Prune(ctx, func(e Entry) bool { return e.TodoID == "todo_first" }); err != nil || len(dropped) != 0 {
		t.Fatalf("queue pruned a task while it was activating: %v (%v)", dropped, err)
	}
	close(ready)
	released = true
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if claimed, err := q.Claim(ctx, func(Entry) bool { return true }); err != nil || len(claimed) != 1 || claimed[0].TodoID != "todo_first" {
		t.Fatalf("queue did not hand out the activated head first: %v (%v)", claimed, err)
	}
}
