package assistant

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"
)

// The app sets a task's "Push when done" (#2396): POST and PUT take push; a PUT without it — an app that does not know the
// field — keeps it, so does the old app's routines PUT; null, a number or an unknown word is refused, not taken for
// "every".
func TestTaskPushThroughTheApp(t *testing.T) {
	h := newStorelessService(t, newFakeHub())
	do := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		return rec
	}
	created := func(rec *httptest.ResponseRecorder) schedule.Task {
		t.Helper()
		var out struct{ Task schedule.Task }
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		return out.Task
	}
	push := func(id string) string {
		t.Helper()
		task, ok := taskByID(h, id)
		if !ok {
			t.Fatalf("no task %s", id)
		}
		return task.Push
	}

	plain := created(do("POST", "/api/v1/assistant/tasks", `{"title":"早报","prompt":"给我早报","repeat":"daily","time":"09:00","enabled":true}`))
	if plain.Push != schedule.PushEvery {
		t.Fatalf("a task created without push pushes every run: %+v", plain)
	}
	mail := created(do("POST", "/api/v1/assistant/tasks", `{"title":"新邮件","prompt":"看看邮箱","repeat":"interval","every_minutes":5,"enabled":true,"push":"asked"}`))
	if mail.Push != schedule.PushAsked || !strings.Contains(do("GET", "/api/v1/assistant/tasks", "").Body.String(), `"push":"asked"`) {
		t.Fatalf("created with push asked: %+v", mail)
	}

	body := `{"title":"新邮件","prompt":"看看邮箱有没有新的","repeat":"interval","every_minutes":5,"enabled":false}`
	if rec := do("PUT", "/api/v1/assistant/tasks/"+mail.ID, body); rec.Code != 200 || push(mail.ID) != schedule.PushAsked {
		t.Fatalf("a PUT without push keeps it: %d %s, push %q", rec.Code, rec.Body, push(mail.ID))
	}
	for _, bad := range []string{`null`, `1`, `"sometimes"`} {
		with := strings.TrimSuffix(body, "}") + `,"push":` + bad + `}`
		if rec := do("PUT", "/api/v1/assistant/tasks/"+mail.ID, with); rec.Code != 400 || push(mail.ID) != schedule.PushAsked {
			t.Fatalf("push %s is refused and changes nothing: %d %s, push %q", bad, rec.Code, rec.Body, push(mail.ID))
		}
		if rec := do("POST", "/api/v1/assistant/tasks", with); rec.Code != 400 {
			t.Fatalf("a new task with push %s is refused: %d %s", bad, rec.Code, rec.Body)
		}
	}
	if rec := do("PUT", "/api/v1/assistant/tasks/"+mail.ID, strings.TrimSuffix(body, "}")+`,"push":""}`); rec.Code != 200 || push(mail.ID) != schedule.PushEvery {
		t.Fatalf("push \"\" sets every run: %d %s, push %q", rec.Code, rec.Body, push(mail.ID))
	}

}

