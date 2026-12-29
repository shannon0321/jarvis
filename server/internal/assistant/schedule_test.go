package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/pgjson"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A day count whose duration does not fit is refused: 213504d wrapped around to about 25 minutes, so at=213504d ran
// soon instead of never. A negative one is refused too.

// readyHub is a fake hub whose main conversation is ready (the computer "server" with Claude Code on it), so
// scheduled runs are not skipped for want of one (schedule_ready.go).
func readyHub() *fakeHub {
	return newFakeHub().withMachine()
}

type scheduleSnapshot struct {
	tasks []schedule.Task
	runs  []schedule.ScheduleRun
}

func snapshotSchedule(s *Service, ctx context.Context) scheduleSnapshot {
	tasks, runs, _ := s.sched.Snapshot(ctx)
	return scheduleSnapshot{tasks, runs}
}

func (s scheduleSnapshot) index(id string) int {
	return slices.IndexFunc(s.tasks, func(task schedule.Task) bool { return task.ID == id })
}

type scheduleSeed struct {
	data  scheduleSnapshot
	store schedule.Store
}

func (seed scheduleSeed) Setting(ctx context.Context, key string, value any) (bool, error) {
	switch key {
	case schedule.TasksKey:
		*value.(*[]schedule.Task) = slices.Clone(seed.data.tasks)
		return true, nil
	case schedule.RunsKey:
		*value.(*[]schedule.ScheduleRun) = slices.Clone(seed.data.runs)
		return true, nil
	}
	if seed.store == nil {
		return false, nil
	}
	return seed.store.Setting(ctx, key, value)
}

func (seed scheduleSeed) PutSetting(ctx context.Context, key string, value any) error {
	if seed.store == nil {
		return nil
	}
	return seed.store.PutSetting(ctx, key, value)
}

// Seed persisted input for a fresh scheduler. Later reads and writes use the normal store.
func seedSchedule(s *Service, data scheduleSnapshot) {
	if data.tasks == nil {
		data.tasks = []schedule.Task{}
	}
	if err := s.sched.Restore(context.Background(), scheduleSeed{data, s.store()}); err != nil {
		panic(err)
	}
}

func storeScheduleTasks(t *testing.T, s *Service, tasks []schedule.Task) {
	t.Helper()
	if err := s.store().PutSetting(t.Context(), schedule.TasksKey, tasks); err != nil {
		t.Fatal(err)
	}
	if err := s.sched.Restore(t.Context(), s.store()); err != nil {
		t.Fatal(err)
	}
}

func setTasks(s *Service, tasks ...schedule.Task) {
	current := snapshotSchedule(s, context.Background())
	current.tasks = tasks
	seedSchedule(s, current)
}

func taskByID(s *Service, id string) (schedule.Task, bool) {
	return s.sched.ScheduledTask(context.Background(), id)
}

func TestDueTasksRunOnceAndStaleDailyOnesAreSkipped(t *testing.T) {
	f := newFakeHub()
	f.settings = &Settings{Timezone: "Asia/Shanghai"}
	h := newStorelessService(t, f)
	loc, _ := time.LoadLocation("Asia/Shanghai")
	at := func(hh, mm int) time.Time { return time.Date(2026, 10, 26, hh, mm, 0, 0, loc) }
	setTasks(h,
		schedule.Task{ID: "r", Title: "早报", Prompt: "x", Repeat: schedule.RepeatDaily, Time: "09:00", Enabled: true, LastRun: at(9, 0).Add(-24 * time.Hour)},
		schedule.Task{ID: "f1", Repeat: schedule.RepeatOnce, At: at(9, 0).Add(30 * time.Second), Prompt: "y", Enabled: true},
		schedule.Task{ID: "f2", Repeat: schedule.RepeatOnce, At: at(12, 0), Prompt: "z", Enabled: true},
		schedule.Task{ID: "p", Title: "巡检", Repeat: schedule.RepeatInterval, EveryMinutes: 30, At: at(8, 50), Prompt: "w", Enabled: true})

	// 09:01: the daily task, the first one-off and the patrol are due (no machine, so the runs just log and give up).
	h.sched.RunDue(context.Background(), at(9, 1))
	h.sched.WaitForDueRuns() // the runs it started give up (no machine) before we look
	if r, _ := taskByID(h, "r"); !r.LastRun.Equal(at(9, 1)) {
		t.Fatalf("the daily task should have run at 09:01, last = %v", r.LastRun)
	}
	if f, _ := taskByID(h, "f1"); f.Enabled || !f.Done() {
		t.Fatalf("a one-off that ran is done: %+v", f)
	}
	if f, _ := taskByID(h, "f2"); !f.Enabled {
		t.Fatal("f2 is still to come")
	}
	if p, _ := taskByID(h, "p"); !p.Enabled || !p.At.Equal(at(9, 20)) {
		t.Fatalf("a little late, the patrol runs now and stays on its half hours: %+v", p)
	}
	// Down for longer than an interval: once now, then every 30 minutes from here.

	sc := snapshotSchedule(h, context.Background())
	sc.tasks[3].At = at(7, 0)
	seedSchedule(h, sc)

	h.sched.RunDue(context.Background(), at(9, 2))
	h.sched.WaitForDueRuns() // the runs it started give up (no machine) before we look
	if p, _ := taskByID(h, "p"); !p.At.Equal(at(9, 32)) {
		t.Fatalf("after a long outage: %+v", p)
	}
	if v, ok := h.sched.TaskView(context.Background(), "f1"); !ok || v.ActiveRun == nil || v.ActiveRun.RetryAt.IsZero() {
		t.Fatalf("a one-off that could not start is listed while it waits for its retry: %+v", v)
	}
	sc = snapshotSchedule(h, context.Background())
	for i := range sc.runs {
		sc.runs[i].RetryAt = time.Time{}
	}
	seedSchedule(h, sc)
	if len(h.sched.TasksView(context.Background())) != 3 {
		t.Fatal("the app doesn't list a one-off that already ran")
	}
	// A hub that was down all morning does not send the morning briefing at noon.

	sc = snapshotSchedule(h, context.Background())
	sc.tasks[0].LastRun = at(9, 0).Add(-24 * time.Hour)
	seedSchedule(h, sc)

	h.sched.RunDue(context.Background(), at(11, 0))
	h.sched.WaitForDueRuns() // the runs it started give up (no machine) before we look
	if r, _ := taskByID(h, "r"); !r.LastRun.Equal(at(11, 0)) || r.LastStatus != schedule.RunSkipped {
		t.Fatalf("a stale run is skipped but recorded: %+v", r)
	}
	// A day later the one-off that ran is gone.
	h.sched.RunDue(context.Background(), at(9, 2).Add(25*time.Hour))
	h.sched.WaitForDueRuns() // the runs it started give up (no machine) before we look
	if _, ok := taskByID(h, "f1"); ok {
		t.Fatal("a one-off that ran a day ago is only history")
	}
}

