package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// The hub's end-to-end tests of tasks (real todos, a real node) are hub/tasks_test.go; these need the assistant's own
// state or timing.

// toolTaskPlan is task_plan from the conversation sessionID on the main machine.
func (s *Service) toolTaskPlan(ctx context.Context, sessionID string, args json.RawMessage) (string, error) {
	res, err := s.toolTaskPlanFrom(ctx, s.mainMachine(ctx), sessionID, args)
	return resultText(res), err
}

// planTasksIn is the task_plan of tasks from the conversation sessionID on the main machine, planned as the hub's own
// code plans: tasks that carry what no tool call may say (a launcher, a permission, a placement).
func (s *Service) planTasksIn(ctx context.Context, sessionID string, tasks ...PlanTask) (string, error) {
	res, err := s.planTasks(ctx, s.mainMachine(ctx), sessionID, tasks)
	return resultText(res), err
}

// newTaskService is an assistant on a fake hub with machine box, whose task agents are followed at once.
func newTaskService(t *testing.T) (*Service, *fakeHub) {
	t.Helper()
	return newTaskServiceOn(t, nil)
}

// newTaskServiceOn is newTaskService with st as its database (nil: none).
func newTaskServiceOn(t testing.TB, st Store) (*Service, *fakeHub) {
	t.Helper()
	f := newFakeHub()
	f.sessions["box"] = nil
	f.settings = &Settings{Timezone: "Asia/Shanghai"}
	if st == nil {
		return storelessService(t, f), f
	}
	return newServiceOn(t, f, st), f
}

func planArgs() json.RawMessage {
	raw, _ := json.Marshal(map[string]any{"tasks": []map[string]any{{
		"title": "修登录崩溃", "prompt": "iPad 横屏时登录页崩溃，修好并补测试", "machine": "box", "cwd": "/code/app",
		"role": "worker",
	}}})
	return raw
}

