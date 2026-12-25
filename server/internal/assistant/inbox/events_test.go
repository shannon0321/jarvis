package inbox

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// larkDM is the Feishu plugin's thing for a private chat with new messages from Alice: last is the newest position,
// lines the context's message lines (as the plugin writes them).
func larkDM(feed, start, last string, count int, at time.Time, lines ...string) connector.InboxThing {
	block, _ := json.Marshal(InboxLark{AccountID: 1, FeedID: feed, StartPosition: start})
	ctx := "飞书私聊（Alice）的新消息："
	for _, l := range lines {
		ctx += "\n[11-05 10:00] Alice：" + l
	}
	return connector.InboxThing{Thread: "chat:" + feed, Kind: KindDM, Title: "Alice", Sender: "Alice", Preview: lines[len(lines)-1],
		Context: ctx, At: at, Last: last, Extra: &connector.ThingExtra{Source: "lark", Account: "feishu", AccountName: "飞书",
			Count: count, RuleTier: TierAction, Lark: block}}
}

func chainKinds(it *InboxItem) []string {
	var out []string
	for _, e := range it.Chain {
		out = append(out, e.Kind)
	}
	return out
}

func larkItem(h *inboxHub, feed string) *InboxItem {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, it := range h.items {
		if it.Lark != nil && it.Lark.FeedID == feed && it.open() {
			return it
		}
	}
	return nil
}

// A Feishu DM from arrival to the reply: one received entry a batch (how many, who, the messages, where the batch
// starts), rule triage with its tier and reason, the second batch, the reply sent.
func TestInboxChainFromArrivalToReply(t *testing.T) {
	ctx := context.Background()
	lark := &extensionLark{}
	h, _ := admitHub(t, nil, lark)
	now := time.Now().Add(-time.Minute)
	lark.things = []connector.InboxThing{larkDM("f1", "100", "102", 3, now, "在吗", "客户催报价了", "周五前能给报价吗？")}
	h.collectInbox(ctx, roundPoll)
	it := larkItem(h, "f1")
	if it == nil {
		t.Fatal("no item")
	}
	h.mu.Lock()
	got := it.listed()
	h.mu.Unlock()
	if len(got.Chain) != 2 || got.Chain[0].Kind != ChainReceived || got.Chain[1].Kind != ChainTriaged {
		t.Fatalf("chain: %+v", got.Chain)
	}
	r := got.Chain[0]
	if r.Count != 3 || r.Sender != "Alice" || r.Text != "收到 3 条新消息 · Alice" || r.Link == nil || r.Link.Type != LinkSource ||
		r.Link.Position != "100" || len(r.Messages) != 3 || r.Messages[2].Text != "周五前能给报价吗？" || r.ID != "c1" {
		t.Fatalf("received: %+v", r)
	}
	if tr := got.Chain[1]; tr.Text != "分拣：需要你" || tr.Detail != "需要你 · 按规则" || tr.Link != nil {
		t.Fatalf("triaged: %+v", tr)
	}
	if got.Status != StatusAction {
		t.Fatalf("status %q", got.Status)
	}

	// Two more messages: one entry for the batch, starting after what was there.
	lark.things = []connector.InboxThing{larkDM("f1", "100", "104", 5, now.Add(30*time.Second), "在吗", "客户催报价了", "周五前能给报价吗？", "顺便", "合同也看下")}
	h.collectInbox(ctx, roundPoll)
	waitTriage(h)
	h.mu.Lock()
	kinds := chainKinds(it)
	second := it.Chain[2]
	h.mu.Unlock()
	if len(kinds) != 3 || kinds[2] != ChainReceived {
		t.Fatalf("after the second batch (same tier: no new triaged entry): %v", kinds)
	}
	if second.Count != 2 || second.Link.Position != "103" || len(second.Messages) != 2 || second.Messages[0].Text != "顺便" {
		t.Fatalf("second batch: %+v", second)
	}

	if _, err := h.reply(ctx, it.ID, "周四给你"); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	last := it.Chain[len(it.Chain)-1]
	if last.Kind != ChainSent || last.Text != "发了飞书消息" || last.Link == nil || last.Link.Position != "104" || it.DoneBy != "replied" {
		t.Fatalf("sent: %+v, done by %q", last, it.DoneBy)
	}
}

func waitTriage(h *inboxHub) {
	h.triaging.Lock()
	h.triaging.Unlock() //nolint:staticcheck // waiting for the pass
}

// A reply the user wrote in Feishu itself files the item and says so; reading elsewhere or filing records "Done".
func TestInboxChainSelfReplyAndDone(t *testing.T) {
	ctx := context.Background()
	lark := &extensionLark{}
	h, _ := admitHub(t, nil, lark)
	now := time.Now().Add(-time.Minute)
	lark.things = []connector.InboxThing{larkDM("f2", "1", "1", 1, now, "在吗")}
	h.collectInbox(ctx, roundPoll)
	it := larkItem(h, "f2")
	done := larkDM("f2", "1", "1", 1, now, "在吗")
	done.Done = connector.DoneReplied
	lark.things = []connector.InboxThing{done}
	h.collectInbox(ctx, roundPoll)
	h.mu.Lock()
	kinds, by, text := chainKinds(it), it.DoneBy, it.Chain[len(it.Chain)-1].Text
	h.mu.Unlock()
	if by != "replied" || kinds[len(kinds)-1] != ChainSelfReplied || text != "你在飞书里回复了" {
		t.Fatalf("self reply: by %q, %v %q", by, kinds, text)
	}

	lark.things = []connector.InboxThing{larkDM("f3", "1", "1", 1, now, "在吗")}
	h.collectInbox(ctx, roundPoll)
	other := larkItem(h, "f3")
	if _, err := h.SetDone(ctx, other.ID, true, false); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if e := other.Chain[len(other.Chain)-1]; e.Kind != ChainDone || e.Text != "你标了已处理" {
		t.Fatalf("done: %+v", e)
	}
}