// Friday's morning briefing ran 72 hours before Monday's, a weekly task's last run 168 hours before: a hub that comes up five
// minutes late on Monday still sends them, and one too late records the miss, as on any other weekday (#3397: it looked
// back two minutes only, and the run was dropped without a trace).
func TestWeekdayTaskCatchesUpOnMonday(t *testing.T) {
	f := readyHub() // a set-up computer: a skip here is a missed time, not one for want of a computer
	f.settings = &Settings{Timezone: "Asia/Shanghai"}
	h := newStorelessService(t, f)
	loc, _ := time.LoadLocation("Asia/Shanghai")
	friday := time.Date(2026, 10, 30, 9, 0, 0, 0, loc)
	monday := time.Date(2026, 11, 2, 9, 0, 0, 0, loc)
	setTasks(h,
		schedule.Task{ID: "r", Title: "早报", Prompt: "x", Repeat: schedule.RepeatDaily, Time: "09:00", Weekdays: []int{1, 2, 3, 4, 5}, Enabled: true, LastRun: friday},
		schedule.Task{ID: "w", Title: "周报", Prompt: "y", Repeat: schedule.RepeatDaily, Time: "09:00", Weekdays: []int{1}, Enabled: true, LastRun: monday.Add(-7 * 24 * time.Hour)},
		schedule.Task{ID: "early", Title: "更早", Prompt: "z", Repeat: schedule.RepeatDaily, Time: "08:00", Weekdays: []int{1, 2, 3, 4, 5}, Enabled: true, LastRun: friday.Add(-time.Hour)},
		schedule.Task{ID: "new", Title: "新建", Prompt: "n", Repeat: schedule.RepeatDaily, Time: "09:00", Enabled: true})

	at := monday.Add(5 * time.Minute)
	h.sched.RunDue(context.Background(), at)
	h.sched.WaitForDueRuns() // the runs it started give up (no machine) before we look
	for _, id := range []string{"r", "w"} {
		if r, _ := taskByID(h, id); !r.LastRun.Equal(at) || r.LastStatus == schedule.RunSkipped {
			t.Fatalf("%s, five minutes late on Monday, runs: %+v", id, r)
		}
	}
	if r, _ := taskByID(h, "early"); r.LastStatus != schedule.RunSkipped || !r.LastRun.Equal(at) {
		t.Fatalf("an hour past its time it is not sent stale, but the miss is recorded: %+v", r)
	}
	if r, _ := taskByID(h, "new"); !r.LastRun.IsZero() {
		t.Fatalf("a task that never ran still only catches up the last couple of minutes (#664): %+v", r)
	}
	// Tuesday goes by the run Monday recorded, as before.
	h.sched.RunDue(context.Background(), monday.Add(24*time.Hour+time.Minute))
	h.sched.WaitForDueRuns()
	if r, _ := taskByID(h, "r"); !r.LastRun.Equal(monday.Add(24*time.Hour + time.Minute)) {
		t.Fatalf("Tuesday's run: %+v", r)
	}
	if r, _ := taskByID(h, "w"); !r.LastRun.Equal(at) {
		t.Fatalf("the weekly one waits for next Monday: %+v", r)
	}
}

// A run that ends after a newer run or skip of its task started is history only: the slow 09:01 run (an assistant
// that takes a while to give up) records its failure after the 11:00 skip, and the task still says skipped (#556).
func TestALateRunDoesNotOverwriteANewerStatus(t *testing.T) {
	f := newFakeHub()
	f.settings = &Settings{Timezone: "Asia/Shanghai"}
	h := newStorelessService(t, f)
	loc, _ := time.LoadLocation("Asia/Shanghai")
	at := func(hh, mm int) time.Time { return time.Date(2026, 10, 26, hh, mm, 0, 0, loc) }
	setTasks(h, schedule.Task{ID: "r", Title: "早报", Prompt: "x", Repeat: schedule.RepeatDaily, Time: "09:00", Enabled: true,
		LastRun: at(11, 0).UTC(), LastStatus: schedule.RunSkipped, LastError: "Persona 停机，错过了时间"})

	h.sched.RecordRun(schedule.ScheduleRun{Kind: "routine", RefID: "r", Status: schedule.RunFailed, Error: "assistant machine is not configured", StartedAt: at(9, 1).UTC()})
	r, _ := taskByID(h, "r")
	if r.LastStatus != schedule.RunSkipped || r.LastError != "Persona 停机，错过了时间" {
		t.Fatalf("the late run overwrote the newer status: %+v", r)
	}
	sc := snapshotSchedule(h, context.Background())

	n := len(sc.runs)

	if n != 1 {
		t.Fatalf("the late run is not in the history: %d runs", n)
	}
	// The run of the current LastRun, and "Run now" (started after it), do set it.
	h.sched.RecordRun(schedule.ScheduleRun{Kind: "routine", RefID: "r", Status: schedule.RunOK, SessionID: "s2", StartedAt: at(11, 0).UTC()})
	if r, _ := taskByID(h, "r"); r.LastStatus != schedule.RunOK || r.LastSessionID != "s2" {
		t.Fatalf("the latest run's status: %+v", r)
	}
	h.sched.RecordRun(schedule.ScheduleRun{Kind: "routine", RefID: "r", Status: schedule.RunFailed, Error: "x", Manual: true, StartedAt: at(11, 30).UTC()})
	if r, _ := taskByID(h, "r"); r.LastStatus != schedule.RunFailed {
		t.Fatalf("立即运行 after it: %+v", r)
	}
}

// The 30-minute patrol from 2026-10-31: each run ended with schedule_followup(new_conversation, at=30m, the same
// prompt), so it was a new one-off every time, gone from the app while a run was stuck. Now its first re-schedule
// turns it into one task every 30 minutes, with the launcher and mode the user picked, and later ones change nothing.
func TestARunReschedulingItselfKeepsOneTask(t *testing.T) {
	f := newFakeHub()
	f.settings = &Settings{Timezone: "Asia/Shanghai"}
	h := newStorelessService(t, f)
	m := "server"
	prompt := "按手册巡检一次，最后用 schedule_followup（new_conversation=true，at=30m，prompt 和本条相同）安排下一次。"
	setTasks(h, schedule.Task{ID: "fu_1", Title: "30 分钟巡检", Prompt: prompt, Repeat: schedule.RepeatOnce, At: time.Now().Add(-time.Minute),
		LastRun: time.Now(), MachineID: "server", PermissionMode: "acceptEdits", Launcher: "claude-fast"})
	h.sched.RecordRun(schedule.ScheduleRun{Kind: "followup", RefID: "fu_1", Status: schedule.RunOK, MachineID: "server", SessionID: "run-1"})

	copied := "⏰ 30 分钟巡检（你之前安排的跟进）\n\n" + prompt // the run copies its whole message
	args, _ := json.Marshal(map[string]any{"at": "30m", "prompt": copied, "title": "30 分钟巡检", "new_conversation": true})
	out, err := h.toolScheduleFollowup(context.Background(), m, "run-1", args)
	if err != nil || !strings.Contains(out, "every 30 minutes") {
		t.Fatalf("schedule: %q, %v", out, err)
	}
	tasks := h.sched.TasksView(context.Background())
	if len(tasks) != 1 {
		t.Fatalf("still one task, got %+v", tasks)
	}
	p := tasks[0]
	if p.ID != "fu_1" || p.Repeat != schedule.RepeatInterval || p.EveryMinutes != 30 || !p.Enabled || p.Prompt != prompt ||
		p.PermissionMode != "acceptEdits" || p.Launcher != "" {
		t.Fatalf("one repeating task with the user's settings and the prompt without the ⏰ line: %+v", p)
	}
	if got := schedule.TaskPrompt(p, p.At, p.At, time.UTC, false, false); !strings.Contains(got, "do not schedule the next run with schedule_followup") ||
		strings.Count(got, "⏰") != 1 {
		t.Fatalf("a repeating run is told it repeats by itself: %q", got)
	}

	// The next run still asks for "the next one": nothing new, the schedule stays.
	h.sched.RecordRun(schedule.ScheduleRun{Kind: "routine", RefID: "fu_1", Status: schedule.RunOK, MachineID: "server", SessionID: "run-2"})
	next := p.At
	if out, err = h.toolScheduleFollowup(context.Background(), m, "run-2", args); err != nil || !strings.Contains(out, "already repeats") {
		t.Fatalf("again: %q, %v", out, err)
	}
	if tasks = h.sched.TasksView(context.Background()); len(tasks) != 1 || !tasks[0].At.Equal(next) {
		t.Fatalf("no second task, same next run: %+v", tasks)
	}
	// Turned off in the app: a run doesn't turn it back on.
	sc := snapshotSchedule(h, context.Background())

	sc.tasks[0].Enabled = false
	seedSchedule(h, sc)

	if out, _ = h.toolScheduleFollowup(context.Background(), m, "run-2", args); !strings.Contains(out, "turned off") {
		t.Fatalf("off: %q", out)
	}
	if p, _ := taskByID(h, "fu_1"); p.Enabled {
		t.Fatal("stays off")
	}
	// Another conversation, or another follow-up from this one, is a new task.
	other, _ := json.Marshal(map[string]any{"at": "2h", "prompt": "看看 CI", "title": "看 CI"})
	if _, err := h.toolScheduleFollowup(context.Background(), m, "run-2", other); err != nil {
		t.Fatal(err)
	}
	if n := len(h.sched.TasksView(context.Background())); n != 2 {
		t.Fatalf("a different follow-up is its own task, have %d", n)
	}
}