// Older callers may send "asked" for a conversation schedule. Those runs use the normal completion push.
func TestScheduleToolsTakePush(t *testing.T) {
	h := newStorelessService(t, newFakeHub().withMachine())
	ctx := context.Background()
	setSettings(t, h, func(v *Settings) { v.Main, v.MachineID = "main", "server" })
	tool := func(session, name string, args map[string]any) (string, error) {
		raw, _ := json.Marshal(args)
		return h.runTool(ctx, "server", session, name, raw)
	}
	only := func(prefix string) schedule.Task {
		t.Helper()
		sc := snapshotSchedule(h, ctx)

		var found []schedule.Task
		for _, task := range sc.tasks {
			if strings.HasPrefix(task.ID, prefix) {
				found = append(found, task)
			}
		}
		if len(found) != 1 {
			t.Fatalf("tasks %s*: %+v", prefix, found)
		}
		return found[0]
	}

	out, err := tool("main", "schedule_followup", map[string]any{"title": "日报", "prompt": "有要紧的才告诉我", "cron": "0 18 * * *", "new_conversation": true, "push": "asked"})
	if err != nil || !strings.Contains(out, "each run's answer is pushed") {
		t.Fatalf("schedule_followup cron push asked: %q %v", out, err)
	}
	if daily := only("fu_"); daily.PushesOnlyAsked() || daily.Repeat != schedule.RepeatCron {
		t.Fatalf("cron task: %+v", daily)
	} else if _, err := h.sched.DeleteTask(ctx, daily.ID); err != nil {
		t.Fatal(err)
	}

	out, err = tool("main", "schedule_followup", map[string]any{"prompt": "看看邮箱有没有新邮件", "title": "新邮件", "every": "5m", "push": "asked"})
	if err != nil || !strings.Contains(out, "each run's answer is pushed") {
		t.Fatalf("schedule_followup push asked: %q %v", out, err)
	}
	fu := only("fu_")
	if fu.PushesOnlyAsked() || fu.Repeat != schedule.RepeatInterval || fu.SessionID != "" {
		t.Fatalf("a recurring follow-up from Main runs in its own conversation: %+v", fu)
	}
	// Asked from another conversation (a leader's patrol), it goes on there (#3673).
	out, err = tool("lead1", "schedule_followup", map[string]any{"prompt": "巡检一遍待办", "title": "巡检", "every": "30m", "push": "asked"})
	if err != nil || !strings.Contains(out, "each run's answer is pushed") {
		t.Fatalf("schedule_followup push asked from a leader conversation: %q %v", out, err)
	}
	sc := snapshotSchedule(h, ctx)

	var patrol schedule.Task
	for _, task := range sc.tasks {
		if task.Title == "巡检" {
			patrol = task
		}
	}

	if patrol.PushesOnlyAsked() || patrol.SessionID != "lead1" || patrol.Repeat != schedule.RepeatInterval {
		t.Fatalf("a recurring follow-up from a side conversation returns there: %+v", patrol)
	}
	if _, err := h.sched.DeleteTask(ctx, patrol.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := tool("main", "schedule_followup", map[string]any{"prompt": "x", "at": "30m", "push": "never"}); err == nil {
		t.Fatal("schedule_followup refuses an unknown push")
	}

	// The list uses the ordinary delivery description for conversation schedules.
	list := h.describeSchedule(ctx, "")
	line := ""
	for _, l := range strings.Split(list, "\n") {
		if strings.Contains(l, fu.ID) {
			line = l
		}
	}
	if !strings.Contains(line, "its own conversation") || strings.Contains(line, "pushes only") {
		t.Fatalf("conversation follow-up delivery: %s", list)
	}
	if _, err := tool("main", "schedule_followup", map[string]any{"prompt": "每小时看一次", "title": "plain", "cron": "0 * * * *", "new_conversation": true}); err != nil {
		t.Fatal(err)
	}
	plain := ""
	for _, task := range h.sched.TasksView(ctx) {
		if task.Title == "plain" {
			plain = task.ID
		}
	}
	for _, l := range strings.Split(h.describeSchedule(ctx, ""), "\n") {
		if strings.Contains(l, plain) && strings.Contains(l, "pushes only") {
			t.Fatalf("a task that pushes every run is listed plainly: %s", l)
		}
	}
}

// A follow-up a task's own run schedules for itself reschedules that task (scheduleOwn): it keeps the task's push
// unless the call gives one.
func TestScheduleOwnKeepsPush(t *testing.T) {
	h := newStorelessService(t, newFakeHub().withMachine())
	ctx := context.Background()
	setTasks(h, schedule.Task{ID: "fu_own", Title: "新邮件", Prompt: "看看邮箱", Repeat: schedule.RepeatOnce, At: time.Now().Add(-time.Minute), Enabled: false,
		MachineID: "server", Push: schedule.PushAsked, LastRun: time.Now().Add(-time.Minute)})
	sc := snapshotSchedule(h, ctx)

	sc.runs = append(sc.runs, schedule.ScheduleRun{RefID: "fu_own", SessionID: "run-1", Status: schedule.RunOK})
	seedSchedule(h, sc)

	tool := func(args map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(args)
		if _, err := h.runTool(ctx, "server", "run-1", "schedule_followup", raw); err != nil {
			t.Fatal(err)
		}
	}
	tool(map[string]any{"prompt": "看看邮箱", "title": "新邮件", "at": "30m"})
	if got, _ := taskByID(h, "fu_own"); got.Push != schedule.PushAsked || !got.Enabled {
		t.Fatalf("rescheduled without push: %+v", got)
	}
	tool(map[string]any{"prompt": "看看邮箱", "title": "新邮件", "at": "30m", "push": "every"})
	if got, _ := taskByID(h, "fu_own"); got.Push != schedule.PushEvery {
		t.Fatalf("rescheduled with push every: %+v", got)
	}
}

// A run rescheduling a follow-up that continues a conversation cannot give it its own launcher: those runs keep the
// conversation's. Refused before the task is touched.
func TestScheduleOwnRefusesAModelOverrideIntoASourceConversation(t *testing.T) {
	h := newStorelessService(t, newFakeHub().withMachine())
	ctx := context.Background()
	setTasks(h, schedule.Task{ID: "fu_own", Title: "新邮件", Prompt: "看看邮箱", Repeat: schedule.RepeatOnce, At: time.Now().Add(-time.Minute), Enabled: false,
		MachineID: "server", SessionID: "source-1", LastRun: time.Now().Add(-time.Minute)})
	sc := snapshotSchedule(h, ctx)

	sc.runs = append(sc.runs, schedule.ScheduleRun{RefID: "fu_own", SessionID: "run-1", Status: schedule.RunOK})
	seedSchedule(h, sc)

	raw, _ := json.Marshal(map[string]any{"prompt": "看看邮箱", "title": "新邮件", "at": "30m", "launcher": "cheap"})
	if _, err := h.runTool(ctx, "server", "run-1", "schedule_followup", raw); err == nil {
		t.Fatal("a launcher override for a run into a source conversation was accepted")
	}
	if got, _ := taskByID(h, "fu_own"); got.Enabled {
		t.Fatalf("the refused call still rescheduled the task: %+v", got)
	}
	// A task with its own conversation: an invalid launcher is refused before the reschedule is saved.
	setTasks(h, schedule.Task{ID: "fu_own2", Title: "自己的", Prompt: "看看", Repeat: schedule.RepeatOnce, At: time.Now().Add(-time.Minute), Enabled: false,
		MachineID: "server"})
	sc = snapshotSchedule(h, ctx)

	sc.runs = append(sc.runs, schedule.ScheduleRun{RefID: "fu_own2", SessionID: "run-2", Status: schedule.RunOK})
	seedSchedule(h, sc)

	raw, _ = json.Marshal(map[string]any{"prompt": "看看", "title": "自己的", "at": "30m", "launcher": "no-such-launcher"})
	if _, err := h.runTool(ctx, "server", "run-2", "schedule_followup", raw); err == nil {
		t.Fatal("an invalid launcher was accepted")
	}
	if got, _ := taskByID(h, "fu_own2"); got.Enabled {
		t.Fatalf("the refused call still rescheduled the task: %+v", got)
	}
}
