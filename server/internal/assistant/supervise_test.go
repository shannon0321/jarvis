package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/hookengine"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestSupervisionRunSummaryKeepsReviewsWithinTheirOwnTurn(t *testing.T) {
	for _, tc := range []struct {
		name, reviewer, want string
		afterEnd             bool
	}{
		{name: "after the observed end", reviewer: "conv1", want: "no_effect", afterEnd: true},
		{name: "after switching main conversations", reviewer: "conv2", want: "no_effect"},
		{name: "in the same turn", reviewer: "conv1", want: "scheduled_check"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			store := todoTestDB(t)
			s, f, todo := newSupervisedServiceOn(t, store)
			start := time.Now().UTC().Add(-time.Second)
			key := s.sessionKey("server", "conv1")
			delivered := s.supervise.runs.Offer(key, supervision.Targets{todo.ID: {"check_due"}})
			s.supervise.runs.Started(key, start)
			if tc.afterEnd {
				end := start.Add(500 * time.Microsecond)
				s.turnEndSeen("server", proto.Session{SessionID: "conv1", Status: proto.StatusDone}, end)
				drained := make(chan struct{})
				s.inOrder(func() { close(drained) })
				<-drained
				at := end.Add(100 * time.Microsecond)
				_, ok, err := s.writeSupervisionChange(ctx, todo.ID, at, nil, func(v *Supervision) bool {
					v.Reviews = append(v.Reviews, TaskReview{At: at, Reviewer: tc.reviewer, Verdict: reviewParked, Until: at.Add(time.Hour)})
					return true
				}, ledgerWrite{})
				if err != nil || !ok {
					t.Fatalf("write late review: %v, %v", ok, err)
				}
			} else {
				if tc.reviewer == "conv2" {
					f.known["conv2"] = true
					f.setSessions("server", proto.Session{SessionID: "conv2", Assistant: true, Status: proto.StatusIdle})
					setSettings(t, s, func(v *Settings) { v.Main = "conv2" })
				}
				wait := map[string]string{"in": "1h", "note": "Check rollout"}
				if _, err := runJSON(t, s, tc.reviewer, "task_review", withTodo(todo.ID, map[string]any{"wait": wait})); err != nil {
					t.Fatalf("record review: %v", err)
				}
				reviews := todoNow(s, todo.ID).Supervision.Reviews
				review := reviews[len(reviews)-1]
				if review.Reviewer != tc.reviewer || review.Verdict != reviewParked {
					t.Fatalf("review attribution: %+v", review)
				}
				s.supervise.runs.Ended(key, review.At.Add(time.Millisecond))
			}
			s.recordSupervisionRuns(ctx, delivered(true))

			rows, err := store.ListTodoSupervision(ctx)
			if err != nil || len(rows) != 1 {
				t.Fatalf("read saved run: %d rows, %v", len(rows), err)
			}
			var runs []supervision.Run
			if err := json.Unmarshal(rows[0].Runs, &runs); err != nil || len(runs) != 1 {
				t.Fatalf("saved runs: %+v, %v", runs, err)
			}
			if got := runs[0].Summary.Action; got != tc.want {
				t.Fatalf("recorded run action = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSupervisionRunSummaryExcludesOldSchedulesAndTransientProgress(t *testing.T) {
	for _, name := range []string{"earlier check", "in-memory progress"} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			store := todoTestDB(t)
			s, _, todo := newSupervisedServiceOn(t, store)
			start := time.Now().UTC()
			checkAt := start.Add(time.Hour)
			_, ok, err := s.writeSupervisionChange(ctx, todo.ID, start.Add(-time.Minute), nil, func(v *Supervision) bool {
				v.NextCheckAt = &checkAt
				if name == "earlier check" {
					v.CheckNote = "Check the prior rollout"
				}
				return true
			}, ledgerWrite{})
			if err != nil || !ok {
				t.Fatalf("set earlier check: %v, %v", ok, err)
			}
			_, ok, err = s.writeSupervisionChange(ctx, todo.ID, start.Add(time.Second), nil, func(v *Supervision) bool {
				v.ExpectMinutes++
				return true
			}, ledgerWrite{})
			if err != nil || !ok {
				t.Fatalf("update unrelated setting: %v, %v", ok, err)
			}
			if name == "in-memory progress" {
				s.noteProgress(ctx, todo.ID, TaskProgress{Text: "Worker made progress", At: start.Add(time.Second)})
			}
			s.recordSupervisionRuns(ctx, supervision.RunUpdate{
				Targets: supervision.Targets{todo.ID: {"spec_updated"}},
				Run:     supervision.Run{At: start, DurationMs: 2000}, Finished: true,
				EndedAt: start.Add(2 * time.Second), Source: "box/conv1",
			})
			rows, err := store.ListTodoSupervision(ctx)
			if err != nil || len(rows) != 1 {
				t.Fatalf("read saved run: %d rows, %v", len(rows), err)
			}
			var runs []supervision.Run
			if err := json.Unmarshal(rows[0].Runs, &runs); err != nil || len(runs) != 1 {
				t.Fatalf("saved runs: %+v, %v", runs, err)
			}
			if got := runs[0].Summary; got != (supervision.RunSummary{Action: "no_effect"}) {
				t.Fatalf("unrelated activity was attributed to the run: %+v", got)
			}
		})
	}
}

