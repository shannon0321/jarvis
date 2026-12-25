package assistant

import (
	"context"
	"slices"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"
)

// A scheduled run whose conversation a subscription's usage limit stopped (docs/assistant/agent-work.md "Usage
// limits"): failed and pushed as ever, retried once the limit reset rather than after schedule.RunRetryDelay (when it would be
// refused again), not at all when its CLI goes on by itself.

// passRetry lets the retry delay pass.
func passRetry(h *Service) { passTime(h, 2*h.runRetry) }

// passTime lets d pass in a synctest bubble and gives the scheduler its turn: it alone starts a retry.
func passTime(h *Service, d time.Duration) {
	<-time.After(d)
	h.sched.RunDue(context.Background(), time.Now())
	h.sched.WaitForDueRuns()
	synctest.Wait()
}

func retried(h *Service) bool {
	sc := snapshotSchedule(h, context.Background())

	return slices.ContainsFunc(sc.runs, func(r schedule.ScheduleRun) bool { return r.RefID == "p" && r.Retried })
}
