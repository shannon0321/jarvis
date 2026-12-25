package supervision

import (
	"slices"
	"testing"
	"time"
)

func TestSupervisionRunWaitsForBothNativeTurnAndDelivery(t *testing.T) {
	at := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	var book RunBook
	refused := book.Offer("a", Targets{"todo_refused": {"check_due"}})
	quick := book.Offer("a", Targets{"todo_quick": {"check_due"}})
	if got := book.Ended("a", at); len(got) != 0 {
		t.Fatalf("an unrelated end emitted %+v", got)
	}
	if got := refused(false); len(got.Targets) != 0 {
		t.Fatalf("a refusal emitted %+v", got)
	}
	book.Started("a", at)
	if got := book.Ended("a", at.Add(18400*time.Millisecond)); len(got) != 0 {
		t.Fatalf("an unconfirmed delivery emitted %+v", got)
	}
	if got := quick(true); !got.Finished || got.Run.At != at || got.Run.DurationMs != 18400 || len(got.Targets) != 1 || !slices.Equal(got.Targets["todo_quick"], []string{"check_due"}) {
		t.Fatalf("the fast turn was lost: %+v", got)
	}

	accepted := book.Offer("b", Targets{"todo_accepted": {"check_due"}})
	if got := accepted(true); len(got.Targets) != 0 {
		t.Fatalf("a turn that has not started emitted %+v", got)
	}
	up := book.Started("b", at)
	if len(up) != 1 || up[0].Run.At != at || up[0].Finished {
		t.Fatalf("start: %+v", up)
	}
	if got := book.Started("b", at); len(got) != 0 {
		t.Fatalf("a second start emitted %+v", got)
	}
	up = book.Ended("b", at.Add(2*time.Second))
	if len(up) != 1 || !up[0].Finished || up[0].Run.DurationMs != 2000 {
		t.Fatalf("end: %+v", up)
	}
}

func TestSupervisionRunHistoryOnlyKeepsTheLatest50(t *testing.T) {
	at := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	var history []Run
	for i := 59; i >= 0; i-- {
		history = KeepRun(history, Run{At: at.Add(time.Duration(i) * time.Minute), DurationMs: int64(i)})
	}
	history = KeepRun(history, Run{At: at.Add(20 * time.Minute), DurationMs: 999})
	if len(history) != 50 || history[0].DurationMs != 10 || history[10].DurationMs != 20 || history[49].DurationMs != 59 {
		t.Fatalf("unexpected runs: %+v", history)
	}
}

func TestRunSignalsStayWithTheirOwnTaskAndMergeAcrossOneNativeTurn(t *testing.T) {
	at := time.Unix(60, 0)
	var runs []Run
	var started *time.Time
	var signals []string
	first := RunUpdate{Targets: Targets{"worker": {"worker_input"}, "other": {"worker_fault"}}, Run: Run{At: at}}
	second := RunUpdate{Targets: Targets{"worker": {"check_due", "worker_input"}}, Run: Run{At: at}}
	for _, update := range []RunUpdate{first, second} {
		update.Apply("worker", &runs, &started, &signals)
	}
	if !slices.Equal(signals, []string{"worker_input", "check_due"}) {
		t.Fatalf("active signals = %v", signals)
	}
	for _, update := range []RunUpdate{first, second} {
		update.Finished = true
		update.Apply("worker", &runs, &started, &signals)
	}
	if len(runs) != 1 || !slices.Equal(runs[0].Signals, []string{"worker_input", "check_due"}) || started != nil || signals != nil {
		t.Fatalf("closed run = %+v, active = %v %v", runs, started, signals)
	}
}

func TestSummaryUsesOnlyReviewsRecordedInThisRun(t *testing.T) {
	at := time.Unix(100, 0)
	run := RunUpdate{Run: Run{At: at, DurationMs: 4000}, EndedAt: at.Add(4 * time.Second), Source: "box/main"}
	reviews := []TaskReview{
		{At: at.Add(-time.Second), Reviewer: "main", Verdict: "rework", Note: "Earlier issue"},
		{At: at.Add(time.Second), Reviewer: "main", Verdict: "accepted", UserCheck: true, Note: "Verified the rollout.\nConfirm staged traffic."},
		{At: at.Add(5 * time.Second), Reviewer: "main", Verdict: "cancelled", Reason: "Next turn"},
	}
	want := RunSummary{Action: "accepted", Detail: "Verified the rollout. Confirm staged traffic."}
	if got := run.Summarize("task", reviews, nil); got != want {
		t.Fatalf("summary = %+v, want %+v", got, want)
	}
	if got := run.Summarize("task", reviews[:1], nil); got.Action != "no_effect" {
		t.Fatalf("older review was attributed to this run: %+v", got)
	}
	followUp := TaskReview{At: at.Add(time.Second), Reviewer: "main", Verdict: "parked", Reason: "Check the rollout", Until: at.Add(time.Hour)}
	if got := run.Summarize("task", []TaskReview{followUp}, nil); got != (RunSummary{Action: "scheduled_check", Detail: followUp.Reason}) {
		t.Fatalf("recorded follow-up was omitted: %+v", got)
	}
}

func TestSummaryUsesObservedEndAndOriginalSupervisor(t *testing.T) {
	at := time.Unix(100, 0)
	var book RunBook
	complete := book.Offer("box/old-main", Targets{"task": {"check_due"}})
	book.Started("box/old-main", at)
	book.Ended("box/old-main", at.Add(1250*time.Microsecond))
	run := complete(true)
	if !run.Finished || run.Run.DurationMs != 1 {
		t.Fatalf("unexpected run: %+v", run)
	}
	late := TaskReview{At: at.Add(1350 * time.Microsecond), Reviewer: "old-main", Verdict: "parked", Until: at.Add(time.Hour)}
	other := TaskReview{At: at.Add(time.Millisecond), Reviewer: "new-main", Verdict: "parked", Until: at.Add(time.Hour)}
	blocker := Escalate("blocked", "A different supervisor reported this", "box/new-main", other.At)
	if got := run.Summarize("task", []TaskReview{late, other}, blocker); got.Action != "no_effect" {
		t.Fatalf("foreign or late action was attributed to the run: %+v", got)
	}
	blocker.From = "box/old-main"
	if got := run.Summarize("task", nil, blocker); got.Action != "blocked" {
		t.Fatalf("original supervisor's report was omitted: %+v", got)
	}
}
