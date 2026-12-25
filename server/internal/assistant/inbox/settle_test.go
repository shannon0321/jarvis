package inbox

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/inbox/feishu"
	"github.com/shannon0321/jarvis/server/internal/connector"
)

// settleLark is the Lark plugin's connector as the handled-elsewhere pass reads it: messages_around answers what the
// test set, and the calls are kept.
type settleLark struct {
	groupLark
	mu     sync.Mutex
	answer string
	asks   []connector.GroupToolCall
}

func (c *settleLark) GroupTool(_ context.Context, call connector.GroupToolCall) (json.RawMessage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asks = append(c.asks, call)
	return json.RawMessage(c.answer), nil
}

func (c *settleLark) set(answer string) {
	c.mu.Lock()
	c.answer = answer
	c.mu.Unlock()
}

type settlementTest struct {
	*inboxHub
	now time.Time
}

// settleHub is a hub with the connector and one open "Needs you" event of chat F1 (group or direct),
// whose messages are m1051 (position 1051, its newest from someone else) and m1050.
func settleHub(t *testing.T, c *settleLark, group bool) (*settlementTest, *InboxItem) {
	t.Helper()
	h, _ := admitHub(t, nil, c)
	if err := h.Ready(context.Background()); err != nil {
		t.Fatal(err)
	}
	kind := KindDM
	if group {
		kind = KindGroup
	}
	it := &InboxItem{ID: "lark:F1:1050", Source: "lark", Kind: kind, Title: "示例：问部署时间", Summary: "丙问什么时候部署", Tier: TierAction,
		Reason: "示例", Context: "示例：丙：什么时候部署？", Last: "1051", TriagedAt: "1051", TriagedBy: "model", UpdatedAt: time.Now(),
		Group: &InboxGroup{Connector: "lark", Thread: "chat:F1"},
		Lark:  &InboxLark{AccountID: 1, FeedID: "F1", IsGroup: group, StartPosition: "1050", ReplyTo: "m1051"}}
	h.mu.Lock()
	h.items[it.ID] = it
	h.mu.Unlock()
	test := &settlementTest{inboxHub: h, now: time.Now()}
	h.feishu = feishu.New(settlementBook{h.Domain}, func() time.Time { return test.now }, t.Logf)
	return test, it
}

func (h *settlementTest) settleAndWait(after time.Duration) {
	h.now = h.now.Add(after)
	if done := h.Settle(context.Background()); done != nil {
		<-done
	}
}

// The owner's own message after the event in a direct chat files it as replied, with zero model calls; reopened by
// hand, the same message never files it again, and a newer one does.
func TestInboxSettleDirectReply(t *testing.T) {
	c := &settleLark{groupLark: groupLark{placed: map[string]bool{}}}
	c.set(`{"messages":[{"id":"m1050","pos":"1050","sender":"丙","text":"示例：在吗"},{"id":"m1051","pos":"1051","sender":"丙","text":"示例：什么时候部署？"},
		{"id":"m1052","pos":"1052","sender":"我","text":"示例：下午三点","mine":true}]}`)
	h, it := settleHub(t, c, false)
	h.settleAndWait(time.Minute)

	if it.open() || it.DoneBy != "replied" || it.SettledOf != "1052" {
		t.Fatalf("item %+v", it)
	}
	last := it.Chain[len(it.Chain)-1]
	if last.Kind != ChainSelfReplied || last.Link == nil || last.Link.Position != "1052" || last.Via != "lark" {
		t.Fatalf("chain entry %+v", last)
	}
	if !h.st.saved(it.ID) {
		t.Fatal("not saved")
	}
	if len(c.asks) != 1 || c.asks[0].Name != connector.GroupMessagesAround || c.asks[0].Thread != "chat:F1" || !strings.Contains(string(c.asks[0].Args), `"message":"m1051"`) {
		t.Fatalf("asks %+v", c.asks)
	}

	// Reopened by hand: the same reply doesn't file it again.
	h.mu.Lock()
	it.DoneAt, it.DoneBy = nil, ""
	h.mu.Unlock()
	h.settleAndWait(20 * time.Minute)
	if !it.open() {
		t.Fatalf("filed again on the same reply: %+v", it)
	}
	// A newer message of the owner's does.
	c.set(`{"messages":[{"id":"m1051","pos":"1051","sender":"丙","text":"示例：什么时候部署？"},{"id":"m1052","pos":"1052","sender":"我","text":"示例：下午三点","mine":true},
		{"id":"m1053","pos":"1053","sender":"我","text":"示例：已经部署了","mine":true}]}`)
	h.settleAndWait(20 * time.Minute)
	if it.open() || it.DoneBy != "replied" || it.SettledOf != "1053" {
		t.Fatalf("after a newer reply: %+v", it)
	}
}

