package tasks

import (
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

// An automatic estimate extension leaves the overdue clock and its overdue mark unchanged.
func TestAutoExtensionLeavesOverdueClockAlone(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	plain := BriefTimeline{CreatedAt: t0, ExpectMinutes: 30}
	auto := todorecord.BriefEvent{At: t0.Add(20 * time.Hour), Kind: BriefEventEstimate, Auto: true, ExpectMinutes: 45}
	extended := plain
	extended.Events = []todorecord.BriefEvent{auto}
	if !extended.clockAt().Equal(plain.clockAt()) || !extended.dueAt().Equal(plain.dueAt()) {
		t.Fatalf("clock %v due %v, want %v and %v", extended.clockAt(), extended.dueAt(), plain.clockAt(), plain.dueAt())
	}
	marked := plain
	marked.Events = []todorecord.BriefEvent{
		{At: t0.Add(24 * time.Hour), Kind: BriefEventOverdue},
		{At: t0.Add(25 * time.Hour), Kind: BriefEventEstimate, Auto: true, ExpectMinutes: 45},
	}
	if marked.overdueAt() == nil {
		t.Fatal("an automatic extension cleared the overdue mark")
	}
	manual := plain
	manual.Events = []todorecord.BriefEvent{
		{At: t0.Add(24 * time.Hour), Kind: BriefEventOverdue},
		{At: t0.Add(25 * time.Hour), Kind: BriefEventEstimate, ExpectMinutes: 45},
	}
	if manual.overdueAt() != nil || !manual.clockAt().Equal(t0.Add(25*time.Hour)) {
		t.Fatal("an estimate set by a supervisor starts another clock")
	}
}
