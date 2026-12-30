package schedagent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(t time.Time) *fakeClock { return &fakeClock{now: t} }
func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type fakeHost struct {
	mu           sync.Mutex
	devices      map[string]MachineInfo
	sessions     map[string]proto.Session // key: machine+"/"+sid
	stopCauses   map[string]proto.StopCause
	sendQueued   bool
	sendErr      error
	findErr      error // the computer cannot say what it runs
	resumeErr    error
	startSess    proto.Session
	startLaunch  string
	startErr     error
	turnItems    map[string][]proto.Item
	sentParams   []map[string]any
	resumedCalls []struct {
		sid       string
		delegated bool
	}
	startedReqs  []StartAgentRequest
	adopted      []struct{ taskID, mid, sid, spec string }
	pushes       []ResultNotification
	waitingSkips []string
	skippedRuns  []RunRecord
	failedRuns   []error
	sentRuns     []RunRecord
	reported     []string
	asked        []struct{ runID, label, kind, report string }
	noMain       bool
}

func newFakeHost() *fakeHost {
	return &fakeHost{
		devices:    map[string]MachineInfo{},
		sessions:   map[string]proto.Session{},
		stopCauses: map[string]proto.StopCause{},
		turnItems:  map[string][]proto.Item{},
	}
}

func (h *fakeHost) Device(_ context.Context, machineID string) (MachineInfo, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	d, ok := h.devices[machineID]
	return d, ok
}

func (h *fakeHost) FindSession(_ context.Context, machineID, sessionID string) (proto.Session, bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.findErr != nil {
		return proto.Session{}, false, h.findErr
	}
	s, ok := h.sessions[machineID+"/"+sessionID]
	return s, ok, nil
}

func (h *fakeHost) SessionStopCause(_ context.Context, machineID, sessionID string) (proto.StopCause, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.stopCauses[machineID+"/"+sessionID], nil
}

func (h *fakeHost) SendToAgent(_ context.Context, _ string, params map[string]any) (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	cp := make(map[string]any, len(params))
	for k, v := range params {
		cp[k] = v
	}
	h.sentParams = append(h.sentParams, cp)
	return h.sendQueued, h.sendErr
}

func (h *fakeHost) ResumeAgent(_ context.Context, _ string, sess proto.Session, _ string, _ *proto.MessageSource, _ string, delegated bool) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.resumedCalls = append(h.resumedCalls, struct {
		sid       string
		delegated bool
	}{sid: sess.SessionID, delegated: delegated})
	return h.resumeErr
}

func (h *fakeHost) StartNewAgent(_ context.Context, req StartAgentRequest) (proto.Session, string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.startedReqs = append(h.startedReqs, req)
	if h.startErr != nil {
		return proto.Session{}, "", h.startErr
	}
	sess := h.startSess
	if sess.MachineID == "" {
		sess.MachineID = req.MachineID
	}
	if sess.Cwd == "" {
		sess.Cwd = req.Cwd
	}
	h.sessions[sess.MachineID+"/"+sess.SessionID] = sess
	return sess, h.startLaunch, nil
}

func (h *fakeHost) AdoptAgentSession(taskID, machineID, sessionID, _, spec string, _ AgentExecutionInfo) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.adopted = append(h.adopted, struct{ taskID, mid, sid, spec string }{taskID, machineID, sessionID, spec})
}

func (h *fakeHost) LastTurnItems(_ context.Context, machineID, sessionID string) ([]proto.Item, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	items, ok := h.turnItems[machineID+"/"+sessionID]
	return items, ok
}

func (h *fakeHost) PushResult(_ context.Context, req ResultNotification) {
	h.mu.Lock()
	h.pushes = append(h.pushes, req)
	h.mu.Unlock()
}

func (h *fakeHost) NotifyWaitingSkip(_ context.Context, taskID, _, _, _, _, _ string) {
	h.mu.Lock()
	h.waitingSkips = append(h.waitingSkips, taskID)
	h.mu.Unlock()
}

func (h *fakeHost) SkipRun(run RunRecord, why error) error {
	h.mu.Lock()
	h.skippedRuns = append(h.skippedRuns, run)
	h.mu.Unlock()
	return why
}

func (h *fakeHost) FailRun(_ context.Context, _, _, _, _ string, _ RunRecord, err error) error {
	h.mu.Lock()
	h.failedRuns = append(h.failedRuns, err)
	h.mu.Unlock()
	return err
}

