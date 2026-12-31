package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// newQuietService is newTaskService with the main conversation conv1 (idle, on machine server), a short notice
// delay and supervision messages (supervise_digest.go) that come at once and often.
func newQuietService(t testing.TB) (*Service, *fakeHub) {
	t.Helper()
	return newQuietServiceOn(t, nil)
}

// newQuietServiceOn is newQuietService with st as its database (nil: none).
func newQuietServiceOn(t testing.TB, st Store) (*Service, *fakeHub) {
	t.Helper()
	old := quietNoticeDelay
	quietNoticeDelay = 30 * time.Millisecond
	t.Cleanup(func() { quietNoticeDelay = old })
	s, f := newTaskServiceOn(t, st)
	s.supervise.digestMu.Lock()
	s.agentReach = agentReachPolicy{2, time.Millisecond, 200 * time.Millisecond}
	s.supervise.digestMu.Unlock()
	shortSupervise(t, s)
	f.mu.Lock() // a store's to-dos have the service reading the hub already
	f.hello.Assistant.MachineID = "server"
	f.known["conv1"] = true
	f.mu.Unlock()
	// Listed before the settings name it: what the store has waiting for the main conversation goes out as soon as they
	// do, and for one its computer does not list it would wait for a list the hub never announces here.
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle})
	setSettings(t, s, func(v *Settings) { v.Main = "conv1" })
	return s, f
}

// sessionsListCalls counts the sessions.list calls one machine got.
func (f *fakeHub) sessionsListCalls(machine string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c.Device == machine && c.Method == DeviceSessionsList {
			n++
		}
	}
	return n
}

// notices are the texts sent into the main conversation.
func (f *fakeHub) notices() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, a := range f.sends {
		if a["session_id"] == "conv1" {
			text, _ := a["text"].(string)
			out = append(out, text)
		}
	}
	return out
}

// agentTurn sets the task agent s1 on box and tells the assistant its turn ended (or started).
func agentTurn(s *Service, f *fakeHub, status, text string, pending int) {
	ctx := context.Background()
	st := proto.StateUnread
	if pending > 0 {
		st = proto.StateNeedsYou
	}
	if status == proto.StatusWorking {
		st = proto.StateWorking
	}
	f.setSessions("box", proto.Session{SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: status, State: st,
		LastText: text, PendingInteractions: pending, UpdatedAt: time.Now()})
	if status == proto.StatusWorking {
		s.taskWorking(ctx, "box", "s1")
	} else {
		s.taskTurnEnded(ctx, "box", "s1")
	}
}

// taskWorking starts a new worker turn in tests that drive the task directly.
func (s *Service) taskWorking(ctx context.Context, machine, session string) {
	s.taskWorkingObserved(ctx, machine, session, time.Now(), true)
}

type failingSupervisionStore struct {
	*managerstore.Store
	onWrite func()
}

func (f failingSupervisionStore) PutTodoSupervision(context.Context, managerstore.TodoSupervisionRow) error {
	if f.onWrite != nil {
		f.onWrite()
	}
	return errors.New("injected supervision write failure")
}

// The caller may disconnect exactly when the ledger write fails. The prepared card still has to close on real
// Postgres; suppressing session.start alone would otherwise leave an open, unexplained card.
func TestTaskPlanSupervisionFailureSurvivesCallerCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	st := failingSupervisionStore{Store: todoTestDB(t), onWrite: cancel}
	s, f := newQuietServiceOn(t, st)
	raw, _ := json.Marshal(briefTask(nil))
	res, err := s.runTool(ctx, "server", "conv1", "task_plan", raw)
	if err != nil {
		t.Fatalf("cancelled task_plan returned a tool error instead of the task's dispatch failure: %v", err)
	}
	if !strings.Contains(res, "dispatch failed") || strings.Contains(res, "written=false") || !strings.Contains(res, "todo_get") || strings.Contains(res, "context snapshot") {
		t.Fatalf("cancelled task_plan did not report the ledger failure: %q", res)
	}
	waitFor(t, "the cancelled task start reservation to settle", func() bool { return s.taskStarting.Load() == 0 })
	if len(f.starts) != 0 {
		t.Fatalf("session.start ran after caller cancellation and a supervision failure: %+v", f.starts)
	}
	todos := s.todosOf(context.Background(), "*")
	if len(todos) != 1 || !todos[0].FailedStart() || !strings.Contains(todos[0].StartError, "injected supervision write failure") ||
		len(todos[0].Agents) != 0 {
		t.Fatalf("caller cancellation lost the failed prepared card: %+v", todos)
	}
}

