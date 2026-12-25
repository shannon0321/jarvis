package extmgr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/ai"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/connector/github"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// The hub's half of the inbox (inbox*.go): reading the sources into a round, handing it to the manager, answering what
// the manager asks of the sources, relaying the routes. The inbox itself (items, triage, events, mutes…) is the
// manager's and tested there (internal/assistant's inbox*_test.go).

// inboxConnector is a connector with an inbox, on made-up data.
type inboxConnector struct {
	mu      sync.Mutex
	things  []connector.InboxThing
	replies []connector.InboxReply
	collect atomic.Int32
	failing error
}

func (*inboxConnector) ID() string   { return "example" }
func (*inboxConnector) Name() string { return "Example" }
func (*inboxConnector) Manifest() connector.Manifest {
	return connector.Manifest{Capabilities: []connector.Capability{connector.CapInbox}, Kinds: []string{"review_requested"}}
}
func (c *inboxConnector) Collect(context.Context) ([]connector.InboxThing, error) {
	c.collect.Add(1)
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.things), c.failing
}
func (c *inboxConnector) Reply(_ context.Context, r connector.InboxReply) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.replies = append(c.replies, r)
	return nil
}

func thing(last string, at time.Time) connector.InboxThing {
	return connector.InboxThing{Thread: "example-org/example-repo#12", Kind: "review_requested", Label: "请你 review",
		Title: "Add the example", Sender: "bob", Preview: "请看一下", Context: "上下文", At: at, Last: last,
		URL: "https://github.com/example-org/example-repo/pull/12", ReplyTo: "评论到 example-org/example-repo#12", CanReply: true,
		Tier: connector.TierAction}
}

// groupingConnector relates batches and writes events (group, meta) and settles threads; it records what it was
// asked.
type groupingConnector struct {
	inboxConnector
	tools     []connector.GroupToolCall
	appends   []connector.GroupAppend
	fallbacks []connector.GroupFallback
}

func (*groupingConnector) ID() string { return "examplechat" }
func (*groupingConnector) Manifest() connector.Manifest {
	return connector.Manifest{Capabilities: []connector.Capability{connector.CapInbox, connector.CapGroup, connector.CapMeta, connector.CapSettle},
		Kinds: []string{"group"}, MetaDescription: "  示例 meta 说明  "}
}
func (g *groupingConnector) GroupTool(_ context.Context, c connector.GroupToolCall) (json.RawMessage, error) {
	g.tools = append(g.tools, c)
	if c.Name == connector.GroupSearch {
		return nil, &rpc.Error{Code: "unknown_method", Message: "no search"}
	}
	return json.RawMessage(`{"messages":[{"id":"m1","text":"示例","avatar":"avatar:1"}]}`), nil
}
func (g *groupingConnector) GroupFallback(_ context.Context, f connector.GroupFallback) (connector.GroupFallbackResult, error) {
	g.fallbacks = append(g.fallbacks, f)
	return connector.GroupFallbackResult{New: []connector.GroupNew{{Key: "k", Messages: []string{"m1"}, RuleTier: connector.TierFYI}}}, nil
}
func (g *groupingConnector) GroupAppend(_ context.Context, a connector.GroupAppend) (connector.InboxThing, error) {
	g.appends = append(g.appends, a)
	return connector.InboxThing{ID: "examplechat:e1", Thread: a.Thread, Last: "m1"}, nil
}
func (*groupingConnector) Settle(_ context.Context, threads []string) map[string]string {
	out := map[string]string{}
	for _, t := range threads {
		if strings.HasPrefix(t, "old:") {
			out[t] = "示例：按新规则合并"
		}
	}
	return out
}

// fakeManager is the manager on the bus for the hub's tests: it answers the inbox's calls from what it keeps and
// records what it was asked.
type fakeManager struct {
	mu        sync.Mutex
	http      func(ctx context.Context, r assistantwire.HTTPRequest) (any, error) // http.request, when set
	rounds    []assistantwire.InboxRound
	items     map[string]json.RawMessage
	forgotten []string
	repos     map[string][]string
	asked     []string
}

// connectFakeManager gives h the fake as its assistant (in the manager's process now: Options.Assistant), as if it
// just connected: the inbox owes it a full round (inboxManagerConnected). The link drops it again.
func connectFakeManager(t *testing.T, h *Manager) *fakeManager {
	t.Helper()
	m := &fakeManager{items: map[string]json.RawMessage{}, repos: map[string][]string{}}
	h.opts.Assistant = func(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
		out, err := m.handle(ctx, method, params)
		if err != nil {
			return nil, err
		}
		return json.Marshal(out)
	}
	go h.inboxManagerConnected()
	return m
}

