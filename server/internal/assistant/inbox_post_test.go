package assistant

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/inbox"
	"github.com/shannon0321/jarvis/server/internal/i18n"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A task's inbox setting through the app: POST and PUT take it; a PUT without it (an app that does not know the field)
// and the old app's routines PUT keep it; a bad word is refused.
func TestTaskInboxThroughTheApp(t *testing.T) {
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
	mode := func(id string) string {
		task, ok := taskByID(h, id)
		if !ok {
			t.Fatalf("no task %s", id)
		}
		return task.Inbox
	}
	plain := created(do("POST", "/api/v1/assistant/tasks", `{"title":"早报","prompt":"给我早报","repeat":"daily","time":"09:00","enabled":true}`))
	if plain.Inbox != schedule.InboxOff {
		t.Fatalf("a task made without the setting puts nothing in the Inbox: %+v", plain)
	}
	watch := created(do("POST", "/api/v1/assistant/tasks", `{"title":"价格","prompt":"看看降价","repeat":"interval","every_minutes":30,"enabled":true,"push":"asked","inbox":"every"}`))
	if watch.Inbox != schedule.InboxEvery || watch.Push != schedule.PushAsked {
		t.Fatalf("created with inbox every: %+v", watch)
	}
	body := `{"title":"价格","prompt":"看看降价了没","repeat":"interval","every_minutes":30,"enabled":true}`
	if rec := do("PUT", "/api/v1/assistant/tasks/"+watch.ID, body); rec.Code != 200 || mode(watch.ID) != schedule.InboxEvery {
		t.Fatalf("a PUT without it keeps it: %d %s, %q", rec.Code, rec.Body, mode(watch.ID))
	}
	for _, bad := range []string{`null`, `1`, `"sometimes"`, `"worthy"`} {
		with := strings.TrimSuffix(body, "}") + `,"inbox":` + bad + `}`
		if rec := do("PUT", "/api/v1/assistant/tasks/"+watch.ID, with); rec.Code != 400 || mode(watch.ID) != schedule.InboxEvery {
			t.Fatalf("inbox %s is refused and changes nothing: %d %s, %q", bad, rec.Code, rec.Body, mode(watch.ID))
		}
	}
	if rec := do("PUT", "/api/v1/assistant/tasks/"+watch.ID, strings.TrimSuffix(body, "}")+`,"inbox":"off"}`); rec.Code != 200 || mode(watch.ID) != schedule.InboxOff {
		t.Fatalf("off: %d %s, %q", rec.Code, rec.Body, mode(watch.ID))
	}
}

// A task set to "every" ends each run with a row: titled by the task, tier FYI, what the run said. A failed run, a task
// not set to it and the other turns of the conversation it ran in put nothing there: a reminder for tomorrow had filed
// today's unrelated answers under its name.
func TestInboxPostEveryAfterARun(t *testing.T) {
	ctx := context.Background()
	h := newSpawnHarness(t)
	tasks := map[string]schedule.Task{
		"run-1": {ID: "task_every", Title: "早报", Prompt: "p", Repeat: schedule.RepeatDaily, Time: "09:00", Enabled: true, Inbox: schedule.InboxEvery, RunMachineID: "server", RunSessionID: "run-1"},
		"run-2": {ID: "task_plain", Title: "别的", Prompt: "p", Repeat: schedule.RepeatDaily, Time: "09:00", Enabled: true, RunMachineID: "server", RunSessionID: "run-2"}}
	setTasks(h.s, tasks["run-1"], tasks["run-2"])

	h.f.known["run-1"], h.f.known["run-2"] = true, true
	rows := func() []*inbox.InboxItem {

		var out []*inbox.InboxItem
		for _, it := range h.s.inbox.List(true) {
			if it.Source == "assistant" {
				out = append(out, inboxRow(h.s, it.ID))
			}
		}
		return out
	}
	turn := func(id, text, turnErr string) {
		h.f.setSessions("server", h.parent, proto.Session{SessionID: id, MachineID: "server", Assistant: true, Status: proto.StatusIdle, LastText: text, TurnError: turnErr})
		h.s.assistantTurnSettled(ctx, "server", id)
	}
	run := func(id, text, turnErr string) {
		turn(id, text, turnErr)
		r := schedule.ScheduleRun{ID: "run_" + id, RefID: tasks[id].ID, MachineID: "server", SessionID: id, Status: schedule.RunOK}
		if turnErr != "" {
			r.Status, r.Error = schedule.RunFailed, turnErr
		}
		scheduleHost{h.s}.RunEnded(ctx, tasks[id], r, true, false)
	}
	turn("run-1", "航班 9:40 起飞", "")
	run("run-2", "今天三个会", "")
	run("run-1", "", "")
	run("run-1", "今天三个会", "model overloaded")
	if n := len(rows()); n != 0 {
		t.Fatalf("an ordinary turn, a task not set to it, an empty run and a failed run put nothing in the Inbox: %d rows", n)
	}
	run("run-1", "今天三个会，设计评审改到 15:00", "")
	got := rows()
	if len(got) != 1 || got[0].Title != "早报" || got[0].Tier != inbox.TierFYI || !strings.Contains(got[0].Context, "15:00") || got[0].Connector.Thread != "server/run-1" {
		t.Fatalf("rows: %s", rawJSON(got))
	}
}

