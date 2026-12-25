package harness

import (
	"context"
	"testing"
	"testing/synctest"
)

func TestDeferredInterruptOnlyCancelsUnclaimedInputsOfOneSession(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var q DeferredInputs
		release := make(chan struct{})
		var sent int
		q.Schedule(t.Context(), "current", func(ctx context.Context) {
			if !ClaimDeferred(ctx) {
				t.Error("early withdrawal")
			}
			<-release
			if ctx.Err() != nil {
				t.Error("cancelled in-flight delivery")
			}
		})
		for _, session := range []string{"current", "current", "different"} {
			q.Schedule(t.Context(), session, func(ctx context.Context) {
				<-release
				if ClaimDeferred(ctx) {
					if session != "different" {
						t.Error("cancelled input was delivered")
						return
					}
					sent++
				} else if ctx.Err() == nil {
					t.Error("waiting send not released")
				}
			})
		}
		synctest.Wait()
		var result any = map[string]any{"cancelled_queued": 1}
		AddWithdrawn(&result, q.Withdraw("current"))
		if result.(map[string]any)["cancelled_queued"] != 3 || q.Withdraw("current") != 0 {
			t.Fatal(result)
		}
		close(release)
		synctest.Wait()
		if sent != 1 || len(q.waiting) != 0 {
			t.Fatalf("sent=%d, pending=%d", sent, len(q.waiting))
		}
	})
}
