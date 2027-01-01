package devices

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// Stall the projection after the real Manager connection has negotiated resume.
func stalledProjection(t *testing.T, d *Devices) (*residentNode, *Machine, *rpc.Peer, func(), func()) {
	t.Helper()
	n := &residentNode{}
	d.opts.DialNode = func(string) func(context.Context) (net.Conn, error) { return n.dial }
	entered, allow := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(allow) })
	d.opts.Event = func(_, event string, raw json.RawMessage) bool {
		if event == "sessions.changed" {
			var p struct{ Sessions []proto.Session }
			if json.Unmarshal(raw, &p) == nil && len(p.Sessions) > 0 {
				close(entered)
				<-allow
			}
		}
		return false
	}
	cfg, _ := json.Marshal(MachineConfig{ID: "box", Name: "Box", Kind: "ssh"})
	d.Configure(devicewire.Config{HubID: "test", Machines: []json.RawMessage{cfg}})
	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan struct{})
	go func() { defer close(stopped); _ = d.Run(ctx) }()
	t.Cleanup(func() { release(); cancel(); <-stopped })
	<-d.ready
	m := d.machineByID("box")
	<-m.first
	synctest.Wait()
	if !d.Resident("box") || d.ReloadBlocker() != "" {
		t.Fatal("resident did not reach idle")
	}
	n.mu.Lock()
	peer := n.peer
	n.mu.Unlock()
	if err := peer.Notify("sessions.changed", map[string]any{"sessions": []proto.Session{{SessionID: "active", Status: proto.StatusWorking}}}); err != nil {
		t.Fatal(err)
	}
	<-entered
	return n, m, peer, release, cancel
}

func TestRefusedResumePreservesReadEventAndKnownSend(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		store := &modeChangesStore{memStore: newMemStore()}
		d := New(Options{Hub: &fakeHost{}, Store: store})
		n, m, node, release, _ := stalledProjection(t, d)
		if err := node.Notify(proto.EventModeRestart, proto.ModeRestartEvent{SessionID: "active", Outcome: proto.ModeRestartDone}); err != nil {
			t.Fatal(err)
		}
		m.mu.Lock()
		client := m.peer
		m.mu.Unlock()
		sent := make(chan error, 1)
		go func() {
			var result struct{ OK bool }
			err := client.Call(t.Context(), "session.send", map[string]string{"session_id": "active"}, &result)
			if err == nil && !result.OK {
				err = errors.New("missing receipt")
			}
			sent <- err
		}()
		synctest.Wait()
		n.mu.Lock()
		n.restarted = true
		n.mu.Unlock()
		n.cut()
		<-client.Done()
		if transports, fresh := n.counts(); transports != 2 || fresh != 1 {
			t.Errorf("expected one refused resume, got %d transports, %d fresh", transports, fresh)
		}
		release()
		synctest.Wait()
		if err := <-sent; err != nil {
			t.Errorf("known reply lost: %v", err)
		}
		if rows := store.recorded(); len(rows) != 1 || rows[0].Kind != managerstore.ModeChangeRestartDone {
			t.Errorf("recorded %d restart outcomes", len(rows))
		}
	})
}

func TestManagerShutdownRetainsQueuedToolAndState(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		store := &blockingStateStore{memStore: newMemStore(), entered: make(chan struct{}), release: make(chan struct{})}
		d := New(Options{Hub: &fakeHost{}, Store: store, Answer: func(ctx context.Context, _, method string, _ json.RawMessage) (any, bool, error) {
			if method != "mcp.call" {
				return nil, false, nil
			}
			return nil, true, &rpc.Error{Code: "reload_refused"}
		}})
		_, _, node, release, stop := stalledProjection(t, d)
		refusal := make(chan error, 1)
		go func() { refusal <- node.Call(t.Context(), "mcp.call", nil, nil) }()
		synctest.Wait()
		if d.ReloadBlocker() == "" {
			t.Error("handover missed queued tool")
		}
		if err := node.Notify("state.put", statePutPayload("active")); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		stop()
		synctest.Wait()
		release()
		synctest.Wait()
		select {
		case err := <-refusal:
			var re *rpc.Error
			if !errors.As(err, &re) || re.Code != "reload_refused" {
				t.Errorf("missing explicit refusal: %v", err)
			}
		default:
			t.Error("tool still pending")
		}
		close(store.release)
		synctest.Wait()
		if !slices.Equal(store.writes, []string{"active"}) {
			t.Errorf("persisted %v", store.writes)
		}
	})
}

func TestReadAheadRestartBarrierWaitsForPersistedState(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		store := &blockingStateStore{memStore: newMemStore(), entered: make(chan struct{}), release: make(chan struct{})}
		d := New(Options{Hub: &fakeHost{}, Store: store})
		_, _, node, release, _ := stalledProjection(t, d)
		if err := node.Notify("state.put", statePutPayload("active")); err != nil {
			t.Fatal(err)
		}
		answer := make(chan error, 1)
		go func() {
			var reply struct {
				Ready bool `json:"restart_ready"`
			}
			err := node.Call(t.Context(), "state.load", map[string]bool{"restart_barrier": true}, &reply)
			if err == nil && !reply.Ready {
				err = errors.New("restart barrier refused")
			}
			answer <- err
		}()
		synctest.Wait()
		if d.ReloadBlocker() == "" || len(answer) != 0 {
			t.Error("queued state missed the reload barrier")
		}
		release()
		<-store.entered
		synctest.Wait()
		if len(answer) != 0 {
			t.Error("restart barrier passed an uncommitted state write")
		}
		close(store.release)
		synctest.Wait()
		if err := <-answer; err != nil || !slices.Equal(store.writes, []string{"active"}) {
			t.Errorf("barrier %v, writes %v", err, store.writes)
		}
	})
}
