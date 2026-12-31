package inbox

import (
	"context"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// sortingConsumers decide as plan says, and owe no delivery.
type sortingConsumers struct {
	plan managerstore.InboxPlan
	seen int
}

func (c *sortingConsumers) Received(assistantwire.InboxEvent, func(string, time.Duration) bool) managerstore.InboxPlan {
	c.seen++
	return c.plan
}

// sorted asserts the tier and reason of the one item, and how many versions the rules have judged.
func sorted(t *testing.T, h *inboxHub, c *sortingConsumers, step, tier, reason string, versions int) {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.items) != 1 {
		t.Fatalf("%s: %d items", step, len(h.items))
	}
	for _, it := range h.items {
		if it.Tier != tier || it.Reason != reason || c.seen != versions {
			t.Fatalf("%s: tier %q reason %q, %d versions judged", step, it.Tier, it.Reason, c.seen)
		}
	}
}

// A version a rule sorted keeps the rule's tier and note when its connector reports it again with a tier of its own. A
// new version is tiered by the connector anew, and judged by the rules again.
func TestARuleSortedVersionOutlastsAReReport(t *testing.T) {
	ctx := context.Background()
	h := muteHub(t)
	c := &sortingConsumers{plan: managerstore.InboxPlan{Tier: TierNoise, Note: "Dependency bumps"}}
	h.deps.Consumers = c
	now := time.Now()
	conn := &inboxConnector{things: []connector.InboxThing{thing("a", now.Add(-time.Hour))}}
	h.addConnector(conn, false)
	h.collectInbox(ctx, roundPoll)
	sorted(t, h, c, "arrived", TierNoise, "Dependency bumps", 1)
	// Who sorted it reads as before (the response boundary translates "By rule" by it), and no listing shows the mark.
	h.mu.Lock()
	for _, it := range h.items {
		if it.TriagedBy != "rules" || it.listed().RuleOf != "" || !it.tiered() {
			t.Fatalf("marks: %q %q", it.TriagedBy, it.listed().RuleOf)
		}
	}
	h.mu.Unlock()
	h.collectInbox(ctx, roundPoll)
	sorted(t, h, c, "reported again", TierNoise, "Dependency bumps", 1)
	conn.things[0].Tier, conn.things[0].Why = connector.TierFYI, "Team"
	h.collectInbox(ctx, roundPoll)
	sorted(t, h, c, "re-tiered by the connector", TierNoise, "Dependency bumps", 1)

	c.plan = managerstore.InboxPlan{} // the rules no longer take it
	conn.things = []connector.InboxThing{thing("b", now)}
	h.collectInbox(ctx, roundPoll)
	sorted(t, h, c, "a new version", TierAction, "", 2)
	conn.things[0].Tier, conn.things[0].Why = connector.TierFYI, "Team"
	h.collectInbox(ctx, roundPoll)
	sorted(t, h, c, "a version no rule sorted, re-tiered", TierFYI, "Team", 2)

	c.plan = managerstore.InboxPlan{Note: "Watch this one"}
	conn.things = []connector.InboxThing{thing("c", now.Add(time.Second))}
	h.collectInbox(ctx, roundPoll)
	sorted(t, h, c, "a version a rule only noted", TierAction, "Watch this one", 3)
	h.collectInbox(ctx, roundPoll)
	sorted(t, h, c, "the note stays", TierAction, "Watch this one", 3)

	c.plan = managerstore.InboxPlan{Tier: TierNoise}
	conn.things = []connector.InboxThing{thing("d", now.Add(2*time.Second))}
	h.collectInbox(ctx, roundPoll)
	sorted(t, h, c, "a rule takes the new version", TierNoise, h.byRules(), 4)
}

// The migrated chat sources re-tier the same version as their rules change; a version the owner's rule sorted keeps it.
func TestARuleSortedChatOutlastsAReReport(t *testing.T) {
	ctx := context.Background()
	h := muteHub(t)
	p := &extensionLark{}
	h.addConnector(p, false)
	c := &sortingConsumers{plan: managerstore.InboxPlan{Tier: TierNoise, Note: "Alerts"}}
	h.deps.Consumers = c
	now := time.Now()
	move := func(last string, at time.Time) []connector.InboxThing {
		return []connector.InboxThing{{Thread: "chat:10", Kind: KindDM, Title: "Alice", Preview: "disk alert", At: at, Last: last,
			Tier: connector.TierAction, Why: "Needs you", Extra: &connector.ThingExtra{Source: "lark", Account: "feishu", AccountName: "Chat",
				LegacyID: "lark:10:5", Count: 1, StartedAt: now, Lark: rawJSON(InboxLark{AccountID: 1, FeedID: "10", StartPosition: "5"})}}}
	}
	p.things = move("5", now)
	h.collectInbox(ctx, roundPoll)
	sorted(t, h, c, "arrived", TierNoise, "Alerts", 1)
	p.things[0].Tier, p.things[0].Why = connector.TierFYI, "Unmuted"
	h.collectInbox(ctx, roundPoll)
	sorted(t, h, c, "re-tiered by the source", TierNoise, "Alerts", 1)

	c.plan = managerstore.InboxPlan{}
	p.things = move("6", now.Add(time.Minute))
	h.collectInbox(ctx, roundPoll)
	sorted(t, h, c, "a new message", TierAction, "Needs you", 2)
	p.things[0].Tier, p.things[0].Why = connector.TierFYI, "Unmuted"
	h.collectInbox(ctx, roundPoll)
	sorted(t, h, c, "a message no rule sorted, re-tiered", TierFYI, "Unmuted", 2)
}

// An @me in Lark addresses the owner, as a push's addressed_to says it, so a rule names it once for both.
func TestAnAtMeAddressesTheOwner(t *testing.T) {
	it := &InboxItem{ID: "lark:1", Source: "lark", Lark: &InboxLark{IsGroup: true, AtMe: true}}
	if ev := connectorEvent(it, time.Time{}); ev.AddressedTo != "owner" || ev.ChannelKind != "im_group" {
		t.Fatalf("%+v", ev)
	}
	it.Lark.AtMe, it.Lark.AtAll = false, true
	if ev := connectorEvent(it, time.Time{}); ev.AddressedTo != "" {
		t.Fatalf("an @all: %+v", ev)
	}
}