func (m *fakeManager) handle(ctx context.Context, method string, params json.RawMessage) (any, error) {
	m.mu.Lock()
	if serve := m.http; method == assistantwire.MethodHTTP && serve != nil {
		m.mu.Unlock()
		var r assistantwire.HTTPRequest
		if err := json.Unmarshal(params, &r); err != nil {
			return nil, err
		}
		return serve(ctx, r)
	}
	defer m.mu.Unlock()
	m.asked = append(m.asked, method)
	switch method {
	case assistantwire.MethodTools:
		return map[string]any{"tools": []any{}}, nil
	case assistantwire.MethodInboxCollected:
		var r assistantwire.InboxRound
		if err := json.Unmarshal(params, &r); err != nil {
			return nil, err
		}
		m.rounds = append(m.rounds, r)
		return map[string]any{}, nil
	case assistantwire.MethodInboxItem:
		var a struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(params, &a)
		raw, ok := m.items[a.ID]
		return assistantwire.InboxItemResult{Item: raw, OK: ok}, nil
	case assistantwire.MethodInboxForget:
		var a struct {
			Source string `json:"source"`
		}
		_ = json.Unmarshal(params, &a)
		m.forgotten = append(m.forgotten, a.Source)
		return map[string]any{"deleted": 1}, nil
	case assistantwire.MethodInboxRepoMutes:
		var a assistantwire.InboxRepoMutes
		_ = json.Unmarshal(params, &a)
		if a.Set {
			if slices.ContainsFunc(a.Repos, func(r string) bool { return !strings.Contains(r, "/") }) {
				return nil, errors.New("not owner/name")
			}
			if a.Add {
				m.repos[a.Source] = append(m.repos[a.Source], a.Repos...)
			} else {
				m.repos[a.Source] = a.Repos
			}
		}
		return map[string]any{"repos": m.repos[a.Source]}, nil
	}
	return map[string]any{}, nil
}

func (m *fakeManager) lastRound(t *testing.T) assistantwire.InboxRound {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.rounds) == 0 {
		t.Fatal("no round reached the manager")
	}
	return m.rounds[len(m.rounds)-1]
}

func sourceIn(r assistantwire.InboxRound, id string) (assistantwire.InboxSource, bool) {
	for _, s := range r.Sources {
		if s.ID == id {
			return s, true
		}
	}
	return assistantwire.InboxSource{}, false
}

// A round reads every connector with an inbox the way the manager needs it: its things (vetted: an unknown tier
// dropped, rules trimmed and cut), what it can do (group, meta, settle) and how a plugin describes its kinds; one
// switched off for the inbox or not signed in is read with nothing; one that failed is left out. The round goes to the
// manager, which answers before the next one.
func TestInboxRoundReadsTheSources(t *testing.T) {
	h := newTestManager(t)
	h.connectors = connector.NewRegistry(nil)
	h.registerConnectors()
	plain := &inboxConnector{}
	odd := thing("a", time.Now())
	odd.Tier, odd.Rules = "urgent", "  "+strings.Repeat("规", thingRulesMost+10)+"  "
	plain.things = []connector.InboxThing{odd}
	g := &groupingConnector{}
	g.things = []connector.InboxThing{{Thread: "chat:C1", Kind: "group", Last: "m1", Group: &connector.ThingGroup{Batch: "b1", New: []string{"m1"}}}}
	for _, c := range []connector.Connector{plain, g} {
		if err := h.addConnector(c); err != nil {
			t.Fatal(err)
		}
	}
	extensionKinds.Store("examplechat/group", "示例群里的新消息")
	t.Cleanup(func() { extensionKinds.Delete("examplechat/group") })
	fm := connectFakeManager(t, h)
	ctx := context.Background()

	if err := h.collectInbox(ctx, roundPoll); err != nil {
		t.Fatal(err)
	}
	r := fm.lastRound(t)
	if r.Round != assistantwire.RoundPoll || r.Names["example"] != "Example" {
		t.Fatalf("a poll round: %+v", r)
	}
	src, ok := sourceIn(r, "example")
	if !ok || len(src.Things) != 1 || src.Things[0].Tier != "" || len([]rune(src.Things[0].Rules)) != thingRulesMost+1 || src.Group || src.Settles {
		t.Fatalf("the plain connector: %+v", src)
	}
	src, ok = sourceIn(r, "examplechat")
	if !ok || !src.Group || !src.Meta || !src.Settles || src.MetaDescription != "示例 meta 说明" || src.Kinds["group"] != "示例群里的新消息" ||
		len(src.Things) != 1 || src.Things[0].Group == nil {
		t.Fatalf("the grouping connector: %+v", src)
	}

	// Switched off for the inbox: read with nothing; failing: there with its read error and no things (the manager
	// keeps what it had).
	_ = h.connectors.SetFeed("example", connector.FeedInbox, false)
	g.failing = errors.New("示例：读不了")
	if err := h.collectInbox(ctx, roundFull); err != nil {
		t.Fatal(err)
	}
	r = fm.lastRound(t)
	if src, ok := sourceIn(r, "example"); !ok || len(src.Things) != 0 || src.Settles {
		t.Fatalf("switched off: %+v", src)
	}
	if src, ok := sourceIn(r, "examplechat"); !ok || src.ReadError != assistantwire.ReadFailed || len(src.Things) != 0 {
		t.Fatalf("a source that could not be read: %+v (found %v)", src, ok)
	}
	// A Feishu round reads no connector.
	before := plain.collect.Load()
	if err := h.collectInbox(ctx, roundChats); err != nil || plain.collect.Load() != before || len(fm.lastRound(t).Sources) != 0 {
		t.Fatalf("a round of the chats read the connectors: %v", err)
	}
}