// The row of a task set to "every" holds the run's whole reply as written, read from its conversation: the session
// list's last_text is one line cut at 200 characters, which ran a briefing's Markdown together (#9041).
func TestInboxPostEveryKeepsTheWholeReply(t *testing.T) {
	ctx := context.Background()
	h := newSpawnHarness(t)
	task := schedule.Task{ID: "task_every", Title: "早报", Prompt: "p", Repeat: schedule.RepeatDaily, Time: "09:00", Enabled: true,
		Inbox: schedule.InboxEvery, RunMachineID: "server", RunSessionID: "run-1"}
	setTasks(h.s, task)

	h.f.known["run-1"] = true
	reply := "**早报 · 周一**\n结论：上午一节辅导课。\n\n**今天的课**\n- **辅导课：10:30–12:20**\n- " + strings.Repeat("随堂小测，", 60)
	h.f.answerNode(DeviceSessionItems, func(string, json.RawMessage) (any, error) {
		return map[string]any{"items": []proto.Item{
			{ID: "1", Kind: proto.KindText, Role: "user", Text: "p"},
			{ID: "2", Kind: proto.KindText, Role: "assistant", Text: "我先看看邮件。"},
			{ID: "3", Kind: proto.KindToolUse, Role: "assistant"},
			{ID: "4", Kind: proto.KindText, Role: "assistant", Text: reply},
		}}, nil
	})
	h.f.setSessions("server", h.parent, proto.Session{SessionID: "run-1", MachineID: "server", Assistant: true, Status: proto.StatusIdle,
		LastText: clip(oneLine(reply), 200)})
	scheduleHost{h.s}.RunEnded(ctx, task, schedule.ScheduleRun{ID: "run_1", RefID: task.ID, MachineID: "server", SessionID: "run-1", Status: schedule.RunOK}, true, false)

	var got []inbox.InboxItem
	for _, it := range h.s.inbox.List(true) {
		if it.Source == "assistant" {
			got = append(got, it)
		}
	}

	if len(got) != 1 || got[0].Body != reply || strings.Contains(got[0].Summary, "**") || !strings.HasPrefix(got[0].Summary, "早报 · 周一 结论：上午一节辅导课。 今天的课 辅导课") {
		t.Fatalf("rows: %+v", got)
	}
}

// That the automatic update of the computers stopped is one Needs-you row, in the owner's language, linking to that
// computer's page, whatever the Inbox Sources page says of the assistant's posts.
func TestTheStopOfTheComputerUpdatesIsAskedOfTheOwner(t *testing.T) {
	ctx := context.Background()
	h := newSpawnHarness(t)
	setSettings(t, h.s, func(v *Settings) { v.InboxPost = new(false) })
	why := i18n.T(i18n.Default, "devices-deploy.rollout_gone")
	if err := h.s.nodeUpdatesStopped(ctx, "mac mini", "Mac mini", why); err != nil {
		t.Fatal(err)
	}
	var got []inbox.InboxItem
	for _, it := range h.s.inbox.List(true) {
		if it.Source == "assistant" {
			got = append(got, it)
		}
	}
	l := h.s.lang(ctx)
	if len(got) != 1 || got[0].Tier != inbox.TierAction || got[0].Title != i18n.T(l, "assistant-inbox_post.node_update_title", i18n.Args{"name": "Mac mini"}) ||
		!strings.Contains(got[0].Body, i18n.DeploymentText(l, why)) || got[0].Connector.Thread != "mac mini/node-update" {
		t.Fatalf("rows: %s", rawJSON(got))
	}
}
