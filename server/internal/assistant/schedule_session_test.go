package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// run is what runDue does for one due task: read it as it is now, then run it.
func runNow(t *testing.T, h *Service, id string) (proto.Session, error) {
	t.Helper()
	task, ok := taskByID(h, id)
	if !ok {
		t.Fatalf("no task %s", id)
	}
	now := time.Date(2026, 11, 2, 1, 0, 0, 0, time.UTC)
	return h.sched.RunTask(task, now, now, false, false)
}

// The user's ask (2026-11-01): "run the same scheduled task in the same session". The first run starts the task's own
// conversation; later runs go into it, told the earlier runs are above instead of being given the background again.
func TestATaskRunsInItsOwnConversation(t *testing.T) {
	n := newFakeHub().withMachine()
	h := newStorelessService(t, n)
	setTasks(h, schedule.Task{ID: "r", Title: "早报", Prompt: "给我今天的早报", Repeat: schedule.RepeatDaily, Time: "09:00", Enabled: true})

	first, err := runNow(t, h, "r")
	if err != nil {
		t.Fatal(err)
	}
	if p := n.lastSend(t); p["session_id"] != nil && p["session_id"] != "" || strings.Contains(p["text"].(string), "in this task's own conversation") {
		t.Fatalf("the first run starts a conversation with the whole message: %v", p)
	}
	task, _ := taskByID(h, "r")
	if task.RunSessionID != first.SessionID || task.RunMachineID != "server" || task.RunLauncher != "claude" {
		t.Fatalf("the new conversation is the task's own: %+v", task)
	}

	second, err := runNow(t, h, "r")
	if err != nil {
		t.Fatal(err)
	}
	p := n.lastSend(t)
	if second.MachineID != "server" || second.SessionID != first.SessionID || p["session_id"] != first.SessionID || p["resume_only"] != true {
		t.Fatalf("the second run goes into the same conversation: %+v %v", second, p)
	}
	if text := p["text"].(string); !strings.Contains(text, "in this task's own conversation") || !strings.Contains(text, "给我今天的早报") {
		t.Fatalf("a continued run says so and still has the task's prompt: %q", text)
	}
	runs := waitRuns(t, h, 2)
	if runs[0].SessionID != first.SessionID || runs[1].SessionID != first.SessionID || runs[1].Status != schedule.RunOK {
		t.Fatalf("both runs are recorded in that conversation: %+v", runs)
	}
	// The hub has its node keep listing the task's conversation however quiet (the profile's keep).
	deadline := time.Now().Add(5 * time.Second)
	for p := n.lastSnapshot().Profile; p == nil || !slices.Contains(p.Keep, SessionRef{MachineID: "server", SessionID: first.SessionID}); p = n.lastSnapshot().Profile {
		if time.Now().After(deadline) {
			t.Fatalf("the hub is told to keep the task's conversation listed: %+v", p)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if v := n.lastSnapshot().Tasks; len(v) != 1 || v[0].RunSessionID != first.SessionID {
		t.Fatalf("and the hub is told the task: %+v", v)
	}
}

func TestAFreshRecurringTaskStartsNewChatsWithARetainedOrigin(t *testing.T) {
	node := newFakeHub().withMachine()
	h := newStorelessService(t, node)
	setSettings(t, h, func(s *Settings) { s.Main, s.MachineID = "main", "server" })
	const origin = "old-followup-chat"
	node.known[origin] = true
	setTasks(h, schedule.Task{ID: "followup", Title: "Patrol", Prompt: "Check the changes.",
		Repeat: schedule.RepeatOnce, At: time.Now().Add(time.Hour), Enabled: true, MachineID: "server", SessionID: origin})

	// The task editor converts an existing follow-up to a recurring task with fresh chats.
	update := func(fresh bool) {
		t.Helper()
		body, err := json.Marshal(map[string]any{
			"title": "Patrol", "prompt": "Check the changes.", "repeat": schedule.RepeatInterval, "every_minutes": 30,
			"enabled": true, "session_id": origin, "fresh_each_run": fresh,
		})
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v1/assistant/tasks/followup", strings.NewReader(string(body))))
		if rec.Code != http.StatusOK {
			t.Fatalf("update task: %d %s", rec.Code, rec.Body)
		}
		saved, _ := taskByID(h, "followup")
		if saved.Repeat != schedule.RepeatInterval || saved.FreshEachRun != fresh || saved.SessionID != origin {
			t.Fatalf("converted follow-up lost its origin or run preference: %+v", saved)
		}
	}
	update(true)

	first, err := runNow(t, h, "followup")
	if err != nil || first.SessionID == "" || first.SessionID == origin {
		t.Fatalf("first fresh run reused the origin: %+v, %v", first, err)
	}
	second, err := runNow(t, h, "followup")
	if err != nil || second.SessionID == "" || second.SessionID == origin || second.SessionID == first.SessionID {
		t.Fatalf("second fresh run did not start a separate conversation: %+v, %v", second, err)
	}
	if saved, _ := taskByID(h, "followup"); saved.SessionID != origin || saved.RunSessionID != second.SessionID {
		t.Fatalf("fresh dispatch changed the stored origin or lost the last run: %+v", saved)
	}

	update(false)
	continued, err := runNow(t, h, "followup")
	if err != nil || continued.SessionID != origin {
		t.Fatalf("turning off fresh runs did not restore the origin: %+v, %v", continued, err)
	}
}

func TestFreshEachRunOnRescheduleUsesFinalRepeat(t *testing.T) {
	for _, tc := range []struct {
		name  string
		at    string
		every string
		want  string
	}{
		{name: "one-off", at: time.Now().Add(time.Hour).UTC().Format(time.RFC3339), want: schedule.RepeatOnce},
		{name: "promoted to interval", every: "30m", want: schedule.RepeatInterval},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := readyHub()
			node.settings = &Settings{Main: "main", Timezone: "UTC"}
			s := newStorelessService(t, node)
			const origin = "origin-chat"
			node.known[origin] = true
			const prompt = "Check the renewal"
			setTasks(s, schedule.Task{ID: "followup", Title: "Renewal", Prompt: prompt, Repeat: schedule.RepeatOnce,
				At: time.Now().Add(-time.Minute), MachineID: "server", SessionID: origin})
			s.sched.RecordRun(schedule.ScheduleRun{RefID: "followup", Status: schedule.RunOK, MachineID: "server", SessionID: origin})

			args, err := json.Marshal(map[string]any{
				"title": "Renewal", "prompt": prompt, "at": tc.at, "every": tc.every, "fresh_each_run": true,
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.toolScheduleFollowup(t.Context(), "server", origin, args); err != nil {
				t.Fatal(err)
			}
			task, _ := taskByID(s, "followup")
			if task.Repeat != tc.want || task.SessionID != origin || task.FreshEachRun != (tc.want != schedule.RepeatOnce) {
				t.Fatalf("rescheduled task: %+v", task)
			}
			if tc.want == schedule.RepeatOnce {
				sess, err := runNow(t, s, "followup")
				if err != nil || sess.SessionID != origin {
					t.Fatalf("one-off did not go back to its originating chat: %+v, %v", sess, err)
				}
			}
		})
	}
}

// A conversation that is gone (Claude Code cleans transcripts up after 30 days), one on another launcher, or one the
// user reset ("New chat next time") can't be continued: the run starts a new one and that becomes the task's.
func TestATaskStartsANewConversationWhenItsOwnCannotGoOn(t *testing.T) {
	n := newFakeHub().withMachine()
	h := newTestService(t, n)
	setTasks(h, schedule.Task{ID: "p", Title: "巡检", Prompt: "巡检", Repeat: schedule.RepeatInterval, EveryMinutes: 30, Enabled: true})
	first, _ := runNow(t, h, "p")

	n.forget(first.SessionID)
	gone, err := runNow(t, h, "p")
	if err != nil {
		t.Fatal(err)
	}
	if gone.SessionID == first.SessionID || gone.SessionID == "" {
		t.Fatalf("a gone conversation is replaced: %+v", gone)
	}
	if task, _ := taskByID(h, "p"); task.RunSessionID != gone.SessionID {
		t.Fatalf("and the new one is kept: %+v", task)
	}
	if text := n.lastSend(t)["text"].(string); !strings.Contains(text, "do not schedule the next run with schedule_followup") {
		t.Fatalf("a new conversation gets the whole message again: %q", text)
	}

	// Model configuration › Main chat now runs on another launcher (a task's conversations follow it, #1570).
	n.zshrc = map[string][]proto.Launcher{"server": {{Name: "codex", Agent: "codex"}}}
	setModel(t, h, "assistant", ModelBinding{Provider: "launcher.codex"})
	switched, _ := runNow(t, h, "p")
	if switched.SessionID == gone.SessionID {
		t.Fatal("a conversation started with claude isn't continued with codex")
	}
	if p := n.lastSend(t); p["session_id"] != nil && p["session_id"] != "" || p["launcher"] != "codex" {
		t.Fatalf("a new conversation with the new launcher: %v", p)
	}
	if task, _ := taskByID(h, "p"); task.RunSessionID != switched.SessionID || task.RunLauncher != "codex" {
		t.Fatalf("%+v", task)
	}

	// "New chat next time" in the app.
	srv := httptest.NewServer(scheduleMux(h))
	defer srv.Close()
	res, err := http.Post(srv.URL+"/api/v1/assistant/tasks/p/fresh", "application/json", nil)
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("fresh: %v %v", res, err)
	}
	var body struct{ Task schedule.Task }
	_ = json.NewDecoder(res.Body).Decode(&body)
	res.Body.Close()
	if body.Task.RunSessionID != "" {
		t.Fatalf("the task forgets its conversation: %+v", body.Task)
	}
	fresh, _ := runNow(t, h, "p")
	if fresh.SessionID == switched.SessionID {
		t.Fatal("the next run starts a new conversation")
	}
	if res, _ := http.Post(srv.URL+"/api/v1/assistant/tasks/nope/fresh", "application/json", nil); res.StatusCode != http.StatusNotFound {
		t.Fatalf("an unknown task: %d", res.StatusCode)
	}
}

// A repeating task due while its last run is still going (a patrol stuck on an approval) is skipped and recorded, not
// stacked into the same conversation; a one-off still goes in, and "Run now" says why it didn't.
func TestATaskDueWhileItsLastRunIsGoingIsSkipped(t *testing.T) {
	n := newFakeHub().withMachine()
	h := newStorelessService(t, n)
	setTasks(h, schedule.Task{ID: "p", Title: "巡检", Prompt: "巡检", Repeat: schedule.RepeatInterval, EveryMinutes: 30, Enabled: true},
		schedule.Task{ID: "f", Prompt: "看看部署", Repeat: schedule.RepeatOnce, Enabled: true})
	first, _ := runNow(t, h, "p")
	n.setSessions("server", proto.Session{SessionID: first.SessionID, Status: proto.StatusWorking, State: proto.StateNeedsYou})
	sends := n.sent()

	if _, err := runNow(t, h, "p"); !errors.Is(err, schedule.ErrTaskBusy) {
		t.Fatalf("err = %v", err)
	}
	if n.sent() != sends {
		t.Fatal("nothing is sent into a busy conversation")
	}
	runs := waitRuns(t, h, 2)
	if r := runs[1]; r.Status != schedule.RunSkipped || r.Error != schedule.ErrTaskBusy.Error() || r.SessionID != first.SessionID {
		t.Fatalf("the skip is in the history: %+v", r)
	}
	if task, _ := taskByID(h, "p"); task.RunSessionID != first.SessionID || task.LastStatus != schedule.RunSkipped {
		t.Fatalf("the task keeps its conversation: %+v", task)
	}

	srv := httptest.NewServer(scheduleMux(h))
	defer srv.Close()
	res, _ := http.Post(srv.URL+"/api/v1/assistant/tasks/p/run", "application/json", nil)
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("立即运行 on a busy task: %d", res.StatusCode)
	}

	// A one-off that shares the conversation (rescheduled by its own run) still goes in, after the turn.
	sc := snapshotSchedule(h, context.Background())

	f := &sc.tasks[sc.index("f")]
	f.RunMachineID, f.RunSessionID, f.RunLauncher = "server", first.SessionID, "claude"
	seedSchedule(h, sc)
	if sess, err := runNow(t, h, "f"); err != nil || sess.SessionID != first.SessionID {
		t.Fatalf("a one-off is not skipped: %+v %v", sess, err)
	}

	// Two runs of one task at the same moment: the second one waits for nothing and is skipped.
	going := schedule.ScheduleRun{ID: "going", RefID: "p", Phase: schedule.PhaseStarting, Status: schedule.RunOK}
	h.sched.RecordRun(going)
	n.setSessions("server")
	if _, err := runNow(t, h, "p"); !errors.Is(err, schedule.ErrTaskBusy) {
		t.Fatalf("a run while the same task is being sent: %v", err)
	}
	h.sched.UpdateRun(going, schedule.RunOK, "")
	if _, err := runNow(t, h, "p"); err != nil {
		t.Fatal(err)
	}
}

