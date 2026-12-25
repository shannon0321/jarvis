package inbox

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/connector"
)

func groupItem(id, feed, sender string, tier string) *InboxItem {
	return &InboxItem{ID: id, Source: "lark", Kind: KindGroup, Title: "示例项目群", Sender: "示例同事", Tier: tier, Reason: "模型的理由",
		Summary: "模型的摘要", Last: "2", TriagedAt: "2", Context: "示例同事：今天发版吗？", UpdatedAt: time.Now(),
		Lark: &InboxLark{FeedID: feed, IsGroup: true, SenderID: sender}}
}

// setPolicyFor keeps policy p with the others and gives it to the inbox: the policies are read when the inbox loads
// (loadInboxPolicies), and an inbox loaded already has it too.
func setPolicyFor(t *testing.T, h *inboxHub, p InboxPolicy) {
	t.Helper()
	h.mu.Lock()
	h.policies = append(h.policies, p)
	kept := slices.Clone(h.policies)
	h.mu.Unlock()
	if err := h.st.PutSetting(context.Background(), inboxPoliciesKey, kept); err != nil {
		t.Fatal(err)
	}
}

// The most specific policy wins: a sender's over its chat's; a policy of another source or value does not apply.
func TestPolicyOfPrecedence(t *testing.T) {
	h := muteHub(t)
	it := groupItem("lark:f1:2", "f1", "u1", TierFYI)
	setPolicyFor(t, h, InboxPolicy{Source: "lark", Tag: "chat", Value: "f1", Name: "示例项目群", Tier: TierNoise})
	setPolicyFor(t, h, InboxPolicy{Source: "mail", Tag: "sender", Value: "u1", Tier: TierAction})
	b := h.Domain
	b.mu.Lock()
	if p := b.policyOf(it); p == nil || p.Tag != "chat" {
		t.Fatalf("chat policy: %+v", p)
	}
	b.mu.Unlock()
	setPolicyFor(t, h, InboxPolicy{Source: "lark", Tag: "sender", Value: "u1", Name: "示例同事", Tier: TierAction})
	b.mu.Lock()
	defer b.mu.Unlock()
	if p := b.policyOf(it); p == nil || p.Tag != "sender" || p.Tier != TierAction {
		t.Fatalf("sender policy: %+v", p)
	}
	if p := b.policyOf(groupItem("x", "f2", "u2", TierFYI)); p != nil {
		t.Fatalf("another chat got %+v", p)
	}
}

// The kept policies load when the inbox starts, without one that sets no tier (older settings hold Twin-only ones),
// and an item a policy covers gets its tier: the reason says so, the summary stays, urgency goes with Needs you.
func TestKeptPoliciesLoadAtStart(t *testing.T) {
	h := muteHub(t)
	ctx := context.Background()
	kept := []InboxPolicy{
		{ID: "p1", Source: "lark", Tag: connector.TagChat, Value: "f1", Name: "示例项目群", Tier: TierFYI},
		{ID: "p2", Source: "lark", Tag: connector.TagChat, Value: "f2", Name: "另一个群"},
	}
	if err := h.st.PutSetting(ctx, inboxPoliciesKey, kept); err != nil {
		t.Fatal(err)
	}
	h2 := newTestInbox(testOptions{Hub: h.in, Store: func() Store { return h.st }, Logf: testLogf(t)})
	h2.Ready(ctx)
	h2.mu.Lock()
	defer h2.mu.Unlock()
	if len(h2.policies) != 1 || h2.policies[0].ID != "p1" {
		t.Fatalf("kept policies after a start: %+v", h2.policies)
	}
	a := groupItem("a", "f1", "u1", TierAction)
	a.Urgent = true
	if !h2.applyPolicyTier(a) || a.Tier != TierFYI || a.Reason != "按你的规则：示例项目群" || a.Summary != "模型的摘要" || a.Urgent {
		t.Fatalf("covered item: %+v", a)
	}
	if other := groupItem("o", "f2", "u2", TierAction); h2.applyPolicyTier(other) || other.Tier != TierAction {
		t.Fatalf("a policy without a tier changed an item: %+v", other)
	}
}

// User policy overrides deterministic rule triage with zero model calls.
func TestPolicyOverridesTriage(t *testing.T) {
	model, calls := captureModel(t, `{"tier":"fyi","summary":"示例同事问发版","reason":"群聊闲谈"}`)
	h, _ := admitHub(t, model)
	it := groupItem("lark:f1:3", "f1", "u1", "")
	it.Last, it.TriagedAt, it.Reason, it.Summary = "3", "", "", ""
	h.items[it.ID] = it
	setPolicyFor(t, h, InboxPolicy{Source: "lark", Tag: "sender", Value: "u1", Name: "示例同事", Tier: TierAction})
	h.triageInbox(context.Background())
	if it.Tier != TierAction || it.Reason != "按你的规则：示例同事" || it.TriagedAt != "3" {
		t.Fatalf("triaged: %+v", it)
	}
	if len(calls()) != 0 {
		t.Fatalf("unexpected model calls: %d", len(calls()))
	}
}
