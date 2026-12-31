package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// sideReviewFixture installs a pre-#5732 ledger: side1 handed out the task and still owns its pending review, with
// the old supervision message already delivered there. New task_plan work is supervised by conv1; this fixture keeps
// the legacy handover path testable without restoring that old routing. Both conversations are idle.
func sideReviewFixture(t *testing.T) (*Service, *fakeHub, Todo) {
	t.Helper()
	s, f := newQuietService(t)
	f.judge = `{"verdict":"done","reason":"PR 已合并"}`
	f.known["side1"] = true
	listSide(f, proto.StatusIdle)
	raw, _ := json.Marshal(map[string]any{"tasks": []map[string]any{{
		"title": "修登录崩溃", "prompt": "iPad 横屏时登录页崩溃，修好并补测试", "machine": "box", "cwd": "/code/app",
		"done_when": []string{"PR 合并到 main"},
	}}})
	if _, err := s.toolTaskPlan(context.Background(), "side1", raw); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the link", func() bool { return len(onlyTodo(s).Agents) == 1 })
	return s, f, deliverPendingReview(t, s, f, onlyTodo(s), "side1")
}

// deliverPendingReview starts the fixture with a review already delivered to its supervisor.
func deliverPendingReview(t *testing.T, s *Service, f *fakeHub, todo Todo, supervisor string) Todo {
	t.Helper()
	v, _, err := s.updateSupervision(context.Background(), todo.ID, func(v *Supervision) bool {
		v.Supervisor, v.State = supervisor, reviewPending
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	s.signal(superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: reviewKey(&v), To: supervisor})
	waitFor(t, "the initial review notice", func() bool { return reviewsTold(f, supervisor, todo.ID) == 1 })
	if v := todoNow(s, todo.ID).Supervision; v == nil || v.Supervisor != supervisor || v.State != reviewPending {
		t.Fatalf("ledger = %+v, want %s waiting for review", v, supervisor)
	}
	return todoNow(s, todo.ID)
}

// listSide has the assistant's machine list the main conversation conv1, idle, and the side conversation side1 in
// status.
func listSide(f *fakeHub, status string) {
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle},
		proto.Session{SessionID: "side1", MachineID: "server", Assistant: true, Status: status})
}

// reviewsTold counts the supervision messages sent into conversation conv that name task id.
func reviewsTold(f *fakeHub, conv, id string) int {
	n := 0
	for _, text := range f.noticesTo(conv) {
		if strings.Contains(text, "📋 Supervision") && strings.Contains(text, id) {
			n++
		}
	}
	return n
}

// A review a side conversation leaves waiting is handed to the main conversation's follow-up (#8043). Within the
// bound, and while the side conversation is in a turn (it may be the review), the task stays its own. Past the bound
// with the conversation stopped, the ledger names the main conversation, the origin stays, and the main conversation is
// told once, with why; later passes tell nobody again. The main conversation's review closes the task and the side
// conversation gets its end notice, as for any task the main conversation supervises for another conversation.
func TestReviewLeftWaitingByASideConversationGoesToTheMainConversation(t *testing.T) {
	s, f, todo := sideReviewFixture(t)
	ctx := context.Background()
	supervisor := func() string { return todoNow(s, todo.ID).Supervision.Supervisor }

	s.superviseWatch(ctx, time.Now().Add(10*time.Minute))
	if got := supervisor(); got != "side1" {
		t.Fatalf("handed to %q after 10 minutes: the side conversation still has time to review", got)
	}
	listSide(f, proto.StatusWorking)
	s.superviseWatch(ctx, time.Now().Add(time.Hour))
	if got := supervisor(); got != "side1" {
		t.Fatalf("handed to %q while the side conversation is in a turn", got)
	}

	listSide(f, proto.StatusIdle)
	s.superviseWatch(ctx, time.Now().Add(time.Hour))
	got := todoNow(s, todo.ID)
	if v := got.Supervision; v.Supervisor != "conv1" || v.State != reviewPending || got.Origin != "side1" || got.DoneAt != nil {
		t.Fatalf("not handed over as it was: origin %q, done %v, ledger %+v", got.Origin, got.DoneAt, v)
	}
	waitFor(t, "the review told to the main conversation", func() bool { return reviewsTold(f, "conv1", todo.ID) == 1 })
	var told string
	for _, text := range f.noticesTo("conv1") {
		if strings.Contains(text, todo.ID) {
			told = text
		}
	}
	if !strings.Contains(told, "the worker ended its turn") || !strings.Contains(told, "handed to you for review") {
		t.Fatalf("the main conversation is not told that the review is handed to it, and why:\n%s", told)
	}

	// Once: the next passes find a task of the main conversation, and its review was told.
	s.superviseWatch(ctx, time.Now().Add(90*time.Minute))
	s.superviseWatch(ctx, time.Now().Add(2*time.Hour))
	s.sendDigest(ctx)
	if n, m := reviewsTold(f, "conv1", todo.ID), reviewsTold(f, "side1", todo.ID); n != 1 || m != 1 {
		t.Fatalf("told the main conversation %d time(s) and the side conversation %d: want once each", n, m)
	}

	workerReportedDone(t, s, todo.ID)
	if _, err := runJSON(t, s, "conv1", "task_review", acceptByNumbers(todo.ID, 1)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the task closed", func() bool { return todoNow(s, todo.ID).DoneAt != nil })
	waitFor(t, "the side conversation's end notice", func() bool { return len(endNotices(f, "side1")) == 1 })
}

// A side conversation that is gone from its machine's list no longer reviews anything: its review is handed over too.
// While the machine cannot say (it is away, or has listed no assistant conversation yet, as after a manager's start)
// nothing moves.
func TestReviewOfASideConversationThatIsGoneIsHandedOver(t *testing.T) {
	s, f, todo := sideReviewFixture(t)
	ctx := context.Background()
	supervisor := func() string { return todoNow(s, todo.ID).Supervision.Supervisor }

	f.setSessions("server") // nothing listed yet
	s.superviseWatch(ctx, time.Now().Add(time.Hour))
	if got := supervisor(); got != "side1" {
		t.Fatalf("handed to %q while the machine has listed no assistant conversation", got)
	}
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle})
	f.mu.Lock()
	f.down = map[string]bool{"server": true}
	f.mu.Unlock()
	s.superviseWatch(ctx, time.Now().Add(time.Hour))
	if got := supervisor(); got != "side1" {
		t.Fatalf("handed to %q while the assistant's machine is away", got)
	}
	f.mu.Lock()
	f.down = nil
	f.mu.Unlock()

	s.superviseWatch(ctx, time.Now().Add(time.Hour))
	if got := supervisor(); got != "conv1" {
		t.Fatalf("the review of a conversation that is gone stays with %q", got)
	}
	waitFor(t, "the review told to the main conversation", func() bool { return reviewsTold(f, "conv1", todo.ID) == 1 })
}
