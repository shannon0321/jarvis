package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/autosupervise"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// adoptedRequest is autoRequest after the first review: the supervisor Agent s2 supervises the to-do for conv1.
func adoptedRequest(t *testing.T) (*Service, *fakeHub, Todo) {
	t.Helper()
	s, f, todo := autoRequest(t)
	reviewWaits(t, s, todo.ID)
	waitFor(t, "the supervisor Agent", func() bool { cur, _ := s.todoNow(todo.ID); return isMemberSupervised(cur) })
	listAutoAgents(s, f)
	return s, f, todo
}

// replaceMain makes conv2 the main conversation and conv1 a former one, as the owner's "new main conversation" does.
func replaceMain(t *testing.T, s *Service, f *fakeHub) {
	t.Helper()
	setSettings(t, s, func(v *Settings) {
		v.Main = "conv2"
		v.Former = []FormerMain{{MachineID: "server", SessionID: "conv1", Until: time.Now()}}
	})
	f.setSessions("server",
		proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle},
		proto.Session{SessionID: "conv2", MachineID: "server", Assistant: true, Status: proto.StatusIdle})
}

func TestTheHandoverOfTheMainConversationMovesTheConversationAbove(t *testing.T) {
	s, f, todo := adoptedRequest(t)
	replaceMain(t, s, f)
	ctx := context.Background()
	s.handOverMainTasks(ctx, "conv1", "conv2")
	cur, _ := s.todoNow(todo.ID)
	if cur.Supervision.Above != "conv2" || !isMemberSupervised(cur) {
		t.Fatalf("after the handover: above %q, supervision %+v", cur.Supervision.Above, cur.Supervision)
	}
}

func TestAFormerMainConversationIsNotTheConversationAbove(t *testing.T) {
	s, f, todo := adoptedRequest(t)
	replaceMain(t, s, f) // no handover ran: the ledger still names conv1
	ctx := context.Background()
	cur, _ := s.todoNow(todo.ID)
	if got := s.conversationAbove(ctx, cur); got != "conv2" {
		t.Fatalf("the conversation above is %q, want the main conversation conv2", got)
	}
	s.signal(superviseSignal{Todo: todo.ID, Kind: sigWorkerInput, Report: upReportQuestion, SupervisorUp: true, To: s.conversationAbove(ctx, cur), Key: "escalated@2", Detail: "Which branch?"})
	waitFor(t, "the decision in the current main conversation", func() bool { return len(f.noticesTo("conv2")) == 1 })
	if got := f.noticesTo("conv1"); len(got) != 0 {
		t.Fatalf("the replaced conversation was told: %q", got)
	}
}

// routine raises a routine review signal for to-do id under a key of its own.
func routine(t *testing.T, s *Service, id, key string) {
	t.Helper()
	if _, _, err := s.updateSupervision(context.Background(), id, func(v *Supervision) bool { v.State = reviewPending; return true }); err != nil {
		t.Fatal(err)
	}
	s.signal(superviseSignal{Todo: id, Kind: sigWorkerStopped, Key: key})
}

// activeSupervisorRows are the supervisor Agent rows of the to-dos that are still on a to-do.
func activeSupervisorRows(s *Service) int {
	n := 0
	for _, t := range s.todosOf(context.Background(), "*") {
		if _, ok := todoSupervisorAgent(t); ok {
			n++
		}
	}
	return n
}

// A to-do the main conversation supervises that no Agent works on has nothing to adopt: no supervisor Agent is started,
// the signal goes to the main conversation as before and no cooldown starts.
func TestNothingToAdoptStartsNoSupervisorAndNoCooldown(t *testing.T) {
	s, f, todo := autoRequest(t)
	ctx := context.Background()
	cur, _ := s.todoNow(todo.ID)
	if err := s.releaseStoppedAgents(ctx, todo.ID, cur.Agents); err != nil {
		t.Fatal(err)
	}
	reviewWaits(t, s, todo.ID)
	waitFor(t, "the signal in the main conversation", func() bool { return len(f.notices()) == 1 })
	if activeSupervisorRows(s) != 0 || f.agentCount() != 1 {
		t.Fatalf("a supervisor Agent was started for nothing: %d rows, %d starts", activeSupervisorRows(s), f.agentCount())
	}
	if s.autoGate().Cooling(todo.ID) {
		t.Fatal("a cooldown started although nothing failed")
	}
	if cur, _ = s.todoNow(todo.ID); cur.Supervision.Supervisor != "conv1" {
		t.Fatalf("ledger moved: %+v", cur.Supervision)
	}
}

