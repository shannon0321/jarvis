package assistant

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func discoveryTools(t *testing.T, out map[string]any) ([]proto.Tool, string) {
	t.Helper()
	if out["unchanged"] == true {
		t.Fatalf("watch stayed unchanged: %+v", out)
	}
	tools, ok := out["tools"].([]proto.Tool)
	if !ok {
		t.Fatalf("watch returned no full tool list: %+v", out)
	}
	revision, _ := out["revision"].(string)
	if revision == "" {
		t.Fatalf("watch returned no revision: %+v", out)
	}
	return tools, revision
}

type watchProbe struct {
	t      *testing.T
	s      *Service
	ctx    context.Context
	wg     sync.WaitGroup
	mu     sync.Mutex
	tick   chan time.Time
	events chan string
}

func newWatchProbe(t *testing.T, s *Service) *watchProbe {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	p := &watchProbe{
		t:      t,
		s:      s,
		ctx:    ctx,
		tick:   make(chan time.Time),
		events: make(chan string, 8),
	}
	s.mcpChanges.setWatchHooks(
		func(event string) {
			select {
			case p.events <- event:
			case <-ctx.Done():
			}
		},
		func(time.Duration) (<-chan time.Time, func()) {
			p.mu.Lock()
			ch := p.tick
			p.mu.Unlock()
			return ch, func() {}
		},
	)
	t.Cleanup(func() {
		cancel()
		p.wg.Wait()
		s.mcpChanges.setWatchHooks(nil, nil)
	})
	return p
}

func (p *watchProbe) start(machine, session string, assistant, guest bool, since string) <-chan map[string]any {
	p.t.Helper()
	out := make(chan map[string]any, 1)
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		out <- p.s.sessionMCPToolsSince(p.ctx, machine, session, assistant, guest, since)
	}()
	return out
}

func (p *watchProbe) requireEvent(want string) {
	p.t.Helper()
	select {
	case got := <-p.events:
		if got != want {
			p.t.Fatalf("watch event %q, want %q", got, want)
		}
	case <-time.After(time.Second):
		p.t.Fatalf("watch did not emit %q", want)
	}
}

func (p *watchProbe) triggerHeartbeat() {
	p.mu.Lock()
	close(p.tick)
	p.tick = make(chan time.Time)
	p.mu.Unlock()
}

func TestDispatchGuardNaturalExpiryUpdatesRevisionAwareList(t *testing.T) {
	f := newGuardFakeHub()
	s := newTestService(t, f)
	full := s.sessionMCPTools(context.Background(), guardMachine, guardSession, true, false)
	now := time.Now().UTC()
	advance := make(chan time.Time, 1)
	var current atomic.Value
	current.Store(now)
	restoreClock := s.guard.SetClock(func() time.Time {
		select {
		case next := <-advance:
			current.Store(next)
			return next
		default:
			return current.Load().(time.Time)
		}
	})
	t.Cleanup(restoreClock)
	expires := now.Add(time.Minute)
	g := guardPolicy(t, "task_plan")
	g.ExpiresAt = &expires
	putGuard(t, s, g)

	before, revision := discoveryTools(t, s.sessionMCPToolsSince(t.Context(), guardMachine, guardSession, true, false, ""))
	if slices.Contains(guardNamesOf(before), "task_plan") {
		t.Fatal("the enabled guard did not narrow the initial list")
	}
	probe := newWatchProbe(t, s)
	watch := probe.start(guardMachine, guardSession, true, false, revision)
	probe.requireEvent("wait")
	advance <- now.Add(2 * time.Minute)
	probe.triggerHeartbeat()
	probe.requireEvent("heartbeat")
	after, nextRevision := discoveryTools(t, <-watch)
	if nextRevision == revision {
		t.Fatal("natural expiry did not change the discovery revision")
	}
	if !reflect.DeepEqual(full, after) {
		t.Fatalf("expiry did not restore the complete original set: got %d tools, want %d", len(after), len(full))
	}
}

func TestDispatchGuardReadRecoveryUpdatesRevisionAwareList(t *testing.T) {
	f := newGuardFakeHub()
	st := &guardRecoveryStore{memStore: &memStore{vals: map[string][]byte{}}}
	s := newServiceOn(t, f, st)
	full := s.sessionMCPTools(context.Background(), guardMachine, guardSession, true, false)
	st.down.Store(true)
	_, revision := discoveryTools(t, s.sessionMCPToolsSince(t.Context(), guardMachine, guardSession, true, false, ""))
	probe := newWatchProbe(t, s)
	watch := probe.start(guardMachine, guardSession, true, false, revision)
	probe.requireEvent("wait")
	st.down.Store(false)
	probe.triggerHeartbeat()
	probe.requireEvent("heartbeat")
	after, nextRevision := discoveryTools(t, <-watch)
	if nextRevision == revision {
		t.Fatal("read recovery did not change the discovery revision")
	}
	if !reflect.DeepEqual(full, after) {
		t.Fatalf("read recovery did not restore the complete original set: got %d tools, want %d", len(after), len(full))
	}
}

type guardRecoveryStore struct {
	*memStore
	down atomic.Bool
}

func (s *guardRecoveryStore) Setting(ctx context.Context, key string, out any) (bool, error) {
	if key == dispatchGuardSetting && s.down.Load() {
		return false, errors.New("temporary guard read failure")
	}
	return s.memStore.Setting(ctx, key, out)
}

type guardSecondReadStore struct {
	*memStore
	reads atomic.Int32
}

func (s *guardSecondReadStore) Setting(ctx context.Context, key string, out any) (bool, error) {
	if key == dispatchGuardSetting && s.reads.Add(1) == 2 {
		return false, errors.New("one-read outage after a healthy admission read")
	}
	return s.memStore.Setting(ctx, key, out)
}

func TestDispatchGuardSecondReadFailureRecoversWholeSet(t *testing.T) {
	st := &guardSecondReadStore{memStore: &memStore{vals: map[string][]byte{}}}
	s := newServiceOn(t, newGuardFakeHub(), st)
	full := s.sessionMCPTools(context.Background(), guardMachine, guardSession, true, false)
	st.reads.Store(0)
	before, revision := discoveryTools(t, s.sessionMCPToolsSince(context.Background(), guardMachine, guardSession, true, false, ""))
	if slices.Contains(guardNamesOf(before), "task_plan") {
		t.Fatal("the one-read outage did not narrow the initial list")
	}
	if got := st.reads.Load(); got != 2 {
		t.Fatalf("initial response sampled guard %d times, want 2", got)
	}
	after, nextRevision := discoveryTools(t, s.sessionMCPToolsSince(context.Background(), guardMachine, guardSession, true, false, revision))
	if nextRevision == revision {
		t.Fatal("the failed decision remained bound to the recovered list")
	}
	if !reflect.DeepEqual(full, after) {
		t.Fatalf("recovery did not restore the complete original set: got %d tools, want %d", len(after), len(full))
	}
}
