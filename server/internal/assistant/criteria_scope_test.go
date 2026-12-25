package assistant

import (
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/criteria"
	"github.com/shannon0321/jarvis/server/internal/jsonsubset"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A new criterion over the limit is refused on every entry path, never clipped: the refusal names it by number with
// its length and the limit, and says to keep the check in the criterion and move the detail into the assignment.
func TestOverLongCriterionIsRefusedWhereItIsWritten(t *testing.T) {
	long := strings.Repeat("字", criteria.Max+1)
	s, f := newQuietService(t)
	f.setSessions("box", proto.Session{SessionID: "sec00001", MachineID: "box", Cwd: "/code/desk", Agent: "claude", Title: "秘书",
		Status: proto.StatusIdle, State: proto.StateIdle, UpdatedAt: time.Now()}, proto.Session{SessionID: "s1abcdef", MachineID: "box", Cwd: "/code/app", Agent: "claude", Title: "x",
		Status: proto.StatusWorking, State: proto.StateWorking, UpdatedAt: time.Now()})
	for name, call := range map[string]func() (string, error){
		"task_plan": func() (string, error) {
			return runJSON(t, s, "conv1", "task_plan", briefTask(map[string]any{"done_when": []string{"fine", long}}))
		},
		"agent_send": func() (string, error) {
			return runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": "sec00001", "text": "go",
				"task": map[string]any{"title": "t", "done_when": []string{"fine", long}}})
		},
	} {
		_, err := call()
		if err == nil || !strings.Contains(err.Error(), "done_when[2]: at most 4096 characters (actual=4097 limit=4096") ||
			!strings.Contains(err.Error(), longCriterionHint) {
			t.Fatalf("%s: %v", name, err)
		}
		todoRead := s.todos.Read()
		n := todoRead.Count()
		todoRead.Close()
		if n != 0 {
			t.Fatalf("%s wrote %d to-dos", name, n)
		}
	}
}

func TestTaskScopeRefusesLongCriterionAndKeepsStoredOnes(t *testing.T) {
	s, _, todo := newSupervisedService(t)
	long := strings.Repeat("x", criteria.Max+1)
	for _, args := range []map[string]any{{"done_when": []string{long}}, {"done_when": []string{"x", long}}} {
		args["id"], args["why"] = todo.ID, "clearer"
		if res, err := runJSON(t, s, "conv1", "todo_update", args); err == nil || !strings.Contains(err.Error(), "4097") ||
			!strings.Contains(err.Error(), longCriterionHint) {
			t.Fatalf("%v: %s %v", args, res, err)
		}
	}
	if got := todoNow(s, todo.ID).Supervision.DoneWhen; len(got) != 2 {
		t.Fatalf("criteria changed: %v", got)
	}
	// A criterion an older build clipped keeps working: it is stored as it is and can be named by number.
	legacy := strings.Repeat("y", 200) + "…"
	if _, _, err := s.updateSupervision(t.Context(), todo.ID, func(v *Supervision) bool { v.DoneWhen[0] = legacy; return true }); err != nil {
		t.Fatal(err)
	}
	if res, err := runJSON(t, s, "conv1", "task_review", acceptByNumbers(todo.ID, 1, 2)); err != nil ||
		!strings.Contains(res, "accepted and closed") {
		t.Fatalf("legacy criterion: %s %v", res, err)
	}
}

// longCriterionHint is the part of an over-long criterion's refusal that says what to do about it.
const longCriterionHint = "Keep only the checkable result in the criterion and move the detail into the assignment"

// todo_update's schema leaves the criterion length to the server, which refuses an over-long one with its hint.
func TestTodoUpdateLeavesCriterionLengthToTheServer(t *testing.T) {
	schema, err := jsonsubset.Compile(prompts.Tool("todo_update").InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	s, _, todo := newSupervisedService(t)
	for _, n := range []int{301, criteria.Max, criteria.Max + 1} {
		text := strings.Repeat("界", n)
		args := map[string]any{"id": todo.ID, "why": "Clarify the result", "done_when": []any{text}, "effects": []any{}}
		problem := jsonsubset.Validate(schema, args)
		_, err := runJSON(t, s, "conv1", "todo_update", args)
		if want := n > criteria.Max; problem != "" || (err != nil) != want || want && !strings.Contains(err.Error(), "criterion 1 is 4097 characters long") {
			t.Fatalf("%d characters: schema problem = %q, tool error = %v; want refusal = %t", n, problem, err, want)
		}
	}
	if got := todoNow(s, todo.ID).Supervision.DoneWhen; len(got) != 1 || got[0] != strings.Repeat("界", criteria.Max) {
		t.Fatalf("stored criteria after both edits = %q", got)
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
	if _, err := runJSON(t, s, "conv1", "todo_update", map[string]any{"id": w.ID, "why": "y", "done_when": []string{strings.Repeat("z", criteria.Max+1)}}); err == nil {
		t.Fatal("a long criterion was accepted")
	}
	if res := leaderCall(s, "task_review", acceptByNumbers(w.ID, 2, 1)); !res.IsError || !strings.Contains(resultText(res), "Call todo_get") {
		t.Fatalf("review before reading the revised scope: %+v", res)
	}
	if res := leaderCall(s, "todo_get", map[string]any{"id": w.ID}); res.IsError {
		t.Fatalf("read the revised scope: %+v", res)
	}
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