// A start whose ledger move then takes nothing leaves no supervisor row and no running supervisor behind.
func TestAStartWhoseLedgerMoveFailedLeavesNoSupervisorRow(t *testing.T) {
	s, f, todo := autoRequest(t)
	f.mu.Lock()
	f.onStart = func(*fakeHub, map[string]any) { // another transfer wins while the supervisor starts
		todoEdit := s.todos.Edit()
		todoEdit.Item(todo.ID).Supervision.Supervisor = "conv9"
		todoEdit.Close()
	}
	f.mu.Unlock()
	if err := s.attachSupervisor(todo.ID, todo.ID, "conv1"); err == nil {
		t.Fatal("the attach reported success with nothing moved")
	}
	if activeSupervisorRows(s) != 0 {
		t.Fatal("a supervisor row stays on a to-do whose ledger was not moved")
	}
	waitFor(t, "the supervisor Agent to be stopped", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return slices.Contains(f.stopped, "s2") || slices.Contains(f.retired, "s2")
	})
}

func TestTheWayBackWhenTheOwnerRemovedTheSupervisor(t *testing.T) {
	s, f, todo := adoptedRequest(t)
	ctx := context.Background()
	lead, _ := supervisorAgentOf(s, todo.ID)
	if err := s.releaseStoppedAgents(ctx, todo.ID, []TodoAgent{lead}); err != nil {
		t.Fatal(err)
	}
	s.rehomeLeaderlessWorkers(ctx)
	cur, _ := s.todoNow(todo.ID)
	v := cur.Supervision
	if v.Supervisor != "conv1" || v.SupervisorSource != autosupervise.Explicit || v.Above != "" || isMemberSupervised(cur) {
		t.Fatalf("the ledger did not return: %+v", v)
	}
	gone := func() int { return strings.Count(strings.Join(f.notices(), "\n"), "Its supervisor Agent s2 is gone") }
	waitFor(t, "the notice", func() bool { s.sendDigest(ctx); return gone() == 1 })
	s.rehomeLeaderlessWorkers(ctx)
	s.sendDigest(ctx)
	// A routine signal goes to the main conversation and starts no new supervisor.
	if gone() != 1 || s.superviseAuto(ctx, s.settings(ctx), superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "review@2"}) || f.agentCount() != 2 || activeSupervisorRows(s) != 0 {
		t.Fatalf("a new supervisor was started after the owner removed it: %d starts", f.agentCount())
	}
}

// A supervisor session that stops is tried once (the message resumes it); when the node refuses, the to-do returns to the
// conversation above and a new supervisor may start after the cooldown.
func TestAStoppedSupervisorReturnsTheTodoAfterTheOneTry(t *testing.T) {
	s, f, todo := adoptedRequest(t)
	clock := time.Now()
	s.supervise.autoNow = func() time.Time { return clock }
	lead, _ := supervisorAgentOf(s, todo.ID)
	f.mu.Lock()
	for i, session := range f.sessions[lead.MachineID] {
		if session.SessionID == lead.SessionID {
			session.Status = proto.StatusInterrupted
			session.Capabilities = &proto.SessionCapabilities{Read: true, Terminal: true}
			f.sessions[lead.MachineID][i] = session
		}
	}
	f.failSend = &rpc.Error{Code: proto.CodeAgentStopped, Message: "stopped", Data: json.RawMessage(`{"delivered":"none"}`)}
	f.mu.Unlock()
	routine(t, s, todo.ID, "review@7")
	waitFor(t, "the ledger to return", func() bool { cur, _ := s.todoNow(todo.ID); return cur.Supervision.Supervisor == "conv1" })
	cur, _ := s.todoNow(todo.ID)
	if cur.Supervision.SupervisorSource == autosupervise.Explicit || cur.Supervision.Above != "" {
		t.Fatalf("a stopped supervisor is no owner's removal: %+v", cur.Supervision)
	}
	f.mu.Lock()
	f.failSend = nil
	f.mu.Unlock()
	if !s.autoGate().Cooling(todo.ID) {
		t.Fatal("no cooldown after the supervisor stopped")
	}
	waitFor(t, "the one notice", func() bool { s.sendDigest(context.Background()); return len(f.notices()) >= 1 })
	if got := len(sendsTo(f, lead.MachineID, lead.SessionID)); got != 1 {
		t.Fatalf("the stopped supervisor was sent %d messages, want the one try", got)
	}
	clock = clock.Add(autosupervise.Cooldown + time.Second)
	s.signal(superviseSignal{Todo: todo.ID, Kind: sigCheckDue, Key: "overdue@7", Minutes: 90})
	waitFor(t, "a new supervisor after the cooldown", func() bool { l, ok := supervisorAgentOf(s, todo.ID); return ok && l.SessionID != lead.SessionID })
}