func (h *fakeHost) RunSent(run RunRecord, _ bool) {
	h.mu.Lock()
	h.sentRuns = append(h.sentRuns, run)
	h.mu.Unlock()
}

func (h *fakeHost) RunReported(runID string) {
	h.mu.Lock()
	h.reported = append(h.reported, runID)
	h.mu.Unlock()
}

func (h *fakeHost) AskMain(_ context.Context, run ActiveRun, kind, report string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.noMain {
		return false
	}
	h.asked = append(h.asked, struct{ runID, label, kind, report string }{run.RunID, run.TaskLabel, kind, report})
	return true
}

func (h *fakeHost) Lang(_ context.Context) i18n.Lang { return i18n.En }

// skipRewritingHost simulates a host adapter that translates ErrTaskBusy to a distinct error instance on SkipRun.
type skipRewritingHost struct{ *fakeHost }

func (h skipRewritingHost) SkipRun(run RunRecord, why error) error {
	_ = h.fakeHost.SkipRun(run, why)
	return errors.New("translated busy skip")
}

func TestParseAndValidateTarget(t *testing.T) {
	t.Parallel()
	lookupMachine := func(name string) (MachineInfo, bool) {
		if name == "workbox" || name == "Work Box" {
			return MachineInfo{ID: "workbox", Name: "Work Box", Online: true}, true
		}
		return MachineInfo{}, false
	}
	lookupSession := func(mid, sid string) (proto.Session, bool) {
		switch mid + "/" + sid {
		case "workbox/sess-agent":
			return proto.Session{MachineID: "workbox", SessionID: "sess-agent", Title: "Ops Agent"}, true
		case "workbox/sess-assistant":
			return proto.Session{MachineID: "workbox", SessionID: "sess-assistant", Assistant: true}, true
		case "workbox/sess-readonly":
			return proto.Session{MachineID: "workbox", SessionID: "sess-readonly", SourceKind: "ext", Capabilities: &proto.SessionCapabilities{Read: true, Send: false}}, true
		}
		return proto.Session{}, false
	}

	// Null / empty / "assistant" clear target cleanly.
	for _, raw := range []string{"null", `""`, `"assistant"`, `{"mode":"assistant"}`} {
		got, present, err := ParseTargetJSON(json.RawMessage(raw))
		if err != nil || !present || got != nil {
			t.Fatalf("ParseTargetJSON(%s) = (%v, %v, %v), want (nil, true, nil)", raw, got, present, err)
		}
	}

	// Absent raw returns present=false.
	if got, present, err := ParseTargetJSON(nil); err != nil || present || got != nil {
		t.Fatalf("ParseTargetJSON(nil) = (%v, %v, %v)", got, present, err)
	}

	// Valid reuse_agent with "machine" alias defaults if_busy to "skip".
	parsed, present, err := ParseTargetJSON(json.RawMessage(`{"mode":"reuse_agent","machine":"Work Box","session_id":"sess-agent"}`))
	if err != nil || !present {
		t.Fatalf("parse reuse_agent: %v", err)
	}
	v, err := ValidateTarget(parsed, false, lookupMachine, lookupSession)
	if err != nil {
		t.Fatalf("validate reuse_agent: %v", err)
	}
	if v.MachineID != "workbox" || v.SessionID != "sess-agent" || v.IfBusy != assistantwire.AgentBusySkip {
		t.Fatalf("unexpected validated reuse_agent: %+v", v)
	}

	// Valid new_agent with optional fields.
	parsedNew, _, err := ParseTargetJSON(json.RawMessage(`{"mode":"new_agent","machine_id":"workbox","cwd":"~/proj","launcher":"claude","model":"sonnet","effort":"high","if_busy":"queue"}`))
	if err != nil {
		t.Fatalf("parse new_agent: %v", err)
	}
	vn, err := ValidateTarget(parsedNew, true, lookupMachine, lookupSession)
	if err != nil {
		t.Fatalf("validate new_agent: %v", err)
	}
	if vn.Cwd != "~/proj" || vn.Launcher != "claude" || vn.IfBusy != assistantwire.AgentBusyQueue {
		t.Fatalf("unexpected validated new_agent: %+v", vn)
	}

	// A level is only read as a word here; the launcher that is to take it is asked where its computer is known.
	codex, _, err := ParseTargetJSON(json.RawMessage(`{"mode":"new_agent","machine_id":"workbox","cwd":"~/proj","launcher":"codex","effort":"ultra"}`))
	if err != nil {
		t.Fatalf("parse codex new_agent: %v", err)
	}
	if _, err := ValidateTarget(codex, true, lookupMachine, lookupSession); err != nil {
		t.Fatalf("validate codex ultra: %v", err)
	}

	// Refusals:
	badCases := []struct {
		name  string
		raw   string
		fresh bool
	}{
		{"unknown mode", `{"mode":"clone","machine":"workbox"}`, false},
		{"unknown if_busy", `{"mode":"reuse_agent","machine":"workbox","session_id":"sess-agent","if_busy":"drop"}`, false},
		{"missing machine", `{"mode":"reuse_agent","session_id":"sess-agent"}`, false},
		{"unknown machine", `{"mode":"reuse_agent","machine":"ghost","session_id":"sess-agent"}`, false},
		{"missing session", `{"mode":"reuse_agent","machine":"workbox"}`, false},
		{"assistant session", `{"mode":"reuse_agent","machine":"workbox","session_id":"sess-assistant"}`, false},
		{"readonly session", `{"mode":"reuse_agent","machine":"workbox","session_id":"sess-readonly"}`, false},
		{"reuse with fresh", `{"mode":"reuse_agent","machine":"workbox","session_id":"sess-agent"}`, true},
		{"new missing cwd", `{"mode":"new_agent","machine":"workbox"}`, false},
		{"no word for a level", `{"mode":"new_agent","machine":"workbox","cwd":"~/proj","launcher":"claude","effort":"very high"}`, false},
	}
	for _, tc := range badCases {
		p, _, perr := ParseTargetJSON(json.RawMessage(tc.raw))
		if perr != nil {
			continue
		}
		if _, err := ValidateTarget(p, tc.fresh, lookupMachine, lookupSession); err == nil {
			t.Errorf("%s: expected error, got nil", tc.name)
		}
	}
}