// A follow-up the user deleted while one of its runs was going: that run's "schedule the next one" does not bring it
// back, and another conversation's run of the same task's text is not confused with it (#4792).
func TestARunOfADeletedTaskDoesNotBringItBack(t *testing.T) {
	f := newFakeHub()
	f.settings = &Settings{Timezone: "Asia/Shanghai"}
	h := newStorelessService(t, f)
	prompt := "按手册巡检一次，最后用 schedule_followup（new_conversation=true，at=30m，prompt 和本条相同）安排下一次。"
	setTasks(h, schedule.Task{ID: "fu_1", Title: "30 分钟巡检", Prompt: prompt, Repeat: schedule.RepeatOnce, At: time.Now().Add(-time.Minute),
		LastRun: time.Now(), MachineID: "server"},
		schedule.Task{ID: "fu_2", Title: "看 CI", Prompt: "看看 CI", Repeat: schedule.RepeatOnce, At: time.Now().Add(time.Hour), Enabled: true, MachineID: "server"})
	h.sched.RecordRun(schedule.ScheduleRun{Kind: "followup", RefID: "fu_2", Title: "看 CI", At: time.Now().Add(-time.Hour), Status: schedule.RunOK, MachineID: "server", SessionID: "run-1"})
	h.sched.RecordRun(schedule.ScheduleRun{Kind: "followup", RefID: "fu_1", Title: "30 分钟巡检", At: time.Now(), Status: schedule.RunOK, MachineID: "server", SessionID: "run-1"})
	if ok, err := h.sched.DeleteTask(context.Background(), "fu_1"); !ok || err != nil {
		t.Fatalf("delete: %v %v", ok, err)
	}

	copied := "⏰ 30 分钟巡检（你之前安排的跟进）\n\n" + prompt
	for _, a := range []map[string]any{
		{"at": "30m", "prompt": copied, "title": "30 分钟巡检", "new_conversation": true},
		{"at": "30m", "prompt": copied, "new_conversation": true}, // no title: the prompt says which task it is
	} {
		args, _ := json.Marshal(a)
		out, err := h.toolScheduleFollowup(context.Background(), "server", "run-1", args)
		if err != nil || !strings.Contains(out, "fu_1") {
			t.Fatalf("told it was deleted: %q, %v", out, err)
		}
		tasks := h.sched.TasksView(context.Background())
		if len(tasks) != 1 || tasks[0].ID != "fu_2" || !tasks[0].At.After(time.Now().Add(50*time.Minute)) {
			t.Fatalf("the deleted one stays deleted, the other is untouched: %+v", tasks)
		}
	}
	// Something else asked from that conversation is still a new task.
	other, _ := json.Marshal(map[string]any{"at": "2h", "prompt": "提醒我交周报", "title": "交周报"})
	if _, err := h.toolScheduleFollowup(context.Background(), "server", "run-1", other); err != nil {
		t.Fatal(err)
	}
	if n := len(h.sched.TasksView(context.Background())); n != 2 {
		t.Fatalf("a different follow-up is its own task, have %d", n)
	}
}

// A run that cancels its own repeating task and, in the same turn, schedules it again (the same title, to change its rule
// or prompt) gets a new task: the conversation deleted it, the user did not (#9090). Deleted in the app or by another
// conversation's tool while the run was going, it stays deleted (#4792).
func TestARunThatCancelsItsOwnTaskCanScheduleItAgain(t *testing.T) {
	ctx := context.Background()
	const title = "Midday check"
	args, _ := json.Marshal(map[string]any{"cron": "30 12 * * 1-5", "title": title, "prompt": "Look at how today's work is going."})
	for _, tc := range []struct {
		name, by string // by: "app", or the session whose schedule_cancel deletes it
		again    bool
		told     string
	}{
		{"its own conversation", "run-1", true, ""},
		{"the app", "app", false, "assistant-schedule.deleted_not_again"},
		{"another conversation", "run-2", false, "assistant-schedule.deleted_elsewhere_not_again"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeHub()
			f.settings = &Settings{Timezone: "Asia/Shanghai"}
			h := newStorelessService(t, f)
			setTasks(h, schedule.Task{ID: "fu_1", Title: title, Prompt: "Look at how the work is going.", Repeat: schedule.RepeatCron, Cron: "30 12 * * *",
				Enabled: true, LastRun: time.Now().Add(-27 * time.Minute), MachineID: "server", SessionID: "run-1"})
			h.sched.RecordRun(schedule.ScheduleRun{Kind: "routine", RefID: "fu_1", Title: title, At: time.Now().Add(-27 * time.Minute), Status: schedule.RunOK,
				MachineID: "server", SessionID: "run-1"})
			if tc.by == "app" {
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, httptest.NewRequest("DELETE", "/api/v1/assistant/tasks/fu_1", nil))
				if rec.Code != http.StatusOK {
					t.Fatalf("delete in the app: %d %s", rec.Code, rec.Body)
				}
			} else if out, err := h.runTool(ctx, "server", tc.by, "schedule_cancel", json.RawMessage(`{"id":"fu_1"}`)); err != nil || out != "Cancelled." {
				t.Fatalf("cancel: %q %v", out, err)
			}
			out, err := h.toolScheduleFollowup(ctx, "server", "run-1", args)
			if err != nil {
				t.Fatal(err)
			}
			tasks := h.sched.TasksView(ctx)
			if !tc.again {
				if want := i18n.T(i18n.En, tc.told, i18n.Args{"id": "fu_1", "name": title}); out != want || len(tasks) != 0 {
					t.Fatalf("stays deleted, told so: %q (want %q), %+v", out, want, tasks)
				}
				return
			}
			if len(tasks) != 1 || tasks[0].ID == "fu_1" || tasks[0].Title != title || tasks[0].Cron != "30 12 * * 1-5" ||
				!strings.Contains(out, "Scheduled "+tasks[0].ID) {
				t.Fatalf("scheduled again as a new task: %q, %+v", out, tasks)
			}
		})
	}
}

