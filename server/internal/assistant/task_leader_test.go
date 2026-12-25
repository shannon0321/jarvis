package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/taskleader"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/screen"
)

var planIDRe = regexp.MustCompile(`plan_[0-9a-f]+`)

// saveStoredPlan seeds a pre-upgrade plan so tests can exercise the start and recovery readers.
func saveStoredPlan(t testing.TB, s *Service, conversation string, tasks ...PlanTask) string {
	t.Helper()
	now := time.Now()
	id := "plan_" + randomHex(8)
	if err := s.savePlan(t.Context(), &TaskPlan{ID: id, Conversation: conversation, State: planOpen, Tasks: tasks, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	return id
}

func dispatchStoredPlan(ctx context.Context, s *Service, id string) (*TaskPlan, error) {
	p, err := s.loadPlan(ctx, id)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, errors.New("plan not found")
	}
	return s.dispatchPlan(ctx, p)
}

func storedSupervisorTask() PlanTask {
	return PlanTask{Title: "Review login changes", Prompt: "Review the login changes", Machine: "box", Cwd: "/code/app",
		Role: roleLeader, Permission: "bypassPermissions", DoneWhen: []string{"All worker changes are integrated"}}
}

// startTaskLeader starts a supervisor from a legacy plan. Its listed session is s1 on box.
func startTaskLeader(t *testing.T, s *Service, f *fakeHub) Todo {
	t.Helper()
	id := saveStoredPlan(t, s, "conv1", storedSupervisorTask())
	plan, err := dispatchStoredPlan(t.Context(), s, id)
	if err != nil {
		t.Fatal(err)
	}
	root := plan.Tasks[0].TodoID
	waitFor(t, "the supervisor's link", func() bool { return len(todoNow(s, root).Agents) == 1 })
	f.setSessions("box", proto.Session{SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "claude", Title: "leader",
		Status: proto.StatusIdle, UpdatedAt: time.Now()})
	return todoNow(s, root)
}

func todosOpenedBy(s *Service, origin string) []Todo {
	return s.todosOf(context.Background(), origin)
}

func TestAgentSendReplacesTheIdleLeaderOnTheSameTodo(t *testing.T) {
	for _, hasWorker := range []bool{false, true} {
		s, f := newQuietService(t)
		ctx := t.Context()
		root, err := s.createTodo(ctx, "Review the sample", "Keep this brief.", "conv1", "")
		if err != nil {
			t.Fatal(err)
		}
		s.superviseTodo(ctx, root.ID, "conv1", []string{"Publish the result"}, 15)
		if err := s.linkTodoAgentWithSource(ctx, root.ID, "box", "leader01", "Leader", "/work", "agy", "", sourceLeader, ""); err != nil {
			t.Fatal(err)
		}
		next := boxAgent("executor01")
		f.setSessions("box", boxAgent("leader01"), next)
		if hasWorker {
			child, err := s.createTodo(ctx, "A piece", "Assigned", "box/leader01", "")
			if err != nil {
				t.Fatal(err)
			}
			if err := s.linkTodoAgentWithSource(ctx, child.ID, "box", "worker01", child.Title, "/work", "claude", "", sourceWorker, root.ID); err != nil {
				t.Fatal(err)
			}
		}
		got, err := runResult(t, s, "conv1", "agent_send", map[string]any{
			"session_id": next.SessionID, "text": "Publish the result.",
			"task": map[string]any{"todo_id": root.ID, "replace_leader": "leader01", "title": root.Title},
		})
		todo, _ := s.todoNow(root.ID)
		if hasWorker {
			if err == nil || len(todoWorkingMembers(todo)) != 0 || len(sendsTo(f, "box", next.SessionID)) != 0 {
				t.Fatalf("replacement with assigned work: %q, %v, %+v", resultText(got), err, todo)
			}
			continue
		}
		if err != nil || !strings.Contains(resultText(got), "took over to-do "+root.ID) || len(todosOpenedBy(s, "*")) != 1 {
			t.Fatalf("replacement: %s (%v)", resultText(got), err)
		}
		assertAssignmentReceipt(t, got, root.ID, "delivered")
		members := todoWorkingMembers(todo)
		if len(members) != 1 || members[0].Session != next.SessionID || len(sendsTo(f, "box", next.SessionID)) != 1 ||
			len(todo.Agents) != 2 || todo.Agents[0].ReleasedAt == nil || todo.Agents[0].DismissedAt != nil ||
			todo.Supervision.SupervisorSource != "explicit" || todo.Supervision.DoneWhen[0] != "Publish the result" {
			t.Fatalf("to-do after replacement: %+v", todo)
		}
	}
}

// planWorker starts a legacy stored plan of a worker bound to the supervisor. It returns when the link is recorded.
func planWorker(t *testing.T, s *Service, f *fakeHub, extra map[string]any) Todo {
	t.Helper()
	root, _, ok := s.leaderTask(t.Context(), "box", "s1")
	if !ok {
		t.Fatal("no supervisor")
	}
	task := PlanTask{Title: "改登录页", Prompt: "只改登录页的布局，补测试", Role: "worker", Parent: root.ID, Machine: "box", Cwd: "/code/app",
		DoneWhen: []string{"登录页布局改好", "测试通过"}, Permission: "bypassPermissions"}
	raw, err := json.Marshal(extra)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &task); err != nil {
		t.Fatal(err)
	}
	id := saveStoredPlan(t, s, "box/s1", task)
	p, err := dispatchStoredPlan(t.Context(), s, id)
	if err != nil {
		t.Fatal(err)
	}
	w := p.Tasks[0].TodoID
	waitFor(t, "the worker's link", func() bool { return len(todoNow(s, w).Agents) == 1 })
	list := todosOpenedBy(s, "box/s1")
	sessions := []proto.Session{{SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusIdle, UpdatedAt: time.Now()}}
	for _, o := range list {
		for _, a := range o.Agents {
			sessions = append(sessions, proto.Session{SessionID: a.SessionID, MachineID: "box", Cwd: "/code/app", Agent: "claude",
				Status: proto.StatusWorking, UpdatedAt: time.Now()})
		}
	}
	f.setSessions("box", sessions...)
	return todoNow(s, w)
}

// sendsTo are the texts session.send put into machine's session.
func sendsTo(f *fakeHub, machine, session string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		if c.Device != machine || c.Method != DeviceSessionSend {
			continue
		}
		var p struct {
			SessionID string `json:"session_id"`
			Text      string `json:"text"`
		}
		raw, _ := json.Marshal(c.Params)
		if json.Unmarshal(raw, &p) == nil && p.SessionID == session {
			out = append(out, p.Text)
		}
	}
	return out
}

// deliveredTo are the texts session.send put into session and the fake hub took (sendsTo also has those it refused
// with f.failSend).
func deliveredTo(f *fakeHub, session string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, a := range f.agentSent {
		if a["session_id"] == session {
			text, _ := a["text"].(string)
			out = append(out, text)
		}
	}
	return out
}

func leaderToolNames(tools []proto.Tool) []string {
	var out []string
	for _, tl := range tools {
		out = append(out, tl.Name)
	}
	return out
}

// A worker whose own supervision ledger cannot be stored never starts. The leader is linked directly so its setup
// does not depend on the deliberately failing worker ledger.
func TestTaskLeaderWorkerStopsWhenSupervisionCannotBeStored(t *testing.T) {
	st := failingSupervisionStore{DB: todoTestDB(t)}
	s, f := newQuietServiceOn(t, st)
	ctx := context.Background()
	leader, err := s.createTaskTodo(ctx, "leader", "", "conv1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.linkTodoAgentWithSource(ctx, leader.ID, "box", "s1", "leader", "/code/app", "", "", sourceLeader, ""); err != nil {
		t.Fatal(err)
	}
	f.setSessions("box", proto.Session{SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusIdle})
	id := saveStoredPlan(t, s, "box/s1", PlanTask{
		Title: "Test work", Prompt: "Check the sample", Machine: "box", Cwd: "/code/app", Role: "worker", Parent: leader.ID,
		DoneWhen: []string{"Verified"}, Permission: "bypassPermissions",
	})
	if _, err := dispatchStoredPlan(ctx, s, id); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the worker start reservation to settle", func() bool { return s.taskStarting.Load() == 0 })
	if len(f.starts) != 0 {
		t.Fatalf("session.start ran for a worker without its supervision ledger: %+v", f.starts)
	}
	workers := todosOpenedBy(s, "box/s1")
	if len(workers) != 1 || !workers[0].FailedStart() || !strings.Contains(workers[0].StartError, "injected supervision write failure") ||
		workers[0].Supervision != nil || len(workers[0].Agents) != 0 {
		t.Fatalf("failed worker preparation left a running unsupervised card: %+v", workers)
	}
}

