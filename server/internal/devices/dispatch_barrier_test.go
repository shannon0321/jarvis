package devices

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/devices/nodestate"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

type failedHeadStore struct {
	*nodeStates
	attempts []string
	failing  bool
}

func (s *failedHeadStore) PutNodeSession(_ context.Context, _, id string, _ managerstore.NodeSession) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.attempts = append(s.attempts, id)
	if s.failing {
		return errors.New("store unavailable")
	}
	return nil
}

func TestFailedStateHeadBoundsShutdownAndReplyCancellation(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		store := &failedHeadStore{nodeStates: &nodeStates{memStore: newMemStore()}, failing: true}
		var saturated, undrained bool
		d := New(Options{Hub: &fakeHost{}, Store: store, Logf: func(format string, _ ...any) {
			switch {
			case strings.Contains(format, "queue saturated"):
				saturated = true
			case strings.Contains(format, "did not drain"):
				undrained = true
			}
		}})
		resident, m, node, release, stop := stalledProjection(t, d)
		t.Cleanup(func() { store.mu.Lock(); store.failing = false; store.mu.Unlock() })
		release()
		for i := range nodestate.MaxPending {
			if err := node.Notify("state.put", statePutPayload(fmt.Sprint(i))); err != nil {
				t.Fatal(err)
			}
		}
		synctest.Wait()
		if d.ReloadBlocker() != "" || len(store.attempts) == 0 {
			t.Fatal("expected quiet dispatch and a failing state writer")
		}
		if err := node.Notify("state.put", statePutPayload("overflow")); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if !saturated || d.ReloadBlocker() == "" {
			t.Fatal("the last state frame did not block on admission")
		}
		client := m.peer
		call := func(ctx context.Context, method string) <-chan error {
			result := make(chan error, 1)
			go func() {
				var out struct{ OK bool }
				err := client.Call(ctx, method, map[string]string{"session_id": "active"}, &out)
				if err == nil && !out.OK {
					err = errors.New("missing result")
				}
				result <- err
			}()
			return result
		}
		ctx, cancel := context.WithCancel(t.Context())
		known := call(t.Context(), "session.send")
		canceled := call(ctx, "session.watch")
		synctest.Wait()
		resident.mu.Lock()
		resident.restarted = true
		resident.mu.Unlock()
		resident.cut()
		<-client.Done()
		synctest.Wait()
		cancel()
		synctest.Wait()
		select {
		case err := <-canceled:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("canceled watch: %v", err)
			}
		default:
			t.Error("watch still waiting after cancellation")
		}
		if len(known) != 0 {
			t.Error("send receipt overtook a queued state change")
		}
		stop()
		<-time.After(nodeStoreWait)
		synctest.Wait()
		if d.ctx.Err() == nil || !undrained {
			t.Errorf("shutdown did not report and stop within %v", nodeStoreWait)
		}
		select {
		case err := <-known:
			if err != nil {
				t.Errorf("lost known send receipt: %v", err)
			}
		default:
			t.Error("known send still waiting after shutdown budget")
		}
		store.mu.Lock()
		defer store.mu.Unlock()
		if slices.ContainsFunc(store.attempts, func(id string) bool { return id != "0" }) {
			t.Errorf("writes passed the failed head: %v", store.attempts)
		}
	})
}

func TestPullSnapshotAppliedBeforeFollowingTurn(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		d := newTestDevices(t)
		m := newMachine(d, MachineConfig{ID: "box", Name: "Box", Kind: "ssh"})
		d.addEntry(m)
		client, server := net.Pipe()
		defer server.Close()
		peer := rpc.New("node", server)
		peer.OnRequest = func(_ context.Context, method string, _ json.RawMessage) (any, error) {
			switch method {
			case "sessions.list":
				row := proto.Session{SessionID: "agent", Status: proto.StatusDone}
				end := proto.TerminalTurn{TurnBoundary: proto.TurnBoundary{SessionID: "agent", Turn: 1}, NativeID: "first", Cursor: 1, At: time.Now()}
				row.SetTurnReceipts(&proto.TurnReceipts{Cursor: 1, Foreground: 1, Pending: []proto.TerminalTurn{end}})
				return map[string]any{"sessions": []proto.Session{row}}, nil
			case "session.items":
				return map[string]any{"items": []proto.Item{{ID: "a", Seq: 1, Role: "user", Kind: proto.KindText, Text: "Question"}}}, nil
			}
			return proto.NodeInfo{}, nil
		}
		peer.OnResultWritten = func(method string, _ any) {
			if method == "sessions.list" {
				if err := peer.Notify(proto.EventTurnStarted, proto.TurnBoundary{SessionID: "agent", Turn: 2}); err != nil {
					t.Error(err)
				}
			}
		}
		go peer.Serve(t.Context(), server)
		m.dialNode = func(context.Context) (net.Conn, error) { return client, nil }
		var events []string
		var mu sync.Mutex
		entered, release := make(chan struct{}), make(chan struct{})
		d.opts.Event = func(_, event string, _ json.RawMessage) bool {
			if event == "sessions.changed" {
				rows := m.sessionList()
				if len(rows) != 1 || rows[0].TurnReceipts() == nil || rows[0].TurnReceipts().Foreground != 1 {
					t.Error("missing first turn receipt")
				}
				close(entered)
				<-release
			}
			mu.Lock()
			events = append(events, event)
			mu.Unlock()
			return false
		}
		runMachine(t, m)
		<-entered
		read := make(chan error, 1)
		go func() {
			var page struct{ Items []proto.Item }
			err := m.call(t.Context(), "session.items", map[string]string{"session_id": "agent"}, &page)
			if err == nil && (len(page.Items) != 1 || page.Items[0].ID != "a") {
				err = errors.New("wrong page")
			}
			read <- err
		}()
		synctest.Wait()
		select {
		case err := <-read:
			if err != nil {
				t.Error(err)
			}
		default:
			t.Error("independent history waited on snapshot application")
		}
		if len(events) != 0 {
			t.Errorf("overtook applying the pulled list: %v", events)
		}
		close(release)
		synctest.Wait()
		if !slices.Equal(events, []string{"sessions.changed", proto.EventTurnStarted}) {
			t.Errorf("observed %v", events)
		}
	})
}