func waitFor(t testing.TB, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func feedKinds(s *Service, conv string) string {
	items, _, _ := s.feed(context.Background(), conv, time.Time{})
	var out []string
	for _, it := range items {
		out = append(out, it.Kind)
	}
	return strings.Join(out, ",")
}

// startedTask opens a task from conv1 and waits for its agent (s1 on box) to be linked.
func startedTask(t *testing.T, s *Service, f *fakeHub) Todo {
	t.Helper()
	if _, err := s.toolTaskPlan(context.Background(), "conv1", planArgs()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the link", func() bool { return len(onlyTodo(s).Agents) == 1 })
	return onlyTodo(s)
}

func dispatchLegacyReadonlyTask(t *testing.T, s *Service, task PlanTask) Todo {
	t.Helper()
	task.Machine, task.Cwd = "box", "/code/app"
	id := saveStoredPlan(t, s, "conv1", task)
	p, err := dispatchStoredPlan(t.Context(), s, id)
	if err != nil {
		t.Fatal(err)
	}
	todoID := p.Tasks[0].TodoID
	waitFor(t, "the worker link", func() bool { return len(todoNow(s, todoID).Agents) == 1 })
	return markLegacyReadonly(t, s, todoID)
}

func markLegacyReadonly(t *testing.T, s *Service, id string) Todo {
	t.Helper()
	_, _, err := s.updateSupervisionGuarded(context.Background(), id, nil, func(v *Supervision) bool {
		v.Control.Readonly = true
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	return todoNow(s, id)
}

func TestTransientStartErr(t *testing.T) {
	for _, c := range []struct {
		err  error
		want bool
	}{
		{rpc.ErrClosed, true},
		{fmt.Errorf("box: %w", apierr.ErrOffline), true},
		{fmt.Errorf("wrapped: %w", rpc.ErrClosed), true},
		{&rpc.Error{Message: "rpc: connection closed"}, true}, // a link further on dropped
		{&rpc.Error{Code: proto.CodeTerminalNotReady, Message: "pane_send_failed: …"}, true},
		{&rpc.Error{Message: "session.start: no such launcher"}, false},
		{errors.New("launcher not found"), false},
	} {
		if got := transientStartErr(c.err); got != c.want {
			t.Errorf("transientStartErr(%v) = %v", c.err, got)
		}
	}
}

// When the task's agent ends a turn and waits for nothing, the conversation gets one receipt with the agent's last
// words and its PR; the next turn's end after more work gets another.
func TestTaskReceipt(t *testing.T) {
	s, f := newTaskService(t)
	todo := startedTask(t, s, f)
	ctx := context.Background()
	turn := func(status, text string) {
		f.setSessions("box", proto.Session{SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: status, LastText: text,
			UpdatedAt: time.Now()})
		if status == proto.StatusWorking {
			s.taskWorking(ctx, "box", "s1")
		} else {
			s.taskTurnEnded(ctx, "box", "s1")
		}
	}
	turn(proto.StatusWorking, "")
	turn(proto.StatusDone, "修好了，提了 https://github.com/o/r/pull/901")
	items, _, _ := s.feed(ctx, "conv1", time.Time{})
	var rb receiptBody
	_ = json.Unmarshal(items[len(items)-1].Body, &rb)
	if items[len(items)-1].Kind != feedReceipt || rb.State != "done" || rb.PR != "https://github.com/o/r/pull/901" || rb.Title != "修登录崩溃" {
		t.Fatalf("receipt = %+v", rb)
	}
	// The same stillness again is no new receipt.
	turn(proto.StatusIdle, "修好了")
	if n := strings.Count(feedKinds(s, "conv1"), "receipt"); n != 1 {
		t.Fatalf("%d receipts", n)
	}
	time.Sleep(5 * time.Millisecond)
	turn(proto.StatusWorking, "")
	s.tasks.mu.Lock()
	noted := s.tasks.working[todo.ID].After(s.tasks.receipted[todo.ID])
	s.tasks.mu.Unlock()
	if !noted {
		t.Fatal("the new work is not noted")
	}
	turn(proto.StatusDone, "又改了一处")
	if n := strings.Count(feedKinds(s, "conv1"), "receipt"); n != 2 {
		t.Fatalf("%d receipts after more work", n)
	}
}

// A turn that ends to wait for its background workflow is no end of the task (#2935): the hub reports the agent
// working (backgroundState) while the run goes on, so no receipt, nothing judged or closed; the turn its notification
// wakes is judged as usual.
func TestTaskReceiptWaitsForWorkflow(t *testing.T) {
	s, f := newTaskService(t)
	startedTask(t, s, f)
	ctx := context.Background()
	run := proto.Workflow{TaskID: "w1", RunID: "wf_1", Name: "parity-audit", Status: proto.WorkflowRunning, Running: true}
	f.setSessions("box", proto.Session{SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusWorking,
		State: proto.StateWorking, UpdatedAt: time.Now()})
	s.taskWorking(ctx, "box", "s1")
	f.setSessions("box", proto.Session{SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusDone,
		State: proto.StateWorking, LastText: "审计在后台跑，等它的结果", UpdatedAt: time.Now(), Workflows: []proto.Workflow{run},
		Background: []proto.BackgroundTask{{ID: "w1", Kind: "workflow", RunID: "wf_1"}}})
	s.taskTurnEnded(ctx, "box", "s1")
	if n := strings.Count(feedKinds(s, "conv1"), "receipt"); n != 0 {
		t.Fatalf("%d receipts while the workflow runs", n)
	}
	run.Status, run.Running = proto.WorkflowCompleted, false
	f.setSessions("box", proto.Session{SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusDone,
		State: proto.StateUnread, LastText: "审计做完了，清单在 #1", UpdatedAt: time.Now(), Workflows: []proto.Workflow{run}, WokeByTask: true})
	s.taskTurnEnded(ctx, "box", "s1")
	if n := strings.Count(feedKinds(s, "conv1"), "receipt"); n != 1 {
		t.Fatalf("%d receipts after the workflow", n)
	}
}

func TestResolutionAnswer(t *testing.T) {
	yes, no := true, false
	q := proto.Interaction{Kind: proto.IxQuestion, Questions: []proto.Question{{Question: "怎么改？"}}}
	for _, c := range []struct {
		ix   proto.Interaction
		r    proto.Resolution
		want string
	}{
		{q, proto.Resolution{Answers: map[string]string{"怎么改？": "B"}}, "B"},
		{q, proto.Resolution{Dismiss: true}, "忽略了"},
		{proto.Interaction{Kind: proto.IxPlan}, proto.Resolution{Approve: &yes}, "批准了"},
		{proto.Interaction{Kind: proto.IxPermission}, proto.Resolution{Allow: &no, Message: "先别跑"}, "拒绝了：先别跑"},
	} {
		if got := resolutionAnswer("", c.ix, c.r); got != c.want {
			t.Errorf("resolutionAnswer(%+v) = %q, want %q", c.r, got, c.want)
		}
	}
	if got := interactionQuestion("", proto.Interaction{Kind: proto.IxPlan}); got != "批准计划" {
		t.Errorf("plan question = %q", got)
	}
}

// A todo the user reopened is not closed again by the work before it, nor when that is not known (a receipt lost to
// a restart); a todo made by hand is never closed by the judge: in neither is the model asked.
func TestAutoFinishLeavesAReopenedTask(t *testing.T) {
	s, f := newTaskService(t)
	f.judge = `{"verdict":"done","reason":"做完了"}`
	reopened := time.Now().Add(-time.Minute)
	putTodo(s, Todo{ID: "todo_r", Title: "修", Origin: "conv1", ReopenedAt: &reopened, CreatedAt: reopened.Add(-time.Hour),
		Agents: []TodoAgent{{MachineID: "box", SessionID: "s9"}}})
	f.setSessions("box", proto.Session{MachineID: "box", SessionID: "s9", Status: proto.StatusDone})
	f.setItems(proto.Item{Kind: proto.KindText, Role: "assistant", Text: "全部做完了，PR 已合并"})
	putTodo(s, Todo{ID: "todo_h", Title: "自己记的事", CreatedAt: reopened})
	s.autoFinishTask(todoNow(s, "todo_r"), reopened.Add(-time.Second), true)
	s.autoFinishTask(todoNow(s, "todo_r"), time.Time{}, false)
	s.autoFinishTask(todoNow(s, "todo_h"), time.Now(), true)
	if todoNow(s, "todo_r").DoneAt != nil || todoNow(s, "todo_h").DoneAt != nil || f.judged != 0 {
		t.Fatalf("closed: %+v %+v, %d judgments", todoNow(s, "todo_r"), todoNow(s, "todo_h"), f.judged)
	}
	// Work after the reopen is checked deterministically without calling a model and never closed automatically (#5732).
	s.autoFinishTask(todoNow(s, "todo_r"), time.Now(), true)
	if got := todoNow(s, "todo_r"); got.DoneAt != nil || got.Check == nil || got.Check.Verdict != verdictUnsure || f.judged != 0 {
		t.Fatalf("not checked after new work: %+v, %d judgments", got, f.judged)
	}
}

// The agent of a task the supervisor accepted is sent more on its card and works again: the task is open again while
// again while it does, and the turn's end is followed as ever — cut off by the model service, an interrupted receipt; a
// finished one, a done receipt and a new delivery judgment, still without automatic closure (#5892, #5732).
func TestClosedTaskReopensWhenItsAgentWorksAgain(t *testing.T) {
	s, f := newTaskService(t)
	setSettings(t, s, func(v *Settings) { v.Main = "conv1" })
	todo := startedTask(t, s, f)
	ctx := context.Background()
	agentTurn(s, f, proto.StatusWorking, "", 0)
	agentTurn(s, f, proto.StatusDone, "设计稿写好了", 0)
	if _, err := acceptUncriteria(s, todo.ID); err != nil {
		t.Fatalf("accept before more work: %v", err)
	}
	if _, ok := s.taskOf(ctx, "box", "s1"); ok {
		t.Fatal("a closed task still follows its agent")
	}
	time.Sleep(5 * time.Millisecond)
	if _, err := s.routeToTask(ctx, "conv1", todo.ID, "Please continue with the remaining cases"); err != nil {
		t.Fatalf("send more after acceptance: %v", err)
	}
	agentTurn(s, f, proto.StatusWorking, "", 0)
	got := todoNow(s, todo.ID)
	if got.DoneAt != nil || got.ReopenedAt == nil || got.DoneBy != "" || got.DoneReason != "" {
		t.Fatalf("still closed while its agent works again: %+v", got)
	}
	if _, ok := s.taskOf(ctx, "box", "s1"); !ok {
		t.Fatal("the agent no longer counts for the task")
	}
	s.tasks.mu.Lock()
	noted := s.tasks.working[todo.ID].After(*got.ReopenedAt)
	s.tasks.mu.Unlock()
	if !noted {
		t.Fatal("the work is not noted after the reopen: the judge would not look at it")
	}

	lastReceipt := func() receiptBody {
		items, _, _ := s.feed(ctx, "conv1", time.Time{})
		var rb receiptBody
		_ = json.Unmarshal(items[len(items)-1].Body, &rb)
		if items[len(items)-1].Kind != feedReceipt {
			t.Fatalf("last feed item is %s, not a receipt", items[len(items)-1].Kind)
		}
		return rb
	}
	agentTurn(s, f, proto.StatusDone, "API Error: 503 upstream unavailable", 0)
	if rb := lastReceipt(); rb.State != "interrupted" {
		t.Fatalf("a cut-off turn of the reopened task: receipt = %+v", rb)
	}
	if todoNow(s, todo.ID).DoneAt != nil {
		t.Fatal("closed on a cut-off turn")
	}

	f.judge = `{"verdict":"done","reason":"做完了"}`
	time.Sleep(5 * time.Millisecond)
	agentTurn(s, f, proto.StatusWorking, "", 0)
	agentTurn(s, f, proto.StatusDone, "总览出好了", 0)
	if rb := lastReceipt(); rb.State != "done" {
		t.Fatalf("a finished turn of the reopened task: receipt = %+v", rb)
	}
	if got := todoNow(s, todo.ID); got.DoneAt != nil || got.Supervision.State != reviewPending {
		t.Fatalf("the reopened task did not wait for its supervisor: %+v", got)
	}
}

// Only a task the hub judged done or its supervisor accepted opens again, and only for an agent that still belongs to it: not
// a cancelled task or one the user closed (done by hand while its agent still started, #2954), not one whose start failed (that goes
// through Retry), not one the agent was released or dismissed from, and not when the agent works for an open todo now. An
// accepted one only when its conversation or supervisor sent the agent more since, whether or not its plan started the
// agent: any other turn of it is other work (#6726, #7539). The send goes through noteAgentSend, and its turn starts before
// the send returns: the task stays closed until the send's answer is in, and reopens then.
func TestWhichClosedTaskReopens(t *testing.T) {
	done := time.Now().Add(-time.Hour)
	released := done.Add(time.Minute)
	task := func(doneBy string, a TodoAgent) Todo {
		return Todo{ID: "todo_a", Title: "a", Origin: "conv1", CreatedAt: done, DoneAt: &done, DoneBy: doneBy, Agents: []TodoAgent{a}}
	}
	s1 := TodoAgent{MachineID: "box", SessionID: "s1"}
	failed := task(managerstore.DoneByAuto, s1)
	failed.DoneAt, failed.DoneBy, failed.StartFailedAt, failed.StartError = nil, "", &done, "no such launcher"
	accepted := task(managerstore.DoneByReview, s1)
	accepted.Supervision = &Supervision{State: reviewAccepted}
	legacyCancelled := task(managerstore.DoneByReview, s1)
	legacyCancelled.Supervision = &Supervision{State: reviewCancelled}
	handedOn := task(managerstore.DoneByReview, s1) // its supervision moved to conv2
	handedOn.Supervision = &Supervision{Supervisor: "conv2", State: reviewAccepted}
	planned := task(managerstore.DoneByReview, s1) // its plan started the agent
	planned.PlanID, planned.Supervision = "plan_1", &Supervision{State: reviewAccepted}
	for _, c := range []struct {
		name  string
		todos []Todo
		from  string // the conversation that last sent the agent text ("": none)
		early bool   // that send went before the acceptance
		// reopens: the turn opens it again
		reopens bool
	}{
		{"judged done", []Todo{task(managerstore.DoneByAuto, s1)}, "", false, true},
		{"accepted, its plan started the agent", []Todo{planned}, "", false, false},
		{"accepted, its plan started the agent, its conversation sent more", []Todo{planned}, "conv1", false, true},
		{"accepted, its plan started the agent, sent before the acceptance", []Todo{planned}, "conv1", true, false},
		{"reviewed, other work", []Todo{task(managerstore.DoneByReview, s1)}, "", false, false},
		{"accepted, other work", []Todo{accepted}, "", false, false},
		{"accepted, its conversation sent more", []Todo{accepted}, "conv1", false, true},
		{"reviewed, its conversation sent more", []Todo{task(managerstore.DoneByReview, s1)}, "conv1", false, true},
		{"accepted, its supervisor sent more", []Todo{handedOn}, "conv2", false, true},
		{"accepted, another conversation sent", []Todo{accepted}, "conv9", false, false},
		{"accepted, sent before the acceptance", []Todo{accepted}, "conv1", true, false},
		{"cancelled", []Todo{task(managerstore.DoneByCancelled, s1)}, "", false, false},
		{"legacy cancelled", []Todo{legacyCancelled}, "", false, false},
		{"closed by the user", []Todo{task("", s1)}, "", false, false},
		{"start failed", []Todo{failed}, "", false, false},
		{"released", []Todo{task(managerstore.DoneByAuto, TodoAgent{MachineID: "box", SessionID: "s1", ReleasedAt: &released})}, "", false, false},
		{"dismissed", []Todo{task(managerstore.DoneByAuto, TodoAgent{MachineID: "box", SessionID: "s1", DismissedAt: &released})}, "", false, false},
		{"works for an open todo", []Todo{task(managerstore.DoneByAuto, s1), {ID: "todo_h", Title: "自己记的事", CreatedAt: done, Agents: []TodoAgent{s1}}}, "", false, false},
		{"another agent", []Todo{task(managerstore.DoneByAuto, TodoAgent{MachineID: "box", SessionID: "s2"})}, "", false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			s, f := newTaskService(t)
			var note *agentSendNote
			noted := func() {
				var err error
				if note, err = s.noteAgentSend(ctx, c.from, "box", "s1", "", "More for it"); err != nil {
					t.Fatal(err)
				}
			}
			if c.from != "" && c.early { // sent while the task was open still
				noted()
			}
			for _, td := range c.todos {
				if v := td.Supervision; v != nil { // its own: another case's service still reads the table's, or changed it
					own := *v
					td.Supervision = &own
				}
				putTodo(s, td)
			}
			if c.from != "" && !c.early {
				noted()
			}
			agentTurn(s, f, proto.StatusWorking, "", 0) // its turn starts before the send returns
			if note != nil {
				if got := todoNow(s, "todo_a"); got.DoneAt == nil {
					t.Fatalf("reopened before the send's answer was in: %+v", got)
				}
				note.sent(ctx, nil)
			}
			got := todoNow(s, "todo_a")
			if reopened := got.DoneAt == nil && got.ReopenedAt != nil; reopened != c.reopens {
				t.Fatalf("reopened = %v, want %v: %+v", reopened, c.reopens, got)
			}
		})
	}
}

// An accepted task whose agent goes on with other work stays accepted (#6726): a turn nobody sent it, and one another
// conversation's agent_send started, leave it closed; its own conversation's agent_send, or the owner's message on its
// card (routeToTask), open it again.
func TestAcceptedTaskReopensOnlyForItsOwnWork(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	const sid = "s1abcdef"
	turn := func(state string) {
		status := proto.StatusIdle
		if state == proto.StateWorking {
			status = proto.StatusWorking
		}
		f.setSessions("box", proto.Session{SessionID: sid, MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: status,
			State: state, UpdatedAt: time.Now()})
		if state == proto.StateWorking {
			s.taskWorking(ctx, "box", sid)
		}
	}
	accept := func() {
		done := time.Now()
		putTodo(s, Todo{ID: "todo_a", Title: "写方案", Origin: "conv1", CreatedAt: done.Add(-time.Hour), DoneAt: &done,
			DoneBy: managerstore.DoneByReview, Supervision: &Supervision{Supervisor: "conv1", State: reviewAccepted},
			Agents: []TodoAgent{{MachineID: "box", SessionID: sid}}})
		todoEdit := s.todos.Edit()
		todoEdit.DeactivateAgent([2]string{"box", sid}) // closed again: as setTodoRow does
		todoEdit.Close()
		turn(proto.StateIdle)
		time.Sleep(5 * time.Millisecond)
	}
	open := func() bool { return todoNow(s, "todo_a").DoneAt == nil }
	send := func(from, text string) {
		t.Helper()
		if _, err := runJSON(t, s, from, "agent_send", map[string]any{"session_id": sid, "text": text}); err != nil {
			t.Fatalf("agent_send from %s: %v", from, err)
		}
	}

	accept()
	turn(proto.StateWorking) // its own timer, a message from another session, the owner in its own session
	if open() {
		t.Fatal("a turn nobody sent for the task reopened it")
	}
	turn(proto.StateIdle)
	send("conv7", "顺便看下 520 的盯盘")
	turn(proto.StateWorking)
	if open() {
		t.Fatal("another conversation's agent_send reopened it")
	}
	turn(proto.StateIdle)
	send("conv1", "第三节再补一张表")
	turn(proto.StateWorking)
	if got := todoNow(s, "todo_a"); got.DoneAt != nil || got.ReopenedAt == nil {
		t.Fatalf("its own conversation's agent_send did not reopen it: %+v", got)
	}

	accept()
	turn(proto.StateIdle)
	if _, err := s.routeToTask(ctx, "conv1", "todo_a", "结论那段再短一点"); err != nil {
		t.Fatalf("the owner's message on the card: %v", err)
	}
	turn(proto.StateWorking)
	if !open() {
		t.Fatal("the owner's message on its card did not reopen it")
	}
}

func TestAgentAndTodoLinks(t *testing.T) {
	web := "https://hub.example.com"
	for _, c := range []struct{ got, want string }{
		{sessionLink(web, "mac-a", "b00502b8-82a3", false), web + "/s/mac-a/b00502b8-82a3"},
		{sessionLink(web, "mac a", "x/y", false), web + "/s/mac%20a/x%2Fy"},
		{sessionLink(web, "mac-a", "c1", true), web + "/persona/c1"},
		{todoLink(web, "todo_1"), web + "/todos/todo_1"},
		{todoLink(web, "a b"), web + "/todos/a%20b"},
		{sessionLink("", "mac-a", "c1", false), ""},
		{todoLink("", "todo_1"), ""},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
}

// Every task_plan call dispatches immediately without waiting for approval, regardless of turn source or space, emitting zero open approval plan frames while keeping ask_question interaction cards intact.
func TestTaskPlanAlwaysDispatchesWithoutApproval(t *testing.T) {
	plan, _ := json.Marshal(map[string]any{"tasks": []map[string]any{{
		"title": "修登录崩溃", "prompt": "iPad 横屏时登录页崩溃，修好并补测试", "machine": "box", "cwd": "/code/app",
		"done_when": []string{"登录页不再崩溃"},
	}}})
	mixed, _ := json.Marshal(map[string]any{"tasks": []map[string]any{
		{"title": "修登录崩溃", "prompt": "修", "machine": "box", "cwd": "/code/app", "done_when": []string{"修好"}},
		{"title": "顺便升级依赖", "prompt": "升级", "machine": "box", "cwd": "/code/app", "done_when": []string{"升级完"}},
	}})

	assertImmediateDispatch := func(t *testing.T, s *Service, f *fakeHub, conv string, args json.RawMessage, wantStarts int) {
		t.Helper()
		res, err := s.runToolResult(t.Context(), s.mainMachine(t.Context()), conv, "task_plan", args)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(resultText(res), fmt.Sprintf("Queued %d task(s) for dispatch", wantStarts)) || strings.Contains(resultText(res), "nothing has started") {
			t.Fatalf("result = %q", resultText(res))
		}
		waitFor(t, "the agents to start", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.starts) == wantStarts })
		_, plans, err := s.feed(context.Background(), conv, time.Time{})
		if err != nil || len(plans) != 1 {
			t.Fatalf("feed plans: %+v (%v)", plans, err)
		}
		for _, p := range plans {
			if p.State != planStarted {
				t.Fatalf("expected started plan, got %+v", p)
			}
			var todos []string
			for _, task := range p.Tasks {
				todos = append(todos, task.TodoID)
			}
			assertPlanReceipt(t, res, p.ID, wantStarts, todos)
		}
		f.mu.Lock()
		for _, tl := range f.told {
			if tl.event == "assistant.task_plan" && strings.Contains(string(tl.params), `"state":"open"`) {
				f.mu.Unlock()
				t.Fatalf("emitted open approval plan frame: %s", tl.params)
			}
		}
		f.mu.Unlock()
	}

	t.Run("owner turn", func(t *testing.T) {
		s, f := newTaskService(t)
		assertImmediateDispatch(t, s, f, "conv1", plan, 1)
	})

	t.Run("supervision turn and mixed tasks", func(t *testing.T) {
		s, f := newTaskService(t)
		s.turnCtx.Ended("conv1")
		givenPersonaTurn(s, "conv1", &proto.MessageSource{Kind: proto.SourceSupervision}, "x")
		assertImmediateDispatch(t, s, f, "conv1", mixed, 2)
	})

	t.Run("ask_question interaction cards still register and resolve", func(t *testing.T) {
		s, _ := newTaskService(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		ix := proto.Interaction{
			ID: "ask_1", MachineID: "box", SessionID: "conv1", Kind: proto.IxQuestion,
			Questions: []proto.Question{{Question: "Which target?", Options: []proto.QuestionOption{{Label: "Staging"}, {Label: "Prod"}}}},
		}
		done := make(chan proto.Resolution, 1)
		go func() {
			r, _ := s.nodeInteraction(ctx, ix)
			done <- r
		}()
		waitFor(t, "question card pending", func() bool {
			s.fleet.mu.Lock()
			defer s.fleet.mu.Unlock()
			return s.fleet.interactions["ask_1"] != nil
		})
		if err := s.resolve("ask_1", proto.Resolution{Answers: map[string]string{"Which target?": "Staging"}}); err != nil {
			t.Fatal(err)
		}
		got := <-done
		if got.Answers["Which target?"] != "Staging" {
			t.Fatalf("question resolution = %+v", got)
		}
	})
}

func assertPlanReceipt(t *testing.T, result proto.ToolResult, planID string, count int, todoIDs []string) {
	t.Helper()
	r := workReceipt(t, "task_plan", result)
	if result.IsError || r.PlanID != planID || r.Count != count || !slices.Equal(r.TodoIDs, todoIDs) {
		t.Fatalf("receipt does not match dispatched plan %s with to-dos %q: %+v", planID, todoIDs, r)
	}
}

type refusePlanTodoStore struct{ *managerstore.Store }

func (st refusePlanTodoStore) CreateTodo(ctx context.Context, row managerstore.TodoRow) error {
	if row.Notes == "Fail this write" {
		return errors.New("fixture refused the to-do write")
	}
	return st.Store.CreateTodo(ctx, row)
}

func TestTaskPlanReceiptNamesOnlyCommittedTodos(t *testing.T) {
	s, _ := newQuietServiceOn(t, refusePlanTodoStore{todoTestDB(t)})
	d := profileToolsDevices(s)
	d.setSessions("server", []proto.Session{{SessionID: "conv1", Assistant: true, Status: proto.StatusIdle}})
	d.add("box", "Box")
	res := profileMCPCall(t, s, "conv1", "task_plan", json.RawMessage(`{"tasks":[
		{"title":"Same title","prompt":"Accept this write","machine":"box","cwd":"/code/app"},
		{"title":"Same title","prompt":"Fail this write","machine":"box","cwd":"/code/app"}
	]}`), true, false)
	plan := planOf(t, s, "conv1")
	if plan.Tasks[0].TodoID == "" || plan.Tasks[1].TodoID != "" ||
		!strings.Contains(resultText(res), "dispatch failed: fixture refused the to-do write") {
		t.Fatalf("dispatch: %+v, result %q", plan.Tasks, resultText(res))
	}
	assertPlanReceipt(t, res, plan.ID, 2, []string{plan.Tasks[0].TodoID})
}

// A task the user finishes while its agent is still starting (a busy machine takes minutes, #1396) stays done: no
// start error over it, the agent that did start stays in the task — so the close loop (tasks_close.go) retires it
// instead of it working for no task at all (#2954).
func TestTaskFinishedWhileItsAgentStarts(t *testing.T) {
	ctx := context.Background()
	s, f := newTaskService(t)
	todo, err := s.createTodo(ctx, "修登录崩溃", "修好并补测试", "conv1", "plan_x")
	if err != nil {
		t.Fatal(err)
	}
	// "Done", tapped while the start is on its way: PATCH /api/v1/todos/{id} {"done":true}.
	done := time.Now().UTC()
	if _, ok := s.applyTodoRow(ctx, todo.ID, managerstore.TodoRow{ID: todo.ID, Title: todo.Title, Notes: todo.Notes,
		CreatedAt: todo.CreatedAt, UpdatedAt: done, DoneAt: &done}); !ok {
		t.Fatal("applyTodoRow")
	}
	// ... and the start finishes after it.
	s.startPlanTask("plan_x", "conv1", 0, PlanTask{Title: todo.Title, Prompt: "修好并补测试", Machine: "box",
		Cwd: "/code/app", Permission: "bypassPermissions", TodoID: todo.ID}, false)

	f.mu.Lock()
	starts := len(f.starts)
	f.mu.Unlock()
	if starts != 1 {
		t.Fatalf("session.start calls = %d", starts)
	}
	got := todoNow(s, todo.ID)
	if got.DoneAt == nil || !got.DoneAt.Equal(done) {
		t.Fatalf("the task the user finished is not done any more: %v", got.DoneAt)
	}
	if got.StartError != "" {
		t.Fatalf("the task the user finished shows a start error: %q", got.StartError)
	}
	if st := taskState(got, nil); st != "done" {
		t.Fatalf("the task the user finished reads as %q", st)
	}
	if len(got.Agents) != 1 || got.Agents[0].SessionID != "s1" || got.Agents[0].MachineID != "box" || got.Agents[0].ReleasedAt != nil {
		t.Fatalf("the agent that started is not kept in the task: %+v", got.Agents)
	}

	// "Retry" would reopen the task the user finished: it is not a failed start, so it is refused.
	if _, err := s.retryTask(ctx, todo.ID); !errors.Is(err, errTaskNotRetryable) {
		t.Fatalf("retry answered %v", err)
	}
	if got := todoNow(s, todo.ID); got.DoneAt == nil {
		t.Fatalf("retry reopened the task the user finished")
	}

	// The agent that started is a done task's agent: once still, the close loop retires it.
	old := taskCloseIdle
	taskCloseIdle = 0
	t.Cleanup(func() { taskCloseIdle = old })
	f.setSessions("box", idleAgent(time.Now().Add(-time.Hour)))
	s.closeDoneTaskAgents(ctx, taskCloseRefused{}, doneSeen{})
	if got := f.retires(); len(got) != 1 || got[0] != "s1" {
		t.Fatalf("the agent that started is not retired: %v", got)
	}
}

// gatedPlanStore holds each read of a started plan until all n writers of its tasks have come: n reads held together
// (writers that do not lock the plan, each about to write back a copy without the others' fields), or every writer not
// through yet holding or waiting on the plan's lock (patchPlanTask). Either way the writes overlap as much as they can.
type gatedPlanStore struct {
	*profileTaskStore
	s        *Service
	mu       sync.Mutex
	n        int // the reads to hold (0: none)
	reading  int // held now
	released int // let through
	timedOut bool
	// then runs once, right after the next read of a started plan: another writer landing before the reader writes.
	then func(id string)
}

func newGatedPlanStore() *gatedPlanStore {
	return &gatedPlanStore{profileTaskStore: &profileTaskStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}}}
}

// hold makes the next n reads of a started plan wait for each other (gatedPlanStore).
func (st *gatedPlanStore) hold(n int) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.n, st.reading, st.released, st.timedOut = n, 0, 0, false
}