// The room is bounded: a leader cannot keep more than leaderWorkersMost workers open. Workers count by the task they
// belong to, so a leader started again (a new session) does not get a new allowance.
func TestTaskLeaderWorkersAreBounded(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	leader := startTaskLeader(t, s, f)
	for i := 0; i < leaderWorkersMost; i++ {
		w, err := s.createTaskTodo(ctx, "worker", "", "box/s1", "", "")
		if err != nil {
			t.Fatal(err)
		}
		if i%2 == 0 { // ledger names this leader
			s.superviseTodo(ctx, w.ID, "box/s1", nil, 0)
		} else { // an older leader session, linked to the same leader task
			s.superviseTodo(ctx, w.ID, "box/old", nil, 0)
			if err := s.linkTodoAgentWithSource(ctx, w.ID, "box", "old-worker-"+w.ID, "worker", "/code/app", "", "", sourceWorker, leader.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := s.checkLeaderRoom(ctx, leader, leader.Agents[0], 1); err == nil || !strings.Contains(err.Error(), "at most 8 workers") {
		t.Fatalf("a ninth open worker: %v", err)
	}
}

// Unknown identities have no leader rights; discovery can be refreshed later.
func TestLeaderToolListWithNoSessionDoesNotWait(t *testing.T) {
	s, _ := newQuietService(t)
	if got := s.leaderTools(context.Background(), "box", ""); got != nil {
		t.Fatalf("no session: %v", got)
	}
}

// The same session id on another computer is another agent: it is not the leader, is not reached as its workers'
// supervisor and does not review for it.
func TestLeaderIdentityIsMachineAndSession(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	startTaskLeader(t, s, f)
	w := planWorker(t, s, f, nil)
	if _, _, ok := s.leaderTask(ctx, "other", "s1"); ok {
		t.Fatal("the same session id on another computer is a leader")
	}
	if s.isLeaderSession("other", "s1") || !s.isLeaderSession("box", "s1") {
		t.Fatal("isLeaderSession ignores the machine")
	}
	review, _ := json.Marshal(acceptByNumbers(w.ID, 1))
	if res := s.mcpCall(ctx, "other", "s1", "task_review", review, false); !res.IsError {
		t.Fatalf("an agent with the leader's session id on another computer reviewed: %+v", res)
	}
	if lead, _, ok := s.leaderSupervisor(todoNow(s, w.ID)); !ok || lead.MachineID != "box" {
		t.Fatalf("the worker's leader: %+v", lead)
	}
}

// gotMessage waits for a supervision message into the leader's session s1 that has all of words, and gives it.
func gotMessage(t *testing.T, f *fakeHub, words ...string) string {
	t.Helper()
	var found string
	waitFor(t, "a supervision message to the leader with "+strings.Join(words, ", "), func() bool {
		for _, m := range sendsTo(f, "box", "s1") {
			ok := true
			for _, w := range words {
				ok = ok && strings.Contains(m, w)
			}
			if ok {
				found = m
				return true
			}
		}
		return false
	})
	return found
}

// A worker's reports, urgent or not, are supervision signals to its leader's agent session on the leader's machine; the
// leader's own report goes to the conversation that handed it its task. Nothing of the worker's reaches the main chat.
func TestWorkerReportGoesToLeaderOnly(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	startTaskLeader(t, s, f)
	w := planWorker(t, s, f, nil)
	worker := w.Agents[0].SessionID

	res := s.agentTool(ctx, "box", worker, "report_to_supervisor", json.RawMessage(`{"kind":"blocked","text":"登录页卡在设计评审","evidence":["见 PR 评论"]}`))
	if res.IsError {
		t.Fatalf("the worker's report: %+v", res)
	}
	m := gotMessage(t, f, "Persona · supervision", "改登录页", "登录页卡在设计评审", "见 PR 评论")
	if !strings.Contains(m, "blocked") {
		t.Errorf("the leader's message does not say it is blocked:\n%s", m)
	}
	// A task leader's worker has no briefing to wait for: a question goes to the leader as any report does.
	res = s.agentTool(ctx, "box", worker, "report_to_supervisor", json.RawMessage(`{"kind":"question","text":"用哪个分支？"}`))
	if res.IsError || strings.Contains(res.Content[0].Text, "Held") {
		t.Fatalf("the worker's question: %+v", res)
	}
	gotMessage(t, f, "用哪个分支？")
	if n := sendsTo(f, "box", worker); len(n) != 0 {
		t.Fatalf("the worker was sent %q", n)
	}

	if n := f.notices(); len(n) != 0 {
		t.Fatalf("worker reports went to Main: %v", n)
	}

}

// A worker whose leader's task is closed: its active report is not lost. The worker is rehomed to the conversation above
// the leader first (supervisor and origin), and the report is told to that conversation.
func TestWorkerReportAfterLeaderClosedIsRehomedNotLost(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	todo := startTaskLeader(t, s, f)
	w := planWorker(t, s, f, nil)
	worker := w.Agents[0].SessionID
	if ok, err := s.autoDoneTodo(ctx, todo.ID, "done", time.Now().Add(-time.Minute)); err != nil || !ok {
		t.Fatalf("closing the leader's task: %v %v", ok, err)
	}
	res := s.agentTool(ctx, "box", worker, "report_to_supervisor", json.RawMessage(`{"kind":"blocked","text":"leader 走了之后的汇报"}`))
	if res.IsError || strings.Contains(res.Content[0].Text, "Nobody receives") {
		t.Fatalf("a worker of a closed leader task: %+v", res)
	}
	cur := todoNow(s, w.ID)
	if cur.Supervision.Supervisor != "conv1" || cur.Origin != "conv1" {
		t.Fatalf("the worker was not rehomed (supervisor, origin): %+v origin %q", cur.Supervision, cur.Origin)
	}
	waitFor(t, "the report to reach the conversation above", func() bool { return len(f.notices()) >= 1 })
	if n := f.notices()[0]; !strings.Contains(n, "leader 走了之后的汇报") {
		t.Fatalf("the conversation above did not get the report:\n%s", n)
	}
	// Idempotent: another pass changes nothing and tells nothing twice.
	updated := cur.Supervision.UpdatedAt
	s.rehomeLeaderlessWorkers(ctx)
	s.rehomeLeaderlessWorkers(ctx)
	if got := todoNow(s, w.ID).Supervision.UpdatedAt; !got.Equal(updated) {
		t.Fatalf("rehoming again changed the ledger: %v -> %v", updated, got)
	}
	if got := sendsTo(f, "box", "s1"); len(got) != 0 {
		t.Fatalf("the closed leader was messaged: %q", got)
	}
	// The to-do is the conversation's task now: its notices and listings follow the origin.
	found := false
	for _, o := range s.todosOf(ctx, "conv1") {
		found = found || o.ID == w.ID
	}
	if !found {
		t.Fatal("the rehomed worker is not among the conversation's tasks")
	}
}

func TestWorkerReportWithNobodyAboveKeepsTheTaskOpen(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	todo := startTaskLeader(t, s, f)
	w := planWorker(t, s, f, nil)
	setSettings(t, s, func(v *Settings) { v.Main = "" })
	if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool { v.Supervisor = ""; return true }); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.autoDoneTodo(ctx, todo.ID, "done", time.Now().Add(-time.Minute)); err != nil || !ok {
		t.Fatalf("closing the leader's task: %v %v", ok, err)
	}
	res := s.agentTool(ctx, "box", w.Agents[0].SessionID, "report_to_supervisor", json.RawMessage(`{"kind":"progress","text":"x"}`))
	if res.IsError || strings.Contains(res.Content[0].Text, "cancelled") {
		t.Fatalf("the report of a worker with nobody above: %+v", res)
	}
	if cur := todoNow(s, w.ID); cur.DoneAt != nil || cur.Cancelled() {
		t.Fatalf("the worker: %+v", cur)
	}
}

// Registration after the initial list invalidates its cursor. No startup counter
// or finite wait window is involved, and late watch subscription cannot lose it.
func TestTaskLeaderListRefreshesAfterItsLink(t *testing.T) {
	s, _ := newQuietService(t)
	ctx := context.Background()
	todo, err := s.createTaskTodo(ctx, "leader", "", "conv1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	before := s.sessionMCPToolsSince(ctx, "box", "sx", false, false, "")
	if got := leaderToolNames(before["tools"].([]proto.Tool)); slices.Contains(got, "task_plan") || slices.Contains(got, "task_review") || slices.Contains(got, "persona_call") {
		t.Fatalf("unlinked agent has leader tools: %v", got)
	}
	cursor := before["revision"].(string)
	_, changed := s.mcpChanges.snapshot()
	if err := s.linkPlanAgent(ctx, PlanTask{TodoID: todo.ID, Role: roleLeader}, "box", "sx", false); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changed:
	default:
		t.Fatal("registration did not wake tool discovery")
	}
	after := s.sessionMCPToolsSince(ctx, "box", "sx", false, false, cursor)
	names := leaderToolNames(after["tools"].([]proto.Tool))
	if after["revision"] == cursor || !slices.Equal(names, leaderToolNames(leaderToolList())) {
		t.Fatalf("late leader list: %+v", after)
	}
	if got := s.leaderTools(ctx, "box", "other"); got != nil {
		t.Fatalf("another Agent gained rights: %v", got)
	}

	// Completing the task invalidates discovery too, and the supervisor tools disappear.
	if ok, err := s.autoDoneTodo(ctx, todo.ID, "done", time.Now()); err != nil || !ok {
		t.Fatalf("close: %v %v", ok, err)
	}
	closed := s.sessionMCPToolsSince(ctx, "box", "sx", false, false, after["revision"].(string))
	if got := leaderToolNames(closed["tools"].([]proto.Tool)); slices.Contains(got, "task_plan") || slices.Contains(got, "task_review") || slices.Contains(got, "persona_call") {
		t.Fatalf("closed task kept leader tools: %v", got)
	}
}

// The messages the leader and its workers are given.
func TestTaskLeaderMessages(t *testing.T) {
	for _, want := range []string{"Supervise this to-do", "Main assigns work", "agent_read", "agent_send", "todo_get", "task_review", "Owner-only goes to Main via ask_escalate"} {
		if !strings.Contains(prompts.RenderTaskLeader("English"), want) {
			t.Errorf("the leader's brief lacks %q", want)
		}
	}
	for _, want := range []string{"Work here", "report_to_supervisor", "Use only in-session subagents or a2a_create", "Ask before unapproved push/deploy/merge/outreach"} {
		if !strings.Contains(prompts.RenderTaskWorker(), want) {
			t.Errorf("the worker's brief lacks %q", want)
		}
	}
	entries := []prompts.SuperviseEntry{{ID: "todo_1", Title: "改登录页", Kind: sigWorkerInput, Report: upReportQuestion, Said: "用哪个分支？",
		DoneWhen: []string{"测试通过"}, Round: 1}}
	got := prompts.RenderWorkerSupervise(entries)
	for _, want := range []string{"Persona · supervision: 1 of your to-do's tasks", `1. Worker to-do “改登录页” (todo_1, signal=worker_input): the worker needs input`,
		"Review criteria:\n   1. [pending] 测试通过", "It said:\n     用哪个分支？", "agent_send", "Stop on close", "Await Main after escalation", "Only ongoing work"} {
		if !strings.Contains(got, want) {
			t.Errorf("the worker supervision message lacks %q:\n%s", want, got)
		}
	}
}

// The hub's own signals about a worker (its turn ending, a judge's verdict, a question waiting on the user) go to its
// leader's session, never to the main conversation; and the done judge does not close a supervised worker: it waits for
// the leader's review.
func TestWorkerStopGoesToTheLeaderAndStaysOpenForReview(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	f.judge = `{"verdict":"done","reason":"PR 已合并"}`
	startTaskLeader(t, s, f)
	w := planWorker(t, s, f, nil)
	worker := w.Agents[0].SessionID
	turn := func(status, text string, pending int) {
		state := proto.StateUnread
		if pending > 0 {
			state = proto.StateNeedsYou
		}
		if status == proto.StatusWorking {
			state = proto.StateWorking
		}
		f.setSessions("box", proto.Session{SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusIdle},
			proto.Session{SessionID: worker, MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: status, State: state, LastText: text,
				PendingInteractions: pending, UpdatedAt: time.Now()})
		if status == proto.StatusWorking {
			s.taskWorking(ctx, "box", worker)
		} else {
			s.taskTurnEnded(ctx, "box", worker)
		}
	}
	turn(proto.StatusWorking, "", 0)
	turn(proto.StatusDone, "做完了，PR https://github.com/o/r/pull/7 已合并", 0)
	gotMessage(t, f, "worker_stopped", "改登录页", "pull/7")
	if cur := todoNow(s, w.ID); cur.DoneAt != nil || cur.Supervision.State != reviewPending {
		t.Fatalf("the judge closed a supervised worker, or it does not wait for review: %+v %+v", cur, cur.Supervision)
	}
	if got := f.notices(); len(got) != 0 {
		t.Fatalf("the main conversation was told about a worker: %q", got)
	}
	items, _, _ := s.feed(ctx, "conv1", time.Time{})
	for _, it := range items {
		if it.Ref == w.ID {
			t.Fatalf("the worker's to-do is in the main conversation's feed: %+v", it)
		}
	}
}

// accepted, rework and cancelled by the leader, and what a leader may and may not review. The leader's task_review is
// listed for the leader only and reaches its direct workers only; no card goes to the user.
func TestTaskLeaderReviewsItsWorkers(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	leader := startTaskLeader(t, s, f)
	w1 := planWorker(t, s, f, nil)
	w2 := planWorker(t, s, f, map[string]any{"title": "改注册页"})
	w3 := planWorker(t, s, f, map[string]any{"title": "改设置页"})
	review := func(session string, args map[string]any) proto.ToolResult {
		raw, _ := json.Marshal(args)
		return s.mcpCall(ctx, "box", session, "task_review", raw, false)
	}
	refused := func(what string, res proto.ToolResult, want string) {
		t.Helper()
		if !res.IsError || !strings.Contains(res.Content[0].Text, want) {
			t.Fatalf("%s: %+v", what, res)
		}
	}
	if got := leaderToolNames(s.sessionMCPTools(ctx, "box", "s1", false, false)); !slices.Contains(got, "task_review") || slices.Contains(got, "task_plan") {
		t.Fatalf("the leader's tools: %v", got)
	}
	if got := leaderToolNames(s.sessionMCPTools(ctx, "box", w1.Agents[0].SessionID, false, false)); slices.Contains(got, "task_review") {
		t.Fatalf("a worker got task_review: %v", got)
	}
	// Not the leader's to review: its own task, another task, a to-do of the main chat; and nobody else may review a worker.
	other, err := s.createTaskTodo(ctx, "别的任务", "", "conv1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	refused("the leader's own task", review("s1", acceptByNumbers(leader.ID, 1)), "not one of your workers")
	refused("another task", review("s1", acceptByNumbers(other.ID, 1)), "not one of your workers")
	refused("an agent of no task", review("someone-else", acceptByNumbers(w1.ID, 1)), "unknown tool task_review")
	refused("a worker's review of a sibling", review(w1.Agents[0].SessionID, acceptByNumbers(w2.ID, 1)), "unknown tool task_review")
	refused("a plan card", review("s1", map[string]any{"todo_id": "plan_x", "close": map[string]any{"outcome": "unwanted", "why": "no"}}), `no task "plan_x"`)
	refused("rework with nothing said", review("s1", map[string]any{"todo_id": w1.ID, "rework": map[string]any{"gaps": []string{}}}), "rework.gaps")
	if cur := todoNow(s, w1.ID); cur.DoneAt != nil || cur.Supervision.State != "" {
		t.Fatalf("a refused review changed the worker: %+v", cur.Supervision)
	}

	// rework: the gaps go to the worker; the third goes up instead.
	pushes := len(f.pushed())
	res := review("s1", reworkOneGap(w1.ID, "补一个深色模式截图"))
	if res.IsError || !strings.Contains(res.Content[0].Text, "Rework round 1 (repeated_error; stalled 1 of 2)") {
		t.Fatalf("rework: %+v", res)
	}
	if got := sendsTo(f, "box", w1.Agents[0].SessionID); len(got) != 1 || !strings.Contains(got[0], "补一个深色模式截图") {
		t.Fatalf("what the worker was sent: %q", got)
	}
	if v := todoNow(s, w1.ID).Supervision; v.State != reviewRework || v.Round != 1 || v.Supervisor != "box/s1" {
		t.Fatalf("the ledger after a rework: %+v", v)
	}
	res = review("s1", acceptEveryCriterion(todoNow(s, w2.ID)))
	if res.IsError || !strings.Contains(resultText(res), "still open") {
		t.Fatalf("verified: %+v", res)
	}
	if cur := todoNow(s, w2.ID); !cur.AwaitingMain() || cur.Supervision.Supervisor != "box/s1" {
		t.Fatalf("worker: %+v", cur.Supervision)
	}
	for _, outcome := range []string{"cannot", "unwanted"} {
		refused("supervisor closure", review("s1", withTodo(w3.ID, closeTaskArgs(outcome, "reason"))), "only Main")
	}
	if cur := todoNow(s, w3.ID); cur.DoneAt != nil || cur.Cancelled() {
		t.Fatalf("closed worker: %+v", cur)
	}
	if n := len(f.pushed()); n != pushes {
		t.Fatalf("the leader's reviews pushed the user %d times", n-pushes)
	}
	mainAcceptsVerified(t, s, w2.ID)
	refused("rework of a closed worker", review("s1", reworkOneGap(w2.ID, "x")), "is done already")
}

func TestTaskLeaderAcceptedRequiresCompleteCurrentCriteria(t *testing.T) {
	for _, stored := range []bool{false, true} {
		name := "memory"
		if stored {
			name = "postgres"
		}
		t.Run(name, func(t *testing.T) {
			var st Store
			if stored {
				st = todoTestDB(t)
			}
			s, f := newQuietServiceOn(t, st)
			ctx := context.Background()
			startTaskLeader(t, s, f)
			w := planWorker(t, s, f, nil)
			before := todoNow(s, w.ID)
			proof := func(n int, text string) map[string]any { return map[string]any{"criterion": n, "proof": text} }
			for _, tc := range []struct {
				name     string
				evidence []map[string]any
				want     string
			}{
				{name: "missing", evidence: []map[string]any{proof(1, "ok")}, want: "has no proof"},
				{name: "duplicate", evidence: []map[string]any{proof(1, "ok"), proof(1, "again"), proof(2, "ok")}, want: "more than one proof"},
				{name: "unknown", evidence: []map[string]any{proof(1, "ok"), proof(2, "ok"), proof(3, "old")}, want: "done_when has 2 criteria"},
				{name: "blank proof", evidence: []map[string]any{proof(1, "ok"), proof(2, "  ")}, want: "accept.evidence[1]"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					res := s.mcpCall(ctx, "box", "s1", "task_review", mustJSON(map[string]any{"todo_id": w.ID, "accept": map[string]any{"evidence": tc.evidence}}), false)
					if !res.IsError || !strings.Contains(res.Content[0].Text, tc.want) || strings.Contains(res.Content[0].Text, "outcome cannot") {
						t.Fatalf("accepted invalid evidence: %+v", res)
					}
					after := todoNow(s, w.ID)
					if after.DoneAt != nil || !reflect.DeepEqual(after.Supervision, before.Supervision) {
						t.Fatalf("a refused review wrote the worker or ledger: before %+v, after %+v", before.Supervision, after.Supervision)
					}
				})
			}
			res := s.mcpCall(ctx, "box", "s1", "task_review", mustJSON(acceptEveryCriterion(before)), false)
			if res.IsError || !strings.Contains(res.Content[0].Text, "still open") || !todoNow(s, w.ID).AwaitingMain() {
				t.Fatalf("complete acceptance: %+v", res)
			}
		})
	}
}

func TestTaskLeaderDoesNotCreateCardlessOwnerWaits(t *testing.T) {
	s, f := newQuietService(t)
	startTaskLeader(t, s, f)
	w := planWorker(t, s, f, nil)
	args := map[string]any{"todo_id": w.ID, "escalate": map[string]any{"question": "Which release?", "recommend": "Choose the first"}}
	res := leaderCall(s, "task_review", args)
	if !res.IsError || !strings.Contains(res.Content[0].Text, `unknown field "escalate"`) {
		t.Fatalf("retired review verb: %+v", res)
	}
	if current := todoNow(s, w.ID); current.Supervision.State != "" || len(f.notices()) != 0 {
		t.Fatal("the retired verb created an owner wait or woke Main")
	}
	for i := 1; i <= maxReworkRounds; i++ {
		if res := leaderCall(s, "task_review", reworkOneGap(w.ID, "still missing")); res.IsError {
			t.Fatalf("rework %d: %+v", i, res)
		}
	}
	res = leaderCall(s, "task_review", reworkOneGap(w.ID, "still missing"))
	if !res.IsError || !strings.Contains(res.Content[0].Text, "stalled-round cap") {
		t.Fatalf("rework cap: %+v", res)
	}
	if v := todoNow(s, w.ID).Supervision; v.State != reviewRework || v.Round != maxReworkRounds {
		t.Fatalf("the rework cap manufactured a pending owner decision: %+v", v)
	}
}

func leaderDecisionFixture(t *testing.T) (*Service, *fakeHub, string) {
	t.Helper()
	s, f := newQuietService(t)
	startTaskLeader(t, s, f)
	w := planWorker(t, s, f, nil)
	s.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour}
	return s, f, w.ID
}

// Even where the judge closes a main-chat task that passed its own check (spot checks off), it does not close a
// leader's worker: the worker waits for its leader's review.

// A leader whose own task closed: its open workers are rehomed to the conversation above it (which becomes their
// supervisor and can review them), not left pending for ever.
func TestClosedLeaderRehomesItsWorkers(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	todo := startTaskLeader(t, s, f)
	w := planWorker(t, s, f, nil)
	if _, _, err := s.updateSupervision(ctx, w.ID, func(v *Supervision) bool { v.State = reviewPending; return true }); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.autoDoneTodo(ctx, todo.ID, "done", time.Now().Add(-time.Minute)); err != nil || !ok {
		t.Fatalf("closing the leader's task: %v %v", ok, err)
	}
	s.rehomeLeaderlessWorkers(ctx)
	cur := todoNow(s, w.ID)
	if cur.Supervision.Supervisor != "conv1" || cur.Supervision.State != reviewPending || cur.DoneAt != nil {
		t.Fatalf("the rehomed worker: %+v %+v", cur, cur.Supervision)
	}
	// The conversation can review it, and does not take over a worker whose leader is alive.
	if _, err := runJSON(t, s, "conv1", "task_review", acceptEveryCriterion(todoNow(s, w.ID))); err != nil {
		t.Fatalf("the main conversation reviewing a rehomed worker: %v", err)
	}
	if got := todoNow(s, w.ID); got.DoneAt == nil || got.DoneBy != "review" {
		t.Fatalf("the accepted rehomed worker: %+v", got)
	}
}

func TestLeaderlessWorkerWaitsUntilMainReturns(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	todo := startTaskLeader(t, s, f)
	w := planWorker(t, s, f, nil)
	setSettings(t, s, func(v *Settings) { v.Main = "" })
	if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool { v.Supervisor = ""; return true }); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.autoDoneTodo(ctx, todo.ID, "done", time.Now().Add(-time.Minute)); err != nil || !ok {
		t.Fatalf("closing the leader's task: %v %v", ok, err)
	}
	s.rehomeLeaderlessWorkers(ctx)
	if cur := todoNow(s, w.ID); cur.DoneAt != nil || cur.Cancelled() {
		t.Fatalf("the worker with nobody above it: %+v", cur)
	}
	setSettings(t, s, func(v *Settings) { v.Main = "conv1" })
	s.rehomeLeaderlessWorkers(ctx)
	if cur := todoNow(s, w.ID); cur.DoneAt != nil || cur.Supervision.Supervisor != "conv1" {
		t.Fatalf("not rehomed: %+v", cur.Supervision)
	}
}

