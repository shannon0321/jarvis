package assistant

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"
)

func TestListFollowupsShowsFailedAndSkippedReasons(t *testing.T) {
	f := newFakeHub()
	f.settings = &Settings{Timezone: "Asia/Shanghai"}
	s := newStorelessService(t, f)
	at := time.Now().Truncate(time.Hour)
	local, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	shown := at.In(local).Format("01-02 15:04")
	setTasks(s,
		schedule.Task{ID: "daily", Title: "Daily review", Repeat: schedule.RepeatDaily, Enabled: true, Time: "08:00",
			LastRun: at, LastStatus: schedule.RunFailed, LastError: "Launcher unavailable\nTry again later"},
		schedule.Task{ID: "once", Title: "One-off check", Repeat: schedule.RepeatOnce, At: at, LastRun: at,
			LastStatus: schedule.RunSkipped, LastError: "Machine offline"},
		schedule.Task{ID: "stale", Title: "Expired old task", Repeat: schedule.RepeatOnce, At: at.Add(-8 * 24 * time.Hour), LastRun: at.Add(-8 * 24 * time.Hour), LastStatus: schedule.RunFailed},
		schedule.Task{ID: "ok", Title: "Finished check", Repeat: schedule.RepeatDaily, Enabled: true, Time: "08:00",
			LastRun: at, LastStatus: schedule.RunOK, LastError: "Previous failure"},
	)
	out, err := runJSON(t, s, "owner-chat", "list_followups", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"last run " + shown + " failed (Launcher unavailable Try again later)", "last run " + shown + " skipped (Machine offline)"} {
		if !strings.Contains(out, want) {
			t.Errorf("list_followups missing %q: %s", want, out)
		}
	}
	if strings.Contains(out, "Previous failure") || strings.Contains(out, "Expired old task") {
		t.Errorf("list_followups displayed a stale error for a successful run: %s", out)
	}
}

func TestMissedRunsAcrossTodayAndBriefing(t *testing.T) {
	for _, tc := range []struct {
		name string
		runs []schedule.ScheduleRun
		want int
	}{
		{"automatic retry succeeds", []schedule.ScheduleRun{{Status: schedule.RunFailed}, {Status: schedule.RunOK}}, 0},
		{"manual retry succeeds", []schedule.ScheduleRun{{Status: schedule.RunFailed}, {Status: schedule.RunOK, Manual: true}}, 0},
		{"scheduled skip recovers", []schedule.ScheduleRun{{Status: schedule.RunSkipped}, {Status: schedule.RunOK}}, 0},
		{"manual busy skip then success", []schedule.ScheduleRun{{Status: schedule.RunSkipped, Manual: true}, {Status: schedule.RunOK}}, 0},
		{"manual failure alone", []schedule.ScheduleRun{{Status: schedule.RunFailed, Manual: true}}, 0},
		{"manual skip alone", []schedule.ScheduleRun{{Status: schedule.RunSkipped, Manual: true}}, 0},
		{"owner skip alone", []schedule.ScheduleRun{{Status: schedule.RunSkipped, OwnerSkipped: true}}, 0},
		{"owner skip after failure", []schedule.ScheduleRun{{Status: schedule.RunFailed}, {Status: schedule.RunSkipped, OwnerSkipped: true}}, 1},
		{"condition skip alone", []schedule.ScheduleRun{{Status: schedule.RunSkipped, ConditionSkipped: true}}, 0},
		{"condition skip after failure", []schedule.ScheduleRun{{Status: schedule.RunFailed}, {Status: schedule.RunSkipped, ConditionSkipped: true}}, 1},
		{"busy skip alone", []schedule.ScheduleRun{{Status: schedule.RunSkipped, BusySkipped: true}}, 0},
		{"busy skip after failure", []schedule.ScheduleRun{{Status: schedule.RunFailed}, {Status: schedule.RunSkipped, BusySkipped: true}}, 1},
		{"retry still fails", []schedule.ScheduleRun{{Status: schedule.RunFailed}, {Status: schedule.RunFailed}}, 2},
		{"success before new failure", []schedule.ScheduleRun{{Status: schedule.RunOK}, {Status: schedule.RunFailed}}, 1},
		{"other task succeeds", []schedule.ScheduleRun{{Status: schedule.RunFailed}, {RefID: "other", Status: schedule.RunOK}}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newBriefEnv(t)
			ctx := context.Background()
			now := e.clk.Now()
			loc := e.s.location(ctx)
			n := now.In(loc)
			since := time.Date(n.Year(), n.Month(), n.Day()-1, 18, 0, 0, 0, loc)
			sc := snapshotSchedule(e.s, ctx)

			for i, r := range tc.runs {
				if r.RefID == "" {
					r.RefID = "synthetic-task"
				}
				r.At = now.Add(-time.Hour + time.Duration(i)*3*time.Minute)
				sc.runs = append(sc.runs, r)
			}

			seedSchedule(e.s, sc)
			failed, total := e.s.todayFailures(ctx, "*", since, loc)
			if len(failed) != tc.want || total != tc.want {
				t.Fatalf("Today: %v, total %d, want %d", failed, total, tc.want)
			}
			facts := e.s.briefFactsAt(ctx, now, "")
			if len(facts.Failed) != tc.want || facts.FailedTotal != tc.want {
				t.Fatalf("brief: %v, total %d, want %d", facts.Failed, facts.FailedTotal, tc.want)
			}
		})
	}
}