// While the manager is not connected the sources are still read and what they had is kept for it: a thing that left
// the source's window meanwhile reaches the manager with the first round once it is back (a thread as last read).
func TestInboxKeepsWhatWasReadForTheManager(t *testing.T) {
	h := newTestManager(t)
	now := time.Now()
	h.connectors = connector.NewRegistry(nil)
	h.registerConnectors()
	c := &inboxConnector{things: []connector.InboxThing{thing("a", now)}}
	_ = h.addConnector(c)
	h.inbox.init()
	if err := h.collectInbox(context.Background(), roundFull); !errors.Is(err, errAssistantOffline) || c.collect.Load() != 1 || !h.inbox.owed.Load() {
		t.Fatalf("without the manager: %v, %d collect(s)", err, c.collect.Load())
	}
	// Meanwhile the first thing left the window; the second thread moved.
	second := thing("b", now)
	second.Thread = "example-org/example-repo#13"
	c.mu.Lock()
	c.things = []connector.InboxThing{second}
	c.mu.Unlock()
	if err := h.collectInbox(context.Background(), roundFull); !errors.Is(err, errAssistantOffline) {
		t.Fatal(err)
	}
	fm := connectFakeManager(t, h)
	// Connected: the kick's round (the loop runs it after the debounce; here by hand) takes what was kept, read in full
	// rounds, so it goes as a full one and clears the debt.
	eventually(t, 5*time.Second, "the kick", func() bool { return len(h.inbox.kick) == 1 })
	if r := h.inbox.kickedRound(); r != roundPoll {
		t.Fatalf("the kick asks for round %d", r)
	}
	if err := h.collectInbox(context.Background(), roundPoll); err != nil || h.inbox.owed.Load() || h.inbox.held.Load() != nil {
		t.Fatalf("the round when it is back: %v", err)
	}
	r := fm.lastRound(t)
	src, ok := sourceIn(r, "example")
	if r.Round != assistantwire.RoundFull || r.Seq == 0 || r.Epoch == "" || !ok || len(src.Things) != 2 ||
		src.Things[0].Last != "a" || src.Things[1].Last != "b" {
		t.Fatalf("what was kept: %+v", r)
	}
	// Handed over: nothing is kept any more, and the rounds count on.
	seq := r.Seq
	if err := h.collectInbox(context.Background(), roundPoll); err != nil {
		t.Fatal(err)
	}
	r = fm.lastRound(t)
	if src, _ := sourceIn(r, "example"); len(src.Things) != 1 || r.Seq != seq+1 {
		t.Fatalf("the next round: %+v", r)
	}
}