// done is whether all the held reads were let through, and whether one of them waited in vain.
func (st *gatedPlanStore) done() (bool, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.released >= st.n, st.timedOut
}

func (st *gatedPlanStore) TaskPlan(ctx context.Context, id string) (*managerstore.TaskPlanRow, error) {
	row, err := st.profileTaskStore.TaskPlan(ctx, id)
	if err != nil || row.State != planStarted {
		return row, err
	}
	st.mu.Lock()
	then, held := st.then, st.reading+st.released < st.n
	st.then = nil
	if held {
		st.reading++
	}
	st.mu.Unlock()
	if then != nil {
		then(id)
	}
	if !held {
		return row, nil
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) { // sleep-ok: polls the plan lock's waiter count, which nothing signals, until the deadline
		st.mu.Lock()
		left, late := st.n-st.released, time.Now().After(deadline)
		if st.reading >= left || st.s.tasks.planEdits.waiting(id) >= left || late {
			st.timedOut = st.timedOut || late
			st.reading--
			st.released++
			st.mu.Unlock()
			return row, nil
		}
		st.mu.Unlock()
	}
}

// setTask changes task i of plan id as another writer would, past the assistant.
func (st *gatedPlanStore) setTask(id string, i int, change func(*PlanTask)) {
	st.planMu.Lock()
	defer st.planMu.Unlock()
	row := st.plans[id]
	p := planFromRow(row)
	change(&p.Tasks[i])
	row.Tasks, _ = json.Marshal(p.Tasks)
	st.plans[id] = row
}