// A task the main conversation opens is quiet and supervised: when it is done, the main conversation gets one supervision
// message with what its agent said, as is (not wrapped like a message from another conversation), and the task waits
// for review (not closed); the receipt is there as always.
func TestQuietTaskTellsTheMainConversation(t *testing.T) {
	s, f := newQuietService(t)
	f.judge = `{"verdict":"done","reason":"修好了"}`
	todo := startedTask(t, s, f)
	if !todo.Quiet || todo.Supervision == nil || todo.Supervision.Supervisor != "conv1" {
		t.Fatalf("a task from the main conversation is not quiet and supervised: %+v", todo)
	}
	agentTurn(s, f, proto.StatusWorking, "", 0)
	agentTurn(s, f, proto.StatusDone, "修好了，提了 https://github.com/o/r/pull/901", 0)
	waitFor(t, "the notice", func() bool { return len(f.notices()) == 1 })
	n := f.notices()[0]
	for _, want := range []string{"📋 Supervision", "Task “修登录崩溃” (" + todo.ID + ", signal=worker_stopped, link /todos/" + todo.ID + "): the worker ended its turn", "修好了，提了 https://github.com/o/r/pull/901", "not a message from the user"} {
		if !strings.Contains(n, want) {
			t.Errorf("notice lacks %q:\n%s", want, n)
		}
	}
	if strings.Contains(n, "From the conversation") {
		t.Errorf("the notice went in as a relay:\n%s", n)
	}
	if !strings.Contains(feedKinds(s, "conv1"), "receipt") {
		t.Error("no receipt")
	}
	if now := todoNow(s, todo.ID); now.DoneAt != nil || now.Supervision.State != reviewPending {
		t.Fatalf("todo = %+v, %+v", now, now.Supervision)
	}
	time.Sleep(3 * quietNoticeDelay)
	if got := len(f.notices()); got != 1 {
		t.Fatalf("%d notices", got)
	}
}

// Tasks from another conversation are not quiet: the hub pushes as always and main supervises them (#5732). With the
// setting off a task from the main conversation is not quiet (the hub pushes) but is still supervised.
func TestNotQuietTasksAreNotTold(t *testing.T) {
	for _, c := range []struct {
		name       string
		set        func(*Settings)
		supervisor string
		told       bool
	}{
		{"side conversation", func(v *Settings) { v.Main = "conv-main" }, "conv-main", true},
		{"setting off", func(v *Settings) { v.MainTasksQuiet = new(false) }, "conv1", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, f := newQuietService(t)
			f.judge = `{"verdict":"done","reason":"好了"}`
			setSettings(t, s, c.set)
			if c.supervisor != "conv1" {
				f.known[c.supervisor] = true
				f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle},
					proto.Session{SessionID: c.supervisor, MachineID: "server", Assistant: true, Status: proto.StatusIdle})
			}
			if todo := startedTask(t, s, f); todo.Quiet || todo.Supervision == nil || todo.Supervision.Supervisor != c.supervisor {
				t.Fatalf("todo = %+v (supervision %+v)", todo, todo.Supervision)
			}
			agentTurn(s, f, proto.StatusWorking, "", 0)
			agentTurn(s, f, proto.StatusDone, "好了", 0)
			waitFor(t, "the supervision message", func() bool { return len(f.noticesTo(c.supervisor)) > 0 })
			if told := len(f.noticesTo(c.supervisor)) > 0; told != c.told {
				t.Fatalf("told = %v: %q", told, f.noticesTo(c.supervisor))
			}
			if c.name == "side conversation" {
				for _, n := range f.noticesTo(c.supervisor) {
					if !strings.Contains(n, "📋 Supervision") {
						t.Fatalf("a side conversation's message is not its supervision message:\n%s", n)
					}
				}
			}
		})
	}
}

