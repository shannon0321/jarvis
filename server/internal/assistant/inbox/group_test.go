package inbox

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/ai"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// groupLark stands in for a plugin's Feishu connector that relates new messages to events: it hands one batch of a
// chat until every message of it is in an event, writes events the way the plugin does (id from the first message,
// meta = the messages, the Feishu block, its rule tier fyi) and groups by "structure" when asked (fallback).
type groupLark struct {
	mu        sync.Mutex
	batch     *connector.InboxThing // nil once written
	placed    map[string]bool
	appends   []connector.GroupAppend
	tools     []connector.GroupToolCall
	fallbacks []connector.GroupFallback
	fallback  connector.GroupFallbackResult
	failNext  map[string]int // event (or "" for a new one) → appends to fail first
	hold      chan struct{}  // when set, appends wait for it
	count     int            // when set, the count its answers say (the hub does not read it for an event)
	ruleTier  string         // when set, the rule tier its answers carry (else the chat's fyi)
	tier      string         // when set, the tier its answers carry (a rule tier the item takes, as a migrated thing does)
	kind      string         // when set, the conversation kind its append answers carry
	at        time.Time      // when set, the deterministic activity time its append answers carry
}

func (*groupLark) ID() string   { return "lark" }
func (*groupLark) Name() string { return "飞书" }
func (*groupLark) Manifest() connector.Manifest {
	return connector.Manifest{Capabilities: []connector.Capability{connector.CapInbox, connector.CapGroup, connector.CapMeta}, Kinds: []string{KindGroup},
		MetaDescription: "示例 meta 说明：messages 是这件事的消息，旧的在前"}
}
func (g *groupLark) Collect(context.Context) ([]connector.InboxThing, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.batch == nil {
		return nil, nil
	}
	return []connector.InboxThing{*g.batch}, nil
}
func (*groupLark) Reply(context.Context, connector.InboxReply) error { return nil }
func (g *groupLark) GroupTool(_ context.Context, c connector.GroupToolCall) (json.RawMessage, error) {
	g.mu.Lock()
	g.tools = append(g.tools, c)
	g.mu.Unlock()
	return json.RawMessage(`{"messages":[{"id":"m1050","sender":"甲","text":"示例：周四评审 A 方案","avatar":"avatar:1"}]}`), nil
}
func (g *groupLark) GroupAppend(_ context.Context, a connector.GroupAppend) (connector.InboxThing, error) {
	if g.hold != nil {
		<-g.hold
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.appends = append(g.appends, a)
	if g.failNext[a.Event] > 0 {
		g.failNext[a.Event]--
		return connector.InboxThing{}, fmt.Errorf("示例：写 %q 失败", a.Event)
	}
	var meta struct {
		Messages  []string `json:"messages"`
		Continues string   `json:"continues,omitempty"`
	}
	_ = json.Unmarshal(a.Meta, &meta)
	meta.Messages = append(meta.Messages, a.Messages...)
	if a.Continues != "" {
		meta.Continues = a.Continues
	}
	raw, _ := json.Marshal(meta)
	first := strings.TrimPrefix(meta.Messages[0], "m")
	last := strings.TrimPrefix(meta.Messages[len(meta.Messages)-1], "m")
	id := a.Event
	if id == "" {
		id = "lark:F1:" + first
	}
	for _, m := range a.Messages {
		g.placed[m] = true
	}
	if g.batch != nil && !slices.ContainsFunc(g.batch.Group.New, func(m string) bool { return !g.placed[m] }) {
		g.batch = nil
	}
	kind := cmp.Or(g.kind, KindGroup)
	at := g.at
	if at.IsZero() {
		at = time.Now().Add(-time.Minute)
	}
	return connector.InboxThing{ID: id, Thread: a.Thread, Kind: kind, Title: "示例兜底标题 " + id, Sender: "丙", Preview: "示例预览",
		Context: "示例群：" + strings.Join(meta.Messages, "、"), At: at, Last: last, Meta: raw, Tier: connector.Tier(g.tier),
		Extra: &connector.ThingExtra{Source: "lark", Account: "feishu", AccountName: "飞书", Count: cmp.Or(g.count, len(meta.Messages)), RuleTier: cmp.Or(g.ruleTier, TierFYI),
			Lark: rawJSON(InboxLark{AccountID: 1, FeedID: "F1", IsGroup: kind == KindGroup, StartPosition: first})}}, nil
}
func (g *groupLark) GroupFallback(_ context.Context, f connector.GroupFallback) (connector.GroupFallbackResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.fallbacks = append(g.fallbacks, f)
	return g.fallback, nil
}

func (g *groupLark) counts() (appends, tools, fallbacks int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.appends), len(g.tools), len(g.fallbacks)
}

// groupBatch is a batch of chat F1's two new messages.
func groupBatch() *connector.InboxThing {
	return &connector.InboxThing{Thread: "chat:F1", Group: &connector.ThingGroup{Batch: "chat:F1@1061", New: []string{"m1060", "m1061"}},
		Context: "10:05 丙：示例 A 那个周四下午可以 (m1060)\n10:06 丁：示例 B 的接口改了 (m1061)", Rules: "示例来源规则：接口变更都需要我", Last: "1061"}
}

// groupHub is a hub with the connector and model, an open event of chat F1 (lark:F1:1051) and one done yesterday
// (lark:F1:900).
func groupHub(t *testing.T, g *groupLark, model *ai.Client) (*inboxHub, *inboxMemStore) {
	t.Helper()
	h, st := admitHub(t, model, g)
	h.setConfig(func(c *assistantwire.InboxConfig) { c.Rules = "示例全局规则" })
	now := time.Now()
	yesterday := now.Add(-24 * time.Hour)
	for _, it := range []*InboxItem{
		{ID: "lark:F1:1051", Source: "lark", Kind: KindGroup, Title: "示例 A 方案评审", Summary: "等你定时间", Tier: TierAction, Reason: "示例",
			Last: "1051", TriagedAt: "1051", TriagedBy: "model", Count: 1, UpdatedAt: now.Add(-time.Hour), Context: "示例",
			Meta: json.RawMessage(`{"messages":["m1051"]}`), Group: &InboxGroup{Connector: "lark", Thread: "chat:F1"},
			Lark: &InboxLark{AccountID: 1, FeedID: "F1", IsGroup: true, StartPosition: "1051"}},
		{ID: "lark:F1:900", Source: "lark", Kind: KindGroup, Title: "示例上周的发布", Tier: TierFYI, Last: "900", TriagedAt: "900",
			UpdatedAt: yesterday, DoneAt: &yesterday, DoneBy: "user", Meta: json.RawMessage(`{"messages":["m900"]}`),
			Group: &InboxGroup{Connector: "lark", Thread: "chat:F1"}, Lark: &InboxLark{AccountID: 1, FeedID: "F1", IsGroup: true}},
	} {
		h.items[it.ID] = it
	}
	return h, st
}

