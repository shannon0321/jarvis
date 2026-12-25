package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/criteria"
	"github.com/shannon0321/jarvis/server/internal/assistant/ownerfence"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// reworkOnOwnerTurn is task_review rework on a turn the owner's own message started (an owner input verified in the
// main conversation's transcript, as the action fence carries it): its kind is external_input.
func reworkOnOwnerTurn(t *testing.T, s *Service, id string, gaps ...string) string {
	t.Helper()
	raw, _ := json.Marshal(withTodo(id, reworkArgs(gaps...)))
	ctx := ownerfence.WithAction(context.Background(), ownerfence.Action{Owner: ownerfence.Input{Seq: 1, ByOwner: true}})
	res, err := s.toolTaskReview(ctx, "conv1", raw)
	if err != nil {
		t.Fatalf("rework on the owner's turn: %v", err)
	}
	return res
}

// metSinceLastRework records the to-do's first criterion met just after its latest rework: new progress since it.
func metSinceLastRework(t *testing.T, s *Service, id string) {
	t.Helper()
	if _, _, err := s.updateSupervision(context.Background(), id, func(v *Supervision) bool {
		at := time.Now().UTC()
		for _, r := range v.Reviews {
			if r.Verdict == reviewRework {
				at = r.At.Add(time.Microsecond)
			}
		}
		v.Criteria[0].State, v.Criteria[0].At = "met", &at
		return true
	}); err != nil {
		t.Fatal(err)
	}
}

// The kind of a rework is not the supervisor's to say: an unknown field is refused, so the old rework_kind input is gone.
func TestTaskReviewReworkKindIsNotAnInput(t *testing.T) {
	s, f, todo := newSupervisedService(t)
	waitsForReview(t, s, f, todo.ID, "PR ready")
	args := withTodo(todo.ID, reworkArgs("fix it"))
	args["rework"].(map[string]any)["rework_kind"] = "external_input"
	if _, err := reviewErr(s, todo.ID, args); err == nil || !strings.Contains(err.Error(), "rework_kind") {
		t.Fatalf("rework_kind was taken: %v", err)
	}
	if v := todoNow(s, todo.ID).Supervision; v.Round != 0 || len(v.Reviews) != 0 {
		t.Fatalf("a refused rework changed the ledger: %+v", v)
	}
}

// Two reworks of the same unsolved thing are the cap: the third is refused, naming what to do instead, and the ledger is
// left as it was. An escalation then goes through.
func TestTaskReviewStalledReworkCap(t *testing.T) {
	s, f, todo := newSupervisedService(t)
	for i := 0; i < 2; i++ {
		waitsForReview(t, s, f, todo.ID, "still working")
		res := reviewVerb(t, s, todo.ID, reworkArgs("missing item"))
		want := fmt.Sprintf("Rework round %d (repeated_error; stalled %d of 2)", i+1, i+1)
		if !strings.Contains(res, want) {
			t.Fatalf("round %d: unexpected result %q, want %q", i+1, res, want)
		}
		v := todoNow(s, todo.ID).Supervision
		if v.Round != i+1 || v.StalledReworkRounds != i+1 || stalledReworkRounds(v) != i+1 {
			t.Fatalf("round %d: round=%d stalled=%d derived=%d", i+1, v.Round, v.StalledReworkRounds, stalledReworkRounds(v))
		}
		if last := v.Reviews[len(v.Reviews)-1]; last.ReworkKind != "repeated_error" || last.StalledReworkRounds != i+1 || last.Note != "missing item" {
			t.Fatalf("round %d review: %+v", i+1, last)
		}
	}
	waitsForReview(t, s, f, todo.ID, "still missing item")
	if _, err := reviewErr(s, todo.ID, reworkArgs("still failing")); err == nil || !strings.Contains(err.Error(), "sent back 2 times") ||
		!strings.Contains(err.Error(), "ask the owner") || !strings.Contains(err.Error(), "accept it as it is") {
		t.Fatalf("3rd stalled rework: %v", err)
	}
	if v := todoNow(s, todo.ID).Supervision; v.State != reviewPending || v.Round != 2 || stalledReworkRounds(v) != 2 {
		t.Fatalf("refused rework mutated supervision: %+v", v)
	}

}