func TestExtractTurnReplyFindsTheScheduledTurn(t *testing.T) {
	t.Parallel()
	items := []proto.Item{
		{Role: "user", Kind: proto.KindText, Text: "Old user question"},
		{Role: "assistant", Kind: proto.KindText, Text: "Old answer from prior turn"},
		{Role: "user", Kind: proto.KindText, ClientMsgID: "sched_run1", Text: "⏰ Patrol"},
		{Role: "assistant", Kind: proto.KindToolUse, ToolName: "check_dms"},
		{Role: "assistant", Kind: proto.KindText, Text: "Replied to 1 DM."},
	}
	reply, found, toolOnly := ExtractTurnReply(items, "sched_run1", "run1")
	if !found || toolOnly || reply != "Replied to 1 DM." {
		t.Fatalf("ExtractTurnReply = (%q, %v, %v)", reply, found, toolOnly)
	}

	// Tool-only turn with no text does not leak prior turn's text.
	toolItems := []proto.Item{
		{Role: "user", Kind: proto.KindText, Text: "Prior turn"},
		{Role: "assistant", Kind: proto.KindText, Text: "Prior answer"},
		{Role: "user", Kind: proto.KindText, ClientMsgID: "sched_run2", Text: "⏰ Patrol"},
		{Role: "assistant", Kind: proto.KindToolUse, ToolName: "check_dms"},
	}
	reply, found, toolOnly = ExtractTurnReply(toolItems, "sched_run2", "run2")
	if !found || !toolOnly || reply != "" {
		t.Fatalf("ExtractTurnReply tool-only = (%q, %v, %v)", reply, found, toolOnly)
	}
}