// setGroupConversationKind makes the batch, its candidates and append answers agree on the conversation kind.
func setGroupConversationKind(g *groupLark, h *inboxHub, kind string) {
	g.batch.Kind = kind
	g.kind = kind
	for _, id := range []string{"lark:F1:1051", "lark:F1:900"} {
		it := h.items[id]
		it.Kind = kind
		it.Lark.IsGroup = kind == KindGroup
	}
}

// groupDMJoinFixture supplies two direct-chat candidates and deterministic append activity times.
func groupDMJoinFixture(t *testing.T, fallback connector.GroupFallbackResult) (*groupLark, *inboxHub, *InboxItem, *InboxItem) {
	t.Helper()
	now := time.Now()
	g := &groupLark{batch: groupBatch(), placed: map[string]bool{}, fallback: fallback, at: now}
	h, _ := groupHub(t, g, nil)
	setGroupConversationKind(g, h, KindDM)
	open, done := h.items["lark:F1:1051"], h.items["lark:F1:900"]
	open.UpdatedAt = now.Add(-time.Hour)
	done.UpdatedAt = now.Add(-24 * time.Hour)
	doneAt := done.UpdatedAt
	done.DoneAt = &doneAt
	done.Count = 1
	return g, h, open, done
}

func (h *inboxHub) waitGrouping() { h.WaitForGroups() }

// Only a fallback-new event loses a redundant conversation-name prefix; model titles and existing events stay unchanged.
func TestInboxGroupTitlePrefixOnlyChangesFallbackNewEvents(t *testing.T) {
	tests := []struct {
		name, where, title, want string
		byModel, existing        bool
	}{
		{name: "matching prefix", where: "示例群", title: "示例群：周四评审改期", want: "周四评审改期"},
		{name: "conversation name only", where: "示例群", title: "示例群", want: "示例群"},
		{name: "empty remainder", where: "示例群", title: "示例群：", want: "示例群："},
		{name: "ascii colon", where: "示例群", title: "示例群: 周四评审改期", want: "示例群: 周四评审改期"},
		{name: "no conversation", title: "示例群：周四评审改期", want: "示例群：周四评审改期"},
		{name: "other conversation", where: "示例群", title: "别的群：周四评审改期", want: "别的群：周四评审改期"},
		{name: "model title", where: "示例群", title: "示例群：周四评审改期", want: "示例群：周四评审改期", byModel: true},
		{name: "existing event", where: "示例群", title: "示例群：兜底标题", want: "示例 A 方案评审", existing: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			g := &groupLark{placed: map[string]bool{}}
			h, _ := groupHub(t, g, nil)
			planned := Assignment{Messages: []string{"m1060"}, Title: tc.title, Tier: TierFYI}
			if tc.existing {
				planned.Existing = "lark:F1:1051"
			}
			thing, err := g.GroupAppend(context.Background(), connector.GroupAppend{Thread: "chat:F1", Event: planned.Existing, Messages: planned.Messages})
			if err != nil {
				t.Fatal(err)
			}
			thing.Tags = []connector.Tag{{Key: connector.TagChat, Name: tc.where}}
			got := h.putEvent(sourceOf(g), "chat:F1", planned, thing, tc.byModel)
			if got == nil || got.Title != tc.want {
				t.Fatalf("event %+v, want title %q", got, tc.want)
			}
		})
	}
}

// Fallback appends preserve an existing event's triage whether the model or rules originally sorted it. In particular,
// noise stays folded and an urgent event stays urgent; only the message count and version advance.
func TestInboxGroupFallbackKeepsExistingTriage(t *testing.T) {
	tests := []struct {
		name, title, summary, tier, reason, triagedBy string
		urgent                                        bool
	}{
		{name: "noise", title: "示例折叠标题", summary: "示例折叠总结", tier: TierNoise, reason: "示例折叠理由", triagedBy: "model"},
		{name: "rules", title: "示例规则标题", summary: "示例规则总结", tier: TierFYI, reason: "按规则", triagedBy: "rules"},
		{name: "urgent", title: "示例紧急标题", summary: "示例紧急总结", tier: TierAction, reason: "示例紧急理由", triagedBy: "model", urgent: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			g := &groupLark{batch: groupBatch(), placed: map[string]bool{}, fallback: connector.GroupFallbackResult{
				Assign: []connector.GroupAssign{{Message: "m1060", Event: "lark:F1:1051"}, {Message: "m1061", Event: "lark:F1:1051"}}}}
			h, _ := groupHub(t, g, nil)
			it := h.items["lark:F1:1051"]
			it.Title, it.Summary, it.Tier, it.Reason, it.TriagedBy = tc.title, tc.summary, tc.tier, tc.reason, tc.triagedBy
			it.Urgent = tc.urgent
			h.collectInbox(context.Background(), roundPoll)
			h.waitGrouping()

			if it.Title != tc.title || it.Summary != tc.summary || it.Tier != tc.tier || it.Reason != tc.reason ||
				it.TriagedBy != tc.triagedBy || it.Urgent != tc.urgent || it.Count != 3 || it.Last != "1061" || it.TriagedAt != it.Last {
				t.Fatalf("existing event %+v", it)
			}
		})
	}
}

// A connector that keeps no meta (the hub composes its events): fallback messages joining an existing event keep its
// words and triage as well, and the rule tier the connector's thing carries is not recorded as a retriage.
func TestInboxGroupFallbackKeepsExistingTriageWithoutMeta(t *testing.T) {
	batch := chatBatch()
	batch.Tier, batch.Why = connector.TierNoise, "示例来源规则：这是噪音"
	g := &groupChat{batch: batch, fallback: connector.GroupFallbackResult{
		Assign: []connector.GroupAssign{{Message: "m2", Event: "examplechat:chat:C1#m1"}, {Message: "m3", Event: "examplechat:chat:C1#m1"}}}}
	h := chatHub(t, g, nil)
	it := h.items["examplechat:chat:C1#m1"]
	it.Summary, it.Reason = "示例总结：等你定时间", "示例理由：等你定时间"
	h.collectInbox(context.Background(), roundPoll)
	h.waitGrouping()

	if g.fallbacks != 1 {
		t.Fatalf("%d fallback call(s)", g.fallbacks)
	}
	if it.Title != "示例 A 方案评审" || it.Summary != "示例总结：等你定时间" || it.Tier != TierAction || it.Reason != "示例理由：等你定时间" ||
		it.TriagedBy != "model" || it.Count != 3 || it.Last != "3" || it.TriagedAt != it.Last {
		t.Fatalf("existing event %+v", it)
	}
	if k := chainKinds(it); slices.Contains(k, ChainTriaged) {
		t.Fatalf("the event's rule tier was recorded as a retriage: %v", k)
	}
}

