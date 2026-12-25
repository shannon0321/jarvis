package assistant

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// checkEffectiveDeadline checks both the snapshot a reconnecting client receives
// and the incremental card already published to connected clients.
func checkEffectiveDeadline(t *testing.T, ft *fleetTest, id string, want time.Time, minTells int) {
	t.Helper()
	pending := ft.s.pendingInteractions()
	if len(pending) != 1 || pending[0].ID != id {
		t.Errorf("current pending snapshot = %+v, want only %s", pending, id)
	} else if !pending[0].ExpiresAt.Equal(want) {
		t.Errorf("current pending snapshot expires_at = %v, want effective deadline %v", pending[0].ExpiresAt, want)
	}
	published, tells := toldCard(ft, id)
	if tells < minTells {
		t.Errorf("interaction %s was published %d times, want at least %d including its effective deadline", id, tells, minTells)
	}
	if !published.ExpiresAt.Equal(want) {
		t.Errorf("last published interaction expires_at = %v, want effective deadline %v", published.ExpiresAt, want)
	}
}

func TestUnansweredApprovalPublishesWaitingWindowAsEffectiveDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ft := newFleetTestNoStore(t)
		preparedTestConversation(ft)
		var applies atomic.Int32
		done := startShortPrepared(t, ft, "ix_effective_unanswered", 100*time.Millisecond,
			func(context.Context, proto.Resolution) (string, error) {
				applies.Add(1)
				return "setting applied", nil
			})
		original := ft.waitPending(1)[0].ExpiresAt
		elapse(150 * time.Millisecond)
		if got := awaitPreparedTest(t, done); got.err != nil || !got.out.Clarifying {
			t.Fatalf("original prepared call = %+v, %v, want unanswered waiting", got.out, got.err)
		}
		checkEffectiveDeadline(t, ft, "ix_effective_unanswered", original.Add(24*time.Hour), 2)

		allow := true
		if err := ft.s.resolve("ix_effective_unanswered", proto.Resolution{Allow: &allow}); err != nil {
			t.Fatalf("owner Allow during the published waiting window: %v", err)
		}
		if got := applies.Load(); got != 1 {
			t.Fatalf("waiting approval applied %d times, want exactly once", got)
		}
		ft.waitPending(0)
		waitApprovalResult(t, ft, "ix_effective_unanswered")
	})
}
