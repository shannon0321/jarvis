package assistant

import (
	"testing"
	"time"
)

// A supervised Agent's reported hold goes to its supervisor. A typed owner wait goes to the owner, a park waits
// elsewhere, and an unsupervised task keeps its reported owner hold.
func TestSupervisedDeliveryHoldWaitsForItsSupervisor(t *testing.T) {
	at := time.Date(2026, 11, 22, 16, 40, 49, 0, time.UTC)
	hold := func() *TodoDelivery {
		return &TodoDelivery{State: deliveryPR, Gate: "等用户批授权卡实发验收", Unblock: unblockUser, At: at}
	}
	supervised := func(state string, reviews ...TaskReview) *Supervision {
		return &Supervision{Supervisor: "conv1", State: state, Reviews: reviews}
	}
	cases := []struct {
		name  string
		todo  Todo
		want  string
		owner bool
	}{
		{"supervised, no review", Todo{Delivery: hold(), Supervision: supervised("")}, unblockSupervisor, false},
		{"supervised, review before the hold", Todo{Delivery: hold(), Supervision: supervised("",
			TaskReview{At: at.Add(-time.Hour), Verdict: reviewRework, Note: "补测试"})}, unblockSupervisor, false},
		{"historical escalation", Todo{Delivery: hold(), Supervision: supervised(reviewPending,
			TaskReview{At: at.Add(time.Minute), Verdict: verdictNeedsUser, Reason: "批群 A 实发"})}, unblockAgent, false},
		{"parked on a date after it", Todo{Delivery: hold(), Supervision: supervised(reviewParked,
			TaskReview{At: at.Add(100 * time.Second), Verdict: reviewParked, WaitingOn: parkDate, Reason: "03:30 再看"})}, unblockOther, false},
		{"unsupervised", Todo{Delivery: hold()}, unblockUser, true},
		{"no supervisor named", Todo{Delivery: hold(), Supervision: &Supervision{}}, unblockUser, true},
	}
	for _, tc := range cases {
		got := currentDelivery(tc.todo)
		if got.Unblock != tc.want || got.WaitsForOwner() != tc.owner {
			t.Errorf("%s: unblock %q (owner %v), want %q (owner %v)", tc.name, got.Unblock, got.WaitsForOwner(), tc.want, tc.owner)
		}
		again := tc.todo
		again.Delivery = got
		if twice := currentDelivery(again); twice.Unblock != got.Unblock || twice.Gate != got.Gate {
			t.Errorf("%s: read twice %+v, once %+v", tc.name, twice, got)
		}
	}
}

// The supervisor hears of an unreviewed owner hold once, after the settle: kept with the hold, so the next sweep (or a
// restart reading the same setting) does not tell it again, and a new hold after a review is told anew.

// A hold that comes due while its conversation is stopped (/stop, #3308) is not marked told, since nothing is queued
// then: once the user speaks again it reaches the supervisor.
