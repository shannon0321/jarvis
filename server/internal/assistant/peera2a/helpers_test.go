package peera2a

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) After(time.Duration) <-chan time.Time { return make(chan time.Time) }

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type sealer struct{}

func (sealer) Seal(p string) (string, error) { return "sealed:" + p, nil }
func (sealer) Open(s string) (string, error) {
	p, ok := strings.CutPrefix(s, "sealed:")
	if !ok {
		return "", errors.New("not sealed here")
	}
	return p, nil
}

// delivery is one thing the fake router or inbox was told.
type delivery struct{ Kind, To, Text, Once string }

type fakeRouter struct {
	mu        sync.Mutex
	got       []delivery
	decisions map[string]string // decision id → its to-do
	failSend  bool
}

func (r *fakeRouter) add(d delivery) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, d)
}

func (r *fakeRouter) WakeTodo(_ context.Context, id, text, once string) (string, error) {
	r.add(delivery{"wake", id, text, once})
	return "worker", nil
}

func (r *fakeRouter) NoteTodo(_ context.Context, id, line string) error {
	r.add(delivery{"note", id, line, ""})
	return nil
}

func (r *fakeRouter) DecisionEvidence(_ context.Context, id, note string) (string, error) {
	r.add(delivery{"evidence", id, note, ""})
	return r.decisions[id], nil
}

func (r *fakeRouter) SendConversation(_ context.Context, machine, session, text, once string) error {
	r.mu.Lock()
	fail := r.failSend
	r.mu.Unlock()
	if fail {
		return errors.New("the conversation is away")
	}
	to := "main"
	if session != "" {
		to = machine + "/" + session
	}
	r.add(delivery{"send", to, text, once})
	return nil
}

func (r *fakeRouter) deliveries() []delivery {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]delivery(nil), r.got...)
}

type fakeInbox struct {
	mu    sync.Mutex
	links []string
}

func (i *fakeInbox) LinkA2A(_ context.Context, item, task, state, summary, by string) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.links = append(i.links, fmt.Sprintf("%s %s %s %q %s", item, task, state, summary, by))
	return nil
}

// peerServer is a peer: it records each request and answers with the next of its answers (the last repeats).
type peerServer struct {
	*httptest.Server
	mu       sync.Mutex
	requests []recorded
	answers  []answerSpec
}

type recorded struct {
	Auth string
	Env  Envelope
}

type answerSpec struct {
	status int
	body   string
}

func newPeerServer(t *testing.T, answers ...answerSpec) *peerServer {
	t.Helper()
	p := &peerServer{answers: answers}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var env Envelope
		_ = json.Unmarshal(raw, &env)
		p.mu.Lock()
		p.requests = append(p.requests, recorded{r.Header.Get("Authorization"), env})
		a := p.answers[min(len(p.requests), len(p.answers))-1]
		p.mu.Unlock()
		w.WriteHeader(a.status)
		_, _ = w.Write([]byte(strings.ReplaceAll(a.body, "{task}", env.TaskID)))
	}))
	t.Cleanup(p.Close)
	return p
}

func (p *peerServer) seen() []recorded {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]recorded(nil), p.requests...)
}

type fixture struct {
	d      *Domain
	st     *managerstore.Store
	clock  *fakeClock
	router *fakeRouter
	inbox  *fakeInbox
	ids    int
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := managerstore.Open(context.Background(), dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	f := &fixture{st: st, clock: &fakeClock{now: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)},
		router: &fakeRouter{decisions: map[string]string{}}, inbox: &fakeInbox{}}
	var mu sync.Mutex
	f.d = New(Dependencies{Store: func() Store { return st }, Router: func() Router { return f.router }, Inbox: f.inbox,
		Sealer: func() Sealer { return sealer{} }, HubBase: func(context.Context) string { return "https://hub.example.com/" },
		Clock: f.clock, Random: func(int) string {
			mu.Lock()
			defer mu.Unlock()
			f.ids++
			return fmt.Sprintf("%012d", f.ids)
		}})
	return f
}

func (f *fixture) peer(t *testing.T, id, endpoint string, mod func(*PeerRequest)) Peer {
	t.Helper()
	token, name := "peer-secret-token", "Helper "+id
	req := PeerRequest{ID: id, Name: &name, EndpointURL: &endpoint, AuthToken: &token, Capabilities: &[]string{"send_message", "remind_review"}}
	if mod != nil {
		mod(&req)
	}
	p, err := f.d.CreatePeer(context.Background(), req)
	if err != nil {
		t.Fatalf("create peer %s: %v", id, err)
	}
	return p
}

func (f *fixture) delegate(t *testing.T, o Origin, req DelegateRequest) Delegation {
	t.Helper()
	res, err := f.d.Delegate(context.Background(), o, req)
	if err != nil {
		t.Fatalf("delegate: %v", err)
	}
	return res
}

var worker = Origin{Kind: OriginAgent, MachineID: "box", SessionID: "s1", TodoID: "todo_1"}
