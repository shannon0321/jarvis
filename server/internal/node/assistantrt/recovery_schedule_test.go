package assistantrt

import (
	"slices"
	"testing"
	"testing/synctest"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestRecoverySchedulePreservesTheNextSendReceipt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var schedule RecoverySchedule
		first := schedule.Reserve()
		firstDone := schedule.Receipt()
		unblock := make(chan struct{})
		first.Dispatch(func() { <-unblock }, func() { schedule.Release(first) })
		schedule.Buffer(RecoveryFailure{Text: "new result", Status: 503})
		if pending := schedule.FinishSend(); pending == nil || pending.Text != "new result" || pending.Status != 503 {
			t.Fatalf("send completion lost the buffered result: %+v", pending)
		}
		next := schedule.Reserve()
		nextDone := schedule.Receipt()
		close(unblock)
		<-firstDone
		if schedule.Receipt() != nextDone || !schedule.Active() {
			t.Fatal("the older sender released the current reservation")
		}
		next.Dispatch(func() {}, func() { schedule.Release(next) })
		<-nextDone
		if schedule.Receipt() != nil {
			t.Fatal("the final sender left a receipt")
		}
	})
}

func TestRecoveryScheduleAdoptsOnlyAnUnfinishedTurn(t *testing.T) {
	var schedule RecoverySchedule
	schedule.Reserve()
	schedule.FinishDuringHandoff()
	if schedule.Adopt(true) {
		t.Fatal("the finished turn was adopted")
	}
	schedule.BufferDuringHandoff(RecoveryFailure{Text: "detached failure"})
	if !schedule.Adopt(false) || schedule.Active() || schedule.Receipt() != nil || !schedule.Held() {
		t.Fatal("adoption failed to preserve the buffered failure and retire the old reservation")
	}
	if got := schedule.Pending(); got == nil || got.Text != "detached failure" {
		t.Fatalf("adoption lost its pending failure: %+v", got)
	}
}

func TestRecoveryBudgetSharesAliasAndConcreteModelExclusions(t *testing.T) {
	var budget RecoveryBudget
	if !budget.ReserveToolSearchRetry() || budget.ReserveToolSearchRetry() || budget.ShowsExhaustion(false) {
		t.Fatal("the tool-search restart spent the model budget")
	}
	if same, allowed := budget.ReserveModelRetry("primary", "primary", "concrete", false, true); !same || !allowed {
		t.Fatal("the requested model did not get its single retry")
	}
	if same, allowed := budget.ReserveModelRetry("primary", "primary", "concrete", false, true); same || allowed {
		t.Fatal("a strict choice got another same-model retry")
	}
	models := proto.LauncherModels{Models: []proto.AgentModel{
		{ID: "primary", Resolved: "concrete"}, {ID: "other-alias", Resolved: "concrete"}, {ID: "fallback"},
	}}
	if got, ok := budget.Next(models, "primary", ModelFit{}); !ok || got != "fallback" {
		t.Fatalf("fallback selected %q (%t)", got, ok)
	}
	if !slices.Equal(budget.Tried(), []string{"primary", "concrete"}) || !budget.ShowsExhaustion(false) {
		t.Fatalf("incorrect model recovery evidence: %v", budget.Tried())
	}
}