// shortSuperviseTimings are the supervision timings shortSupervise gives a test's Service.
var shortSuperviseTimings = superviseTimings{gather: 20 * time.Millisecond, every: 150 * time.Millisecond, urgent: 60 * time.Millisecond}

// shortSupervise makes s's supervision messages come at once and often, for a test. The timings are s's own, not the
// package's: a digest timer still running after the test ends reads only them, never another test's. The timer is
// stopped when the test ends.
func shortSupervise(t testing.TB, s *Service) {
	t.Helper()
	b := &s.supervise
	b.digestMu.Lock()
	b.dedupMu.Lock()
	b.mu.Lock()
	s.superviseTimes = shortSuperviseTimings
	b.mu.Unlock()
	b.dedupMu.Unlock()
	b.digestMu.Unlock()
	cleanupSuperviseTimer(t, s)
}

func cleanupSuperviseTimer(t testing.TB, s *Service) {
	t.Helper()
	t.Cleanup(func() {
		b := &s.supervise
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.Timer != nil {
			b.Timer.Stop()
			b.Timer, b.TimerAt = nil, time.Time{}
		}
	})
}

func digestWait(now time.Time, pending []superviseSignal, p superviseTimings) (time.Duration, bool) {
	return digestWaitWithBatch(now, pending, p, 0)
}