// In a group, the owner's message quoting the event's is a reply (pure rule, zero model calls); anything ambiguous stays open.
func TestInboxSettleGroup(t *testing.T) {
	for _, tc := range []struct {
		name, answer string
		doneBy       string
		change       func(*InboxItem)
	}{
		{"quoted", `{"messages":[{"id":"m1051","pos":"1051","sender":"丙","text":"示例：什么时候部署？"},
			{"id":"m1060","pos":"1060","sender":"我","text":"示例：下午","reply_to":"m1051","mine":true}]}`, "replied", nil},
		{"unquoted stays open", `{"messages":[{"id":"m1051","pos":"1051","sender":"丙","text":"示例：什么时候部署？"},
			{"id":"m1060","pos":"1060","sender":"我","text":"示例：午饭吃啥","mine":true}]}`, "", nil},
		{"nothing after", `{"messages":[{"id":"m1050","pos":"1050","sender":"丙","text":"示例：在吗"},
			{"id":"m1051","pos":"1051","sender":"丙","text":"示例：什么时候部署？"}]}`, "", nil},
		{"cut answer", `{"messages":[{"id":"m1051","pos":"1051","sender":"丙","text":"示例：什么时候部署？"},{"id":"m1060","pos":"1060","sender":"我","text":"示例`, "", nil},
		// The event's context names its messages: a quote of another event's message between them is not a reply to it.
		{"quotes another event", `{"messages":[{"id":"m1045","pos":"1045","sender":"丁","text":"示例：另一件事"},{"id":"m1051","pos":"1051","sender":"丙","text":"示例：什么时候部署？"},
			{"id":"m1060","pos":"1060","sender":"我","text":"示例：好","reply_to":"m1045","mine":true}]}`, "",
			func(it *InboxItem) {
				it.Lark.StartPosition = "1040"
				it.Context = "飞书群「示例」里的一件事：\n[11-10 09:00] 丙：示例：在吗 (id=m1040)\n[11-10 09:05] 丙：示例：什么时候部署？ (id=m1051)"
			}},
		{"quotes the event", `{"messages":[{"id":"m1040","pos":"1040","sender":"丙","text":"示例：在吗"},{"id":"m1051","pos":"1051","sender":"丙","text":"示例：什么时候部署？"},
			{"id":"m1060","pos":"1060","sender":"我","text":"示例：好","reply_to":"m1040","mine":true}]}`, "replied",
			func(it *InboxItem) {
				it.Lark.StartPosition = "1040"
				it.Context = "飞书群「示例」里的一件事：\n[11-10 09:00] 丙：示例：在吗 (id=m1040)\n[11-10 09:05] 丙：示例：什么时候部署？ (id=m1051)"
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &settleLark{groupLark: groupLark{placed: map[string]bool{}}}
			c.set(tc.answer)
			h, it := settleHub(t, c, true)
			if tc.change != nil {
				tc.change(it)
			}
			h.settleAndWait(time.Minute)
			if tc.doneBy == "" {
				if !it.open() {
					t.Fatalf("filed: %+v", it)
				}
				return
			}
			if it.open() || it.DoneBy != tc.doneBy {
				t.Fatalf("item %+v", it)
			}
		})
	}
}