func TestScheduleFollowupEvery(t *testing.T) {
	h := newStorelessService(t, newFakeHub())
	m := "server"
	setTasks(h)
	out, err := h.toolScheduleFollowup(context.Background(), m, "s1", json.RawMessage(`{"every":"2h","prompt":"看看部署","title":"部署巡检"}`))
	if err != nil || !strings.Contains(out, "every 2 hours") {
		t.Fatalf("%q, %v", out, err)
	}
	tasks := h.sched.TasksView(context.Background())
	if len(tasks) != 1 || tasks[0].Repeat != schedule.RepeatInterval || tasks[0].EveryMinutes != 120 || tasks[0].SessionID != "s1" ||
		tasks[0].CreatedBy != "assistant" || tasks[0].PermissionMode != "" {
		t.Fatalf("%+v", tasks)
	}
	if time.Until(tasks[0].At) < 119*time.Minute {
		t.Fatalf("the first run is one interval away: %v", tasks[0].At)
	}
	if _, err := h.toolScheduleFollowup(context.Background(), m, "s1", json.RawMessage(`{"every":"1m","prompt":"x"}`)); err == nil {
		t.Fatal("more often than every 5 minutes is refused")
	}
}

// every is held to the range schedule.CheckTask holds the app to: a task saved every 8 days could not be saved again from the
// app (not even switched off), so the tool refuses it too, and saves nothing.
func TestScheduleFollowupRejectsIntervalOverAWeek(t *testing.T) {
	h := newStorelessService(t, newFakeHub())
	setTasks(h)
	for _, every := range []string{"8d", "169h", "213504d"} {
		args, _ := json.Marshal(map[string]any{"every": every, "prompt": "Check the deploy", "title": "Deploy check"})
		if out, err := h.toolScheduleFollowup(context.Background(), "server", "s1", args); err == nil || !strings.Contains(err.Error(), "7d") {
			t.Fatalf("every=%s is refused with the range: %q, %v", every, out, err)
		}
		if tasks := h.sched.TasksView(context.Background()); len(tasks) != 0 {
			t.Fatalf("every=%s saves nothing: %+v", every, tasks)
		}
	}
	if _, err := h.toolScheduleFollowup(context.Background(), "server", "s1", json.RawMessage(`{"every":"7d","prompt":"x"}`)); err != nil {
		t.Fatalf("every 7 days is the longest allowed: %v", err)
	}
	tasks := h.sched.TasksView(context.Background())
	if len(tasks) != 1 || tasks[0].EveryMinutes != schedule.MaxEvery {
		t.Fatalf("one task every 7 days: %+v", tasks)
	}
	if err := schedule.CheckTask(&tasks[0], time.Now()); err != nil {
		t.Fatalf("the app can save it again: %v", err)
	}
}

// A run rescheduling its one-off task more than 7 days out keeps it a one-off: promoted into an interval it would be
// one the app refuses to save again.
func TestScheduleOwnKeepsLongRelativeAOneOff(t *testing.T) {
	f := newFakeHub()
	f.settings = &Settings{Timezone: "Asia/Shanghai"}
	h := newStorelessService(t, f)
	prompt := "Check the renewal, then use schedule_followup (at=30d, the same prompt) to schedule the next one."
	setTasks(h, schedule.Task{ID: "fu_1", Title: "Renewal", Prompt: prompt, Repeat: schedule.RepeatOnce, At: time.Now().Add(-time.Minute),
		LastRun: time.Now(), MachineID: "server"})
	h.sched.RecordRun(schedule.ScheduleRun{Kind: "followup", RefID: "fu_1", Status: schedule.RunOK, MachineID: "server", SessionID: "run-1"})

	args, _ := json.Marshal(map[string]any{"at": "30d", "prompt": prompt, "title": "Renewal"})
	out, err := h.toolScheduleFollowup(context.Background(), "server", "run-1", args)
	if err != nil || !strings.Contains(out, "Rescheduled fu_1") {
		t.Fatalf("rescheduled: %q, %v", out, err)
	}
	tasks := h.sched.TasksView(context.Background())
	if len(tasks) != 1 || tasks[0].ID != "fu_1" || tasks[0].Repeat != schedule.RepeatOnce || tasks[0].EveryMinutes != 0 || !tasks[0].Enabled ||
		time.Until(tasks[0].At) < 29*24*time.Hour {
		t.Fatalf("the same one-off, 30 days out: %+v", tasks)
	}
	if err := schedule.CheckTask(&tasks[0], time.Now()); err != nil {
		t.Fatalf("the app can save it again: %v", err)
	}
}

func TestCheckTask(t *testing.T) {
	now := time.Now()
	ok := []schedule.Task{
		{Repeat: schedule.RepeatDaily, Title: "早报", Prompt: "x", Time: "09:00", Weekdays: []int{5, 1, 1}},
		{Repeat: schedule.RepeatInterval, Prompt: "x", EveryMinutes: 30, PermissionMode: "bypassPermissions", Effort: "high", Launcher: "claude-fast"},
		{Repeat: schedule.RepeatOnce, Prompt: "x", At: now.Add(time.Hour), Enabled: true, PermissionMode: "acceptEdits"},
		{Repeat: schedule.RepeatOnce, Prompt: "x", At: now.Add(-time.Hour)},                                    // off: a past time is fine
		{Repeat: schedule.RepeatOnce, Prompt: "x", At: now.Add(time.Hour), Launcher: "codex", Effort: "ultra"}, // #6181: a codex task takes its launcher's own levels
	}
	for _, task := range ok {
		if err := schedule.CheckTask(&task, now); err != nil {
			t.Fatalf("%+v: %v", task, err)
		}
	}
	d := ok[0]
	_ = schedule.CheckTask(&d, now)
	if len(d.Weekdays) != 2 || d.Weekdays[0] != 1 {
		t.Fatalf("weekdays tidied: %v", d.Weekdays)
	}
	bad := []schedule.Task{
		{Repeat: schedule.RepeatDaily, Title: "x", Prompt: "x", Time: "9am"},
		{Repeat: schedule.RepeatDaily, Title: "x", Prompt: "x", Time: "09:00", Weekdays: []int{0}},
		{Repeat: schedule.RepeatInterval, Prompt: "x", EveryMinutes: 2},
		{Repeat: schedule.RepeatOnce, Prompt: "x", At: now.Add(-time.Hour), Enabled: true},
		{Repeat: schedule.RepeatOnce, Prompt: "x", At: now.Add(time.Hour), PermissionMode: "yolo"},
		{Repeat: schedule.RepeatOnce, Prompt: "x", At: now.Add(time.Hour), Effort: "very high"},
		{Repeat: schedule.RepeatOnce, Prompt: "x", At: now.Add(time.Hour), Effort: "auto"}, // no level of its own
		{Repeat: schedule.RepeatOnce, Prompt: "x", At: now.Add(time.Hour), Launcher: "rm -rf"},
		{Repeat: "weekly", Prompt: "x"},
		{Repeat: schedule.RepeatOnce, At: now.Add(time.Hour)},
	}
	for _, task := range bad {
		if err := schedule.CheckTask(&task, now); err == nil {
			t.Fatalf("%+v should be refused", task)
		}
	}
}

