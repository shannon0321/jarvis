package supervision

import (
	"testing"
	"time"
)

func TestCompletionReportsAreFinishedWorkAndAcceptance(t *testing.T) {
	t.Parallel()
	for kind, want := range map[string]bool{"worker_stopped": true, "accepted": true, "worker_input": false, "worker_fault": false,
		"check_due": false, "todo_ready": false, "parent_closeout": false} {
		if got := (Signal{Kind: kind}).Completion(); got != want {
			t.Errorf("Completion(%q) = %v, want %v", kind, got, want)
		}
	}
}

func TestACompletionGathersShortlyButNeverLongerThanTheRoutineGather(t *testing.T) {
	t.Parallel()
	if got := Gather(15*time.Second, CompletionGather, true); got <= 0 || got >= time.Second {
		t.Fatalf("completion gather = %v, want a subsecond window", got)
	}
	if got := Gather(15*time.Second, CompletionGather, false); got != 15*time.Second {
		t.Fatalf("routine gather = %v, want 15s", got)
	}
	if got := Gather(time.Millisecond, CompletionGather, true); got != time.Millisecond {
		t.Fatalf("completion gather = %v, longer than a 1ms routine gather", got)
	}
}

func TestOnlyDecisionsAndCompletionsToTheirRecipientsSkipSpacing(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		immediate, completion, acts bool
		interval                    time.Duration
		want                        bool
	}{
		{immediate: true, interval: time.Hour, want: true},
		{completion: true, acts: true, want: true},
		{completion: true, acts: true, interval: time.Hour},
		{completion: true},
		{acts: true},
	} {
		if got := Unspaced(c.immediate, c.completion, c.acts, c.interval); got != c.want {
			t.Errorf("Unspaced(%+v) = %v", c, got)
		}
	}
}

func TestRoutineUpdatesWaitTheRoutineWindowAndUrgentOnesDoNot(t *testing.T) {
	t.Parallel()
	const routine, completion = 15 * time.Second, CompletionGather
	for _, c := range []struct {
		g    Signal
		want time.Duration
	}{
		{Signal{Kind: "check_due"}, routine},
		{Signal{Kind: "worker_stopped", Session: "s1"}, completion},
		{Signal{Kind: "worker_stopped", Session: "s1", EarlyReport: true}, completion},
		{Signal{Kind: "worker_stopped", EarlyReport: true}, routine},
		{Signal{Kind: "worker_stopped", Handoff: true}, completion},
		{Signal{Kind: "accepted"}, completion},
		{Signal{Kind: "worker_stopped", SupervisorUp: true}, 0},
		{Signal{Kind: "worker_input", Report: "question", SupervisorUp: true}, 0},
	} {
		if got := c.g.Window(routine, completion); got != c.want {
			t.Errorf("%+v waits %v, want %v", c.g, got, c.want)
		}
	}
}