// startTogetherHub is a fake hub whose machines answer no session.start until n have come: starts that fail together,
// each past the launcher's health check before the first failure counts against it. It keeps the last plan the apps
// were told of.
type startTogetherHub struct {
	*fakeHub
	mu       sync.Mutex
	n, came  int
	all      chan struct{} // closed when n came
	lastPlan *TaskPlan
}

func (h *startTogetherHub) Broadcast(ctx context.Context, b Broadcast) {
	var ev struct {
		Type string    `json:"type"`
		Plan *TaskPlan `json:"plan"`
	}
	if json.Unmarshal(b.Message, &ev) == nil && ev.Type == "task_plan" {
		h.mu.Lock()
		h.lastPlan = ev.Plan
		h.mu.Unlock()
	}
	h.fakeHub.Broadcast(ctx, b)
}

func (h *startTogetherHub) DeviceCall(ctx context.Context, p DeviceCall) (json.RawMessage, error) {
	if p.Method == DeviceSessionStart {
		h.mu.Lock()
		if h.came++; h.came == h.n {
			close(h.all)
		}
		h.mu.Unlock()
		select {
		case <-h.all:
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
	}
	return h.fakeHub.DeviceCall(ctx, p)
}

// planTasks is a plan of n tasks on box, task i titled "task i".
func planTasks(n int) json.RawMessage {
	var tasks []map[string]any
	for i := range n {
		tasks = append(tasks, map[string]any{"title": fmt.Sprintf("task %d", i), "prompt": fmt.Sprintf("look at part %d", i),
			"machine": "box", "cwd": "/code/app"})
	}
	raw, _ := json.Marshal(map[string]any{"tasks": tasks})
	return raw
}

// storedPlan is the one plan st has.
func storedPlan(t *testing.T, st *gatedPlanStore) *TaskPlan {
	t.Helper()
	st.planMu.Lock()
	defer st.planMu.Unlock()
	if len(st.plans) != 1 {
		t.Fatalf("%d plans", len(st.plans))
	}
	for _, row := range st.plans {
		return planFromRow(row)
	}
	return nil
}

// Tasks of one plan whose starts fail together each keep their error, with its code for the card's remedy: each failed
// start wrote back the plan it read before the others wrote theirs, so only the last one's error stayed (#2192).
func TestPlanTasksFailingTogetherAllKeepTheirError(t *testing.T) {
	const n = 4
	st := newGatedPlanStore()
	f := newFakeHub()
	f.sessions["box"] = nil
	f.settings = &Settings{Timezone: "Asia/Shanghai"}
	f.failStart = &rpc.Error{Code: proto.CodeLauncherMissing, Message: "terminal has no launcher", Data: json.RawMessage(`{"where":"terminal","launcher":"work"}`)}
	h := &startTogetherHub{fakeHub: f, n: n, all: make(chan struct{})}
	s := withSettings(t, f, New(Options{Hub: h, Store: func() Store { return st }, Logf: testLogf(t)}))
	st.s = s
	st.hold(n)
	if _, err := s.toolTaskPlan(context.Background(), "conv1", planTasks(n)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "every start's failure to be written", func() bool {
		done, _ := st.done()
		return done && s.tasks.planEdits.len() == 0
	})
	if _, timedOut := st.done(); timedOut {
		t.Fatal("the plan's writers did not all come")
	}
	h.mu.Lock()
	told := h.lastPlan
	h.mu.Unlock()
	for what, p := range map[string]*TaskPlan{"stored": storedPlan(t, st), "told to the apps last": told} {
		if p == nil || len(p.Tasks) != n {
			t.Fatalf("%s plan: %+v", what, p)
		}
		for i, task := range p.Tasks {
			if task.TodoID == "" || task.Error == "" || task.ErrorCode != proto.CodeLauncherMissing || task.ErrorArgs["launcher"] != "work" {
				t.Errorf("%s plan: task %d lost its start error: %+v", what, i, task)
			}
		}
	}
}

// Tasks moved to another machine and their plan's other tasks failing to start at the same time all keep what they
// recorded: where the moved ones run and why the others did not start (#2192).
func TestPlanTaskMovesAndFailuresAllStay(t *testing.T) {
	const n = 4
	ctx := context.Background()
	st := newGatedPlanStore()
	s, f := newTaskServiceOn(t, st)
	st.s = s
	f.failStart = errors.New("Failed to authenticate")
	p := &TaskPlan{ID: "plan_rmw", Conversation: "conv1", State: planStarted, CreatedAt: time.Now().UTC()}
	for i := range n {
		todo, err := s.createTodo(ctx, fmt.Sprintf("task %d", i), "look", p.Conversation, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		p.Tasks = append(p.Tasks, PlanTask{Title: todo.Title, Prompt: "look", Machine: "box", Cwd: "/code/app",
			TodoID: todo.ID})
	}
	if err := s.savePlan(ctx, p); err != nil {
		t.Fatal(err)
	}
	st.hold(n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			if i%2 == 0 { // moved: where it runs now
				s.updatePlanTask(ctx, p.ID, i, PlanTask{Machine: fmt.Sprintf("mac%d", i), Cwd: "/work", Why: "box is busy"})
				return
			}
			s.startPlanTask(p.ID, p.Conversation, i, p.Tasks[i], false)
		})
	}
	wg.Wait()
	if _, timedOut := st.done(); timedOut {
		t.Fatal("the plan's writers did not all come")
	}
	for i, task := range storedPlan(t, st).Tasks {
		switch {
		case i%2 == 0 && (task.Machine != fmt.Sprintf("mac%d", i) || task.Cwd != "/work" || task.Error != ""):
			t.Errorf("moved task %d: %+v", i, task)
		case i%2 == 1 && (task.Machine != "box" || !strings.Contains(task.Error, "Failed to authenticate")):
			t.Errorf("failed task %d: %+v", i, task)
		}
	}
	if s.tasks.planEdits.len() != 0 {
		t.Fatalf("%d plan locks kept", s.tasks.planEdits.len())
	}
}

