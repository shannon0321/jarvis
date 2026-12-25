package assistant

import (
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/askroute"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A question its holder leaves unanswered reaches the owner well before the card runs out.
func TestAHeldQuestionReachesTheOwnerInTime(t *testing.T) {
	s, f, id := leaderDecisionFixture(t)
	worker, _ := workerAgent(todoNow(s, id))
	ix := askOn("ix_unanswered", "What cadence?", false, "Hourly", "Daily")
	ix.MachineID, ix.SessionID = worker.MachineID, worker.SessionID
	s.fleet.mu.Lock()
	s.ixMapLocked()[ix.ID] = &pending{ix: ix, done: make(chan proto.Resolution, 1)}
	s.fleet.mu.Unlock()
	if !s.routeAsk(t.Context(), ix) {
		t.Fatal("question was not routed")
	}
	at := time.Now()
	s.escalateHeldAsks(at.Add(askroute.HolderWait - time.Minute))
	if card, _ := s.pendingIx(ix.ID); !card.SupervisorPending || len(f.pushed()) != 0 {
		t.Fatalf("its holder did not get its time: %+v", card)
	}
	s.escalateHeldAsks(at.Add(askroute.HolderWait + time.Second))
	card, ok := s.pendingIx(ix.ID)
	if !ok || card.SupervisorPending || card.Delegating {
		t.Fatalf("the question is still hidden: %+v", card)
	}
	waitFor(t, "the owner to be told", func() bool { return len(f.pushed()) == 1 })
	s.escalateHeldAsks(at.Add(2 * askroute.HolderWait))
	if n := len(f.pushed()); n != 1 {
		t.Fatalf("told %d times", n)
	}
	if askroute.HolderWait > s.notifyTimings().hookTimeout()/2 {
		t.Fatal("the owner is asked too late for the card's own time")
	}
}

// The to-do's view (which the web's rail, names in the chat and task window read), Main's board and the Agent's row name
// the owner only once the card was handed to them, however Main goes about clearing it meanwhile.
func TestAHeldQuestionIsTheOwnersMoveOnlyOnceHandedOver(t *testing.T) {
	ft := newFleetTest(t)
	s := ft.s
	setSettings(t, s, func(v *Settings) { v.Main, v.MachineID = supervisorQuestionMain, "mac" })
	putTodo(s, Todo{ID: "managed", Title: "Release the service", Origin: supervisorQuestionMain, CreatedAt: time.Now().Add(-time.Hour),
		Supervision: &Supervision{Supervisor: supervisorQuestionMain, State: "working"},
		Agents:      []TodoAgent{{MachineID: "mac", SessionID: supervisorQuestionWorker, Source: sourceWorker}}})
	rows := []proto.Session{{SessionID: supervisorQuestionMain, Assistant: true, Status: proto.StatusIdle},
		{SessionID: supervisorQuestionWorker, Status: proto.StatusBlocked, State: proto.StateNeedsYou}}
	ft.d.setSessions("mac", rows)
	ft.f.setSessions("mac", rows...)
	ix := testNativeQuestion(t, "mac", supervisorQuestionWorker, "", askUserArgs)
	done := startSupervisorQuestion(t, ft, ix)

	check := func(when, section, actor string) {
		t.Helper()
		view := listedTodos(t, s)["managed"]["view"].(map[string]any)
		if view["section"] != section || view["next_actor"] != actor {
			t.Errorf("%s: the view says %v, %v; want %s, %s", when, view["section"], view["next_actor"], section, actor)
		}
		board := s.mainBoardRows(t.Context())
		if len(board) != 1 || board[0].Actor != actor {
			t.Errorf("%s: Main's board says %+v; want %s", when, board, actor)
		}
		worker := []proto.Session{rows[1]}
		worker[0].MachineID = "mac"
		s.projectOwnerAttention("mac", worker, true)
		if asks := worker[0].State == proto.StateNeedsYou; asks {
			t.Errorf("%s: the Agent's own row asks the owner: %+v", when, worker[0])
		}
	}
	check("held by Main", assistantwire.TodoListSectionWorking, assistantwire.TodoNextActorMain)

	if _, _, err := s.updateSupervision(t.Context(), "managed", func(v *Supervision) bool {
		v.State, v.Parked = reviewParked, &Parked{Reason: "Another Agent confirms it", Until: time.Now().Add(time.Hour), WaitingOn: parkExternalEvent}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	check("held while another Agent clears it", assistantwire.TodoListSectionWorking, assistantwire.TodoNextActorMain)

	if rung := s.ringAsks("managed", []string{ix.ID}, &proto.Delegate{Reason: "Only you can confirm it"}, escalation{}); len(rung) != 1 {
		t.Fatalf("handed over %d cards", len(rung))
	}
	check("handed to the owner", assistantwire.TodoListSectionNeedsYou, assistantwire.TodoNextActorOwner)

	if err := s.resolveAnswer(t.Context(), ix.ID, proto.Resolution{Dismiss: true}, true, nil, nil); err != nil {
		t.Fatal(err)
	}
	nativeQuestionResult(t, done)
}

// Passing a question on gives the next holder its own time.
func TestAForwardedQuestionStartsItsTimeAgain(t *testing.T) {
	s, _, id := leaderDecisionFixture(t)
	worker, _ := workerAgent(todoNow(s, id))
	ix := askOn("ix_forwarded", "What cadence?", false, "Hourly", "Daily")
	ix.MachineID, ix.SessionID = worker.MachineID, worker.SessionID
	p := &pending{ix: ix, done: make(chan proto.Resolution, 1)}
	s.fleet.mu.Lock()
	s.ixMapLocked()[ix.ID] = p
	s.fleet.mu.Unlock()
	if !s.routeAsk(t.Context(), ix) {
		t.Fatal("question was not routed")
	}
	s.fleet.mu.Lock()
	from := p.route.to
	p.route.since = time.Now().Add(-2 * askroute.HolderWait)
	s.fleet.mu.Unlock()
	s.forwardAsks(id, from, "conv1", []string{ix.ID}, "Yours", "Hourly")
	s.escalateHeldAsks(time.Now())
	if card, _ := s.pendingIx(ix.ID); !card.SupervisorPending {
		t.Fatal("the next holder got no time to answer")
	}
}

// agents_list says whom a card waits for: the user, or the conversation that holds it before they see it.
func TestAgentsListSaysWhoHoldsACard(t *testing.T) {
	s, _, id := leaderDecisionFixture(t)
	worker, _ := workerAgent(todoNow(s, id))
	main := s.settings(t.Context()).Main
	ix := askOn("ix_held", "What cadence?", false, "Hourly", "Daily")
	ix.MachineID, ix.SessionID = worker.MachineID, worker.SessionID
	p := &pending{ix: ix, done: make(chan proto.Resolution, 1)}
	s.fleet.mu.Lock()
	s.ixMapLocked()[ix.ID] = p
	s.fleet.mu.Unlock()
	if got := s.cardHolder(t.Context(), ix.ID); got != "waiting for you" {
		t.Fatalf("an unrouted card: %q", got)
	}
	s.fleet.mu.Lock()
	p.route = &askRoute{todo: id, to: "box/s1"}
	s.fleet.mu.Unlock()
	if got := s.cardHolder(t.Context(), ix.ID); !strings.Contains(got, "held by its supervisor") {
		t.Fatalf("held by the supervisor: %q", got)
	}
	s.fleet.mu.Lock()
	p.route.to = main
	s.fleet.mu.Unlock()
	if got := s.cardHolder(t.Context(), ix.ID); main == "" || !strings.Contains(got, "held by Main") {
		t.Fatalf("held by Main (%q): %q", main, got)
	}
	permission := proto.Interaction{Kind: proto.IxPermission, ToolName: "Bash", Summary: "rm -rf build", Reason: "deletes files"}
	if got := permissionSummary(permission); got != "permission needed for Bash: rm -rf build (why it asks: deletes files)" {
		t.Fatalf("summary = %q", got)
	}
	if got := permissionSummary(proto.Interaction{Kind: proto.IxPermission, ToolName: "Bash"}); got != "permission needed for Bash" {
		t.Fatalf("a card without a summary = %q", got)
	}
}
