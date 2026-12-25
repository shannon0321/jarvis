package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// A run in progress, and one a hub restart cut short, never shows its own start time with an earlier run's outcome
// (#10182). A daily 08:45 task whose run the day before failed (the disk was full) read 「上次 11-16 08:45 失败：write …」
// while its 11-16 08:45 run was still starting: the scheduler moves last_run when a run starts and last_status /
// last_error only when it is recorded. The outcome stays paired with its own run time (schedule.Task.lastShown).

const inProgressPrevErr = "write /home/me/.persona/launcher-settings.json: no space left on device"

// inProgressTask is the daily task as stored before 11-16 08:45, by a hub from before StatusRun: its 11-15 run failed.
func inProgressTask(prev time.Time) schedule.Task {
	return schedule.Task{ID: "brief", Title: "早报", Prompt: "整理今天的日程和待办", Repeat: schedule.RepeatDaily, Time: "08:45", Enabled: true,
		LastRun: prev.UTC(), LastStatus: schedule.RunFailed, LastError: inProgressPrevErr}
}

// lastRunShown is what one view of the task says of its last run.
type lastRunShown struct {
	view           string
	at             time.Time
	status, reason string
}

// checkLastRunShown fails when a view pairs this run's start (at or after begin) with the earlier run's failure, or
// shows the earlier run's time with anything but that run's own outcome.
func checkLastRunShown(t *testing.T, s lastRunShown, prev, begin time.Time) {
	t.Helper()
	switch {
	case s.at.IsZero():
		t.Errorf("%s: no last run shown, the 11-15 run failed: %+v", s.view, s)
	case !s.at.Before(begin):
		if s.status == schedule.RunFailed || strings.Contains(s.reason, "no space") {
			t.Errorf("%s: this run's start %s is shown with the 11-15 run's failure (status %q, %q)", s.view,
				s.at.Format(time.RFC3339), s.status, s.reason)
		}
	case s.at.Equal(prev):
		if s.status != schedule.RunFailed || !strings.Contains(s.reason, "no space") {
			t.Errorf("%s: the 11-15 run's time with another outcome: %+v", s.view, s)
		}
	default:
		t.Errorf("%s: a last run that is neither this one nor the 11-15 one: %+v", s.view, s)
	}
}

// checkRecorded fails unless a view shows this run (started at or after begin) with its own outcome.
func checkRecorded(t *testing.T, s lastRunShown, begin time.Time) {
	t.Helper()
	if s.at.Before(begin) || s.status == "" || strings.Contains(s.reason, "no space") {
		t.Errorf("%s: once recorded, this run is shown with its own outcome: %+v", s.view, s)
	}
}

