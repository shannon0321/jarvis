package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/inbox"

	"github.com/coder/websocket"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/bus"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// needsYouTold are the counts the inbox told the hub (inbox.needs_you), in order.
func needsYouTold(t *testing.T, f *fakeHub) []int {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []int
	for _, e := range f.told {
		if e.event != assistantwire.EventInboxNeedsYou {
			continue
		}
		var p assistantwire.InboxNeedsYou
		if err := json.Unmarshal(e.params, &p); err != nil {
			t.Fatalf("%s: %v", e.params, err)
		}
		out = append(out, p.Count)
	}
	return out
}

// waitNeedsYou waits until the inbox told the hub want counts (it tells on its own goroutine), and returns them.
func waitNeedsYou(t *testing.T, f *fakeHub, want int) []int {
	t.Helper()
	var got []int
	waitFor(t, "the inbox count to reach the hub", func() bool {
		got = needsYouTold(t, f)
		return len(got) >= want
	})
	return got
}

// setHub swaps the transport and the history domain in relay tests. What the setup left running in the background still reads
// them: the list on its way to the apps (todosPushSoon) and the marks on theirs to a node (syncTodoTokens). The swap waits
// until neither runs, which their own locks say.
func setHub(s *Service, h Hub) {
	busy := func() bool {
		s.tpush.mu.Lock()
		pushing := s.tpush.sending > 0 && s.tpush.after == nil
		s.tpush.mu.Unlock()
		s.todos.tokensMu.Lock()
		defer s.todos.tokensMu.Unlock()
		for _, ts := range s.todos.tokens {
			ts.mu.Lock()
			pushing = pushing || ts.sending
			ts.mu.Unlock()
		}
		return pushing
	}
	for until := time.Now().Add(5 * time.Second); busy() && time.Now().Before(until); {
		time.Sleep(time.Millisecond) // sleep-ok: waits for the settle timer
	}
	s.hub = h
	s.transcriptHistory = s.newHistoryDomain(h, s.physicalDevices())
}

// The hub is told how many open items are in "Needs you" (the roster's inbox_needs_you): the items the apps list
// under that section, the connectors' and the ones not triaged yet among them, and none of the others. It is told
// when what is stored is first read, after every change, and again when asked (a handshake); never before the read.
func TestInboxNeedsYouToldToTheHub(t *testing.T) {
	f := newFakeHub().withMachine()
	f.inbox = newFakeInbox()
	st := newInboxMemStore()
	s := New(Options{Hub: f, Store: func() Store { return st }, Logf: testLogf(t)})
	if got := needsYouTold(t, f); len(got) != 0 {
		t.Fatalf("told %v before what is stored was read", got)
	}
	s.inbox.TellNeedsYou()
	if got := needsYouTold(t, f); len(got) != 0 {
		t.Fatalf("told %v before what is stored was read", got)
	}

	done := time.Now()
	item := func(id string, change func(*inbox.InboxItem)) *inbox.InboxItem {
		it := mailItem(id, "shop@example.com", "Shop")
		change(it)
		return it
	}
	items := []*inbox.InboxItem{
		item("untriaged", func(*inbox.InboxItem) {}),                                                                               // counts: not triaged yet is "Needs you"
		item("action", func(it *inbox.InboxItem) { it.Tier = inbox.TierAction }),                                                   // counts
		item("connector", func(it *inbox.InboxItem) { it.Source, it.Mail, it.Connector = "github", nil, &inbox.InboxConnector{} }), // counts
		item("fyi", func(it *inbox.InboxItem) { it.Tier = inbox.TierFYI }),
		item("noise", func(it *inbox.InboxItem) { it.Tier = inbox.TierNoise }),
		item("done", func(it *inbox.InboxItem) { it.Tier, it.DoneAt = inbox.TierAction, &done }),
	}
	want := 0
	for _, it := range items {
		if err := st.PutInboxItem(t.Context(), it.ID, rawJSON(it), it.UpdatedAt, it.DoneAt); err != nil {
			t.Fatal(err)
		}
		if listed := it.Listed(); listed.Status == inbox.StatusAction {
			want++ // what the apps count: open items the list puts under "Needs you"
		}
	}
	if want != 3 {
		t.Fatalf("the list has %d items under Needs you, want 3", want)
	}
	if err := s.inbox.Ready(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := waitNeedsYou(t, f, 1); !slices.Equal(got, []int{want}) {
		t.Fatalf("initial read: told %v, want [%d]", got, want)
	}

	if _, err := s.inbox.SetDone(context.Background(), "action", true, false); err != nil {
		t.Fatal(err)
	}
	if got := waitNeedsYou(t, f, 2); got[len(got)-1] != want-1 {
		t.Fatalf("after one was done: told %v, want %d last", got, want-1)
	}
	before := len(needsYouTold(t, f))
	s.inbox.TellNeedsYou() // a handshake: the same number again, for the hub's new connection
	if got := waitNeedsYou(t, f, before+1); len(got) != before+1 || got[len(got)-1] != want-1 {
		t.Fatalf("told again: %v", got)
	}
}

type blockedInboxBadgeHub struct {
	*fakeHub
	started, release chan struct{}
	once             sync.Once
}

func (h *blockedInboxBadgeHub) Tell(event string, params any) error {
	if event == assistantwire.EventInboxNeedsYou {
		h.once.Do(func() {
			close(h.started)
			<-h.release
		})
	}
	return h.fakeHub.Tell(event, params)
}

// Telling never waits for the hub. Concurrent changes coalesce while the first count is in flight.
func TestInboxNeedsYouDoesNotWaitForTheHub(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &blockedInboxBadgeHub{fakeHub: newFakeHub().withMachine(), started: make(chan struct{}), release: make(chan struct{})}
		st := newInboxMemStore()
		s := New(Options{Hub: f, Store: func() Store { return st }, Logf: testLogf(t)})
		if err := s.inbox.Ready(t.Context()); err != nil {
			t.Fatal(err)
		}
		<-f.started
		done := make(chan struct{})
		errs := make(chan error, 5)
		go func() {
			defer close(done)
			for i := range 5 {
				it := mailItem("m"+string(rune('0'+i)), "shop@example.com", "Shop")
				if err := s.inbox.PublishExternal(t.Context(), rawJSON(it)); err != nil {
					errs <- err
				}
			}
		}()
		synctest.Wait()
		select {
		case <-done:
		default:
			close(f.release)
			t.Fatal("publishing waited for the badge")
		}
		close(f.release)
		close(errs)
		for err := range errs {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := needsYouTold(t, f.fakeHub); !slices.Equal(got, []int{0, 5}) {
			t.Fatalf("ordered coalesced counts = %v, want [0 5]", got)
		}
	})
}