// stopLeader lists task leader s1 on box as an agent that has stopped (read-only: closed, or cut off by a restart, node
// stopped.go) beside its working worker, and has the node refuse every send to it as it refuses a stopped agent's:
// agent_stopped, nothing typed.
func stopLeader(f *fakeHub, worker string) {
	f.setSessions("box", proto.Session{SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "claude",
		Status: proto.StatusInterrupted, Capabilities: &proto.SessionCapabilities{Read: true, Terminal: true}, UpdatedAt: time.Now()},
		proto.Session{SessionID: worker, MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusWorking,
			UpdatedAt: time.Now()})
	f.mu.Lock()
	f.failSend = &rpc.Error{Code: proto.CodeAgentStopped, Message: "这个 Agent 已经停了，这次没有发送",
		Data: json.RawMessage(`{"delivered":"none"}`)}
	f.mu.Unlock()
}

// leaderEscalations counts the decisions the main conversation got saying a worker's task leader cannot be reached.
func leaderEscalations(f *fakeHub) int {
	n := 0
	for _, m := range f.notices() {
		n += strings.Count(m, "Its supervisor Agent")
	}
	return n
}

// blockedReport has worker report that it is blocked, which goes to its leader.
func blockedReport(t *testing.T, s *Service, worker string) {
	t.Helper()
	res := s.agentTool(context.Background(), "box", worker, "report_to_supervisor",
		json.RawMessage(`{"kind":"blocked","text":"登录页卡在设计评审"}`))
	if res.IsError {
		t.Fatalf("the worker's report: %+v", res)
	}
}

