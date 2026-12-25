package supervision

import (
	"slices"
	"testing"
	"time"
)

func TestAwaitingPrerequisitesHoldsOnlyWhileEveryBlockerIsAnOpenPrerequisite(t *testing.T) {
	open := func(ids ...string) func(string) bool {
		return func(id string) bool { return slices.Contains(ids, id) }
	}
	after := []string{"build", "check"}
	for _, c := range []struct {
		name     string
		blockers []string
		open     func(string) bool
		want     bool
	}{
		{"nothing blocks the start", nil, open("build", "check"), false},
		{"both prerequisites still run", []string{"build", "check"}, open("build", "check"), true},
		{"one prerequisite left, still running", []string{"check"}, open("check"), true},
		{"a prerequisite failed, was cancelled or went missing", []string{"build", "check"}, open("check"), false},
		{"a blocker that is no prerequisite", []string{"request"}, open("request"), false},
	} {
		if got := AwaitingPrerequisites(c.blockers, after, c.open); got != c.want {
			t.Errorf("%s: AwaitingPrerequisites = %t, want %t", c.name, got, c.want)
		}
	}
}

func TestWaitsForPrerequisitesOnlyInAnUnclaimedPrerequisiteOrWorkspaceQueue(t *testing.T) {
	open := func(string) bool { return true }
	for _, c := range []struct {
		name  string
		gated bool
		queue *TaskQueue
		want  bool
	}{
		{"prerequisite queue", true, &TaskQueue{Key: RequestGateKey}, true},
		{"workspace queue it shares with a prerequisite", true, &TaskQueue{Key: WorkspaceQueueKey}, true},
		{"claimed: the start is under way", true, &TaskQueue{Key: RequestGateKey, Claimed: true}, false},
		{"another queue (the machine is full)", true, &TaskQueue{Key: "admission_load"}, false},
		{"not queued", true, nil, false},
		{"no prerequisites gate the start", false, &TaskQueue{Key: WorkspaceQueueKey}, false},
	} {
		read := false
		blockers := func() []string { read = true; return []string{"build"} }
		if got := WaitsForPrerequisites(c.gated, c.queue, blockers, []string{"build"}, open); got != c.want || read != c.want {
			t.Errorf("%s: WaitsForPrerequisites = %t (blockers read %t), want %t", c.name, got, read, c.want)
		}
	}
}

func TestEvaluateLivenessDefersAWaitingStartWithItsLivenessAsItWas(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 2, 0, 0, time.UTC)
	prev := &LivenessState{DeferCount: 2}
	got := EvaluateLiveness(LivenessInput{Now: now, AwaitingPrerequisites: true, Previous: prev})
	if !got.Defer || got.Reason != "awaiting_prerequisites" || !got.NextCheckAt.Equal(now.Add(FirstCheckIn)) || got.NextState != prev || got.Defers() != 2 {
		t.Fatalf("waiting start: %+v", got)
	}
	if got := EvaluateLiveness(LivenessInput{Now: now}); got.Defer || got.Reason != "no_worker_session" || got.Defers() != 0 {
		t.Fatalf("no worker and no wait: %+v", got)
	}
}

func TestStartArmsCheckEndsOnlyAPlainTimedWait(t *testing.T) {
	date := &TaskReview{Verdict: "parked", WaitingOn: "date"}
	evidence := &TaskReview{Verdict: "parked", WaitingOn: "date", Evidence: &ParkEvidence{Kind: "external_event"}}
	for _, c := range []struct {
		name     string
		phase    string
		park     *TaskReview
		external bool
		want     bool
	}{
		{"running", Running, nil, false, true},
		{"waiting for review", ReadyForReview, nil, false, true},
		{"the owner decides", WaitingHuman, nil, false, false},
		{"a timed wait", WaitingExternal, date, false, true},
		{"a timed wait under an external condition", WaitingExternal, date, true, false},
		{"a wait for evidence", WaitingExternal, evidence, false, false},
		{"another kind of wait", WaitingExternal, &TaskReview{Verdict: "parked", WaitingOn: "someone_else"}, false, false},
	} {
		if got := StartArmsCheck(c.phase, c.park, "date", c.external); got != c.want {
			t.Errorf("%s: StartArmsCheck = %t, want %t", c.name, got, c.want)
		}
	}
	if ResumedState(0) != "" || ResumedState(2) != "rework" {
		t.Fatalf("resumed states: %q, %q", ResumedState(0), ResumedState(2))
	}
}

func TestStartCheckAtCountsFromTheStart(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 22, 0, 0, time.UTC)
	for _, c := range []struct {
		checkIn string
		want    time.Time
	}{
		{"", now.Add(FirstCheckIn)},
		{"45m", now.Add(45 * time.Minute)},
		{now.Add(-time.Hour).Format(time.RFC3339), now.Add(FirstCheckIn)}, // a time that passed while the start waited
	} {
		if got := StartCheckAt(c.checkIn, now); !got.Equal(c.want) {
			t.Errorf("StartCheckAt(%q) = %v, want %v", c.checkIn, got, c.want)
		}
	}
	if _, err := PlanCheckAt("yesterday", now); err == nil {
		t.Fatal("a plan's unreadable check_in was accepted")
	}
}
