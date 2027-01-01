package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/parentcloseout"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// noMainLog keeps s's log lines and answers how many contain part.
func noMainLog(s *Service) func(part string) int {
	var mu sync.Mutex
	var lines []string
	s.logf = func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		lines = append(lines, fmt.Sprintf(format, args...))
	}
	return func(part string) int {
		mu.Lock()
		defer mu.Unlock()
		n := 0
		for _, l := range lines {
			if strings.Contains(l, part) {
				n++
			}
		}
		return n
	}
}

// supervisionTo are the supervision messages sent into conversation id that carry signal kind.
func supervisionTo(f *fakeHub, id, kind string) []string {
	var out []string
	for _, n := range f.noticesTo(id) {
		if strings.Contains(n, "📋 Supervision") && hasSignal(n, kind) {
			out = append(out, n)
		}
	}
	return out
}

// With no main conversation set, a task a side conversation dispatched with task_plan whose start fails (here at its
// workspace) is told to that conversation within the normal digest delay, instead of waiting for a main conversation
// that may never come (#10126). Nothing waits, so the log never says anything waits.
func TestFailedStartWithoutAMainConversationGoesToTheDispatchingConversation(t *testing.T) {
	s, f := newQuietService(t)
	logged := noMainLog(s)
	ctx := context.Background()
	setSettings(t, s, func(v *Settings) { v.Main = "" })
	f.known["side1"] = true
	f.setSessions("server", proto.Session{SessionID: "side1", MachineID: "server", Assistant: true, Status: proto.StatusIdle})
	f.mu.Lock()
	f.failStart = errors.New("the new task's workspace was not created; no Agent was started")
	f.mu.Unlock()
	raw, err := json.Marshal(briefTask(nil))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.toolTaskPlan(ctx, "side1", raw); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the failed start", func() bool { return onlyTodo(s).StartError != "" })
	todo := onlyTodo(s)
	if v := todo.Supervision; v != nil || todo.Origin != "side1" {
		t.Fatalf("dispatch origin must not become the acceptance authority: ledger = %+v (origin %q)", v, todo.Origin)
	}

	waitFor(t, "the failed start told to the dispatching conversation", func() bool { return len(supervisionTo(f, "side1", sigWorkerFault)) == 1 })
	if n := supervisionTo(f, "side1", sigWorkerFault)[0]; !strings.Contains(n, todo.ID) || !strings.Contains(n, "workspace was not created") {
		t.Fatalf("message:\n%s", n)
	}
	b := &s.supervise
	b.mu.Lock()
	pending := len(b.Pending)
	told := b.Sent[superviseSignal{Todo: todo.ID, Kind: sigWorkerFault, FaultKind: "start_failed"}.id()] != ""
	b.mu.Unlock()
	if pending != 0 || !told {
		t.Fatalf("after the message: %d signal(s) still pending, failed start marked told %v", pending, told)
	}
	if n := logged("no main conversation"); n != 0 {
		t.Fatalf("logged %d line(s) that signals wait for a main conversation, though the message went out", n)
	}

	// And it is told once: later passes have nothing to send.
	for range 5 {
		s.sendDigest(ctx)
	}
	if n := supervisionTo(f, "side1", sigWorkerFault); len(n) != 1 {
		t.Fatalf("%d supervision messages about the failed start, want 1", len(n))
	}
}

// With no main conversation set, what no conversation can be told waits, as before (#5420): here a task whose
// dispatching conversation is gone. Another task's signal, whose conversation is there, goes out meanwhile, and the
// log counts only what waits. Once the conversation is back, what waited goes to it, and nothing says it still waits.
func TestWithoutAMainConversationOnlyWhatNobodyCanBeToldWaits(t *testing.T) {
	s, f := newQuietService(t)
	logged := noMainLog(s)
	ctx := context.Background()
	setSettings(t, s, func(v *Settings) { v.Main = "" })
	f.known["side1"] = true
	f.setSessions("server", proto.Session{SessionID: "side1", MachineID: "server", Assistant: true, Status: proto.StatusIdle})
	task := func(title, conversation string) Todo {
		todo, err := s.createTodo(ctx, title, "做"+title, conversation, "")
		if err != nil {
			t.Fatal(err)
		}
		s.superviseTodo(ctx, todo.ID, conversation, []string{"PR 合并"}, 0)
		return todo
	}
	here, away := task("甲", "side1"), task("乙", "side2") // side2 is listed nowhere
	at := time.Now().Add(-time.Minute)
	s.signal(superviseSignal{Todo: here.ID, Kind: sigWorkerFault, FaultKind: "start_failed", Key: "1", Detail: "工作区未创建成功", At: at})
	s.signal(superviseSignal{Todo: away.ID, Kind: sigWorkerFault, FaultKind: "start_failed", Key: "1", Detail: "工作区未创建成功", At: at})

	waitFor(t, "the reachable task's message", func() bool { return len(supervisionTo(f, "side1", sigWorkerFault)) == 1 })
	if n := supervisionTo(f, "side1", sigWorkerFault)[0]; !strings.Contains(n, here.ID) || strings.Contains(n, away.ID) {
		t.Fatalf("side1's message:\n%s", n)
	}
	for range 10 { // the watch's passes
		s.sendDigest(ctx)
	}
	if n := logged("no main conversation; 1 signal(s) wait for one"); n != 1 {
		t.Fatalf("logged that one waits %d times, want once", n)
	}
	b := &s.supervise
	b.mu.Lock()
	_, waiting := b.Pending[superviseSignal{Todo: away.ID, Kind: sigWorkerFault, FaultKind: "start_failed"}.id()]
	told := b.Sent[superviseSignal{Todo: away.ID, Kind: sigWorkerFault, FaultKind: "start_failed"}.id()] != ""
	b.mu.Unlock()
	if !waiting || told {
		t.Fatalf("the unreachable task's signal: pending %v, marked told %v; want it waiting, untold", waiting, told)
	}
	if n := f.noticesTo("side2"); len(n) != 0 {
		t.Fatalf("sent into a conversation that is not there: %q", n)
	}

	// side2 is back: what waited goes to it, with no line about a main conversation.
	f.known["side2"] = true
	f.setSessions("server", proto.Session{SessionID: "side1", MachineID: "server", Assistant: true, Status: proto.StatusIdle},
		proto.Session{SessionID: "side2", MachineID: "server", Assistant: true, Status: proto.StatusIdle})
	waitFor(t, "the waiting task's message", func() bool { return len(supervisionTo(f, "side2", sigWorkerFault)) == 1 })
	if n := supervisionTo(f, "side2", sigWorkerFault)[0]; !strings.Contains(n, away.ID) {
		t.Fatalf("side2's message:\n%s", n)
	}
	b.mu.Lock()
	b.NoMainLogged = b.NoMainLogged.Add(-supervision.NoMainLogEvery) // an hour on
	b.mu.Unlock()
	for range 3 {
		s.sendDigest(ctx)
	}
	if n := logged("still no main conversation"); n != 0 {
		t.Fatalf("logged %d line(s) that signals still wait, after they went out", n)
	}
	if n := logged("no main conversation"); n != 1 {
		t.Fatalf("no-main lines: %d, want only the first", n)
	}
}

