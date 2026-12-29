package hub

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// sentStore keeps sent_messages like the table does.
type sentStore struct {
	*memStore
	mu   sync.Mutex
	rows map[string]string
}

func newSentStore() *sentStore { return &sentStore{memStore: newMemStore(), rows: map[string]string{}} }

func (s *sentStore) ClaimSend(_ context.Context, id, _, _ string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st, ok := s.rows[id]; ok {
		return st, nil
	}
	s.rows[id] = sendSending
	return "", nil
}

func (s *sentStore) SettleSend(_ context.Context, id, state string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if state == "" {
		delete(s.rows, id)
	} else {
		s.rows[id] = state
	}
	return nil
}

// pipeNode connects machine id to an in-process node answering session.send with send; it returns the hub's side of
// the connection, which the test may close like a dropped ssh link.
func pipeNode(t *testing.T, h *Hub, id string, send func(ctx context.Context) error) *rpc.Peer {
	t.Helper()
	m := h.byID[id]
	if m == nil {
		m = newMachine(h, MachineConfig{ID: id, Name: id})
		h.byID[id] = m
		h.machines = append(h.machines, m)
	}
	hubIn, nodeOut := io.Pipe()
	nodeIn, hubOut := io.Pipe()
	hubPeer, nodePeer := rpc.New("h", hubOut), rpc.New("n", nodeOut)
	nodePeer.OnRequest = func(ctx context.Context, method string, _ json.RawMessage) (any, error) {
		if method != "session.send" {
			return map[string]any{}, nil
		}
		return map[string]any{"ok": true}, send(ctx)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		hubIn.Close()
		nodeIn.Close()
	})
	go func() { _ = hubPeer.Serve(ctx, hubIn) }()
	go func() { _ = nodePeer.Serve(ctx, nodeIn) }()
	m.mu.Lock()
	m.peer, m.online = hubPeer, true
	m.mu.Unlock()
	return hubPeer
}

const sendPath = "/api/v1/sessions/box/s1/messages"

// A retry with the same client_msg_id — the app resends what got no answer — is not typed again, also when it comes
// while the first is still being typed.
func TestSendRetryIsNotTypedTwice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newTestHub(t)
		h.store = newSentStore()
		release := make(chan struct{})
		var typed atomic.Int32
		pipeNode(t, h, "box", func(context.Context) error {
			typed.Add(1)
			<-release
			return nil
		})
		mux := h.routes()
		body := `{"text":"你好","client_msg_id":"m1"}`
		var wg sync.WaitGroup
		for range 3 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if code, out := call(t, mux, "POST", sendPath, h.cfg.Token, body); code != 200 {
					t.Errorf("%d %v", code, out)
				}
			}()
		}
		synctest.Wait()
		if typed.Load() != 1 {
			t.Errorf("in flight: typed %d times", typed.Load())
		}
		close(release)
		wg.Wait()
		if code, _ := call(t, mux, "POST", sendPath, h.cfg.Token, body); code != 200 || typed.Load() != 1 {
			t.Fatalf("typed %d times (last %d)", typed.Load(), code)
		}
		call(t, mux, "POST", sendPath, h.cfg.Token, `{"text":"你好","client_msg_id":"m2"}`)
		if typed.Load() != 2 {
			t.Fatal("a new id is a new message")
		}
	})
}

// The connection to the node broke while the message was being typed (2026-10-31: a reconnect during a send — the
// message arrived, the app was told "rpc: connection closed" and offered a resend). The answer says it may have
// arrived; the app's retry is not typed by the new node, nor after a hub restart.
func TestSendCutOffIsUnknownAndNotRetyped(t *testing.T) {
	store := newSentStore()
	h := newTestHub(t)
	h.store = store
	var typed atomic.Int32
	started, dropped := make(chan struct{}), make(chan struct{})
	hubSide := pipeNode(t, h, "box", func(context.Context) error {
		typed.Add(1)
		close(started)
		<-dropped
		return nil
	})
	go func() {
		<-started
		hubSide.Close(io.ErrUnexpectedEOF)
	}()
	mux := h.routes()
	body := `{"text":"部署一下","client_msg_id":"m1"}`
	code, out := call(t, mux, "POST", sendPath, h.cfg.Token, body)
	close(dropped) // a queued reply wins over Close, so the node answers only after the caller saw the cut
	if code != 502 || out["delivered"] != "unknown" {
		t.Fatalf("cut off: %d %v", code, out)
	}
	pipeNode(t, h, "box", func(context.Context) error { typed.Add(1); return nil }) // the node reconnected
	if code, out := call(t, mux, "POST", sendPath, h.cfg.Token, body); out["delivered"] != "unknown" || typed.Load() != 1 {
		t.Fatalf("retry after reconnect: %d %v, typed %d", code, out, typed.Load())
	}
	h2 := newTestHub(t) // the hub restarted
	h2.store = store
	pipeNode(t, h2, "box", func(context.Context) error { typed.Add(1); return nil })
	if code, out := call(t, h2.routes(), "POST", sendPath, h2.cfg.Token, body); out["delivered"] != "unknown" || typed.Load() != 1 {
		t.Fatalf("retry after hub restart: %d %v, typed %d", code, out, typed.Load())
	}
}