// A rework's kind is derived: the owner's own turn is external_input (no stalled round), a criterion recorded met since
// the previous rework is substantive_new (the stalled count restarts), anything else repeated_error.
func TestTaskReviewExternalInputAndSubstantiveNewReset(t *testing.T) {
	s, f, todo := newSupervisedService(t)

	// 1st stalled rework -> round=1, stalled=1.
	waitsForReview(t, s, f, todo.ID, "first attempt")
	reviewVerb(t, s, todo.ID, reworkArgs("same test failure"))
	if v := todoNow(s, todo.ID).Supervision; v.Round != 1 || stalledReworkRounds(v) != 1 {
		t.Fatalf("after 1 repeated_error: %+v", v)
	}

	// Three reworks on the owner's own turns (PR comments, merge conflicts): round climbs to 4, stalled stays at 1.
	for i := 1; i <= 3; i++ {
		waitsForReview(t, s, f, todo.ID, "addressed external review")
		res := reworkOnOwnerTurn(t, s, todo.ID, "new PR comment")
		if want := fmt.Sprintf("Rework round %d (external_input; stalled 1 of 2)", 1+i); !strings.Contains(res, want) {
			t.Fatalf("external_input #%d: unexpected reply %q, want %q", i, res, want)
		}
		v := todoNow(s, todo.ID).Supervision
		if v.Round != 1+i || stalledReworkRounds(v) != 1 || v.Reviews[len(v.Reviews)-1].ReworkKind != "external_input" {
			t.Fatalf("external_input #%d: round=%d stalled=%d", i, v.Round, stalledReworkRounds(v))
		}
	}
	sent := sentToAgent(f)
	if last := sent[len(sent)-1]; !strings.Contains(last, "rework round 4)") {
		t.Fatalf("expected agent prompt to show the current round, got %q", last)
	}

	// 2nd stalled rework -> round=5, stalled=2.
	waitsForReview(t, s, f, todo.ID, "done")
	res := reviewVerb(t, s, todo.ID, reworkArgs("minor edge case"))
	if !strings.Contains(res, "Rework round 5 (repeated_error; stalled 2 of 2)") {
		t.Fatalf("2nd stalled rework reply: %q", res)
	}
	if v := todoNow(s, todo.ID).Supervision; v.Round != 5 || stalledReworkRounds(v) != 2 {
		t.Fatalf("after 2nd stalled rework: %+v", v)
	}

	// Now stalled==2: another stalled rework is REFUSED.
	waitsForReview(t, s, f, todo.ID, "done")
	if _, err := reviewErr(s, todo.ID, reworkArgs("still broken")); err == nil || !strings.Contains(err.Error(), "sent back 2 times") {
		t.Fatalf("expected stalled refusal at stalled=2, got %v", err)
	}

	// But a rework on the owner's turn is STILL allowed even when stalled==2 (keeps stalled at 2).
	res = reworkOnOwnerTurn(t, s, todo.ID, "upstream merge conflict")
	if !strings.Contains(res, "Rework round 6 (external_input; stalled 2 of 2)") {
		t.Fatalf("external_input at stalled=2 reply: %q", res)
	}
	if v := todoNow(s, todo.ID).Supervision; v.Round != 6 || stalledReworkRounds(v) != 2 {
		t.Fatalf("after external_input at stalled=2: %+v", v)
	}

	// A criterion recorded met since the previous rework: substantive_new resets consecutive stalled rounds to 0.
	waitsForReview(t, s, f, todo.ID, "rebased cleanly")
	metSinceLastRework(t, s, todo.ID)
	res = reviewVerb(t, s, todo.ID, reworkArgs("prior fix landed; new auth bypass found"))
	if !strings.Contains(res, "Rework round 7 (substantive_new; stalled 0 of 2)") {
		t.Fatalf("substantive_new reply: %q", res)
	}
	if v := todoNow(s, todo.ID).Supervision; v.Round != 7 || v.StalledReworkRounds != 0 || stalledReworkRounds(v) != 0 {
		t.Fatalf("substantive_new did not reset stalled counter: %+v", v)
	}

	// After the reset, 2 new stalled reworks are allowed (rounds 8 and 9, stalled 1 and 2), and a 3rd is refused again.
	for i := 1; i <= 2; i++ {
		waitsForReview(t, s, f, todo.ID, "fixed")
		reviewVerb(t, s, todo.ID, reworkArgs("new failure"))
		if v := todoNow(s, todo.ID).Supervision; v.Round != 7+i || stalledReworkRounds(v) != i {
			t.Fatalf("post-reset stalled #%d: round=%d stalled=%d", i, v.Round, stalledReworkRounds(v))
		}
	}
	waitsForReview(t, s, f, todo.ID, "still failing")
	if _, err := reviewErr(s, todo.ID, reworkArgs("nitpick")); err == nil || !strings.Contains(err.Error(), "sent back 2 times") {
		t.Fatalf("expected 3rd post-reset stalled rework refusal, got %v", err)
	}
}