// A run skipped because its last run waits on the user (an approval, a question) is pushed once per wait: only they
// can let it go on, and the morning brief not coming said nothing (#4499). The same wait skipped again: no second push. The
// old card answered and the turn stopped at a new one (no run went in between): a new wait, pushed again (review of
// #4506). A last run only still working, a muted conversation and Run now are not pushed.
func TestASkipForALastRunWaitingOnTheUserIsPushedOnce(t *testing.T) {
	n := newFakeHub().withMachine()
	h := newStorelessService(t, n)
	setTasks(h, schedule.Task{ID: "p", Title: "早报", Prompt: "早报", Repeat: schedule.RepeatInterval, EveryMinutes: 30, Enabled: true})
	first, _ := runNow(t, h, "p")
	sid := first.SessionID
	waiting := func(since time.Time) {
		n.setSessions("server", proto.Session{SessionID: sid, Status: proto.StatusBlocked, State: proto.StateNeedsYou,
			PendingInteractions: 1, StateSince: since})
	}
	skip := func() {
		t.Helper()
		if _, err := runNow(t, h, "p"); !errors.Is(err, schedule.ErrTaskBusy) {
			t.Fatalf("err = %v", err)
		}
	}
	// waits: the waiting-skip pushes only. Three skips in a row also make a failure streak, told by its own notice
	// (schedule_streak.go), which this test does not count.
	waits := func() []Notification {
		var w []Notification
		for _, p := range n.pushed() {
			if strings.Contains(p.Title, "等你") {
				w = append(w, p)
			}
		}
		return w
	}

	// Still working: skipped, nothing pushed.
	n.setSessions("server", proto.Session{SessionID: sid, Status: proto.StatusWorking, State: proto.StateWorking})
	skip()
	if p := waits(); len(p) != 0 {
		t.Fatalf("a last run still working is not pushed: %+v", p)
	}

	// Waiting on card A: pushed once across two skips.
	cardA := time.Date(2026, 11, 2, 7, 0, 0, 0, time.UTC)
	waiting(cardA)
	skip()
	skip()
	p := waits()
	if len(p) != 1 || !strings.Contains(p[0].Title, "早报") || !strings.Contains(p[0].Title, "等你") || p[0].SessionID != sid {
		t.Fatalf("pushed once, naming the task and opening its conversation: %+v", p)
	}

	// A answered, the old turn stopped at card B: another wait, pushed again though no run went in.
	waiting(cardA.Add(time.Hour))
	skip()
	if p := waits(); len(p) != 2 {
		t.Fatalf("a new wait is pushed again: %+v", p)
	}

	// A skip that finds it no longer waiting clears the mark: the next wait on the same card id is news again.
	n.setSessions("server", proto.Session{SessionID: sid, Status: proto.StatusWorking, State: proto.StateWorking})
	skip()
	waiting(cardA.Add(time.Hour))
	skip()
	if p := waits(); len(p) != 3 {
		t.Fatalf("after the wait ended, waiting again is news: %+v", p)
	}

	// Run now on it: answered busy_wait in the app, no push.
	waiting(cardA.Add(2 * time.Hour))
	task, _ := taskByID(h, "p")
	if _, err := h.sched.RunTask(task, time.Now(), time.Now(), true, false); !errors.Is(err, schedule.ErrTaskBusy) {
		t.Fatalf("立即运行: %v", err)
	}
	if p := waits(); len(p) != 3 {
		t.Fatalf("立即运行 is not pushed: %+v", p)
	}

	// Muted: skipped and recorded, no push.
	h.fleet.mutesMu.Lock()
	h.fleet.mutes = &Pins{Spaces: []string{}, Sessions: []string{"server/" + sid}}
	h.fleet.mutesMu.Unlock()
	skip()
	if p := waits(); len(p) != 3 {
		t.Fatalf("a muted conversation is not pushed: %+v", p)
	}

	// Deleting the task forgets its mark.
	h.sched.MarkWait("p", "retained mark")
	if ok, err := h.sched.DeleteTask(context.Background(), "p"); err != nil || !ok {
		t.Fatalf("delete: %v %v", ok, err)
	}
	if h.sched.MarkWait("p", "retained mark") {
		t.Fatal("a deleted task's mark is dropped")
	}
}

