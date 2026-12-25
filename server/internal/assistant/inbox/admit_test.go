package inbox

import (
	"context"
	"sort"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/ai"
	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// extensionLark is the plugin that took Feishu over (connector lark), on made-up things.
type extensionLark struct {
	things []connector.InboxThing
	got    []connector.InboxReply
}

func (*extensionLark) ID() string   { return "lark" }
func (*extensionLark) Name() string { return "飞书" }
func (*extensionLark) Manifest() connector.Manifest {
	return connector.Manifest{Capabilities: []connector.Capability{connector.CapInbox}, Kinds: []string{KindDM, KindDoc}}
}
func (c *extensionLark) Collect(context.Context) ([]connector.InboxThing, error) {
	return c.things, nil
}
func (c *extensionLark) Reply(_ context.Context, r connector.InboxReply) error {
	c.got = append(c.got, r)
	return nil
}

// admitHub is an assistant with an inbox, a store that records writes, an optional model, and the given connectors (a
// plugin's each).
func admitHub(t *testing.T, model *ai.Client, cs ...connector.Connector) (*inboxHub, *inboxMemStore) {
	t.Helper()
	h := newInboxHub(t)
	h.in.model = model
	for _, c := range cs {
		h.addConnector(c, true)
	}
	return h, h.st
}

// genericThing is a connector's thing with no explicit tier.
func genericThing(thread, last, text string) connector.InboxThing {
	return connector.InboxThing{Thread: thread, Kind: "review_requested", Title: "示例 " + thread, Sender: "bob", Preview: text,
		Context: text, At: time.Now().Add(-time.Minute), Last: last}
}

func itemOf(h *inboxHub, source, thread string) *InboxItem {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, it := range h.items {
		if it.Source == source && it.Connector != nil && it.Connector.Thread == thread {
			return it
		}
	}
	return nil
}

// inboxTriageOf returns the listed items and current triage status.
func inboxTriageOf(t *testing.T, h *inboxHub) ([]InboxItem, InboxTriage) {
	t.Helper()
	return h.List(true), h.triageStatus()
}

// Extension items settle synchronously in the round using deterministic rules, with zero automatic model calls.
func TestInboxAdmitSortsDeterministicallyWithoutModel(t *testing.T) {
	model, calls := captureModel(t, `{"tier":"noise","summary":"示例","reason":"示例"}`)
	now := time.Now().Add(-time.Minute)
	lark := &extensionLark{things: []connector.InboxThing{{Thread: "chat:10", Kind: KindDM, Title: "Alice", Preview: "在吗", Context: "Alice：在吗",
		At: now, Last: "5", CanReply: true, Extra: &connector.ThingExtra{Source: "lark", Account: "feishu", AccountName: "飞书", LegacyID: "lark:10:5",
			Count: 1, StartedAt: now, Lark: rawJSON(InboxLark{AccountID: 1, FeedID: "10", StartPosition: "5"})}}}}
	th := genericThing("example-org/example-repo#4", "a", "示例：PR 上的评论")
	gen := &inboxConnector{things: []connector.InboxThing{th}}
	h, st := admitHub(t, model, lark, gen)

	h.collectInbox(context.Background(), roundPoll)
	dm := h.items["lark:10:5"]
	if dm == nil || dm.Tier != TierAction || dm.Reason != "按规则" || dm.TriagedAt != dm.Last || dm.RuleOf != "" || !st.saved(dm.ID) {
		t.Fatalf("the DM: %+v", dm)
	}
	it := itemOf(h, "example", th.Thread)
	if it == nil || it.Tier != TierFYI || it.Reason != "按规则" || it.TriagedAt != it.Last || !st.saved(it.ID) {
		t.Fatalf("the extension item without a tier: %+v", it)
	}
	if _, status := inboxTriageOf(t, h); status.State != "ok" || status.Waiting != 0 {
		t.Fatalf("triage %+v", status)
	}
	if len(calls()) != 0 {
		t.Fatalf("expected 0 model calls, got %d", len(calls()))
	}
}

// Built-in sources without a declared rule tier default to TierNoise via pure rules with zero model calls.
func TestInboxBuiltinSourcesRuleTier(t *testing.T) {
	model, calls := captureModel(t, `{"tier":"action","summary":"示例","reason":"示例"}`)
	th := genericThing("example-org/example-repo#7", "a", "示例：一条评论")
	c := &inboxConnector{things: []connector.InboxThing{th}}
	h, st := admitHub(t, model, c)
	h.asExtension(c.ID(), false)
	h.collectInbox(context.Background(), roundPoll)
	it := itemOf(h, "example", th.Thread)
	if it == nil || !st.saved(it.ID) {
		t.Fatal("a built-in source's new item did not come in at once")
	}
	h.triaging.Lock()
	h.triaging.Unlock()
	h.mu.Lock()
	tier, reason, ruled := it.Tier, it.Reason, it.TriagedAt == it.Last && it.RuleOf == ""
	h.mu.Unlock()
	if tier != TierNoise || reason != "按规则" || !ruled || len(calls()) != 0 {
		t.Fatalf("after the pass: tier %q reason %q ruled %v, %d call(s)", tier, reason, ruled, len(calls()))
	}
	if _, status := inboxTriageOf(t, h); status.State != "ok" || status.Waiting != 0 {
		t.Fatalf("triage %+v", status)
	}
}

func (d *Domain) triageStatus() InboxTriage {
	l := d.userLang() // before b.mu: it may read the settings
	b := &d.inboxBook
	b.mu.Lock()
	defer b.mu.Unlock()
	out := InboxTriage{State: "ok"}
	if len(b.readErrs) > 0 {
		b.srcMu.RLock()
		for src, code := range b.readErrs {
			code = knownReadError(code)
			out.Sources = append(out.Sources, InboxTriageSource{
				Source:     src,
				Name:       b.names[src],
				State:      "ok",
				ReadError:  code,
				ReadReason: i18n.T(l, "assistant-inbox_admit.read_"+code),
			})
		}
		b.srcMu.RUnlock()
	}
	sort.Slice(out.Sources, func(i, j int) bool { return out.Sources[i].Source < out.Sources[j].Source })
	return out
}
