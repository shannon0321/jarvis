package tooluse

import (
	"context"
	"encoding/json"
	"reflect"
	"sync"
	"testing"
	"time"
)

// fakeHost is a store in memory and a clock the test moves.
type fakeHost struct {
	mu   sync.Mutex
	vals map[string][]byte
	now  time.Time
	fail error // Save fails with it
}

func newFakeHost() *fakeHost {
	return &fakeHost{vals: map[string][]byte{}, now: time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)}
}

func (f *fakeHost) host() Host {
	return Host{
		Load: func(_ context.Context, key string, out any) (bool, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			b, ok := f.vals[key]
			if !ok {
				return false, nil
			}
			return true, json.Unmarshal(b, out)
		},
		Save: func(_ context.Context, key string, v any) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.fail != nil {
				return f.fail
			}
			b, err := json.Marshal(v)
			f.vals[key] = b
			return err
		},
		Now: func() time.Time {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.now
		},
	}
}

func (f *fakeHost) advance(d time.Duration) {
	f.mu.Lock()
	f.now = f.now.Add(d)
	f.mu.Unlock()
}

// Usage counts every call per day, runtime and tool; what is older than the window goes.
func TestUsageCountsPerRuntimeWithinTheWindow(t *testing.T) {
	t.Parallel()
	f := newFakeHost()
	b := New(f.host())
	b.Record(Call{Tool: "agents_list", Runtime: "agy", OK: true})
	b.Record(Call{Tool: "agents_list", Runtime: "agy", OK: false})
	b.Record(Call{Tool: "agents_list", Runtime: "claude", OK: true})
	b.Record(Call{Tool: "todo_get", Runtime: "agy", OK: true})
	if got := b.Usage("agy", f.now.Add(-Window))["agents_list"]; !reflect.DeepEqual(got, Counts{Calls: 2, Errors: 1}) {
		t.Fatalf("agy agents_list = %+v", got)
	}
	if got := b.Usage("", f.now.Add(-Window))["agents_list"]; got.Calls != 3 {
		t.Fatalf("all runtimes agents_list = %+v", got)
	}
	f.advance(Window + 48*time.Hour)
	b.Record(Call{Tool: "todo_get", Runtime: "agy", OK: true})
	if got := b.Usage("agy", f.now.Add(-Window)); got["agents_list"].Calls != 0 || got["todo_get"].Calls != 1 {
		t.Fatalf("after the window: %+v", got)
	}
}

// Flush writes only when something changed, and a new book Loads what was written: the counts add to what it
// recorded before loading.
func TestFlushAndLoadKeepUsage(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFakeHost()
	b := New(f.host())
	b.Record(Call{Tool: "task_plan", Runtime: "agy"})
	if err := b.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	written := f.vals[UsageKey]
	delete(f.vals, UsageKey) // a second Flush with nothing new must not write it again
	f.mu.Unlock()
	if err := b.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	_, rewritten := f.vals[UsageKey]
	f.vals[UsageKey] = written
	f.mu.Unlock()
	if rewritten {
		t.Fatal("Flush wrote again with nothing new")
	}

	next := New(f.host())
	next.Record(Call{Tool: "task_plan", Runtime: "agy", OK: true})
	next.Load(ctx)
	next.Load(ctx) // a second Load adds nothing
	if got := next.Usage("agy", f.now.Add(-time.Hour))["task_plan"]; !reflect.DeepEqual(got, Counts{Calls: 2, Errors: 1}) {
		t.Fatalf("loaded usage = %+v", got)
	}
}

// An Agent's calls are counted under WorkerRuntime, and the main conversation's runtimes do not see them.
func TestWorkerCallsAreCountedApart(t *testing.T) {
	t.Parallel()
	f := newFakeHost()
	b := New(f.host())
	b.Record(Call{Tool: "a2a_send", Runtime: WorkerRuntime, OK: true})
	b.Record(Call{Tool: "a2a_send", Runtime: WorkerRuntime})
	b.Record(Call{Tool: "a2a_send", Runtime: WorkerRuntime, OK: true})
	if got := b.Usage(WorkerRuntime, f.now.Add(-time.Hour))["a2a_send"]; !reflect.DeepEqual(got, Counts{Calls: 3, Errors: 1}) {
		t.Fatalf("worker usage = %+v", got)
	}
	if got := b.Usage("agy", f.now.Add(-time.Hour)); len(got) != 0 {
		t.Fatalf("agy usage = %+v", got)
	}
}