func TestDispatchReuseAgentIdleBusyAndResume(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	clk := newFakeClock(now)

	// 1. Idle live Agent: sends directly, with no push for a tool-only turn.
	h := newFakeHost()
	h.devices["workbox"] = MachineInfo{ID: "workbox", Name: "Work Box", Online: true}
	h.sessions["workbox/sess-1"] = proto.Session{MachineID: "workbox", SessionID: "sess-1", Title: "Ops Agent", Status: proto.StatusDone, State: proto.StateIdle}
	h.turnItems["workbox/sess-1"] = []proto.Item{
		{Role: "user", Kind: proto.KindText, ClientMsgID: "sched_r1", Text: "⏰ DM Patrol"},
		{Role: "assistant", Kind: proto.KindToolUse, ToolName: "check_dms"},
	}
	d := New(Dependencies{Host: h, Clock: clk})
	task := TargetTask{
		ID: "fu_1", Label: "DM Patrol", Prompt: "Check DMs", Repeat: "interval", EveryText: "30 minutes", PushAsked: true,
		Target: &assistantwire.AgentTarget{Mode: assistantwire.TargetModeReuseAgent, MachineID: "workbox", SessionID: "sess-1", IfBusy: assistantwire.AgentBusySkip},
	}
	sess, err := d.Dispatch(context.Background(), task, RunRecord{ID: "r1", RefID: "fu_1", Title: "DM Patrol"}, now, now, time.UTC, false)
	if err != nil {
		t.Fatalf("dispatch idle reuse: %v", err)
	}
	if sess.SessionID != "sess-1" || len(h.sentParams) != 1 || len(h.startedReqs) != 0 {
		t.Fatalf("unexpected send/start counts: sent=%d started=%d", len(h.sentParams), len(h.startedReqs))
	}
	if !d.OwnsFinishedTurn("workbox", "sess-1", now) {
		t.Fatal("expected tracker to own the active scheduled turn")
	}
	d.Finish(t.Context(), "r1", true)
	if len(h.pushes) != 0 {
		t.Fatalf("tool-only run should not push, got %+v", h.pushes)
	}
	// A later user turn started after FinishedAt must NOT be owned by the scheduled run.
	if d.OwnsFinishedTurn("workbox", "sess-1", clk.Now().Add(5*time.Second)) {
		t.Fatal("subsequent manual user turn should not be suppressed")
	}

	// 2. Busy Agent with if_busy: "skip" skips and notifies if waiting on user.
	// Even if Host.SkipRun returns a host-localized error distinct from ErrTaskBusy, Dispatch must never fall through to FailRun.
	h2 := newFakeHost()
	h2.devices["workbox"] = MachineInfo{ID: "workbox", Name: "Work Box", Online: true}
	h2.sessions["workbox/sess-1"] = proto.Session{MachineID: "workbox", SessionID: "sess-1", Status: proto.StatusWorking, State: proto.StateNeedsYou}
	d2 := New(Dependencies{Host: skipRewritingHost{h2}, Clock: clk})
	if _, err := d2.Dispatch(context.Background(), task, RunRecord{ID: "r2", RefID: "fu_1"}, now, now, time.UTC, false); !errors.Is(err, ErrTaskBusy) {
		t.Fatalf("busy skip got %v, want ErrTaskBusy", err)
	}
	if len(h2.sentParams) != 0 || len(h2.waitingSkips) != 1 || len(h2.skippedRuns) != 1 || len(h2.failedRuns) != 0 {
		t.Fatalf("busy skip side effects: sent=%d waiting=%d skipped=%d failed=%d", len(h2.sentParams), len(h2.waitingSkips), len(h2.skippedRuns), len(h2.failedRuns))
	}

	// 3. Stopped terminal Agent with StopIdle auto-resumes; StopUser is refused.
	h3 := newFakeHost()
	h3.devices["workbox"] = MachineInfo{ID: "workbox", Name: "Work Box", Online: true}
	h3.sessions["workbox/sess-stopped"] = proto.Session{
		MachineID: "workbox", SessionID: "sess-stopped", Status: proto.StatusOffline, SourceKind: "codex_history",
		Capabilities: &proto.SessionCapabilities{Read: true, Terminal: true, StopCause: proto.StopExit, DelegatedResume: true},
	}
	d3 := New(Dependencies{Host: h3, Clock: clk})
	taskStopped := task
	taskStopped.Target = &assistantwire.AgentTarget{Mode: assistantwire.TargetModeReuseAgent, MachineID: "workbox", SessionID: "sess-stopped"}
	if _, err := d3.Dispatch(context.Background(), taskStopped, RunRecord{ID: "r3", RefID: "fu_1"}, now, now, time.UTC, false); err != nil {
		t.Fatalf("stopped auto-resume failed: %v", err)
	}
	if len(h3.resumedCalls) != 1 || !h3.resumedCalls[0].delegated {
		t.Fatalf("expected delegated resume, got %+v", h3.resumedCalls)
	}

	h4 := newFakeHost()
	h4.devices["workbox"] = MachineInfo{ID: "workbox", Name: "Work Box", Online: true}
	h4.sessions["workbox/sess-user-stop"] = proto.Session{
		MachineID: "workbox", SessionID: "sess-user-stop", Status: proto.StatusOffline, SourceKind: "codex_history",
		Capabilities: &proto.SessionCapabilities{Read: true, Terminal: true, StopCause: proto.StopUser, DelegatedResume: true},
	}
	d4 := New(Dependencies{Host: h4, Clock: clk})
	taskUserStop := task
	taskUserStop.Target = &assistantwire.AgentTarget{Mode: assistantwire.TargetModeReuseAgent, MachineID: "workbox", SessionID: "sess-user-stop"}
	if _, err := d4.Dispatch(context.Background(), taskUserStop, RunRecord{ID: "r4", RefID: "fu_1"}, now, now, time.UTC, false); err == nil {
		t.Fatal("expected refusal for StopUser agent")
	}
	if len(h4.resumedCalls) != 0 {
		t.Fatal("must not resume a StopUser agent")
	}
}

