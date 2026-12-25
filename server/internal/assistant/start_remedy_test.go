package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// keptRefusal is a node's refusal of a start whose new tab's shell stopped on oh-my-zsh's update question, the tab
// kept for 10 minutes (node/shellsettle.go).
func keptRefusal(code string) error {
	data, _ := json.Marshal(map[string]any{"line": "[oh-my-zsh] Would you like to update? [Y/n]",
		"screen": "Last login: Mon Nov  9 22:01:13 on ttys004\n[oh-my-zsh] Would you like to update? [Y/n]", "pane": "w1:p2",
		"kept_until": time.Now().Add(10 * time.Minute).UTC().Format(time.RFC3339), "delivered": "none"})
	return &rpc.Error{Code: code, Message: "the new tab's shell is waiting for an answer", Data: data}
}

// seedLegacyStartRemedy loads an open task whose previous manager saved a repair in progress.
func seedLegacyStartRemedy(t *testing.T, s *Service, failure error) (Todo, *TaskPlan) {
	t.Helper()
	ctx := context.Background()
	now := time.Now()
	todo, err := s.createTodo(ctx, "Fix the build", "Fix the build", "conv1", "plan_r")
	if err != nil {
		t.Fatal(err)
	}
	s.superviseTodo(ctx, todo.ID, "conv1", []string{"CI passes"}, 0)
	code, args := codedStartRefusal(failure)
	until, err := time.Parse(time.RFC3339, args["kept_until"])
	if err != nil {
		t.Fatal(err)
	}
	start := &StartRemedy{State: remedying, Attempt: 1, By: "assistant", Machine: "box", Pane: args["pane"],
		Until: until, Code: code, Reason: failure.Error(), At: now}
	task := PlanTask{Title: "Fix the build", Prompt: "Fix the build", Machine: "box", Cwd: "/code/app", TodoID: todo.ID,
		Error: start.Reason, ErrorCode: code, ErrorArgs: args, Start: start}
	p := &TaskPlan{ID: "plan_r", Conversation: "conv1", State: planStarted, Tasks: []PlanTask{task}, CreatedAt: now, UpdatedAt: now}
	if err := s.savePlan(ctx, p); err != nil {
		t.Fatal(err)
	}
	todo = todoNow(s, todo.ID)
	s.taskStartFailed(ctx, todo, "box", start, start.Reason)
	return todo, p
}

// remedyState is the plan task's start remedy as stored.
func remedyState(t *testing.T, s *Service, planID string) *StartRemedy {
	t.Helper()
	p, err := s.loadPlan(context.Background(), planID)
	if err != nil {
		t.Fatal(err)
	}
	return p.Tasks[0].Start
}

