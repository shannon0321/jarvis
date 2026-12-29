package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

func TestTaskDoneSourceSurvivesTranscriptParsing(t *testing.T) {
	for _, wrapped := range []bool{true, false} {
		t.Run(map[bool]string{true: "rendered envelope", false: "context stripped"}[wrapped], func(t *testing.T) {
			s, f := newTaskService(t)
			todo := startedTask(t, s, f)
			ctx := context.Background()
			s.superviseTodo(ctx, todo.ID, "conv1", []string{"Login test passes"}, 0)
			s.taskWorking(ctx, "box", "s1")
			text := prompts.RenderSideConversation("Did you handle a separate parser problem?")
			if !wrapped {
				text = "<persona-context>Source: another conversation.</persona-context>\n<persona-side-conversation />\nDid you handle a separate parser problem?"
			}
			line, _ := json.Marshal(map[string]any{"type": "user", "uuid": "synthetic-user", "message": map[string]any{"role": "user", "content": text}})
			items := transcript.ParseLine(1, line, &transcript.Meta{})
			if len(items) != 1 || !wrapped && strings.Contains(items[0].Text, "<persona-context") {
				t.Fatalf("unexpected parsed context: %+v", items)
			}
			items = append(items, proto.Item{Kind: proto.KindText, Role: "assistant", Text: "已告知另一会话：本会话未处理该问题"}) // i18n-ignore: synthetic regression answer
			f.setItems(items...)
			f.setSessions("box", proto.Session{MachineID: "box", SessionID: "s1", Status: proto.StatusDone})
			f.judge = `{"verdict":"done","reason":"The last reply answered the question"}`
			s.taskTurnEnded(ctx, "box", "s1")
			if todoNow(s, todo.ID).Supervision.State == reviewPending {
				t.Fatal("parsed side conversation incorrectly entered pending review")
			}
		})
	}
}

func TestTaskDonePreservesTurnSourceBeforeClipping(t *testing.T) {
	s, f := newTaskService(t)
	todo := startedTask(t, s, f)
	ask := strings.Repeat("a", 1200) + `<persona-context kind="side-conversation">Another task's question</persona-context>` + strings.Repeat("b", 1200)
	f.setItems(proto.Item{Kind: proto.KindText, Role: "user", From: "peer-agent", Text: ask},
		proto.Item{Kind: proto.KindText, Role: "assistant", Text: "Another session was informed; the task was not handled here."})
	replies, blocked := s.taskReplies(context.Background(), todo)
	if !blocked || len(replies) != 1 || replies[0].From != "peer-agent" || replies[0].Source != "peer" {
		t.Fatalf("source lost: blocked=%v replies=%+v", blocked, replies)
	}
	if strings.Contains(replies[0].Ask, "side-conversation") {
		t.Fatal("fixture must clip the envelope away so metadata is essential")
	}
}

func TestTaskDoneSourceAllowsBackgroundWorkButKeepsQueuedPeer(t *testing.T) {
	for _, tc := range []struct {
		items       []proto.Item
		wantBlocked bool
	}{
		{items: []proto.Item{{Kind: proto.KindNotice, Role: "system", Wake: true}}},
		{items: []proto.Item{{Kind: proto.KindNotice, Role: "system", Task: &proto.TaskNote{}}}},
		{items: []proto.Item{{Kind: proto.KindNotice, Role: "user", Task: &proto.TaskNote{Kind: "shell"}}}},
		{items: []proto.Item{{Kind: proto.KindNotice, Role: "system", Injected: &proto.Injected{Kind: proto.InjectedSystem, State: "supervise"}}}, wantBlocked: true},
		{items: []proto.Item{{Kind: proto.KindText, Role: "user", Injected: &proto.Injected{Kind: proto.InjectedSystem, State: "inbox"}}}, wantBlocked: true},
		{items: []proto.Item{{Kind: proto.KindText, Role: "user", Injected: &proto.Injected{Kind: proto.InjectedFollowup, State: "wake"}}}},
		{items: []proto.Item{{Kind: proto.KindText, Role: "user", Injected: &proto.Injected{Kind: proto.InjectedFollowup, State: "limit_continue"}}, {Kind: proto.KindText, Role: "user", From: "peer-agent", Queued: true}}, wantBlocked: true},
		{items: []proto.Item{{Kind: proto.KindText, Role: "user", Text: "Continue the login fix"}, {Kind: proto.KindText, Role: "user", From: "peer-agent", Text: "Unrelated question", Queued: true}}, wantBlocked: true},
		{items: []proto.Item{{Kind: proto.KindNotice, Role: "system", Task: &proto.TaskNote{}}, {Kind: proto.KindText, Role: "user", From: "peer-agent", Text: "Unrelated question", Queued: true}}, wantBlocked: true},
	} {
		_, source := taskTurnSource(Todo{}, tc.items)
		if got := source != ""; got != tc.wantBlocked {
			t.Fatalf("blocked=%v, want %v: %+v", got, tc.wantBlocked, tc.items)
		}
	}
}