func TestDispatchNewAgentCreateThenReuseAndFreshEachRun(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	clk := newFakeClock(now)
	h := newFakeHost()
	h.devices["workbox"] = MachineInfo{ID: "workbox", Name: "Work Box", Online: true}
	h.startSess = proto.Session{MachineID: "workbox", SessionID: "sess-created-1", Title: "Patrol Agent", Launcher: "claude", Agent: "claude", Cwd: "/repo/app", Status: proto.StatusDone}
	h.startLaunch = "claude"
	d := New(Dependencies{Host: h, Clock: clk})

	target := &assistantwire.AgentTarget{Mode: assistantwire.TargetModeNewAgent, MachineID: "workbox", Cwd: "/repo/app", Launcher: "claude"}
	task := TargetTask{ID: "rt_1", Label: "Hourly Check", Prompt: "Check status", Repeat: "interval", EveryText: "1 hour", Target: target}

	// First run creates new Agent and adopts session ID + spec fingerprint.
	sess1, err := d.Dispatch(context.Background(), task, RunRecord{ID: "run-1", RefID: "rt_1"}, now, now, time.UTC, false)
	if err != nil {
		t.Fatalf("first new_agent dispatch: %v", err)
	}
	if sess1.SessionID != "sess-created-1" || len(h.startedReqs) != 1 || len(h.adopted) != 1 {
		t.Fatalf("expected 1 start & 1 adopt, got starts=%d adopts=%d", len(h.startedReqs), len(h.adopted))
	}

	// Second run reuses the adopted session without starting another Agent.
	task.RunMachineID = "workbox"
	task.RunSessionID = h.adopted[0].sid
	task.RunAgentSpec = h.adopted[0].spec
	sess2, err := d.Dispatch(context.Background(), task, RunRecord{ID: "run-2", RefID: "rt_1"}, now.Add(time.Hour), now.Add(time.Hour), time.UTC, false)
	if err != nil {
		t.Fatalf("second new_agent dispatch (reuse): %v", err)
	}
	if sess2.SessionID != "sess-created-1" || len(h.startedReqs) != 1 || len(h.sentParams) != 1 {
		t.Fatalf("expected reuse send without new start: starts=%d sends=%d", len(h.startedReqs), len(h.sentParams))
	}

	// Third run with fresh_each_run=true launches a fresh Agent.
	h.startSess = proto.Session{MachineID: "workbox", SessionID: "sess-created-2", Title: "Fresh Agent", Launcher: "claude", Cwd: "/repo/app", Status: proto.StatusDone}
	task.FreshEachRun = true
	sess3, err := d.Dispatch(context.Background(), task, RunRecord{ID: "run-3", RefID: "rt_1"}, now.Add(2*time.Hour), now.Add(2*time.Hour), time.UTC, false)
	if err != nil {
		t.Fatalf("fresh_each_run dispatch: %v", err)
	}
	if sess3.SessionID != "sess-created-2" || len(h.startedReqs) != 2 {
		t.Fatalf("expected fresh start, got sid=%s starts=%d", sess3.SessionID, len(h.startedReqs))
	}
}