func TestTaskReviewOwnerAndNewProgressCanReworkPastTen(t *testing.T) {
	s, f, todo := newSupervisedService(t)
	for range 2 {
		waitsForReview(t, s, f, todo.ID, "still working")
		reviewVerb(t, s, todo.ID, reworkArgs("same failure"))
	}
	for round := 3; round <= 11; round++ {
		waitsForReview(t, s, f, todo.ID, "iteration done")
		reworkOnOwnerTurn(t, s, todo.ID, "new owner request")
	}
	if v := todoNow(s, todo.ID).Supervision; v.Round != 11 || stalledReworkRounds(v) != 2 || v.LastReview().ReworkKind != reworkExternalInput {
		t.Fatalf("owner's 11th rework: %+v", v)
	}

	waitsForReview(t, s, f, todo.ID, "iteration done")
	metSinceLastRework(t, s, todo.ID)
	reviewVerb(t, s, todo.ID, reworkArgs("remaining criterion"))
	if v := todoNow(s, todo.ID).Supervision; v.Round != 12 || stalledReworkRounds(v) != 0 || v.LastReview().ReworkKind != reworkSubstantiveNew {
		t.Fatalf("12th rework with new progress: %+v", v)
	}
}

func TestSupervisionReloadReconstructsStalledReworkRounds(t *testing.T) {
	now := time.Now().UTC()

	// 1. Persisted external_input after 1 stalled round restores stalled=1.
	v1 := &Supervision{
		Supervisor:          "conv1",
		Round:               2,
		StalledReworkRounds: 1,
		Reviews: []TaskReview{
			{At: now.Add(-2 * time.Minute), Verdict: reviewRework, Round: 1, ReworkKind: "repeated_error", StalledReworkRounds: 1},
			{At: now.Add(-time.Minute), Verdict: reviewRework, Round: 2, ReworkKind: reworkExternalInput, StalledReworkRounds: 1},
		},
	}
	if got := supervisionFromRow(v1.Row("todo_1")); got.StalledReworkRounds != 1 || stalledReworkRounds(got) != 1 {
		t.Fatalf("reload external_input: got %+v", got)
	}

	// 2. Persisted substantive_new restores stalled=0.
	v2 := &Supervision{
		Supervisor:          "conv1",
		Round:               3,
		StalledReworkRounds: 0,
		Reviews: []TaskReview{
			{At: now.Add(-3 * time.Minute), Verdict: reviewRework, Round: 1, ReworkKind: "repeated_error", StalledReworkRounds: 1},
			{At: now.Add(-2 * time.Minute), Verdict: reviewRework, Round: 2, ReworkKind: "low_roi_edge", StalledReworkRounds: 2},
			{At: now.Add(-time.Minute), Verdict: reviewRework, Round: 3, ReworkKind: reworkSubstantiveNew, StalledReworkRounds: 0},
		},
	}
	if got := supervisionFromRow(v2.Row("todo_2")); got.StalledReworkRounds != 0 || stalledReworkRounds(got) != 0 {
		t.Fatalf("reload substantive_new: got %+v", got)
	}

	// 3. Legacy row written before two-track accounting (empty ReworkKind and 0 StalledReworkRounds) restores stalled=Round.
	legacy := &Supervision{
		Supervisor: "conv1",
		Round:      2,
		Reviews: []TaskReview{
			{At: now.Add(-2 * time.Minute), Verdict: reviewRework, Round: 1, Note: "legacy 1"},
			{At: now.Add(-time.Minute), Verdict: reviewRework, Round: 2, Note: "legacy 2"},
		},
	}
	if got := supervisionFromRow(legacy.Row("todo_3")); got.StalledReworkRounds != 2 || stalledReworkRounds(got) != 2 {
		t.Fatalf("reload legacy reviews: got %+v", got)
	}

	// 4. Legacy row with Round>0 and no rework reviews restores stalled=Round.
	synthetic := &Supervision{Supervisor: "conv1", Round: 2}
	if got := supervisionFromRow(synthetic.Row("todo_4")); got.StalledReworkRounds != 2 || stalledReworkRounds(got) != 2 {
		t.Fatalf("reload synthetic round: got %+v", got)
	}

	// 5. After a terminal accepted review and startSupervisionRound reset, counters are 0.
	s, _, todo := newSupervisedService(t)
	ctx := context.Background()
	if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool {
		v.State, v.Round, v.StalledReworkRounds = reviewAccepted, 2, 2
		v.Reviews = append(v.Reviews, TaskReview{At: now, Verdict: reviewAccepted, Note: "done"})
		return true
	}); err != nil {
		t.Fatal(err)
	}
	s.startSupervisionRound(ctx, todo.ID)
	if v := todoNow(s, todo.ID).Supervision; v.Round != 0 || v.StalledReworkRounds != 0 || stalledReworkRounds(v) != 0 {
		t.Fatalf("startSupervisionRound did not reset stalled counter: %+v", v)
	}
}

