package assistant

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLongCriteriaSurvivePlanningScopeAndReview(t *testing.T) {
	for _, named := range []bool{false, true} {
		s, f, _ := briefService(t, "Check the rollout")
		args := briefTask(map[string]any{"done_when": []string{strings.Repeat("Check every region. ", 240) + "Report each failure."}})
		if named {
			secretary(f)
			args["tasks"].([]map[string]any)[0]["agent"] = "sec00001"
		}
		if _, err := runJSON(t, s, "conv1", "task_plan", args); err != nil {
			t.Fatal(err)
		}
		requestTestIdle(t, s)
		task := onlyTodo(s)
		if !slices.Equal(task.Supervision.DoneWhen, args["tasks"].([]map[string]any)[0]["done_when"].([]string)) {
			t.Fatal("assignment clipped a long result")
		}
		legacy := strings.Repeat("y", 200) + "…"
		revised := strings.Repeat("Collect every failure. ", 200) + "Confirm recovery."
		if _, err := runJSON(t, s, "conv1", "todo_update", map[string]any{"id": task.ID, "why": "Cover the recovery", "done_when": []string{legacy, revised}}); err != nil {
			t.Fatal(err)
		}
		if _, err := runJSON(t, s, "conv1", "todo_get", map[string]any{"id": task.ID}); err != nil {
			t.Fatal(err)
		}
		workerReportedDone(t, s, task.ID)
		if _, err := runJSON(t, s, "conv1", "task_review", acceptByNumbers(task.ID, 1, 2)); err != nil {
			t.Fatal(err)
		}
		checks := todoNow(s, task.ID).Supervision.LastReview().Checks
		if len(checks) != 2 || checks[0].Criterion != legacy || checks[1].Criterion != revised {
			t.Fatal("review lost the original result")
		}
	}
}

// acceptByNumbers is an accept with a proof for each of the criterion numbers.
func acceptByNumbers(todoID string, numbers ...int) map[string]any {
	var evidence []map[string]any
	for _, n := range numbers {
		evidence = append(evidence, map[string]any{"criterion": n, "proof": "verified"})
	}
	return map[string]any{"todo_id": todoID, "accept": map[string]any{"evidence": evidence}}
}

func TestTaskReviewChecksByNumber(t *testing.T) {
	s, _, todo := newSupervisedService(t)
	for _, bad := range [][]int{{1, 3}, {1}, {1, 1, 2}} {
		if res, err := runJSON(t, s, "conv1", "task_review", acceptByNumbers(todo.ID, bad...)); err == nil {
			t.Fatalf("accepted %v: %s", bad, res)
		}
	}
	if cur := todoNow(s, todo.ID); cur.DoneAt != nil || len(cur.Supervision.Reviews) != 0 {
		t.Fatalf("a refused review changed the task: %+v", cur.Supervision)
	}
	workerReportedDone(t, s, todo.ID)
	res, err := runJSON(t, s, "conv1", "task_review", acceptByNumbers(todo.ID, 1, 2))
	if err != nil || !strings.Contains(res, "accepted and closed") || !strings.Contains(res, "Against its brief: 2 of 2 met.") || strings.Contains(res, "浅色 / 深色截图贴进 PR") {
		t.Fatalf("accept by number: %s %v", res, err)
	}
	cur := todoNow(s, todo.ID)
	if got := cur.Supervision.Reviews[0].Checks; got[1].Criterion != "浅色 / 深色截图贴进 PR" || got[1].Number != 0 {
		t.Fatalf("stored checks: %+v", got)
	}
}