// A policy the user set still gives an existing event its tier when fallback messages join it: the words and the
// triager stay, the tier and reason are the policy's.
func TestInboxGroupFallbackKeepsPolicyTier(t *testing.T) {
	g := &groupLark{batch: groupBatch(), placed: map[string]bool{}, fallback: connector.GroupFallbackResult{
		Assign: []connector.GroupAssign{{Message: "m1060", Event: "lark:F1:1051"}, {Message: "m1061", Event: "lark:F1:1051"}}}}
	h, _ := groupHub(t, g, nil)
	it := h.items["lark:F1:1051"]
	it.Tier, it.Reason = TierFYI, "示例理由：同步"
	setPolicyFor(t, h, InboxPolicy{ID: "p1", Source: "lark", Tag: connector.TagChat, Value: "F1", Name: "示例项目群", Tier: TierAction})
	h.collectInbox(context.Background(), roundPoll)
	h.waitGrouping()

	if it.Tier != TierAction || it.Reason == "示例理由：同步" || it.Title != "示例 A 方案评审" || it.Summary != "等你定时间" ||
		it.TriagedBy != "model" || it.Count != 3 || it.TriagedAt != it.Last {
		t.Fatalf("existing event %+v", it)
	}
	if k := chainKinds(it); k[len(k)-1] != ChainTriaged {
		t.Fatalf("the policy's tier was not recorded: %v", k)
	}
}

// Structural fallback groups batches with zero model calls.
func TestInboxGroupUsesStructuralFallback(t *testing.T) {
	model, calls := captureModel(t, `{}`)
	g := &groupLark{batch: groupBatch(), placed: map[string]bool{}, fallback: connector.GroupFallbackResult{
		Assign: []connector.GroupAssign{{Message: "m1060", Event: "lark:F1:1051"}},
		New:    []connector.GroupNew{{Key: "k1", Messages: []string{"m1061"}, RuleTier: connector.TierNoise, Title: "示例结构分组"}}}}
	h, _ := groupHub(t, g, model)
	h.collectInbox(context.Background(), roundPoll)
	h.waitGrouping()

	if len(calls()) != 0 {
		t.Fatalf("expected 0 model calls, got %d", len(calls()))
	}
	if len(g.fallbacks) != 1 {
		t.Fatalf("%d fallback call(s)", len(g.fallbacks))
	}
	old, fresh := h.items["lark:F1:1051"], h.items["lark:F1:1061"]
	if old.Tier != TierAction || old.Count != 2 || old.Last != "1060" || old.TriagedAt != old.Last {
		t.Fatalf("existing event %+v", old)
	}
	if fresh == nil || fresh.Tier != TierNoise || fresh.Title != "示例结构分组" || fresh.TriagedBy != "rules" || fresh.TitleBy != TitleByRules || fresh.Reason != "按规则" {
		t.Fatalf("new event %+v", fresh)
	}
}

// A batch handed again while it is being related (the next round, or twice in one collection) is related once.
func TestInboxGroupBatchOnce(t *testing.T) {
	g := &groupLark{batch: groupBatch(), placed: map[string]bool{}, hold: make(chan struct{}), fallback: connector.GroupFallbackResult{
		Assign: []connector.GroupAssign{{Message: "m1060", Event: "lark:F1:1051"}},
		New:    []connector.GroupNew{{Key: "k1", Messages: []string{"m1061"}, RuleTier: connector.TierFYI}}}}
	h, _ := groupHub(t, g, nil)
	twice := []connector.InboxThing{*groupBatch(), *groupBatch()}
	if rest := h.RelateBatches(context.Background(), sourceOf(g), twice); len(rest) != 0 {
		t.Fatalf("batches left as things: %+v", rest)
	}
	waitFor(t, "fallback invoked", func() bool { _, _, fb := g.counts(); return fb == 1 })
	h.collectInbox(context.Background(), roundPoll) // still writing the first: not again
	close(g.hold)
	h.waitGrouping()
	if n, _, fb := g.counts(); n != 2 || fb != 1 {
		t.Fatalf("%d appends, %d fallback calls", n, fb)
	}
}

// An event whose append fails is tried again alone; the others are written once.
func TestInboxGroupRetriesOneEvent(t *testing.T) {
	g := &groupLark{batch: groupBatch(), placed: map[string]bool{}, failNext: map[string]int{"": 1}, fallback: connector.GroupFallbackResult{
		Assign: []connector.GroupAssign{{Message: "m1060", Event: "lark:F1:1051"}},
		New:    []connector.GroupNew{{Key: "k1", Messages: []string{"m1061"}, RuleTier: connector.TierFYI}}}}
	h, _ := groupHub(t, g, nil)
	h.deps.Clock = inboxImmediateRetryClock{}
	h.collectInbox(context.Background(), roundPoll)
	h.waitGrouping()
	var existing, fresh int
	for _, a := range g.appends {
		if a.Event == "" {
			fresh++
		} else {
			existing++
		}
	}
	if existing != 1 || fresh != 2 || h.items["lark:F1:1061"] == nil {
		t.Fatalf("appends: %d to the existing event, %d to the new one", existing, fresh)
	}
}

// A connector that does not declare group: its batches are not items, nor related.
func TestInboxGroupNeedsTheCapability(t *testing.T) {
	c := &inboxConnector{things: []connector.InboxThing{*groupBatch()}}
	h, st := admitHub(t, nil, c)
	h.collectInbox(context.Background(), roundPoll)
	h.waitGrouping()
	if len(h.items) != 0 || len(st.ids) != 0 {
		t.Fatalf("items %v", h.items)
	}
}