// While the assistant refuses rounds (its store does not answer), the round it missed is not made up on every wake-up:
// a Feishu event still reads only the chats. Once it takes a round again, the next wake-up is the full round it is owed.
func TestInboxMakesUpAMissedRoundOnceOneIsTaken(t *testing.T) {
	debounce := inboxDebounce
	inboxDebounce = 20 * time.Millisecond
	t.Cleanup(func() { inboxDebounce = debounce })
	h := newTestManager(t)
	h.connectors = connector.NewRegistry(nil)
	h.registerConnectors()
	if err := h.addConnector(&inboxConnector{things: []connector.InboxThing{thing("a", time.Now())}}); err != nil {
		t.Fatal(err)
	}
	// The store does not answer the first two rounds handed over; it takes the ones after.
	a := withAssistant(h)
	var calls atomic.Int32
	a.on(assistantwire.MethodInboxCollected, func(json.RawMessage) (any, error) {
		if calls.Add(1) <= 2 {
			return nil, &rpc.Error{Code: assistantwire.CodeInboxUnavailable, Message: "the store did not answer"}
		}
		return map[string]any{}, nil
	})
	handedOver := func(n int) assistantwire.InboxRound {
		t.Helper()
		var r assistantwire.InboxRound
		eventually(t, 5*time.Second, fmt.Sprintf("round %d", n), func() bool {
			got := a.got(assistantwire.MethodInboxCollected)
			return len(got) >= n && json.Unmarshal(got[n-1], &r) == nil
		})
		return r
	}
	// The kicks so far (a connector added) are not this test's.
	h.inbox.init()
	select {
	case <-h.inbox.kick:
	default:
	}
	h.inbox.wide.Store(false)

	// The store goes away: a round of the usual sources is refused, and a full one is owed.
	if err := h.collectInbox(context.Background(), roundPoll); err == nil || !h.inbox.owed.Load() {
		t.Fatalf("a refused round: %v", err)
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.inboxLoop(ctx)
	}()
	t.Cleanup(func() {
		stop()
		<-done
	})

	// A Feishu event while it still refuses rounds: the chats only.
	h.kickLarkChats()
	if r := handedOver(2); r.Round == assistantwire.RoundFull {
		t.Fatalf("a Feishu event while the assistant refuses rounds: %s round", r.Round)
	}
	// It takes the next round, and what was kept goes with it…
	h.kickLarkChats()
	r := handedOver(3)
	if src, ok := sourceIn(r, "example"); r.Round == assistantwire.RoundFull || !ok || len(src.Things) != 1 {
		t.Fatalf("the first round taken: %+v", r)
	}
	// …and the next wake-up is the full round it was owed.
	h.kickLarkChats()
	if r := handedOver(4); r.Round != assistantwire.RoundFull {
		t.Fatalf("the round made up: %s round", r.Round)
	}
	eventually(t, 5*time.Second, "the full round clearing the debt", func() bool { return !h.inbox.owed.Load() })
}

// What is kept is bounded, and a source read as switched off keeps nothing.
func TestMergeRoundsBounds(t *testing.T) {
	var old, n assistantwire.InboxRound
	n.Names = map[string]string{"example": "Example"}
	src := assistantwire.InboxSource{ID: "example"}
	for i := range heldThingsMost {
		src.Things = append(src.Things, connector.InboxThing{Thread: fmt.Sprint("t", i), Last: "1"})
	}
	old.Sources = []assistantwire.InboxSource{src}
	n.Sources = []assistantwire.InboxSource{{ID: "example", Things: []connector.InboxThing{{Thread: "new", Last: "1"}, {Thread: "t5", Last: "2"}}}}
	got := mergeRounds(old, n)
	things := got.Sources[0].Things
	if len(things) != heldThingsMost || things[len(things)-1].Thread != "t5" || things[len(things)-1].Last != "2" || things[0].Thread != "t1" {
		t.Fatalf("merged: %d things, first %+v, last %+v", len(things), things[0], things[len(things)-1])
	}
	n.Sources = []assistantwire.InboxSource{{ID: "example", Off: true, Things: []connector.InboxThing{}}}
	if got := mergeRounds(old, n); len(got.Sources[0].Things) != 0 {
		t.Fatal("a source switched off kept its things")
	}
	n.Sources, n.Names = nil, map[string]string{}
	if got := mergeRounds(old, n); len(got.Sources) != 0 {
		t.Fatal("a source the hub no longer has was kept")
	}
}

