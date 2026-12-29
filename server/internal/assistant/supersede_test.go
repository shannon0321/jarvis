package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// task_plan's supersedes: a new task replaces an open to-do of the conversation's; when it starts, the old to-do is
// closed as superseded, its agents released and the new to-do's brief link names it, in one store write.

// replacementArgs is a plan of one task with a new title that supersedes old.
func replacementArgs(old string) json.RawMessage {
	raw, _ := json.Marshal(map[string]any{"tasks": []map[string]any{{
		"title": "Export the report as CSV", "prompt": "Export the monthly report as CSV instead of the PDF that kept failing",
		"machine": "box", "cwd": "/code/app", "done_when": []string{"The CSV export is in the PR"}, "supersedes": old,
	}}})
	return raw
}

func TestAStartedReplacementSupersedesTheOldTodo(t *testing.T) {
	ctx := context.Background()
	database := todoTestDB(t)
	s, f, old := plannedTask(t, database)
	longRow(f, proto.StatusBlocked, "Waiting for an answer.")
	worker := old.Agents[0]
	ix := proto.Interaction{ID: "old-worker-question", Kind: proto.IxQuestion, MachineID: worker.MachineID,
		SessionID: worker.SessionID, CreatedAt: time.Now().UTC(), Questions: []proto.Question{{Question: "Which format?"}}}
	s.fleet.mu.Lock()
	s.ixMapLocked()[ix.ID] = &pending{ix: ix}
	s.fleet.mu.Unlock()
	cut := FeedItem{ID: "fd_cut", Kind: feedReceipt, Ref: old.ID, At: time.Now().UTC()}
	if got := s.receiptResolution(cut, true, false); got != resolutionPending {
		t.Fatalf("before the replacement the receipt reads %s", got)
	}
	if _, err := s.toolTaskPlan(ctx, "conv1", replacementArgs(old.ID)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the supersede", func() bool { return todoNow(s, old.ID).DoneBy == managerstore.DoneBySuperseded })
	waitFor(t, "the old request is withdrawn", func() bool { _, ok := s.pendingIx(ix.ID); return !ok })
	if !s.closedWorkerInteraction(ix) {
		t.Fatal("replayed card of the closed assignment is still actionable")
	}
	got := todoNow(s, old.ID)
	if got.DoneAt == nil || len(got.Agents) != 1 || got.Agents[0].ReleasedAt == nil {
		t.Fatalf("the old to-do is not closed with its agent released: %+v", got)
	}
	next := s.successorOf(old.ID)
	if succ := todoNow(s, next); next == "" || next == old.ID || succ.DoneAt != nil || succ.PlanID == old.PlanID {
		t.Fatalf("the successor link names %q: %+v", next, succ)
	}
	if res := s.receiptResolution(cut, true, false); res != resolutionRerouted {
		t.Fatalf("its interrupted receipt reads %s, not rerouted, though its title changed", res)
	}
	row, found, err := s.viewedTodo(ctx, old.ID)
	if err != nil || !found || row.View == nil || row.View.NextActor != "" || row.View.Section == assistantwire.TodoListSectionNeedsYou {
		t.Fatalf("a superseded to-do is still someone's move: %+v %v", row.View, err)
	}
	// The store has all of it: a restart reads the same.
	restarted := newServiceOn(t, newFakeHub(), database)
	if err := restarted.ensureTodosLoaded(ctx); err != nil {
		t.Fatal(err)
	}
	if err := restarted.loadTaskBriefs(ctx); err != nil {
		t.Fatal(err)
	}
	if again := todoNow(restarted, old.ID); again.DoneBy != managerstore.DoneBySuperseded || again.Agents[0].ReleasedAt == nil || restarted.successorOf(old.ID) != next {
		t.Fatalf("after a restart: %+v, successor %q", again, restarted.successorOf(old.ID))
	}
}

func TestCancelledReviewWithdrawsOnlyClosedWorkerRequests(t *testing.T) {
	s, f, task := plannedTask(t, todoTestDB(t))
	worker := task.Agents[0]
	longRow(f, proto.StatusBlocked, "Waiting for an answer.")
	ix := proto.Interaction{ID: "old-review-permission", Kind: proto.IxPermission, MachineID: worker.MachineID,
		SessionID: worker.SessionID, CreatedAt: time.Now().UTC()}
	s.fleet.mu.Lock()
	s.ixMapLocked()[ix.ID] = &pending{ix: ix}
	s.fleet.mu.Unlock()
	if open := todoNow(s, task.ID); open.Supervision.ControlPhaseFor(open) != supervision.WaitingHuman {
		t.Fatal("the pending permission does not hold its task")
	}
	if closed, err := s.closeTodo(t.Context(), task.ID, reviewClose(false, "The work is cancelled."), nil); err != nil || !closed {
		t.Fatalf("closed = %v, err = %v", closed, err)
	}
	waitFor(t, "the old request is withdrawn", func() bool { _, ok := s.pendingIx(ix.ID); return !ok })
	closed := todoNow(s, task.ID)
	if closed.DoneAt == nil {
		t.Fatal("the cancelled task stayed open")
	}
	ix.CreatedAt = closed.DoneAt.Add(time.Second)
	if s.closedWorkerInteraction(ix) {
		t.Fatal("a later request matched the closed worker generation")
	}
}

func TestSupersedeRefusesWhatIsNotTheCallersToReplace(t *testing.T) {
	s, _ := newTaskService(t)
	now := time.Now().UTC()
	for _, td := range []Todo{
		{ID: "todo_mine", Title: "Mine", Origin: "conv1", CreatedAt: now, UpdatedAt: now},
		{ID: "todo_theirs", Title: "Theirs", Origin: "conv2", CreatedAt: now, UpdatedAt: now},
		{ID: "todo_done", Title: "Done", Origin: "conv1", CreatedAt: now, UpdatedAt: now, DoneAt: &now, DoneBy: managerstore.DoneByAuto},
		{ID: "todo_concern", Title: "Why?", Origin: "conv1", CreatedAt: now, UpdatedAt: now, Kind: managerstore.KindConcern},
	} {
		putTodo(s, td)
	}
	ctx := context.Background()
	for _, c := range []struct {
		name string
		task PlanTask
		want string
	}{
		{"its own", PlanTask{Supersedes: "todo_mine"}, ""},
		{"none such", PlanTask{Supersedes: "todo_gone"}, "no such to-do"},
		{"another conversation's", PlanTask{Supersedes: "todo_theirs"}, "not yours to replace"},
		{"done", PlanTask{Supersedes: "todo_done"}, "already done"},
		{"a concern", PlanTask{Supersedes: "todo_concern"}, "a concern closes only"},
		{"the to-do it runs on", PlanTask{Supersedes: "todo_mine", ReuseTodo: "todo_mine"}, "cannot replace it"},
		{"the request it is a piece of", PlanTask{Supersedes: "todo_mine", PartOf: "todo_mine"}, "cannot replace it"},
	} {
		err := s.supersedeRefusal(ctx, "conv1", c.task, nil)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	twice := s.supersedeProblems(ctx, "conv1", []PlanTask{{Supersedes: "todo_mine"}, {Supersedes: "todo_mine"}}, nil, nil)
	if len(twice) != 1 || !strings.Contains(twice[0].Error(), "task 2: supersedes todo_mine: another task") {
		t.Fatalf("two tasks replacing one to-do: %v", twice)
	}
	// task_plan refuses the whole plan, and writes nothing.
	_, err := s.toolTaskPlan(ctx, "conv1", replacementArgs("todo_theirs"))
	if err == nil || !strings.Contains(err.Error(), "not yours to replace") {
		t.Fatalf("task_plan took over another conversation's to-do: %v", err)
	}
	if todoNow(s, "todo_theirs").DoneAt != nil {
		t.Fatal("a refused plan closed the to-do")
	}
}
