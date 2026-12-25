package assistant

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"

	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// Not-ready skips are neutral even between genuine failures, and the distinction survives storage in any locale.
func TestNotReadySkipsNeitherCountNorEndAStreak(t *testing.T) {
	for _, lang := range []i18n.Lang{i18n.En, i18n.ZhHans} {
		t.Run(string(lang), func(t *testing.T) {
			st := scheduleStore(t)
			f := newFakeHub()
			f.hello.Locale = string(lang)
			s := newServiceOn(t, f, st)
			setTasks(s, schedule.Task{ID: "p", Title: "Patrol", Repeat: schedule.RepeatDaily, Time: "02:00", Enabled: true})
			outcome(s, "p", schedule.RunFailed, "API Error: 503")
			outcome(s, "p", schedule.RunSkipped, "missed")
			for _, why := range []error{schedule.ErrNotReady, fmt.Errorf("readiness: %w", schedule.ErrNotReady), schedule.ErrNotReady, schedule.ErrNotReady} {
				if err := s.sched.SkipRun(schedule.ScheduleRun{Kind: "routine", RefID: "p"}, why); !errors.Is(err, schedule.ErrNotReady) {
					t.Fatal(err)
				}
				if p := f.pushed(); len(p) != 0 {
					t.Fatalf("not-ready skips must not turn two failures into a streak notification: %+v", p)
				}
			}
			s = newServiceOn(t, f, st)
			sc := snapshotSchedule(s, context.Background())

			if n := slices.DeleteFunc(sc.runs, func(r schedule.ScheduleRun) bool { return !schedule.CountsForStreak(r) }); len(n) != 2 {
				t.Fatalf("after restart only two real failures count: %+v", n)
			}
			_ = s.sched.SkipRun(schedule.ScheduleRun{Kind: "routine", RefID: "p"}, schedule.ErrTaskBusy)
			if r := lastRunOf(t, s, "p"); r.NotReady || !r.StreakTold {
				t.Fatalf("an ordinary skip still completes the streak: %+v", r)
			}
			if p := f.pushed(); len(p) != 1 || p[0].Title != i18n.T(lang, "assistant-schedule.streak", i18n.Args{"name": "Patrol", "count": 3}) {
				t.Fatalf("three genuine failures are still told once: %+v", p)
			}
		})
	}
}

// outcome records one run of task ref as it ends (recordRun is where the history and the streak are kept).
func outcome(h *Service, ref, status, why string) {
	h.sched.RecordRun(schedule.ScheduleRun{Kind: "routine", RefID: ref, Title: ref, Status: status, Error: why})
}

// The user's ask (#4658): a repeating task that keeps failing or being skipped was only a line in the run history.
// At schedule.StreakLimit runs in a row that did not go through, the user gets one push naming the task, the count and the
// last reason; nothing more until it goes through once.
func TestARepeatingTaskThatKeepsNotGoingThroughIsToldOnce(t *testing.T) {
	n := newFakeHub().withMachine()
	h := newStorelessService(t, n)
	setTasks(h, schedule.Task{ID: "p", Title: "夜间巡检", Prompt: "巡检", Repeat: schedule.RepeatDaily, Time: "02:00", Enabled: true})

	outcome(h, "p", schedule.RunFailed, "API Error: 503")
	outcome(h, "p", schedule.RunSkipped, "Persona 停机，错过了时间")
	if p := n.pushed(); len(p) != 0 {
		t.Fatalf("two in a row is still the history's business: %+v", p)
	}

	outcome(h, "p", schedule.RunFailed, "API Error: 503 upstream attempt budget is exhausted")
	p := n.pushed()
	if len(p) != 1 || !strings.Contains(p[0].Title, "夜间巡检") || !strings.Contains(p[0].Title, "3") ||
		!strings.Contains(p[0].Body, "API Error: 503 upstream attempt budget is exhausted") {
		t.Fatalf("one push naming the task, how many and the last reason: %+v", p)
	}

	// A fourth and a fifth: no second push. The streak only grows until a run goes through.
	outcome(h, "p", schedule.RunFailed, "x")
	outcome(h, "p", schedule.RunSkipped, "y")
	if p := n.pushed(); len(p) != 1 {
		t.Fatalf("nothing more until it goes through: %+v", p)
	}

	// Its automatic retry: one that fails too is the same failure over again and tells nothing, and one that went
	// through ends the streak (the task worked) and tells nothing either.
	h.sched.RecordRun(schedule.ScheduleRun{Kind: "routine", RefID: "p", Status: schedule.RunFailed, Retried: true, Error: "retry"})
	h.sched.RecordRun(schedule.ScheduleRun{Kind: "routine", RefID: "p", Status: schedule.RunOK, Retried: true})
	if p := n.pushed(); len(p) != 1 {
		t.Fatalf("a retry is quiet whichever way it went: %+v", p)
	}

	// Going through once ends it: three more in a row is news again.
	outcome(h, "p", schedule.RunOK, "")
	if p := n.pushed(); len(p) != 1 {
		t.Fatalf("a run that went through is quiet: %+v", p)
	}
	outcome(h, "p", schedule.RunFailed, "a")
	outcome(h, "p", schedule.RunFailed, "b")
	outcome(h, "p", schedule.RunFailed, "c")
	if p := n.pushed(); len(p) != 2 || !strings.Contains(p[1].Body, "c") {
		t.Fatalf("after a success the next three in a row are told again: %+v", p)
	}
}