// Worker reviews can advance a routine digest. Only the recipient's own hold can defer routine news.
func TestDigestWait(t *testing.T) {
	now := time.Date(2026, 11, 5, 10, 0, 0, 0, time.UTC)
	review := superviseSignal{Kind: sigWorkerStopped, At: now}
	early := superviseSignal{Kind: sigWorkerStopped, EarlyReport: true, At: now}
	needs := superviseSignal{Kind: sigWorkerInput, Report: upReportQuestion, At: now}
	turnEnd := superviseSignal{Kind: sigWorkerStopped, Session: "s1", At: now}
	for _, c := range []struct {
		name    string
		pending []superviseSignal
		want    time.Duration
		ok      bool
	}{
		{"none", nil, 0, false},
		{"a worker's finished turn", []superviseSignal{review}, superviseGather, true},
		{"a bound worker's finished turn", []superviseSignal{turnEnd}, supervision.CompletionGather, true},
		{"a due check", []superviseSignal{{Kind: sigCheckDue, At: now}}, superviseGather, true},
		{"a worker review advances an older routine digest", []superviseSignal{{Kind: sigCheckDue, At: now.Add(-10 * time.Second)}, turnEnd}, supervision.CompletionGather, true},
		{"a fault", []superviseSignal{turnEnd, {Kind: sigWorkerFault, At: now}}, 0, true},
		{"a line sent above", []superviseSignal{turnEnd, {Kind: sigWorkerStopped, SupervisorUp: true, At: now}}, 0, true},
		{"a piece change", []superviseSignal{{Kind: sigAccepted, At: now}}, 0, true},
		{"an early done report", []superviseSignal{early}, superviseGather, true},
		{"a handoff's result", []superviseSignal{{Kind: sigWorkerStopped, Handoff: true, At: now}}, supervision.CompletionGather, true},
		{"gathered", []superviseSignal{{Kind: sigWorkerStopped, EarlyReport: true, At: now.Add(-time.Minute)}}, 0, true},
		{"a decision", []superviseSignal{needs}, 0, true},
		{"the soonest of them", []superviseSignal{early, needs}, 0, true},
		{"a question at once", []superviseSignal{turnEnd, needs}, 0, true},
		{"held for its own recipient", []superviseSignal{{Kind: sigWorkerStopped, EarlyReport: true, At: now.Add(-time.Minute),
			BatchUntil: now.Add(5 * time.Minute)}}, 5 * time.Minute, true},
	} {
		got, ok := digestWait(now, c.pending, (&Service{}).superviseTimings())
		if got != c.want || ok != c.ok {
			t.Errorf("%s: digestWait = %v, %v; want %v, %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

// A Service's own supervision timings take the place of the package's, each one it sets; the rest stay the package's.
// A completion report gathers what the Service set for gather until it sets its own, and never longer than gather.
func TestSuperviseTimingsOnService(t *testing.T) {
	want := superviseTimings{gather: superviseGather, every: superviseEvery, urgent: superviseUrgentEvery, hub: time.Minute,
		completion: supervision.CompletionGather}
	if got := (&Service{}).superviseTimings(); got != want {
		t.Fatalf("defaults = %+v; want %+v", got, want)
	}
	s := &Service{superviseTimes: superviseTimings{every: time.Second}}
	want.every = time.Second
	if got := s.superviseTimings(); got != want {
		t.Fatalf("with every set = %+v; want %+v", got, want)
	}
	held := (&Service{superviseTimes: superviseTimings{gather: time.Hour}}).superviseTimings()
	if held.completion != time.Hour {
		t.Fatalf("a Service holding its signals for an hour released completions after %v", held.completion)
	}
	if got := supervision.Gather(time.Millisecond, supervision.CompletionGather, true); got != time.Millisecond {
		t.Fatalf("a completion gathered %v, longer than the routine gather", got)
	}
	now := time.Date(2026, 11, 5, 10, 0, 0, 0, time.UTC)
	short := &Service{superviseTimes: shortSuperviseTimings}
	got, ok := digestWait(now, []superviseSignal{{Kind: sigWorkerInput, Report: upReportQuestion, At: now}}, short.superviseTimings())
	if !ok || got != 0 {
		t.Fatalf("digestWait with short timings = %v, %v; want immediate", got, ok)
	}
}

// What the agents' state alone says: waiting for an answer for 3 minutes (a quiet task's at once), working with
// nothing moving for max(20 minutes, 1.5× the expected time); nothing for a task waiting for review or the user, done,
// or not supervised. The key is the stretch of state: the same wait is the same key.

// newSupervisedService is newQuietService with a task handed out from the main conversation, its agent s1 on box
// at work, and the criteria given.
func newSupervisedService(t *testing.T) (*Service, *fakeHub, Todo) {
	t.Helper()
	return newSupervisedServiceOn(t, nil)
}

// newSupervisedServiceOn is newSupervisedService with st as its database (nil: none).
func newSupervisedServiceOn(t *testing.T, st Store) (*Service, *fakeHub, Todo) {
	t.Helper()
	return supervisedService(t, st, "")
}

// supervisedService is newSupervisedServiceOn with the task planned in a turn the owner's message said started, as
// the work they asked for ("": a turn the test does not say).
func supervisedService(t *testing.T, st Store, said string) (*Service, *fakeHub, Todo) {
	t.Helper()
	return supervisedServiceInTurn(t, st, said, nil)
}

// supervisedServiceInTurn is supervisedService with the task planned in the turn a message of Persona's started
// (source: a supervision round's, a routine's…), not the owner's own; nil: the owner's.
func supervisedServiceInTurn(t *testing.T, st Store, said string, source *proto.MessageSource) (*Service, *fakeHub, Todo) {
	t.Helper()
	s, f := newQuietServiceOn(t, st)
	f.judge = `{"verdict":"done","reason":"PR 已合并"}`
	if source != nil {
		s.turnCtx.Ended("conv1")
		givenPersonaTurn(s, "conv1", source, "run")
	}
	task := map[string]any{
		"title": "修登录崩溃", "prompt": "iPad 横屏时登录页崩溃，修好并补测试", "machine": "box", "cwd": "/code/app",
		"done_when": []string{"PR 合并到 master", "浅色 / 深色截图贴进 PR", "PR 合并到 master"},
	}
	if said != "" {
		givenOwnerTurn(s, "conv1", "m-asked", said, time.Now())
	}
	raw, _ := json.Marshal(map[string]any{"tasks": []map[string]any{task}})
	if _, err := s.toolTaskPlan(context.Background(), "conv1", raw); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the link", func() bool { return len(onlyTodo(s).Agents) == 1 })
	todo := onlyTodo(s)
	if v := todo.Supervision; v == nil || len(v.DoneWhen) != 2 || v.NextCheckAt == nil || v.Supervisor != "conv1" {
		t.Fatalf("supervision = %+v", todo.Supervision)
	}
	return s, f, todo
}

func sentToAgent(f *fakeHub) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, a := range f.agentSent {
		text, _ := a["text"].(string)
		out = append(out, text)
	}
	return out
}

// A similar title gives neither planning path permission to reuse a busy Agent.
func TestTaskPlanStartsFreshBesideSimilarWork(t *testing.T) {
	for _, path := range []string{"tool", "internal"} {
		t.Run(path, func(t *testing.T) {
			s, f := newQuietService(t)
			f.setSessions("box", proto.Session{SessionID: "busy", MachineID: "box", Cwd: "/code/app", Title: "修登录崩溃的问题",
				State: proto.StateWorking, Status: proto.StatusWorking})
			var err error
			if path == "tool" {
				_, err = s.toolTaskPlan(t.Context(), "conv1", planArgs())
			} else {
				_, err = s.planTasksIn(t.Context(), "conv1", PlanTask{Title: "修登录崩溃", Prompt: "修好", Machine: "box", Cwd: "/code/app"})
			}
			if err != nil {
				t.Fatal(err)
			}
			requestTestIdle(t, s)
			if n := todoCount(s); n != 1 {
				t.Fatalf("got %d tasks, want one", n)
			}
			agent, ok := workerAgent(onlyTodo(s))
			if !ok || !agent.Active() || agent.SessionID == "busy" || len(f.started()) != 1 || len(sentToAgent(f)) != 0 {
				t.Fatalf("worker = %+v, starts = %d, sends = %d", agent, len(f.started()), len(sentToAgent(f)))
			}
		})
	}
}

// When the main conversation changes, the new main conversation can review older supervised tasks (#4262).
func TestSupervisedTaskNewMainConversationCanReview(t *testing.T) {
	s, f, todo := newSupervisedService(t)
	ctx := context.Background()
	f.known["conv2"] = true
	f.setSessions("server",
		proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle},
		proto.Session{SessionID: "conv2", MachineID: "server", Assistant: true, Status: proto.StatusIdle},
		proto.Session{SessionID: "conv3", MachineID: "server", Assistant: true, Status: proto.StatusIdle})

	// Make the agent finish its work and wait for review.
	f.judge = `{"verdict":"done","reason":"PR 已合并"}`
	agentTurn(s, f, proto.StatusWorking, "", 0)
	agentTurn(s, f, proto.StatusDone, "修好了，提了 PR", 0)
	waitFor(t, "the review state", func() bool { return todoNow(s, todo.ID).Supervision.State == reviewPending })

	// Switch main conversation to conv2.
	setSettings(t, s, func(v *Settings) { v.Main = "conv2" })

	// conv3 is neither origin, nor supervisor, nor main -> refused.
	raw, _ := json.Marshal(acceptEveryCriterion(todoNow(s, todo.ID)))
	if _, err := s.runTool(ctx, "server", "conv3", "task_review", raw); err == nil {
		t.Fatal("conv3 should not be allowed to review")
	}

	// conv2 is the new main conversation -> succeeds!
	res, err := s.runTool(ctx, "server", "conv2", "task_review", raw)
	if err != nil {
		t.Fatalf("conv2 review failed: %v", err)
	}
	if !strings.Contains(res, "accepted and closed") {
		t.Fatalf("unexpected review result: %s", res)
	}
	done := todoNow(s, todo.ID)
	if done.DoneAt == nil || done.Supervision.State != reviewAccepted || done.Supervision.Supervisor != "conv2" {
		t.Fatalf("unexpected done todo: %+v, supervision: %+v", done, done.Supervision)
	}
}

// A session list has the first 200 characters of what an Agent said last. Main acts on all of it, so the message about
// the stop has all of it, with the words and the proof of each criterion: nothing Main would have to read first. When
// it cannot (a computer that does not answer, a reply over the room), the message names the read that has it all.
func TestMainIsToldAllThatAStoppedWorkerSaid(t *testing.T) {
	const row, end = "- 检查项通过，附日志与截图\n", "下一步：等发布窗口。"
	named := regexp.MustCompile(`\(a part(?:, /s/box/\w+\?at=reply)?, agent_read session_id=(\S+) brief=true full=true has all of it\):`)
	for name, c := range map[string]struct {
		rows      int
		offline   bool
		hook      string // what an extension adds to a stop
		laterTurn string // what the Agent said since, in a turn the list does not show yet
		whole     bool
	}{
		"in the room":     {rows: 150, whole: true},
		"over the room":   {rows: 500},
		"offline":         {rows: 150, offline: true},
		"offline, short":  {offline: true, whole: true},
		"with a hint":     {rows: 150, whole: true, hook: "Check the release calendar."},
		"in another turn": {rows: 150, whole: true, laterTurn: "The background build ended."},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			s, f, todo := newSupervisedServiceOn(t, todoTestDB(t))
			if c.hook != "" {
				home := t.TempDir()
				rule := `{"version":1,"hooks":[{"id":"hint","event":"TaskSignalRaised","match":{"signal_kinds":["worker_stopped"]},` +
					`"handler":{"type":"declarative","action":"inject_context","inject_context":[{"text":"` + c.hook + `"}]}}]}`
				if err := cmp.Or(os.Mkdir(filepath.Join(home, "hooks"), 0o700), os.WriteFile(filepath.Join(home, "hooks", "manager.json"), []byte(rule), 0o600)); err != nil {
					t.Fatal(err)
				}
				s.lifecycleHooks = hookengine.New(hookengine.Dependencies{Home: home, Logf: t.Logf})
			}
			items := []proto.Item{{ID: "ask", Seq: 1, Role: "user", Kind: proto.KindText, Text: "修好并补测试"},
				{ID: "reply", Seq: 2, Role: "assistant", Kind: proto.KindText, Text: "结论：崩溃已修复。\n\n" + strings.Repeat(row, c.rows) + "\n" + end},
				{ID: "notice", Seq: 3, Role: "system", Kind: proto.KindNotice, Text: "Turn took 4 minutes"}}
			if c.laterTurn != "" {
				items = append(items, proto.Item{ID: "later", Seq: 4, Role: "assistant", Kind: proto.KindText, Text: c.laterTurn})
			}
			f.setItems(items...)
			worker := proto.Session{SessionID: todo.Agents[0].SessionID, MachineID: todo.Agents[0].MachineID, Status: proto.StatusWorking,
				Facets: &proto.SessionFacets{Turn: &proto.TurnState{ID: "turn-1", StartedAt: time.Now(), Open: true}}}
			f.setSessions("box", worker)
			proof := "Merged as commit 3f9c2a7b1d. " + strings.Repeat("y", 865) + " ocelot" // 901 characters
			if res := s.agentTool(ctx, worker.MachineID, worker.SessionID, "report_to_supervisor", mustJSON(map[string]any{
				"kind": "done", "text": "Fixed, tests added.", "criteria": []map[string]any{{"number": 1, "state": "met", "evidence": proof}},
			})); res.IsError {
				t.Fatal(resultText(res))
			}
			worker.Status, worker.LastText = proto.StatusIdle, "结论：崩溃已修复。 - 检查项通过…"
			if c.rows == 0 {
				worker.LastText = "结论：崩溃已修复。 " + end
			}
			worker.Facets = &proto.SessionFacets{Turn: &proto.TurnState{ID: "turn-1", StartedAt: worker.Facets.Turn.StartedAt}}
			f.setSessions("box", worker)
			fail := func(n int) {
				f.mu.Lock()
				defer f.mu.Unlock()
				f.itemsFail = n
			}
			if c.offline {
				fail(1000)
			}
			s.workerTurnSettled(ctx, worker.MachineID, worker)
			s.sendDigest(ctx)
			s.workerTurnSettled(ctx, worker.MachineID, worker) // the list shows the same stop again
			s.sendDigest(ctx)
			waitFor(t, "the message about the stop", func() bool { return len(f.noticesTo("conv1")) > 0 }) // a completion gathers a moment
			settled(s)
			told := f.noticesTo("conv1")
			if len(told) != 1 {
				t.Fatalf("%d messages about one stop", len(told))
			}
			for _, want := range []string{"signal=worker_stopped", "Fixed, tests added.", "#1 [met] source=agent:box/" + worker.SessionID + " · " + todo.Supervision.DoneWhen[0],
				proof, "#2 [pending] source=ledger · " + todo.Supervision.DoneWhen[1], "结论：崩溃已修复。", c.hook} {
				if !strings.Contains(told[0], want) {
					t.Errorf("Main's message lacks %q:\n%s", want, told[0])
				}
			}
			if got, err := runJSON(t, s, "conv1", "todo_get", map[string]any{"id": todo.ID, "include_evidence": true}); err != nil || !strings.Contains(got, proof) {
				t.Errorf("todo_get cut the evidence: %v\n%s", err, got)
			}
			rows := strings.Count(told[0], strings.TrimSpace(row))
			// The owner is sent to a long reply, whether Main has all of it or not. Pages are named by path, never by address.
			place := "/s/box/" + worker.SessionID + "?at=reply"
			if strings.Contains(told[0], place) == c.offline || strings.Contains(told[0], "Never tell it again.") == c.offline {
				t.Errorf("the place of the reply and the rule for it:\n%s", told[0])
			}
			if strings.Contains(told[0], "://") || !strings.Contains(told[0], "link /todos/"+todo.ID) {
				t.Errorf("the task is not named by its path:\n%s", told[0])
			}
			heading := "What the Agent said last (whole, " + place + "):"
			if c.offline {
				heading = "What the Agent said last (whole):"
			}
			if whole := strings.Contains(told[0], heading) && rows == c.rows && strings.Contains(told[0], end); whole != c.whole {
				t.Errorf("whole=%v with %d of %d rows", whole, rows, c.rows)
			}
			read := named.FindStringSubmatch(told[0])
			if (read == nil) != c.whole {
				t.Fatalf("the read named: %q", read)
			}
			if read != nil {
				fail(0)
				out, err := runJSON(t, s, "conv1", "agent_read", map[string]any{"session_id": read[1], "brief": true, "full": true})
				if rows := strings.Count(out, strings.TrimSpace(row)); err != nil || rows != c.rows || !strings.Contains(out, end) {
					t.Errorf("the read the message names has %d of %d rows: %v", rows, c.rows, err)
				}
			}
			if c.laterTurn != "" && strings.Contains(told[0], c.laterTurn) {
				t.Error("the stop is told with the words of another turn")
			}
		})
	}
}