// The events tool: the conversation's events only (not another chat whose id starts the same), open ones first,
// recent done ones included and old done ones excluded; a query narrows them.
func TestInboxGroupEvents(t *testing.T) {
	h, _ := admitHub(t, nil)
	now := time.Now()
	long := now.Add(-4 * 24 * time.Hour)
	add := func(id, thread, title string, done *time.Time, at time.Time) {
		h.items[id] = &InboxItem{ID: id, Title: title, UpdatedAt: at, DoneAt: done, Group: &InboxGroup{Connector: "lark", Thread: thread}}
	}
	add("a", "chat:F1", "示例甲", nil, now.Add(-time.Hour))
	add("b", "chat:F1", "示例乙", &now, now)
	add("c", "chat:F1", "示例丙", &long, long)
	add("d", "chat:F10", "示例丁", nil, now)
	add("e", "chat:F1#t1", "示例戊", nil, now.Add(-2*time.Hour))
	for i := range 12 {
		add(fmt.Sprintf("x%d", i), "chat:F2", "示例", nil, now)
	}
	ids := func(evs []GroupEvent) (out []string) {
		for _, e := range evs {
			out = append(out, e.ID)
		}
		return out
	}
	if got := ids(h.groupEvents("lark", "chat:F1", "")); !slices.Equal(got, []string{"a", "e", "b"}) {
		t.Fatalf("events %v", got)
	}
	if got := ids(h.groupEvents("lark", "chat:F1", "乙")); !slices.Equal(got, []string{"b"}) {
		t.Fatalf("query %v", got)
	}
	if got := h.groupEvents("lark", "chat:F2", ""); len(got) != 10 {
		t.Fatalf("%d listed", len(got))
	}
	if got := h.groupEvents("github", "chat:F1", ""); len(got) != 0 {
		t.Fatalf("another connector's: %v", ids(got))
	}
}

func addGroupCandidate(h *inboxHub, id, title string, at time.Time, done bool) {
	it := &InboxItem{ID: id, Title: title, Tier: TierFYI, Count: 1, UpdatedAt: at,
		Group: &InboxGroup{Connector: "lark", Thread: "chat:F1"}}
	if done {
		it.DoneAt = &at
	}
	h.items[id] = it
}

func groupCandidateIDs(events []GroupEvent) []string {
	ids := make([]string, 0, len(events))
	for _, event := range events {
		ids = append(ids, event.ID)
	}
	return ids
}

// Open and recently done events have independent quotas. Each retained group is newest first, with all open events first.
func TestInboxGroupEventsIndependentQuotas(t *testing.T) {
	tests := []struct {
		name               string
		open, done         int
		wantOpen, wantDone int
	}{
		{name: "open events do not consume the done quota", open: 12, done: 4, wantOpen: 10, wantDone: 4},
		{name: "done events do not consume the open quota", open: 3, done: 9, wantOpen: 3, wantDone: 6},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := admitHub(t, nil)
			now := time.Now()
			add := func(prefix string, count int, done bool, start time.Time) []string {
				ids := make([]string, 0, count)
				for i := range count {
					id := fmt.Sprintf("%s-%02d", prefix, i)
					at := start.Add(-time.Duration(i) * time.Minute)
					addGroupCandidate(h, id, "示例", at, done)
					ids = append(ids, id)
				}
				return ids
			}
			open := add("open", tc.open, false, now)
			done := add("done", tc.done, true, now.Add(-time.Hour))
			want := slices.Clone(open[:tc.wantOpen])
			want = append(want, done[:tc.wantDone]...)

			got := h.groupEvents("lark", "chat:F1", "")
			if ids := groupCandidateIDs(got); !slices.Equal(ids, want) {
				t.Fatalf("candidates %v, want %v", ids, want)
			}
			for i, event := range got {
				if wantDone := i >= tc.wantOpen; event.Done != wantDone {
					t.Errorf("candidate %d %s: done %v, want %v", i, event.ID, event.Done, wantDone)
				}
			}
		})
	}
}

// Equal activity times use the same id tie-break as newerItem, so repeated candidate lists keep their exact order.
func TestInboxGroupEventsEqualActivityOrder(t *testing.T) {
	h, _ := admitHub(t, nil)
	now := time.Now()
	for _, id := range []string{"open-a", "open-b"} {
		addGroupCandidate(h, id, "示例", now, false)
	}
	doneAt := now.Add(-time.Hour)
	for _, id := range []string{"done-a", "done-b"} {
		addGroupCandidate(h, id, "示例", doneAt, true)
	}
	want := []string{"open-b", "open-a", "done-b", "done-a"}
	for range 20 {
		if ids := groupCandidateIDs(h.groupEvents("lark", "chat:F1", "")); !slices.Equal(ids, want) {
			t.Fatalf("candidates %v, want the deterministic order %v", ids, want)
		}
	}
}

// Query filtering happens before either cap: newer non-matches take no slots, and both matching groups still truncate.
func TestInboxGroupEventsQueryPrecedesIndependentCaps(t *testing.T) {
	h, _ := admitHub(t, nil)
	now := time.Now()
	wantOpen := make([]string, 0, 10)
	for i := 0; i < 10+2; i++ {
		id := fmt.Sprintf("open-%02d", i)
		title := "unrelated"
		if i > 0 {
			title = "needle open"
			if i <= 10 {
				wantOpen = append(wantOpen, id)
			}
		}
		addGroupCandidate(h, id, title, now.Add(-time.Duration(i)*time.Minute), false)
	}
	wantDone := make([]string, 0, 6)
	for i := 0; i < 6+2; i++ {
		id := fmt.Sprintf("done-%02d", i)
		title := "unrelated"
		if i > 0 {
			title = "needle done"
			if i <= 6 {
				wantDone = append(wantDone, id)
			}
		}
		addGroupCandidate(h, id, title, now.Add(-time.Hour-time.Duration(i)*time.Minute), true)
	}
	want := append(wantOpen, wantDone...)

	got := h.groupEvents("lark", "chat:F1", "needle")
	if ids := groupCandidateIDs(got); !slices.Equal(ids, want) {
		t.Fatalf("query candidates %v, want %v", ids, want)
	}
	var open, done int
	for _, event := range got {
		if event.Done {
			done++
		} else {
			open++
		}
	}
	if open != 10 || done != 6 {
		t.Fatalf("query retained %d open and %d done, want %d and %d", open, done, 10, 6)
	}
}

// The fallback receives the same independently capped candidates as the model, including done events that an aggregate
// open-first cap would have hidden. IDs, order, done flags and meta all match GroupEvents.
func TestInboxGroupFallbackGetsIndependentCandidates(t *testing.T) {
	g := &groupLark{batch: groupBatch(), placed: map[string]bool{}, fallback: connector.GroupFallbackResult{
		New: []connector.GroupNew{{Key: "k1", Messages: []string{"m1060", "m1061"}, Title: "示例结构分组"}}}}
	h, _ := groupHub(t, g, nil)
	now := time.Now()
	for i := 1; i < 10; i++ {
		addGroupCandidate(h, fmt.Sprintf("open-%02d", i), "示例", now.Add(-time.Duration(i+1)*time.Hour), false)
	}
	for i := 1; i <= 6; i++ {
		at := now.Add(-24*time.Hour - time.Duration(i)*time.Hour)
		addGroupCandidate(h, fmt.Sprintf("done-%02d", i), "示例", at, true)
	}
	want := h.groupEvents("lark", "chat:F1", "")
	var open, done int
	for _, event := range want {
		if event.Done {
			done++
		} else {
			open++
		}
	}
	if open != 10 || done != 6 {
		t.Fatalf("fixture retained %d open and %d done, want %d and %d", open, done, 10, 6)
	}

	h.collectInbox(context.Background(), roundPoll)
	h.waitGrouping()

	if len(g.fallbacks) != 1 {
		t.Fatalf("%d fallback calls", len(g.fallbacks))
	}
	got := g.fallbacks[0].Events
	if len(got) != len(want) {
		t.Fatalf("fallback received %d candidates, want %d", len(got), len(want))
	}
	metaText := func(meta json.RawMessage) string {
		if len(meta) == 0 {
			return "null" // JSON carries an absent RawMessage as null across the connector call.
		}
		return string(meta)
	}
	for i, event := range want {
		if got[i].ID != event.ID || got[i].Done != event.Done || metaText(got[i].Meta) != metaText(event.Meta) {
			t.Errorf("fallback candidate %d = %+v, want %+v", i, got[i], event)
		}
	}
}

