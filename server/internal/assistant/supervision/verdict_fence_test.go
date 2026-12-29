package supervision

import (
	"reflect"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestAVerdictSpeaksOfTheTurnItsSupervisorWasToldOf(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	first := CausalTurn(&proto.TurnState{ID: "turn-a", Open: true}, at)
	ended := CausalTurn(&proto.TurnState{ID: "turn-a"}, at)
	next := CausalTurn(&proto.TurnState{ID: "turn-b", Open: true}, at.Add(time.Minute))
	again := CausalTurn(&proto.TurnState{ID: "turn-a", Open: true}, at.Add(time.Minute))
	unnamed, unnamedNext := CausalTurn(nil, at), CausalTurn(nil, at.Add(time.Minute))
	for _, c := range []struct {
		name          string
		told, current string
		session       string
		answered      bool
		outcome       string
		stale         bool
	}{
		{"the turn still runs", first, first, "worker-1", false, VerdictCurrent, false},
		{"the turn ended meanwhile", first, ended, "worker-1", false, VerdictCurrent, false},
		{"the worker started another turn", first, next, "worker-1", false, VerdictSuperseded, true},
		{"the same native turn woke again", first, again, "worker-1", false, VerdictCurrent, false},
		{"the supervisor's own message started it", first, next, "worker-1", true, VerdictSuperseded, false},
		{"a runtime that names no turn, same stretch", unnamed, unnamed, "worker-1", false, VerdictCurrent, false},
		{"a runtime that names no turn, later stretch", unnamed, unnamedNext, "worker-1", false, VerdictSuperseded, true},
		{"told named a turn, current has none", first, unnamedNext, "worker-1", false, VerdictUntold, false},
		{"told had no turn, current names one", unnamed, next, "worker-1", false, VerdictUntold, false},
		{"told named a turn, current is empty", first, "", "worker-1", false, VerdictUntold, false},
		{"the last message named no turn", "", next, "worker-1", false, VerdictUntold, false},
		{"no single worker", first, "", "", false, VerdictNoWorker, false},
	} {
		v := VerdictTurn{Told: Told{Turn: c.told}, Current: c.current, Session: c.session, Answered: c.answered}
		if v.Outcome() != c.outcome || v.Stale() != c.stale {
			t.Errorf("%s: %s, stale %v", c.name, v.Outcome(), v.Stale())
		}
	}
}

func TestAVerdictTurnsDetailLeavesOutWhatIsNotKnown(t *testing.T) {
	t.Parallel()
	got := VerdictTurn{Told: Told{Signal: "worker_stopped", Turn: "a"}, Session: "worker-1", Current: "b", Named: true, Engine: "codex"}.Detail("todo-alpha", "lead-1", "parked")
	want := map[string]any{"todo": "todo-alpha", "act": "parked", "by": "lead-1", "outcome": VerdictSuperseded, "signal": "worker_stopped",
		"told": "a", "current": "b", "worker": "worker-1", "engine": "codex", "named": true, "working": false, "answered": false}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("detail %v", got)
	}
	if got := (VerdictTurn{}).Detail("todo-alpha", "lead-1", "blocked"); len(got) != 4 || got["outcome"] != VerdictNoWorker {
		t.Fatalf("detail without a worker: %v", got)
	}
}

func TestTheLastMessageToASupervisorIsKeptBesideTheToldTurn(t *testing.T) {
	t.Parallel()
	var told ToldTurns
	told.Answered("todo-alpha", "lead-1") // nothing was told: there is nothing to answer
	if told.Last("todo-alpha") != (Told{}) {
		t.Fatalf("an answer to nothing was kept: %+v", told.Last("todo-alpha"))
	}
	told.Note(Signal{Todo: "todo-alpha", Kind: "worker_stopped", WorkerTurn: "turn-a"})
	told.Answered("todo-alpha", "lead-1")
	told.Note(Signal{Todo: "todo-alpha", Kind: "worker_input", SupervisorUp: true}) // for the conversation above
	if got := told.Last("todo-alpha"); got != (Told{Signal: "worker_stopped", Turn: "turn-a", AnsweredBy: "lead-1"}) {
		t.Fatalf("last %+v", got)
	}
	told.Note(Signal{Todo: "todo-alpha", Kind: "check_due"})
	if got := told.Last("todo-alpha"); got != (Told{Signal: "check_due"}) || told.Turn("todo-alpha") != "turn-a" {
		t.Fatalf("after a due check: last %+v, turn %q", got, told.Turn("todo-alpha"))
	}
	told.Keep(func(string) bool { return false })
	if told.Last("todo-alpha") != (Told{}) {
		t.Fatal("a closed to-do's last message was kept")
	}
}
