package devices

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type runtimeUsageStore struct {
	*usageMemStore
	saved []managerstore.UsageWrite
}

func (s *runtimeUsageStore) AddUsage(_ context.Context, m string, b []proto.UsageBucket) error {
	s.saved = append(s.saved, managerstore.UsageWrite{Machine: m, Buckets: b, Add: true})
	return nil
}

type runtimeUsageBatchStore struct{ *runtimeUsageStore }

func (s *runtimeUsageBatchStore) PutUsages(_ context.Context, w []managerstore.UsageWrite) ([]error, error) {
	s.saved = append(s.saved, w...)
	return nil, nil
}

func TestRuntimeUsageCrossesProcessingMinute(t *testing.T) {
	store := &runtimeUsageStore{usageMemStore: &usageMemStore{memStore: newMemStore(), done: make(chan struct{}, 2)}}
	d := New(Options{Hub: &fakeHost{}, Store: store})
	now := time.Now().Truncate(time.Minute)
	bucket := proto.UsageBucket{Minute: now.Add(-usageNodeWindow).Unix(), Model: "m", Agent: "grok", Output: 5, Requests: 1}
	data, err := json.Marshal(map[string]any{"add": true, "buckets": []proto.UsageBucket{bucket}})
	if err != nil {
		t.Fatal(err)
	}
	d.onUsage("box", data, now.Add(55*time.Second))
	d.onUsage("box", data, now.Add(time.Minute))
	d.saveUsage(context.Background(), store, []usageWrite{<-d.usageWrites, <-d.usageWrites})
	live := d.usage.buckets("box")
	if len(live) != 1 || live[0].Output != 10 || live[0].Requests != 2 {
		t.Fatalf("live boundary totals: %+v", live)
	}
	if len(store.saved) != 2 || store.saved[0].Buckets[0] != bucket || store.saved[1].Buckets[0] != bucket {
		t.Fatalf("stored boundary writes: %+v", store.saved)
	}
}

func TestRuntimeUsageAddSurvivesFull(t *testing.T) {
	now := time.Now().Truncate(time.Minute)
	for _, batch := range []bool{false, true} {
		s := &runtimeUsageStore{usageMemStore: &usageMemStore{memStore: newMemStore(), done: make(chan struct{}, 8)}}
		var st Store = s
		if batch {
			st = &runtimeUsageBatchStore{s}
		}
		d := New(Options{Hub: &fakeHost{}, Store: st})
		b := func(agent string, out int64) proto.UsageBucket {
			return proto.UsageBucket{Minute: now.Unix(), Model: "m", Agent: agent, Output: out, Requests: 1}
		}
		send := func(add, full bool, bs ...proto.UsageBucket) {
			p, _ := json.Marshal(map[string]any{"add": add, "full": full, "buckets": bs, "load": 4, "cpus": 2, "launchers": true})
			d.onUsage("box", p, now)
		}
		send(false, true, b("claude", 50), b("", 100))
		send(true, false, b("grok", 10))
		send(true, false, b("grok", 20))
		send(false, true, b("claude", 5))
		got := d.usage.buckets("box")
		var total int64
		for _, x := range got {
			total += x.Output
		}
		if total != 35 || len(got) != 2 {
			t.Fatalf("full erased runtime deltas: %+v", got)
		}
		send(true, true, b("grok", 1000))
		if len(d.usageWrites) != 4 {
			t.Fatal("accepted mixed full/add")
		}
		var writes []usageWrite
		for len(d.usageWrites) > 0 {
			writes = append(writes, <-d.usageWrites)
		}
		d.saveUsage(context.Background(), d.usageStore(), writes)
		if batch {
			if len(s.saved) != 4 || !s.saved[1].Add || s.saved[0].Add || s.saved[3].ReplaceFrom.IsZero() {
				t.Fatalf("batch flags lost: %+v", s.saved)
			}
		} else {
			if len(s.saved) != 2 || !s.saved[0].Add || !s.saved[1].Add {
				t.Fatalf("fallback lost deltas: %+v", s.saved)
			}
		}
	}
}

// What a node said to add is stored when the manager stops, the write being gathered and those behind it alike: the
// node forgot it as it sent it, so no reconnect brings it back.
func TestRuntimeUsageIsStoredAtTheStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &runtimeUsageStore{usageMemStore: &usageMemStore{memStore: newMemStore(), done: make(chan struct{}, 8)}}
		d := New(Options{Hub: &fakeHost{}, Store: &runtimeUsageBatchStore{s}})
		d.usageWait = time.Hour
		add := func(machine string) { d.usageWrites <- usageWrite{machine: machine, add: true} }
		ctx, cancel := context.WithCancel(t.Context())
		stopped := make(chan struct{})
		go func() { d.usageLoop(ctx); close(stopped) }()
		add("a")
		synctest.Wait()
		add("b") // a wrote just now: this one waits for more
		synctest.Wait()
		if len(s.saved) != 1 {
			t.Fatalf("stored before the stop: %+v", s.saved)
		}
		cancel()
		add("c")
		<-stopped
		var machines []string
		for _, w := range s.saved {
			machines = append(machines, w.Machine)
		}
		for len(d.usageWrites) > 0 { // one that came after the writer ended
			machines = append(machines, (<-d.usageWrites).machine)
		}
		if !slices.Equal(machines, []string{"a", "b", "c"}) || len(s.saved) < 2 {
			t.Fatalf("stored %v, want a, b and c", machines)
		}
	})
}

func TestUsageReplayScopesAgyFullWindows(t *testing.T) {
	s := &runtimeUsageBatchStore{&runtimeUsageStore{usageMemStore: &usageMemStore{memStore: newMemStore()}}}
	d := New(Options{Hub: &fakeHost{}, Store: s})
	now := time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC)
	agy := proto.UsageBucket{Minute: now.Unix(), Model: "gemini-test", Agent: "agy", Input: 9, CacheRead: 40, Output: 4, Requests: 1}
	report := func(agents []string, buckets ...proto.UsageBucket) {
		t.Helper()
		p, err := json.Marshal(proto.UsageReport{Full: true, Buckets: buckets, FileAgents: agents})
		if err != nil {
			t.Fatal(err)
		}
		d.onUsage("box", p, now)
		d.saveUsage(t.Context(), s, []usageWrite{<-d.usageWrites})
	}
	report([]string{"claude", "codex", "agy"}, agy)
	report(nil)
	if got := d.usage.buckets("box"); !slices.Equal(got, []proto.UsageBucket{agy}) {
		t.Fatalf("legacy replay changed agy usage: %+v", got)
	}
	report([]string{"claude", "codex", "agy"}, agy)
	if got := d.usage.buckets("box"); !slices.Equal(got, []proto.UsageBucket{agy}) {
		t.Fatalf("repeated full report changed agy usage: %+v", got)
	}
	report([]string{"claude", "codex", "agy"})
	if got := d.usage.buckets("box"); len(got) != 0 {
		t.Fatalf("empty full agy report did not clear the window: %+v", got)
	}
	if len(s.saved) != 4 || s.saved[1].FileAgents != nil || !slices.Contains(s.saved[3].FileAgents, "agy") {
		t.Fatalf("store received the wrong replace scopes: %+v", s.saved)
	}
}