// A retried task clears only its own error on the plan card: what another task of the plan recorded while the retry
// looked up the machine and reopened the todo stays. The retry wrote back the plan as it had read it (#2192).
func TestRetryKeepsWhatTheOtherTasksRecorded(t *testing.T) {
	ctx := context.Background()
	st := newGatedPlanStore()
	s, f := newTaskServiceOn(t, st)
	st.s = s
	f.failStart = &rpc.Error{Code: "open_elsewhere", Message: "open elsewhere"} // not held against the launcher: the retry goes
	if _, err := s.toolTaskPlan(ctx, "conv1", planTasks(2)); err != nil {
		t.Fatal(err)
	}
	var p *TaskPlan
	waitFor(t, "both starts to fail", func() bool {
		p = storedPlan(t, st)
		for _, task := range p.Tasks {
			if task.Error == "" || todoNow(s, task.TodoID).StartError == "" {
				return false
			}
		}
		return s.tasks.planEdits.len() == 0
	})
	f.mu.Lock()
	f.failStart = nil
	f.mu.Unlock()
	st.mu.Lock()
	st.then = func(id string) {
		st.setTask(id, 1, func(task *PlanTask) { task.Error = "open elsewhere again" })
	}
	st.mu.Unlock()
	if _, err := s.retryTask(ctx, p.Tasks[0].TodoID); err != nil {
		t.Fatal(err)
	}
	if got := storedPlan(t, st).Tasks; got[0].Error != "" || got[1].Error != "open elsewhere again" {
		t.Fatalf("retried task's error %q, the other task's %q", got[0].Error, got[1].Error)
	}
	waitFor(t, "the retried agent", func() bool { return len(todoNow(s, p.Tasks[0].TodoID).Agents) == 1 })
}

