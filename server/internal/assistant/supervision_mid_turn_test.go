package assistant

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/rollover"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// midTurnNodes are computers whose nodes take a supervision message into a running turn (nodeproto.SupervisionMidTurn)
// when announced is set.
type midTurnNodes struct {
	*fleetDevs
	announced bool
}

func (d midTurnNodes) NodeAnnounced(_, capability string) bool {
	return d.announced && capability == nodeproto.SupervisionMidTurn
}

const midTurnMain = "main-0000-0000"

// midTurnService is the assistant on a computer whose main conversation runs a turn, with a supervised to-do of that
// conversation; announced says whether the computer's node takes supervision mid-turn.
func midTurnService(t *testing.T, announced bool) (*Service, *fakeHub, midTurnNodes, Todo) {
	t.Helper()
	f := spaceHub()
	f.devices[0].Online = true
	f.known[midTurnMain] = true
	s := newServiceOn(t, f, nil)
	d := midTurnNodes{newFleetDevs(), announced}
	d.add("server", "server")
	s.devs = d
	setMainRunning(d, true)
	setSettings(t, s, func(v *Settings) { v.MachineID, v.Main = "server", midTurnMain })
	presenceTimes(&s.relays, 0, 0)
	ownerTurnTimes(&s.relays, 0, 0)
	stopHolds(t, s)
	s.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour}
	todo, err := s.createTodo(context.Background(), "Fix the login crash", "", midTurnMain, "")
	if err != nil {
		t.Fatal(err)
	}
	s.superviseTodo(context.Background(), todo.ID, midTurnMain, nil, 0)
	return s, f, d, todoNow(s, todo.ID)
}

func setMainRunning(d midTurnNodes, running bool) {
	status := proto.StatusIdle
	if running {
		status = proto.StatusWorking
	}
	d.setSessions("server", []proto.Session{{SessionID: midTurnMain, Assistant: true, Status: status}})
}

func mainSessions(d midTurnNodes) []proto.Session {
	list, _ := d.Sessions("server")
	return list
}

// queueForMain queues a supervision message carrying g for the main conversation, as deliverDigest does while its turn
// runs.
func queueForMain(t *testing.T, s *Service, g superviseSignal) {
	t.Helper()
	list := []superviseSignal{g}
	msg := relayMsg{Tool: superviseTool, Text: "📋 Supervision report", At: time.Now()}
	if !s.queueDigest(midTurnMain, msg, list) {
		t.Fatal("the digest was not queued")
	}
}

func mainSends(f *fakeHub) []map[string]any { return assistantSendsTo(f, midTurnMain) }

func failMain(f *fakeHub, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failAssistant = err
}

// picked reports whether a drain took the main conversation's queue head (drainRelays marks it before its send starts).
func picked(s *Service) bool {
	s.relays.mu.Lock()
	defer s.relays.mu.Unlock()
	return s.relays.draining[midTurnMain]
}

func finished(todo Todo) superviseSignal {
	return superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "turn-1", Detail: "finished the fix", At: time.Now()}
}

// A completion report queued for the main conversation goes into its running turn when its node takes one: marked so
// (supervision_mid_turn), and without holding the pushes of that turn, which may be the owner's; a hold a supervision
// turn already has stays.
func TestACompletionReportGoesIntoTheMainConversationsRunningTurn(t *testing.T) {
	s, f, d, todo := midTurnService(t, true)
	s.holdPushes(context.Background(), midTurnMain, todo.ID)
	queueForMain(t, s, finished(todo))
	s.drainRelays("server", mainSessions(d))
	waitFor(t, "the report in the running turn", func() bool { return len(mainSends(f)) == 1 && len(queuedRelays(s, midTurnMain)) == 0 })
	send := mainSends(f)[0]
	if send[assistantwire.SupervisionMidTurnParam] != true || send[holdPushesParam] == true {
		t.Fatalf("assistant.send params = %v; want supervision_mid_turn and no push hold", send)
	}
	if !s.supervising(midTurnMain) {
		t.Fatal("a delivery into a running turn released the hold of the supervision turn it joined")
	}
}