// A task from a conversation (SessionID) whose conversation fails keeps the new one as its own: the next failure
// continues there instead of starting yet another one.
func TestATaskFromAConversationFallsBackToItsOwn(t *testing.T) {
	n := newFakeHub().withMachine()
	h := newStorelessService(t, n)
	setTasks(h, schedule.Task{ID: "f", Prompt: "接着看", Repeat: schedule.RepeatInterval, EveryMinutes: 60, Enabled: true, MachineID: "gone", SessionID: "origin"})
	first, _ := runNow(t, h, "f")
	if first.SessionID == "" || first.SessionID == "origin" {
		t.Fatalf("%+v", first)
	}
	again, _ := runNow(t, h, "f")
	if again.SessionID != first.SessionID || n.lastSend(t)["resume_only"] != true {
		t.Fatalf("the fallback conversation is continued: %+v", again)
	}
	if task, _ := taskByID(h, "f"); task.SessionID != "origin" {
		t.Fatalf("the conversation it came from is still tried first: %+v", task)
	}
}

// scheduleMux is the routes as the hub relays them.
func scheduleMux(h *Service) http.Handler { return h }

// silentRun only fails a turn known to be the run's and to have ended.
func TestSilentRun(t *testing.T) {
	task := schedule.Task{Prompt: "给我今天的早报"}
	prompt := proto.Item{ID: "u1", Role: "user", Kind: proto.KindText, Text: "⏰ 早报（定时任务）\n\n给我今天的早报"}
	empty := proto.Item{ID: "a1", Role: "assistant", Kind: proto.KindText, Text: ""}
	end := proto.Item{ID: "e1", Role: "system", Kind: proto.KindTurnDuration, TurnDuration: &proto.TurnDuration{DurationMS: 900}}
	other := proto.Item{ID: "u2", Role: "user", Kind: proto.KindText, Text: "顺便看下明天的会"}
	reply := proto.Item{ID: "a2", Role: "assistant", Kind: proto.KindText, Text: "今天三个会"}
	for _, c := range []struct {
		name  string
		items []proto.Item
		ran   bool
		want  bool
	}{
		{"seen working, then no output", []proto.Item{prompt}, true, true},
		{"an empty assistant item, not seen working", []proto.Item{prompt, empty}, false, false},
		{"thinking, the model still going", []proto.Item{prompt, {ID: "t1", Role: "assistant", Kind: proto.KindThinking, Text: "想一想"}}, false, false},
		{"an empty assistant item, seen working", []proto.Item{prompt, empty}, true, true},
		{"the user mentions the task", []proto.Item{{ID: "u3", Role: "user", Kind: proto.KindText, Text: "给我今天的早报呢？"}}, true, false},
		{"the end marker", []proto.Item{prompt, end}, false, true},
		{"the prompt alone, state lagging", []proto.Item{prompt}, false, false},
		{"the user's own next turn", []proto.Item{other, empty}, true, false},
		{"it answered", []proto.Item{prompt, reply}, true, false},
	} {
		if got := silentRun(c.items, task, c.ran); got != c.want {
			t.Errorf("%s: silentRun = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestSilentRunWithSelectedPrompt(t *testing.T) {
	const reference = `<persona-context kind="skill" ref="review">Review</persona-context>`
	task := schedule.Task{Prompt: reference + "\n\nReview notes", PromptSelections: true}
	at := time.Date(2026, 11, 16, 8, 0, 0, 0, time.UTC)
	prompt := schedule.TaskPrompt(task, at, at, time.UTC, false, false)
	user := proto.Item{ID: "u1", Role: "user", Kind: proto.KindText, Text: prompt}
	empty := proto.Item{ID: "a1", Role: "assistant", Kind: proto.KindText}
	if !silentRun([]proto.Item{user, empty}, task, true) {
		t.Fatal("the completed selected prompt with no response was not recognized")
	}
	empty.Text = "The example looks good."
	if silentRun([]proto.Item{user, empty}, task, true) {
		t.Fatal("a selected prompt with a response was marked silent")
	}
}

func TestReferenceOnlySilentRunMatchesItsOwnTurn(t *testing.T) {
	file := `<persona-context kind="file" path="notes.txt" machine="fixture" cwd="/work" launcher="claude">Notes</persona-context>`
	task := schedule.Task{Title: "Review", Prompt: file, PromptSelections: true, Repeat: schedule.RepeatOnce, RunID: "run_current"}
	at := time.Date(2026, 11, 16, 8, 0, 0, 0, time.UTC)
	render := func(t schedule.Task) string {
		return prompts.MessageSourceText(schedule.TaskPrompt(t, at, at, time.UTC, true, false), schedule.TaskMessageSource(t))
	}
	sent := render(task) + "\n\n" + prompts.RenderAssistantSelectedFiles([]prompts.AssistantSelectedFile{{Name: "notes.txt", Path: "/work/notes.txt"}}, "")
	line := fmt.Sprintf(`{"uuid":"u1","parentUuid":null,"type":"user","message":{"role":"user","content":%q}}`, sent)
	log := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(log, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	reader := transcript.NewFile(log)
	if _, err := reader.Refresh(); err != nil {
		t.Fatal(err)
	}
	items, _, _ := reader.PageTurns(0, 1, 2000)
	if len(items) != 1 {
		t.Fatalf("node transcript did not retain the scheduled prompt: %+v", items)
	}
	current := items[0]
	prior := task
	prior.RunID = "run_previous"
	another := proto.Item{ID: "other", Role: "user", Kind: proto.KindText, Text: render(prior)}
	user := proto.Item{ID: "user", Role: "user", Kind: proto.KindText, Text: "Did the notes get reviewed?"}
	end := proto.Item{ID: "end", Role: "system", Kind: proto.KindTurnDuration, TurnDuration: &proto.TurnDuration{DurationMS: 300}}
	for _, tc := range []struct {
		name  string
		items []proto.Item
		ran   bool
		want  bool
	}{
		{"ended", []proto.Item{current, end}, false, true},
		{"seen working then idle", []proto.Item{current}, true, true},
		{"prompt only with no end evidence", []proto.Item{current}, false, false},
		{"different scheduled run with identical title and selections", []proto.Item{current, end, another, end}, true, false},
		{"user follow-up", []proto.Item{current, end, user, end}, true, false},
		{"nonempty reply", []proto.Item{current, {Role: "assistant", Kind: proto.KindText, Text: "Reviewed."}, end}, true, false},
		{"tool call", []proto.Item{current, {Role: "assistant", Kind: proto.KindToolUse, ToolName: "Read"}, end}, true, false},
		{"user interrupted", []proto.Item{current, {Role: "system", Kind: proto.KindNotice, Text: userStoppedNotice}, end}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := silentRun(tc.items, task, tc.ran); got != tc.want {
				t.Fatalf("silentRun = %v, want %v", got, tc.want)
			}
		})
	}
}

// In a chat the task reuses, the node's one-turn page reaches back past this run's prompt (an injected one, not schedule.CountsForStreak
// as a turn) into the previous run, with its reply: the silent run is still found. Paged by the node's own reader
// (transcript.PageTurns), not the fake hub, which counts every prompt as a turn (#8901).
func TestSilentRunInAReusedChat(t *testing.T) {
	task := schedule.Task{Title: "早报", Prompt: "给我今天的早报"}
	at := time.Date(2026, 11, 16, 8, 0, 0, 0, time.UTC)
	run := schedule.TaskPrompt(task, at, at, time.UTC, false, true)
	if prompts.ParseInjected(run) == nil {
		t.Fatal("the run's prompt is not an injected one: the page would stop at it")
	}
	n := 0
	line := func(b *strings.Builder, format string, args ...any) {
		parent := "null"
		if n > 0 {
			parent = fmt.Sprintf(`"l%d"`, n)
		}
		n++
		fmt.Fprintf(b, `{"uuid":"l%d","parentUuid":%s,"timestamp":"2026-11-16T08:%02d:00Z",`+format+"}\n", append([]any{n, parent, n}, args...)...)
	}
	user := func(b *strings.Builder, text string) {
		line(b, `"type":"user","message":{"role":"user","content":%q}`, text)
	}
	reply := func(b *strings.Builder, text string) {
		line(b, `"type":"assistant","message":{"role":"assistant","id":"m%d","content":[{"type":"text","text":%q}]}`, n+1, text)
	}
	tool := func(b *strings.Builder) {
		line(b, `"type":"assistant","message":{"role":"assistant","id":"m%d","content":[{"type":"tool_use","id":"tu%d","name":"Read","input":{"file_path":"a.md"}}]}`, n+1, n+1)
	}
	end := func(b *strings.Builder) { line(b, `"type":"system","subtype":"turn_duration","durationMs":900`) }
	page := func(build func(b *strings.Builder)) []proto.Item {
		var b strings.Builder
		build(&b)
		p := filepath.Join(t.TempDir(), "s.jsonl")
		if err := os.WriteFile(p, []byte(b.String()), 0o600); err != nil {
			t.Fatal(err)
		}
		f := transcript.NewFile(p)
		if _, err := f.Refresh(); err != nil {
			t.Fatal(err)
		}
		items, _, _ := f.PageTurns(0, 1, 2000)
		return items
	}
	previous := func(b *strings.Builder) { user(b, run); reply(b, "今天三个会"); end(b) }
	for _, c := range []struct {
		name  string
		build func(b *strings.Builder)
		want  bool
	}{
		{"a fresh chat", func(b *strings.Builder) { user(b, run); end(b) }, true},
		{"after a run that replied", func(b *strings.Builder) { previous(b); user(b, run); end(b) }, true},
		{"after a run that replied, seen working only", func(b *strings.Builder) { previous(b); user(b, run) }, true},
		{"this run replied", func(b *strings.Builder) { previous(b); user(b, run); reply(b, "今天两个会"); end(b) }, false},
		{"this run called a tool", func(b *strings.Builder) { previous(b); user(b, run); tool(b); end(b) }, false},
		{"the user wrote since", func(b *strings.Builder) {
			previous(b)
			user(b, run)
			end(b)
			user(b, "顺便看下明天的会")
			end(b)
		}, false},
	} {
		items := page(c.build)
		if got := silentRun(items, task, true); got != c.want {
			t.Errorf("%s: silentRun = %v, want %v (page %+v)", c.name, got, c.want, items)
		}
	}
	// The page did reach back: without the split, the previous run's reply hid the silence.
	if items := page(func(b *strings.Builder) { previous(b); user(b, run); end(b) }); !slices.ContainsFunc(items, func(it proto.Item) bool { return it.Text == "今天三个会" }) {
		t.Fatalf("the page did not reach the previous run: %+v", items)
	}
}

// A model error can end the turn before the first poll sees it working (a vanished model fails immediately): the
// changed last item alone must still end the watch, or the run stays "ok" for the whole timeout.
func TestTaskFailingBeforeTheWatcherSeesItWorking(t *testing.T) {
	n := newFakeHub().withMachine()
	h := newStorelessService(t, n)
	h.runRetry = 50 * time.Millisecond
	h.turnPoll = 200 * time.Millisecond
	setTasks(h, schedule.Task{ID: "p", Title: "值守", Prompt: "go", Repeat: schedule.RepeatInterval, EveryMinutes: 30, At: time.Now().Add(-time.Minute), Enabled: true, MachineID: "server", CreatedBy: "assistant"})
	n.items = []proto.Item{{ID: "before", Role: "assistant", Kind: "text", Text: "old"}}
	n.setSessions("server", proto.Session{SessionID: "s1", Status: proto.StatusOffline, State: proto.StateIdle, Assistant: true,
		Cwd: "/home/me/.persona/assistant"})
	from := n.callCount()
	if _, err := runNow(t, h, "p"); err != nil {
		t.Fatal(err)
	}
	go func() {
		// After the watcher read the last item, before its first poll (a turnPoll later): a fixed sleep raced with
		// a watcher goroutine that started late.
		for stop := time.Now().Add(15 * time.Second); !n.itemsReadAfter(from) && time.Now().Before(stop); {
			time.Sleep(5 * time.Millisecond)
		}
		n.mu.Lock()
		n.items = append(n.items, proto.Item{ID: "err", Role: "assistant", Kind: "text", Text: "There's an issue with the selected model (gone)."})
		n.mu.Unlock()
	}()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		sc := snapshotSchedule(h, context.Background())

		failed := slices.ContainsFunc(sc.runs, func(r schedule.ScheduleRun) bool { return r.RefID == "p" && r.Status == schedule.RunFailed })

		if failed {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("the failure before the first working poll was not recorded")
}