// Only the runs that were meant to happen count: "Run now" is answered in the app (and a failure of it there), and a
// one-off is not a repeating task (its failure is pushed and retried by the run itself).
func TestAnEndTimeDoesNotCountTowardTheStreak(t *testing.T) {
	n := newFakeHub().withMachine()
	h := newStorelessService(t, n)
	setTasks(h, schedule.Task{ID: "p", Title: "夜间巡检", Prompt: "巡检", Repeat: schedule.RepeatDaily, Time: "02:00", Enabled: false})
	reason := i18n.T(i18n.Default, "assistant-schedule.until")
	for range schedule.StreakLimit - 1 {
		h.sched.RecordRun(schedule.ScheduleRun{Kind: "routine", RefID: "p", Title: "夜间巡检", Status: schedule.RunSkipped, Error: "missed"})
	}
	h.sched.RecordRun(schedule.ScheduleRun{Kind: "routine", RefID: "p", Title: "夜间巡检", Status: schedule.RunSkipped, Error: reason, Ended: true})
	if p := n.pushed(); len(p) != 0 {
		t.Fatalf("reaching the end time is not a missed run: %+v", p)
	}
	h.sched.RecordRun(schedule.ScheduleRun{Kind: "routine", RefID: "p", Title: "夜间巡检", Status: schedule.RunSkipped, Error: "missed again"})
	if p := n.pushed(); len(p) != 0 {
		t.Fatalf("the end time should have ended the streak, one skip after it is not three: %+v", p)
	}
}

func TestOnlyRepeatingTasksAndTheirScheduledRunsCountTowardsTheStreak(t *testing.T) {
	n := newFakeHub().withMachine()
	h := newStorelessService(t, n)
	setTasks(h,
		schedule.Task{ID: "p", Title: "夜间巡检", Prompt: "巡检", Repeat: schedule.RepeatDaily, Time: "02:00", Enabled: true},
		schedule.Task{ID: "f", Title: "提醒", Prompt: "提醒", Repeat: schedule.RepeatOnce, Enabled: true})

	for i := 0; i < schedule.StreakLimit; i++ {
		h.sched.RecordRun(schedule.ScheduleRun{Kind: "routine", RefID: "p", Title: "夜间巡检", Status: schedule.RunFailed, Error: "manual", Manual: true})
		h.sched.RecordRun(schedule.ScheduleRun{Kind: "followup", RefID: "f", Title: "提醒", Status: schedule.RunFailed, Error: "one-off"})
	}
	if p := n.pushed(); len(p) != 0 {
		t.Fatalf("立即运行 and one-off runs are not a streak: %+v", p)
	}
	outcome(h, "p", schedule.RunFailed, "scheduled")
	if p := n.pushed(); len(p) != 0 {
		t.Fatalf("one scheduled failure is not a streak either: %+v", p)
	}
}

