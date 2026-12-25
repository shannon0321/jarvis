package conversation

import (
	"strings"
	"testing"
	"time"
)

// The owner's words go free once per quoted message and target, whatever the rate and the sender's hop; the same
// quote to the same target again counts as any message.
func TestRelayQuoteFreeOncePerTarget(t *testing.T) {
	t.Parallel()
	var rates RelayRates
	now := time.Date(2026, time.January, 1, 12, 0, 0, 0, time.UTC)
	waiting := func() int { return 0 }
	for range relayPairMax {
		if _, err := rates.Admit(RelayRoute{}, "a", "b", now, RelayChain{}, waiting); err != nil {
			t.Fatal(err)
		}
	}
	chain := RelayChain{Hop: RelayMaxHops, At: now}
	quoted := RelayRoute{Quote: "owner/m1", Queue: true}
	a, err := rates.Admit(quoted, "a", "b", now, chain, waiting)
	if err != nil || !a.Free || a.Hop != 1 || !a.Due.IsZero() {
		t.Fatalf("the owner's words past the rate and the hops: %+v, %v (want free at hop 1)", a, err)
	}
	if _, err := rates.Admit(quoted, "a", "b", now, chain, waiting); err == nil || !strings.Contains(err.Error(), "hop 4") {
		t.Fatalf("the same quote again was not counted: %v", err)
	}
	chain = RelayChain{}
	a, err = rates.Admit(quoted, "a", "b", now, chain, waiting)
	if err != nil || a.Free || a.Due.IsZero() {
		t.Fatalf("the same quote again past the rate: %+v, %v (want counted and queued)", a, err)
	}
	if a, err := rates.Admit(quoted, "a", "c", now, chain, waiting); err != nil || !a.Free {
		t.Fatalf("the quote to another conversation: %+v, %v (want free)", a, err)
	}
}