// What the pass leaves alone: FYI, one with no anchor, one asked about recently.
func TestInboxSettleSkips(t *testing.T) {
	c := &settleLark{groupLark: groupLark{placed: map[string]bool{}}}
	c.set(`{"messages":[{"id":"m1052","pos":"1052","sender":"我","text":"示例：好","mine":true}]}`)
	h, it := settleHub(t, c, false)
	for _, change := range []func(*InboxItem){
		func(it *InboxItem) { it.Tier = TierFYI },
		func(it *InboxItem) { it.Lark.ReplyTo = "" },
		func(it *InboxItem) { it.Group = nil },
	} {
		h.mu.Lock()
		saved := *it
		lark := *it.Lark
		change(it)
		h.mu.Unlock()
		h.settleAndWait(time.Minute)
		h.mu.Lock()
		if !it.open() {
			t.Fatalf("filed: %+v", it)
		}
		*it = saved
		it.Lark = &lark
		h.mu.Unlock()
	}
	if len(c.asks) != 0 {
		t.Fatalf("asked %d times", len(c.asks))
	}
	// Asked once, the item isn't asked again within settleEvery.
	h.settleAndWait(time.Minute)
	c.set(`{"messages":[]}`)
	h.mu.Lock()
	it.DoneAt, it.DoneBy = nil, ""
	h.mu.Unlock()
	h.settleAndWait(time.Minute)
	if len(c.asks) != 1 {
		t.Fatalf("asked %d times, want 1", len(c.asks))
	}
}

// Pure-rule edge cases: after a hand reopen, a newer non-owner message doesn't file on the old reply; in a direct chat
// with another open event in between, the owner's message stays open; a recalled message counts for nothing.
func TestInboxSettleReviewCases(t *testing.T) {
	t.Run("reopened, newer message from the other side", func(t *testing.T) {
		c := &settleLark{groupLark: groupLark{placed: map[string]bool{}}}
		c.set(`{"messages":[{"id":"m1051","pos":"1051","sender":"丙","text":"示例：什么时候部署？"},{"id":"m1052","pos":"1052","sender":"我","text":"示例：下午","mine":true},
			{"id":"m1053","pos":"1053","sender":"丙","text":"示例：好的，那我等你"}]}`)
		h, it := settleHub(t, c, false)
		h.mu.Lock()
		it.SettledOf = "1052" // filed on the reply, then reopened by hand
		h.mu.Unlock()
		h.settleAndWait(time.Minute)
		if !it.open() {
			t.Fatalf("filed unexpectedly: %+v", it)
		}
	})
	t.Run("direct chat, another open event in between", func(t *testing.T) {
		c := &settleLark{groupLark: groupLark{placed: map[string]bool{}}}
		c.set(`{"messages":[{"id":"m1051","pos":"1051","sender":"丙","text":"示例：什么时候部署？"},{"id":"m1055","pos":"1055","sender":"丙","text":"示例：另外，周报呢"},
			{"id":"m1056","pos":"1056","sender":"我","text":"示例：周报晚点发","mine":true}]}`)
		h, it := settleHub(t, c, false)
		h.mu.Lock()
		h.items["lark:F1:1055"] = &InboxItem{ID: "lark:F1:1055", Source: "lark", Kind: KindDM, Tier: TierFYI, Last: "1055",
			Group: &InboxGroup{Connector: "lark", Thread: "chat:F1"}, Lark: &InboxLark{FeedID: "F1", ReplyTo: "m1055"}}
		h.mu.Unlock()
		h.settleAndWait(time.Minute)
		if !it.open() {
			t.Fatalf("filed despite ambiguous intervening event: %+v", it)
		}
	})
	t.Run("recalled", func(t *testing.T) {
		c := &settleLark{groupLark: groupLark{placed: map[string]bool{}}}
		c.set(`{"messages":[{"id":"m1051","pos":"1051","sender":"丙","text":"示例：什么时候部署？"},{"id":"m1052","pos":"1052","sender":"我","text":"(撤回了一条消息)","mine":true}]}`)
		h, it := settleHub(t, c, false)
		h.settleAndWait(time.Minute)
		if !it.open() {
			t.Fatalf("recalled message filed item: %+v", it)
		}
	})
}

// What the manager filed an event on counts as the connector's reply report at or before that position: reopened by
// hand, a repeated report doesn't file it again; a report at a newer position, or mail / to-do evidence, doesn't count.
func TestGroupStateHasSelfReplyReadsSettledOf(t *testing.T) {
	it := &InboxItem{SettledOf: "1052"}
	if !groupStateHasSelfReply(it, "1051") || !groupStateHasSelfReply(it, "1052") || groupStateHasSelfReply(it, "1053") {
		t.Fatal("conversation evidence")
	}
	for _, ev := range []string{"todo:t1", "mail:7", ""} {
		if groupStateHasSelfReply(&InboxItem{SettledOf: ev}, "1") {
			t.Fatalf("%q counted", ev)
		}
	}
}