func TestPushAskedSubstantiveAndReportDedupe(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 29, 11, 0, 0, 0, time.UTC)
	clk := newFakeClock(now)

	// 1. Substantive reply on push:"asked" pushes immediately.
	h1 := newFakeHost()
	h1.devices["workbox"] = MachineInfo{ID: "workbox", Name: "Work Box", Online: true}
	h1.sessions["workbox/s1"] = proto.Session{MachineID: "workbox", SessionID: "s1", Title: "DM Bot", Status: proto.StatusDone}
	h1.turnItems["workbox/s1"] = []proto.Item{
		{Role: "user", Kind: proto.KindText, ClientMsgID: "sched_r1", Text: "⏰ Patrol"},
		{Role: "assistant", Kind: proto.KindText, Text: "Replied to 2 new DMs on X."},
	}
	d1 := New(Dependencies{Host: h1, Clock: clk})
	task := TargetTask{
		ID: "fu_x", Label: "DM Patrol", Prompt: "Check DMs", Repeat: "interval", EveryText: "30 minutes", PushAsked: true,
		Target: &assistantwire.AgentTarget{Mode: assistantwire.TargetModeReuseAgent, MachineID: "workbox", SessionID: "s1"},
	}
	if _, err := d1.Dispatch(context.Background(), task, RunRecord{ID: "r1", RefID: "fu_x"}, now, now, time.UTC, false); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	d1.Finish(t.Context(), "r1", true)
	if !strings.Contains(h1.pushes[0].Summary, "Replied to 2 new DMs") || !h1.pushes[0].PushAsked || h1.pushes[0].FromReport {
		t.Fatalf("unexpected substantive push: %+v", h1.pushes[0])
	}

	// 2. report_to_supervisor mid-turn pushes once and suppresses duplicate push on turn end.
	h2 := newFakeHost()
	h2.devices["workbox"] = MachineInfo{ID: "workbox", Name: "Work Box", Online: true}
	h2.sessions["workbox/s2"] = proto.Session{MachineID: "workbox", SessionID: "s2", Title: "DM Bot", Status: proto.StatusDone}
	h2.turnItems["workbox/s2"] = []proto.Item{
		{Role: "user", Kind: proto.KindText, ClientMsgID: "sched_r2", Text: "⏰ Patrol"},
		{Role: "assistant", Kind: proto.KindText, Text: "Done reporting 3 DMs."},
	}
	d2 := New(Dependencies{Host: h2, Clock: clk})
	task2 := task
	task2.Target = &assistantwire.AgentTarget{Mode: assistantwire.TargetModeReuseAgent, MachineID: "workbox", SessionID: "s2"}
	if _, err := d2.Dispatch(context.Background(), task2, RunRecord{ID: "r2", RefID: "fu_x"}, now, now, time.UTC, false); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	handled, reply, err := d2.HandleReport(context.Background(), "workbox", "s2", "done", "Replied to 3 new DMs", []string{"link://dm-1"})
	if err != nil || !handled || !strings.Contains(reply, "notified") {
		t.Fatalf("HandleReport = (%v, %q, %v)", handled, reply, err)
	}
	d2.Finish(t.Context(), "r2", true)
	if len(h2.pushes) != 1 || !h2.pushes[0].FromReport || len(h2.reported) != 1 || h2.reported[0] != "r2" {
		t.Fatalf("expected exactly 1 push from HandleReport without turn-end duplicate, got %+v (reported %v)", h2.pushes, h2.reported)
	}

	// 3. A restarted manager tracks the run again from its record: one that had reported stays quiet at its end, one
	// that had not is pushed.
	for _, tc := range []struct {
		reported bool
		pushes   int
	}{{true, 0}, {false, 1}} {
		h3 := newFakeHost()
		h3.devices["workbox"], h3.sessions["workbox/s2"], h3.turnItems["workbox/s2"] = h2.devices["workbox"], h2.sessions["workbox/s2"], h2.turnItems["workbox/s2"]
		d3 := New(Dependencies{Host: h3, Clock: clk})
		d3.Track(task2, RunRecord{ID: "r2", RefID: "fu_x", MachineID: "workbox", SessionID: "s2", Reported: tc.reported})
		if !d3.OwnsFinishedTurn("workbox", "s2", now) {
			t.Fatal("the resumed run does not own its turn")
		}
		d3.Finish(t.Context(), "r2", true)
		if len(h3.pushes) != tc.pushes {
			t.Fatalf("reported before the restart %v: pushed %+v", tc.reported, h3.pushes)
		}
	}
}

