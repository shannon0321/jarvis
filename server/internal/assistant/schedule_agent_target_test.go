package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedagent"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestScheduleToolsAgentTargetUpgradeAndList(t *testing.T) {
	f := newFakeHub().withMachine()
	f.sessions["workbox"] = []proto.Session{
		{MachineID: "workbox", SessionID: "agent-ops-1", Title: "Ops Bot", Agent: "agy", Cwd: "/repo/ops", Status: proto.StatusDone, State: proto.StateIdle},
		{MachineID: "workbox", SessionID: "chat-assistant", Title: "Persona Main", Assistant: true, Status: proto.StatusDone},
	}
	h := newStorelessService(t, f)
	ctx := context.Background()
	setSettings(t, h, func(v *Settings) { v.Main, v.MachineID = "main", "server" })
	tool := func(name string, args map[string]any) (string, error) {
		raw, _ := json.Marshal(args)
		return h.runTool(ctx, "server", "main", name, raw)
	}

	// 1. Create an interval follow-up that runs directly on an existing Agent.
	out, err := tool("schedule_followup", map[string]any{
		"title":  "DM Patrol",
		"prompt": "Check DMs and reply if needed.",
		"every":  "30m",
		"push":   "asked",
		"agent_target": map[string]any{
			"mode":       "reuse_agent",
			"machine":    "workbox",
			"session_id": "agent-ops-1",
			"if_busy":    "skip",
		},
	})
	if err != nil {
		t.Fatalf("create reuse_agent follow-up: %v (%s)", err, out)
	}
	if !strings.Contains(out, "reuses Agent") || !strings.Contains(out, "Ops Bot") {
		t.Fatalf("expected reply to confirm reuse_agent target, got %q", out)
	}
	var fu schedule.Task
	for _, x := range h.sched.TasksView(ctx) {
		if strings.HasPrefix(x.ID, "fu_") {
			fu = x
		}
	}

	upgraded, ok := taskByID(h, fu.ID)
	if !ok {
		t.Fatalf("task %s missing", fu.ID)
	}
	if upgraded.Repeat != schedule.RepeatInterval || upgraded.EveryMinutes != 30 || upgraded.Title != "DM Patrol" || upgraded.Prompt != "Check DMs and reply if needed." {
		t.Fatalf("schedule/title/prompt wrong: %+v", upgraded)
	}
	if upgraded.AgentTarget == nil || upgraded.AgentTarget.Mode != assistantwire.TargetModeReuseAgent ||
		upgraded.AgentTarget.MachineID != "workbox" || upgraded.AgentTarget.SessionID != "agent-ops-1" ||
		upgraded.AgentTarget.IfBusy != assistantwire.AgentBusySkip || upgraded.Push != schedule.PushAsked {
		t.Fatalf("unexpected AgentTarget: %+v", upgraded.AgentTarget)
	}

	// 3. list_followups shows the bound Agent target and keptSessions keeps it listed.
	listed := h.describeSchedule(ctx, "")
	if !strings.Contains(listed, "reuses Agent") || !strings.Contains(listed, "Ops Bot") {
		t.Fatalf("list_followups missing reuse_agent summary: %s", listed)
	}
	kept := keptSessions(Settings{Main: "main", MachineID: "server"}, h.taskViews(ctx), nil, nil)
	foundKept := false
	for _, ref := range kept {
		if ref.MachineID == "workbox" && ref.SessionID == "agent-ops-1" {
			foundKept = true
		}
	}
	if !foundKept {
		t.Fatalf("keptSessions did not include bound reuse_agent session: %+v", kept)
	}

	// 4. Refuses Assistant sessions, top-level launcher/model with agent_target, and fresh_each_run on reuse_agent.
	target := map[string]any{"mode": "reuse_agent", "machine": "workbox", "session_id": "agent-ops-1"}
	base := func(extra map[string]any) map[string]any {
		m := map[string]any{"prompt": "x", "every": "30m", "agent_target": target}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	if _, err := tool("schedule_followup", base(map[string]any{"agent_target": map[string]any{"mode": "reuse_agent", "machine": "workbox", "session_id": "chat-assistant"}})); err == nil {
		t.Fatal("expected refusal when targeting an Assistant conversation")
	}
	if _, err := tool("schedule_followup", base(map[string]any{"launcher": "claude"})); err == nil {
		t.Fatal("expected refusal for top-level launcher on an Agent-targeted task")
	}
	if _, err := tool("schedule_followup", base(map[string]any{"fresh_each_run": true})); err == nil {
		t.Fatal("expected refusal for fresh_each_run on reuse_agent")
	}

	// 5. Create a new_agent cron task (default creates once, then reuses).
	outNew, err := tool("schedule_followup", map[string]any{
		"title":        "Nightly Repo Audit",
		"prompt":       "Run repo audit.",
		"cron":         "0 23 * * *",
		"agent_target": map[string]any{"mode": "new_agent", "machine": "workbox", "cwd": "/repo/ops"},
	})
	if err != nil {
		t.Fatalf("create new_agent task: %v (%s)", err, outNew)
	}
	if !strings.Contains(outNew, "creates on first run, then reuses") {
		t.Fatalf("expected create-once-then-reuse note, got %q", outNew)
	}
}