func TestTaskScopeTakesTheWholeList(t *testing.T) {
	s, _, todo := newSupervisedService(t)
	scope := func(list ...string) (string, error) {
		return runJSON(t, s, "conv1", "todo_update", map[string]any{"id": todo.ID, "why": "clearer", "done_when": list, "effects": []string{}})
	}
	// A criterion the list keeps is untouched: the reading on criterion 2 survives a change of criterion 1.
	if _, _, err := s.updateSupervision(t.Context(), todo.ID, func(v *Supervision) bool {
		applyReviewChecks(v, []ReviewCheck{{Criterion: v.DoneWhen[1], Met: true, Evidence: "screenshots in the PR"}}, time.Now().UTC(), "supervisor:conv1")
		return true
	}); err != nil {
		t.Fatal(err)
	}
	res, err := scope("PR 合并到 master (squash)", "浅色 / 深色截图贴进 PR")
	// The answer counts the list the caller just gave instead of repeating it.
	if err != nil || !strings.Contains(res, "Criteria now: 2 criteria") || strings.Contains(res, "PR 合并到 master (squash)") {
		t.Fatalf("reword: %s %v", res, err)
	}
	v := todoNow(s, todo.ID).Supervision
	if v.DoneWhen[0] != "PR 合并到 master (squash)" || v.DoneWhen[1] != "浅色 / 深色截图贴进 PR" || v.Criteria[1].State != "met" || v.Criteria[1].Evidence != "screenshots in the PR" {
		t.Fatalf("ledger after reword: %+v", v)
	}
	// Replace the acceptance criteria.
	if res, err := scope("PR 合并到 master (squash)", "docs updated"); err != nil || !strings.Contains(res, "Criteria now: 2 criteria") {
		t.Fatalf("add/drop: %s %v", res, err)
	}
	if got := todoNow(s, todo.ID).Supervision.DoneWhen; len(got) != 2 || got[1] != "docs updated" {
		t.Fatalf("after add/drop: %v", got)
	}
	// The same list again, spacing aside: nothing changes and nothing is logged.
	b, _ := s.briefOfTodo(todo.ID)
	logged := len(b.Log)
	if res, err := scope(" PR 合并到 master (squash)", "docs  updated"); err != nil || !strings.Contains(res, "nothing logged") {
		t.Fatalf("identical list: %q %v", res, err)
	}
	if b, _ = s.briefOfTodo(todo.ID); len(b.Log) != logged {
		t.Fatalf("an identical list was logged: %d entries, was %d", len(b.Log), logged)
	}
	for _, bad := range []map[string]any{{"why": "y"}, {"done_when": []string{}, "why": "y"}, {"done_when": []string{"a", "b", "c", "d", "e", "f", "g"}, "why": "y"}, {"done_when": []string{"a"}}} {
		bad["id"] = todo.ID
		if _, err := runJSON(t, s, "conv1", "todo_update", bad); err == nil {
			t.Fatalf("took %v", bad)
		}
	}
}

// The Main Assistant edits the criteria and the Supervisor Agent reviews them by number.
func TestTaskLeaderChecksByNumberAndScopeOperations(t *testing.T) {
	s, f := newQuietService(t)
	startTaskLeader(t, s, f)
	w := planWorker(t, s, f, nil)
	before := todoNow(s, w.ID).Supervision.DoneWhen
	if _, err := runJSON(t, s, "conv1", "todo_update", map[string]any{"id": w.ID, "why": "clearer", "effects": []string{},
		"done_when": []string{before[0] + " (verified)", before[1]}}); err != nil {
		t.Fatal(err)
	}
	now := todoNow(s, w.ID).Supervision.DoneWhen
	if now[0] != before[0]+" (verified)" || now[1] != before[1] {
		t.Fatalf("criteria: %v", now)
	}
	if _, err := runJSON(t, s, "conv1", "todo_update", map[string]any{"id": w.ID, "why": "clarify", "done_when": []string{strings.Repeat("z", 4097), before[1]}}); err != nil {
		t.Fatal(err)
	}
	if res := leaderCall(s, "task_review", acceptByNumbers(w.ID, 2, 1)); !res.IsError || !strings.Contains(resultText(res), "Call todo_get") {
		t.Fatalf("review before reading the revised scope: %+v", res)
	}
	if res := leaderCall(s, "todo_get", map[string]any{"id": w.ID}); res.IsError {
		t.Fatalf("read the revised scope: %+v", res)
	}
	workerReportedDone(t, s, w.ID)
	if res := leaderCall(s, "task_review", acceptByNumbers(w.ID, 2)); !res.IsError || todoNow(s, w.ID).DoneAt != nil {
		t.Fatalf("an incomplete review: %+v", res)
	}
	if res := leaderCall(s, "task_review", acceptByNumbers(w.ID, 2, 1)); res.IsError || todoNow(s, w.ID).DoneBy != "review" {
		t.Fatalf("accept by number: %+v", res)
	}
}

func TestReviewCountsAllThreeProofsAcrossTheFullCriterionLength(t *testing.T) {
	prefix := strings.Repeat("x", 200)
	for _, list := range [][]string{{prefix + "a", "second", "third"}, {"first", prefix + strings.Repeat("b", 100), "third"}, {prefix + "a", prefix + strings.Repeat("b", 100), "third"}} {
		fx := newAttachedSupervisorFixture(t, list...)
		id := fx.todo.ID
		out, err := runJSON(t, fx.s, "conv1", "task_review", acceptByNumbers(id, 3, 1, 2))
		if err != nil || !strings.Contains(out, "Against its brief: 3 of 3 met.") || strings.Contains(out, "not checked") {
			t.Fatalf("accept receipt: %s (%v)", out, err)
		}
	}
}
