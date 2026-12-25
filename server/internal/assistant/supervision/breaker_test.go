package supervision

import (
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// runsOf are finished supervision runs a minute apart from start, one per action.
func runsOf(start time.Time, actions ...string) []Run {
	var runs []Run
	for i, action := range actions {
		runs = append(runs, Run{At: start.Add(time.Duration(i) * time.Minute), Summary: RunSummary{Action: action}})
	}
	return runs
}

func noEffects(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = NoEffect
	}
	return out
}

func TestBreakerOpensAtTheFifthRunInARowThatChangedNothing(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	for n := range NoEffectCap {
		if _, stopped := (Breaker{Runs: runsOf(start, noEffects(n)...)}).Stopped(); stopped {
			t.Fatalf("open after %d runs", n)
		}
	}
	for n := NoEffectCap; n < NoEffectCap+3; n++ {
		since, stopped := (Breaker{Runs: runsOf(start, noEffects(n)...)}).Stopped()
		if !stopped || !since.Equal(start.Add((NoEffectCap-1)*time.Minute)) {
			t.Fatalf("after %d runs: stopped=%v since=%v, want the run that reached the cap", n, stopped, since)
		}
	}
}

func TestProgressClosesTheBreakerAndTheCountStartsAgain(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	full := runsOf(start, noEffects(NoEffectCap)...)
	last := full[len(full)-1].At

	effect := append(noEffects(4), EffectWorkerMessage)
	effect = append(effect, noEffects(4)...)
	if _, stopped := (Breaker{Runs: runsOf(start, effect...)}).Stopped(); stopped {
		t.Fatal("a run with an effect did not reset the count")
	}
	if _, stopped := (Breaker{Runs: full, Progress: []time.Time{{}, last.Add(time.Second)}}).Stopped(); stopped {
		t.Fatal("a review or spec change after the runs did not close the breaker")
	}
	later := append(append([]Run{}, full...), runsOf(last.Add(time.Hour), noEffects(NoEffectCap)...)...)
	since, stopped := (Breaker{Runs: later, Progress: []time.Time{last.Add(time.Second)}}).Stopped()
	if !stopped || !since.Equal(later[len(later)-1].At) {
		t.Fatalf("five runs after the progress: stopped=%v since=%v", stopped, since)
	}
}

func TestOnlyAWorkersCompletedTurnIsProgressNotTheSupervisorsOwn(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	runs := runsOf(start, noEffects(NoEffectCap)...)
	after, now := start.Add(10*time.Minute), start.Add(time.Hour)
	listed := 0
	breaker := func(rows ...proto.Session) Breaker {
		return Breaker{Runs: runs, Supervisors: []string{"lead"}, Now: now, Workers: func() []proto.Session { listed++; return rows }}
	}
	at := func(t time.Time) *time.Time { return &t }

	if _, stopped := breaker(proto.Session{SessionID: "worker", CompletedAt: at(after)}).Stopped(); stopped {
		t.Fatal("a worker's new turn did not close the breaker")
	}
	for name, row := range map[string]proto.Session{
		"the supervisor's own turn":      {SessionID: "lead", CompletedAt: at(after)},
		"a turn from before the runs":    {SessionID: "worker", CompletedAt: at(start.Add(-time.Minute))},
		"a computer whose clock is fast": {SessionID: "worker", CompletedAt: at(now.Add(time.Minute))},
		"a session that never finished":  {SessionID: "worker", Status: proto.StatusWorking, UpdatedAt: after},
	} {
		if _, stopped := breaker(row).Stopped(); !stopped {
			t.Errorf("%s closed the breaker", name)
		}
	}
	listed, runs = 0, runs[:NoEffectCap-1]
	if _, stopped := breaker().Stopped(); stopped || listed != 0 {
		t.Fatalf("below the cap: stopped=%v, sessions listed %d times", stopped, listed)
	}
}

func TestAnOpenBreakerHoldsRoutineWakesButNotQuestionsLostWorkersOrLinesSentAbove(t *testing.T) {
	t.Parallel()
	for _, g := range []Signal{
		{Kind: "check_due"}, {Kind: "worker_stopped"},
		{Kind: "worker_fault", FaultKind: FaultTaskStalled}, {Kind: "worker_fault", FaultKind: "turn_error"},
	} {
		if !HeldWhileStopped(g) {
			t.Errorf("%s/%s was not held", g.Kind, g.FaultKind)
		}
	}
	for _, g := range []Signal{
		{Kind: "worker_input", Report: "question"}, {Kind: "worker_input", Report: "blocked"},
		{Kind: "worker_fault", FaultKind: StallWorkerOffline}, {Kind: "worker_fault", FaultKind: "session_gone"},
		{Kind: "worker_stopped", Handoff: true}, {Kind: "accepted"}, {Kind: "todo_ready"},
		{Kind: "worker_fault", FaultKind: FaultTaskStalled, SupervisorUp: true},
	} {
		if HeldWhileStopped(g) {
			t.Errorf("%s/%s was held", g.Kind, g.FaultKind)
		}
	}
}

func TestAStoppedToDoTellsMainOnceEvenWhileItsAgentIsListedWorking(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 2, 4, 0, 0, 0, time.UTC)
	since := now.Add(-time.Minute)
	f := StallFacts{Now: now, Supervised: true, SupervisorLive: true, Live: 1, LastActive: now, StoppedAt: since}
	var b StallBook
	st, act := b.Observe("t", f)
	if act != StallEscalateMain || st.Reason != StallSupervisionStopped || !st.Since.Equal(since) {
		t.Fatalf("first look: %+v action %d", st, act)
	}
	if detail := StallDetail(st, now); !strings.Contains(detail, "automatic supervision stopped") || !strings.Contains(detail, "5 supervision runs") {
		t.Fatalf("detail: %q", detail)
	}
	f.Now = now.Add(time.Hour)
	if _, act := b.Observe("t", f); act != StallHold {
		t.Fatalf("Main was told again: %d", act)
	}
	if _, ok := b.Of("t"); !ok {
		t.Fatal("the stop is not shown")
	}
	f.StoppedAt = time.Time{}
	if _, act := b.Observe("t", f); act != StallHold {
		t.Fatal("a closed breaker raised something")
	}
	if _, ok := b.Of("t"); ok {
		t.Fatal("a closed breaker is still shown")
	}
	if got := Stalled(StallFacts{Now: now, OwnerWait: true, StoppedAt: since}); got != "" {
		t.Fatalf("a to-do already waiting on the owner was %q", got)
	}
}