// A task whose agent does not start is told too.
func TestQuietTaskFailedStart(t *testing.T) {
	s, f := newQuietService(t)
	s.taskRetry = 50 * time.Millisecond // the start fails again on the retry; the notice comes after it
	f.failStart = errLauncherGone
	if _, err := s.toolTaskPlan(context.Background(), "conv1", planArgs()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the notice", func() bool { return len(f.notices()) == 1 })
	if n := f.notices()[0]; !strings.Contains(n, "start_failed") || !strings.Contains(n, "no such launcher") {
		t.Fatalf("notice:\n%s", n)
	}
}

var errLauncherGone = errors.New("session.start: no such launcher")

func TestGoldenTaskNotice(t *testing.T) {
	for _, c := range []struct {
		name      string
		n         quietNotice
		retryWith string
	}{
		{"done", quietNotice{todo: Todo{Title: "修登录崩溃"}, machine: "box", state: "done", text: "修好了，PR：https://github.com/o/r/pull/1"}, ""},
		{"needs", quietNotice{todo: Todo{Title: "修登录崩溃"}, machine: "box", state: "needs", ask: "- 用哪个分支？（选项：main / dev）"}, ""},
		{"interrupted_after_needs", quietNotice{todo: Todo{Title: "整理材料"}, state: "interrupted", earlier: []string{"等过用户"}, text: "API Error: 529 overloaded"}, ""},
		{"failed", quietNotice{todo: Todo{Title: "整理材料"}, machine: "box", state: "failed", text: "box 现在离线"}, ""},
		// its launcher could not start there (#10365): the card's other launcher is named
		{"failed_retry_with", quietNotice{todo: Todo{Title: "整理材料"}, machine: "box", state: "failed", text: "box 上新开的终端运行不了「work」"}, "claude"},
	} {
		golden(t, "task_notice."+c.name, renderNotice(&c.n, false, c.retryWith))
	}
}

// A reporting conversation keeps its task notices without gaining a supervision ledger (#12152).
func TestReportingConversationIsToldItsTasks(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	f.known["lark1"] = true
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle},
		proto.Session{SessionID: "lark1", MachineID: "server", Assistant: true, Status: proto.StatusIdle})
	s.markReporter(ctx, "server", "lark1")
	if _, err := s.toolTaskPlan(ctx, "lark1", planArgs()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the link", func() bool { return len(onlyTodo(s).Agents) == 1 })
	if todo := onlyTodo(s); !todo.Quiet || todo.Origin != "lark1" || todo.Supervision != nil {
		t.Fatalf("todo = %+v", todo)
	}
	agentTurn(s, f, proto.StatusWorking, "", 0)
	agentTurn(s, f, proto.StatusDone, "MR 提好了：https://example.com/mr/7", 0)
	sentTo := func(id string) []string {
		f.mu.Lock()
		defer f.mu.Unlock()
		var out []string
		for _, a := range f.sends {
			if a["session_id"] == id {
				text, _ := a["text"].(string)
				out = append(out, text)
			}
		}
		return out
	}
	waitFor(t, "the notice", func() bool { return len(sentTo("lark1")) == 1 })
	n := sentTo("lark1")[0]
	if in := prompts.TranscriptInjection(proto.Item{Role: "user", Kind: proto.KindText, Text: n, ClientMsgID: "segment-once:relay-example"}); in == nil || in.Kind != proto.InjectedTaskNotice || in.TodoID != onlyTodo(s).ID {
		t.Fatalf("the reporting task's identity did not reach the transcript: %+v", in)
	}
	for _, want := range []string{"🔔 Task “修登录崩溃” finished (box)", "https://example.com/mr/7", "The task was handed out from this conversation", "opening instructions say"} {
		if !strings.Contains(n, want) {
			t.Errorf("notice lacks %q:\n%s", want, n)
		}
	}
	if strings.Contains(n, "main conversation") {
		t.Errorf("the notice talks of the main conversation:\n%s", n)
	}
	if got := f.notices(); len(got) != 0 {
		t.Fatalf("the reporting task moved its completion supervision to main: %q", got)
	}

}

