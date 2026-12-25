package assistant

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The delivery of a finished stretch of work is what its Agent reported, else nothing to ship; a closable one keeps no
// gate, and a state no Agent may report reads as nothing to ship.
func TestReportedDelivery(t *testing.T) {
	for _, tc := range []struct {
		name string
		had  *TodoDelivery
		want TodoDelivery
	}{
		{"nothing reported", nil, TodoDelivery{State: deliveryNone}},
		{"a reported hold", &TodoDelivery{State: deliveryPR, Gate: "review", Unblock: unblockOther}, TodoDelivery{State: deliveryPR, Gate: "review", Unblock: unblockOther}},
		{"live keeps no gate", &TodoDelivery{State: deliveryLive, Gate: "stale", Unblock: unblockUser}, TodoDelivery{State: deliveryLive}},
		{"an unknown state", &TodoDelivery{State: "shipped", Gate: "x"}, TodoDelivery{State: deliveryNone}},
	} {
		if got := reportedDelivery(Todo{Delivery: tc.had}); got != tc.want {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

// deliveryOn turns assistant.done_needs_delivery on (it is off by default).
func deliveryOn(t *testing.T, s *Service) {
	t.Helper()
	on := true
	if _, err := s.updateSettings(context.Background(), func(v *Settings) error { v.DoneNeedsDelivery = &on; return nil }); err != nil {
		t.Fatal(err)
	}
}

// With done_needs_delivery on, a task done as asked but stopped at a PR stays open with where it is held. Live work is
// delivered for review too: neither it nor the default (delivery off) closes the todo without the owner (#5732).
func TestAutoFinishHoldsUndeliveredWork(t *testing.T) {
	ctx := context.Background()
	s, f := newTaskService(t)
	deliveryOn(t, s)
	now := time.Now()
	putTodo(s, Todo{ID: "todo_d", Title: "修登录", Origin: "conv1", CreatedAt: now.Add(-time.Hour),
		Agents: []TodoAgent{{MachineID: "box", SessionID: "s9"}}})
	f.setSessions("box", proto.Session{MachineID: "box", SessionID: "s9", Status: proto.StatusDone})
	// A reply's own delivery line is no report: only report_to_supervisor's delivery holds the work.
	f.setItems(proto.Item{Kind: proto.KindText, Role: "assistant",
		Text: "修好了，https://github.com/o/r/pull/7\n交付：停在 PR；卡点：等用户批准合并；谁来解：用户"})
	s.autoFinishTask(todoNow(s, "todo_d"), now, true)
	if got := todoNow(s, "todo_d"); got.Delivery.Held() || got.Stage == "review" {
		t.Fatalf("a reply's words held the work: %+v %q", got.Delivery, got.Stage)
	}
	s.advanceReported(ctx, todoNow(s, "todo_d"), reportedWork{Delivery: deliveryPR, PR: "https://github.com/o/r/pull/7"})
	s.autoFinishTask(todoNow(s, "todo_d"), time.Now(), true)
	got := todoNow(s, "todo_d")
	if got.DoneAt != nil || !got.Delivery.Held() || got.Stage != "review" || got.Check == nil || got.Check.Verdict != verdictUndelivered {
		t.Fatalf("held work: %+v %+v", got, got.Delivery)
	}
	if line := deliverySummary(got); line != "stopped at the PR" {
		t.Fatalf("summary = %q", line)
	}
	s.advanceReported(ctx, todoNow(s, "todo_d"), reportedWork{Delivery: deliveryLive})
	s.autoFinishTask(todoNow(s, "todo_d"), time.Now(), true)
	if got := todoNow(s, "todo_d"); got.DoneAt != nil || got.Delivery.State != deliveryLive || got.Check == nil || got.Check.Verdict != verdictUnsure || f.judged != 0 {
		t.Fatalf("live work not delivered for review: %+v, judged=%d", got, f.judged)
	}

	s2, f2 := newTaskService(t)
	putTodo(s2, Todo{ID: "todo_o", Title: "修", Origin: "conv1", CreatedAt: now.Add(-time.Hour),
		Agents: []TodoAgent{{MachineID: "box", SessionID: "s9"}}})
	f2.setSessions("box", proto.Session{MachineID: "box", SessionID: "s9", Status: proto.StatusDone})
	f2.setItems(proto.Item{Kind: proto.KindText, Role: "assistant", Text: "PR https://github.com/o/r/pull/7 已合并"})
	s2.autoFinishTask(todoNow(s2, "todo_o"), now, true)
	if got := todoNow(s2, "todo_o"); got.DoneAt != nil || got.Delivery != nil || got.Check == nil || got.Check.Verdict != verdictUnsure || f2.judged != 0 {
		t.Fatalf("by default (off): %+v, judged=%d", got, f2.judged)
	}
}

// A supervised task done as asked but held short of live does not wait for review: its supervisor is told where it
// is held, to chase or bring to the user.
func TestSupervisedUndeliveredTellsWhereItIsHeld(t *testing.T) {
	s, f, todo := newSupervisedService(t)
	deliveryOn(t, s)
	f.judge = `{"verdict":"done","reason":"开了 PR","delivery":"pr","gate":"等用户批准合并","unblock":"user"}`
	agentTurn(s, f, proto.StatusWorking, "", 0)
	agentTurn(s, f, proto.StatusDone, "做完了，https://github.com/o/r/pull/901 等合并\n交付：停在 PR；卡点：等用户批准合并；谁来解：用户", 0)
	waitFor(t, "the message", func() bool { return len(f.notices()) == 1 })
	if n := f.notices()[0]; !strings.Contains(n, "等用户批准合并") {
		t.Fatalf("message:\n%s", n)
	}
	now := todoNow(s, todo.ID)
	if now.DoneAt != nil || now.Supervision.State != reviewPending {
		t.Fatalf("todo: %+v %+v", now.Supervision, now.Delivery)
	}
}

// deliverySummary is an open task's held delivery in a line for the snapshot ("" when it is not held).
func deliverySummary(t Todo) string {
	d := currentDelivery(t)
	if t.DoneAt != nil || !d.Held() {
		return ""
	}
	out := deliveryLabels[d.State]
	if d.Gate != "" {
		out += ", stuck at “" + d.Gate + "”"
	}
	if u := unblockLabels[d.Unblock]; u != "" {
		out += ", " + u
	}
	return out
}
