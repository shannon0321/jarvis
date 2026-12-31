package assistant

import (
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// toldOfTurn is a supervisor Agent (box/s1) with one worker that ended turn-a, once the message about that end reached
// the supervisor. begin starts the worker's next turn, as its node reports it.
func toldOfTurn(t *testing.T) (s *Service, worker Todo, begin func(turn string)) {
	t.Helper()
	s, f := newQuietService(t)
	devs := newFleetDevs()
	devs.add("box", "Box")
	s.devs = devs
	startTaskLeader(t, s, f)
	worker = planWorker(t, s, f, nil)
	session := worker.Agents[0].SessionID
	list := func(status, turn string) {
		rows := []proto.Session{{SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusIdle},
			{SessionID: session, MachineID: "box", Cwd: "/code/app", Agent: "codex", Status: status, LastText: "The layout is done.",
				UpdatedAt: time.Now(), Facets: &proto.SessionFacets{Turn: &proto.TurnState{ID: turn, Open: status == proto.StatusWorking}}}}
		f.setSessions("box", rows...)
		devs.setSessions("box", rows)
	}
	begin = func(turn string) {
		list(proto.StatusWorking, turn)
		s.taskWorking(t.Context(), "box", session)
	}
	begin("turn-a")
	list(proto.StatusDone, "turn-a")
	s.taskTurnEnded(t.Context(), "box", session)
	waitFor(t, "the supervisor to be told of the turn", func() bool { return s.supervise.toldTurns.Last(worker.ID).Turn != "" })
	return s, worker, begin
}

// verdictTurnOf is the one verdict_turn event of to-do id.
func verdictTurnOf(t *testing.T, s *Service, id string) map[string]any {
	t.Helper()
	got := eventsOf(testEvents(s), supervision.VerdictTurnEvent)[id]
	if len(got) != 1 {
		t.Fatalf("%d verdict_turn events: %v", len(got), got)
	}
	return got[0]
}

func TestAVerdictRecordsWhetherItsWorkerMovedOn(t *testing.T) {
	for _, c := range []struct {
		name     string
		before   func(t *testing.T, s *Service, worker Todo, begin func(string)) // what happens while the supervisor thinks
		outcome  string
		answered bool
	}{
		{"on the turn it was told of", func(*testing.T, *Service, Todo, func(string)) {}, supervision.VerdictCurrent, false},
		{"after the worker started another turn", func(_ *testing.T, _ *Service, _ Todo, begin func(string)) { begin("turn-b") },
			supervision.VerdictSuperseded, false},
		{"after its own message started one", func(t *testing.T, s *Service, worker Todo, begin func(string)) {
			if res := leaderCall(s, "agent_send", map[string]any{"todo_id": worker.ID, "text": "Run the tests first."}); res.IsError {
				t.Fatalf("send: %s", resultText(res))
			}
			begin("turn-b")
		}, supervision.VerdictSuperseded, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, worker, begin := toldOfTurn(t)
			c.before(t, s, worker, begin)
			if res := leaderWaitOn(s, worker.ID); res.IsError {
				t.Fatalf("the verdict was refused: %s", resultText(res))
			}
			got := verdictTurnOf(t, s, worker.ID)
			if got["outcome"] != c.outcome || got["answered"] != c.answered || got["act"] != reviewParked || got["by"] != "s1" ||
				got["engine"] != "codex" || got["named"] != true || got["signal"] != sigWorkerStopped {
				t.Fatalf("event %v", got)
			}
			if (got["told"] == got["current"]) != (c.outcome == supervision.VerdictCurrent) {
				t.Fatalf("told %v, current %v", got["told"], got["current"])
			}
			// it only observes: the wait is in the ledger either way
			if v := todoNow(s, worker.ID).Supervision; v.NextCheckAt == nil {
				t.Fatalf("the wait was not recorded: %+v", v)
			}
		})
	}
}

// A supervisor's blocked report speaks of its worker as a verdict does, and still reaches the conversation above.
func TestABlockedReportRecordsWhetherItsWorkerMovedOn(t *testing.T) {
	s, worker, begin := toldOfTurn(t)
	begin("turn-b")
	if res := leaderCall(s, "report_to_supervisor", map[string]any{"kind": upReportBlocked, "text": "The worker waits for a credential."}); res.IsError {
		t.Fatal(resultText(res))
	}
	got := verdictTurnOf(t, s, worker.ID)
	if got["outcome"] != supervision.VerdictSuperseded || got["act"] != upReportBlocked || got["working"] != true {
		t.Fatalf("event %v", got)
	}
	root, _, ok := s.leaderTask(t.Context(), "box", "s1")
	if v := todoNow(s, worker.ID).Supervision; !ok || v.Escalation == nil || root.Supervision.Escalation != nil {
		t.Fatalf("the report did not open its escalation on the one to-do it can be about: %+v", v)
	}
}

// A verdict the main conversation gives is not a supervisor Agent's: it reads the task as it is, and nothing is recorded.
func TestAMainVerdictRecordsNoWorkerTurn(t *testing.T) {
	s, _, todo := newSupervisedService(t)
	workerReportedDone(t, s, todo.ID)
	if _, err := runJSON(t, s, "conv1", "task_review", acceptByNumbers(todo.ID, 1, 2)); err != nil {
		t.Fatal(err)
	}
	if got := eventsOf(testEvents(s), supervision.VerdictTurnEvent); len(got) != 0 {
		t.Fatalf("events %v", got)
	}
}