// With no main conversation set, a worker's signal whose task leader cannot be reached, with no conversation above the
// leader either, waits (#5420) instead of being taken from the pending ones and dropped (review of #10133). Once a main
// conversation is set it goes up there as the leader's decision.
func TestUnreachableLeaderWithNobodyAboveWaitsWithoutAMainConversation(t *testing.T) {
	s, f := newQuietService(t)
	logged := noMainLog(s)
	ctx := context.Background()
	todo := startTaskLeader(t, s, f)
	w := planWorker(t, s, f, nil)
	setSettings(t, s, func(v *Settings) { v.Main = "" })
	if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool { v.Supervisor = ""; return true }); err != nil {
		t.Fatal(err)
	}
	// The leader's agent row is released (it was replaced): there is no leader agent to reach.
	todoEdit := s.todos.Edit()
	for i := range todoEdit.Item(todo.ID).Agents {
		if a := &todoEdit.Item(todo.ID).Agents[i]; a.SessionID == "s1" {
			now := time.Now().UTC()
			a.ReleasedAt = &now
		}
	}
	todoEdit.Close()
	if lead, handled, ok := s.leaderSupervisor(todoNow(s, w.ID)); !handled || ok {
		t.Fatalf("setup: the leader is reachable or not the worker's supervisor: %+v %v %v", lead, handled, ok)
	}
	if up, _ := s.supervisorAboveTask(ctx, todoNow(s, w.ID)); up != "" {
		t.Fatalf("setup: a conversation above the leader: %q", up)
	}
	f.setSessions("box", proto.Session{SessionID: w.Agents[0].SessionID, MachineID: "box", Cwd: "/code/app", Agent: "claude",
		Status: proto.StatusDone, State: proto.StateUnread, LastText: "做完了", UpdatedAt: time.Now()})
	s.signal(superviseSignal{Todo: w.ID, Kind: sigWorkerStopped, Key: "review@1", Detail: "做完了，等你验收", At: time.Now().Add(-time.Minute)})
	for range 5 { // the watch's passes
		s.sendDigest(ctx)
	}
	id := superviseSignal{Todo: w.ID, Kind: sigWorkerStopped}.id()
	b := &s.supervise
	b.mu.Lock()
	_, waiting := b.Pending[id]
	told := b.Sent[id] != ""
	b.mu.Unlock()
	if !waiting || told {
		t.Fatalf("the worker's signal: pending %v, marked told %v; want it waiting, untold", waiting, told)
	}
	if n := logged("no main conversation; 1 signal(s) wait for one"); n != 1 {
		t.Fatalf("logged that one waits %d times, want once", n)
	}
	if n := f.notices(); len(n) != 0 {
		t.Fatalf("told while nobody could be: %q", n)
	}

	// A main conversation is set: the worker is its own now, and what waited goes to it.
	setSettings(t, s, func(v *Settings) { v.Main = "conv1" })
	inMain := func() string { return strings.Join(f.notices(), "\n") }
	waitFor(t, "what waited in the main conversation, and why it is its now", func() bool {
		return strings.Contains(inMain(), "the worker ended its turn") && strings.Contains(inMain(), "Its supervisor Agent s1 is gone")
	})
	if n := inMain(); strings.Count(n, "signal=worker_stopped") != 1 || !strings.Contains(n, "做完了，等你验收") {
		t.Fatalf("the main conversation's messages:\n%s", n)
	}
}

