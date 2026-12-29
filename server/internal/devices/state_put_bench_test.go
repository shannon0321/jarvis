package devices

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/devices/nodestate"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func statePutPayload(id string) json.RawMessage {
	raw, _ := json.Marshal(map[string]any{"session_id": id, "state": managerstore.NodeSession{}})
	return raw
}

func TestStateLoadAndRestartDrainTheFIFO(t *testing.T) {
	store := &blockingStateStore{memStore: newMemStore(), entered: make(chan struct{}), release: make(chan struct{})}
	d := New(Options{Store: store})
	d.ctx = t.Context()
	t.Cleanup(d.workers.Wait)
	m := newMachine(d, MachineConfig{ID: "example-machine"})
	m.onEvent("state.put", statePutPayload("first"))
	<-store.entered
	m.onEvent("state.put", statePutPayload("second"))

	// The same machine queue is still used after transport replacement.
	m.peer = rpc.New("manager-reconnected", &bytes.Buffer{})
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := m.onRequest(canceled, "state.load", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("state.load acknowledged pending writes: %v", err)
	}
	if _, err := m.residentRestartBarrier(canceled, m.peer, true); !errors.Is(err, context.Canceled) {
		t.Fatalf("restart barrier acknowledged pending writes: %v", err)
	}
	close(store.release)
	if _, err := m.residentRestartBarrier(t.Context(), m.peer, true); err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	writes := slices.Clone(store.writes)
	store.mu.Unlock()
	if !slices.Equal(writes, []string{"first", "second"}) {
		t.Fatalf("committed order = %v", writes)
	}
}

func TestSaturatedStatePutWaitsAndDrainsInOrder(t *testing.T) {
	store := &blockingStateStore{memStore: newMemStore(), entered: make(chan struct{}), release: make(chan struct{})}
	saturated := make(chan struct{})
	d := New(Options{Store: store, Logf: func(f string, _ ...any) {
		if strings.Contains(f, "queue saturated") {
			close(saturated)
		}
	}})
	d.ctx = t.Context()
	t.Cleanup(d.workers.Wait)
	m := newMachine(d, MachineConfig{ID: "example-machine"})
	for i := range nodestate.MaxPending {
		m.onEvent("state.put", statePutPayload(fmt.Sprint(i)))
	}
	admitted := make(chan struct{})
	go func() {
		defer close(admitted)
		m.onEvent("state.put", statePutPayload("overflow"))
	}()
	select {
	case <-admitted:
		t.Fatal("saturation did not apply backpressure")
	case <-saturated:
	}
	close(store.release)
	<-admitted
	if err := m.waitNodeState(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	writes := slices.Clone(store.writes)
	store.mu.Unlock()
	if len(writes) != nodestate.MaxPending+1 || writes[nodestate.MaxPending] != "overflow" {
		t.Fatalf("saturation lost or reordered a write: %v", writes)
	}
}

type isolatedStateErrorStore struct{ *memStore }

func (isolatedStateErrorStore) PutNodeSession(_ context.Context, machine, _ string, _ managerstore.NodeSession) error {
	if machine == "example-failing-machine" {
		return errors.New("synthetic permanent write failure")
	}
	return nil
}

func (isolatedStateErrorStore) NodeSessions(context.Context, string) (map[string]managerstore.NodeSession, error) {
	return map[string]managerstore.NodeSession{}, nil
}

func TestFailingStatePutDoesNotDelayOtherMachines(t *testing.T) {
	d := New(Options{Store: isolatedStateErrorStore{newMemStore()}})
	ctx, cancel := context.WithCancel(t.Context())
	d.ctx = ctx
	t.Cleanup(func() { cancel(); d.workers.Wait() })
	bad := newMachine(d, MachineConfig{ID: "example-failing-machine"})
	good := newMachine(d, MachineConfig{ID: "example-healthy-machine"})
	bad.onEvent("state.put", statePutPayload("bad"))
	if _, err := bad.onRequest(t.Context(), "state.load", nil); err == nil {
		t.Fatal("failed state write was acknowledged")
	}
	good.onEvent("state.put", statePutPayload("healthy"))
	if _, err := good.onRequest(t.Context(), "state.load", nil); err != nil {
		t.Fatal(err)
	}
	cancel()
	d.workers.Wait()
	if err := bad.waitNodeState(ctx, true); !errors.Is(err, nodestate.ErrPending) {
		t.Fatal("shutdown flushed a failed write or stranded its worker")
	}
}

type blockingStateStore struct {
	*memStore
	entered chan struct{}
	release chan struct{}
	once    sync.Once
	mu      sync.Mutex
	writes  []string
}

func (s *blockingStateStore) PutNodeSession(ctx context.Context, _, id string, _ managerstore.NodeSession) error {
	s.once.Do(func() { close(s.entered) })
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.release:
	}
	s.mu.Lock()
	s.writes = append(s.writes, id)
	s.mu.Unlock()
	return nil
}