// POST /api/v1/assistant/conversations with report_tasks marks the new conversation; without it, none is.
func TestStartWithReportTasks(t *testing.T) {
	s, _ := newQuietService(t)
	if w := serve(s, "POST", "/api/v1/assistant/conversations", `{"prompt":"/agent 看看","report_tasks":true}`); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if m, ok := s.reporterOf(context.Background(), "s1"); !ok || m != "server" {
		t.Fatalf("reporter = %q, %v", m, ok)
	}
	if w := serve(s, "POST", "/api/v1/assistant/conversations", `{"prompt":"随便聊聊"}`); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if _, ok := s.reporterOf(context.Background(), "s2"); ok {
		t.Fatal("a conversation started without report_tasks reports")
	}
}

func TestGoldenTaskNoticeReporting(t *testing.T) {
	golden(t, "task_notice.reporting_done", renderNotice(&quietNotice{todo: Todo{Title: "提 MR"}, machine: "box", state: "done", text: "MR：https://example.com/mr/7"}, true, ""))
	golden(t, "task_notice.reporting_needs", renderNotice(&quietNotice{todo: Todo{Title: "提 MR"}, machine: "box", state: "needs", ask: "- 合到哪个分支？"}, true, ""))
}

// A done notice that replaced the task's earlier needs notice in the queue is no stale question: answering the
// card after the agent finished must not take that done receipt with it.
func TestQueuedDoneNoticeSurvivesAnsweredCard(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	f.known["lark1"] = true
	idle1 := proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle}
	busy1 := proto.Session{SessionID: "lark1", MachineID: "server", Assistant: true, Status: proto.StatusWorking}
	f.setSessions("server", idle1, busy1)
	s.markReporter(ctx, "server", "lark1")
	if _, err := s.toolTaskPlan(ctx, "lark1", planArgs()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the link", func() bool { return len(onlyTodo(s).Agents) == 1 })
	ix := proto.Interaction{ID: "ix1", MachineID: "box", SessionID: "s1", Kind: proto.IxQuestion,
		Questions: []proto.Question{{Question: "用哪个分支？"}}}
	agentTurn(s, f, proto.StatusBlocked, "", 1)
	s.InteractionRaised(ctx, InteractionRaised{Interaction: ix})
	waitFor(t, "the needs notice to queue", func() bool { return s.queuedFor("lark1") == 1 })
	agentTurn(s, f, proto.StatusDone, "做完了", 0)
	waitFor(t, "the done notice to take its place", func() bool {
		s.relays.mu.Lock()
		defer s.relays.mu.Unlock()
		q := s.relays.st.Queue["lark1"]
		return len(q) == 1 && q[0].State == "done"
	})
	s.InteractionResolved(ctx, InteractionResolved{Interaction: ix,
		Resolution: proto.Resolution{Answers: map[string]string{"用哪个分支？": "main"}}, Status: "resolved"})
	if q := s.queuedFor("lark1"); q != 1 {
		t.Fatalf("the done notice was dropped as a stale question: %d queued", q)
	}
	idleLark := busy1
	idleLark.Status = proto.StatusIdle
	f.setSessions("server", idle1, idleLark)
	s.drainRelays("server", []proto.Session{idleLark})
	waitFor(t, "the done notice to go out", func() bool { return f.sentTo("lark1") == 1 && s.queuedFor("lark1") == 0 })
	if q := s.queuedFor("lark1"); q != 0 {
		t.Fatalf("%d notice(s) still queued", q)
	}
}