func TestTaskLeaderReworkKindTwoTrackCap(t *testing.T) {
	s, f := newQuietService(t)
	startTaskLeader(t, s, f)
	w := planWorker(t, s, f, map[string]any{"title": "multi-round worker"})
	review := func(args map[string]any) proto.ToolResult {
		t.Helper()
		raw, _ := json.Marshal(withTodo(w.ID, args))
		return s.mcpCall(context.Background(), "box", "s1", "task_review", raw, false)
	}

	// A rework_kind is no input of the leader's either.
	bad := reworkArgs("x")
	bad["rework"].(map[string]any)["rework_kind"] = "external_input"
	if res := review(bad); !res.IsError {
		t.Fatalf("expected error for a rework_kind: %+v", res)
	}

	// The first rework is a stalled one; the next three, each after a criterion was recorded met, are new progress and
	// do not hit the 2-round stalled cap.
	for i := 1; i <= 4; i++ {
		if i > 1 {
			metSinceLastRework(t, s, w.ID)
		}
		if res := review(reworkArgs("PR feedback")); res.IsError {
			t.Fatalf("leader rework #%d failed: %+v", i, res)
		}
	}
	if v := todoNow(s, w.ID).Supervision; v.Round != 4 || stalledReworkRounds(v) != 0 {
		t.Fatalf("leader after 3 substantive_new: %+v", v)
	}

	// Two stalled reworks succeed. The next is refused: it can be escalated to the owner instead.
	for i := 1; i <= 2; i++ {
		if res := review(reworkArgs("same error")); res.IsError {
			t.Fatalf("leader repeated_error #%d failed: %+v", i, res)
		}
	}
	res := review(reworkArgs("nitpick"))
	if !res.IsError || !strings.Contains(res.Content[0].Text, "sent back 2 times") {
		t.Fatalf("leader 3rd stalled rework: %+v", res)
	}
	if v := todoNow(s, w.ID).Supervision; v.State != reviewRework || v.Round != 6 {
		t.Fatalf("leader after 3rd stalled rework: %+v", v)
	}
}

// A worker that claims the same criterion again after every rework gives no new evidence: the stalled rounds go on
// counting and the cap holds.
func TestAWorkersOwnClaimDoesNotRestartTheStalledRounds(t *testing.T) {
	s, f, todo := newSupervisedService(t)
	claim := func() {
		t.Helper()
		if _, ok, err := s.updateSupervision(t.Context(), todo.ID, func(v *Supervision) bool {
			v.Criteria = criteria.ApplyReports(v.DoneWhen, v.Criteria, []criteria.Report{{Number: 1, State: "met", Evidence: "done"}},
				time.Now().UTC(), criteria.ByAgent+"server/w1")
			return true
		}); err != nil || !ok {
			t.Fatalf("claim: %t %v", ok, err)
		}
	}
	for range maxReworkRounds {
		waitsForReview(t, s, f, todo.ID, "done")
		claim()
		reviewVerb(t, s, todo.ID, reworkArgs("the first criterion does not hold"))
	}
	waitsForReview(t, s, f, todo.ID, "done")
	claim()
	if _, err := reviewErr(s, todo.ID, reworkArgs("the first criterion does not hold")); err == nil || !strings.Contains(err.Error(), "sent back 2 times") {
		t.Fatalf("a repeated claim counted as progress: %v", err)
	}
}