// groupChat is a connector that groups but keeps no meta (no group.append): the hub writes its events. Its tool and
// fallback may be missing (they answer an unknown method).
type groupChat struct {
	mu                 sync.Mutex
	batch              *connector.InboxThing
	noTool, noFallback bool
	tools, fallbacks   int
	fallback           connector.GroupFallbackResult
}

func (*groupChat) ID() string   { return "examplechat" }
func (*groupChat) Name() string { return "Example Chat" }
func (*groupChat) Manifest() connector.Manifest {
	return connector.Manifest{Capabilities: []connector.Capability{connector.CapInbox, connector.CapGroup}}
}
func (g *groupChat) Collect(context.Context) ([]connector.InboxThing, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.batch == nil {
		return nil, nil
	}
	return []connector.InboxThing{*g.batch}, nil
}
func (*groupChat) Reply(context.Context, connector.InboxReply) error { return nil }
func (g *groupChat) GroupTool(context.Context, connector.GroupToolCall) (json.RawMessage, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.tools++
	if g.noTool {
		return nil, &rpc.Error{Code: "unknown_method", Message: "unknown method group.tool"}
	}
	return json.RawMessage(`{"messages":[]}`), nil
}
func (g *groupChat) GroupFallback(context.Context, connector.GroupFallback) (connector.GroupFallbackResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.fallbacks++
	if g.noFallback {
		return connector.GroupFallbackResult{}, &rpc.Error{Code: "unknown_method", Message: "unknown method group.fallback"}
	}
	return g.fallback, nil
}

// chatBatch is a batch of chat C1: a heading, m2 over two lines (naming m1, which it answers), m3.
func chatBatch() *connector.InboxThing {
	return &connector.InboxThing{Thread: "chat:C1", Kind: KindGroup, Sender: "丁", Preview: "示例 B 的接口改了",
		Group:   &connector.ThingGroup{Batch: "chat:C1@3", New: []string{"m2", "m3"}},
		Context: "示例群\n[10:05] 丙：示例 A 那个周四下午可以 (id=m2, 回复 m1)\n  第二行\n[10:06] 丁：示例 B 的接口改了 (id=m3)",
		At:      time.Now().Add(-time.Minute), Last: "3"}
}

// chatHub is a hub with a connector that keeps no meta and one open event the hub wrote for it before.
func chatHub(t *testing.T, g *groupChat, model *ai.Client) *inboxHub {
	t.Helper()
	h, _ := admitHub(t, model, g)
	it := &InboxItem{ID: "examplechat:chat:C1#m1", Source: "examplechat", Kind: KindGroup, Title: "示例 A 方案评审", Tier: TierAction,
		Last: "1", TriagedAt: "1", TriagedBy: "model", Count: 1, UpdatedAt: time.Now().Add(-time.Hour),
		Context: "示例群\n[10:01] 甲：示例 A 方案什么时候评审 (id=m1)", Group: &InboxGroup{Connector: "examplechat", Thread: "chat:C1"},
		Connector: &InboxConnector{Thread: "chat:C1"}}
	h.items[it.ID] = it
	return h
}

// A connector that groups without meta: the hub writes its events from the fallback plan with zero model calls.
func TestInboxGroupWithoutMeta(t *testing.T) {
	g := &groupChat{batch: chatBatch(), fallback: connector.GroupFallbackResult{
		Assign: []connector.GroupAssign{{Message: "m2", Event: "examplechat:chat:C1#m1"}},
		New:    []connector.GroupNew{{Key: "k1", Messages: []string{"m3"}, RuleTier: connector.TierAction, Title: "示例 B 接口变更"}},
	}}
	h := chatHub(t, g, nil)
	h.collectInbox(context.Background(), roundPoll)
	h.waitGrouping()

	old, fresh := h.items["examplechat:chat:C1#m1"], h.items["examplechat:chat:C1#m3"]
	if old.Context != "示例群\n[10:01] 甲：示例 A 方案什么时候评审 (id=m1)\n[10:05] 丙：示例 A 那个周四下午可以 (id=m2, 回复 m1)\n  第二行" ||
		old.Last != "3" || old.Preview != "示例 B 的接口改了" || old.Count != 2 || old.Title != "示例 A 方案评审" ||
		old.Tier != TierAction || old.TriagedBy != "model" || old.Meta != nil {
		t.Fatalf("existing event %+v", old)
	}
	if fresh == nil || fresh.Context != "示例群\n[10:06] 丁：示例 B 的接口改了 (id=m3)" || fresh.Tier != TierAction ||
		fresh.Title != "示例 B 接口变更" || fresh.Connector == nil || fresh.Connector.Thread != "chat:C1" || fresh.Count != 1 ||
		fresh.Group == nil || fresh.Source != "examplechat" || fresh.Meta != nil || fresh.TriagedAt != fresh.Last {
		t.Fatalf("new event %+v", fresh)
	}
	if len(h.items) != 2 {
		t.Fatalf("%d items", len(h.items))
	}
}

// A connector without a fallback leaves the batch unwritten with zero model calls.
func TestInboxGroupWithoutFallbackSkips(t *testing.T) {
	g := &groupChat{batch: chatBatch(), noFallback: true}
	h := chatHub(t, g, nil)
	h.collectInbox(context.Background(), roundPoll)
	h.waitGrouping()
	if g.fallbacks != 1 || len(h.items) != 1 || h.items["examplechat:chat:C1#m1"].Last != "1" {
		t.Fatalf("written without a fallback: %d fallback call(s), %d items", g.fallbacks, len(h.items))
	}
}

