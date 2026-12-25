package supervision

import (
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestReviewDateCheckKeepsLiveWorkOpen(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	domain := New(Dependencies{Now: func() time.Time { return now }})
	state := ReviewState{State: "parked", Round: 1, Reviews: []TaskReview{{Verdict: "rework"}}}
	check := ReviewPark{At: now.Add(time.Hour), Reason: "Check results", On: "date",
		Agents: []proto.Session{{MachineID: "host", SessionID: "worker", Status: proto.StatusWorking}}}
	covered := Coverage{Session: "worker", Turn: "turn", Told: true}
	at := domain.ApplyReview(&state, ReviewEffect{Verdict: "parked", Park: &check, Covered: covered})
	if !at.Equal(now) || state.State != "rework" || len(state.Reviews) != 1 {
		t.Fatalf("date-only check changed the active review: at=%v state=%+v", at, state)
	}
	if state.NextCheckAt == nil || !state.NextCheckAt.Equal(check.At) || state.CheckNote != check.Reason {
		t.Fatalf("date-only check was not armed: %+v", state)
	}
	if state.Control.Liveness == nil || state.Control.Covered.Turn != covered.Turn {
		t.Fatalf("check lost its liveness sample or ruling on the worker turn: %+v", state.Control)
	}
}

func TestReviewCloseoutPinsEvidenceAndClearsCheck(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	domain := New(Dependencies{Now: func() time.Time { return now }})
	check := now.Add(time.Hour)
	state := ReviewState{State: "parked", Supervisor: "lead", NextCheckAt: &check, CheckNote: "Scheduled"}
	domain.ApplyReview(&state, ReviewEffect{
		Verdict: MainCloseout, SpecRevision: 7, Reviewer: "lead",
		CloseoutPR: "https://example.test/repo/pull/1", AlsoDone: []string{"Validated the artifact"},
	})
	if state.State != MainCloseout || state.NextCheckAt != nil || state.CheckNote != "" || len(state.Reviews) != 1 {
		t.Fatalf("closeout transition = %+v", state)
	}
	review, closeout := state.Reviews[0], state.Control.Closeout
	if !review.At.Equal(now) || review.Reviewer != "lead" || closeout == nil || closeout.Supervisor != "lead" ||
		closeout.SpecRev != 7 || closeout.PR != "https://example.test/repo/pull/1" ||
		len(closeout.AlsoDone) != 1 || closeout.AlsoDone[0] != "Validated the artifact" {
		t.Fatalf("closeout lost its verification evidence: %+v, %+v", review, closeout)
	}
}