func TestScheduleRESTAgentTargetLifecycle(t *testing.T) {
	f := newFakeHub().withMachine()
	f.sessions["workbox"] = []proto.Session{
		{MachineID: "workbox", SessionID: "agent-ops-1", Title: "Ops Bot", Agent: "agy", Cwd: "/repo/ops", Status: proto.StatusDone, State: proto.StateIdle},
	}
	h := newStorelessService(t, f)
	do := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		return rec
	}

	// POST reuse_agent task and verify enriched GET view.
	rec := do("POST", "/api/v1/assistant/tasks", `{
		"title":"Ops Patrol","prompt":"Check status","repeat":"interval","every_minutes":15,"enabled":true,"push":"asked",
		"agent_target":{"mode":"reuse_agent","machine_id":"workbox","session_id":"agent-ops-1","if_busy":"skip"}
	}`)
	if rec.Code != 200 {
		t.Fatalf("POST reuse_agent: %d %s", rec.Code, rec.Body)
	}
	var created struct{ Task schedule.Task }
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal created: %v", err)
	}
	if created.Task.AgentTarget == nil || created.Task.AgentTarget.SessionTitle != "Ops Bot" || created.Task.ExecutionError != "" {
		t.Fatalf("unexpected enriched view: %+v (execErr=%q)", created.Task.AgentTarget, created.Task.ExecutionError)
	}

	// PUT switch to new_agent, seed RunSessionID + RunAgentSpec, then edit title (preserves RunSessionID), then POST /fresh (clears it).
	rec = do("PUT", "/api/v1/assistant/tasks/"+created.Task.ID, `{
		"title":"Ops Patrol","prompt":"Check status","repeat":"interval","every_minutes":15,"enabled":true,
		"agent_target":{"mode":"new_agent","machine_id":"workbox","cwd":"/repo/ops","launcher":"claude"}
	}`)
	if rec.Code != 200 {
		t.Fatalf("PUT new_agent: %d %s", rec.Code, rec.Body)
	}
	sc := snapshotSchedule(h, context.Background())
	idx := sc.index(created.Task.ID)
	sc.tasks[idx].RunMachineID = "workbox"
	sc.tasks[idx].RunSessionID = "bound-agent-1"
	sc.tasks[idx].RunAgentSpec = "spec-1"
	seedSchedule(h, sc)

	// Metadata edit without changing agent_target keeps RunSessionID and RunAgentSpec.
	rec = do("PUT", "/api/v1/assistant/tasks/"+created.Task.ID, `{"title":"Ops Patrol Renamed","enabled":false}`)
	if rec.Code != 200 {
		t.Fatalf("PUT metadata edit: %d %s", rec.Code, rec.Body)
	}
	afterMeta, _ := taskByID(h, created.Task.ID)
	if afterMeta.RunSessionID != "bound-agent-1" || afterMeta.RunAgentSpec != "spec-1" {
		t.Fatalf("metadata edit unexpectedly cleared bound agent: %+v", afterMeta)
	}

	// POST /fresh resets RunSessionID & RunAgentSpec so next run starts a fresh Agent.
	rec = do("POST", "/api/v1/assistant/tasks/"+created.Task.ID+"/fresh", `{}`)
	if rec.Code != 200 {
		t.Fatalf("POST /fresh: %d %s", rec.Code, rec.Body)
	}
	afterFresh, _ := taskByID(h, created.Task.ID)
	if afterFresh.RunSessionID != "" || afterFresh.RunAgentSpec != "" {
		t.Fatalf("POST /fresh did not clear RunSessionID/RunAgentSpec: %+v", afterFresh)
	}

	// PUT with agent_target: null restores Assistant conversation mode.
	rec = do("PUT", "/api/v1/assistant/tasks/"+created.Task.ID, `{"agent_target":null}`)
	if rec.Code != 200 {
		t.Fatalf("PUT clear agent_target: %d %s", rec.Code, rec.Body)
	}
	cleared, _ := taskByID(h, created.Task.ID)
	if cleared.AgentTarget != nil {
		t.Fatalf("expected agent_target cleared to nil, got %+v", cleared.AgentTarget)
	}
}

