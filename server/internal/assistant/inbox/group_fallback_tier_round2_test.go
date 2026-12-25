package inbox

import (
	"context"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/connector"
)

// Fallback rises must bypass noteTriaged's same-text dedup, but model-driven reopens retain their existing chain
// semantics. In particular, a model reopen that returns to the tier of the latest triaged entry does not add a duplicate.
func TestInboxGroupFallbackTierRound2ModelReopenKeepsTriageDedup(t *testing.T) {
	g := &groupLark{placed: map[string]bool{}, ruleTier: TierFYI}
	h, _ := groupHub(t, g, nil)
	it := h.items["lark:F1:900"]
	it.Count, it.Read = 1, true
	it.Tier, it.Reason = TierAction, "Earlier model action"
	it.Chain = []InboxChainEntry{{ID: "c1", Kind: ChainReceived, Text: "Received"}}
	it.ChainSeq = 1
	h.noteTriaged(it)
	it.Tier, it.Reason = TierFYI, "Conversation moved this to FYI"
	it.Chain = append(it.Chain, InboxChainEntry{Kind: ChainConcluded, Text: "Concluded"})
	before := fallbackTierKindCount(it, ChainTriaged)
	if before != 1 {
		t.Fatalf("fixture has %d earlier triaged entries, want 1", before)
	}

	messages := []string{"m1060", "m1061"}
	thing, err := g.GroupAppend(context.Background(), connector.GroupAppend{
		Thread: it.Group.Thread, Event: it.ID, Meta: it.Meta, Messages: messages,
	})
	if err != nil {
		t.Fatal(err)
	}
	planned := Assignment{
		Existing: it.ID, Messages: messages,
		Title: "Model reopen title", Summary: "Model reopen summary", Tier: TierAction, Reason: "Model reopen reason",
	}
	if got := h.putEvent(sourceOf(g), it.Group.Thread, planned, thing, true); got != it {
		t.Fatalf("putEvent returned %p, want the existing event %p", got, it)
	}

	if !it.open() || it.Tier != TierAction || it.Reason != "Model reopen reason" || it.TriagedBy != "model" {
		t.Fatalf("model reopen did not apply its triage: %+v", it)
	}
	if got := fallbackTierKindCount(it, ChainTriaged); got != before {
		t.Fatalf("model reopen added %d duplicate triaged entries; chain %v", got-before, chainKinds(it))
	}
}