func (s *blockingStateStore) NodeSessions(context.Context, string) (map[string]managerstore.NodeSession, error) {
	return map[string]managerstore.NodeSession{}, nil
}

// Run explicitly with -benchtime=1x. Put one second of store latency behind
// the node's state event while measuring actual RPC replies on that stream.
func BenchmarkNodeRPCDuringStatePut(b *testing.B) {
	for _, burst := range []int{1, 65} {
		b.Run(fmt.Sprintf("puts-%d", burst), func(b *testing.B) {
			b.StopTimer()
			ctx, cancel := context.WithTimeout(b.Context(), 5*time.Second)
			defer cancel()
			store := &blockingStateStore{memStore: newMemStore(), entered: make(chan struct{}), release: make(chan struct{})}
			d := New(Options{Store: store})
			d.ctx = ctx
			m := newMachine(d, MachineConfig{ID: "example-machine"})
			a, z := net.Pipe()
			defer a.Close()
			defer z.Close()
			manager, node := rpc.New("manager", a), rpc.New("node", z)
			manager.OnEvent = m.onEvent
			manager.OnRequest = m.onRequest
			node.OnRequest = func(context.Context, string, json.RawMessage) (any, error) { return true, nil }
			go manager.Serve(ctx, a)
			go node.Serve(ctx, z)
			accepted := make(chan error, 1)
			go func() {
				for i := range burst {
					if err := node.Notify("state.put", statePutPayload(fmt.Sprintf("session-%d", i))); err != nil {
						accepted <- err
						return
					}
				}
				accepted <- nil
			}()
			select {
			case <-store.entered:
			case <-ctx.Done():
				b.Fatal(ctx.Err())
			}
			release := time.AfterFunc(time.Second, func() { close(store.release) })
			defer release.Stop()
			// Let the burst reach the read loop before measuring manager RPCs.
			if burst > 1 {
				select {
				case err := <-accepted:
					if err != nil {
						b.Fatal(err)
					}
					accepted <- nil
				case <-time.After(25 * time.Millisecond):
				}
			}
			type result struct {
				elapsed time.Duration
				err     error
			}
			const calls = 100
			done := make(chan result, calls)
			for range calls {
				go func() {
					at := time.Now()
					var pong bool
					err := manager.Call(ctx, "node.ping", nil, &pong)
					done <- result{time.Since(at), err}
				}()
			}
			times := make([]time.Duration, 0, calls)
			for range calls {
				res := <-done
				if res.err != nil {
					b.Fatal(res.err)
				}
				times = append(times, res.elapsed)
			}
			if err := <-accepted; err != nil {
				b.Fatal(err)
			}
			if err := node.Call(ctx, "state.load", nil, nil); err != nil {
				b.Fatal(err)
			}
			store.mu.Lock()
			written := slices.Clone(store.writes)
			store.mu.Unlock()
			for i, id := range written {
				if id != fmt.Sprintf("session-%d", i) {
					b.Fatalf("state write %d = %q", i, id)
				}
			}
			if len(written) != burst {
				b.Fatalf("committed %d/%d writes", len(written), burst)
			}
			slices.Sort(times)
			b.ReportMetric(float64(times[49].Microseconds()), "p50-us")
			b.ReportMetric(float64(times[98].Microseconds()), "p99-us")
		})
	}
}