func TestScheduleRunAgentTargetEndToEnd(t *testing.T) {
	f := newFakeHub().withMachine()
	f.sessions["workbox"] = []proto.Session{
		{MachineID: "workbox", SessionID: "agent-ops-1", Title: "Ops Bot", Agent: "agy", Cwd: "/repo/ops", Status: proto.StatusDone, State: proto.StateIdle},
	}
	h := newStorelessService(t, f)
	h.turnPoll = 2 * time.Millisecond
	ctx := context.Background()
	setSettings(t, h, func(v *Settings) { v.Main, v.MachineID = "main", "server" })

	task := schedule.Task{
		ID: "fu_live", Title: "DM Patrol", Prompt: "Check DMs", Repeat: schedule.RepeatInterval, EveryMinutes: 30, Enabled: true, Push: schedule.PushAsked,
		AgentTarget: &assistantwire.AgentTarget{Mode: assistantwire.TargetModeReuseAgent, MachineID: "workbox", SessionID: "agent-ops-1", IfBusy: assistantwire.AgentBusySkip},
	}
	sc := snapshotSchedule(h, ctx)
	sc.tasks = append(sc.tasks, task)
	seedSchedule(h, sc)

	now := time.Now()
	sess, err := h.sched.RunTask(task, now, now, false, false)
	if err != nil {
		t.Fatalf("runTask reuse_agent: %v", err)
	}
	if sess.MachineID != "workbox" || sess.SessionID != "agent-ops-1" {
		t.Fatalf("unexpected run session: %+v", sess)
	}

	// Verify DeviceSessionSend was called directly and NO Assistant conversation was started or sent to.
	f.mu.Lock()
	var sawSend, sawAssistant bool
	for _, c := range f.calls {
		if c.Device == "workbox" && c.Method == DeviceSessionSend {
			sawSend = true
		}
		if strings.HasPrefix(c.Method, "assistant.") {
			sawAssistant = true
		}
	}
	f.mu.Unlock()
	if !sawSend || sawAssistant {
		t.Fatalf("expected direct session.send without assistant chat: sawSend=%v sawAssistant=%v", sawSend, sawAssistant)
	}

	// While run is active, report_to_supervisor from the Agent is handled and notifies the owner!
	reportReply, err := h.reportToSupervisor(ctx, "workbox", "agent-ops-1", json.RawMessage(`{"kind":"done","text":"Replied to 1 DM"}`), time.Now())
	if err != nil || !strings.Contains(reportReply, "notified") {
		t.Fatalf("reportToSupervisor for active scheduled Agent run: %q, err=%v", reportReply, err)
	}
	f.mu.Lock()
	pushedCount := len(f.pushes)
	f.mu.Unlock()
	if pushedCount == 0 {
		t.Fatal("expected owner notification after Agent report_to_supervisor")
	}

	// Agent-targeted scheduled task notifications push directly to devices/channels targeting the Agent session
	// and must NEVER pollute the main conversation feed with a notice banner.
	items, _, err := h.feed(ctx, "main", time.Time{})
	if err != nil {
		t.Fatalf("read main feed: %v", err)
	}
	for _, it := range items {
		if it.Kind == feedNotice {
			t.Fatalf("agent-target scheduled run unexpectedly wrote feedNotice into main chat: %+v (%s)", it, string(it.Body))
		}
	}

	// Direct PushResult (both PushAsked and FromReport) pushes to devices/channels targeting the Agent session
	// and never writes a notice banner into the main conversation feed.
	host := schedAgentHost{s: h}
	host.PushResult(ctx, schedagent.ResultNotification{
		TaskID: "fu_live", TaskLabel: "DM Patrol", MachineID: "workbox", MachineName: "Mac mini",
		SessionID: "agent-ops-1", SessionName: "Inbox helper", Summary: "**New Lead Detected**",
		PushAsked: true, FromReport: false, Lang: i18n.ZhHans,
	})
	items, _, err = h.feed(ctx, "main", time.Time{})
	if err != nil {
		t.Fatalf("read main feed after PushResult: %v", err)
	}
	for _, it := range items {
		if it.Kind == feedNotice {
			t.Fatalf("PushResult unexpectedly wrote feedNotice into main chat: %+v (%s)", it, string(it.Body))
		}
	}
	f.mu.Lock()
	lastPush := f.pushes[len(f.pushes)-1]
	f.mu.Unlock()
	if lastPush.DeviceID != "workbox" || lastPush.SessionID != "agent-ops-1" || lastPush.Title != "DM Patrol" {
		t.Fatalf("unexpected direct push notification: %+v", lastPush)
	}
}