func TestAScheduledRunsQuestionOrBlockerGoesToMainNotTheOwner(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 29, 11, 0, 0, 0, time.UTC)
	for _, kind := range []string{"question", "blocked"} {
		h := newFakeHost()
		h.devices["workbox"] = MachineInfo{ID: "workbox", Name: "Work Box", Online: true}
		h.sessions["workbox/s1"] = proto.Session{MachineID: "workbox", SessionID: "s1", Title: "DM Bot", Status: proto.StatusDone}
		h.turnItems["workbox/s1"] = []proto.Item{
			{Role: "user", Kind: proto.KindText, ClientMsgID: "sched_r1", Text: "⏰ Patrol"},
			{Role: "assistant", Kind: proto.KindText, Text: "Two DMs are left."},
		}
		d := New(Dependencies{Host: h, Clock: newFakeClock(now)})
		task := TargetTask{ID: "fu_x", Label: "DM Patrol", Prompt: "Check DMs", Repeat: "interval", PushAsked: true,
			Target: &assistantwire.AgentTarget{Mode: assistantwire.TargetModeReuseAgent, MachineID: "workbox", SessionID: "s1"}}
		if _, err := d.Dispatch(context.Background(), task, RunRecord{ID: "r1", RefID: "fu_x"}, now, now, time.UTC, false); err != nil {
			t.Fatalf("dispatch: %v", err)
		}
		handled, reply, err := d.HandleReport(context.Background(), "workbox", "s1", kind, " The login expired \n", []string{"link://dm-1", "exit 1 of the probe"})
		if err != nil || !handled || !strings.Contains(reply, "main conversation") {
			t.Fatalf("%s: HandleReport = (%v, %q, %v)", kind, handled, reply, err)
		}
		if len(h.asked) != 1 || h.asked[0].runID != "r1" || h.asked[0].label != "DM Patrol" || h.asked[0].kind != kind ||
			h.asked[0].report != "The login expired\nlink://dm-1\nexit 1 of the probe" {
			t.Fatalf("%s: Main was asked %+v", kind, h.asked)
		}
		if len(h.pushes) != 0 || len(h.reported) != 0 {
			t.Fatalf("%s: the owner was told: pushes %+v, reported %v", kind, h.pushes, h.reported)
		}
		d.Finish(t.Context(), "r1", true)
		if len(h.pushes) != 1 || h.pushes[0].FromReport || h.pushes[0].Summary != "Two DMs are left." {
			t.Fatalf("%s: the final reply: %+v", kind, h.pushes)
		}
	}
}

func TestAScheduledRunsBlockerThatMainCannotTakeTellsTheOwnerOnce(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 29, 11, 0, 0, 0, time.UTC)
	h := newFakeHost()
	h.noMain = true
	h.sessions["workbox/s1"] = proto.Session{MachineID: "workbox", SessionID: "s1", Status: proto.StatusDone}
	h.devices["workbox"] = MachineInfo{ID: "workbox", Name: "Work Box", Online: true}
	d := New(Dependencies{Host: h, Clock: newFakeClock(now)})
	task := TargetTask{ID: "fu_x", Label: "DM Patrol", Prompt: "Check DMs", Repeat: "interval",
		Target: &assistantwire.AgentTarget{Mode: assistantwire.TargetModeReuseAgent, MachineID: "workbox", SessionID: "s1"}}
	if _, err := d.Dispatch(context.Background(), task, RunRecord{ID: "r1", RefID: "fu_x"}, now, now, time.UTC, false); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	handled, reply, err := d.HandleReport(context.Background(), "workbox", "s1", "blocked", "The login expired", nil)
	if err != nil || !handled || !strings.Contains(reply, "the owner has been notified") {
		t.Fatalf("HandleReport = (%v, %q, %v)", handled, reply, err)
	}
	d.Finish(t.Context(), "r1", true)
	if len(h.pushes) != 1 || !h.pushes[0].FromReport || len(h.reported) != 1 {
		t.Fatalf("pushes %+v, reported %v", h.pushes, h.reported)
	}
}