// runtimeChats lists idle conversations a runtime hosts on the assistant's machine, as the owner's main one is.
func runtimeChats(f *fakeHub, ids ...string) []proto.Session {
	list := make([]proto.Session, 0, len(ids))
	f.mu.Lock()
	for _, id := range ids {
		f.known[id] = true
		list = append(list, proto.Session{SessionID: id, MachineID: "server", Assistant: true, SourceKind: proto.SourceRuntime, Status: proto.StatusIdle})
	}
	f.mu.Unlock()
	f.setSessions("server", list...)
	return list
}

// putMainAway replaces the main conversation the way the owner does (action new: "New main chat", clear: /clear): until
// their next message starts another one there is none, and the replaced ones stay listed.
func putMainAway(t *testing.T, s *Service, f *fakeHub, action string) {
	t.Helper()
	main := s.settings(t.Context()).Main
	runtimeChats(f, append([]string{main}, formerSessionIDs(s.settings(t.Context()).Former)...)...)
	if w := serve(s, "POST", "/api/v1/assistant/main/"+action, fmt.Sprintf(`{"expect":%q}`, main)); w.Code != http.StatusOK {
		t.Fatalf("main/%s: %d %s", action, w.Code, w.Body)
	}
	if v := s.settings(t.Context()); v.Main != "" || len(v.Former) == 0 || v.Former[0].SessionID != main {
		t.Fatalf("after main/%s: main %q, former %+v", action, v.Main, v.Former)
	}
}

// startNextMain is the owner's next message: it starts the new main conversation, listed beside those it replaced.
func startNextMain(t *testing.T, s *Service, f *fakeHub) string {
	t.Helper()
	f.mu.Lock()
	f.made += 10 // its id is no worker's
	f.mu.Unlock()
	sess, err := s.startMain(t.Context(), StartParams{Text: "Where were we?"})
	if err != nil || s.settings(t.Context()).Main != sess.SessionID {
		t.Fatalf("the next main conversation: %+v, %v", sess, err)
	}
	runtimeChats(f, append([]string{sess.SessionID}, formerSessionIDs(s.settings(t.Context()).Former)...)...)
	return sess.SessionID
}

// supervisionPasses are n passes of the supervision loop, each with a digest and a drain of the queued messages.
func supervisionPasses(t *testing.T, s *Service, f *fakeHub, n int) {
	t.Helper()
	v := s.settings(t.Context())
	ids := append([]string{"side1"}, formerSessionIDs(v.Former)...)
	if v.Main != "" {
		ids = append(ids, v.Main)
	}
	list := runtimeChats(f, ids...)
	for range n {
		s.handOverFormerMainTasks(t.Context())
		s.superviseWatch(t.Context(), time.Now())
		s.sendDigest(t.Context())
		s.drainRelays("server", list)
		time.Sleep(10 * time.Millisecond)
	}
	settled(s)
}

// toldOnce waits until conversation id has been told of a finished task, and answers that message. Told twice, or of a
// replaced main conversation told since, the test fails.
func toldOnce(t *testing.T, s *Service, f *fakeHub, id string) string {
	t.Helper()
	before := map[string]int{}
	for _, c := range formerSessionIDs(s.settings(t.Context()).Former) {
		before[c] = len(supervisionTo(f, c, sigWorkerStopped))
	}
	for deadline := time.Now().Add(5 * time.Second); len(supervisionTo(f, id, sigWorkerStopped)) == 0; supervisionPasses(t, s, f, 1) {
		if time.Now().After(deadline) {
			t.Fatalf("%s was not told: %q", id, f.noticesTo(id))
		}
	}
	supervisionPasses(t, s, f, 5)
	told := supervisionTo(f, id, sigWorkerStopped)
	if len(told) != 1 {
		t.Fatalf("%s was told %d times: %q", id, len(told), told)
	}
	for c, n := range before {
		if got := supervisionTo(f, c, sigWorkerStopped)[n:]; len(got) != 0 {
			t.Fatalf("the replaced conversation %s was told: %q", c, got)
		}
	}
	return told[0]
}

// workerFinishes ends a turn of the to-do's Agent as its computer reports it: the task awaits its review.
func workerFinishes(t *testing.T, s *Service, f *fakeHub, todo string) {
	t.Helper()
	agentTurn(s, f, proto.StatusWorking, "", 0)
	agentTurn(s, f, proto.StatusIdle, "All done, tests pass.", 0)
	waitFor(t, "the task awaiting its review", func() bool { return todoNow(s, todo).ReviewState() == reviewPending })
}

// stopPending: a stop of to-do todo has yet to be told.
func stopPending(s *Service, todo string) bool {
	s.supervise.mu.Lock()
	defer s.supervise.mu.Unlock()
	for _, id := range s.supervise.kindKeys(todo, sigWorkerStopped) {
		if _, ok := s.supervise.Pending[id]; ok {
			return true
		}
	}
	return false
}

// closesTask has conversation id accept to-do todo with args and checks that it is closed.
func closesTask(t *testing.T, s *Service, id, todo string, args map[string]any) {
	t.Helper()
	if out, err := runJSON(t, s, id, "task_review", args); err != nil || !strings.Contains(out, "accepted and closed") || todoNow(s, todo).DoneAt == nil {
		t.Fatalf("%s accepts: %q %v", id, out, err)
	}
}