// A running turn that does not take the report (its agent does not take input mid-turn) refuses it busy: it stays
// queued, no longer marked for the turn, so nothing is tried again during it, and it goes in the ordinary way once the
// turn ends.
func TestATurnThatRefusesTheReportGetsItWhenItEnds(t *testing.T) {
	s, f, d, todo := midTurnService(t, true)
	var tries atomic.Int32
	f.mu.Lock()
	f.onAssistantSend = func(*fakeHub, map[string]any) { tries.Add(1) }
	f.mu.Unlock()
	failMain(f, &rpc.Error{Code: assistantwire.CodeConversationBusy, Data: json.RawMessage(`{"delivered":"none"}`)})
	queueForMain(t, s, finished(todo))
	s.drainRelays("server", mainSessions(d))
	waitFor(t, "the refused try", func() bool { return tries.Load() == 1 && !picked(s) })
	if got := queuedRelays(s, midTurnMain); len(got) != 1 || got[0].MidTurn {
		t.Fatalf("the refused report left the queue, or is still marked for the turn: %+v", got)
	}
	s.drainRelays("server", mainSessions(d))
	if picked(s) || tries.Load() != 1 {
		t.Fatalf("the same turn was tried again: %d tries", tries.Load())
	}
	failMain(f, nil)
	setMainRunning(d, false)
	s.drainRelays("server", mainSessions(d))
	waitFor(t, "the report after the turn", func() bool { return len(mainSends(f)) == 1 && len(queuedRelays(s, midTurnMain)) == 0 })
	if send := mainSends(f)[0]; send[assistantwire.SupervisionMidTurnParam] == true || send[holdPushesParam] != true {
		t.Fatalf("the report after the turn = %v; want an ordinary supervision message", send)
	}
}

func TestMainOnlyTakesQuestionsAndCompletionsOnCapableTurns(t *testing.T) {
	t.Run("node without the capability", func(t *testing.T) {
		s, f, d, todo := midTurnService(t, false)
		queueForMain(t, s, finished(todo))
		s.drainRelays("server", mainSessions(d))
		if picked(s) || len(mainSends(f)) != 0 {
			t.Fatal("a turn whose node does not take one got the report")
		}
	})
	t.Run("a question", func(t *testing.T) {
		s, f, d, todo := midTurnService(t, true)
		queueForMain(t, s, superviseSignal{Todo: todo.ID, Kind: sigWorkerInput, Report: upReportQuestion, Key: "q", Detail: "Which branch?", At: time.Now()})
		s.drainRelays("server", mainSessions(d))
		waitFor(t, "question steered into Main", func() bool { return len(mainSends(f)) == 1 && len(queuedRelays(s, midTurnMain)) == 0 })
	})
}

func TestMainTakesWorkerInputAndCompletionsButNotRoutineChecks(t *testing.T) {
	s, _, _, todo := midTurnService(t, true)
	ctx := context.Background()
	question := superviseSignal{Todo: todo.ID, Kind: sigWorkerInput, Report: upReportQuestion}
	for _, c := range []struct {
		to   string
		list []superviseSignal
		want bool
	}{
		{midTurnMain, []superviseSignal{finished(todo)}, true},
		{midTurnMain, []superviseSignal{{Kind: sigWorkerStopped, Session: "worker"}}, false},
		{midTurnMain, []superviseSignal{question, {Kind: sigWorkerStopped, Session: "worker"}}, false},
		{midTurnMain, []superviseSignal{{Todo: todo.ID, Kind: sigAccepted}}, true},
		{midTurnMain, []superviseSignal{question, finished(todo)}, true},
		{midTurnMain, []superviseSignal{question}, true},
		{midTurnMain, []superviseSignal{{Kind: sigWorkerInput, To: midTurnMain, Key: "card"}}, true},
		{midTurnMain, []superviseSignal{{Kind: sigCheckDue}}, false},
		{"side-conversation", []superviseSignal{question}, false},
		{"side-conversation", []superviseSignal{finished(todo)}, false},
	} {
		var msg relayMsg
		msg.setDigest(s.isMain(ctx, c.to), c.list)
		if msg.MidTurn != c.want {
			t.Errorf("mid-turn delivery for %s, %+v = %v, want %v", c.to, c.list, msg.MidTurn, c.want)
		}
	}
}