func TestEditTask(t *testing.T) {
	now := time.Now()
	old := schedule.Task{ID: "p", Repeat: schedule.RepeatInterval, EveryMinutes: 30, At: now.Add(10 * time.Minute), Enabled: true, SessionID: "s1",
		MachineID: "server", LastStatus: schedule.RunOK, CreatedBy: "assistant"}
	in := old
	in.LastStatus, in.CreatedBy, in.SessionID, in.MachineID = "", "", "s-other", "elsewhere"
	in.PermissionMode = "bypassPermissions"
	got := schedule.EditTask(old, in, now)
	if got.LastStatus != schedule.RunOK || got.CreatedBy != "assistant" || got.SessionID != "s1" || got.MachineID != "server" ||
		got.PermissionMode != "bypassPermissions" || !got.At.Equal(old.At) {
		t.Fatalf("the hub's fields stay, the conversation can't be pointed elsewhere, the next run stays: %+v", got)
	}
	in.EveryMinutes, in.SessionID = 60, ""
	got = schedule.EditTask(old, in, now)
	if got.SessionID != "" || !got.At.Equal(now.Add(time.Hour)) {
		t.Fatalf("a new interval starts from now; clearing the conversation means a new one each run: %+v", got)
	}
}

func TestTaskRoutes(t *testing.T) {
	f := newFakeHub().withMachine()
	f.zshrc = map[string][]proto.Launcher{"server": {{Name: "claude-fast"}}}
	h := newTestService(t, f)
	setTasks(h, schedule.Task{ID: "morning", Title: "早报", Prompt: "x", Repeat: schedule.RepeatDaily, Time: "09:00", Enabled: true},
		schedule.Task{ID: "fu_1", Title: "巡检", Prompt: "y", Repeat: schedule.RepeatInterval, EveryMinutes: 30, At: time.Now().Add(time.Minute), Enabled: true,
			MachineID: "server"})
	mux := h // the routes the hub relays
	do := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		return rec
	}
	rec := do("GET", "/api/v1/assistant/tasks", "")
	if !strings.Contains(rec.Body.String(), `"repeat":"interval"`) || !strings.Contains(rec.Body.String(), `"next_run"`) {
		t.Fatalf("list: %s", rec.Body)
	}
	rec = do("PUT", "/api/v1/assistant/tasks/fu_1", `{"title":"巡检","prompt":"y","repeat":"interval","every_minutes":30,"enabled":true,"permission_mode":"acceptEdits","effort":"low","launcher":"claude-fast"}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"permission_mode":"acceptEdits"`) {
		t.Fatalf("put: %d %s", rec.Code, rec.Body)
	}
	if rec = do("PUT", "/api/v1/assistant/tasks/fu_1", `{"title":"巡检","prompt":"y","repeat":"interval","every_minutes":30,"permission_mode":"yolo"}`); rec.Code != 400 {
		t.Fatalf("an unknown mode is refused: %d", rec.Code)
	}
	rec = do("POST", "/api/v1/assistant/tasks", `{"title":"喝水","prompt":"提醒我喝水","repeat":"once","at":"2099-01-01T09:00:00Z","enabled":true,"session_id":"s9"}`)
	var created struct{ Task schedule.Task }
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if rec.Code != 200 || created.Task.ID == "" || created.Task.SessionID != "" || created.Task.MachineID == "" && h.hello(context.Background()).Assistant.MachineID != "" {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	if n := len(h.sched.TasksView(context.Background())); n != 3 {
		t.Fatalf("updating one task leaves the other tasks alone, have %d", n)
	}
	if p, _ := taskByID(h, "fu_1"); p.PermissionMode != "acceptEdits" {
		t.Fatal("and their settings")
	}
	if rec = do("DELETE", "/api/v1/assistant/tasks/fu_1", ""); rec.Code != 200 {
		t.Fatalf("delete: %d", rec.Code)
	}
	if rec = do("DELETE", "/api/v1/assistant/tasks/fu_1", ""); rec.Code != 404 {
		t.Fatalf("delete twice: %d", rec.Code)
	}
}

func TestStripScheduleHeader(t *testing.T) {
	in := "⏰ 30 分钟巡检（你之前安排的跟进）\n（本该 10-31 11:00 运行，Persona 当时没在运行，晚了 25 分钟；看看还有没有必要按原计划做。）\n\n" +
		"⏰ 30 分钟巡检（定时任务，每 30 分钟）\n（Persona 会按时再运行它，不用再用 schedule_followup 安排下一次。）\n\n跑 detect.sh"
	if got := schedule.StripScheduleHeader(in); got != "跑 detect.sh" {
		t.Fatalf("%q", got)
	}
	// The English headers the templates render now.
	in = "⏰ Patrol every 30 minutes (a follow-up you scheduled)\n(It was due at 10-31 11:00, when Persona was not running, so it is 25 min late; check whether the original plan still makes sense.)\n\n" +
		"⏰ Patrol every 30 minutes (scheduled task, every 30 minutes)\n(Persona runs it again on time; do not schedule the next run with schedule_followup.)\n\nrun detect.sh"
	if got := schedule.StripScheduleHeader(in); got != "run detect.sh" {
		t.Fatalf("%q", got)
	}
	if got := schedule.StripScheduleHeader("⏰ 提醒我喝水"); got != "⏰ 提醒我喝水" {
		t.Fatalf("a prompt of the user's own is kept: %q", got)
	}
}