// Between "New main chat" and the message that starts the next main conversation, a finished task's review wakes nobody:
// the replaced one may not close the task, so every review it was woken for left it open. The next one is told of the
// review with the task, once, and closes it.
func TestAReviewWhileTheMainConversationIsReplacedGoesToTheNextOne(t *testing.T) {
	for _, action := range []string{"new", "clear"} {
		t.Run(action, func(t *testing.T) {
			s, f, todo := newSupervisedService(t)
			putMainAway(t, s, f, action)
			workerFinishes(t, s, f, todo.ID)
			if _, _, err := s.updateSupervision(t.Context(), todo.ID, func(v *Supervision) bool { v.NextCheckAt = &v.UpdatedAt; return true }); err != nil {
				t.Fatal(err) // its check comes due meanwhile, as in any longer wait
			}
			supervisionPasses(t, s, f, 5)
			if n := f.noticesTo("conv1"); len(n) != 0 || stopPending(s, todo.ID) {
				t.Fatalf("the replaced conversation was told %q; a stop still waits: %v", n, stopPending(s, todo.ID))
			}
			next := startNextMain(t, s, f)
			toldOnce(t, s, f, next)
			closesTask(t, s, next, todo.ID, acceptEveryCriterion(todoNow(s, todo.ID)))
		})
	}
}

// The next one is told once whenever the task's worker finished: before the main conversation was replaced and told,
// just as the next one starts, or after that but before it has the task (after /clear the supervision loop hands it over).
func TestAReviewIsToldOnceToTheNextMainConversation(t *testing.T) {
	t.Run("told to the replaced one", func(t *testing.T) {
		s, f, todo := newSupervisedService(t)
		workerFinishes(t, s, f, todo.ID)
		waitFor(t, "the review in the main conversation", func() bool { return len(supervisionTo(f, "conv1", sigWorkerStopped)) == 1 })
		putMainAway(t, s, f, "new")
		toldOnce(t, s, f, startNextMain(t, s, f))
	})
	t.Run("on its way as the next one starts", func(t *testing.T) {
		s, f, todo := newSupervisedService(t)
		putMainAway(t, s, f, "new")
		s.supervise.digestMu.Lock() // no digest has looked at the stop yet
		workerFinishes(t, s, f, todo.ID)
		waitFor(t, "the stop", func() bool { return stopPending(s, todo.ID) })
		next := startNextMain(t, s, f)
		s.supervise.digestMu.Unlock()
		toldOnce(t, s, f, next)
	})
	t.Run("before the next one has the task", func(t *testing.T) {
		s, f, todo := newSupervisedService(t)
		putMainAway(t, s, f, "clear")
		next := startNextMain(t, s, f)
		workerFinishes(t, s, f, todo.ID)
		waitFor(t, "nothing on its way", func() bool { s.sendDigest(t.Context()); return !stopPending(s, todo.ID) })
		if got := todoNow(s, todo.ID); got.Origin != "conv1" || len(f.noticesTo("conv1"))+len(supervisionTo(f, next, sigWorkerStopped)) != 0 {
			t.Fatalf("told before the task moved: to-do %+v, %q", got, f.noticesTo("conv1"))
		}
		toldOnce(t, s, f, next)
	})
	t.Run("a restart before the next one has the task", func(t *testing.T) {
		st := todoTestDB(t)
		s, f, todo := newSupervisedServiceOn(t, st)
		putMainAway(t, s, f, "clear")
		workerFinishes(t, s, f, todo.ID)
		supervisionPasses(t, s, f, 3)
		next, kept := startNextMain(t, s, f), s.settings(t.Context())
		freezeDigestTimers(t.Context(), s)
		f.settings = &kept
		f.setSessions("server") // the new manager reads the to-dos before any computer listed its sessions
		s = newServiceOn(t, f, st)
		shortSupervise(t, s)
		if err := s.ensureTodosLoaded(t.Context()); err != nil {
			t.Fatal(err)
		}
		toldOnce(t, s, f, next)
	})
	t.Run("raised again after a restart", func(t *testing.T) { // its computer lists the finished turn once more
		s, f, todo := newSupervisedServiceOn(t, todoTestDB(t))
		workerFinishes(t, s, f, todo.ID)
		waitFor(t, "the review in the main conversation", func() bool { return len(supervisionTo(f, "conv1", sigWorkerStopped)) == 1 })
		settled(s)
		putMainAway(t, s, f, "new")
		simulateSupervisionRestart(t, s)
		row, _ := s.session(t.Context(), "box", "s1")
		s.workerStop(t.Context(), todoNow(s, todo.ID), row, "", row.LastText, false)
		toldOnce(t, s, f, startNextMain(t, s, f))
	})
}