// A listed task leader whose agent has stopped (#8518): the node refuses the message, and that is final. Its signals
// move to the conversation above it, which hears of them once; the leader is not sent them again.
func TestAStoppedLeadersSignalsMoveToTheConversationAbove(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	startTaskLeader(t, s, f)
	w := planWorker(t, s, f, nil)
	stopLeader(f, w.Agents[0].SessionID)
	blockedReport(t, s, w.Agents[0].SessionID)
	waitFor(t, "the send the stopped leader's node refuses", func() bool { return len(sendsTo(f, "box", "s1")) > 0 })
	for range 5 {
		s.sendDigest(ctx) // the digests that follow, every 30 seconds on a running hub
	}
	if got := sendsTo(f, "box", "s1"); len(got) != 1 {
		t.Fatalf("the stopped leader was sent the message %d times: at every digest", len(got))
	}
	waitFor(t, "the conversation above the leader to hear of it", func() bool { return leaderEscalations(f) > 0 })
	for range 5 {
		s.sendDigest(ctx)
	}
	if n := leaderEscalations(f); n != 1 {
		t.Fatalf("the conversation above the leader heard of it %d times:\n%s", n, strings.Join(f.notices(), "\n---\n"))
	}
	if n := f.notices()[0]; !strings.Contains(n, w.ID) || !strings.Contains(n, "改登录页") || !strings.Contains(n, "登录页卡在设计评审") {
		t.Fatalf("the escalation must name the worker and say what it reported:\n%s", n)
	}
	if got := sendsTo(f, "box", "s1"); len(got) != 1 {
		t.Fatalf("the stopped leader was sent the message %d times", len(got))
	}
	if cur := todoNow(s, w.ID); cur.DoneAt != nil {
		t.Fatalf("the worker was closed by the escalation: %+v", cur)
	}
}

