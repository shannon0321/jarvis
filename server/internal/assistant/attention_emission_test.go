package assistant

import (
	"context"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/ownerattention"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// Each owner-facing push carries what it asks of the owner; only decide and verify interrupt, and the availability
// record counts every push by attention and level.
func TestOwnerPushesCarryAttentionAndAreCountedByIt(t *testing.T) {
	s := newStorelessService(t, newFakeHub())
	f := s.hub.(*fakeHub)
	ctx := context.Background()
	for _, n := range []Notification{
		{Kind: assistantwire.NotifyDecide, Attention: assistantwire.AttentionDecide, Level: assistantwire.LevelP0, Title: "Pick a region"},
		{Kind: NotifyPush, Attention: assistantwire.AttentionVerify, Level: assistantwire.LevelP0, Title: "Check the export"},
		{Kind: NotifyPush, Attention: assistantwire.AttentionFYI, Level: assistantwire.LevelP0, Title: "The nightly report ran"},
		{Kind: assistantwire.NotifyDone, Attention: assistantwire.AttentionFYI, Title: "Finished"},
	} {
		if _, err := s.notifyOwner(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	want := []struct{ attention, level string }{
		{assistantwire.AttentionDecide, assistantwire.LevelP0},
		{assistantwire.AttentionVerify, assistantwire.LevelP0},
		{assistantwire.AttentionFYI, assistantwire.LevelP1}, // fyi never interrupts
		{assistantwire.AttentionFYI, ""},
	}
	got := f.pushed()
	if len(got) != len(want) {
		t.Fatalf("pushed %d", len(got))
	}
	counted := 0
	for _, e := range testEvents(s) {
		if e.Kind == ownerattention.EmissionEvent {
			if w := want[counted]; e.Detail["attention"] != w.attention || e.Detail["level"] != w.level {
				t.Errorf("emission %d recorded as %v, want %+v", counted, e.Detail, w)
			}
			counted++
		}
	}
	for i, w := range want {
		if got[i].Attention != w.attention || got[i].Level != w.level {
			t.Errorf("push %d: attention %q level %q, want %+v", i, got[i].Attention, got[i].Level, w)
		}
	}
	if counted != len(want) {
		t.Fatalf("%d emissions counted, want %d", counted, len(want))
	}
}