// A review queued behind the main conversation's turn when the owner replaces it leaves that queue, whenever it is next
// looked at, for the next one is told with the task. What it was queued with is still told to the replaced one.
func TestAReviewQueuedForAReplacedMainConversationGoesToTheNextOne(t *testing.T) {
	queued := func(t *testing.T) (*Service, *fakeHub, func(state string)) {
		s, f, todo := newSupervisedService(t)
		other, err := s.createTodo(t.Context(), "Second work", "Work", "conv1", "")
		if err != nil {
			t.Fatal(err)
		}
		s.superviseTodo(t.Context(), other.ID, "conv1", []string{"Done"}, 0)
		f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, SourceKind: proto.SourceRuntime, Status: proto.StatusWorking})
		workerFinishes(t, s, f, todo.ID)
		s.signal(superviseSignal{Todo: other.ID, Kind: sigWorkerFault, FaultKind: "start_failed", Key: "f1", Detail: "No room on the disk"})
		waitFor(t, "both queued", func() bool { s.sendDigest(t.Context()); return len(s.queuedDigestSignals("conv1")) == 2 })
		settled(s)
		putMainAway(t, s, f, "clear")
		return s, f, func(state string) {
			if _, _, err := s.updateSupervision(t.Context(), todo.ID, func(v *Supervision) bool { v.State = state; return true }); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Run("looked at before the next one starts", func(t *testing.T) {
		s, f, _ := queued(t)
		supervisionPasses(t, s, f, 5)
		if n := f.noticesTo("conv1"); len(n) != 1 || !strings.Contains(n[0], "No room on the disk") || strings.Contains(n[0], sigWorkerStopped) || s.queuedFor("conv1") != 0 {
			t.Fatalf("the replaced conversation was told %q, %d still queued", n, s.queuedFor("conv1"))
		}
		toldOnce(t, s, f, startNextMain(t, s, f))
	})
	t.Run("looked at after that", func(t *testing.T) {
		s, f, _ := queued(t)
		toldOnce(t, s, f, startNextMain(t, s, f))
	})
	for name, state := range map[string]string{"its task marked for review only after it moved": reviewPending, "its task never marked for review": ""} {
		t.Run(name, func(t *testing.T) {
			s, f, mark := queued(t)
			mark("")
			next := startNextMain(t, s, f)
			s.handOverFormerMainTasks(t.Context())
			mark(state)
			toldOnce(t, s, f, next)
		})
	}
}

// A review whose message to a main conversation ended in doubt, before that one was replaced as well, is told to the
// one after it: nobody knows whether it was read.
func TestAReviewInDoubtGoesToTheNextMainConversation(t *testing.T) {
	s, f, todo := newSupervisedService(t)
	putMainAway(t, s, f, "new")
	workerFinishes(t, s, f, todo.ID)
	supervisionPasses(t, s, f, 1)
	f.mu.Lock()
	f.onAssistantSend = func(f *fakeHub, a map[string]any) {
		if text, _ := a["text"].(string); strings.Contains(text, "signal="+sigWorkerStopped) {
			f.failAssistant = context.DeadlineExceeded // its computer took the message or not
		}
	}
	f.mu.Unlock()
	second := startNextMain(t, s, f)
	waitFor(t, "the message in doubt", func() bool { return s.queuedFor(second) == 1 })
	settled(s)
	f.mu.Lock()
	f.onAssistantSend, f.failAssistant = nil, nil
	f.mu.Unlock()
	putMainAway(t, s, f, "new")
	toldOnce(t, s, f, startNextMain(t, s, f))
}

// The replaced conversation made the main one again is told once of a review that nobody was told of meanwhile, though no
// task moves, or that was still queued for it.
func TestAReviewGoesToTheReplacedMainConversationThatIsTheMainOneAgain(t *testing.T) {
	for _, queued := range []bool{false, true} {
		t.Run(fmt.Sprintf("queued for it before: %v", queued), func(t *testing.T) {
			s, f, todo := newSupervisedService(t)
			if queued {
				f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, SourceKind: proto.SourceRuntime, Status: proto.StatusWorking})
				workerFinishes(t, s, f, todo.ID)
				waitFor(t, "the queued message", func() bool { s.sendDigest(t.Context()); return s.queuedFor("conv1") == 1 })
				settled(s)
				putMainAway(t, s, f, "clear")
			} else {
				putMainAway(t, s, f, "new")
				workerFinishes(t, s, f, todo.ID)
				supervisionPasses(t, s, f, 3)
			}
			if w := serve(s, "PUT", "/api/v1/assistant", `{"main":"conv1"}`); w.Code != http.StatusOK || s.settings(t.Context()).Main != "conv1" {
				t.Fatalf("PUT main: %d %s", w.Code, w.Body)
			}
			for range 100 {
				if supervisionPasses(t, s, f, 1); len(supervisionTo(f, "conv1", sigWorkerStopped)) > 0 {
					break
				}
			}
			supervisionPasses(t, s, f, 5)
			if told := supervisionTo(f, "conv1", sigWorkerStopped); len(told) != 1 {
				t.Fatalf("told %d times: %q", len(told), f.noticesTo("conv1"))
			}
			closesTask(t, s, "conv1", todo.ID, acceptEveryCriterion(todoNow(s, todo.ID)))
		})
	}
}

// A stop that marked its task for no review (its Agent reported early and works on) is not told with the task: it waits
// for the next main conversation, and the log says so.
func TestAnEarlyReportWaitsForTheNextMainConversation(t *testing.T) {
	s, f, todo := newSupervisedService(t)
	logged := noMainLog(s)
	putMainAway(t, s, f, "new")
	agentTurn(s, f, proto.StatusWorking, "", 0)
	row, _ := s.session(t.Context(), "box", "s1")
	s.workerStop(t.Context(), todoNow(s, todo.ID), row, "", "The page is up.", true)
	waitFor(t, "the log that it waits", func() bool { return logged("no main conversation; 1 signal(s) wait for one") == 1 })
	supervisionPasses(t, s, f, 5)
	if n := f.noticesTo("conv1"); len(n) != 0 {
		t.Fatalf("the replaced conversation was told: %q", n)
	}
	if n := toldOnce(t, s, f, startNextMain(t, s, f)); strings.Contains(n, "the main conversation changed") {
		t.Fatalf("the report lost its own words: %s", n)
	}
}