// A scheduled run's blocker starts a turn of the main conversation, though its Agent runs on another computer.
func TestAScheduledAgentsBlockerReachesMain(t *testing.T) {
	f := newFakeHub().withMachine()
	f.sessions["workbox"] = []proto.Session{
		{MachineID: "workbox", SessionID: "agent-ops-1", Title: "Ops Bot", Agent: "agy", Cwd: "/repo/ops", Status: proto.StatusDone, State: proto.StateIdle},
	}
	f.sessions["server"] = []proto.Session{{MachineID: "server", SessionID: "main", Assistant: true, Status: proto.StatusDone, State: proto.StateIdle}}
	f.known["main"] = true
	h := newStorelessService(t, f)
	h.turnPoll = 2 * time.Millisecond
	ctx := context.Background()
	setSettings(t, h, func(v *Settings) { v.Main, v.MachineID = "main", "server" })
	task := schedule.Task{
		ID: "fu_live", Title: "DM Patrol", Prompt: "Check DMs", Repeat: schedule.RepeatInterval, EveryMinutes: 30, Enabled: true,
		AgentTarget: &assistantwire.AgentTarget{Mode: assistantwire.TargetModeReuseAgent, MachineID: "workbox", SessionID: "agent-ops-1"},
	}
	sc := snapshotSchedule(h, ctx)
	sc.tasks = append(sc.tasks, task)
	seedSchedule(h, sc)
	now := time.Now()
	if _, err := h.sched.RunTask(task, now, now, false, false); err != nil {
		t.Fatal(err)
	}

	if _, err := h.reportToSupervisor(ctx, "workbox", "agent-ops-1",
		json.RawMessage(`{"kind":"blocked","text":"The login expired","evidence":["exit 1 of the probe","HTTP 401"]}`), now); err != nil {
		t.Fatal(err)
	}
	told := f.noticesTo("main")
	if len(told) != 1 {
		t.Fatalf("Main got %d messages", len(told))
	}
	for _, want := range []string{"DM Patrol", "agent-ops-1", "Blocker from a scheduled run:\nThe login expired\nexit 1 of the probe\nHTTP 401"} {
		if !strings.Contains(told[0], want) {
			t.Errorf("Main's message lacks %q:\n%s", want, told[0])
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.pushes) != 0 {
		t.Fatalf("the owner was pushed: %+v", f.pushes)
	}
}

// With no main conversation (put away until the owner's next message), and for a track's run whose words stay out of
// it, the owner is told as before: once, and not again at the run's end.
func TestAScheduledAgentsBlockerWithoutMainGoesToTheOwner(t *testing.T) {
	for name, c := range map[string]struct{ main, space string }{"no main": {}, "a track's run": {main: "main", space: "health"}} {
		t.Run(name, func(t *testing.T) {
			f := newFakeHub().withMachine()
			f.sessions["workbox"] = []proto.Session{
				{MachineID: "workbox", SessionID: "agent-ops-1", Title: "Ops Bot", Agent: "agy", Cwd: "/repo/ops", Status: proto.StatusDone, State: proto.StateIdle},
			}
			f.sessions["server"] = []proto.Session{{MachineID: "server", SessionID: "main", Assistant: true, Status: proto.StatusDone, State: proto.StateIdle}}
			f.known["main"] = true
			h := newStorelessService(t, f)
			h.turnPoll = 2 * time.Millisecond
			ctx := context.Background()
			setSettings(t, h, func(v *Settings) { v.Main, v.MachineID = c.main, "server" })
			task := schedule.Task{
				ID: "fu_live", Title: "Private Patrol", Prompt: "Check", Space: c.space, Repeat: schedule.RepeatInterval, EveryMinutes: 30, Enabled: true,
				AgentTarget: &assistantwire.AgentTarget{Mode: assistantwire.TargetModeReuseAgent, MachineID: "workbox", SessionID: "agent-ops-1"},
			}
			sc := snapshotSchedule(h, ctx)
			sc.tasks = append(sc.tasks, task)
			seedSchedule(h, sc)
			now := time.Now()
			if _, err := h.sched.RunTask(task, now, now, false, false); err != nil {
				t.Fatal(err)
			}
			var runID string
			f.mu.Lock()
			for _, call := range f.calls {
				var p struct {
					ID string `json:"client_msg_id"`
				}
				if call.Method == DeviceSessionSend && json.Unmarshal(call.Params, &p) == nil {
					runID = strings.TrimPrefix(p.ID, prompts.ScheduleDeliveryID(""))
				}
			}
			f.mu.Unlock()

			reply, err := h.reportToSupervisor(ctx, "workbox", "agent-ops-1",
				json.RawMessage(`{"kind":"blocked","text":"The login expired","evidence":["HTTP 401"]}`), now)
			if err != nil || strings.Contains(reply, "main conversation") {
				t.Fatalf("reply: %q, %v", reply, err)
			}
			h.schedAgent.Finish(ctx, runID, true)
			if told := f.noticesTo("main"); len(told) != 0 {
				t.Fatalf("Main was told: %q", told)
			}
			if queued, _ := h.queuedRelays(); len(queued) != 0 {
				t.Fatalf("queued: %v", queued)
			}
			feed, _, err := h.feed(ctx, "main", time.Time{})
			if err != nil {
				t.Fatal(err)
			}
			for _, it := range feed {
				for _, word := range []string{"Private Patrol", "The login expired", "HTTP 401"} {
					if strings.Contains(string(it.Body), word) {
						t.Fatalf("Main's feed has %q: %s", word, it.Body)
					}
				}
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if runID == "" || len(f.pushes) != 1 {
				t.Fatalf("run %q, pushes %+v", runID, f.pushes)
			}
		})
	}
}

// An Agent's run is followed past an approval and past a restart of the manager: its result reaches the owner once, or
// not at all when the Agent had reported before the restart. Before this either one ended the watch and lost the push.
func TestScheduleAgentRunResultAfterAnApprovalAndARestart(t *testing.T) {
	for _, reported := range []bool{false, true} {
		t.Run(fmt.Sprintf("reported=%v", reported), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFakeHub().withMachine()
				state := func(status, state string) {
					f.setSessions("workbox", proto.Session{MachineID: "workbox", SessionID: "agent-1", Title: "Ops Bot", Agent: "agy", Cwd: "/repo/ops", Status: status, State: state})
				}
				state(proto.StatusDone, proto.StateIdle)
				store := &memStore{}
				manager := func(st Store) *Service {
					return New(Options{Hub: f, Store: func() Store { return st }, Logf: testLogf(t)})
				}
				h := manager(store)
				h.turnPoll = 48 * time.Hour // it is stopped before its watcher looks again
				storeScheduleTasks(t, h, []schedule.Task{{ID: "fu_live", Title: "DM Patrol", Prompt: "Check DMs", Repeat: schedule.RepeatInterval, EveryMinutes: 24 * 60, At: time.Now(), Enabled: true, Push: schedule.PushAsked,
					AgentTarget: &assistantwire.AgentTarget{Mode: assistantwire.TargetModeReuseAgent, MachineID: "workbox", SessionID: "agent-1", IfBusy: assistantwire.AgentBusySkip}}})
				h.sched.RunDue(t.Context(), time.Now())
				h.sched.WaitForDueRuns()
				_, runs := scheduleState(h)
				if len(runs) != 1 || runs[0].Phase != schedule.PhaseRunning || runs[0].TargetMode != assistantwire.TargetModeReuseAgent {
					t.Fatalf("the sent run: %+v", runs)
				}
				state(proto.StatusWorking, proto.StateWorking)
				if reported {
					if _, err := h.reportToSupervisor(t.Context(), "workbox", "agent-1", json.RawMessage(`{"kind":"done","text":"Replied to 1 DM"}`), time.Now()); err != nil {
						t.Fatal(err)
					}
				}
				state(proto.StatusWorking, proto.StateNeedsYou)
				<-time.After(2 * time.Hour)
				before := len(f.pushed())

				// The manager is replaced while the Agent waits; the owner then answers, and it finishes.
				next := manager(&memStore{vals: maps.Clone(store.vals)})
				next.turnPoll = time.Second
				next.sched.RunDue(t.Context(), time.Now())
				next.sched.WaitForDueRuns()
				if !next.schedAgent.OwnsFinishedTurn("workbox", "agent-1", runs[0].At.Add(time.Second)) {
					t.Fatal("the resumed run does not own its Agent's turn")
				}
				f.setItems(proto.Item{ID: "ask", Role: "user", Kind: proto.KindText, Text: "⏰", ClientMsgID: prompts.ScheduleDeliveryID(runs[0].ID)},
					proto.Item{ID: "answer", Role: "assistant", Kind: proto.KindText, Text: "Replied to 2 new DMs."})
				state(proto.StatusDone, proto.StateIdle)
				<-time.After(10 * time.Second)
				synctest.Wait()
				_, runs = scheduleState(next)
				if i := slices.IndexFunc(runs, func(r schedule.ScheduleRun) bool { return r.Phase != "" }); i >= 0 {
					t.Fatalf("the run was not settled: %+v", runs[i])
				}
				if pushed, want := f.pushed()[before:], map[bool]int{true: 0, false: 1}[reported]; len(pushed) != want || want == 1 && pushed[0].Body != "Replied to 2 new DMs." {
					t.Fatalf("pushed %+v, want %d results", pushed, want)
				}
				<-time.After(3 * 24 * time.Hour)
			})
		})
	}
}