// A send to a running leader that fails for any other reason (here a dialog in its box) is still put back for the
// next digest, and nothing goes up: the leader is there, only not now.
func TestLeaderSendFailingOtherwiseIsRetriedByTheDigest(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	startTaskLeader(t, s, f)
	w := planWorker(t, s, f, nil)
	f.mu.Lock()
	f.failSend = &rpc.Error{Code: screen.DialogOpen, Message: "a dialog has the keyboard", Data: json.RawMessage(`{"delivered":"none"}`)}
	f.mu.Unlock()
	blockedReport(t, s, w.Agents[0].SessionID)
	waitFor(t, "the refused send", func() bool { return len(sendsTo(f, "box", "s1")) > 0 })
	s.sendDigest(ctx)
	waitFor(t, "the next digest to try the leader again", func() bool { return len(sendsTo(f, "box", "s1")) > 1 })
	f.mu.Lock()
	f.failSend = nil
	f.mu.Unlock()
	waitFor(t, "the message to reach the leader", func() bool {
		for _, m := range deliveredTo(f, "s1") {
			if strings.Contains(m, "登录页卡在设计评审") {
				return true
			}
		}
		return false
	})
	if n := leaderEscalations(f); n != 0 {
		t.Fatalf("a leader that is there was escalated:\n%s", strings.Join(f.notices(), "\n---\n"))
	}
}

// An unconfirmed supervision message does not mark the turn it tells as told: the ledger a restarted manager recovers
// from still has it to tell (#9607).
func TestLeaderSendUnconfirmedLeavesTheTurnUntold(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	startTaskLeader(t, s, f)
	w := planWorker(t, s, f, nil)
	if _, _, err := s.updateSupervision(ctx, w.ID, func(v *Supervision) bool { v.State = reviewPending; return true }); err != nil {
		t.Fatal(err)
	}
	s.supervise.mu.Lock()
	s.supervise.init()
	s.supervise.mu.Unlock()
	g := superviseSignal{Todo: w.ID, Kind: sigWorkerStopped, Key: reviewKey(todoNow(s, w.ID).Supervision), Machine: "box",
		Session: w.Agents[0].SessionID, Detail: "done", At: time.Now()}
	b := &s.tasks.turns
	b.mu.Lock()
	if !s.turnsLocked(ctx) {
		b.mu.Unlock()
		t.Fatal("cannot load the turn ledger")
	}
	b.doc.Turns[w.ID] = taskTurn{Machine: "box", Session: g.Session, Key: g.Key, State: turnInterrupted,
		Signal: &turnSignal{Kind: g.Kind, Key: g.Key, Detail: g.Detail}}
	b.mu.Unlock()
	f.setSessions("box",
		proto.Session{SessionID: "s1", MachineID: "box", Status: proto.StatusIdle},
		proto.Session{SessionID: g.Session, MachineID: "box", Status: proto.StatusDone,
			Facets: &proto.SessionFacets{Turn: &proto.TurnState{ID: g.Key}}})
	f.mu.Lock()
	f.failSend = &rpc.Error{Code: "peer_unconfirmed", Message: "dropped there", Data: json.RawMessage(`{"delivered":"unknown"}`)}
	f.mu.Unlock()
	lead, _, ok := s.leaderSupervisor(todoNow(s, w.ID))
	if !ok {
		t.Fatal("no leader")
	}
	s.supervise.dedupMu.Lock()
	delivered := s.deliverToLeaderAgent(ctx, lead, []superviseSignal{g}, "", time.Now())
	s.supervise.dedupMu.Unlock()
	b.mu.Lock()
	told := b.doc.Turns[w.ID].Signal.Told != nil
	b.mu.Unlock()
	if delivered || told {
		t.Errorf("an unconfirmed send: delivered %v, turn told %v", delivered, told)
	}
}