// The supervisor Agent chosen for a task needs no main conversation: the task's first review starts it, and goes to it,
// before the next one is there. While it cannot be started, the next main conversation is told with the task.
func TestAChosenSupervisorAgentStartsWhileTheMainConversationIsReplaced(t *testing.T) {
	s, f, todo := autoRequest(t)
	putMainAway(t, s, f, "new")
	reviewWaits(t, s, todo.ID)
	waitFor(t, "the supervisor Agent", func() bool { _, ok := supervisorAgentOf(s, todo.ID); return ok })
	lead, _ := supervisorAgentOf(s, todo.ID)
	listAutoAgents(s, f)
	waitFor(t, "the review in the supervisor's session", func() bool { return strings.Contains(toSession(f, lead), "the worker ended its turn") })
	if n := f.noticesTo("conv1"); len(n) != 0 {
		t.Fatalf("the replaced conversation was told: %q", n)
	}

	s, f, todo = autoRequest(t)
	s.autoGate().Fail(todo.ID)
	putMainAway(t, s, f, "new")
	reviewWaits(t, s, todo.ID)
	supervisionPasses(t, s, f, 3)
	toldOnce(t, s, f, startNextMain(t, s, f))
}

// A replaced main conversation closes nothing, not even a task it was told of before it was replaced: its acceptance is
// a verification, and the task stays open.
func TestAReplacedMainConversationClosesNoTask(t *testing.T) {
	s, f, todo := newSupervisedService(t)
	workerFinishes(t, s, f, todo.ID)
	waitFor(t, "the review in the main conversation", func() bool { return len(supervisionTo(f, "conv1", sigWorkerStopped)) == 1 })
	putMainAway(t, s, f, "new")
	out, err := runJSON(t, s, "conv1", "task_review", acceptEveryCriterion(todoNow(s, todo.ID)))
	if cur := todoNow(s, todo.ID); err != nil || cur.DoneAt != nil || !cur.AwaitingMain() || !strings.Contains(out, "still open") {
		t.Fatalf("the replaced conversation's acceptance: %q %v, to-do %+v", out, err, cur.Supervision)
	}
}

// Where a signal goes while a main conversation is replaced, when it is due and when it was queued for the replaced one.
// None that asks for a verdict goes to that one: it waits for the next one (""), or is told with its task. What the
// replaced one can still act on goes to it as before, and what others supervise to them.
func TestWhereSignalsGoWhileTheMainConversationIsReplaced(t *testing.T) {
	s, f, todo := newSupervisedService(t)
	ctx := t.Context()
	runtimeChats(f, "conv1", "side1")
	give := func(title, origin string) string {
		x, err := s.createTodo(ctx, title, "Work", origin, "")
		if err != nil {
			t.Fatal(err)
		}
		s.superviseTodo(ctx, x.ID, origin, []string{"Done"}, 0)
		return x.ID
	}
	id, side, nobodys := todo.ID, give("Side work", "side1"), give("The owner's own", "")
	const task = "with its task"
	type to = [2]string // when due, when queued for the replaced one
	rows := []struct {
		name                          string
		g                             superviseSignal
		finished                      bool // the task awaits its review
		noMain, notYetIts, itHasTasks to   // no main conversation; the next one, before and after the task moved
	}{
		{"a stop", superviseSignal{Todo: id, Kind: sigWorkerStopped}, false, to{"", ""}, to{"", ""}, to{"conv2", task}},
		{"a stop", superviseSignal{Todo: id, Kind: sigWorkerStopped}, true, to{task, task}, to{task, task}, to{"conv2", task}},
		{"a due check", superviseSignal{Todo: id, Kind: sigCheckDue}, false, to{"conv1", "conv1"}, to{"conv1", "conv1"}, to{"conv2", "conv2"}},
		{"a due check", superviseSignal{Todo: id, Kind: sigCheckDue}, true, to{task, task}, to{task, task}, to{"conv2", "conv2"}},
		{"a request's closeout", superviseSignal{Todo: id, Kind: sigParentCloseout}, false, to{"", ""}, to{"", ""}, to{"conv2", "conv2"}},
		{"a verification", superviseSignal{Todo: id, Kind: sigMainCloseout}, false, to{"", ""}, to{"conv2", "conv2"}, to{"conv2", "conv2"}},
		{"a failed start", superviseSignal{Todo: id, Kind: sigWorkerFault, FaultKind: "start_failed"}, false, to{"conv1", "conv1"}, to{"conv1", "conv1"}, to{"conv2", "conv2"}},
		{"a question", superviseSignal{Todo: id, Kind: sigWorkerInput, Report: upReportQuestion}, false, to{"conv1", "conv1"}, to{"conv1", "conv1"}, to{"conv2", "conv2"}},
		{"side1's stop", superviseSignal{Todo: side, Kind: sigWorkerStopped}, true, to{"side1", "side1"}, to{"side1", "side1"}, to{"side1", "side1"}},
		{"nobody's stop", superviseSignal{Todo: nobodys, Kind: sigWorkerStopped}, true, to{"", ""}, to{"conv2", "conv2"}, to{"conv2", "conv2"}},
	}
	there := func(id string) bool { return id == "conv1" || id == "side1" }
	goes := func(g superviseSignal) (out to) {
		cfg := s.settings(ctx)
		if out = (to{s.routeTo(ctx, cfg, g, there), s.recheckDigestTo(ctx, cfg, g)}); s.toldWithTask(cfg, g, "") {
			out[0] = task
		}
		if s.toldWithTask(cfg, g, "conv1") {
			out[1] = task
		}
		return out
	}
	mainIs := func(id string) {
		setSettings(t, s, func(v *Settings) {
			v.Main, v.Former = id, []FormerMain{{MachineID: "server", SessionID: "conv1", Until: time.Now()}}
		})
	}
	check := func(when string, want func(i int) to) {
		for i, r := range rows {
			if _, _, err := s.updateSupervision(ctx, r.g.Todo, func(v *Supervision) bool {
				v.State = map[bool]string{true: reviewPending}[r.finished]
				return true
			}); err != nil {
				t.Fatal(err)
			}
			if got := goes(r.g); got != want(i) {
				t.Errorf("%s: %s (task finished: %v) goes %q, want %q", when, r.name, r.finished, got, want(i))
			}
		}
	}
	mainIs("")
	check("with no main conversation", func(i int) to { return rows[i].noMain })
	mainIs("conv2")
	check("before the next one has the task", func(i int) to { return rows[i].notYetIts })
	s.handOverFormerMainTasks(ctx)
	check("once it has the task", func(i int) to { return rows[i].itHasTasks })
}