func TestExtractTurnReplyDropsPreToolProgressChatter(t *testing.T) {
	t.Parallel()
	// 1. Pre-tool progress text followed by tool call and no post-tool reply -> empty + toolOnly.
	itemsToolOnly := []proto.Item{
		{Role: "user", Kind: proto.KindText, ClientMsgID: "sched_p1", Text: "⏰ Patrol"},
		{Role: "assistant", Kind: proto.KindText, Text: "Running a status check."},
		{Role: "assistant", Kind: proto.KindToolUse, ToolName: "run_command"},
	}
	reply, found, toolOnly := ExtractTurnReply(itemsToolOnly, "sched_p1", "p1")
	if !found || !toolOnly || reply != "" {
		t.Fatalf("pre-tool + toolOnly = (%q, found=%v, toolOnly=%v), want (\"\", true, true)", reply, found, toolOnly)
	}

	// 2. Pre-tool progress text followed by a tool call and final reply -> final reply only.
	itemsAlert := append(itemsToolOnly, proto.Item{Role: "assistant", Kind: proto.KindText, Text: "Found 2 open items."})
	reply, found, toolOnly = ExtractTurnReply(itemsAlert, "sched_p1", "p1")
	if !found || toolOnly || reply != "Found 2 open items." {
		t.Fatalf("pre-tool + final reply = (%q, found=%v, toolOnly=%v), want final reply without preamble", reply, found, toolOnly)
	}
}

func TestWatchRunPushAskedNeverLeaksPreToolChatterOrStaleLastText(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 29, 16, 56, 0, 0, time.UTC)
	clk := newFakeClock(now)

	h := newFakeHost()
	h.devices["workstation"] = MachineInfo{ID: "workstation", Name: "Workstation", Online: true}
	h.sessions["workstation/status-check"] = proto.Session{
		MachineID: "workstation", SessionID: "status-check", Title: "Status helper", Status: proto.StatusDone,
		LastText: "Running a status check.",
	}
	// Simulate fallback (client_msg_id stripped by runtime) with pre-tool narration + tool call and no final text.
	h.turnItems["workstation/status-check"] = []proto.Item{
		{Role: "user", Kind: proto.KindText, Text: "⏰ Check status"},
		{Role: "assistant", Kind: proto.KindText, Text: "Running a status check."},
		{Role: "assistant", Kind: proto.KindToolUse, ToolName: "run_command"},
	}
	d := New(Dependencies{Host: h, Clock: clk})
	task := TargetTask{
		ID: "fu_status", Label: "Status check", Prompt: "Check status", Repeat: "interval", EveryText: "30 minutes", PushAsked: true,
		Target: &assistantwire.AgentTarget{Mode: assistantwire.TargetModeReuseAgent, MachineID: "workstation", SessionID: "status-check"},
	}
	if _, err := d.Dispatch(context.Background(), task, RunRecord{ID: "r_status", RefID: "fu_status"}, now, now, time.UTC, false); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	d.Finish(t.Context(), "r_status", true)
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.pushes) != 0 {
		t.Fatalf("expected 0 pushes for pre-tool narration + tool-only check, got %+v", h.pushes)
	}
}

func TestDescribeTargetIncludesNewAgentExecutionOptions(t *testing.T) {
	t.Parallel()
	plain := &assistantwire.AgentTarget{
		Mode:      assistantwire.TargetModeNewAgent,
		MachineID: "workbox",
		Cwd:       "/repo/app",
		IfBusy:    assistantwire.AgentBusySkip,
	}
	if got, want := DescribeTarget(plain, "", "", false, "", ""), "new Agent on workbox /repo/app (creates on first run, then reuses), if_busy skip"; got != want {
		t.Fatalf("plain new_agent: got %q, want %q", got, want)
	}

	configured := &assistantwire.AgentTarget{
		Mode:      assistantwire.TargetModeNewAgent,
		MachineID: "workbox",
		Cwd:       "/repo/app",
		Launcher:  "codex",
		Model:     "model-a",
		Effort:    "high",
		Tier:      "standard",
		IfBusy:    assistantwire.AgentBusyQueue,
	}
	got := DescribeTarget(configured, "", "", true, "", "")
	for _, want := range []string{"new Agent each run on workbox /repo/app", "launcher codex", "model model-a", "effort high", "tier standard", "if_busy queue"} {
		if !strings.Contains(got, want) {
			t.Fatalf("configured new_agent description %q missing %q", got, want)
		}
	}
}
