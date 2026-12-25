package sessionread

import (
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestNativeCompletionSurvivesACoalescedInventoryAndIsCountedOnce(t *testing.T) {
	b := New(Dependencies{Completions: func() Completions { return nil }})
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	rows := []proto.Session{{SessionID: "fast", Status: proto.StatusIdle}}
	b.ObserveBoundary("node", "fast", 1, false, at)
	if !b.ObserveBoundary("node", "fast", 1, true, at) {
		t.Fatal("the native end was lost without a working inventory")
	}
	b.Complete("node", "fast", at.Add(time.Millisecond))
	b.Decorate("node", rows)
	if rows[0].CompletedAt == nil || !rows[0].CompletedAt.Equal(at) {
		t.Fatalf("inventory end advanced the same completion: %v", rows[0].CompletedAt)
	}

	b.ObserveBoundary("node", "fast", 2, false, at)
	b.Complete("node", "fast", at.Add(2*time.Millisecond))
	if b.ObserveBoundary("node", "fast", 2, true, at.Add(3*time.Millisecond)) {
		t.Fatal("a late native end advanced the same completion")
	}
}