// A task opened from a side conversation (not quiet; supervised by the main conversation since #4669) pushes a
// failure notification when its agent cannot start, with reason and next steps, unless muted (#5081).
func TestSideConversationTaskFailedToStartPushes(t *testing.T) {
	ctx := context.Background()
	s, f := newTaskService(t)
	s.taskRetry = 10 * time.Millisecond
	f.hello.Assistant.MachineID = "box"
	f.hello.Assistant.Machines = []string{"box"}
	setSettings(t, s, func(v *Settings) { v.Main, v.MachineID = "main1", "box" })
	f.failStart = errors.New("Failed to authenticate")

	// 1. Normal failure push from side conversation.
	if _, err := s.toolTaskPlan(ctx, "side1", planArgs()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the task to fail", func() bool { return onlyTodo(s).StartError != "" })
	waitFor(t, "push to arrive", func() bool { return len(f.pushed()) == 1 })

	pushed := f.pushed()
	if pushed[0].SessionID != "side1" {
		t.Fatalf("SessionID = %q, want side1", pushed[0].SessionID)
	}
	if pushed[0].Title != "「修登录崩溃」没开起来" {
		t.Fatalf("Title = %q", pushed[0].Title)
	}
	if pushed[0].Level == "P0" {
		t.Fatal("a task failure is P1 (held for the briefing with push tiering on), not P0")
	}
	if !strings.Contains(pushed[0].Body, "Failed to authenticate") || !strings.Contains(pushed[0].Body, "打开对话点『重试』，或换一台电脑再派") {
		t.Fatalf("Body = %q", pushed[0].Body)
	}

	// 2. Muted side conversation pushes nothing.
	s2, f2 := newTaskService(t)
	f2.hello.Assistant.MachineID = "box"
	f2.hello.Assistant.Machines = []string{"box"}
	setSettings(t, s2, func(v *Settings) { v.Main, v.MachineID = "main1", "box" })
	f2.failStart = errors.New("Failed to authenticate")
	s2.fleet.mutesMu.Lock()
	s2.fleet.mutes = &Pins{Sessions: []string{"box/side_muted"}}
	s2.fleet.mutesMu.Unlock()
	if _, err := s2.toolTaskPlan(ctx, "side_muted", planArgs()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the task to fail", func() bool { return onlyTodo(s2).StartError != "" })
	time.Sleep(100 * time.Millisecond)
	if len(f2.pushed()) != 0 {
		t.Fatalf("muted conversation pushed: %+v", f2.pushed())
	}

	// 3. Health space conversation omits task title.
	s3, f3 := newTaskService(t)
	f3.hello.Assistant.MachineID = "box"
	f3.hello.Assistant.Machines = []string{"box"}
	setSettings(t, s3, func(v *Settings) { v.Main, v.MachineID = "main1", "box" })
	f3.setSessions("box", proto.Session{SessionID: "health1", Space: testSpace})
	f3.failStart = errors.New("Failed to authenticate")
	if _, err := s3.toolTaskPlan(ctx, "health1", planArgs()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the task to fail", func() bool { return onlyTodo(s3).StartError != "" })
	waitFor(t, "push to arrive", func() bool { return len(f3.pushed()) == 1 })
	hpushed := f3.pushed()
	if hpushed[0].Title != "任务没开起来" || strings.Contains(hpushed[0].Title, "修登录崩溃") {
		t.Fatalf("health Title = %q, want no task name", hpushed[0].Title)
	}
}

// A plan saved before task_plan lost fields still decodes: what it carried of them is dropped, what it keeps is as it was.
func TestAStoredPlanWithDeletedFieldsStillDecodes(t *testing.T) {
	raw := `[{"title":"Fix","prompt":"Fix it","context":"old","machine":"box","cwd":"/code/app","user_requested":true,"owner_started":true,
		"why":"old","goal":"old","continues":"todo_a","continues_why":"old","scope_revision":"x","started_why":"old","inbox_item":"inbox_1",
		"inbox_handoff":"op","host":"agy","expect_minutes":25,"checks":[{"criterion":1,"kind":"http","arg":"https://example.com/health"}],"done_when":["merged"],
		"permission":"acceptEdits","launcher":"claude","workspace":"new","todo_id":"todo_b","role":"worker","out_of_bounds":["x"]}]`
	for _, state := range []string{planOpen, planStarted, planDismissed} {
		p := planFromRow(managerstore.TaskPlanRow{ID: "plan_old", Tasks: json.RawMessage(raw), State: state})
		if len(p.Tasks) != 1 || p.State != state {
			t.Fatalf("the plan (%s) lost its task: %+v", state, p)
		}
		got := p.Tasks[0]
		if got.Title != "Fix" || got.Machine != "box" || got.TodoID != "todo_b" || got.Role != "worker" || got.Permission != "acceptEdits" ||
			got.Launcher != "claude" || got.Workspace == nil || got.Workspace.Mode != workspaceNew || got.ExpectMinutes != 25 ||
			len(got.DoneWhen) != 1 {
			t.Fatalf("the stored task (%s) decoded as %+v", state, got)
		}
	}
}

// startsOf are the session.start params f got.
func startsOf(f *fakeHub) []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.starts)
}

func TestTaskPlanGroupingFailureLeavesNoUnstartedSubtask(t *testing.T) {
	for _, name := range []string{"create", "reopen", "reuse"} {
		t.Run(name, func(t *testing.T) {
			st := subtaskFailureStore{Store: todoTestDB(t), create: name == "create", reopen: name != "create"}
			env := newTodoEnv(t, st)
			s, ctx := env.s, t.Context()
			parent := requestTestSetup(t, env)
			if _, err := s.editTodo(ctx, parent.ID, managerstore.TodoEdit{Done: new(true)}); err != nil {
				t.Fatal(err)
			}
			var reused Todo
			tasks := []map[string]any{batchTask("Verify rollout")}
			target := parent.ID
			switch name {
			case "create":
				target = "New release"
				tasks = append(tasks, batchTask("Record metrics"))
			case "reuse":
				original := env.create("Original work")
				before := requestTestPiece(t, s, original, "Prepare logs")
				reused = requestTestPiece(t, s, original, "Verify rollout", before.ID)
				tasks[0]["todo_id"] = reused.ID
			}
			count := todoCount(s)
			res, err := runResult(t, s, "conv1", "task_plan", map[string]any{"part_of": target, "tasks": tasks})
			if err != nil || !strings.Contains(resultText(res), errSubtaskWrite.Error()) {
				t.Fatalf("dispatch failure missing in receipt: %q %v", resultText(res), err)
			}
			requestTestIdle(t, s)
			if r := workReceipt(t, "task_plan", res); len(r.TodoIDs) != 0 {
				t.Fatalf("failed dispatch named unstarted tasks: %+v", r)
			}
			reloadTodos(t, s)
			if got := todoNow(s, parent.ID); got.DoneAt == nil || got.ReopenedAt != nil || todoCount(s) != count ||
				len(taskStartMachines(env.f)) != 0 {
				t.Fatalf("failed dispatch changed persisted grouping: %+v tasks=%d want %d", got, todoCount(s), count)
			}
			if reused.ID != "" {
				got := todoNow(s, reused.ID)
				if got.PartOf != reused.PartOf || !slices.Equal(got.After, reused.After) || got.DoneAt != nil {
					t.Fatalf("failed dispatch moved the existing task: %+v", got)
				}
			}
		})
	}
}

var errSubtaskWrite = errors.New("fixture refused subtask write")

// subtaskFailureStore refuses to create a subtask, or to reopen a to-do.
type subtaskFailureStore struct {
	*managerstore.Store
	reopen, create bool
}

func (st subtaskFailureStore) EditTodo(ctx context.Context, id string, edit managerstore.TodoEdit, at time.Time) (*managerstore.TodoRow, error) {
	if st.reopen && edit.Done != nil && !*edit.Done {
		return nil, errSubtaskWrite
	}
	return st.Store.EditTodo(ctx, id, edit, at)
}

func (st subtaskFailureStore) CreateTodo(ctx context.Context, row managerstore.TodoRow) error {
	if st.create && row.PartOf != "" {
		return errSubtaskWrite
	}
	return st.Store.CreateTodo(ctx, row)
}
