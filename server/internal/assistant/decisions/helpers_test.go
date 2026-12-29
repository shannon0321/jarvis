package decisions

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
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

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// sent is one message the domain put into a conversation.
type sent struct {
	To    string // "main", or machine/session
	Text  string
	Once  string
	Owner bool
}

func (s sent) isDecision(state string) bool {
	in := prompts.DecisionDelivery(proto.Item{Role: "user", Kind: proto.KindText, Text: s.Text, ClientMsgID: "opaque-delivery"})
	return in != nil && in.State == state
}

type fakeHost struct {
	details  []proto.ResumedDecision
	shown    map[string][]proto.ResumedDecision // the details of the last message, by where it went
	kept     []kept
	mu       sync.Mutex
	todos    map[string]TodoRoute
	refs     map[string][]string
	sent     []sent
	notes    map[string][]string
	failMain bool
}

// kept is one record of what the owner answered in one go, and how many messages had gone out by then.
type kept struct {
	answers []proto.ResumedDecision
	after   int
}

func (h *fakeHost) KeepAnswers(_ context.Context, answers []proto.ResumedDecision) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.kept = append(h.kept, kept{answers, len(h.sent)})
}

func (h *fakeHost) NoteTodo(_ context.Context, id, line string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.notes == nil {
		h.notes = map[string][]string{}
	}
	h.notes[id] = append(h.notes[id], line)
	return nil
}

func (h *fakeHost) TodoRoute(_ context.Context, id string) (TodoRoute, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.todos[id], nil
}

func (h *fakeHost) RefTodos(_ context.Context, ref string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.refs[ref]
}

func (h *fakeHost) SendResume(ctx context.Context, s *Session, text, id string, owner bool, details []proto.ResumedDecision) error {
	to := "main"
	if s != nil {
		to = s.Machine + "/" + s.ID
	}
	h.mu.Lock()
	if h.shown == nil {
		h.shown = map[string][]proto.ResumedDecision{}
	}
	h.details, h.shown[to] = details, details
	h.mu.Unlock()
	if s == nil {
		return h.SendMain(ctx, text, id, owner)
	}
	return h.SendAgent(ctx, *s, text, id)
}

func (h *fakeHost) SendAgent(_ context.Context, s Session, text, once string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sent = append(h.sent, sent{To: s.Machine + "/" + s.ID, Text: text, Once: once})
	return nil
}

func (h *fakeHost) SendMain(_ context.Context, text, once string, owner bool) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.failMain {
		return errors.New("main is unavailable")
	}
	h.sent = append(h.sent, sent{To: "main", Text: text, Once: once, Owner: owner})
	return nil
}

func (h *fakeHost) messages() []sent {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]sent(nil), h.sent...)
}

func (h *fakeHost) setTodo(id string, r TodoRoute) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.todos[id] = r
}

// countingStore counts the write transactions, so a test can show that a refresh wrote nothing.
type countingStore struct {
	*managerstore.Store
	mu  sync.Mutex
	txs int
}

func (s *countingStore) DecisionTransaction(ctx context.Context, fn func(*managerstore.DecisionTx) error) error {
	s.mu.Lock()
	s.txs++
	s.mu.Unlock()
	return s.Store.DecisionTransaction(ctx, fn)
}

func (s *countingStore) writes() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.txs
}

type fixture struct {
	d       *Domain
	host    *fakeHost
	clock   *fakeClock
	store   *countingStore
	mu      sync.Mutex
	changes int
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	st, err := managerstore.Open(ctx, dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	f := &fixture{host: &fakeHost{todos: map[string]TodoRoute{}, refs: map[string][]string{}},
		clock: &fakeClock{now: time.Date(2026, 12, 10, 4, 0, 0, 0, time.UTC)}, store: &countingStore{Store: st}}
	f.d = New(Dependencies{Store: func() Store { return f.store }, Host: f.host, Clock: f.clock,
		Changed: func(context.Context) { f.mu.Lock(); f.changes++; f.mu.Unlock() }})
	return f
}

func (f *fixture) changed() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.changes
}

func approvalCard(title string) Card {
	return Card{SourceLabel: "Release", RiskLevel: "medium", Title: title, Summary: "v2.1, no schema change",
		Facts:     []Fact{{K: "Requester", V: "alice"}, {K: "Stage", V: "owner sign-off"}},
		DeepLink:  "https://example.com/releases/88921",
		Recommend: "approve",
		Actions: []Action{
			{ID: "approve", Label: "Approve", Style: "primary", OnPick: PickRelayMain, Confirm: true},
			{ID: "reject", Label: "Reject", Style: "danger", OnPick: PickRelayMain, Confirm: true},
			{ID: "later", Label: "Later", Style: "quiet", OnPick: PickSnooze, SnoozeSeconds: 7200},
			{ID: "ignore", Label: "Ignore", Style: "quiet", OnPick: PickDismiss},
		}}
}

func (f *fixture) raise(t *testing.T, key, hash string, mod func(*UpsertRequest)) Decision {
	t.Helper()
	in := UpsertRequest{StateHash: hash, Card: approvalCard("Release " + key)}
	if mod != nil {
		mod(&in)
	}
	res, err := f.d.Upsert(context.Background(), "release-radar", key, in)
	if err != nil {
		t.Fatalf("upsert %s: %v", key, err)
	}
	return res.Decision
}

func (f *fixture) pick(t *testing.T, d Decision, action string) Decision {
	t.Helper()
	out, err := f.d.Resolve(context.Background(), ResolveRequest{ID: d.ID, ActionID: action, ExpectedStateHash: d.StateHash})
	if err != nil {
		t.Fatalf("resolve %s with %s: %v", d.ID, action, err)
	}
	return out
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("..", "testdata", "prompts", name+".golden")
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatalf("%s\ngot: %q\nwant: %q", name, got, want)
	}
}
