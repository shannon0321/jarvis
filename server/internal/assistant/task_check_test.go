package assistant

import (
	"context"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// judgedTask is a started task whose agent (s1 on box) worked and stopped saying text, the judge answering judge: the
// todo and the start of the work it judges.
func judgedTask(t *testing.T, s *Service, f *fakeHub, text, judge string) (Todo, time.Time) {
	t.Helper()
	todo := startedTask(t, s, f)
	s.taskWorking(context.Background(), "box", "s1")
	s.tasks.mu.Lock()
	work := s.tasks.working[todo.ID]
	s.tasks.mu.Unlock()
	f.judge = judge
	if text == "" {
		f.setItems()
	} else {
		f.setItems(proto.Item{Kind: proto.KindText, Role: "assistant", Text: text})
	}
	f.setSessions("box", proto.Session{MachineID: "box", SessionID: "s1", Status: proto.StatusDone})
	return todoNow(s, todo.ID), work
}

// keptCheck is task id's check as the stages setting keeps it (what a restarted hub reads back).
func keptCheck(s *Service, id string) *TodoCheck {
	return s.todoStages(context.Background())[id].Check
}

// Every automatic judgment is kept on the todo as its check: the verdict, its reason (the hub's own in the user's
// language), when and the work it judged. Done is delivery for review, never closure (#5732).
func TestAutoFinishKeepsTheCheck(t *testing.T) {
	for _, tc := range []struct {
		name, locale, text string
		delivery           bool
		verdict, reason    string
		closed             bool
	}{
		{name: "plain reply stays unsure without model", text: "PR 已合并", verdict: verdictUnsure, reason: ""},
		{name: "needs the user via owner line", text: "改好了\n需要你本人操作：批准上线", verdict: verdictNeedsUser, reason: "需要你本人操作：批准上线"},
		{name: "a delivery line in the reply is no report", text: "开了 PR https://github.com/o/r/pull/7\n交付：停在 PR；卡点：等合并；谁来解：用户", delivery: true,
			verdict: verdictUnsure, reason: ""},
		{name: "no reply", locale: "en", verdict: verdictUnsure, reason: "Couldn’t read the agent’s reply"},
		{name: "cut off", locale: "en", text: "API Error: 529 overloaded", verdict: verdictNotDone, reason: "Interrupted by a model service error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f := newTaskService(t)
			f.hello.Locale = tc.locale
			if tc.delivery {
				deliveryOn(t, s)
			}
			todo, work := judgedTask(t, s, f, tc.text, "")
			s.autoFinishTask(todo, work, true)
			got := todoNow(s, todo.ID)
			c := got.Check
			if c == nil || c.Verdict != tc.verdict || c.Reason != tc.reason || !c.WorkSince.Equal(work) || c.At.Before(work) || f.judged != 0 {
				t.Fatalf("check = %+v (judged=%d), want %s %q since %v", c, f.judged, tc.verdict, tc.reason, work)
			}
			if kept := keptCheck(s, todo.ID); kept == nil || *kept != *c {
				t.Fatalf("kept check = %+v, on the todo %+v", kept, c)
			}
			if closed := got.DoneAt != nil; closed != tc.closed || tc.closed && got.DoneReason != tc.reason {
				t.Fatalf("closed = %v (%q), want %v", closed, got.DoneReason, tc.closed)
			}
		})
	}
}

// Deterministic completion never calls a background model and never closes the todo automatically.
func TestAutoFinishWithoutModelKeepsUnsureCheckAndNeverCloses(t *testing.T) {
	s, f := newTaskService(t)
	todo, work := judgedTask(t, s, f, "做好了", "")
	s.autoFinishTask(todo, work, true)
	if got := todoNow(s, todo.ID); got.Check == nil || got.Check.Verdict != verdictUnsure || got.DoneAt != nil || f.judged != 0 {
		t.Fatalf("todo = %+v %+v (judged=%d)", got, got.Check, f.judged)
	}
}

// A judgment overtaken by a new turn while the model was asked keeps nothing.
func TestAutoFinishKeepsNoStaleCheck(t *testing.T) {
	s, f := newTaskService(t)
	todo, work := judgedTask(t, s, f, "还没做完", `{"verdict":"not_done","reason":"还差测试"}`)
	turned := false
	f.hookReads(receiptHooks{before: func(int) {
		if !turned {
			turned = true
			s.taskWorking(context.Background(), "box", "s1")
		}
	}})
	s.autoFinishTask(todo, work, true)
	if !turned {
		t.Fatal("the new turn never started")
	}
	if got := todoNow(s, todo.ID); got.Check != nil || keptCheck(s, todo.ID) != nil {
		t.Fatalf("stale check kept: %+v", got.Check)
	}
}

// A new turn of one of its agents, or a reopen, takes the check off: it judged the work before.
func TestTaskCheckClearedByANewTurnAndAReopen(t *testing.T) {
	ctx := context.Background()
	s, f := newTaskService(t)
	todo, work := judgedTask(t, s, f, "还没做完", `{"verdict":"waiting","reason":"等 CI"}`)
	s.autoFinishTask(todo, work, true)
	if todoNow(s, todo.ID).Check == nil {
		t.Fatal("no check")
	}
	s.taskWorking(ctx, "box", "s1")
	if got := todoNow(s, todo.ID); got.Check != nil || keptCheck(s, todo.ID) != nil || got.Stage != "develop" {
		t.Fatalf("after a new turn: %+v %+v", got.Check, keptCheck(s, todo.ID))
	}

	s2, f2 := newTaskService(t)
	todo, work = judgedTask(t, s2, f2, "PR 已合并", "")
	s2.autoFinishTask(todo, work, true)
	if got := todoNow(s2, todo.ID); got.DoneAt != nil || got.Check == nil || got.Check.Verdict != verdictUnsure {
		t.Fatalf("delivered: %+v %+v", got, got.Check)
	}
	if w := serve(s2, "PATCH", "/api/v1/todos/"+todo.ID, `{"done":true}`); w.Code != 200 {
		t.Fatalf("close before reopen: %d %s", w.Code, w.Body)
	}
	if got := todoNow(s2, todo.ID); got.DoneAt == nil {
		t.Fatal("user completion did not close the task")
	}
	if err := s2.reopenTodo(ctx, todo.ID); err != nil {
		t.Fatal(err)
	}
	if got := todoNow(s2, todo.ID); got.DoneAt != nil || got.Check != nil || keptCheck(s2, todo.ID) != nil {
		t.Fatalf("after a reopen: %+v %+v", got, got.Check)
	}
}