// The hub keeps an event's count: a new one starts at the messages put in it and every later batch adds its own; what
// the connector says (its meta may keep only the newest messages) is not read. The event's start stays.
func TestInboxGroupEventCount(t *testing.T) {
	batch := func(last string, msgs ...string) *connector.InboxThing {
		return &connector.InboxThing{Thread: "chat:F1", Group: &connector.ThingGroup{Batch: "chat:F1@" + last, New: msgs},
			Context: "示例：" + strings.Join(msgs, "、"), Last: last}
	}
	g := &groupLark{batch: batch("1061", "m1060", "m1061"), placed: map[string]bool{}, count: 99, fallback: connector.GroupFallbackResult{
		New: []connector.GroupNew{{Key: "k1", Messages: []string{"m1060", "m1061"}, RuleTier: connector.TierFYI}},
	}}
	h, _ := groupHub(t, g, nil)
	round := func(next *connector.InboxThing, fb connector.GroupFallbackResult) *InboxItem {
		t.Helper()
		h.collectInbox(context.Background(), roundPoll)
		h.waitGrouping()
		g.mu.Lock()
		g.batch = next
		g.fallback = fb
		g.mu.Unlock()
		return h.items["lark:F1:1060"]
	}
	it := round(batch("1062", "m1062"), connector.GroupFallbackResult{Assign: []connector.GroupAssign{{Message: "m1062", Event: "lark:F1:1060"}}})
	if it == nil || it.Count != 2 {
		t.Fatalf("new event: %+v", it)
	}
	started := it.StartedAt
	if it = round(batch("1064", "m1063", "m1064"), connector.GroupFallbackResult{
		Assign: []connector.GroupAssign{{Message: "m1063", Event: "lark:F1:1060"}, {Message: "m1064", Event: "lark:F1:1060"}},
	}); it.Count != 3 || !it.StartedAt.Equal(started) {
		t.Fatalf("after one more: count %d, started %v (was %v)", it.Count, it.StartedAt, started)
	}
	if it = round(nil, connector.GroupFallbackResult{}); it.Count != 5 || !it.StartedAt.Equal(started) || it.Last != "1064" {
		t.Fatalf("after two more: count %d, last %s", it.Count, it.Last)
	}
}

// Done noise and done stream events are not reopen candidates. Open events of the same shapes remain visible.
func TestInboxGroupEventsSkipsDoneStreams(t *testing.T) {
	h, _ := admitHub(t, nil)
	now := time.Now()
	add := func(id string, done bool, tier string, count int) {
		it := &InboxItem{ID: id, UpdatedAt: now, Tier: tier, Count: count, Group: &InboxGroup{Connector: "lark", Thread: "chat:F1"}}
		if done {
			it.DoneAt = &now
		}
		h.items[id] = it
	}
	add("done-noise", true, TierNoise, 1)
	add("done-large", true, TierFYI, 50)
	add("done-ok", true, TierFYI, 50-1)
	add("open-noise", false, TierNoise, 1)
	add("open-large", false, TierFYI, 50)
	got := map[string]bool{}
	for _, e := range h.groupEvents("lark", "chat:F1", "") {
		got[e.ID] = true
	}
	for _, id := range []string{"done-ok", "open-noise", "open-large"} {
		if !got[id] {
			t.Errorf("%s missing from %v", id, got)
		}
	}
	for _, id := range []string{"done-noise", "done-large"} {
		if got[id] {
			t.Errorf("%s should be excluded from %v", id, got)
		}
	}
}

// The model saw an open event the user filed before its append, and the fallback wrote it (the model was unavailable
// between the two steps): the fallback keeps its structural title and rule tier as it does for open events, and the
// event reopens rather than gaining a continuation.
func TestInboxGroupFallbackReopensAnEventDoneMeanwhile(t *testing.T) {
	g := &groupLark{placed: map[string]bool{}}
	h, _ := groupHub(t, g, nil)
	it := h.items["lark:F1:1051"]
	now := time.Now()
	it.DoneAt, it.DoneBy, it.Count = &now, "user", 1
	plan := &Grouping{Events: []Assignment{{Existing: it.ID, Messages: []string{"m1060"}}}}
	h.WriteGrouping(context.Background(), sourceOf(g), *groupBatch(), plan)

	if len(g.appends) != 1 || g.appends[0].Event != it.ID || g.appends[0].Continues != "" {
		t.Fatalf("appends %+v", g.appends)
	}
	if !it.open() || it.Title != "示例 A 方案评审" || it.Summary != "等你定时间" || it.Tier != TierAction ||
		it.TriagedBy != "model" || !slices.Contains(chainKinds(it), ChainReopened) {
		t.Fatalf("fallback race %+v", it)
	}
}

// A batch written twice (the connector hands it again) reopens the event once: the second write is the same last.
func TestInboxGroupReopenOnce(t *testing.T) {
	g := &groupLark{placed: map[string]bool{}}
	h, _ := groupHub(t, g, nil)
	it := h.items["lark:F1:900"]
	it.Count = 1
	plan := &Grouping{Model: true, Events: []Assignment{{Existing: it.ID, Messages: []string{"m1060"},
		Title: "示例重开", Summary: "示例进展", Tier: TierAction, Reason: "继续"}}}
	h.WriteGrouping(context.Background(), sourceOf(g), *groupBatch(), plan)
	h.WriteGrouping(context.Background(), sourceOf(g), *groupBatch(), plan)
	n := 0
	for _, k := range chainKinds(it) {
		if k == ChainReopened {
			n++
		}
	}
	if n != 1 || it.Count != 2 {
		t.Fatalf("%d reopened entries, count %d, chain %v", n, it.Count, chainKinds(it))
	}
}

// A-8: a fallback-new entry joins the latest direct-chat candidate inside the two-hour activity window. The existing
// event keeps its words and triager, while a higher rule tier raises its tier and replaces the reason with the rule's.
func TestInboxGroupDMFallbackNewJoinsLatestOpen(t *testing.T) {
	g, h, it, _ := groupDMJoinFixture(t, connector.GroupFallbackResult{
		New: []connector.GroupNew{{Key: "k1", Messages: []string{"m1060", "m1061"}, RuleTier: connector.TierAction, Title: "示例结构标题"}},
	})
	it.Tier, it.Reason = TierFYI, "示例原理由"
	h.collectInbox(context.Background(), roundPoll)
	h.waitGrouping()

	if len(g.appends) != 1 || g.appends[0].Event != it.ID ||
		!slices.Equal(g.appends[0].Messages, []string{"m1060", "m1061"}) {
		t.Fatalf("appends %+v", g.appends)
	}
	if len(h.items) != 2 || h.items["lark:F1:1060"] != nil {
		t.Fatalf("the fallback opened another event: %v", h.items)
	}
	if it.Title != "示例 A 方案评审" || it.Summary != "等你定时间" || it.Tier != TierAction || it.Reason != "按规则" ||
		it.TriagedBy != "model" || it.Count != 3 || it.Last != "1061" || it.TriagedAt != it.Last ||
		string(it.Meta) != `{"messages":["m1051","m1060","m1061"]}` {
		t.Fatalf("joined event %+v", it)
	}
	kinds := chainKinds(it)
	if len(kinds) == 0 || kinds[0] != ChainReceived || slices.Contains(kinds, ChainReopened) {
		t.Fatalf("chain %v", kinds)
	}
}