// appShown is the task's last_run / last_status / last_error as the apps get them (GET /api/v1/assistant/tasks), and
// all its fields.
func appShown(t *testing.T, h *Service, view string) (lastRunShown, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/assistant/tasks", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("%s: GET tasks: %d %s", view, rec.Code, rec.Body)
	}
	var list struct {
		Tasks []json.RawMessage `json:"tasks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("%s: %v (%s)", view, err, rec.Body)
	}
	for _, raw := range list.Tasks {
		var v struct {
			ID         string    `json:"id"`
			LastRun    time.Time `json:"last_run"`
			LastStatus string    `json:"last_status"`
			LastError  string    `json:"last_error"`
		}
		var fields map[string]any
		if err := json.Unmarshal(raw, &v); err != nil || json.Unmarshal(raw, &fields) != nil {
			t.Fatalf("%s: %v (%s)", view, err, raw)
		}
		if v.ID == "brief" {
			return lastRunShown{view: view, at: v.LastRun, status: v.LastStatus, reason: v.LastError}, fields
		}
	}
	t.Fatalf("%s: no task brief in %s", view, rec.Body)
	return lastRunShown{}, nil
}

// Read the views inside assistant.send, between starting a run and recording its outcome.
func TestARunInProgressDoesNotShowTheLastRunsFailure(t *testing.T) {
	loc := mustZone(t, "Asia/Shanghai")
	prev := time.Date(2026, 11, 15, 8, 45, 4, 0, loc)
	for _, tc := range []struct {
		name string
		run  func(h *Service, start time.Time)
	}{
		{"scheduled", func(h *Service, start time.Time) {
			h.sched.RunDue(context.Background(), start)
			h.sched.WaitForDueRuns()
		}},
		{"run now", func(h *Service, _ time.Time) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/assistant/tasks/brief/run", nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("Run now: %d %s", rec.Code, rec.Body)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := readyHub()
			f.settings = &Settings{Timezone: "Asia/Shanghai"}
			h := newStorelessService(t, f)
			setTasks(h, inProgressTask(prev))
			start := time.Date(2026, 11, 16, 8, 45, 5, 0, loc)
			begin := start
			if tc.name == "run now" {
				begin = time.Now().Truncate(time.Second)
			}
			var (
				once sync.Once
				seen bool
				app  lastRunShown
				desc string
			)
			f.onAssistantSend = func(f *fakeHub, p map[string]any) {
				if s, _ := p["text"].(string); !strings.Contains(s, "整理今天的日程和待办") {
					return
				}
				once.Do(func() {
					// The views ask the hub (its hello), as the apps' requests do: not under the fake's lock (as authHold).
					f.mu.Unlock()
					defer f.mu.Lock()
					seen = true
					app, _ = appShown(t, h, "GET /api/v1/assistant/tasks")
					desc = h.describeSchedule(context.Background(), "")
				})
			}
			tc.run(h, start)
			if !seen {
				t.Fatal("the run never reached assistant.send")
			}
			checkLastRunShown(t, app, prev, begin)
			if want := "last run " + prev.Format("01-02 15:04") + " failed (" + inProgressPrevErr + ")"; !strings.Contains(desc, want) {
				t.Errorf("list_followups lost the earlier run’s outcome: %s", desc)
			}

			// Recorded (sent): the views show this run, with its own outcome.
			recorded, _ := appShown(t, h, "GET /api/v1/assistant/tasks once recorded")
			checkRecorded(t, recorded, begin)
		})
	}
}

// A hub restart while a run's message goes out leaves it unknown whether it went. The restarted hub must not show that
// run's start with the earlier run's failure, nor show it running: nothing runs it any more, and the task's next run is
// a day away. Its scheduler's first turn settles the run with its own reason.
func TestARunCutShortByARestartDoesNotShowTheLastRunsFailure(t *testing.T) {
	loc := mustZone(t, "Asia/Shanghai")
	prev := time.Date(2026, 11, 15, 8, 45, 4, 0, loc)
	start := time.Date(2026, 11, 16, 8, 45, 5, 0, loc)
	store := &flakyScheduleStore{data: map[string][]byte{}}
	f1 := readyHub()
	f1.settings = &Settings{Timezone: "Asia/Shanghai"}
	h1 := newServiceOn(t, f1, store)
	storeScheduleTasks(t, h1, []schedule.Task{inProgressTask(prev)})

	// The first hub holds the run inside assistant.send; the second one comes up on the same database meanwhile.
	sending, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	f1.onAssistantSend = func(_ *fakeHub, p map[string]any) {
		if s, _ := p["text"].(string); strings.Contains(s, "整理今天的日程和待办") {
			once.Do(func() { close(sending) })
			<-release
		}
	}
	go h1.sched.RunDue(context.Background(), start)
	t.Cleanup(func() {
		close(release)
		h1.sched.WaitForDueRuns()
	})
	select {
	case <-sending:
	case <-time.After(10 * time.Second):
		t.Fatal("the run never reached assistant.send")
	}

	f2 := newFakeHub()
	f2.settings = &Settings{Timezone: "Asia/Shanghai"}
	h2 := newServiceOn(t, f2, store)
	app, fields := appShown(t, h2, "GET /api/v1/assistant/tasks after the restart")
	checkLastRunShown(t, app, prev, start)
	if app.status != schedule.RunOK && app.status != schedule.RunFailed && app.status != schedule.RunSkipped {
		t.Errorf("after the restart last_status is no outcome (the run is gone): %+v", app)
	}
	for k, v := range fields {
		if strings.Contains(k, "running") && v != nil && v != false && v != "" {
			t.Errorf("after the restart the task still says it is running (%s: %v), nothing runs it any more", k, v)
		}
	}
	if _, sent := fields["status_run"]; sent {
		t.Errorf("status_run is the hub's own, never sent: %v", fields)
	}

	if d := h2.describeSchedule(context.Background(), ""); strings.Contains(d, "last run 11-16 08:45 failed") {
		t.Errorf("list_followups pairs the lost run with the earlier failure: %s", d)
	}
	h2.sched.RunDue(context.Background(), start.Add(time.Minute))
	h2.sched.WaitForDueRuns()
	settled, _ := appShown(t, h2, "GET /api/v1/assistant/tasks once the scheduler took over")
	if settled.at.Before(start) || settled.status != schedule.RunFailed || settled.reason != i18n.Localize(schedule.ErrInterrupted, h2.lang(context.Background())) || f2.sent() != 0 {
		t.Errorf("the interrupted run is not told as such, or was sent again (%d sends): %+v", f2.sent(), settled)
	}
}

// An outcome keeps the time of the run it is of, also when LastRun has moved on to a run that recorded none of its own
// (review of #10182): a daily run fails, a Run now never starts its conversation, then the daily run's automatic retry
// succeeds. Its outcome is shown with the retry's time, never with the Run now's, before and after the next day's
// start; and an outcome recorded at the LastRun == of boundary stays with that run when the next one starts.
func TestAnOutcomeKeepsItsOwnRunsTime(t *testing.T) {
	f := newFakeHub()
	f.settings = &Settings{Timezone: "Asia/Shanghai"}
	h := newStorelessService(t, f)
	loc, _ := time.LoadLocation("Asia/Shanghai")
	at := func(day, hh, mm int) time.Time { return time.Date(2026, 11, day, hh, mm, 0, 0, loc).UTC() }
	setTasks(h, schedule.Task{ID: "r", Title: "日报", Prompt: "x", Repeat: schedule.RepeatDaily, Time: "08:45", Enabled: true})
	start := func(now time.Time) {
		sc := snapshotSchedule(h, context.Background())

		sc.tasks[sc.index("r")].Started(now)
		seedSchedule(h, sc)

	}
	shown := func(when string, wantAt time.Time, wantStatus string) {
		t.Helper()
		r, _ := taskByID(h, "r")
		if got := r.LastShown(); !got.Equal(wantAt) || r.LastStatus != wantStatus {
			t.Errorf("%s: shown %s %q, want %s %q", when, got.In(loc).Format("01-02 15:04"), r.LastStatus,
				wantAt.In(loc).Format("01-02 15:04"), wantStatus)
		}
		views := h.sched.TasksView(context.Background())
		if len(views) != 1 || !views[0].LastRun.Equal(wantAt) || views[0].LastStatus != wantStatus {
			t.Errorf("%s: the tasks API shows %+v, want last_run %s with %q", when, views, wantAt, wantStatus)
		}
	}

	// The LastRun == of boundary: the run of the current LastRun records its outcome, and the next start keeps it.
	start(at(14, 8, 45))
	h.sched.RecordRun(schedule.ScheduleRun{Kind: "routine", RefID: "r", Status: schedule.RunOK, SessionID: "s1", StartedAt: at(14, 8, 45)})
	start(at(15, 8, 45))
	shown("the next run starting", at(14, 8, 45), schedule.RunOK)

	h.sched.RecordRun(schedule.ScheduleRun{Kind: "routine", RefID: "r", Status: schedule.RunFailed, Error: "launcher failed", StartedAt: at(15, 8, 45)})
	shown("the daily run failed", at(15, 8, 45), schedule.RunFailed)
	// A Run now that never started its conversation: no session, so it does not cancel the daily run's retry.
	start(at(15, 10, 0))
	h.sched.RecordRun(schedule.ScheduleRun{Kind: "routine", RefID: "r", Status: schedule.RunFailed, Error: "no machine", Manual: true, StartedAt: at(15, 10, 0)})
	shown("the Run now failed to start", at(15, 10, 0), schedule.RunFailed)
	// The daily run's automatic retry succeeds: its outcome goes with its own time, not the Run now's.
	h.sched.RecordRun(schedule.ScheduleRun{Kind: "routine", RefID: "r", Status: schedule.RunOK, SessionID: "s3", Retried: true, StartedAt: at(15, 10, 5)})
	shown("the retry succeeded", at(15, 10, 5), schedule.RunOK)
	start(at(16, 8, 45))
	shown("the next day's run starting", at(15, 10, 5), schedule.RunOK)
}