// What the manager asks of the sources: a reply through the item's connector, the threads a connector settles, its
// group tools (an answer cut for the model, a refusal with its code), its fallback and an event's append (a new one's
// meta null), and the hub's inbox settings.
func TestInboxSourcesAnswerTheManager(t *testing.T) {
	h := newTestManager(t)
	ctx := context.Background()
	h.connectors = connector.NewRegistry(nil)
	g := &groupingConnector{}
	_ = h.addConnector(g)
	h.cfg.Inbox.Rules = "  示例规则  "
	h.cfg.Lark.Account = 3
	app := func(app, method string, params any) (json.RawMessage, error) {
		raw, _ := json.Marshal(params)
		out, handled, err := h.AppCall(ctx, assistantwire.AppCall{AppID: app, Method: method, Params: raw})
		if !handled {
			t.Fatalf("%s %s is not the manager's", app, method)
		}
		return out, err
	}
	inbox := func(method string, params any) (json.RawMessage, error) {
		return app(assistantwire.AppInbox, method, params)
	}

	if _, err := inbox(assistantwire.InboxReply, map[string]any{"source": "examplechat", "reply": connector.InboxReply{Thread: "chat:C1", Text: "好的"}}); err != nil ||
		len(g.replies) != 1 || g.replies[0].Text != "好的" {
		t.Fatalf("reply: %v %+v", err, g.replies)
	}
	if _, err := inbox(assistantwire.InboxReply, map[string]any{"source": "lark", "reply": connector.InboxReply{Thread: "chat:1"}}); !errors.As(err, new(*rpc.Error)) ||
		err.(*rpc.Error).Code != assistantwire.CodeInboxSourceUnavailable {
		t.Fatalf("a reply through a connector the hub has not: %v", err)
	}
	if out, err := inbox(assistantwire.InboxSettle, map[string]any{"source": "examplechat", "threads": []string{"old:1", "new:2"}}); err != nil ||
		string(out) != `{"over":{"old:1":"示例：按新规则合并"}}` {
		t.Fatalf("settle: %s %v", out, err)
	}
	out, err := inbox(assistantwire.InboxGroupTool, map[string]any{"source": "examplechat", "call": connector.GroupToolCall{Thread: "chat:C1", Name: connector.GroupMessagesBefore}})
	if err != nil || strings.Contains(string(out), "avatar") || !strings.Contains(string(out), `示例`) {
		t.Fatalf("a group tool: %s %v", out, err)
	}
	var re *rpc.Error
	if _, err := inbox(assistantwire.InboxGroupTool, map[string]any{"source": "examplechat", "call": connector.GroupToolCall{Name: connector.GroupSearch}}); !errors.As(err, &re) || re.Code != "unknown_method" {
		t.Fatalf("a tool the connector has not: %v", err)
	}
	if out, err := inbox(assistantwire.InboxGroupFallback, map[string]any{"source": "examplechat", "fallback": connector.GroupFallback{Thread: "chat:C1"}}); err != nil ||
		!strings.Contains(string(out), `"rule_tier":"fyi"`) || len(g.fallbacks) != 1 {
		t.Fatalf("fallback: %s %v", out, err)
	}
	if out, err := inbox(assistantwire.InboxGroupAppend, json.RawMessage(`{"source":"examplechat","append":{"thread":"chat:C1","event":"","meta":null,"messages":["m1"]}}`)); err != nil ||
		!strings.Contains(string(out), `"id":"examplechat:e1"`) || len(g.appends) != 1 || g.appends[0].Meta != nil {
		t.Fatalf("append: %s %v, %+v", out, err, g.appends)
	}
	extensionConnectors.Store("examplechat", "dir:example")
	t.Cleanup(func() { extensionConnectors.Delete("examplechat") })
	var cfg assistantwire.InboxConfig
	out, err = inbox(assistantwire.InboxConfigMethod, map[string]any{})
	if err != nil || json.Unmarshal(out, &cfg) != nil || cfg.Rules != "示例规则" || cfg.LarkAccount != 3 ||
		!slices.Contains(cfg.Extensions, "examplechat") {
		t.Fatalf("the settings: %s %v", out, err)
	}

	// Asked again under the same send id (the answer was lost on the way), a reply is not sent again; one cut off
	// before is in doubt and not sent either; an event's append asked again under its id is not written again.
	sent := a2NewSentStore()
	h.store = sent
	for i := range 2 {
		out, err := inbox(assistantwire.InboxReply, map[string]any{"source": "examplechat", "reply": connector.InboxReply{Thread: "chat:C1", Text: "再说一次"},
			"send_id": "send-1"})
		if err != nil || (i == 1) != strings.Contains(string(out), `"already":true`) {
			t.Fatalf("reply %d under one send id: %s %v", i, out, err)
		}
		out, err = inbox(assistantwire.InboxGroupAppend, json.RawMessage(`{"source":"examplechat","append":{"thread":"chat:C1","event":"examplechat:e1","meta":{},"messages":["m2"]},"append_id":"append-1"}`))
		if err != nil || !strings.Contains(string(out), `"id":"examplechat:e1"`) {
			t.Fatalf("append %d under one id: %s %v", i, out, err)
		}
	}
	if len(g.replies) != 2 || len(g.appends) != 2 {
		t.Fatalf("sent again: %d replies, %d appends", len(g.replies), len(g.appends))
	}
	sent.rows["inbox:send-3"] = sendUnknown
	if _, err := inbox(assistantwire.InboxReply, map[string]any{"source": "examplechat", "reply": connector.InboxReply{Thread: "chat:C1", Text: "又一次"},
		"send_id": "send-3"}); !errors.As(err, &re) || re.Code != assistantwire.CodeAssistantInDoubt || len(g.replies) != 2 {
		t.Fatalf("a send cut off before: %v, %d replies", err, len(g.replies))
	}
}