// The latest candidate by activity is done even though the supplied candidate list puts open events first. A direct
// candidate kind is enough when an older batch has no kind. The join uses the ordinary default reopen path.
func TestInboxGroupDMFallbackNewReopensLatestDone(t *testing.T) {
	g, h, open, done := groupDMJoinFixture(t, connector.GroupFallbackResult{
		New: []connector.GroupNew{{Key: "k1", Messages: []string{"m1060", "m1061"}, RuleTier: connector.TierAction}},
	})
	g.batch.Kind = ""
	now := time.Now()
	open.UpdatedAt = now.Add(-time.Hour)
	done.UpdatedAt = now.Add(-30 * time.Minute)
	done.Summary, done.Reason, done.TriagedBy, done.Read = "示例原总结", "示例原理由", "model", true
	h.collectInbox(context.Background(), roundPoll)
	h.waitGrouping()

	if len(g.fallbacks) != 1 || len(g.fallbacks[0].Events) != 2 ||
		g.fallbacks[0].Events[0].ID != open.ID || g.fallbacks[0].Events[0].Done ||
		g.fallbacks[0].Events[1].ID != done.ID || !g.fallbacks[0].Events[1].Done {
		t.Fatalf("fallback candidates %+v", g.fallbacks)
	}
	if len(g.appends) != 1 || g.appends[0].Event != done.ID {
		t.Fatalf("appends %+v", g.appends)
	}
	if len(h.items) != 2 || h.items["lark:F1:1060"] != nil {
		t.Fatalf("the fallback opened another event: %v", h.items)
	}
	if !done.open() || done.DoneBy != "" || done.Read || done.Title != "示例上周的发布" || done.Summary != "示例原总结" ||
		done.Tier != TierAction || done.Reason != "按规则" || done.TriagedBy != "model" || done.Count != 3 ||
		done.Last != "1061" || string(done.Meta) != `{"messages":["m900","m1060","m1061"]}` {
		t.Fatalf("reopened event %+v", done)
	}
	kinds := chainKinds(done)
	if len(kinds) < 2 || kinds[0] != ChainReceived || kinds[1] != ChainReopened {
		t.Fatalf("chain %v", kinds)
	}
}

// Recent candidates outside the activity window do not absorb a fallback-new entry.
func TestInboxGroupDMFallbackNewOutsideWindowOpensEvent(t *testing.T) {
	g, h, open, done := groupDMJoinFixture(t, connector.GroupFallbackResult{
		New: []connector.GroupNew{{Key: "k1", Messages: []string{"m1060", "m1061"}, RuleTier: connector.TierAction, Title: "示例独立事件"}},
	})
	now := time.Now()
	open.UpdatedAt = now.Add(-3 * time.Hour)
	done.UpdatedAt = now.Add(-4 * time.Hour)
	h.collectInbox(context.Background(), roundPoll)
	h.waitGrouping()

	if len(g.appends) != 1 || g.appends[0].Event != "" {
		t.Fatalf("appends %+v", g.appends)
	}
	fresh := h.items["lark:F1:1060"]
	if fresh == nil || fresh.Title != "示例独立事件" || fresh.Tier != TierAction || fresh.TriagedBy != "rules" || fresh.Count != 2 {
		t.Fatalf("new event %+v", fresh)
	}
	if len(h.items) != 3 || open.Count != 1 || open.Last != "1051" || done.Count != 1 || done.Last != "900" {
		t.Fatalf("items %v", h.items)
	}
}

// Group and bot conversations retain the old behavior: fallback-new entries open their own event.
func TestInboxGroupFallbackNewOnlyJoinsDirectChats(t *testing.T) {
	for _, kind := range []string{KindGroup, KindBot} {
		t.Run(kind, func(t *testing.T) {
			g, h, open, _ := groupDMJoinFixture(t, connector.GroupFallbackResult{
				New: []connector.GroupNew{{Key: "k1", Messages: []string{"m1060", "m1061"}, RuleTier: connector.TierAction, Title: "示例独立事件"}},
			})
			setGroupConversationKind(g, h, kind)
			h.collectInbox(context.Background(), roundPoll)
			h.waitGrouping()

			if len(g.appends) != 1 || g.appends[0].Event != "" {
				t.Fatalf("appends %+v", g.appends)
			}
			fresh := h.items["lark:F1:1060"]
			if fresh == nil || fresh.Kind != kind || fresh.Title != "示例独立事件" || fresh.Count != 2 {
				t.Fatalf("new event %+v", fresh)
			}
			if len(h.items) != 3 || open.Count != 1 || open.Last != "1051" {
				t.Fatalf("items %v", h.items)
			}
		})
	}
}

// Several fallback-new entries join the same target in fallback plan order, whether written together or in sequence.
func TestInboxGroupDMFallbackNewEntriesKeepPlanOrder(t *testing.T) {
	g, h, it, _ := groupDMJoinFixture(t, connector.GroupFallbackResult{New: []connector.GroupNew{
		{Key: "k1", Messages: []string{"m1060"}, RuleTier: connector.TierFYI, Title: "示例结构事件一"},
		{Key: "k2", Messages: []string{"m1061"}, RuleTier: connector.TierAction, Title: "示例结构事件二"},
	}})
	h.collectInbox(context.Background(), roundPoll)
	h.waitGrouping()

	var messages []string
	for _, a := range g.appends {
		if a.Event != it.ID {
			t.Fatalf("append to another event: %+v", a)
		}
		messages = append(messages, a.Messages...)
	}
	if !slices.Equal(messages, []string{"m1060", "m1061"}) {
		t.Fatalf("appended messages %v", messages)
	}
	if len(h.items) != 2 || it.Title != "示例 A 方案评审" || it.Summary != "等你定时间" ||
		it.Count != 3 || it.Last != "1061" || string(it.Meta) != `{"messages":["m1051","m1060","m1061"]}` {
		t.Fatalf("joined event %+v, items %v", it, h.items)
	}
}

