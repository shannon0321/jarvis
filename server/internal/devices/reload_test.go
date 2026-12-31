package devices

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestResidentRequiresAnExplicitHandshake(t *testing.T) {
	d := newTestDevices(t)
	m := newMachine(d, MachineConfig{ID: "example-machine", Kind: "local"})
	d.addEntry(m)
	m.online = true
	if d.Resident(m.cfg.ID) {
		t.Fatal("an old node with no capabilities was treated as resident")
	}
	m.info = proto.NodeInfo{Protocol: nodeproto.Version, Capabilities: []string{nodeproto.NodeResume}}
	if !d.Resident(m.cfg.ID) {
		t.Fatal("the resident was missed on its local stdio relay")
	}
	m.online = false
	if d.Resident(m.cfg.ID) {
		t.Fatal("offline node was treated as a connected resident")
	}
}

func TestInitialHandshakeRetriesResidentExec(t *testing.T) {
	d := newTestDevices(t)
	n := &testNode{}
	m := newMachine(d, MachineConfig{ID: "example-machine", Kind: "ssh"})
	var dials atomic.Int32
	m.dialNode = func(ctx context.Context) (net.Conn, error) {
		if dials.Add(1) != 1 {
			return n.dial(ctx)
		}
		a, b := net.Pipe()
		peer := rpc.New("n", b)
		peer.OnRequest = func(context.Context, string, json.RawMessage) (any, error) {
			_ = b.Close() // exec interrupted only the handshake; no application operation was admitted
			return nil, rpc.ErrClosed
		}
		go func() { _ = peer.Serve(ctx, b); _ = b.Close() }()
		return a, nil
	}
	m.warmUntil, m.warmed = time.Now().Add(5*time.Second), make(chan struct{})
	d.addEntry(m)
	runMachine(t, m)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := d.Call(ctx, devicewire.NodeCall{MachineID: m.cfg.ID, Method: "session.send", Params: json.RawMessage(`{"session_id":"example-session"}`)}); err != nil {
		t.Fatalf("first request failed instead of waiting for the retried handshake: %v", err)
	}
	if dials.Load() != 2 || len(n.seen("session.send")) != 1 {
		t.Fatalf("handshake dials=%d application calls=%d", dials.Load(), len(n.seen("session.send")))
	}
}

func TestHandshakeDoesNotRetryARealRefusal(t *testing.T) {
	d := newTestDevices(t)
	m := newMachine(d, MachineConfig{ID: "example-machine", Kind: "ssh"})
	var dials atomic.Int32
	m.dialNode = func(ctx context.Context) (net.Conn, error) {
		dials.Add(1)
		a, b := net.Pipe()
		peer := rpc.New("n", b)
		peer.OnRequest = func(context.Context, string, json.RawMessage) (any, error) {
			return nil, &rpc.Error{Code: "refused", Message: "refused"}
		}
		go func() { _ = peer.Serve(ctx, b); _ = b.Close() }()
		return a, nil
	}
	d.addEntry(m)
	path := &nodePath{src: m}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := m.establishVia(ctx, path, "ssh")
	var coded *rpc.Error
	if !errors.As(err, &coded) || coded.Code != "refused" || dials.Load() != 1 {
		t.Fatalf("refusal was retried or lost: error=%v dials=%d", err, dials.Load())
	}
}

