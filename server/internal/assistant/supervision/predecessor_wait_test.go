package supervision

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestOnlyOutstandingHoldsCountAsWaitingAtAcceptance(t *testing.T) {
	t.Parallel()
	now := time.Unix(100, 0)
	closed := func(id string) bool { return id == "accepted" }
	for _, tc := range []struct {
		phase string
		park  *TaskReview
		wait  bool
	}{
		{Running, nil, false},
		{ReadyForReview, nil, false},
		{WaitingHuman, nil, true},
		{WaitingExternal, nil, true},
		{WaitingExternal, &TaskReview{Until: now}, false},
		{WaitingExternal, &TaskReview{Until: now.Add(time.Hour), After: []string{"accepted"}}, false},
		{WaitingExternal, &TaskReview{Until: now.Add(time.Hour), After: []string{"accepted", "pending"}}, true},
	} {
		if got := StillWaiting(tc.phase, tc.park, now, closed); got != tc.wait {
			t.Errorf("phase %s, park %+v: waiting = %t", tc.phase, tc.park, got)
		}
	}
}

func TestAWaitAfterPredecessorsDefaultsToThePredecessorKind(t *testing.T) {
	t.Parallel()
	v, err := ReadVerdict(json.RawMessage(`{"todo_id":"t1","wait":{"in":"2d","after":[" t2 ",""]}}`))
	if err != nil || v.Wait.On != WaitPredecessor || !slices.Equal(v.Wait.After, []string{"t2"}) {
		t.Fatalf("%+v %v", v.Wait, err)
	}
	for _, raw := range []string{
		`{"todo_id":"t1","wait":{"in":"2d","on":"ci","after":["t2"]}}`,
		`{"todo_id":"t1","wait":{"in":"2d","after":["a","b","c","d","e","f","g"]}}`,
	} {
		if _, err := ReadVerdict(json.RawMessage(raw)); err == nil || !strings.Contains(err.Error(), "wait.") {
			t.Fatalf("%s: %v", raw, err)
		}
	}
}

func TestOnlyMainsWaitOnPredecessorsRestsAnOpenQuestion(t *testing.T) {
	t.Parallel()
	if err := ReviewParkError("t1", "t1", false, []string{"t2"}); err != nil {
		t.Fatalf("Main's wait on a predecessor: %v", err)
	}
	for _, c := range []struct {
		supervisor bool
		after      []string
	}{{false, nil}, {true, []string{"t2"}}} {
		if err := ReviewParkError("t1", "t1", c.supervisor, c.after); err == nil {
			t.Fatalf("%+v was not refused", c)
		}
	}
	if err := CheckPredecessors("t1", []string{"t2", "t1"}, func(string) bool { return true }); err == nil {
		t.Fatal("a task waits on itself")
	}
}

func TestAParkIsBroughtDueOnlyWhenEveryPredecessorClosed(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	later := now.Add(48 * time.Hour)
	r := &TaskReview{Verdict: "parked", Until: later, After: []string{"a", "b"}}
	closed := map[string]bool{"a": true}
	if PredecessorsClosed(r, func(id string) bool { return closed[id] }, now) {
		t.Fatal("one predecessor is still open")
	}
	closed["b"] = true
	if !PredecessorsClosed(r, func(id string) bool { return closed[id] }, now) {
		t.Fatal("both predecessors closed")
	}
	next := &later
	if WakeAfterPredecessors(r, &next, []string{"a"}, now) || !r.Until.Equal(later) {
		t.Fatal("a replaced park moved")
	}
	if !WakeAfterPredecessors(r, &next, []string{"a", "b"}, now) || !r.Until.Equal(now) || !next.Equal(now) {
		t.Fatalf("not due: %+v %v", r, next)
	}
	if WakeAfterPredecessors(r, &next, []string{"a", "b"}, now) {
		t.Fatal("a due park moved again")
	}
	if PredecessorCheck(nil) != "" || !strings.Contains(PredecessorCheck([]string{"a"}), "a closed") {
		t.Fatal(PredecessorCheck([]string{"a"}))
	}
}
