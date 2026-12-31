package assistant

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// acceptEveryCriterion is a task_review accept with one proof per current criterion of the to-do.
func acceptEveryCriterion(todo Todo) map[string]any {
	var evidence []map[string]any
	if todo.Supervision != nil {
		for i, criterion := range todo.Supervision.DoneWhen {
			evidence = append(evidence, map[string]any{"criterion": i + 1, "proof": "verified: " + criterion})
		}
	}
	return map[string]any{"todo_id": todo.ID, "accept": map[string]any{"evidence": evidence}}
}

// reworkOneGap is a task_review rework with a single gap.
func reworkOneGap(todoID, gap string) map[string]any {
	return map[string]any{"todo_id": todoID, "rework": map[string]any{"gaps": []string{gap}}}
}

// reworkVerb is a rework with a single gap and no to-do (the caller names it).
func reworkVerb(gap string) map[string]any {
	return map[string]any{"rework": map[string]any{"gaps": []string{gap}}}
}

func TestCriteriaLegacyAndReordering(t *testing.T) {
	v := supervisionFromRow(managerstore.TodoSupervisionRow{DoneWhen: []string{"build", "test"}, Reviews: json.RawMessage("[]")})
	if len(v.Criteria) != 2 || v.Criteria[0].State != "pending" || v.Criteria[0].At != nil || v.Criteria[0].By != "" {
		t.Fatalf("legacy criteria: %+v", v.Criteria)
	}
	at := time.Now().UTC()
	applyReviewChecks(v, []ReviewCheck{{Criterion: "test", Met: true, Evidence: "go test: PASS"}}, at, "supervisor:main")
	v.DoneWhen = []string{"test", "deploy", "build"}
	v = v.Clone()
	if v.Criteria[0].Criterion != "test" || v.Criteria[0].State != "met" || v.Criteria[0].Evidence != "go test: PASS" ||
		!v.Criteria[0].At.Equal(at) || v.Criteria[1].State != "pending" || v.Criteria[2].State != "pending" {
		t.Fatalf("reordered criteria: %+v", v.Criteria)
	}
	copy := v.Clone()
	copy.Criteria[0].Evidence = "changed clone"
	*copy.Criteria[0].At = at.Add(time.Hour)
	if v.Criteria[0].Evidence != "go test: PASS" || !v.Criteria[0].At.Equal(at) {
		t.Fatal("clone aliases the ledger")
	}
}

func TestCriteriaReportRejectsChangedTask(t *testing.T) {
	s, f, todo := newSupervisedService(t)
	agentTurn(s, f, proto.StatusWorking, "", 0)
	ctx := context.Background()
	s.superviseTodo(ctx, todo.ID, "conv1", []string{"new first criterion", "new second criterion"}, 0)
	err := s.recordCriterionReports(ctx, todo, "box", "s1", []criterionReport{{Number: 1, State: "met", Evidence: "old first criterion"}}, time.Now())
	if err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("stale report: %v", err)
	}
	for _, c := range todoNow(s, todo.ID).Supervision.Criteria {
		if c.State != "pending" || c.At != nil {
			t.Fatalf("stale evidence applied to a new criterion: %+v", c)
		}
	}
}