// inbox.changed: the extensions hear of the items, the apps get {"type":"inbox"} (also when no item changed: the
// triage status moved).
func TestInboxChangedTellsTheApps(t *testing.T) {
	h := newTestManager(t)
	h.extensions = newExtensions(h.cfg.dir, nil, t.Logf)
	for i, items := range [][]assistantwire.InboxChangedItem{{{ID: "example:1", Source: "example", Kind: "dm", Title: "示例"}}, {}} {
		raw, _ := json.Marshal(assistantwire.InboxChanged{Items: items})
		if !h.AssistantSaid(assistantwire.EventInboxChanged, raw) { // the assistant's, in this process
			t.Fatal("inbox.changed is not the manager's")
		}
		eventually(t, 5*time.Second, "the apps told", func() bool { return len(hubOf(h).broadcastsOf("inbox")) == i+1 })
	}
}

// GitHub's muted repositories are the inbox's (the manager's) mutes: the ones its options kept move there when the
// manager connects, and its options are emptied of them.
func TestGitHubMutedReposAreTheInboxMutes(t *testing.T) {
	h := newTestManager(t)
	h.store = newKeepStore()
	h.connectors = connector.NewRegistry(nil)
	gh := newGitHubForTest(t, []string{"Example-Org/Old-Site"})
	if err := h.addConnector(gh); err != nil {
		t.Fatal(err)
	}
	fm := connectFakeManager(t, h)
	eventually(t, 5*time.Second, "the old ones moved", func() bool {
		fm.mu.Lock()
		defer fm.mu.Unlock()
		return slices.Equal(fm.repos["github"], []string{"Example-Org/Old-Site"})
	})
	eventually(t, 5*time.Second, "GitHub's options emptied", func() bool {
		var kept struct {
			MutedRepos []string `json:"muted_repos"`
		}
		_ = json.Unmarshal(gh.Options(), &kept)
		return len(kept.MutedRepos) == 0
	})
}

// An extension's inbox_item slot draws the item the manager keeps (inbox.item); none while it can't say.
func TestUIItemAsksTheManager(t *testing.T) {
	h := newTestManager(t)
	if _, _, ok := h.uiItem("examplechat:1"); ok {
		t.Fatal("an item without the manager")
	}
	fm := connectFakeManager(t, h)
	fm.mu.Lock()
	fm.items["examplechat:1"] = json.RawMessage(`{"id":"examplechat:1","source":"examplechat","title":"周会","tier":"action","meta":{"messages":["m1"]}}`)
	fm.mu.Unlock()
	it, source, ok := h.uiItem("examplechat:1")
	if !ok || source != "examplechat" || it.Title != "周会" || string(it.Meta) != `{"messages":["m1"]}` {
		t.Fatalf("the item: %+v %q %v", it, source, ok)
	}
	if _, _, ok := h.uiItem("nothing:1"); ok {
		t.Fatal("an item the manager has not")
	}
}

func TestAIConfigOver(t *testing.T) {
	base := ai.Config{BaseURL: "http://gw", APIKeyFile: "~/k", Model: "base"}
	got := ai.Config{Model: "other"}.Over(base)
	if got.BaseURL != "http://gw" || got.APIKeyFile != "~/k" || got.Model != "other" {
		t.Fatalf("over = %+v", got)
	}
}

// newGitHubForTest is the GitHub connector with repositories its options still mute (as before they moved).
func newGitHubForTest(t *testing.T, muted []string) *github.Connector {
	t.Helper()
	return github.New(github.Config{Inbox: github.InboxOptions{MutedRepos: muted}}, "Mac", nil)
}