// Delivered before the hub restarted: the retry is acknowledged. Refused (nothing typed): the retry sends.
func TestSendRetryAfterRestartAndRefusal(t *testing.T) {
	store := newSentStore()
	h := newTestHub(t)
	h.store = store
	var typed atomic.Int32
	pipeNode(t, h, "box", func(context.Context) error { typed.Add(1); return nil })
	body := `{"text":"好","client_msg_id":"m1"}`
	call(t, h.routes(), "POST", sendPath, h.cfg.Token, body)
	h2 := newTestHub(t)
	h2.store = store
	pipeNode(t, h2, "box", func(context.Context) error { typed.Add(1); return nil })
	if code, _ := call(t, h2.routes(), "POST", sendPath, h2.cfg.Token, body); code != 200 || typed.Load() != 1 {
		t.Fatalf("delivered then retried after a restart: %d, typed %d", code, typed.Load())
	}

	refuse := true
	pipeNode(t, h2, "box", func(context.Context) error {
		if refuse {
			refuse = false
			return &rpc.Error{Code: "input_draft", Message: "draft", Data: json.RawMessage(`{"delivered":"none","draft":"x"}`)}
		}
		typed.Add(1)
		return nil
	})
	body = `{"text":"再来","client_msg_id":"m2"}`
	if code, out := call(t, h2.routes(), "POST", sendPath, h2.cfg.Token, body); code != 409 || out["code"] != "input_draft" {
		t.Fatalf("refusal: %d %v", code, out)
	}
	if code, _ := call(t, h2.routes(), "POST", sendPath, h2.cfg.Token, body); code != 200 || typed.Load() != 2 {
		t.Fatalf("retry of a refused send: %d, typed %d", code, typed.Load())
	}
}

// A once-only send that its computer could not confirm (here by the code alone, as an older node says it) goes to the
// computer once. The next try is refused with the code its sender goes by, over the wire: a watch whose wake may have
// arrived is let go, not tried for a week.
func TestAnUnconfirmedOnceOnlySendIsRefusedByItsCode(t *testing.T) {
	h := newTestHub(t)
	h.store = newSentStore()
	asked := 0
	pipeNode(t, h, "box", func(context.Context) error {
		asked++
		return &rpc.Error{Code: assistantwire.CodeDeliveryUnknown}
	})
	hubSide, managerSide := net.Pipe()
	t.Cleanup(func() { _ = hubSide.Close(); _ = managerSide.Close() })
	link, manager := rpc.New("h", hubSide), rpc.New("m", managerSide)
	link.OnRequest = func(ctx context.Context, _ string, params json.RawMessage) (any, error) {
		var p assistantwire.DeviceCall
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		out, _, err := h.channelsDeviceCall(ctx, h.byID["box"], p)
		return out, busCodedError(err)
	}
	go func() { _ = link.Serve(t.Context(), hubSide) }()
	go func() { _ = manager.Serve(t.Context(), managerSide) }()
	for _, want := range []string{assistantwire.CodeDeliveryUnknown, assistantwire.CodeSendInDoubt, assistantwire.CodeSendInDoubt} {
		err := manager.Call(t.Context(), assistantwire.MethodDevice, assistantwire.DeviceCall{Device: "box", Method: assistantwire.DeviceSessionSendOnce,
			Params: json.RawMessage(`{"session_id":"worker","text":"The watch ended","client_msg_id":"watch_1"}`)}, nil)
		var re *rpc.Error
		if !errors.As(err, &re) || re.Code != want {
			t.Fatalf("got %v, want code %s", err, want)
		}
	}
	if asked != 1 {
		t.Fatalf("the computer got the message %d times, want once", asked)
	}
}

func TestDeliveryReportReadsOnlyTheEnvelope(t *testing.T) {
	for _, tc := range []struct {
		data     string
		reported bool
	}{
		{`{"\u0064elivered":"unk\u006eown"}`, true},
		{`{"note":"delivered","details":{"delivered":"unknown"}}`, false},
		{`{"delivered":"unknown"} {}`, false},
	} {
		outcome, reported := classifySend(&rpc.Error{Data: json.RawMessage(tc.data)})
		if reported != tc.reported || (outcome == sendUnknown) != tc.reported {
			t.Errorf("%s: %q, reported %t", tc.data, outcome, reported)
		}
	}
}