func TestCriteriaReportAndReview(t *testing.T) {
	for _, stored := range []bool{false, true} {
		name := "memory"
		if stored {
			name = "postgres"
		}
		t.Run(name, func(t *testing.T) {
			var st Store
			if stored {
				st = todoTestDB(t)
			}
			s, f, todo := newSupervisedServiceOn(t, st)
			agentTurn(s, f, proto.StatusWorking, "", 0)
			ctx := context.Background()
			now := time.Now().UTC()
			report := func(criteria string) error {
				_, err := s.reportToSupervisor(ctx, "box", "s1", json.RawMessage(
					`{"kind":"progress","text":"逐条核对","criteria":`+criteria+`}`), now)
				return err
			}
			if err := report(`[{"number":2,"state":"met","evidence":"two screenshots attached"}]`); err != nil {
				t.Fatal(err)
			}
			cur := todoNow(s, todo.ID)
			if cur.DoneAt != nil || cur.Supervision.State != "" || len(cur.Supervision.Reviews) != 0 {
				t.Fatal("an agent report accepted the task")
			}
			c := cur.Supervision.Criteria
			if c[0].State != "pending" || c[1].State != "met" || c[1].By != "agent:box/s1" || !c[1].At.Equal(now) {
				t.Fatalf("reported criteria: %+v", c)
			}
			if len(f.notices()) != 0 {
				t.Fatal("a progress report woke the supervisor")
			}
			if _, err := s.reportToSupervisor(ctx, "box", "s1",
				json.RawMessage(`{"kind":"blocked","text":"Need a deployment decision"}`), now); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the blocked input reaches the supervisor", func() bool {
				return strings.Contains(strings.Join(f.notices(), "\n"), "Need a deployment decision")
			})
			if got := todoNow(s, todo.ID).Supervision.Criteria[1]; got.Evidence != "two screenshots attached" {
				t.Fatalf("the input changed earlier criterion evidence: %+v", got)
			}
			// A review changes only what it checked, including a later correction to an agent's report: the owner's
			// supervisor marks the second criterion not met, as the hub does when a declared check fails.
			if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool {
				applyReviewChecks(v, []ReviewCheck{{Criterion: v.DoneWhen[1], Evidence: "dark screenshot missing"}}, time.Now().UTC(), "supervisor:conv1")
				return true
			}); err != nil {
				t.Fatal(err)
			}
			c = todoNow(s, todo.ID).Supervision.Criteria
			if c[0].State != "pending" || c[1].State != "not_met" || c[1].Evidence != "dark screenshot missing" ||
				c[1].By != "supervisor:conv1" || c[1].At == nil {
				t.Fatalf("review criteria: %+v", c)
			}
			if err := report(`[{"number":1,"state":"met","evidence":"PR merged"},{"number":2,"state":"pending"}]`); err != nil {
				t.Fatal(err)
			}
			c = todoNow(s, todo.ID).Supervision.Criteria
			if c[0].State != "met" || c[1].State != "pending" || c[1].Evidence != "" {
				t.Fatalf("reset: %+v", c)
			}
			if got, err := runJSON(t, s, "conv1", "todo_get", map[string]any{"id": todo.ID}); err != nil ||
				!strings.Contains(got, "1. [met]") || !strings.Contains(got, "agent:box/s1") || !strings.Contains(got, "PR merged") {
				t.Fatalf("assistant read: %s, %v", got, err)
			}
			// All updates in a malformed batch are refused, without a partial write.
			for _, bad := range []string{
				`[{"number":0,"state":"met","evidence":"x"}]`,
				`[{"number":3,"state":"met","evidence":"x"}]`,
				`[{"number":1,"state":"met","evidence":" "}]`,
				`[{"number":1,"state":"wrong","evidence":"x"}]`,
				`[{"number":1,"state":"pending"},{"number":1,"state":"met","evidence":"x"}]`,
				`[{"number":1,"state":"pending"},{"number":2,"state":"met"}]`,
			} {
				if err := report(bad); err == nil {
					t.Fatalf("accepted %s", bad)
				}
				if got := todoNow(s, todo.ID).Supervision.Criteria; !reflect.DeepEqual(got, c) {
					t.Fatalf("invalid report changed criteria: %+v", got)
				}
			}
			if stored {
				reloadTodos(t, s)
				if got := todoNow(s, todo.ID).Supervision.Criteria; !reflect.DeepEqual(got, c) {
					t.Fatalf("restart lost criteria: %+v", got)
				}
			}
			e := &todoEnv{t: t, s: s, f: f}
			if got := e.get(todo.ID); got == nil || !reflect.DeepEqual(got.Supervision.Criteria, c) {
				t.Fatalf("todo API lost criteria: %+v", got)
			}
			workerReportedDone(t, s, todo.ID)
			// Main still supplies independent proof of every current criterion.
			_, err := runJSON(t, s, "conv1", "task_review", map[string]any{
				"todo_id": todo.ID, "accept": map[string]any{"evidence": []map[string]any{
					{"criterion": 1, "proof": "PR merged"},
					{"criterion": 2, "proof": "both screenshots verified"},
				}},
			})
			if err != nil {
				t.Fatal(err)
			}
			got := e.get(todo.ID)
			if got.DoneAt == nil || got.Supervision.Criteria[0].Evidence != "PR merged" || got.Supervision.Criteria[1].State != "met" ||
				got.Supervision.Criteria[1].By != "supervisor:conv1" {
				t.Fatalf("final review: %+v", got)
			}
			payload, _ := json.Marshal(map[string]any{"id": got.ID, "supervision": got.Supervision})
			t.Logf("todo response fields: %s", payload)
		})
	}
}

