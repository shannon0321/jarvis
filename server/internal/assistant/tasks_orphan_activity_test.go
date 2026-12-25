package assistant

import (
	"context"
	"testing"
	"time"
)

// Regression for #12389 (Part 3): before reporting a running task as orphaned, the hub must reconcile closed-tab
// state against fresh or advancing session transcript activity across passes.
func TestOrphanWatchReconcilesClosedTabAgainstSessionActivity(t *testing.T) {
	ctx := context.Background()

	t.Run("fresh_activity_not_orphaned_on_first_pass", func(t *testing.T) {
		s, f := newQuietService(t)
		todo := orphanTask(t, s)
		now := time.Now()

		fresh := closedAgent(now.Add(-15 * time.Second))
		f.setSessions("box", fresh)
		s.orphanWatch(ctx, now)
		if o := listedOrphan(t, s, todo.ID); o != nil {
			t.Fatalf("fresh closed-tab rollout marked orphaned prematurely: %+v", o)
		}
	})

	t.Run("advancing_entries_clear_orphan_until_activity_stops", func(t *testing.T) {
		s, f := newQuietService(t)
		todo := orphanTask(t, s)
		now := time.Now()

		s1 := closedAgent(now.Add(-10 * time.Minute))
		s1.Rev = 1
		f.setSessions("box", s1)
		s.orphanWatch(ctx, now)
		if o := listedOrphan(t, s, todo.ID); o == nil || o.Reason != orphanClosed {
			t.Fatalf("expected initial closed orphan on stale rollout, got %+v", o)
		}

		// Entries advance between passes: orphan must clear while writing continues.
		s2 := closedAgent(now.Add(50 * time.Second))
		s2.Rev = 2
		f.setSessions("box", s2)
		s.orphanWatch(ctx, now.Add(time.Minute))
		if o := listedOrphan(t, s, todo.ID); o != nil {
			t.Fatalf("orphan not cleared while entries advance: %+v", o)
		}

		s3 := closedAgent(now.Add(110 * time.Second))
		s3.Rev = 3
		f.setSessions("box", s3)
		s.orphanWatch(ctx, now.Add(2*time.Minute))
		if o := listedOrphan(t, s, todo.ID); o != nil {
			t.Fatalf("orphan returned while entries still advance: %+v", o)
		}

		// Once entries stop advancing past orphanActivityGrace, orphanClosed triggers cleanly.
		s.orphanWatch(ctx, now.Add(2*time.Minute+orphanActivityGrace+time.Second))
		if o := listedOrphan(t, s, todo.ID); o == nil || o.Reason != orphanClosed {
			t.Fatalf("expected closed orphan after activity stopped, got %+v", o)
		}
	})
}