// Every connection is told the count once it is up (the hub keeps it of the connection only): the first, which reads
// what is stored, and one after the hub dropped the first, though the inbox did not change meanwhile.
func TestInboxNeedsYouToldAtEachHandshake(t *testing.T) {
	counts := make(chan int, 16)
	conns := make(chan *websocket.Conn, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		conns <- ws
		conn := bus.NewConn(r.Context(), ws)
		p := rpc.New("h", conn)
		p.OnRequest = func(_ context.Context, method string, _ json.RawMessage) (any, error) {
			switch method {
			case assistantwire.MethodHello, assistantwire.MethodSnapshot:
				return map[string]any{}, nil
			}
			return nil, &rpc.Error{Code: "not_found", Message: method}
		}
		p.OnEvent = func(event string, params json.RawMessage) {
			var c assistantwire.InboxNeedsYou
			if event == assistantwire.EventInboxNeedsYou && json.Unmarshal(params, &c) == nil {
				counts <- c.Count
			}
		}
		_ = p.Serve(r.Context(), conn)
	}))
	defer srv.Close()

	b := NewBusHub(BusOptions{Hub: srv.URL, Token: "jb_x", Logf: testLogf(t)})
	b.client.Backoff = 10 * time.Millisecond
	st := newInboxMemStore()
	raw, _ := json.Marshal(mailItem("m1", "shop@example.com", "Shop"))
	if err := st.PutInboxItem(context.Background(), "m1", raw, time.Now(), nil); err != nil {
		t.Fatal(err)
	}
	svc := New(Options{Hub: b, Store: func() Store { return st }, Logf: testLogf(t)})
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- b.Serve(ctx, svc) }()
	defer func() {
		cancel()
		<-served
	}()
	told := func(what string) {
		t.Helper()
		select {
		case n := <-counts:
			if n != 1 {
				t.Fatalf("%s: told %d, want the one stored item", what, n)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: no count reached the hub", what)
		}
	}
	told("the first connection")
	first := <-conns
	for len(counts) > 0 { // the same count again from the first read is the first connection's too
		<-counts
	}
	_ = first.Close(websocket.StatusGoingAway, "restart")
	select {
	case <-conns:
	case <-time.After(10 * time.Second):
		t.Fatal("the manager did not connect again")
	}
	told("the connection after a drop")
}
