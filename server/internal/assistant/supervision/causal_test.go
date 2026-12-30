package supervision

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// TestAStopIsToldOncePerWorkerTurnAcrossTheAuditedPairs replays the second wake of each audited pair of supervision
// runs less than two minutes apart, and the shapes beside them that must still be told.
func TestAStopIsToldOncePerWorkerTurnAcrossTheAuditedPairs(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	first := CausalTurn(&proto.TurnState{ID: "turn-a"}, start)
	laterStretch := CausalTurn(&proto.TurnState{ID: "turn-a", Open: true}, start.Add(4*time.Minute))
	next := CausalTurn(&proto.TurnState{ID: "turn-b"}, start.Add(6*time.Minute))
	verdictAt := start.Add(2 * time.Minute)
	stop := func(turn string, edit ...func(*Signal)) Signal {
		g := Signal{Todo: "todo-alpha", Kind: "worker_stopped", Session: "worker-1", WorkerTurn: turn, At: start.Add(3 * time.Minute)}
		for _, e := range edit {
			e(&g)
		}
		return g
	}
	cover := func(verdict string) Coverage {
		return Coverage{Session: "worker-1", Turn: first, Told: true, Verdict: verdict, At: verdictAt}
	}
	untold := cover("parked")
	untold.Told = false
	for _, c := range []struct {
		name    string
		state   string
		park    *TaskReview
		covered Coverage
		stop    Signal
		stale   bool
	}{
		// The conversation above closes the to-do on an escalated question while the stop wakes its supervisor Agent.
		{"cross-tier close", "accepted", nil, cover("accepted"), stop(first), true},
		// The supervisor's rework already answered the turn whose end then arrives.
		{"escalation plus pre-rework stop", "rework", nil, cover("rework"), stop(first), true},
		// The stop receipt arrives after an early done-report wake the supervisor already ruled on.
		{"stop receipt in two waves", "", nil, cover("parked"), stop(first, func(g *Signal) {
			g.ReportSaid, g.ReportAt = "Done: the fixture builds.", start.Add(time.Minute)
		}), true},
		// A wait issued while the worker finishes its turn arms a check and parks nothing.
		{"wait while the worker finishes", "", nil, cover("parked"), stop(first), true},
		{"wait on a parked worker before its stop", "parked", &TaskReview{Verdict: "parked", At: start.Add(4 * time.Minute)}, Coverage{}, stop(first), true},
		{"a later stretch of the same native turn", "", nil, cover("parked"), stop(laterStretch), false},
		{"the turn after a rework", "rework", nil, cover("rework"), stop(next), false},
		{"another member's stop", "", nil, cover("parked"), stop(first, func(g *Signal) { g.Session = "worker-2" }), false},
		{"a done report made after the wait", "", nil, cover("parked"), stop(first, func(g *Signal) {
			g.ReportSaid, g.ReportAt = "Done.", verdictAt.Add(time.Second)
		}), false},
		{"a hand-off result is never covered", "", nil, cover("rework"), stop(first, func(g *Signal) { g.Handoff = true }), false},
		{"a stop from an older build has no coordinate", "", nil, cover("parked"), stop(""), false},
		// A wait made before anything of the turn reached a supervisor: its stop is the turn's first notice.
		{"a wait before the turn was told", "", nil, untold, stop(first), false},
		{"an acceptance that was reopened covers nothing", "", nil, cover("accepted"), stop(first), false},
	} {
		if got := StaleStop(c.state, c.park, c.covered, c.stop); got != c.stale {
			t.Errorf("%s: stale = %v, want %v", c.name, got, c.stale)
		}
	}
}

func TestAStopRaisedBeforeAnUnrelatedEpochAdvanceStillReachesItsSupervisor(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	var c Control
	c.Advance(0, at)
	g := Signal{Todo: "todo-alpha", Kind: "worker_stopped", Session: "worker-1", WorkerTurn: CausalTurn(&proto.TurnState{ID: "turn-a"}, at), At: at}
	c.Advance(c.Epoch, at.Add(time.Minute)) // a check armed or a gate changed: nothing about this turn
	if !g.MatchesControl(c.Epoch, Running, nil, time.Time{}) || StaleStop("", nil, c.Covered, g) {
		t.Fatal("the only notice of the stop was dropped by an unrelated epoch advance")
	}
}

func TestCoverageIsKeptInTheControlDocument(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	var c Control
	c.Cover(Coverage{Session: "worker-1", Turn: "turn-a"}, "rework", at)
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	var back Control
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if back.Clone().Covered != (Coverage{Session: "worker-1", Turn: "turn-a", Verdict: "rework", At: at}) {
		t.Fatalf("coverage = %+v from %s", back.Covered, raw)
	}
	if raw, _ := json.Marshal(Control{}); string(raw) != "{}" {
		t.Fatalf("an empty control document grew: %s", raw)
	}
}