func TestResidentReloadDoesNotReplayRefusedOrDroppedRequests(t *testing.T) {
	for _, dropped := range []bool{false, true} {
		t.Run(map[bool]string{false: "not-started", true: "ambiguous-drop"}[dropped], func(t *testing.T) {
			d := newTestDevices(t)
			m := newMachine(d, MachineConfig{ID: "example-machine", Kind: "ssh"})
			var attempts, effects atomic.Int32
			m.dialNode = func(ctx context.Context) (net.Conn, error) {
				a, b := net.Pipe()
				peer := rpc.New("n", b)
				peer.OnRequest = func(_ context.Context, stringMethod string, params json.RawMessage) (any, error) {
					switch stringMethod {
					case "node.info":
						return proto.NodeInfo{Version: "test"}, nil
					case "sessions.list":
						return map[string]any{"sessions": []proto.Session{}}, nil
					case "session.send":
						if attempts.Add(1) == 1 {
							if !dropped {
								return nil, &rpc.Error{Code: nodeproto.CodeRestarting, Message: nodeproto.CodeRestarting}
							}
							effects.Add(1)
							_ = b.Close()
							return nil, rpc.ErrClosed
						}
						effects.Add(1)
					}
					return map[string]any{"ok": true}, nil
				}
				go func() { _ = peer.Serve(ctx, b); _ = b.Close() }()
				return a, nil
			}
			d.addEntry(m)
			runMachine(t, m)
			eventually(t, time.Second, "node ready", func() bool { m.mu.Lock(); defer m.mu.Unlock(); return m.online })
			m.mu.Lock()
			m.reloadUntil = time.Now().Add(5 * time.Second)
			m.mu.Unlock()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_, err := d.Call(ctx, devicewire.NodeCall{MachineID: m.cfg.ID, Method: "session.send", Params: json.RawMessage(`{"session_id":"example-session"}`)})
			if dropped {
				var coded *rpc.Error
				if !errors.As(err, &coded) || coded.Code != devicewire.CodeNodeClosed || attempts.Load() != 1 {
					t.Fatalf("ambiguous operation replayed: %v attempts=%d", err, attempts.Load())
				}
			} else if !restartingError(err) || attempts.Load() != 1 {
				t.Fatalf("planned reload did not return its refusal: %v attempts=%d", err, attempts.Load())
			}
			if effects.Load() != map[bool]int32{false: 0, true: 1}[dropped] {
				t.Fatalf("unexpected side effect count=%d", effects.Load())
			}
		})
	}
}

func TestSchedulingAndAppsAgreeDuringResidentReconnect(t *testing.T) {
	d := newTestDevices(t)
	m := newMachine(d, MachineConfig{ID: "example-machine"})
	d.addEntry(m)
	m.mu.Lock()
	m.warmUntil, m.warmed = time.Now().Add(time.Second), make(chan struct{})
	m.mu.Unlock()
	app, summary := m.snapshot(), d.summaryOf(m)
	if !app.Online || !summary.Online || !summary.Reachable {
		t.Fatal("scheduling took a waiting machine offline while the apps kept it online")
	}
	m.mu.Lock()
	m.endWarmLocked()
	m.mu.Unlock()
	if m.snapshot().Online || d.summaryOf(m).Reachable {
		t.Fatal("a real offline machine remained available after the existing grace ended")
	}
}

func TestResidentBarrierAbortClearsPauseAndReloadWindow(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	peer, remote := rpc.New("m", a), rpc.New("n", b)
	admitted, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	remote.OnRequest = func(ctx context.Context, method string, _ json.RawMessage) (any, error) {
		if method == "slow" {
			close(admitted)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		return map[string]bool{"ok": true}, nil
	}
	go func() { _ = peer.Serve(ctx, a) }()
	go func() { _ = remote.Serve(ctx, b) }()
	go func() { _ = peer.Call(ctx, "slow", nil, nil) }()
	select {
	case <-admitted:
	case <-time.After(time.Second):
		t.Fatal("old request was not admitted")
	}
	m := &Machine{peer: peer, reconnectGrace: 5 * time.Second}
	barrier, end := context.WithTimeout(ctx, 20*time.Millisecond)
	defer end()
	if _, err := m.residentRestartBarrier(barrier, peer, true); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("barrier did not wait for the old reply: %v", err)
	}
	m.mu.Lock()
	until := m.reloadUntil
	m.mu.Unlock()
	if !until.IsZero() {
		t.Fatal("failed barrier retained its reload window")
	}
	call, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	if err := peer.Call(call, "fast", nil, nil); err != nil {
		t.Fatalf("failed barrier left new requests suspended: %v", err)
	}
}