// A needs recheck keeps "the node says the card is gone" apart from "the node could not be asked": a node that
// stayed unreachable is an unknown (notice kept, taskWaits true), retried within the hard cap; a machine the hub
// no longer knows is a definite "not waiting"; each distinct machine is asked once.
func TestTaskNeedsRecheckReachability(t *testing.T) {
	ctx := context.Background()
	// Not registered with the service, so no background loop asks box.
	waitingTodo := Todo{ID: "needs", Agents: []TodoAgent{{MachineID: "box", SessionID: "s1"}}}

	t.Run("unreachable is unknown, retried and bounded", func(t *testing.T) {
		s, f := newQuietService(t)
		f.sessionsFail["box"] = 100
		before, start := f.sessionsListCalls("box"), time.Now()
		waits, known := s.taskNeedsRecheck(ctx, waitingTodo)
		calls, elapsed := f.sessionsListCalls("box")-before, time.Since(start)
		if waits || known || calls != s.agentReach.attempts || elapsed >= s.agentReach.max {
			t.Fatalf("waits=%v known=%v calls=%d elapsed=%s", waits, known, calls, elapsed)
		}
		if !s.taskWaits(ctx, waitingTodo) {
			t.Fatal("taskWaits read an unreachable node as answered")
		}
	})

	t.Run("the node recovers within the retries", func(t *testing.T) {
		s, f := newQuietService(t)
		f.sessionsFail["box"] = s.agentReach.attempts - 1 // every try but the last fails
		f.setSessions("box", proto.Session{SessionID: "s1", MachineID: "box",
			Status: proto.StatusWorking, State: proto.StateWorking})
		before := f.sessionsListCalls("box")
		if waits, known := s.taskNeedsRecheck(ctx, waitingTodo); waits || !known {
			t.Fatalf("waits=%v known=%v, want false/true (answered)", waits, known)
		}
		if n := f.sessionsListCalls("box") - before; n != s.agentReach.attempts {
			t.Fatalf("%d list calls, want %d", n, s.agentReach.attempts)
		}
	})

	t.Run("a machine the hub no longer knows is definite not-waiting", func(t *testing.T) {
		s, f := newQuietService(t)
		f.mu.Lock()
		delete(f.sessions, "box") // the hub answers ErrNoDevice: it no longer knows this machine
		f.mu.Unlock()
		if waits, known := s.taskNeedsRecheck(ctx, waitingTodo); waits || !known || s.taskWaits(ctx, waitingTodo) {
			t.Fatalf("waits=%v known=%v taskWaits=true, want false/true/false", waits, known)
		}
	})

	t.Run("two agents on one machine are one list call", func(t *testing.T) {
		s, f := newQuietService(t)
		f.setSessions("box",
			proto.Session{SessionID: "s1", MachineID: "box"},
			proto.Session{SessionID: "s2", MachineID: "box"})
		todo := Todo{ID: "two-agents", Agents: []TodoAgent{
			{MachineID: "box", SessionID: "s1"}, {MachineID: "box", SessionID: "s2"}}}
		before := f.sessionsListCalls("box")
		agents, reached := s.taskAgentsReached(ctx, todo)
		if !reached || len(agents) != 2 || f.sessionsListCalls("box")-before != 1 {
			t.Fatalf("reached=%v agents=%d calls=%d, want true/2/1", reached, len(agents), f.sessionsListCalls("box")-before)
		}
	})
}

// A reporting conversation cannot accept its own main-supervised task. Main reviews it; the reporting origin keeps its
// notices without gaining review permission (#5732).
func TestReportingConversationTaskReviewStaysWithMain(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	f.known["lark1"] = true
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle},
		proto.Session{SessionID: "lark1", MachineID: "server", Assistant: true, Status: proto.StatusIdle})
	s.markReporter(ctx, "server", "lark1")
	secretary(f)
	if _, err := giveTask(t, s, "lark1", "sec00001", "Investigate CI", map[string]any{"title": "Investigate CI", "done_when": []string{"Done"}}); err != nil {
		t.Fatal(err)
	}
	todo := onlyTodo(s)
	review := func(verb string) error {
		args := map[string]map[string]any{"rework": reworkArgs("重复了"), "close": closeTaskArgs("unwanted", "重复了")}[verb]
		args["todo_id"] = todo.ID // a complete decision (#3804) too: what refuses it here is that nothing supervises the task
		raw, _ := json.Marshal(args)
		_, err := s.runTool(ctx, "server", "lark1", "task_review", raw)
		return err
	}
	for _, v := range []string{"rework", "close"} {
		if err := review(v); err == nil || !strings.Contains(err.Error(), "not handed out") {
			t.Fatalf("%s from the reporting origin: %v", v, err)
		}
	}
	raw, _ := json.Marshal(withTodo(todo.ID, closeTaskArgs("unwanted", "重复了")))
	if _, err := s.runTool(ctx, "server", "conv1", "task_review", raw); err != nil {
		t.Fatal(err)
	}
	now := todoNow(s, todo.ID)
	if now.DoneAt == nil || now.DoneBy != managerstore.DoneByCancelled || now.Supervision == nil || now.Supervision.Supervisor != "conv1" {
		t.Fatalf("after cancelled: %+v, supervision %+v", now, now.Supervision)
	}
}