func TestAutoDoneSkip(t *testing.T) {
	now := time.Now()
	reopened := now.Add(-time.Minute)
	for _, tc := range []struct {
		t      Todo
		work   time.Time
		worked bool
		want   string
	}{
		{Todo{}, now, true, "not_a_task"},
		{Todo{Origin: "c", DoneAt: &now}, now, true, "done"},
		{Todo{Origin: "c", ReopenedAt: &reopened}, now.Add(-2 * time.Minute), true, "reopened"},
		{Todo{Origin: "c", ReopenedAt: &reopened}, time.Time{}, false, "reopened"},
		{Todo{Origin: "c", ReopenedAt: &reopened}, now, true, ""},
		{Todo{Origin: "c"}, time.Time{}, false, ""},
	} {
		if got := autoDoneSkip(tc.t, tc.work, tc.worked); got != tc.want {
			t.Errorf("autoDoneSkip(%+v, worked %v) = %q, want %q", tc.t, tc.worked, got, tc.want)
		}
	}
}

func TestClipMiddle(t *testing.T) {
	if s := clipMiddle(strings.Repeat("a", 10)+strings.Repeat("b", 10), 4); s != "aaaa\n…\nbbbb" {
		t.Fatalf("clipMiddle = %q", s)
	}
}

// A legacy task joins main supervision before its judgment is marked complete. If that ledger write fails, leaving the
// turn unjudged lets the same completed work retry and reach review after the store recovers instead of stranding it.
func TestLegacyDoneRetriesSupervisionAttachAfterStoreRecovery(t *testing.T) {
	st := &ledgerDown{Store: todoTestDB(t)}
	st.down.Store(true)
	s, _ := newQuietServiceOn(t, st)
	ctx := context.Background()
	todo, err := s.createTodo(ctx, "Legacy delivery", "", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	work := time.Now().UTC()
	if _, again := s.takeTurn(ctx, todo, turnRow(proto.StatusDone, 1, "delivered"), nil,
		turnClose{Key: "legacy-turn"}, true, work, turnDone); again {
		t.Fatal("the terminated test turn was already taken")
	}
	check := taskDoneCheck{Verdict: verdictDone, Reason: "delivered"}
	s.applyTaskDone(ctx, todo, work, true, check, nil)
	if e, ok := s.turnOf(ctx, todo.ID); !ok || e.Judged != nil {
		t.Fatalf("the turn was marked judged without its supervision ledger: %+v, %v", e, ok)
	}
	if cur := todoNow(s, todo.ID); cur.DoneAt != nil || cur.Supervision != nil {
		t.Fatalf("the failed attach changed the legacy task: %+v", cur)
	}

	st.down.Store(false)
	s.applyTaskDone(ctx, todo, work, true, check, nil)
	cur := todoNow(s, todo.ID)
	if cur.DoneAt != nil || cur.Supervision == nil || cur.Supervision.Supervisor != "conv1" || cur.Supervision.State != reviewPending {
		t.Fatalf("the recovered attach did not reach main review: %+v", cur)
	}
	if e, ok := s.turnOf(ctx, todo.ID); !ok || e.Judged == nil {
		t.Fatalf("the successful retry did not record its judgment: %+v, %v", e, ok)
	}
}

func TestLegacyDoneWaitsForMainBeforeJudgment(t *testing.T) {
	s, _ := newQuietService(t)
	ctx := context.Background()
	todo, err := s.createTodo(ctx, "Legacy delivery before main", "", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	work := time.Now().UTC()
	if _, again := s.takeTurn(ctx, todo, turnRow(proto.StatusDone, 1, "delivered"), nil,
		turnClose{Key: "legacy-turn-before-main"}, true, work, turnDone); again {
		t.Fatal("the terminated test turn was already taken")
	}
	setSettings(t, s, func(v *Settings) { v.Main = "" })
	check := taskDoneCheck{Verdict: verdictDone, Reason: "delivered"}
	s.applyTaskDone(ctx, todo, work, true, check, nil)
	if e, ok := s.turnOf(ctx, todo.ID); !ok || e.Judged != nil {
		t.Fatalf("the turn was marked judged without a main reviewer: %+v, %v", e, ok)
	}
	if cur := todoNow(s, todo.ID); cur.DoneAt != nil || cur.Supervision != nil {
		t.Fatalf("the missing main changed the legacy task: %+v", cur)
	}

	setSettings(t, s, func(v *Settings) { v.Main = "conv1" })
	s.applyTaskDone(ctx, todo, work, true, check, nil)
	cur := todoNow(s, todo.ID)
	if cur.DoneAt != nil || cur.Supervision == nil || cur.Supervision.Supervisor != "conv1" || cur.Supervision.State != reviewPending {
		t.Fatalf("the configured main did not receive the legacy review: %+v", cur)
	}
	if e, ok := s.turnOf(ctx, todo.ID); !ok || e.Judged == nil {
		t.Fatalf("the main-supervised retry did not record its judgment: %+v, %v", e, ok)
	}
}

func TestSameRequest(t *testing.T) {
	if !sameRequest("<persona-context kind=\"context\">x</persona-context>\niPad 横屏时登录页崩溃，修好并补测试", "iPad 横屏时登录页崩溃，修好并补测试") ||
		sameRequest("再把「全部 N」挪到最左边", "iPad 横屏时登录页崩溃，修好并补测试") {
		t.Fatal("sameRequest")
	}
}

type ledgerDown struct {
	*managerstore.Store
	down atomic.Bool
}

func (d *ledgerDown) PutTodoSupervision(ctx context.Context, r managerstore.TodoSupervisionRow) error {
	if d.down.Load() {
		return errors.New("the database did not answer")
	}
	return d.Store.PutTodoSupervision(ctx, r)
}