func TestAnUnobservedSupervisorRetainsItsTasks(t *testing.T) {
	s, f, todo := adoptedRequest(t)
	ctx := context.Background()
	lead, _ := supervisorAgentOf(s, todo.ID)
	hideListedAgent(f, lead)
	for i := range autosupervise.UnlistedMost + 2 {
		routine(t, s, todo.ID, "review@"+string(rune('a'+i)))
		s.sendDigest(ctx)
		if cur, _ := s.todoNow(todo.ID); cur.Supervision.Supervisor != leaderRef(lead.MachineID, lead.SessionID) {
			t.Fatal("an incomplete inventory reassigned the supervisor")
		}
	}
}

// A mismatch between the two attach errors: another start of the request in the way waits a minute, not thirty.
func TestAnotherStartInTheWayWaitsOneMinute(t *testing.T) {
	s, _, todo := autoRequest(t)
	clock := time.Now()
	s.supervise.autoNow = func() time.Time { return clock }
	st, ok := s.claimTaskStart(todo.ID)
	if !ok {
		t.Fatal("no start claimed")
	}
	defer s.endTaskStart(todo.ID, st, proto.Session{})
	if !s.superviseAuto(context.Background(), s.settings(context.Background()), superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "r"}) {
		t.Fatal("the signal was not held")
	}
	waitFor(t, "the retry wait", func() bool { return s.autoGate().Cooling(todo.ID) })
	clock = clock.Add(autosupervise.RetryAfter + time.Second)
	if s.autoGate().Cooling(todo.ID) {
		t.Fatal("still cooling after a minute")
	}
}

// What the supervisor's bound of workers does not take stays with the main conversation, with no cooldown.
func TestTheBoundOfWorkersStartsNoCooldown(t *testing.T) {
	s, f, todo := adoptedRequest(t)
	ctx := context.Background()
	lead, _ := supervisorAgentOf(s, todo.ID)
	ref := leaderRef(lead.MachineID, lead.SessionID)
	mk := func(title, sup string) Todo {
		p, err := s.createTodo(ctx, title, "x", "conv1", "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.editTodo(ctx, p.ID, db.TodoEdit{PartOf: &todo.ID}); err != nil {
			t.Fatal(err)
		}
		if err := s.superviseTodo(ctx, p.ID, sup, []string{"done"}, 0); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for i := range leaderWorkersMost {
		mk("piece "+string(rune('a'+i)), ref)
	}
	over := mk("one too many", "conv1")
	if s.superviseAuto(ctx, s.settings(ctx), superviseSignal{Todo: over.ID, Kind: sigWorkerStopped, Key: "r"}) {
		t.Fatal("a signal waits for a supervisor that has no room for it")
	}
	if s.autoGate().Cooling(todo.ID) || f.agentCount() != 2 {
		t.Fatalf("cooling %v, %d starts", s.autoGate().Cooling(todo.ID), f.agentCount())
	}
}

// The main conversation took a to-do back (or the owner removed its supervisor): no supervisor starts by itself.
func TestAToDoTheMainConversationTookBackGetsNoNewSupervisor(t *testing.T) {
	s, f, todo := autoRequest(t)
	ctx := context.Background()
	if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool { v.SupervisorSource = autosupervise.Explicit; return true }); err != nil {
		t.Fatal(err)
	}
	reviewWaits(t, s, todo.ID)
	waitFor(t, "the signal in the main conversation", func() bool { return len(f.notices()) == 1 })
	if f.agentCount() != 1 || s.autoGate().Cooling(todo.ID) {
		t.Fatalf("a supervisor was attempted: %d starts", f.agentCount())
	}
}

// The conversation above may park the to-do its supervisor Agent supervises.