func TestTheCausalTurnKeepsTheStretchOfAClosedTurn(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	open := CausalTurn(&proto.TurnState{ID: "turn-a", Open: true}, at)
	closed := CausalTurn(&proto.TurnState{ID: "turn-a"}, at)
	if open != closed || open == "turn-a" || !SameWorkerTurn(open, "turn-a") {
		t.Fatalf("open %q and closed %q must name one stretch of turn-a", open, closed)
	}
	if CausalTurn(&proto.TurnState{ID: "turn-a"}, at.Add(time.Second)) == closed {
		t.Fatal("a later stretch of the same native turn kept its coordinate")
	}
	if CausalTurn(nil, at) == "" {
		t.Fatal("a node without turn facets has no coordinate")
	}
}

func TestTheToldTurnIsTheLastDeliveredOneOfAnOpenToDo(t *testing.T) {
	t.Parallel()
	var told ToldTurns
	told.Note(Signal{Todo: "todo-alpha", Kind: "worker_input", WorkerTurn: "turn-a"})
	told.Note(Signal{Todo: "todo-alpha", Kind: "check_due"})
	told.Note(Signal{Todo: "todo-beta", Kind: "worker_stopped", WorkerTurn: "turn-b"})
	if told.Turn("todo-alpha") != "turn-a" || told.Turn("todo-beta") != "turn-b" {
		t.Fatalf("alpha %q beta %q", told.Turn("todo-alpha"), told.Turn("todo-beta"))
	}
	told.Keep(func(id string) bool { return id == "todo-alpha" })
	if told.Turn("todo-alpha") != "turn-a" || told.Turn("todo-beta") != "" {
		t.Fatal("a closed to-do's turn was kept, or an open one's lost")
	}
}

func TestOnlyWhatALaterReviewActedOnIsSuperseded(t *testing.T) {
	t.Parallel()
	reviewed := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	before, after := reviewed.Add(-time.Second), reviewed.Add(time.Second)
	stop, turn := Signal{Kind: "worker_stopped", At: before}, Signal{Kind: "worker_fault", FaultKind: "turn_error", At: before}
	stall, progress := Signal{Kind: "worker_fault", FaultKind: FaultTaskStalled, At: before}, Signal{Kind: "worker_input", Report: "progress", At: before}
	question := Signal{Kind: "worker_input", Report: "question", At: before}
	for _, c := range []struct {
		g       Signal
		verdict string
		parked  bool
		want    bool
	}{
		{stop, "rework", false, true}, {turn, "rework", false, true}, {progress, "accepted", false, true}, {stall, "rework", false, true},
		{question, "rework", false, false}, {Signal{Kind: "worker_input", Report: "blocked", At: before}, "rework", false, false},
		{Signal{Kind: "worker_stopped", At: before, Handoff: true}, "rework", false, false},
		{turn, "parked", true, true}, {progress, "parked", true, true}, {stall, "parked", false, true},
		{stop, "parked", true, false}, {turn, "parked", false, false}, {stop, "parked", false, false},
		{Signal{Kind: "worker_fault", FaultKind: "start_failed", At: before}, "rework", false, false},
		{Signal{Kind: "worker_fault", FaultKind: "session_gone", At: before}, "rework", false, false},
		{Signal{Kind: "check_due", At: before}, "rework", false, false},
		{Signal{Kind: "worker_stopped", At: after}, "rework", false, false},
		{Signal{Kind: "worker_stopped"}, "rework", false, false},
	} {
		if got := Superseded(c.g, &TaskReview{At: reviewed, Verdict: c.verdict}, c.parked); got != c.want {
			t.Errorf("%+v after %s (parked %v): %v", c.g, c.verdict, c.parked, got)
		}
	}
	if Superseded(stop, nil, false) {
		t.Error("superseded with no review")
	}
}

func TestReworkCannotSupersedeAnotherMembersOccurrence(t *testing.T) {
	t.Parallel()
	at := time.Unix(100, 0)
	r := &TaskReview{At: at, Verdict: "rework", WorkerTurn: "first", Handoff: &TaskHandoff{Machine: "host", Session: "a"}}
	covered := Coverage{At: at, Verdict: "rework", Turn: "first", Session: "a"}
	for _, g := range []Signal{
		{Kind: "worker_stopped", Session: "b", WorkerTurn: "first"},
		{Kind: "worker_fault", Session: "b", FaultKind: "turn_error"},
		{Kind: "worker_stopped", Session: "a", WorkerTurn: "second"},
	} {
		g.At = at.Add(-time.Second)
		if Superseded(g, r, false) || StaleStop("rework", nil, covered, g) {
			t.Errorf("discarded uncovered occurrence: %+v", g)
		}
	}
}