func scheduleStore(t *testing.T) *managerstore.Store {
	t.Helper()
	url := dbtest.Path(t)
	database, err := managerstore.Open(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	for _, k := range []string{schedule.TasksKey, schedule.RoutinesKey, schedule.FollowupsKey, schedule.RunsKey} {
		if err := database.PutSetting(context.Background(), k, nil); err != nil {
			t.Fatal(err)
		}
	}
	return database
}

func waitRuns(t *testing.T, s *Service, n int) []schedule.ScheduleRun {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		sc := snapshotSchedule(s, context.Background())

		runs := slices.DeleteFunc(sc.runs, func(r schedule.ScheduleRun) bool { return r.Phase == schedule.PhaseStarting })
		if len(runs) >= n {
			return runs
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %d runs, have %+v", n, runs)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The first hub with one task list moves the routines and follow-ups over: ids, times and last runs kept, the
// follow-up still runs once, the old list is emptied, and a second boot doesn't move anything again.
func TestTasksMovedFromTheOldLists(t *testing.T) {
	store := scheduleStore(t)
	ctx := context.Background()
	loc, _ := time.LoadLocation("Asia/Shanghai")
	due := time.Now().Add(-time.Minute).Truncate(time.Second)
	// The morning briefing twelve hours from now, never a fixed 09:00: with no last run a daily routine catches up the last couple of
	// minutes, so a run just after 09:00 Shanghai time ran it too and saw two runs (#664).
	morning := time.Now().In(loc).Add(12 * time.Hour).Format("15:04")
	if err := store.PutSetting(ctx, schedule.RoutinesKey, []schedule.Routine{{ID: "morning", Title: "早报", Prompt: "x", Time: morning, Enabled: true,
		LastStatus: schedule.RunOK}}); err != nil {
		t.Fatal(err)
	}
	if err := store.PutSetting(ctx, schedule.FollowupsKey, []schedule.Followup{{ID: "fu_p", At: due, Title: "30 分钟巡检",
		Prompt: "⏰ 30 分钟巡检（你之前安排的跟进）\n\n巡检", MachineID: "server"}}); err != nil {
		t.Fatal(err)
	}
	boot := func() *Service {
		f := newFakeHub()
		f.settings = &Settings{Timezone: loc.String()}
		return newServiceOn(t, f, store)
	}
	h1 := boot()
	tasks := h1.sched.TasksView(ctx)
	if len(tasks) != 2 || tasks[0].ID != "morning" || tasks[0].Repeat != schedule.RepeatDaily || tasks[0].LastStatus != schedule.RunOK ||
		tasks[1].ID != "fu_p" || tasks[1].Repeat != schedule.RepeatOnce || !tasks[1].At.Equal(due) || tasks[1].Prompt != "巡检" || !tasks[1].Enabled {
		t.Fatalf("moved: %+v", tasks)
	}
	var old []schedule.Followup
	if _, err := store.Setting(ctx, schedule.FollowupsKey, &old); err != nil || len(old) != 0 {
		t.Fatalf("the old follow-ups are emptied: %+v, %v", old, err)
	}
	h1.sched.RunDue(ctx, time.Now())
	waitRuns(t, h1, 1)

	h2 := boot()
	h2.sched.RunDue(ctx, time.Now())
	if runs := snapshotSchedule(h2, ctx).runs; len(runs) != 1 || runs[0].RefID != "fu_p" {
		t.Fatalf("after a restart the patrol doesn't run again: %+v", runs)
	}
	if views := h2.sched.TasksView(ctx); len(views) != 2 || views[1].ActiveRun == nil || views[1].ActiveRun.RetryAt.IsZero() {
		t.Fatalf("nothing moved twice, and the one-off that could not start still waits for its retry: %+v", views)
	}
}

// The schedule lives in SQLite: after a restart nothing runs twice, a follow-up missed while the hub was down runs
// once (late), a routine missed by long is skipped, and the history keeps all of it.
func TestScheduleAcrossHubRestart(t *testing.T) {
	store := scheduleStore(t)
	loc, _ := time.LoadLocation("Asia/Shanghai")
	at := func(h, m int) time.Time { return time.Date(2026, 10, 26, h, m, 0, 0, loc) }
	boot := func() *Service {
		f := newFakeHub()
		f.settings = &Settings{Timezone: "Asia/Shanghai"}
		return newServiceOn(t, f, store)
	}
	h1 := boot()
	sc := snapshotSchedule(h1, context.Background())

	sc.tasks = []schedule.Task{{ID: "r9", Title: "早报", Prompt: "x", Repeat: schedule.RepeatDaily, Time: "09:00", Enabled: true, LastRun: at(9, 0).Add(-24 * time.Hour)},
		{ID: "r11", Title: "午报", Prompt: "x", Repeat: schedule.RepeatDaily, Time: "11:00", Enabled: true, LastRun: at(11, 0).Add(-24 * time.Hour)},
		{ID: "f1", Repeat: schedule.RepeatOnce, At: at(9, 0), Prompt: "y", Enabled: true},
		{ID: "f2", Repeat: schedule.RepeatOnce, At: at(10, 0), Title: "看部署", Prompt: "z", Enabled: true}}
	storeScheduleTasks(t, h1, sc.tasks)

	h1.sched.RunDue(context.Background(), at(9, 0).Add(2*time.Second))
	runs := waitRuns(t, h1, 2) // no assistant machine here: the routine waits for one (skipped, schedule_ready.go), the
	for _, r := range runs {   // one-off is not held back and fails to start; both say so
		want := schedule.RunSkipped
		if r.RefID == "f1" {
			want = schedule.RunFailed
		}
		if r.Status != want || r.Error == "" || !r.Due.Equal(at(9, 0)) {
			t.Fatalf("run %+v", r)
		}
	}

	// The hub restarts at 09:01 and stays down until 11:45.
	h2 := boot()
	h2.sched.RunDue(context.Background(), at(9, 1))
	if n := len(snapshotSchedule(h2, context.Background()).runs); n != 2 {
		t.Fatalf("after the restart nothing is due again, have %d runs", n)
	}
	h2.sched.RunDue(context.Background(), at(11, 45))
	runs = waitRuns(t, h2, 4)
	byRef := map[string]schedule.ScheduleRun{}
	for _, r := range runs[2:] {
		byRef[r.RefID] = r
	}
	if r := byRef["r11"]; r.Status != schedule.RunSkipped || !r.Due.Equal(at(11, 0)) {
		t.Fatalf("the 11:00 routine missed by 45 minutes is skipped: %+v", r)
	}
	if r := byRef["f2"]; r.Kind != "followup" || !r.Due.Equal(at(10, 0)) {
		t.Fatalf("the missed follow-up still runs: %+v", r)
	}
	late := schedule.Task{Repeat: schedule.RepeatOnce, Title: "看部署", Prompt: "z"}
	if p := schedule.TaskPrompt(late, at(10, 0), at(11, 45), loc, false, false); !strings.Contains(p, "1 h late") || !strings.Contains(p, "10-26 10:00") {
		t.Fatalf("a late follow-up is told so: %q", p)
	}
	if p := schedule.TaskPrompt(late, at(10, 0), at(10, 0).Add(30*time.Second), loc, false, false); strings.Contains(p, "It was due at") {
		t.Fatalf("an on-time follow-up is not: %q", p)
	}

	// A third boot sees the same history and the tasks' last status.
	h3 := boot()
	sc3 := snapshotSchedule(h3, context.Background())
	if len(sc3.runs) != 4 {
		t.Fatalf("reloaded %d runs", len(sc3.runs))
	}
	for _, r := range sc3.tasks {
		if r.LastStatus == "" {
			t.Fatalf("task %s has no last status", r.ID)
		}
	}
	if next := h3.sched.NextDue(context.Background(), at(11, 46)); !next.Equal(at(9, 0).Add(24 * time.Hour)) {
		t.Fatalf("next due %v, want tomorrow 09:00", next)
	}
}

// flakyScheduleStore keeps settings in memory; reads fail while failRead is set.
type flakyScheduleStore struct {
	memStore
	noPlans
	mu       sync.Mutex
	failRead bool
	data     map[string][]byte
	puts     int
}

func (s *flakyScheduleStore) Setting(_ context.Context, key string, out any) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failRead {
		return false, errors.New("database unavailable")
	}
	b, ok := s.data[key]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(b, out)
}

func (s *flakyScheduleStore) PutSetting(ctx context.Context, key string, v any) error {
	return s.PutSettings(ctx, map[string]any{key: v})
}

func (s *flakyScheduleStore) PutSettings(_ context.Context, values map[string]any) error {
	encoded := make(map[string][]byte, len(values))
	for key, v := range values {
		b, err := pgjson.Marshal(v)
		if err != nil {
			return err
		}
		encoded[key] = b
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, b := range encoded {
		s.data[key] = b
	}
	s.puts += len(encoded)
	return nil
}

// failReads sets whether reads fail and starts counting writes again; the service's goroutines use the store
// meanwhile, so the test goes through the lock too.
func (s *flakyScheduleStore) failReads(fail bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failRead, s.puts = fail, 0
}

// writes is how many writes there were since failReads.
func (s *flakyScheduleStore) writes() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.puts
}

// A failed read used to mark the schedule loaded with the two default routines, and the next save wrote them over
// the stored routines and follow-ups (found in review, 2026-11-02). Now nothing is written, and nothing is changed in
// memory either, until a read succeeds: the tools and the app get an error, the scheduler skips its turn.
func TestScheduleReadFailureNeverOverwrites(t *testing.T) {
	ctx := context.Background()
	store := &flakyScheduleStore{data: map[string][]byte{}}
	// Lists from before tasks were one: the first successful read moves them over (and writes).
	_ = store.PutSetting(ctx, schedule.RoutinesKey, []schedule.Routine{{ID: "rt_mine", Title: "我的", Prompt: "p", Time: "08:00", Enabled: true}})
	_ = store.PutSetting(ctx, schedule.FollowupsKey, []schedule.Followup{{ID: "fu_mine", At: time.Now().Add(time.Hour).UTC(), Prompt: "q"}})
	before := map[string]string{}
	for k, v := range store.data {
		before[k] = string(v)
	}
	store.puts, store.failRead = 0, true
	h := newServiceOn(t, newFakeHub(), store)
	m := "server"

	if _, err := h.toolScheduleFollowup(ctx, m, "s1", json.RawMessage(`{"at":"30m","prompt":"y"}`)); !errors.Is(err, schedule.ErrScheduleUnavailable) {
		t.Fatalf("schedule_followup while unreadable: %v", err)
	}
	if _, err := h.sched.DeleteTask(ctx, "rt_mine"); !errors.Is(err, schedule.ErrScheduleUnavailable) {
		t.Fatalf("delete while unreadable: %v", err)
	}
	if got := h.describeSchedule(ctx, ""); got != schedule.ErrScheduleUnavailable.Error() {
		t.Fatalf("list_followups while unreadable: %q", got)
	}
	h.sched.RecordRun(schedule.ScheduleRun{Kind: "routine", RefID: "rt_mine", Status: "ok", At: time.Now().UTC()})
	h.sched.RunDue(ctx, time.Now())
	if next := h.sched.NextDue(ctx, time.Now()); !next.IsZero() {
		t.Fatalf("next due while unreadable: %v", next)
	}
	mux := h // the routes the hub relays
	for _, req := range []struct{ method, path, body string }{
		{"GET", "/api/v1/assistant/tasks", ""},
		{"GET", "/api/v1/assistant/runs", ""},
		{"POST", "/api/v1/assistant/tasks", `{"title":"喝水","prompt":"提醒我喝水","repeat":"once","at":"2099-01-01T09:00:00Z","enabled":true}`},
		{"PUT", "/api/v1/assistant/tasks/rt_mine", `{"title":"我的","prompt":"p","repeat":"daily","time":"08:00","enabled":false}`},
		{"POST", "/api/v1/assistant/tasks/rt_mine/run", ""},
		{"POST", "/api/v1/assistant/tasks/rt_mine/fresh", ""},
		{"DELETE", "/api/v1/assistant/tasks/fu_mine", ""},
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(req.method, req.path, strings.NewReader(req.body)))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s %s while unreadable: %d %s", req.method, req.path, rec.Code, rec.Body)
		}
	}
	if store.puts != 0 {
		t.Fatalf("%d writes while the schedule could not be read", store.puts)
	}
	for k, v := range store.data {
		if before[k] != string(v) {
			t.Fatalf("%s changed while unreadable: %s", k, v)
		}
	}

	// Once the database answers, the stored lists come back (not the defaults) and changes are saved again.
	store.mu.Lock()
	store.failRead = false
	store.mu.Unlock()
	tasks := h.sched.TasksView(ctx)
	if len(tasks) != 2 || tasks[0].ID != "rt_mine" || tasks[1].ID != "fu_mine" {
		t.Fatalf("tasks after recovery: %+v", tasks)
	}
	puts := store.puts
	if ok, err := h.sched.DeleteTask(ctx, "fu_mine"); !ok || err != nil {
		t.Fatalf("delete after recovery: %v, %v", ok, err)
	}
	if store.puts == puts {
		t.Fatal("a change after recovery is saved")
	}
}

