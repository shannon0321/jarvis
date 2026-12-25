package gates

import (
	"strconv"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The proxy keeps at most gateGrantsMax live grants. A full store refuses new ones, all of a batch or none, and never
// drops a grant the phone confirmed to make room; an expired or used grant frees its place.
func TestGrantsRefuseNewGrantsWhenFull(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	p := NewGrants(func() time.Time { return now })
	card := proto.LarkLetThrough{Kind: proto.LarkThroughCard}
	write := func(i int) GateGrant {
		return GateGrant{Command: "ex", Call: Call{Method: "POST", Path: "/notes/" + strconv.Itoa(i)}, Through: card}
	}
	for i := range gateGrantsMax {
		if !p.Issue("s1", write(i)) {
			t.Fatalf("grant %d refused below the limit", i)
		}
	}
	if p.Issue("s1", write(gateGrantsMax)) || p.Len() != gateGrantsMax {
		t.Fatalf("a full store took another grant (%d held)", p.Len())
	}
	// The first grant confirmed is still there, and using it frees one place, not two.
	if _, ok := p.take(ProxyAddress{Command: "ex", Session: "s1"}, write(0).Call, nil, false); !ok {
		t.Fatal("the oldest confirmed grant was dropped")
	}
	if p.Issue("s1", write(gateGrantsMax), write(gateGrantsMax+1)) || p.Len() != gateGrantsMax-1 {
		t.Fatalf("a batch past the limit was partly kept (%d held)", p.Len())
	}
	if !p.Issue("s1", write(gateGrantsMax)) || p.Len() != gateGrantsMax {
		t.Fatalf("the freed place was not given (%d held)", p.Len())
	}
	now = now.Add(gateGrantFor + time.Second)
	if !p.Issue("s1", write(gateGrantsMax+1)) || p.Len() != 1 {
		t.Fatalf("expired grants kept their places (%d held)", p.Len())
	}
}
