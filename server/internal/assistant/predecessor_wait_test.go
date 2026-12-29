package assistant

import (
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// Main's wait on the to-do that fixes what a supervisor Agent reported blocked rests the open question instead of
// being refused, and that predecessor's close brings the waiting task's check forward on the next look.
func TestMainsWaitOnAPredecessorRestsTheOpenQuestionAndItsCloseWakesTheTask(t *testing.T) {
	s, _, todo, lead := uplinkRequest(t)
	ctx := t.Context()
	if res := leadCall(s, lead, "report_to_supervisor", map[string]any{"kind": "blocked", "text": "The schema check fails before the migration fix"}); res.IsError {
		t.Fatalf("blocked: %s", resultText(res))
	}
	fix, err := s.createTodo(ctx, "Fix the schema migration", "Repair the failing migration.", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, after := range [][]string{{"todo_missing"}, {todo.ID}} {
		args := withTodo(todo.ID, map[string]any{"wait": map[string]any{"in": "2d", "after": after}})
		if _, err := runJSON(t, s, "conv1", "task_review", args); err == nil || !strings.Contains(err.Error(), "wait.after") {
			t.Fatalf("wait after %v: %v", after, err)
		}
	}
	args := withTodo(todo.ID, map[string]any{"wait": map[string]any{"in": "2d", "after": []string{fix.ID}, "note": "Wait for the migration fix"}})
	out, err := runJSON(t, s, "conv1", "task_review", args)
	if err != nil || !strings.Contains(out, fix.ID) || !strings.Contains(out, "rests") {
		t.Fatalf("Main's wait on the fix: %q %v", out, err)
	}
	parked := todoNow(s, todo.ID)
	r := parked.Supervision.Parking()
	if parked.Supervision.Escalation != nil || r == nil || len(r.After) != 1 || r.After[0] != fix.ID || r.WaitingOn != parkExternalEvent {
		t.Fatalf("parked ledger: %+v %+v", parked.Supervision.Escalation, r)
	}
	now := time.Now()
	s.superviseWatch(ctx, now)
	if r := todoNow(s, todo.ID).Supervision.Parking(); r == nil || !r.Until.After(now) {
		t.Fatalf("an open predecessor woke the task: %+v", r)
	}
	done := true
	if _, err := s.editTodo(ctx, fix.ID, managerstore.TodoEdit{Done: &done}); err != nil {
		t.Fatal(err)
	}
	now = time.Now()
	s.superviseWatch(ctx, now)
	woken := todoNow(s, todo.ID).Supervision
	if r := woken.Parking(); r == nil || r.Until.After(now) || woken.NextCheckAt == nil || woken.NextCheckAt.After(now) {
		t.Fatalf("the closed predecessor did not bring the check forward: %+v next=%v", r, woken.NextCheckAt)
	}
}