// A task skipped night after night because its conversation is still on the last run is a streak like any other: a
// last run stuck working is not pushed anywhere else (#4506 only tells a wait on the user), so the user is told once.
// And an automatic retry that went through ends the streak: the task worked.
func TestABusyStreakIsToldAndARetryThatWorkedEndsIt(t *testing.T) {
	n := newFakeHub().withMachine()
	h := newStorelessService(t, n)
	setTasks(h, schedule.Task{ID: "p", Title: "夜间巡检", Prompt: "巡检", Repeat: schedule.RepeatDaily, Time: "02:00", Enabled: true})
	for i := 0; i < schedule.StreakLimit; i++ {
		h.sched.RecordRun(schedule.ScheduleRun{Kind: "routine", RefID: "p", Title: "夜间巡检", Status: schedule.RunSkipped, Error: "上一轮还在运行，这次跳过",
			MachineID: "server", SessionID: "s1"})
	}
	if p := n.pushed(); len(p) != 1 {
		t.Fatalf("three busy skips in a row are told once: %+v", p)
	}
	h.sched.RecordRun(schedule.ScheduleRun{Kind: "routine", RefID: "p", Status: schedule.RunOK, Retried: true})
	outcome(h, "p", schedule.RunFailed, "a")
	outcome(h, "p", schedule.RunFailed, "b")
	if p := n.pushed(); len(p) != 1 {
		t.Fatalf("a retry that went through ended the streak, two more is not three: %+v", p)
	}
}

// A run that is still going may go through yet, so the count starts after it and can jump past schedule.StreakLimit when
// it fails (#4785): two failures; the third is sent; the fourth is skipped (the conversation is still on the third); then the third's turn ends in an error. That is four in a row at once, never exactly three: told then, and
// once only.
func TestAStreakThatJumpsPastTheLimitIsStillToldOnce(t *testing.T) {
	n := newFakeHub().withMachine()
	h := newStorelessService(t, n)
	setTasks(h, schedule.Task{ID: "p", Title: "值守", Prompt: "巡检", Repeat: schedule.RepeatInterval, EveryMinutes: 30, Enabled: true})

	outcome(h, "p", schedule.RunFailed, "API Error: 503")
	outcome(h, "p", schedule.RunFailed, "API Error: 503")
	third := h.sched.RecordRun(schedule.ScheduleRun{Kind: "routine", RefID: "p", Title: "值守", Status: schedule.RunOK, Phase: schedule.PhaseRunning})
	outcome(h, "p", schedule.RunSkipped, "上一轮还在运行，这次跳过")
	if p := n.pushed(); len(p) != 0 {
		t.Fatalf("the third went through as far as anyone knows: %+v", p)
	}

	if !h.sched.UpdateRun(schedule.ScheduleRun{ID: third, RefID: "p"}, schedule.RunFailed, "API Error: 529 overloaded") {
		t.Error("updateRun says the streak notice went out")
	}
	p := n.pushed()
	if len(p) != 1 || !strings.Contains(p[0].Title, "值守") || !strings.Contains(p[0].Body, "529") {
		t.Fatalf("four in a row is told, with the reason of the run that made it: %+v", p)
	}

	// The same streak growing on is not told again.
	outcome(h, "p", schedule.RunFailed, "x")
	outcome(h, "p", schedule.RunSkipped, "y")
	if p := n.pushed(); len(p) != 1 {
		t.Fatalf("one streak, one notice: %+v", p)
	}
	// A run that goes through ends it; the next three in a row are a new streak, told again.
	outcome(h, "p", schedule.RunOK, "")
	outcome(h, "p", schedule.RunFailed, "a")
	outcome(h, "p", schedule.RunFailed, "b")
	outcome(h, "p", schedule.RunFailed, "c")
	if p := n.pushed(); len(p) != 2 || !strings.Contains(p[1].Body, "c") {
		t.Fatalf("a new streak is told once more: %+v", p)
	}
}

// The history keeps schedule.MaxRuns runs for all tasks together (#4881): a task that keeps failing outlives the run that told
// its streak. Every later run of the streak carries the mark, so it is not told again.
func TestAStreakWhoseToldRunFellOutOfTheHistoryIsNotToldAgain(t *testing.T) {
	n := newFakeHub().withMachine()
	h := newStorelessService(t, n)
	setTasks(h, schedule.Task{ID: "p", Title: "值守", Prompt: "巡检", Repeat: schedule.RepeatInterval, EveryMinutes: 30, Enabled: true})

	for range schedule.StreakLimit {
		outcome(h, "p", schedule.RunFailed, "API Error: 503")
	}
	if p := n.pushed(); len(p) != 1 {
		t.Fatalf("three in a row are told: %+v", p)
	}
	for range schedule.MaxRuns {
		outcome(h, "p", schedule.RunFailed, "API Error: 503")
	}
	if p := n.pushed(); len(p) != 1 {
		t.Fatalf("the same streak is told once, its mark gone or not: %d pushes", len(p))
	}

	if kept := len(snapshotSchedule(h, context.Background()).runs); kept != schedule.MaxRuns {
		t.Fatalf("kept %d runs, want %d", kept, schedule.MaxRuns)
	}
}