// With nothing stored yet (a new hub), the defaults are the schedule and saving them is fine.
func TestScheduleDefaultsWhenNothingStored(t *testing.T) {
	ctx := context.Background()
	h := newServiceOn(t, newFakeHub(), &flakyScheduleStore{data: map[string][]byte{}})
	if err := h.sched.ScheduleReadable(ctx); err != nil {
		t.Fatal(err)
	}
	if tasks := h.sched.TasksView(ctx); len(tasks) != len(schedule.DefaultRoutines("")) {
		t.Fatalf("defaults: %+v", tasks)
	}
}

// From the model configuration: a task never carries a model of its own.
func TestTaskEditsCannotCreateModelOverrides(t *testing.T) {
	old := schedule.Task{ID: "one", Launcher: "old", Model: "old-model", Effort: "high"}
	in := schedule.Task{Title: "任务", Launcher: "requested", Model: "requested-model", Effort: "low", PermissionMode: "bypassPermissions"}
	task := schedule.EditTask(old, in, old.CreatedAt)
	if task.Launcher != "" || task.Model != "" || task.Effort != "" || task.PermissionMode != "bypassPermissions" {
		t.Fatalf("task edit created a hidden model override: %+v", task)
	}
}

// A task switched on again, or retimed to earlier today, after its time has gone by: the run due before that is no
// run the hub missed, so nothing is recorded as "Persona was down and missed the time" and the next run comes as usual (#3816).
// Retimed to later today it still runs today; a hub that really was down still records the miss.
func TestNoMissRecordedForARunBeforeTheTaskWasArmed(t *testing.T) {
	f := readyHub() // a set-up computer: a skip here is a missed time, not one for want of a computer
	f.settings = &Settings{Timezone: "Asia/Shanghai"}
	h := newStorelessService(t, f)
	loc, _ := time.LoadLocation("Asia/Shanghai")
	wed := func(hh, mm int) time.Time { return time.Date(2026, 11, 4, hh, mm, 0, 0, loc) }
	off := schedule.Task{ID: "r", Title: "早报", Prompt: "x", Repeat: schedule.RepeatDaily, Time: "09:00", Enabled: false, LastRun: wed(9, 0).Add(-5 * 24 * time.Hour)}
	on := off
	on.Enabled = true
	schedule.Rearm(off, &on, wed(10, 0)) // switched on at 10:00, an hour after its time
	moved := schedule.Task{ID: "m", Title: "午报", Prompt: "y", Repeat: schedule.RepeatDaily, Time: "11:00", Enabled: true, LastRun: wed(11, 0).Add(-24 * time.Hour)}
	earlier := moved
	earlier.Time = "09:00"
	schedule.Rearm(moved, &earlier, wed(10, 0)) // at 10:00, 11:00 → 09:00
	later := schedule.Task{ID: "l", Title: "晚报", Prompt: "z", Repeat: schedule.RepeatDaily, Time: "09:00", Enabled: true, LastRun: wed(9, 0).Add(-24 * time.Hour)}
	retimed := later
	retimed.Time = "10:20"
	schedule.Rearm(later, &retimed, wed(10, 0)) // moved to later today
	down := schedule.Task{ID: "d", Title: "日报", Prompt: "w", Repeat: schedule.RepeatDaily, Time: "09:00", Enabled: true, LastRun: wed(9, 0).Add(-24 * time.Hour)}
	setTasks(h, on, earlier, retimed, down)

	h.sched.RunDue(context.Background(), wed(10, 1))
	h.sched.WaitForDueRuns()
	for _, id := range []string{"r", "m"} {
		if r, _ := taskByID(h, id); r.LastStatus == schedule.RunSkipped || !r.LastRun.Before(wed(10, 0)) {
			t.Fatalf("%s: armed after its time, nothing is due or missed today: %+v", id, r)
		}
	}
	if r, _ := taskByID(h, "d"); r.LastStatus != schedule.RunSkipped {
		t.Fatalf("a task the hub really missed still records it: %+v", r)
	}
	sc := snapshotSchedule(h, context.Background())

	for _, run := range sc.runs {
		if run.RefID == "r" || run.RefID == "m" {

			t.Fatalf("no run recorded for a task armed after its time: %+v", run)
		}
	}

	h.sched.RunDue(context.Background(), wed(10, 21))
	h.sched.WaitForDueRuns()
	if r, _ := taskByID(h, "l"); !r.LastRun.Equal(wed(10, 21)) || r.LastStatus == schedule.RunSkipped {
		t.Fatalf("retimed to later today, it runs today: %+v", r)
	}
	// Thursday they run as ever.
	thu := wed(9, 1).Add(24 * time.Hour)
	h.sched.RunDue(context.Background(), thu)
	h.sched.WaitForDueRuns()
	for _, id := range []string{"r", "m"} {
		if r, _ := taskByID(h, id); !r.LastRun.Equal(thu) || r.LastStatus == schedule.RunSkipped {
			t.Fatalf("%s runs the next day: %+v", id, r)
		}
	}
}