// A request whose last part is closed while the main conversation is replaced is the next one's to close.
func TestARequestFinishedWhileTheMainConversationIsReplacedGoesToTheNextOne(t *testing.T) {
	s, f := newTodoReadyService(t, &memStore{})
	off := closeoutClock(s)
	request := createRequestAndPiece(t, s, "conv1", "Ship auth refresh", "", "", nil)
	withOwnCriteria(s, request.ID)
	part := createRequestAndPiece(t, s, "conv1", "Backend token refresh", "", request.ID, nil)
	putMainAway(t, s, f, "new")
	if _, err := s.editTodo(t.Context(), part.ID, dbTodoDoneEdit(true)); err != nil {
		t.Fatal(err)
	}
	*off = 2 * time.Minute
	supervisionPasses(t, s, f, 5)
	if n := f.noticesTo("conv1"); len(n) != 0 {
		t.Fatalf("the replaced conversation was told: %q", n)
	}
	next := startNextMain(t, s, f)
	for range 100 {
		if supervisionPasses(t, s, f, 1); len(supervisionTo(f, next, sigParentCloseout)) > 0 {
			break
		}
	}
	supervisionPasses(t, s, f, 5)
	if told, old := supervisionTo(f, next, sigParentCloseout), f.noticesTo("conv1"); len(told) != 1 || len(old) != 0 {
		t.Fatalf("the next one was told %q, the replaced one %q", told, old)
	}
}