// A quiet task's notice for a busy main conversation whose relay queue can't be read is kept and tried again, not
// dropped: it goes out once the queue reads again.
func TestQuietNoticeKeptWhenRelayUnreadable(t *testing.T) {
	st := &memStore{}
	st.failKey(relayKey, errors.New("database hiccup"))
	s, f := newQuietServiceOn(t, st)
	busy := proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusWorking}
	f.setSessions("server", busy)
	todo := Todo{ID: "t1", Title: "甲", Origin: "conv1", Quiet: true}
	b := &s.quiet
	b.mu.Lock()
	b.pending = map[string]*quietNotice{todo.ID: {todo: todo, machine: "box", state: "done", text: "修好了"}}
	b.mu.Unlock()

	s.sendQuietNotice(todo.ID)
	// It is tried again while the queue stays unreadable: between tries the notice waits.
	waitFor(t, "the notice kept", func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return b.pending[todo.ID] != nil
	})
	if n := f.notices(); len(n) != 0 {
		t.Fatalf("sent into a busy conversation: %q", n)
	}

	st.failKey(relayKey, nil)
	waitFor(t, "the notice queued once the queue reads", func() bool { return s.queuedFor("conv1") == 1 })
	idle := busy
	idle.Status = proto.StatusIdle
	f.setSessions("server", idle)
	s.drainRelays("server", []proto.Session{idle})
	waitFor(t, "the notice and its relay receipt", func() bool {
		return len(f.notices()) == 1 && s.queuedFor("conv1") == 0
	})
	if n := f.notices()[0]; !strings.Contains(n, "Task “甲”") || !strings.Contains(n, "修好了") {
		t.Fatalf("notice:\n%s", n)
	}
	// Nothing is left to send it again: the notice no longer waits (a retry that fires finds nothing) and the queue
	// is empty.
	b.mu.Lock()
	left := b.pending[todo.ID]
	b.mu.Unlock()
	if left != nil || s.queuedFor("conv1") != 0 {
		t.Fatalf("after it went out: pending %+v, %d queued", left, s.queuedFor("conv1"))
	}
}

// A notice that could not be queued while a newer change of its task waits folds into it: the newer one goes out and
// says the earlier state.
func TestQuietNoticeUnqueuedFoldsIntoANewerOne(t *testing.T) {
	st := &memStore{}
	st.failKey(relayKey, errors.New("database hiccup"))
	s, _ := newQuietServiceOn(t, st)
	todo := Todo{ID: "t1", Title: "甲", Origin: "conv1", Quiet: true}
	newer := &quietNotice{todo: todo, state: "done"}
	b := &s.quiet
	b.mu.Lock()
	b.pending = map[string]*quietNotice{todo.ID: newer}
	b.mu.Unlock()
	lost := &quietNotice{todo: todo, state: "needs", ask: "用哪个分支？"}
	if s.queueNotice(todo.ID, lost, "conv1", relayMsg{From: todo.ID, Tool: noticeTool}) {
		t.Fatal("queued with the relay queue unreadable")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if n := b.pending[todo.ID]; n != newer || !slices.Equal(n.earlier, []string{noticeStates["needs"]}) {
		t.Fatalf("pending = %+v; want the newer one, saying it waited", n)
	}
}

// taskWaits: one of t's agents still waits for the user. A machine the recheck cannot reach is not an answer: it
// is taken as still waiting, so a needs notice is never dropped on a transient RPC failure.
func (s *Service) taskWaits(ctx context.Context, t Todo) bool {
	waits, known := s.taskNeedsRecheck(ctx, t)
	return waits || !known
}