// schedule.Rearm marks a daily task only when it starts counting anew: created, switched on, retimed or given other days.
func TestRearm(t *testing.T) {
	now := time.Date(2026, 11, 4, 10, 0, 0, 0, time.UTC)
	base := schedule.Task{Repeat: schedule.RepeatDaily, Time: "09:00", Weekdays: []int{1, 2}, Enabled: true}
	for _, c := range []struct {
		name string
		old  schedule.Task
		edit func(*schedule.Task)
		want bool
	}{
		{"new", schedule.Task{}, func(*schedule.Task) {}, true},
		{"switched on", schedule.Task{Repeat: schedule.RepeatDaily, Time: "09:00", Weekdays: []int{1, 2}}, func(*schedule.Task) {}, true},
		{"retimed", base, func(t *schedule.Task) { t.Time = "08:00" }, true},
		{"other days", base, func(t *schedule.Task) { t.Weekdays = []int{1} }, true},
		{"prompt only", base, func(t *schedule.Task) { t.Prompt = "新的" }, false},
		{"switched off", base, func(t *schedule.Task) { t.Enabled = false }, false},
	} {
		t2 := base
		c.edit(&t2)
		schedule.Rearm(c.old, &t2, now)
		if got := !t2.ArmedAt.IsZero(); got != c.want {
			t.Errorf("%s: armed %v, want %v", c.name, got, c.want)
		}
	}
}

// A task created, or retimed, during its own minute still runs today: at 10:05:20 the owner sets one for 10:05 to
// try it (review of #3915: armed at 10:05:20 it waited until tomorrow). Through the app's routes, as the app does it.
func TestTaskArmedDuringItsMinuteRunsToday(t *testing.T) {
	f := readyHub() // a set-up computer: a skip here is a missed time, not one for want of a computer
	f.settings = &Settings{Timezone: "Asia/Shanghai"}
	h := newStorelessService(t, f)
	loc, _ := time.LoadLocation("Asia/Shanghai")
	at := time.Date(2026, 11, 4, 10, 5, 20, 0, loc)

	created := schedule.Task{ID: "c", Title: "试一下", Prompt: "x", Repeat: schedule.RepeatDaily, Time: "10:05", Enabled: true}
	schedule.Rearm(schedule.Task{}, &created, at) // created at 10:05:20
	ran := schedule.Task{ID: "r", Title: "早报", Prompt: "y", Repeat: schedule.RepeatDaily, Time: "09:00", Enabled: true, LastRun: at.Add(-24 * time.Hour)}
	retimed := ran
	retimed.Time = "10:05"
	schedule.Rearm(ran, &retimed, at) // retimed to 10:05 at 10:05:20
	setTasks(h, created, retimed)

	h.sched.RunDue(context.Background(), at.Add(time.Second))
	h.sched.WaitForDueRuns()
	for _, id := range []string{"c", "r"} {
		if r, _ := taskByID(h, id); !r.LastRun.Equal(at.Add(time.Second)) || r.LastStatus == schedule.RunSkipped {
			t.Fatalf("%s, armed during its minute, runs today: %+v", id, r)
		}
	}

	// The app's PUT arms it the same way: switched on during its minute, it runs at once.
	h2 := newStorelessService(t, newFakeHub())
	if sec := time.Now().Second(); sec >= 57 {
		time.Sleep(time.Duration(61-sec) * time.Second) // not across a minute's end
	}
	now := time.Now().In(time.Local)
	hhmm := now.Format("15:04")
	setTasks(h2, schedule.Task{ID: "a", Title: "试", Prompt: "z", Repeat: schedule.RepeatDaily, Time: hhmm, Enabled: false, LastRun: now.Add(-48 * time.Hour)})
	rec := httptest.NewRecorder()
	h2.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/v1/assistant/tasks/a",
		strings.NewReader(`{"title":"试","prompt":"z","repeat":"daily","time":"`+hhmm+`","enabled":true}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT: %d %s", rec.Code, rec.Body)
	}
	a, _ := taskByID(h2, "a")
	if a.ArmedAt.IsZero() || !a.ArmedAt.Before(now.Truncate(time.Minute)) {
		t.Fatalf("armed from the start of the minute: %v (now %v)", a.ArmedAt, now)
	}
	if next := schedule.NextRun(a, a.ArmedAt, time.Local); next.After(now) {
		t.Fatalf("switched on during its minute, its run is due now, not %v", next)
	}
}

// A hub set up before kept its morning / evening briefing prompts as they were saved: one byte for byte an earlier default gets the
// current default when the schedule is read, so the morning briefing puts what waits on the owner first. One the owner changed,
// even by a character, and another task holding the old text, are left alone.

func TestSchedulePersistsDefaultReportsAfterUpgrade(t *testing.T) {
	formerM := schedule.FormerMorningRoutines()

	store := &flakyScheduleStore{data: map[string][]byte{}}
	if err := store.PutSetting(context.Background(), schedule.TasksKey, []schedule.Task{{ID: "morning", Title: "早报", Repeat: schedule.RepeatDaily, Time: "09:00",
		Enabled: true, Prompt: formerM[1]}}); err != nil {
		t.Fatal(err)
	}
	h := newServiceOn(t, newFakeHub(), store)
	if got, _ := taskByID(h, "morning"); got.Prompt != prompts.RenderMorningRoutine() {
		t.Fatalf("loaded: %q", got.Prompt)
	}
	var saved []schedule.Task
	if _, err := store.Setting(context.Background(), schedule.TasksKey, &saved); err != nil || len(saved) != 1 || saved[0].Prompt != prompts.RenderMorningRoutine() {
		t.Fatalf("saved: %+v %v", saved, err)
	}
}

func (s *Service) toolScheduleFollowup(ctx context.Context, machine, session string, args json.RawMessage) (string, error) {
	return s.sched.ToolScheduleFollowup(ctx, machine, session, args)
}