// An ordinary accept proves every current criterion in this call. Invalid evidence writes no review,
// criterion state, brief result or completion; close and a task without criteria keep their old behavior.
func TestAcceptedReviewRequiresCompleteCurrentCriteria(t *testing.T) {
	for _, stored := range []bool{false, true} {
		name := "memory"
		if stored {
			name = "postgres"
		}
		t.Run(name, func(t *testing.T) {
			var st Store
			if stored {
				st = todoTestDB(t)
			}
			s, _, todo := newSupervisedServiceOn(t, st)
			before := todoNow(s, todo.ID)
			proof := func(n int, text string) map[string]any { return map[string]any{"criterion": n, "proof": text} }
			for _, tc := range []struct {
				name     string
				evidence []map[string]any
				want     string
			}{
				{name: "no evidence", evidence: []map[string]any{}, want: "criterion 1 (\"PR 合并到 master\") has no proof"},
				{name: "missing current criterion", evidence: []map[string]any{proof(1, "ok")}, want: "has no proof"},
				{name: "duplicate proof", evidence: []map[string]any{proof(1, "ok"), proof(1, "again"), proof(2, "ok")}, want: "more than one proof"},
				{name: "unknown criterion number", evidence: []map[string]any{proof(1, "ok"), proof(2, "ok"), proof(3, "old")}, want: "done_when has 2 criteria"},
				{name: "number zero", evidence: []map[string]any{proof(1, "ok"), proof(2, "ok"), proof(0, "blank")}, want: "accept.evidence[2]"},
				{name: "blank proof", evidence: []map[string]any{proof(1, "ok"), proof(2, " \n\t")}, want: "accept.evidence[1]"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					res, err := reviewErr(s, todo.ID, map[string]any{"accept": map[string]any{"evidence": tc.evidence}})
					if err == nil || !strings.Contains(err.Error(), tc.want) {
						t.Fatalf("accepted invalid evidence: %s, %v", res, err)
					}
					after := todoNow(s, todo.ID)
					if after.DoneAt != nil || !reflect.DeepEqual(after.Supervision, before.Supervision) {
						t.Fatalf("a refused review wrote the task or ledger: before %+v, after %+v", before.Supervision, after.Supervision)
					}
					if brief, ok := s.briefOfTodo(todo.ID); ok && brief.Result != nil {
						t.Fatalf("a refused review wrote the brief result: %+v", brief.Result)
					}
				})
			}
			workerReportedDone(t, s, todo.ID)
			if res, err := reviewErr(s, todo.ID, acceptEveryCriterion(before)); err != nil ||
				!strings.Contains(res, "accepted and closed") || todoNow(s, todo.ID).DoneAt == nil {
				t.Fatalf("complete acceptance: %s, %v", res, err)
			}

			ctx := context.Background()
			newTask := func(title string, criteria []string) Todo {
				t.Helper()
				created, err := s.createTaskTodo(ctx, title, "", "conv1", "", "")
				if err != nil {
					t.Fatal(err)
				}
				s.superviseTodo(ctx, created.ID, "conv1", criteria, 0)
				return todoNow(s, created.ID)
			}
			cannot := newTask("Check the deliverable", []string{"Provide the missing evidence"})
			reason := "The required evidence is unavailable"
			if res, err := reviewErr(s, cannot.ID, closeTaskArgs("cannot", reason)); err != nil ||
				!strings.Contains(res, reason) || strings.Contains(res, "accepted") {
				t.Fatalf("outcome cannot: %s, %v", res, err)
			}
			closed := todoNow(s, cannot.ID)
			if closed.DoneAt == nil || closed.DoneBy != managerstore.DoneByCancelled || closed.DoneReason != reason ||
				closed.ReviewState() != reviewCancelled {
				t.Fatalf("close cannot was recorded as a different result: %+v", closed)
			}
			if ask, ok := s.askCopy(cannot.ID); !ok || ask.Outcome != outcomeCannot || ask.Reason != reason || ask.BySupervisor {
				t.Fatalf("close cannot conclusion = %+v, exists = %v", ask, ok)
			}
			cancelled := newTask("cancelled", []string{"first", "second"})
			if res, err := reviewErr(s, cancelled.ID, map[string]any{"close": map[string]any{"outcome": "unwanted", "why": "not needed"}}); err != nil ||
				!strings.Contains(res, "cancelled and closed") || !todoNow(s, cancelled.ID).Cancelled() {
				t.Fatalf("cancelled: %s, %v", res, err)
			}
			plain := newTask("no criteria", nil)
			// No criteria, so no evidence can name one: only the hub's own acceptance takes it.
			if res, err := s.review(ctx, "conv1", reviewRequest{TodoID: plain.ID, Verdict: reviewAccepted, Outcome: outcomeDone}); err != nil ||
				!strings.Contains(res, "accepted and closed") || todoNow(s, plain.ID).DoneAt == nil {
				t.Fatalf("no done_when: %s, %v", res, err)
			}
		})
	}
}

// Proofs are matched to the criteria left by a scope change, not the brief's or an earlier ledger's list.
func TestAcceptedReviewUsesCurrentCriteriaAfterScopeChange(t *testing.T) {
	s, _, todo := newSupervisedService(t)
	ctx := context.Background()
	if _, err := s.applyScope(ctx, todo, scopeChange{By: "conv1", Why: "the scope changed",
		DoneWhen: []string{"current build passes"}}); err != nil {
		t.Fatal(err)
	}
	if res, err := reviewErr(s, todo.ID, acceptEveryCriterion(todo)); err == nil ||
		!strings.Contains(err.Error(), "done_when has 1 criteria") {
		t.Fatalf("accepted the superseded criteria: %s, %v", res, err)
	}
	current := todoNow(s, todo.ID)
	if current.DoneAt != nil || len(current.Supervision.Reviews) != 0 {
		t.Fatalf("the stale acceptance wrote the task: %+v %+v", current, current.Supervision)
	}
	workerReportedDone(t, s, todo.ID)
	if res, err := reviewErr(s, todo.ID, acceptEveryCriterion(current)); err != nil ||
		!strings.Contains(res, "accepted and closed") {
		t.Fatalf("accepted the current criteria: %s, %v", res, err)
	}
}