// remedyHistory is conv1's feed items for todo, as kind or kind/action.
func remedyHistory(t *testing.T, s *Service, todo string) []string {
	t.Helper()
	items, err := s.feedItems(context.Background(), "conv1", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, it := range items {
		if it.Ref != todo && it.Kind != feedNotice {
			continue
		}
		k := it.Kind
		var b struct {
			Action, By string
		}
		_ = json.Unmarshal(it.Body, &b)
		if b.Action != "" {
			k += "/" + b.Action + "/" + b.By
		}
		out = append(out, k)
	}
	return out
}

// The supervision turn that heard of the failure ends with no retry going: the start fails for good, with its
// receipt. A turn that never told the user gets the hub's notice and push; one that did, none.
func TestRemedyEndsWithTheTurnThatSawIt(t *testing.T) {
	for _, told := range []bool{false, true} {
		s, f := newQuietService(t)
		ctx := context.Background()
		todo, p := seedLegacyStartRemedy(t, s, keptRefusal(proto.CodeShellWaiting))
		waitFor(t, "the supervision message", func() bool { return len(f.notices()) == 1 })
		if !s.supervising("conv1") {
			t.Fatal("the supervision turn is not held")
		}
		if told {
			s.promoteSupervision("conv1") // notify_user
		}
		pushes := len(f.pushed())
		s.remedyTurnEnded(ctx, "conv1")
		got := todoNow(s, todo.ID)
		if !got.FailedStart() {
			t.Fatalf("told=%v: not failed: %+v", told, got)
		}
		if r := remedyState(t, s, p.ID); r == nil || r.State != remedyFailed || r.By != "assistant" {
			t.Errorf("told=%v: start %+v", told, r)
		}
		kinds := remedyHistory(t, s, todo.ID)
		if !slices.Contains(kinds, feedReceipt) || !slices.Contains(kinds, feedStartRemedy+"/gave_up/assistant") {
			t.Errorf("told=%v: history %v", told, kinds)
		}
		if notice := slices.Contains(kinds, feedNotice); notice == told {
			t.Errorf("told=%v: the hub's notice %v", told, kinds)
		}
		if pushed := len(f.pushed()) > pushes; pushed == told {
			t.Errorf("told=%v: pushed %v", told, f.pushed())
		}
	}
}

// A retry the assistant started is still running when the turn ends: the start is not given up under it.
func TestRemedyTurnEndLeavesARetryRunning(t *testing.T) {
	s, f := newQuietService(t)
	todo, _ := seedLegacyStartRemedy(t, s, keptRefusal(proto.CodeShellWaiting))
	waitFor(t, "the supervision message", func() bool { return len(f.notices()) == 1 })
	s.claimTaskStart(todo.ID)
	s.remedyTurnEnded(context.Background(), "conv1")
	if got := todoNow(s, todo.ID); !got.InPlay() {
		t.Fatalf("given up under a retry: %+v", got)
	}
}

// A retry parked in the admission queue is owned by the queue loop, not given up by turn-end or tab expiry.
func TestRemedyLeavesAdmissionQueuedRetryAlive(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	todo, p := seedLegacyStartRemedy(t, s, keptRefusal(proto.CodeShellWaiting))
	waitFor(t, "the supervision message", func() bool { return len(f.notices()) == 1 })
	if err := s.patchPlanTask(ctx, p.ID, 0, func(pt *PlanTask) {
		pt.Start.Until = time.Now().Add(-time.Second)
		pt.Queue = &TaskQueue{
			Reason:   "high load",
			Key:      "admission_load",
			Attempt:  1,
			QueuedAt: time.Now().UTC(),
			NextAt:   time.Now().Add(time.Minute).UTC(),
			Retry:    true,
		}
	}); err != nil {
		t.Fatal(err)
	}
	s.remedyTurnEnded(ctx, "conv1")
	s.remedyWatch(ctx, todoNow(s, todo.ID), time.Now(), s.planHistoryOnce())
	if got := todoNow(s, todo.ID); got.DoneAt != nil {
		t.Fatalf("queued retry was given up: %+v", got)
	}
	if r := remedyState(t, s, p.ID); r == nil || r.State != remedying {
		t.Fatalf("start state changed while queued: %+v", r)
	}
}

// The kept tab expires with nobody remedying it (no supervision turn came, or the hub restarted): the supervisor's
// tick fails the start for good and tells the user.
func TestRemedyExpiresWithItsTab(t *testing.T) {
	s, _ := newQuietService(t)
	ctx := context.Background()
	todo, p := seedLegacyStartRemedy(t, s, keptRefusal(proto.CodeAgentStartStalled))
	if err := s.patchPlanTask(ctx, p.ID, 0, func(pt *PlanTask) { pt.Start.Until = time.Now().Add(-time.Second) }); err != nil {
		t.Fatal(err)
	}
	s.remedyWatch(ctx, todoNow(s, todo.ID), time.Now(), s.planHistoryOnce())
	if got := todoNow(s, todo.ID); !got.FailedStart() {
		t.Fatalf("not failed: %+v", got)
	}
	if kinds := remedyHistory(t, s, todo.ID); !slices.Contains(kinds, feedStartRemedy+"/gave_up/hub") || !slices.Contains(kinds, feedNotice) {
		t.Errorf("history %v", kinds)
	}
}

// Ending another conversation's quiet turn leaves the main conversation's start remedy open.
func TestRemedyIsNotEndedByAnotherConversationsTurn(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	todo, p := seedLegacyStartRemedy(t, s, keptRefusal(proto.CodeShellWaiting))
	waitFor(t, "the supervision message", func() bool { return len(f.notices()) == 1 })
	s.holdPushes(ctx, "s900") // a supervision message went into another conversation after the failure was told
	s.remedyTurnEnded(ctx, "s900")
	if got := todoNow(s, todo.ID); !got.InPlay() {
		t.Fatalf("given up by a turn that never saw the failure: %+v", got)
	}
	if r := remedyState(t, s, p.ID); r == nil || r.State != remedying {
		t.Fatalf("start %+v", r)
	}
	s.remedyTurnEnded(ctx, "conv1")
	if got := todoNow(s, todo.ID); !got.FailedStart() {
		t.Fatalf("not ended by the turn that saw it: %+v", got)
	}
}