// A worker that reports completion and goes on in the same turn is told of by its report alone: what it says meanwhile is
// about its next step, not its reply. The end of its turn is told by itself, with that reply.
func TestAReportIsNotToldWithWhatItsAgentSaysMeanwhile(t *testing.T) {
	ctx := t.Context()
	s, f, todo := newSupervisedServiceOn(t, todoTestDB(t))
	// Firing the report callback does not advance the digest's independent gather window.
	setSuperviseTimingsForTest(s, superviseTimings{gather: time.Nanosecond})
	var timers []func()
	s.supervise.mu.Lock()
	s.supervise.afterFunc = func(_ time.Duration, fn func()) { timers = append(timers, fn) }
	s.supervise.mu.Unlock()
	const remark, reply = "Next, where a panel opens:", "All of it is live."
	f.setItems(proto.Item{ID: "remark", Seq: 1, Role: "assistant", Kind: proto.KindText, Text: remark})
	worker := proto.Session{SessionID: todo.Agents[0].SessionID, MachineID: todo.Agents[0].MachineID, Status: proto.StatusWorking, LastText: remark,
		Facets: &proto.SessionFacets{Turn: &proto.TurnState{ID: "turn-1", StartedAt: time.Now(), Open: true}}}
	f.setSessions("box", worker)
	if res := s.agentTool(ctx, worker.MachineID, worker.SessionID, "report_to_supervisor", mustJSON(map[string]any{"kind": "done", "text": "Fixed, tests added."})); res.IsError {
		t.Fatal(resultText(res))
	}
	for _, fire := range slices.Clone(timers) {
		fire()
	}
	s.sendDigest(ctx)
	told := f.noticesTo("conv1")
	if len(told) != 1 || !strings.Contains(told[0], "the worker reported completion") || !strings.Contains(told[0], "Fixed, tests added.") {
		t.Fatalf("the report: %q", told)
	}
	for _, unwanted := range []string{remark, "What the Agent said last", "agent_read", "ended its turn"} {
		if strings.Contains(told[0], unwanted) {
			t.Errorf("told with the report: %q", unwanted)
		}
	}
	f.setItems(proto.Item{ID: "remark", Seq: 1, Role: "assistant", Kind: proto.KindText, Text: remark}, proto.Item{ID: "reply", Seq: 2, Role: "assistant", Kind: proto.KindText, Text: reply})
	worker.Status, worker.LastText = proto.StatusIdle, reply
	worker.Facets = &proto.SessionFacets{Turn: &proto.TurnState{ID: "turn-1", StartedAt: worker.Facets.Turn.StartedAt}}
	f.setSessions("box", worker)
	s.workerTurnSettled(ctx, worker.MachineID, worker)
	s.sendDigest(ctx)
	if told = f.noticesTo("conv1"); len(told) != 2 || !strings.Contains(told[1], "the worker ended its turn") || !strings.Contains(told[1], reply) {
		t.Fatalf("the end of the turn: %q", told)
	}
}