// A supervision message states no permission-mode class (#9607): the assistant cannot bind a worker's report to the
// mode the worker wrote it in (its session row is a cached list, which may still say bypass after the worker switched),
// so nothing it sends a leader claims one, whatever the worker's or the leader's listed mode.
func TestLeaderSupervisionStatesNoClass(t *testing.T) {
	for _, worker := range []string{"default", "bypassPermissions", "plan"} {
		t.Run(worker, func(t *testing.T) {
			s, f := newQuietService(t)
			ctx := context.Background()
			startTaskLeader(t, s, f)
			w := planWorker(t, s, f, nil)
			sid := w.Agents[0].SessionID
			f.setSessions("box", proto.Session{SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "claude",
				Status: proto.StatusIdle, PermissionMode: proto.ModeBypass, UpdatedAt: time.Now()},
				proto.Session{SessionID: sid, MachineID: "box", Cwd: "/code/app", Agent: "claude",
					Status: proto.StatusWorking, PermissionMode: worker, UpdatedAt: time.Now()})
			const marker = "the login page is stuck in design review"
			raw, _ := json.Marshal(map[string]any{"kind": "blocked", "text": marker})
			if res := s.agentTool(ctx, "box", sid, "report_to_supervisor", raw); res.IsError {
				t.Fatalf("report refused: %+v", res)
			}
			waitFor(t, "the report to reach the leader", func() bool { return len(sendsTo(f, "box", "s1")) > 0 })
			f.mu.Lock()
			defer f.mu.Unlock()
			for _, call := range f.calls {
				if call.Method != DeviceSessionSend {
					continue
				}
				b, _ := json.Marshal(call.Params)
				var p map[string]any
				_ = json.Unmarshal(b, &p)
				if text, _ := p["text"].(string); p["session_id"] == "s1" && strings.Contains(text, marker) {
					for k := range p {
						if strings.EqualFold(k, "from_mode") || strings.EqualFold(k, "owner_input") {
							t.Errorf("a supervision message claims %s: %v", k, p[k])
						}
					}
					return
				}
			}
			t.Fatal("no supervision message to the leader")
		})
	}
}

// A retry that gets an unconfirmed supervision message to the leader records it as a digest would: its turn is told
// then, so a manager restarted afterwards does not deliver it again (#9607).
func TestLeaderRetryDeliveredMarksTheTurnToldAndDeduplicatesSignals(t *testing.T) {
	for _, status := range []string{proto.StatusIdle, proto.StatusOffline} {
		t.Run(status, func(t *testing.T) { checkLeaderRetryDelivery(t, status) })
	}
}

func checkLeaderRetryDelivery(t *testing.T, status string) {
	t.Helper()
	s, f := newQuietService(t)
	ctx := context.Background()
	startTaskLeader(t, s, f)
	w := planWorker(t, s, f, nil)
	blocked := planWorker(t, s, f, nil)
	if _, _, err := s.updateSupervision(ctx, w.ID, func(v *Supervision) bool { v.State = reviewPending; return true }); err != nil {
		t.Fatal(err)
	}
	s.supervise.mu.Lock()
	s.supervise.init()
	s.supervise.mu.Unlock()
	g := superviseSignal{Todo: w.ID, Kind: sigWorkerStopped, Key: reviewKey(todoNow(s, w.ID).Supervision), Machine: "box",
		Session: w.Agents[0].SessionID, Detail: "done", At: time.Now()}
	// The blocked report renders before the review, which is first in the input.
	signals := []superviseSignal{g, {Todo: blocked.ID, Kind: sigWorkerInput, Report: upReportBlocked, Machine: "box",
		Session: blocked.Agents[0].SessionID, Detail: "waiting for access", At: g.At}}
	b := &s.tasks.turns
	b.mu.Lock()
	if !s.turnsLocked(ctx) {
		b.mu.Unlock()
		t.Fatal("cannot load the turn ledger")
	}
	b.doc.Turns[w.ID] = taskTurn{Machine: "box", Session: g.Session, Key: g.Key, State: turnInterrupted,
		Signal: &turnSignal{Kind: g.Kind, Key: g.Key, Detail: g.Detail}}
	b.mu.Unlock()
	lead, _, ok := s.leaderSupervisor(todoNow(s, w.ID))
	if !ok {
		t.Fatal("no leader")
	}
	f.setSessions("box", proto.Session{SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: status, UpdatedAt: time.Now()},
		proto.Session{SessionID: g.Session, MachineID: "box", Status: proto.StatusDone,
			Facets: &proto.SessionFacets{Turn: &proto.TurnState{ID: g.Key}}})
	f.mu.Lock()
	f.failSend = &rpc.Error{Code: "peer_unconfirmed", Message: "not taken", Data: json.RawMessage(`{"delivered":"unknown"}`)}
	f.mu.Unlock()
	s.supervise.dedupMu.Lock()
	first := s.deliverToLeaderAgent(ctx, lead, signals, "", time.Now())
	s.supervise.dedupMu.Unlock()
	b.mu.Lock()
	toldBefore := b.doc.Turns[w.ID].Signal.Told != nil
	b.mu.Unlock()
	if first || toldBefore {
		t.Fatalf("the unconfirmed send: delivered %v, told %v", first, toldBefore)
	}
	waitFor(t, "the first attempt", func() bool { return len(sendsTo(f, "box", "s1")) > 0 })
	f.mu.Lock()
	f.failSend = nil
	f.mu.Unlock()
	waitFor(t, "the retry to reach the leader", func() bool { return len(deliveredTo(f, "s1")) > 0 })
	waitFor(t, "the retried turn to be told", func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return b.doc.Turns[w.ID].Signal.Told != nil
	})

	var entries []prompts.SuperviseEntry
	for _, signal := range signals {
		entry, ok := s.digestEntry(ctx, signal, "")
		if !ok {
			t.Fatalf("signal %s has no digest entry", signal.Kind)
		}
		entries = append(entries, entry)
	}
	s.supervise.dedupMu.Lock()
	defer s.supervise.dedupMu.Unlock()
	remaining, _, rollback, err := s.reserveSupervision(ctx, entries, signals, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer rollback()
	if len(remaining) != 0 {
		t.Errorf("the retry left %d of %d delivered signals eligible for redelivery", len(remaining), len(signals))
	}
}

// A flexible task leader started again on another computer: the worker's fallback by the leader task's link reaches its
// current agent there, not only one on the old computer.
func TestLeaderRestartedOnAnotherComputerIsStillReached(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	todo := startTaskLeader(t, s, f)
	w := planWorker(t, s, f, nil)
	// The old agent is released; the task leader's new agent runs on another computer.
	todoEdit := s.todos.Edit()
	for i := range todoEdit.Item(todo.ID).Agents {
		a := &todoEdit.Item(todo.ID).Agents[i]
		if a.SessionID == "s1" {
			now := time.Now().UTC()
			a.ReleasedAt = &now
		}
	}
	todoEdit.Close()
	if err := s.linkTodoAgentWithSource(ctx, todo.ID, "box2", "s9", "leader", "/code/app", "", "", sourceLeader, ""); err != nil {
		t.Fatal(err)
	}
	lead, supervised, ok := s.leaderSupervisor(todoNow(s, w.ID))
	if !supervised || !ok || lead.MachineID != "box2" || lead.SessionID != "s9" {
		t.Fatalf("the worker's leader after the leader moved: %+v supervised %v ok %v", lead, supervised, ok)
	}
}

// A pre-upgrade supervisor plan is still restricted to an owner-trust computer at Start.
func TestStoredSupervisorPlanRefusedOnWorkTrustMachine(t *testing.T) {
	s, f := newQuietService(t)
	ctx := t.Context()
	id := saveStoredPlan(t, s, "conv1", storedSupervisorTask())
	f.hello.Assistant.WorkMachines = []string{"box"}
	_, err := dispatchStoredPlan(ctx, s, id)
	if err == nil || !strings.Contains(err.Error(), "work-trust computer") {
		t.Fatalf("starting a saved leader plan on a work-trust computer: %v", err)
	}
	if len(f.starts) != 0 {
		t.Fatalf("it started: %v", f.starts)
	}
}