// A supervisor Agent is not started on an entry that cannot carry the Persona tools (a terminal entry): the start fails.
func TestNoSupervisorStartsOnATerminalEntry(t *testing.T) {
	s, f, h := taskHandoffTestFixture(t, "codex")
	f.launcherList[0].Harness = &proto.HarnessCapabilities{}
	ctx := context.Background()
	h.info["server"] = proto.NodeInfo{OS: "linux", Executable: "/opt/task tools/persona-node"}
	setSettings(t, s, func(v *Settings) { v.Main = "conv1" })
	root, err := s.createTodo(ctx, "terminal", "x", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.superviseTodo(ctx, root.ID, "conv1", []string{"done"}, 0); err != nil {
		t.Fatal(err)
	}
	wantSupervisors(t, s)
	if err := s.linkTodoAgent(ctx, root.ID, "box", "w1", "work", "/code/app", "claude"); err != nil {
		t.Fatal(err)
	}
	err = s.attachSupervisor(root.ID, root.ID, "conv1")
	if err == nil || !strings.Contains(err.Error(), "does not support the supervisor role") {
		t.Fatalf("attach on a terminal entry: %v", err)
	}
	if f.agentCount() != 0 || activeSupervisorRows(s) != 0 {
		t.Fatalf("a supervisor started on a terminal entry: %d starts", f.agentCount())
	}
	if wait, _ := autosupervise.Cooling(err, false); wait != autosupervise.Cooldown {
		t.Fatalf("a failed start waits %s, want the cooldown", wait)
	}
}

// Regathering the queued signals of an adopted to-do leaves a message already queued to the main conversation with the
// delivery flag its remaining signals say, and the decision that shared a message with it is regathered.
func TestRegatheringAdoptedSignalsKeepsTheDirectFlagRight(t *testing.T) {
	s, f := newQuietService(t)
	s.supervise.digestMu.Lock() // the regathered decision is due at once, whatever the timings: it stays pending while the test looks
	defer s.supervise.digestMu.Unlock()
	ctx := context.Background()
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusWorking})
	mk := func(title string) Todo {
		td, err := s.createTodo(ctx, title, "Check", "conv1", "")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.superviseTodo(ctx, td.ID, "conv1", []string{"Verified"}, 0); err != nil {
			t.Fatal(err)
		}
		return td
	}
	adopted, other := mk("adopted"), mk("other")
	routineOf := superviseSignal{Todo: adopted.ID, Kind: sigWorkerStopped, Key: "stalled", Minutes: 50, At: time.Now()}
	routineOther := superviseSignal{Todo: other.ID, Kind: sigWorkerStopped, Key: "stalled", Minutes: 50, At: time.Now()}
	decide := superviseSignal{Todo: other.ID, Kind: sigWorkerInput, Report: upReportQuestion, SupervisorUp: true, To: "conv1", Key: "decide@1", Unreachable: true, Detail: "its supervisor is gone", At: time.Now()}
	queue := func(text string, flag bool, list ...superviseSignal) {
		if _, err := s.queueRelayDurable("conv1", relayMsg{From: superviseTool, Tool: superviseTool, Text: text, SentUp: flag, At: time.Now(), Signals: encodeDigestSignals(list)}); err != nil {
			t.Fatal(err)
		}
	}
	queue("only routine", false, routineOf)
	queue("decision and the adopted one's", true, decide, routineOf)
	queue("decision and a routine of another", true, decide, routineOther)
	s.rehomeQueuedSupervision(ctx, "conv1", "", map[string]bool{adopted.ID: true}, s.todosOf(ctx, "*"), "")
	for _, m := range queuedRelays(s, "conv1") {
		list, _ := decodeDigestSignals(m.Signals)
		if strings.Contains(m.Signals, adopted.ID) || m.SentUp != sentUp(list) {
			t.Errorf("queued %q: signals %s, direct %v", m.Text, m.Signals, m.SentUp)
		}
	}
	s.supervise.mu.Lock()
	_, regathered := s.supervise.Pending[decide.id()]
	s.supervise.mu.Unlock()
	if !regathered {
		t.Fatal("the decision that shared a message with the adopted to-do's signal was lost")
	}
	if q := queuedRelays(s, "conv1"); len(q) != 1 || !q[0].SentUp {
		t.Fatalf("the message with a decision and another's routine signal: %+v", q)
	}
}

// A manager restart after a supervisor's session started and before its row was linked leaves a session that no to-do
// holds: the next signal starts one new supervisor (once), adopts, and later signals start no other.
func TestARestartBeforeTheSupervisorWasLinkedStartsOneNewSupervisor(t *testing.T) {
	s, f, todo := autoRequest(t)
	f.mu.Lock()
	f.sessions["box"] = append(f.sessions["box"], proto.Session{SessionID: "lost1", MachineID: "box", Agent: "claude", Status: proto.StatusIdle, UpdatedAt: time.Now()})
	f.mu.Unlock()
	reviewWaits(t, s, todo.ID)
	waitFor(t, "the new supervisor", func() bool { cur, _ := s.todoNow(todo.ID); return isMemberSupervised(cur) })
	routine(t, s, todo.ID, "review@again")
	s.sendDigest(context.Background())
	if f.agentCount() != 2 || activeSupervisorRows(s) != 1 {
		t.Fatalf("%d Agents started, %d supervisor rows", f.agentCount(), activeSupervisorRows(s))
	}
}