func TestResidentBarrierFromOldPeerCannotResumeTheNewPeer(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	old, current := rpc.New("old", a), rpc.New("current", b)
	current.SuspendCalls()
	until := time.Now().Add(time.Second)
	m := &Machine{peer: current, reloadUntil: until, reconnectGrace: 5 * time.Second}
	if _, err := m.residentRestartBarrier(context.Background(), old, false); !errors.Is(err, rpc.ErrClosed) {
		t.Fatalf("stale barrier was accepted: %v", err)
	}
	if !m.reloadUntil.Equal(until) {
		t.Fatal("stale barrier changed the new connection's reload window")
	}
	if err := current.Call(context.Background(), "unsent", nil, nil); !errors.Is(err, rpc.ErrSuspended) {
		t.Fatalf("stale barrier resumed the new peer: %v", err)
	}
}

// A node that announced that it starts again is back in a moment, and its Agents work on meanwhile: the computer shows
// as before until then, however it is connected, and offline once it stays away. A link that ends without a word is the
// computer leaving: offline at once.
func TestAnAnnouncedReloadShowsAsBeforeOverALinkToo(t *testing.T) {
	for _, tc := range []struct {
		kind      string
		announced bool
		before    time.Duration // how long it shows as before
	}{{"ssh", false, reconnectGrace}, {"ssh", true, announcedReloadGrace}, {kindLink, false, 0}, {kindLink, true, announcedReloadGrace}} {
		t.Run(fmt.Sprintf("%s announced=%v", tc.kind, tc.announced), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := newTestDevices(t)
				m := newMachine(d, MachineConfig{ID: "example-machine", Kind: tc.kind})
				d.addEntry(m)
				m.reconnectGrace = reconnectGrace
				m.online, m.sessions = true, []proto.Session{{SessionID: "s", Status: proto.StatusWorking}}
				if tc.announced {
					m.reloadUntil = time.Now().Add(announcedReloadGrace)
				}
				start := time.Now()
				m.detach(errors.New("the connection ended"), false)
				for m.snapshot().Online && time.Since(start) <= time.Minute {
					if row, ok := m.session("s"); !ok || row.Status != proto.StatusWorking {
						t.Fatalf("after %s its Agent shows as %q", time.Since(start), row.Status)
					}
					time.Sleep(time.Second)
				}
				if shown := time.Since(start); shown != tc.before {
					t.Fatalf("shown as before for %s, want %s", shown, tc.before)
				}
				synctest.Wait()
				if row, _ := m.session("s"); row.Status != proto.StatusUnknown {
					t.Fatalf("once offline its Agent shows as %q", row.Status)
				}
			})
		})
	}
}

func TestSessionItemsCrossResidentHandover(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newMachine(newTestDevices(t), MachineConfig{ID: "computer", Kind: "local"})
		a, b := net.Pipe()
		defer a.Close()
		defer b.Close()
		m.peer = rpc.New("m", a)
		m.reloadUntil = time.Now().Add(announcedReloadGrace)
		node := rpc.New("n", b)
		var attempts atomic.Int32
		node.OnRequest = func(_ context.Context, method string, _ json.RawMessage) (any, error) {
			if attempts.Add(1) == 1 {
				return nil, &rpc.Error{Code: nodeproto.CodeRestarting, Message: nodeproto.CodeRestarting}
			}
			return map[string]int{"to_seq": 7}, nil
		}
		go m.peer.Serve(t.Context(), a)
		go node.Serve(t.Context(), b)
		var got map[string]int
		if err := m.call(t.Context(), "session.items", nil, &got); err != nil || got["to_seq"] != 7 || attempts.Load() != 2 {
			t.Errorf("session.items: %v, %v attempts=%d", err, got, attempts.Load())
		}
	})
}