func TestScheduleAgentTargetBusySkipRecordsOnlySkippedAndNeverFails(t *testing.T) {
	f := newFakeHub().withMachine()
	f.settings = &Settings{Main: "main", MachineID: "server", Timezone: "Asia/Shanghai"}
	f.sessions["workbox"] = []proto.Session{
		{MachineID: "workbox", SessionID: "agent-ops-1", Title: "Ops Bot", Agent: "agy", Cwd: "/repo/ops", Status: proto.StatusWorking, State: proto.StateWorking},
		{MachineID: "workbox", SessionID: "agent-bound-1", Title: "Bound Bot", Agent: "claude", Cwd: "/repo/ops", Status: proto.StatusWorking, State: proto.StateWorking},
	}
	h := newStorelessService(t, f)
	ctx := context.Background()
	loc, _ := time.LoadLocation("Asia/Shanghai")
	now := time.Date(2026, 11, 29, 16, 54, 0, 0, loc)

	reuseTask := schedule.Task{
		ID: "fu_busy_reuse", Title: "DM Patrol", Prompt: "Check DMs", Repeat: schedule.RepeatInterval, EveryMinutes: 30, Enabled: true, Push: schedule.PushAsked,
		AgentTarget: &assistantwire.AgentTarget{Mode: assistantwire.TargetModeReuseAgent, MachineID: "workbox", SessionID: "agent-ops-1", IfBusy: assistantwire.AgentBusySkip},
	}
	newReuseTask := schedule.Task{
		ID: "fu_busy_new", Title: "Repo Patrol", Prompt: "Check repo", Repeat: schedule.RepeatInterval, EveryMinutes: 30, Enabled: true,
		RunMachineID: "workbox", RunSessionID: "agent-bound-1",
		AgentTarget: &assistantwire.AgentTarget{Mode: assistantwire.TargetModeNewAgent, MachineID: "workbox", Cwd: "/repo/ops", IfBusy: assistantwire.AgentBusySkip},
	}
	sc := snapshotSchedule(h, ctx)
	sc.tasks = append(sc.tasks, reuseTask, newReuseTask)
	seedSchedule(h, sc)

	// Trigger reuse_agent 3 times while busy (enough to trigger a streak if busy skips wrongly schedule.CountsForStreak).
	for i := range schedule.StreakLimit {
		at := now.Add(time.Duration(i) * 30 * time.Minute)
		if _, err := h.sched.RunTask(reuseTask, at, at, false, false); err != schedule.ErrTaskBusy {
			t.Fatalf("reuse_agent busy run %d: got %v, want errTaskBusy", i+1, err)
		}
	}
	// Trigger new_agent bound-reuse once while busy.
	if _, err := h.sched.RunTask(newReuseTask, now, now, false, false); err != schedule.ErrTaskBusy {
		t.Fatalf("new_agent busy run: got %v, want errTaskBusy", err)
	}

	// Verify run history has ONLY skipped entries (1 per trigger), ZERO failed entries, and BusySkipped=true.
	sc = snapshotSchedule(h, ctx)
	runs := append([]schedule.ScheduleRun(nil), sc.runs...)

	if len(runs) != schedule.StreakLimit+1 {
		t.Fatalf("expected exactly %d skipped runs (no duplicate failed runs), got %d: %+v", schedule.StreakLimit+1, len(runs), runs)
	}
	for _, r := range runs {
		if r.Status != schedule.RunSkipped || !r.BusySkipped || r.StreakTold {
			t.Fatalf("expected clean BusySkipped run without failure/streak, got %+v", r)
		}
	}

	// schedule.Task LastStatus must remain skipped, never overwritten with failed.
	for _, id := range []string{reuseTask.ID, newReuseTask.ID} {
		saved, ok := taskByID(h, id)
		if !ok || saved.LastStatus != schedule.RunSkipped {
			t.Fatalf("task %s LastStatus = %q, want %q", id, saved.LastStatus, schedule.RunSkipped)
		}
	}

	// The Today card and pushes omit deliberate if_busy=skip outcomes.
	checkAt := now.Add(2 * time.Hour)
	since := time.Date(checkAt.Year(), checkAt.Month(), checkAt.Day()-1, 18, 0, 0, 0, loc)
	if failed, total := h.todayFailures(ctx, "*", since, loc); len(failed) != 0 || total != 0 {
		t.Fatalf("expected 0 today failures for if_busy=skip, got %d (%+v)", total, failed)
	}
	if pushes := f.pushed(); len(pushes) != 0 {
		t.Fatalf("expected 0 failure/streak pushes for working if_busy=skip, got %+v", pushes)
	}

	// Manual "Run now" on a busy reuse_agent still returns 409 Conflict (busy_wait) and records only skipped.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/assistant/tasks/"+reuseTask.ID+"/run", strings.NewReader("{}")))
	if rec.Code != 409 {
		t.Fatalf("manual run while busy: HTTP %d %s, want 409", rec.Code, rec.Body)
	}
	sc = snapshotSchedule(h, ctx)
	for _, r := range sc.runs {
		if r.Status == schedule.RunFailed {

			t.Fatalf("manual busy run unexpectedly recorded a failed run: %+v", r)
		}
	}

}