// Items stored before chains list received and triaged from their fields, and keep them when something is added.
func TestInboxChainSynthesizedForOldItems(t *testing.T) {
	at := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	old := &InboxItem{ID: "mail:a:t:7", Source: "mail", Kind: KindMail, Title: "合同", Sender: "法务", Count: 2, Last: "8",
		StartedAt: at, UpdatedAt: at.Add(time.Hour), Tier: TierAction, Reason: "要你确认", Mail: &InboxMail{AccountID: "a", UIDs: []uint32{7, 8}}}
	c := old.listed()
	if len(c.Chain) != 2 || c.Chain[0].Text != "收到 2 封邮件 · 法务" || c.Chain[0].Link.UID != 7 || c.Chain[1].Detail != "需要你 · 要你确认" ||
		c.Status != StatusAction {
		t.Fatalf("synthesized: %+v status %q", c.Chain, c.Status)
	}
	b := newInbox()
	b.items[old.ID] = old
	b.noteSent(old, at.Add(2*time.Hour))
	if k := chainKinds(old); len(k) != 3 || k[0] != ChainReceived || k[1] != ChainTriaged || k[2] != ChainSent || old.Chain[2].ID != "c3" {
		t.Fatalf("kept: %v %+v", k, old.Chain)
	}
	if old.Chain[2].Link.UID != 8 {
		t.Fatalf("a mail reply answers the newest: %+v", old.Chain[2].Link)
	}
}

// A connector's item that grew out of another source's item relates the two, both ways.
func TestInboxRelatedAcrossAtoms(t *testing.T) {
	b := newInbox()
	mail := &InboxItem{ID: "mail:1", Source: "mail", Title: "评审材料", Mail: &InboxMail{AccountID: "a", Thread: "t"}}
	chat := &InboxItem{ID: "lark:1", Source: "lark", Title: "王五", Lark: &InboxLark{FeedID: "f"}}
	same := &InboxItem{ID: "lark:2", Source: "lark", Title: "王五", Lark: &InboxLark{FeedID: "f"}}
	b.items[mail.ID], b.items[chat.ID], b.items[same.ID] = mail, chat, same
	b.offerParent(chat, &InboxParent{Kind: ParentInbox, ID: mail.ID, By: ParentByConnector})
	if len(chat.Related) != 1 || chat.Related[0] != (InboxRelated{ID: "mail:1", Title: "评审材料", Source: "mail"}) || len(mail.Related) != 1 {
		t.Fatalf("related: %+v / %+v", chat.Related, mail.Related)
	}
	b.offerParent(same, &InboxParent{Kind: ParentInbox, ID: chat.ID, By: ParentByContinues})
	if len(same.Related) != 0 {
		t.Fatalf("the same atom is not related: %+v", same.Related)
	}
}

// The chain keeps the newest chainMax entries, their ids going on.
func TestInboxChainKeepsTheNewest(t *testing.T) {
	b := newInbox()
	it := &InboxItem{ID: "x", Lark: &InboxLark{FeedID: "f"}, Last: "1"}
	b.noteReceived(it, inboxSeen{}, nil)
	for range chainMax + 5 {
		b.noteSent(it, time.Now())
	}
	if len(it.Chain) != chainMax || it.Chain[len(it.Chain)-1].ID != "c56" {
		t.Fatalf("%d entries, last %s", len(it.Chain), it.Chain[len(it.Chain)-1].ID)
	}
	if i18n.T(i18n.En, "assistant-inbox_chain.received_from", i18n.Args{"count": 1, "sender": "A"}) != "1 new message · A" {
		t.Fatal("en plural")
	}
}

// A context line ends in the notes the plugin gives the AI ("(id=…)", with the message it replies to and its topic):
// the chain's messages are for people and leave them out; text in parentheses of its own stays.
func TestContextMessagesDropTheIDNote(t *testing.T) {
	ctx := "飞书群「Team」里的一件事：\n" +
		"[11-05 10:00] Alice：[Sticker] (id=om_1)\n" +
		"[11-05 10:01] Bob（@了我）：can you check this (today) (id=om_2, 回复 om_1)\n" +
		"[11-05 10:02] Alice：thread reply (id=om_3, 回复 om_2, 话题 om_0)\n" +
		"[11-05 10:03] Bob：no notes here (just text)"
	got := ContextMessages(ctx, 4)
	want := []InboxChainMessage{
		{Sender: "Alice", Text: "[Sticker]"},
		{Sender: "Bob", Text: "can you check this (today)"},
		{Sender: "Alice", Text: "thread reply"},
		{Sender: "Bob", Text: "no notes here (just text)"},
	}
	if len(got) != len(want) {
		t.Fatalf("messages: %+v", got)
	}
	for i := range want {
		if got[i].Sender != want[i].Sender || got[i].Text != want[i].Text {
			t.Fatalf("message %d: %+v, want %+v", i, got[i], want[i])
		}
	}
}