// A task leader never lands on a work-trust computer by any other road either: a retry of a saved plan, a recovered or
// remedy start (startTaskAgent), nor a flexible task moved by the health check.
func TestTaskLeaderNeverLandsOnWorkTrustMachine(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	f.hello.Assistant.WorkMachines = []string{"box"}
	_, _, err := s.startTaskAgent(ctx, &PlanTask{Title: "L", Prompt: "p", Machine: "box", Cwd: "/code/app", Role: roleLeader, Permission: "bypassPermissions"}, true)
	if err == nil || !strings.Contains(err.Error(), "work-trust computer") {
		t.Fatalf("starting a task leader on a work-trust computer: %v", err)
	}
	f.mu.Lock()
	starts := len(f.starts)
	f.mu.Unlock()
	if starts != 0 {
		t.Fatalf("a start went out: %v", f.starts)
	}
	// Retry of a saved leader plan on a computer that is work-trust now.
	f.hello.Assistant.WorkMachines = nil
	id := saveStoredPlan(t, s, "conv1", storedSupervisorTask())
	started, err := dispatchStoredPlan(ctx, s, id)
	if err != nil {
		t.Fatal(err)
	}
	todo := started.Tasks[0].TodoID
	waitFor(t, "the first start", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.starts) == 1 })
	waitFor(t, "its link", func() bool { return len(todoNow(s, todo).Agents) == 1 })
	if err := s.failTodo(ctx, todo, "did not start"); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock() // the start its failTodo spawned may still be reading hello
	f.hello.Assistant.WorkMachines = []string{"box"}
	f.mu.Unlock()
	if _, err := s.retryTask(ctx, todo); err == nil || !strings.Contains(err.Error(), "work-trust computer") {
		t.Fatalf("retrying a leader plan on a work-trust computer: %v", err)
	}
}

// healthyPlace never moves a flexible task leader to a work-trust computer, while an ordinary task may go there.
func TestHealthDetourSkipsWorkTrustForTaskLeaders(t *testing.T) {
	s, f := rerouteHub(t)
	f.mu.Lock() // the start its failTodo spawned may still be reading hello
	f.hello.Assistant.WorkMachines = []string{"box"}
	f.mu.Unlock()
	blockWorkLauncher(s, "l4")
	failWorkLauncherCheck(s, "server") // box is the only healthy alternative
	ctx := context.Background()
	leader := PlanTask{Title: "L", Machine: "l4", Cwd: "~/code/app", Launcher: "work", MachinePolicy: machineFlexible, Role: roleLeader}
	if s.healthyPlace(ctx, &leader) || leader.Machine != "l4" {
		t.Fatalf("a task leader was moved to a work-trust computer: %+v", leader)
	}
	ordinary := PlanTask{Title: "O", Machine: "l4", Cwd: "~/code/app", Launcher: "work", MachinePolicy: machineFlexible}
	if !s.healthyPlace(ctx, &ordinary) || ordinary.Machine != "box" {
		t.Fatalf("control: an ordinary task is moved as before: %+v", ordinary)
	}
}

// A plan saved without a permission retries as it is: no permission is required of a writable task.
func TestRetryNeedsNoPermission(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	res, err := s.planTasksIn(ctx, "conv1", PlanTask{Title: "Fix", Permission: "bypassPermissions", Prompt: "Fix it", Machine: "box", Cwd: "/code/app"})
	if err != nil {
		t.Fatal(err)
	}
	id := planIDRe.FindString(res)
	started, err := s.loadPlan(ctx, id)
	if err != nil || started == nil {
		t.Fatalf("loadPlan: %+v %v", started, err)
	}
	todo := started.Tasks[0].TodoID
	waitFor(t, "the first start", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.starts) == 1 })
	waitFor(t, "its link", func() bool { return len(todoNow(s, todo).Agents) == 1 })
	if err := s.failTodo(ctx, todo, "did not start"); err != nil {
		t.Fatal(err)
	}
	// The plan as an older one saved it: a writable task with no permission.
	p, err := s.loadPlan(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	p.Tasks[0].Permission = ""
	if err := s.savePlan(ctx, p); err != nil {
		t.Fatal(err)
	}
	if _, err := s.retryTask(ctx, todo); err != nil {
		t.Fatalf("retrying a saved plan with no permission: %v", err)
	}
	waitFor(t, "the retry's start", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.starts) == 2 })
	if cur := todoNow(s, todo); cur.DoneAt != nil {
		t.Fatalf("the failed todo was not reopened: %+v", cur)
	}
}

func mustJSON(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}

// Every start of a plan task (runPlanTaskStart) needs no permission: without one the task takes the default mode.
func TestPlanTaskStartNeedsNoPermission(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	res, err := s.planTasksIn(ctx, "conv1", PlanTask{Title: "Fix", Permission: "bypassPermissions", Prompt: "Fix it", Machine: "box", Cwd: "/code/app"})
	if err != nil {
		t.Fatal(err)
	}
	id := planIDRe.FindString(res)
	started, err := s.loadPlan(ctx, id)
	if err != nil || started == nil {
		t.Fatalf("loadPlan: %+v %v", started, err)
	}
	todo := started.Tasks[0].TodoID
	waitFor(t, "the first start", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.starts) == 1 })
	waitFor(t, "its link", func() bool { return len(todoNow(s, todo).Agents) == 1 })
	for _, perm := range []string{"", "default", "acceptEdits"} {
		task := started.Tasks[0]
		task.Permission = perm
		want := len(f.starts) + 1
		s.startPlanTask(id, "conv1", 0, task, true)
		waitFor(t, "the start with permission "+perm, func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.starts) == want })
		if cur := todoNow(s, todo); cur.StartError != "" {
			t.Fatalf("permission %q: the to-do after the start: %+v", perm, cur)
		}
	}
}

// A worker's turn whose supervision message went in only on a retry (the first send unconfirmed) is told then, in the
// stored ledger: a manager restarted afterwards does not deliver the same review to the leader again (#9607).
func TestLeaderRetryDeliveredIsNotRedeliveredAfterRestart(t *testing.T) {
	ctx := context.Background()
	database := &profileTaskStore{memStore: &memStore{}, plans: map[string]db.TaskPlanRow{}}
	s, f := newQuietServiceOn(t, database)
	f.judge = `{"verdict":"done","reason":"PR 已合并"}`
	startTaskLeader(t, s, f)
	w := planWorker(t, s, f, nil)
	worker := w.Agents[0].SessionID
	s.superviseWatch(ctx, time.Now())
	f.setSessions("box",
		proto.Session{SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusIdle},
		proto.Session{SessionID: worker, MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusWorking, State: proto.StateWorking, UpdatedAt: time.Now()})
	s.taskWorking(ctx, "box", worker)
	f.mu.Lock()
	f.failSend = &rpc.Error{Code: "peer_unconfirmed", Message: "not taken", Data: json.RawMessage(`{"delivered":"unknown"}`)}
	f.mu.Unlock()
	f.setSessions("box",
		proto.Session{SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusIdle, UpdatedAt: time.Now()},
		proto.Session{SessionID: worker, MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusDone, State: proto.StateUnread, LastText: "做完了，PR https://github.com/o/r/pull/7 已合并", UpdatedAt: time.Now()})
	s.taskTurnEnded(ctx, "box", worker)
	turnsQuiet(t, s, w.ID)
	waitFor(t, "the unconfirmed send", func() bool { return len(sendsTo(f, "box", "s1")) > 0 })
	s.supervise.dedupMu.Lock()
	s.supervise.dedupMu.Unlock()
	f.mu.Lock()
	f.failSend = nil
	f.mu.Unlock()
	waitFor(t, "the retry to reach the leader", func() bool { return len(deliveredTo(f, "s1")) > 0 })
	waitFor(t, "the retried stop's outbox acknowledgment", func() bool {
		for _, g := range storedSupervisePending(t, s) {
			if g.Todo == w.ID && g.Kind == sigWorkerStopped {
				return false
			}
		}
		return true
	})

	s.supervise.mu.Lock()
	if s.supervise.Timer != nil {
		s.supervise.Timer.Stop()
		s.supervise.Timer = nil
	}
	s.supervise.mu.Unlock()
	restarted, hub := restartedOn(t, database)
	// The fixture's store keeps no todo rows: the restarted manager gets the same ones, under its lock (its own
	// goroutines already read them).
	todoRead := s.todos.Read()
	rows := make(map[string]*Todo, todoRead.Count())
	for id, row := range todoRead.Entries() {
		cloned := copyTodoLocked(row)
		rows[id] = &cloned
	}
	todoRead.Close()
	todoEditrestarted := restarted.todos.Edit()
	replaceTestTodoItems(todoEditrestarted, rows)
	todoEditrestarted.SetLoaded(true)
	todoEditrestarted.Close()
	hub.setSessions("box",
		proto.Session{SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusIdle, UpdatedAt: time.Now()},
		proto.Session{SessionID: worker, MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusDone, State: proto.StateUnread, LastText: "做完了，PR https://github.com/o/r/pull/7 已合并", UpdatedAt: time.Now()})
	restarted.superviseWatch(ctx, time.Now())
	turnsQuiet(t, restarted, w.ID)
	for range 3 {
		restarted.sendDigest(ctx)
	}
	for _, m := range deliveredTo(hub, "s1") {
		if strings.Contains(m, w.ID) {
			t.Fatalf("the review the leader took on a retry was delivered again after a restart:\n%s", m)
		}
	}
}