// A matching mute keeps a joined done event done and adds no reopened entry.
func TestInboxGroupDMFallbackNewMutedDoneStaysDone(t *testing.T) {
	g, h, open, done := groupDMJoinFixture(t, connector.GroupFallbackResult{
		New: []connector.GroupNew{{Key: "k1", Messages: []string{"m1060", "m1061"}, RuleTier: connector.TierAction}},
	})
	now := time.Now()
	open.UpdatedAt = now.Add(-time.Hour)
	done.UpdatedAt = now.Add(-30 * time.Minute)
	done.Summary, done.Read = "示例原总结", true
	h.mutes = []InboxMute{{ID: "m1", Source: "lark", Tag: connector.TagChat, Value: "F1", Name: "示例对话"}}
	h.collectInbox(context.Background(), roundPoll)
	h.waitGrouping()

	if len(g.appends) != 1 || g.appends[0].Event != done.ID {
		t.Fatalf("appends %+v", g.appends)
	}
	if done.open() || done.DoneBy != "user" || !done.Read || done.Title != "示例上周的发布" || done.Summary != "示例原总结" ||
		done.Tier != TierAction || done.Reason != "按规则" || done.Count != 3 || done.Last != "1061" ||
		string(done.Meta) != `{"messages":["m900","m1060","m1061"]}` {
		t.Fatalf("muted event %+v", done)
	}
	kinds := chainKinds(done)
	if !slices.Contains(kinds, ChainReceived) || slices.Contains(kinds, ChainReopened) {
		t.Fatalf("chain %v", kinds)
	}
	if len(h.items) != 2 || h.items["lark:F1:1060"] != nil {
		t.Fatalf("the muted join opened another event: %v", h.items)
	}
}

// Fallback validation accepts a direct assignment to any supplied done candidate, independently of the direct-chat
// fallback-new rewrite. Its messages follow the same default reopen path and monotonic fallback tier floor.
func TestInboxGroupFallbackAssignsDoneEvent(t *testing.T) {
	g := &groupLark{batch: groupBatch(), placed: map[string]bool{}, ruleTier: TierAction, fallback: connector.GroupFallbackResult{
		Assign: []connector.GroupAssign{{Message: "m1060", Event: "lark:F1:900"}, {Message: "m1061", Event: "lark:F1:900"}}}}
	h, _ := groupHub(t, g, nil)
	it := h.items["lark:F1:900"]
	it.Count, it.Read = 1, true
	it.Summary, it.Reason, it.TriagedBy = "示例原总结", "示例原理由", "model"
	h.collectInbox(context.Background(), roundPoll)
	h.waitGrouping()

	if len(g.fallbacks) != 1 || len(g.fallbacks[0].Events) != 2 ||
		g.fallbacks[0].Events[0].Done || !g.fallbacks[0].Events[1].Done || g.fallbacks[0].Events[1].ID != it.ID {
		t.Fatalf("fallback candidates %+v", g.fallbacks)
	}
	if len(g.appends) != 1 || g.appends[0].Event != it.ID ||
		!slices.Equal(g.appends[0].Messages, []string{"m1060", "m1061"}) {
		t.Fatalf("appends %+v", g.appends)
	}
	if !it.open() || it.DoneBy != "" || it.Read || it.Title != "示例上周的发布" || it.Summary != "示例原总结" ||
		it.Tier != TierAction || it.Reason != "按规则" || it.TriagedBy != "model" || it.Count != 3 || it.Last != "1061" {
		t.Fatalf("reopened event %+v", it)
	}
	kinds := chainKinds(it)
	if len(kinds) != 3 || kinds[0] != ChainReceived || kinds[1] != ChainReopened || kinds[2] != ChainTriaged {
		t.Fatalf("chain %v", kinds)
	}
	if len(h.items) != 2 || h.items["lark:F1:1060"] != nil {
		t.Fatalf("the assignment opened another event: %v", h.items)
	}
}

// Rewriting never lowers an existing tier. Noise is the lowest tier, so even an action rule leaves a noise target alone;
// when the tier does not rise, the original reason, triager and urgency all survive.
func TestInboxGroupDMFallbackNewNeverDowngradesTier(t *testing.T) {
	for _, tc := range []struct {
		name, existing, rule string
		urgent               bool
	}{
		{name: "higher existing tier", existing: TierAction, rule: TierFYI, urgent: true},
		{name: "existing noise", existing: TierNoise, rule: TierAction},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, h, it, _ := groupDMJoinFixture(t, connector.GroupFallbackResult{
				New: []connector.GroupNew{{Key: "k1", Messages: []string{"m1060", "m1061"}, RuleTier: connector.Tier(tc.rule)}},
			})
			it.Tier, it.Reason, it.Urgent = tc.existing, "示例原理由", tc.urgent
			h.collectInbox(context.Background(), roundPoll)
			h.waitGrouping()

			if len(g.appends) != 1 || g.appends[0].Event != it.ID {
				t.Fatalf("appends %+v", g.appends)
			}
			if it.Tier != tc.existing || it.Reason != "示例原理由" || it.TriagedBy != "model" || it.Urgent != tc.urgent ||
				it.Title != "示例 A 方案评审" || it.Summary != "等你定时间" || it.Count != 3 || it.Last != "1061" {
				t.Fatalf("joined event %+v", it)
			}
			if len(h.items) != 2 || h.items["lark:F1:1060"] != nil {
				t.Fatalf("the rewrite opened another event: %v", h.items)
			}
		})
	}
}

// The events tool's quotas never hide an open event: ten open events stay ten when many done ones are eligible too, and
// the done side fills its own six slots from the newest eligible ones, not from slots the open side left over.
func TestInboxGroupEventsOpenQuotaSurvivesManyDone(t *testing.T) {
	h, _ := admitHub(t, nil)
	now := time.Now()
	for i := range 10 {
		addGroupCandidate(h, fmt.Sprintf("open-%02d", i), "示例", now.Add(-time.Duration(i)*time.Minute), false)
	}
	for i := range 12 {
		at := now.Add(-24*time.Hour - time.Duration(i)*time.Minute)
		addGroupCandidate(h, fmt.Sprintf("done-%02d", i), "示例", at, true)
	}
	got := h.groupEvents("lark", "chat:F1", "")
	want := make([]string, 0, 10+6)
	for i := range 10 {
		want = append(want, fmt.Sprintf("open-%02d", i))
	}
	for i := range 6 {
		want = append(want, fmt.Sprintf("done-%02d", i))
	}
	if ids := groupCandidateIDs(got); !slices.Equal(ids, want) {
		t.Fatalf("candidates %v, want %v", ids, want)
	}
}

type inboxImmediateRetryClock struct{ inboxClock }

func (inboxImmediateRetryClock) After(time.Duration) <-chan time.Time {
	ch := make(chan time.Time)
	close(ch)
	return ch
}

// WaitForGroups waits for the admitted batches to finish. The caller must stop
// admitting batches first.
func (d *Domain) WaitForGroups() { d.groups.wg.Wait() }