// While the conversation runs, only a native follow-up goes, and a message for its turn when the turn may take one.
func TestARunningConversationTakesAMessageForItsTurnOnlyWhenItMay(t *testing.T) {
	b := &relayBook{rollover: &rollover.Domain{}, st: relayState{Queue: map[string][]relayMsg{"conv1": {{Tool: superviseTool, Text: "routine", At: time.Now()},
		{Tool: superviseTool, Text: "finished", At: time.Now(), MidTurn: true}}}}}
	now := time.Now()
	if i, _ := b.pickLocked("conv1", now, true, false); i != -1 {
		t.Fatalf("a running turn that may take nothing took message %d", i)
	}
	if i, _ := b.pickLocked("conv1", now, true, true); i != 1 {
		t.Fatalf("picked %d, want the message for the turn", i)
	}
	if i, _ := b.pickLocked("conv1", now, false, false); i != 0 {
		t.Fatalf("between turns picked %d, want the first in rank", i)
	}
}

// The owner's own message goes before the queue (#6394): a message for the turn waits until the owner's round is seen
// working, then joins it; any other message waits for the round to end.
func TestAMessageForTheTurnJoinsTheOwnersRoundOnceItRuns(t *testing.T) {
	now := time.Now()
	b := &relayBook{rollover: &rollover.Domain{}, ownerTurns: map[string]ownerTurn{"conv1": {at: now}}, st: relayState{Spoke: map[string]time.Time{}}}
	forTurn := relayMsg{Tool: superviseTool, MidTurn: true, At: now}
	other := relayMsg{Tool: superviseTool, At: now}
	if b.holdLocked("conv1", forTurn, now) == 0 {
		t.Fatal("a message for the turn went before the owner's message was seen in")
	}
	b.ownerTurns["conv1"] = ownerTurn{at: now, working: true}
	if wait := b.holdLocked("conv1", forTurn, now); wait != 0 {
		t.Fatalf("a message for the turn waits %v once the owner's round runs", wait)
	}
	if b.holdLocked("conv1", other, now) == 0 {
		t.Fatal("another message went into the owner's round")
	}
}

func TestADigestThatFindsTheMainTurnRunningGoesIntoIt(t *testing.T) {
	s, f, _, todo := midTurnService(t, true)
	ctx := context.Background()
	question := superviseSignal{Todo: todo.ID, Kind: sigWorkerInput, Report: upReportQuestion, Key: "q", Detail: "Which branch?", At: time.Now()}
	if !s.deliverDigest(ctx, s.settings(ctx), midTurnMain, []superviseSignal{question}, "", time.Now()) {
		t.Fatal("the question was neither delivered nor queued")
	}
	waitFor(t, "the report in the running turn", func() bool { return len(mainSends(f)) == 1 && len(queuedRelays(s, midTurnMain)) == 0 })
	if send := mainSends(f)[0]; send[assistantwire.SupervisionMidTurnParam] != true {
		t.Fatalf("assistant.send params = %v; want supervision_mid_turn", send)
	}
}

func TestWorkerDecisionSkipsPresenceButPreservesOwnerAdmission(t *testing.T) {
	now := time.Now()
	b := relayBook{rollover: &rollover.Domain{}, st: relayState{Spoke: map[string]time.Time{"main": now}}}
	m := relayMsg{Tool: superviseTool, Urgent: true, MidTurn: true, At: now}
	if b.holdLocked("main", m, now) != 0 || m.rank() != relayRankDecision {
		t.Fatal("decision was held behind routine work")
	}
	b.ownerTurns = map[string]ownerTurn{"main": {at: now}}
	if b.holdLocked("main", m, now) <= 0 {
		t.Fatal("worker question overtook a pending owner input")
	}
	delete(b.ownerTurns, "main")
	m.MidTurn = false
	if b.holdLocked("main", m, now) <= 0 {
		t.Fatal("ordinary presence policy lost")
	}
}