// If the old main conversation was told about a finished parent request (sigParentCloseout) or a supervisor-accepted
// task awaiting Main closeout (AwaitingMain) but did not close it before being replaced, the new main conversation is
// told once on handover.
func TestFinishedTaskToldToReplacedMainIsToldAgainToNextMain(t *testing.T) {
	checkParent := func(t *testing.T, criteria bool) {
		s, f := newTodoReadyService(t, &memStore{})
		holdDigests(s)
		off := closeoutClock(s)
		request := createRequestAndPiece(t, s, "conv1", "Ship auth refresh", "", "", nil)
		if criteria {
			withOwnCriteria(s, request.ID)
		}
		part := createRequestAndPiece(t, s, "conv1", "Backend token refresh", "", request.ID, nil)
		if _, err := s.editTodo(t.Context(), part.ID, dbTodoDoneEdit(true)); err != nil {
			t.Fatal(err)
		}
		*off = 2 * time.Minute
		s.sweepParentCloseout(t.Context())
		flushParentCloseoutDigest(s)
		if len(supervisionTo(f, "conv1", sigParentCloseout)) != 1 {
			t.Fatalf("old Main was not told parent closeout: %q", f.noticesTo("conv1"))
		}
		putMainAway(t, s, f, "new")
		next := startNextMain(t, s, f)
		// A sweep can read the verdict before the handover's delivery receipt is committed.
		_, _, verdict, err := s.closeoutPrepare(t.Context(), todoNow(s, request.ID))
		if err != nil || verdict.Wake {
			t.Errorf("concurrent sweep would issue another wake: %+v, %v", verdict, err)
		}
		s.sweepParentCloseout(t.Context())
		flushParentCloseoutDigest(s)
		s.sweepParentCloseout(t.Context())
		flushParentCloseoutDigest(s)
		mark, err := s.wakeBooks()[sigParentCloseout].Of(t.Context(), request.ID)
		if err != nil || mark == nil || mark.Target != next || mark.Count != 1 {
			t.Fatalf("next Main's first closeout: %+v, %v", mark, err)
		}
		if told := supervisionTo(f, next, sigParentCloseout); len(told) != 1 {
			t.Fatalf("next Main was told %d parent closeouts (want 1): %q", len(told), told)
		}
		for attempt := 2; attempt <= parentcloseout.MaxWakes; attempt++ {
			*off += parentcloseout.ReraiseAfter
			s.sweepParentCloseout(t.Context())
			flushParentCloseoutDigest(s)
			mark, err = s.wakeBooks()[sigParentCloseout].Of(t.Context(), request.ID)
			if err != nil || mark == nil || mark.Target != next || mark.Count != attempt {
				t.Fatalf("next Main's closeout %d: %+v, %v", attempt, mark, err)
			}
		}
	}
	t.Run("parent closeout told to old Main", func(t *testing.T) { checkParent(t, true) })
	t.Run("grouping parent follows Main", func(t *testing.T) { checkParent(t, false) })

	awaitingMain := func(t *testing.T) (*Service, *fakeHub, string) {
		t.Helper()
		s, f, root, _ := seatRequest(t, todoTestDB(t))
		s.superviseTodo(t.Context(), root.ID, "conv1", []string{"Shipped"}, 0)
		p := planWithTool(t, s, f, part(root.ID, "reserved", nil))
		reservePiece(s, p.ID)
		_, lead := attach(t, s, f, root.ID)
		workerReportedDone(t, s, p.ID)
		if res := leadCall(s, lead, "task_review", acceptEveryCriterion(todoNow(s, p.ID))); res.IsError {
			t.Fatalf("supervisor review: %s", resultText(res))
		}
		if !todoNow(s, p.ID).AwaitingMain() {
			t.Fatalf("expected subtask awaiting Main closeout: %+v", todoNow(s, p.ID).Supervision)
		}
		waitFor(t, "old Main told closeout", func() bool {
			s.sendDigest(t.Context())
			return len(supervisionTo(f, "conv1", supervision.MainCloseout)) == 1
		})
		return s, f, p.ID
	}

	t.Run("supervisor-accepted task awaiting Main closeout", func(t *testing.T) {
		s, f, _ := awaitingMain(t)
		// Old Main is replaced without closing the piece.
		putMainAway(t, s, f, "new")
		next := startNextMain(t, s, f)
		waitFor(t, "next Main told closeout", func() bool {
			supervisionPasses(t, s, f, 1)
			return len(supervisionTo(f, next, supervision.MainCloseout)) == 1
		})
		// A subsequent superviseWatch pass must NOT emit a duplicate closeout to next Main.
		s.superviseWatch(t.Context(), time.Now())
		supervisionPasses(t, s, f, 3)
		if told := supervisionTo(f, next, supervision.MainCloseout); len(told) != 1 {
			t.Fatalf("next Main was told %d closeouts (want 1): %q", len(told), told)
		}
	})

	t.Run("digest spanning Main replacement", func(t *testing.T) {
		s, f, id := awaitingMain(t)
		ctx := t.Context()
		// Pause runDigest between its availability check and queue claim.
		// A timer for the successor must wait for this digest to finish.
		var next string
		func() {
			b := &s.supervise
			b.digestMu.Lock()
			defer b.digestMu.Unlock()
			b.routingMu.RLock()
			defer b.routingMu.RUnlock()
			here := s.settings(ctx)
			putMainAway(t, s, f, "new")
			next = startNextMain(t, s, f)
			b.dedupMu.Lock()
			defer b.dedupMu.Unlock()
			b.Dispatch(ctx, s.supervisionFlow, &b.mu, here.MachineID, here.Main,
				queueTiming(s.superviseTimings(), 0), &digestRun{s: s, settings: here})
		}()
		checkDeliveries := func() {
			t.Helper()
			old, got := supervisionTo(f, "conv1", sigMainCloseout), supervisionTo(f, next, sigMainCloseout)
			if len(old) != 1 || len(got) != 1 || !strings.Contains(old[0], id) || !strings.Contains(got[0], id) {
				t.Fatalf("%s for %s: conv1=%d %s=%d, want one each", sigMainCloseout, id, len(old), next, len(got))
			}
		}
		checkDeliveries()

		simulateSupervisionRestart(t, s)
		reloadTodos(t, s)
		cur := todoNow(s, id)
		if !cur.AwaitingMain() || cur.Origin != next || cur.Supervision.Above != next {
			t.Fatalf("reloaded closeout: origin=%q supervision=%+v", cur.Origin, cur.Supervision)
		}
		s.superviseWatch(t.Context(), time.Now())
		s.sendDigest(t.Context())
		checkDeliveries()
	})
}

// The start of a main conversation holds its book while the tasks change hands, and a digest holds these three locks
// while its message waits for that book: the start may wait for none of them.
func TestTheNextMainConversationStartsWhileASupervisionMessageWaits(t *testing.T) {
	s, f, todo := newSupervisedService(t)
	putMainAway(t, s, f, "new")
	workerFinishes(t, s, f, todo.ID)
	supervisionPasses(t, s, f, 1)
	b := &s.supervise
	b.digestMu.Lock()
	b.routingMu.RLock()
	b.dedupMu.Lock()
	started := make(chan error, 1)
	go func() {
		_, err := s.startMain(context.Background(), StartParams{Text: "Where were we?"})
		started <- err
	}()
	var err error
	select {
	case err = <-started:
	case <-time.After(5 * time.Second):
		t.Error("the start waits for a digest that waits for it")
	}
	b.dedupMu.Unlock()
	b.routingMu.RUnlock()
	b.digestMu.Unlock()
	if main := s.settings(t.Context()).Main; !t.Failed() && (err != nil || supervisorOf(todoNow(s, todo.ID)) != main) {
		t.Fatalf("the start: %v; the task is %s's, the main conversation %s", err, supervisorOf(todoNow(s, todo.ID)), main)
	}
}
