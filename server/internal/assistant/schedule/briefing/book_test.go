package briefing

import (
	"testing"
	"time"
)

type testClock struct {
	at time.Time
}

func (c *testClock) Now() time.Time { return c.at }

type facts struct {
	at time.Time
}

func (f facts) BriefingTime() time.Time { return f.at }

func TestBriefingKeepsOneSnapshotPerDelivery(t *testing.T) {
	t.Parallel()
	clock := &testClock{at: time.Unix(1800000000, 0)}
	book := New[facts](clock)
	original := facts{at: clock.at}
	book.Start("morning", original, "Morning", false)
	if run := book.Attach("morning", "s1"); run == nil || run.Facts != original {
		t.Fatalf("attached briefing: %+v", run)
	}
	if book.ForTask("morning") != nil || book.Attach("morning", "s2") != nil {
		t.Fatal("attachment left the briefing available under its task")
	}
	if run, duplicate := book.ClaimMirror("s1", "other", false); run != nil || duplicate {
		t.Fatalf("an unrelated turn claimed the briefing: %+v, %v", run, duplicate)
	}
	if run, duplicate := book.ClaimMirror("s1", "turn", true); run == nil || duplicate {
		t.Fatalf("the scheduled turn failed to claim its briefing: %+v, %v", run, duplicate)
	}
	if book.ClaimPush("s1") == nil || book.ClaimPush("s1") != nil {
		t.Fatal("the push receipt was not claimed exactly once")
	}
	clock.at = clock.at.Add(keep + time.Second)
	if book.ForSession("s1") != nil {
		t.Fatal("an expired snapshot is still available for delivery")
	}
	if run, duplicate := book.ClaimMirror("s1", "turn", true); run != nil || !duplicate {
		t.Fatalf("the original turn can replay after expiry: %+v, %v", run, duplicate)
	}
}