func TestLeaderSendRequiresFreshObservationAfterDirectOwnerInput(t *testing.T) {
	s, f, id := leaderDecisionFixture(t)
	target, ok := workerAgent(todoNow(s, id))
	if !ok {
		t.Fatal("worker fixture has no Agent")
	}
	before := len(sendsTo(f, target.MachineID, target.SessionID))
	recv := func(name, raw string) proto.ToolResult {
		return s.mcpCall(t.Context(), "box", "s1", name, json.RawMessage(raw), false)
	}
	if r := recv("agent_read", `{"todo_id":"`+id+`"}`); r.IsError {
		t.Fatalf("initial leader read: %+v", r)
	}
	s.recordDirectOwnerInput(assistantwire.UserSpokeParams{
		SessionRef: SessionRef{MachineID: target.MachineID, SessionID: target.SessionID}, Text: "Probe every hour.",
	})
	if r := recv("agent_send", `{"todo_id":"`+id+`","text":"Probe every fifteen minutes."}`); !r.IsError ||
		!strings.Contains(r.Content[0].Text, "Probe every hour.") {
		t.Fatalf("stale leader send: %+v", r)
	}
	if got := len(sendsTo(f, target.MachineID, target.SessionID)); got != before {
		t.Fatalf("stale instruction reached the node, writes %d -> %d", before, got)
	}
	if r := recv("agent_read", `{"todo_id":"`+id+`"}`); r.IsError || !strings.Contains(r.Content[0].Text, "Probe every hour.") {
		t.Fatalf("fresh leader read: %+v", r)
	}
	res := recv("agent_send", `{"todo_id":"`+id+`","text":"Keep the hourly schedule."}`)
	assertAssignmentReceipt(t, res, "", "delivered")
	if got := sendsTo(f, target.MachineID, target.SessionID)[before:]; len(got) != 1 || got[0] != "Keep the hourly schedule." {
		t.Fatalf("node writes: %q", got)
	}
}

// A worker's approval is the owner's at once: no conversation above it can answer one, so none may hold it.
func TestManagedApprovalReachesTheOwnerAtOnce(t *testing.T) {
	for _, route := range []string{"", "ask_supervisor", "ask_owner"} {
		t.Run(route, func(t *testing.T) {
			s, f, id := leaderDecisionFixture(t)
			worker, found := workerAgent(todoNow(s, id))
			if !found {
				t.Fatal("missing worker")
			}
			ix := proto.Interaction{ID: "ix_hook", Kind: proto.IxPermission, HookRoute: route, MachineID: worker.MachineID,
				SessionID: worker.SessionID, CreatedAt: time.Now(), ToolName: "Bash"}
			s.fleet.mu.Lock()
			s.ixMapLocked()[ix.ID] = &pending{ix: ix, done: make(chan proto.Resolution, 1)}
			s.fleet.mu.Unlock()
			s.announce(ix)
			card, ok := s.pendingIx(ix.ID)
			if !ok || card.SupervisorPending || card.Delegating || len(s.heldAsks(id, "box/s1")) != 0 {
				t.Fatalf("approval route %q produced %+v", route, card)
			}
			waitFor(t, "the owner's push", func() bool { return len(f.pushed()) == 1 })
		})
	}
}

func TestLeaderAnswersRoutedQuestionWithoutSendingASecondTurn(t *testing.T) {
	s, f, id := leaderDecisionFixture(t)
	worker, _ := workerAgent(todoNow(s, id))
	ix := askOn("ix_leader_reply", "What cadence?", false, "Hourly", "Every fifteen minutes")
	ix.MachineID, ix.SessionID = worker.MachineID, worker.SessionID
	done := make(chan proto.Resolution, 1)
	s.fleet.mu.Lock()
	s.ixMapLocked()[ix.ID] = &pending{ix: ix, done: done}
	s.fleet.mu.Unlock()
	if !s.routeAsk(t.Context(), ix) {
		t.Fatal("question was not routed")
	}
	before := len(sendsTo(f, worker.MachineID, worker.SessionID))
	res := s.mcpCall(t.Context(), "box", "s1", "agent_send", json.RawMessage(`{"todo_id":"`+id+`","text":"Hourly"}`), false)
	if res.IsError || len(sendsTo(f, worker.MachineID, worker.SessionID)) != before {
		t.Fatalf("leader answer used a separate send: %+v", res)
	}
	r := workReceipt(t, "agent_send", res)
	if r.MachineID != worker.MachineID || r.SessionID != worker.SessionID || r.Delivery != "delivered" ||
		r.InputID != "" || r.TodoID != "" {
		t.Fatalf("native answer acquired a send or assignment identity: %+v", r)
	}
	if result := <-done; result.AnsweredBy != proto.AnsweredByAssistant || result.Answers["What cadence?"] != "Hourly" {
		t.Fatalf("wrong result: %+v", result)
	}
}

func TestLoneLeaderNeverReceivesItsOwnWorkerSignals(t *testing.T) {
	s, f := newQuietService(t)
	freezeDigestTimers(t.Context(), s)
	root := startTaskLeader(t, s, f)
	lead := root.Agents[0]
	ctx := t.Context()
	s.taskWorking(ctx, lead.MachineID, lead.SessionID)
	if got := s.settleTurn(ctx, lead.MachineID, lead.SessionID, ""); got != settleRefused {
		t.Errorf("settled a supervisor turn: %v", got)
	}
	for _, kind := range []string{sigWorkerStopped, sigWorkerFault} {
		g := superviseSignal{Todo: root.ID, Kind: kind, Machine: lead.MachineID, Session: lead.SessionID, Key: "stale", Detail: "idle"}
		if _, dest, ok := s.supervisorRoute(g); !ok || dest != taskleader.Absorbed {
			t.Errorf("%s routed to %q", kind, dest)
		}
		s.signal(g)
		s.sendDigest(ctx)
		s.deliverToLeaderAgent(ctx, lead, []superviseSignal{g}, "", time.Now())
		g.Machine = "other"
		if _, dest, ok := s.supervisorRoute(g); !ok || dest != taskleader.ToSupervisor {
			t.Errorf("different machine lost %s: %q", kind, dest)
		}
	}
	if got := sendsTo(f, lead.MachineID, lead.SessionID); len(got) != 0 {
		t.Fatalf("self deliveries = %d", len(got))
	}
}

// leaderTools are the complete tool catalog of an active Supervisor Agent.
func (s *Service) leaderTools(ctx context.Context, machine, session string) []proto.Tool {
	if _, _, ok := s.leaderTask(ctx, machine, session); ok {
		return leaderToolList()
	}
	return nil
}
