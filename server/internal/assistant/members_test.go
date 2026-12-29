package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/membership"
	"github.com/shannon0321/jarvis/server/internal/assistant/taskleader"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// listMembers lists every Agent of every to-do as a running session on its computer, plus the main conversation.
func listMembers(s *Service, f *fakeHub, state string) {
	byMachine := map[string][]proto.Session{"server": {{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle}}}
	status := proto.StatusWorking
	if state != proto.StateWorking {
		status = proto.StatusIdle
	}
	for _, t := range s.todosOf(context.Background(), "*") {
		for _, a := range t.Agents {
			byMachine[a.MachineID] = append(byMachine[a.MachineID], proto.Session{SessionID: a.SessionID, MachineID: a.MachineID, Cwd: a.Cwd,
				Agent: "claude", Status: status, State: state, UpdatedAt: time.Now()})
		}
	}
	for machine, list := range byMachine {
		f.setSessions(machine, list...)
	}
}

// firstAgent is the session of the Agent the first plan starts (memberRequest).
const firstAgent = "agent-000001"

// memberRequest is a to-do of the main conversation with its Agent on box at work (the setting is explicit: the main
// conversation supervises it itself), and a second computer mac.
func memberRequest(t *testing.T) (*Service, *fakeHub, Todo) { return memberRequestOn(t, nil) }

// memberRequestOn is memberRequest on the database st (nil: none, as every test but the restarts).
func memberRequestOn(t *testing.T, st Store) (*Service, *fakeHub, Todo) {
	t.Helper()
	s, f := newQuietServiceOn(t, st)
	f.judge = `{"verdict":"done","reason":"PR 已合并"}`
	f.startReply = func(_ map[string]any, sess *proto.Session) { sess.SessionID = fmt.Sprintf("agent-%06d", f.agents) } // ids a tool can name
	raw, _ := json.Marshal(map[string]any{"tasks": []map[string]any{{
		"title": "修登录崩溃", "prompt": "iPad 横屏时登录页崩溃，修好并补测试", "role": "worker", "machine": "box", "cwd": "/code/app",
		"done_when": []string{"PR 合并到 master", "浅色 / 深色截图贴进 PR"},
	}}})
	if _, err := s.toolTaskPlan(context.Background(), "conv1", raw); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the link", func() bool { return len(onlyTodo(s).Agents) == 1 })
	f.setSessions("mac", proto.Session{SessionID: "m0", MachineID: "mac", Status: proto.StatusIdle})
	listMembers(s, f, proto.StateWorking)
	return s, f, onlyTodo(s)
}

// helperSeq numbers the idle Agents joinMember brings.
var helperSeq atomic.Int64

// idleHelper is an idle Agent on mac in /code/web with no task, as task_plan's agent may name for todo, next to
// the Agents of todo that are on mac.
func idleHelper(s *Service, f *fakeHub, todo Todo) string {
	id := fmt.Sprintf("helper-%05d", helperSeq.Add(1))
	sessions := []proto.Session{{SessionID: "m0", MachineID: "mac", Status: proto.StatusIdle}}
	for _, a := range todoNow(s, todo.ID).Agents {
		if a.MachineID == "mac" {
			sessions = append(sessions, proto.Session{SessionID: a.SessionID, MachineID: "mac", Cwd: a.Cwd, Agent: "claude",
				Status: proto.StatusWorking, State: proto.StateWorking, UpdatedAt: time.Now()})
		}
	}
	sessions = append(sessions, proto.Session{SessionID: id, MachineID: "mac", Cwd: "/code/web", Agent: "claude", Title: "helper",
		Status: proto.StatusIdle, State: proto.StateIdle, UpdatedAt: time.Now()})
	f.setSessions("mac", sessions...)
	return id
}

// joinMember has an idle Agent on mac join the to-do from the main conversation (task_plan's todo_id and agent) and waits
// for it. task adds to the part it is given: title, done_when, expect_minutes.
func joinMember(t *testing.T, s *Service, f *fakeHub, todo Todo, task map[string]any) TodoAgent {
	t.Helper()
	part := map[string]any{"todo_id": todo.ID}
	for k, v := range task {
		part[k] = v
	}
	before := len(todoWorkingMembers(todoNow(s, todo.ID)))
	id := idleHelper(s, f, todo)
	part["machine"] = "mac"
	memberStates(s, f, map[string]string{todoNow(s, todo.ID).Agents[0].SessionID: proto.StateWorking})
	if res, err := giveTask(t, s, "conv1", id, "do the web side", part); err != nil {
		t.Fatalf("join: %v", err)
	} else if !strings.Contains(res, "joins the Agents at work on it") {
		t.Fatalf("join answer: %s", res)
	}
	waitFor(t, "the second member", func() bool {
		return len(todoWorkingMembers(todoNow(s, todo.ID))) == before+1 && todoWorkingMembers(todoNow(s, todo.ID))[before].Assignment != nil
	})
	listMembers(s, f, proto.StateWorking)
	list := todoNow(s, todo.ID).Agents
	joined := list[len(list)-1]
	return joined
}

// A second Agent on another computer joins the to-do, and the Agent already there is neither stopped, released nor told
// anything: the to-do keeps its one ledger.
func TestASecondAgentOnAnotherComputerJoinsAndTheFirstKeepsWorking(t *testing.T) {
	s, f, todo := memberRequest(t)
	ledger := *todo.Supervision
	m := joinMember(t, s, f, todo, map[string]any{"title": "web side", "done_when": []string{"2", "PR 合并到 master"}})
	cur := todoNow(s, todo.ID)
	if len(todoWorkingMembers(cur)) != 2 || m.MachineID != "mac" || m.Source != "manual" || m.SessionID == "agent-000001" {
		t.Fatalf("members: %+v", cur.Agents)
	}
	a := m.Assignment
	if a == nil || a.Title != "web side" || a.ExpectMinutes != 0 || a.State != membership.StateWorking ||
		len(a.Criteria) != 2 || a.Criteria[0] != "浅色 / 深色截图贴进 PR" || a.Criteria[1] != "PR 合并到 master" {
		t.Fatalf("assignment: %+v", a)
	}
	first := cur.Agents[0]
	if first.SessionID != "agent-000001" || first.ReleasedAt != nil || first.Assignment != nil {
		t.Fatalf("the first Agent: %+v", first)
	}
	if got := toSession2(f, "box", "agent-000001"); got != "" {
		t.Fatalf("the first Agent was told: %q", got)
	}
	f.mu.Lock()
	stopped, retired := len(f.stopped), len(f.retired)
	f.mu.Unlock()
	if stopped+retired != 0 {
		t.Fatalf("an Agent was stopped: %d %d", stopped, retired)
	}
	prompt := strings.Join(deliveredTo(f, m.SessionID), "\n")
	for _, want := range []string{"Your part: web side", "  1. PR 合并到 master", "  2. 浅色 / 深色截图贴进 PR", "do the web side", "do not stop, redo or undo"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the member's first message lacks %q:\n%s", want, prompt)
		}
	}
	if v := cur.Supervision; v.Supervisor != ledger.Supervisor || len(v.DoneWhen) != len(ledger.DoneWhen) || v.ExpectMinutes != ledger.ExpectMinutes || v.Round != ledger.Round {
		t.Fatalf("the ledger changed: %+v, was %+v", v, ledger)
	}
	if len(s.todosOf(context.Background(), "*")) != 1 {
		t.Fatal("a to-do was made for the member")
	}
}

// toSession2 are the texts sent into session of machine.
func toSession2(f *fakeHub, machine, session string) string {
	return strings.Join(sendsTo(f, machine, session), "\n---\n")
}

// waitingSignalIDs are the ids of the signals that wait to be told, sorted.
func waitingSignalIDs(s *Service) []string {
	b := &s.supervise
	b.mu.Lock()
	defer b.mu.Unlock()
	ids := make([]string, 0, len(b.Pending))
	for id := range b.Pending {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// holdDigests makes supervision messages wait for an hour: the signals stay where a test can read them.
func holdDigests(s *Service) {
	s.supervise.digestMu.Lock()
	defer s.supervise.digestMu.Unlock()
	s.supervise.dedupMu.Lock()
	defer s.supervise.dedupMu.Unlock()
	s.supervise.mu.Lock()
	defer s.supervise.mu.Unlock()
	s.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour}
}

// The report, the estimate and the stop of two members live side by side, each under its own id; a to-do with one
// member has the ids it always had.
func TestTheSignalsOfTwoMembersDoNotReplaceEachOther(t *testing.T) {
	s, f, todo := memberRequest(t)
	holdDigests(s)
	raise := func(machine, session string) {
		for _, g := range []superviseSignal{
			{Kind: sigWorkerInput, Report: upReportQuestion, Key: "q@" + session},
			{Kind: sigCheckDue, Key: "e@" + session},
			{Kind: sigWorkerStopped, Key: "stop@" + session},
		} {
			g.Todo, g.Machine, g.Session = todo.ID, machine, session
			g.NotBefore = time.Now().Add(time.Hour)
			s.signal(g)
		}
	}
	raise("box", firstAgent)
	want := []string{todo.ID + "|check_due", todo.ID + "|worker_input:question", todo.ID + "|worker_stopped"} // a member's estimate always names it
	if got := waitingSignalIDs(s); !slices.Equal(got, want) {
		t.Fatalf("one member: ids %v, want the ones it always had %v", got, want)
	}
	m := joinMember(t, s, f, todo, map[string]any{"title": "web side"})
	if got := waitingSignalIDs(s); slices.Contains(got, todo.ID+"|worker_stopped") || !slices.Contains(got, todo.ID+"|worker_stopped#"+firstAgent) || !slices.Contains(got, todo.ID+"|check_due") {
		t.Fatalf("the first member's waiting signals were not re-keyed: %v", got)
	}
	raise("box", firstAgent) // each tells again, as the watch does
	raise("mac", m.SessionID)
	got := waitingSignalIDs(s)
	for _, id := range []string{todo.ID + "|worker_stopped#" + firstAgent, todo.ID + "|worker_input:question#" + firstAgent,
		todo.ID + "|worker_stopped#" + m.SessionID, todo.ID + "|worker_input:question#" + m.SessionID, todo.ID + "|check_due"} {
		if !slices.Contains(got, id) {
			t.Errorf("no signal %s among %v", id, got)
		}
	}
	// A signal an older build queued has no mark and keeps the id it had.
	if g := (superviseSignal{Todo: "t", Kind: sigWorkerStopped, Session: firstAgent}); g.id() != "t|worker_stopped" {
		t.Fatalf("an old signal's id: %s", g.id())
	}
	// What a review clears is every member's.
	if _, _, err := s.updateSupervision(context.Background(), todo.ID, func(v *Supervision) bool { v.State = reviewPending; return true }); err != nil {
		t.Fatal(err)
	}
	b := &s.supervise
	b.mu.Lock()
	keys := b.kindKeys(todo.ID, sigWorkerStopped, sigCheckDue)
	b.mu.Unlock()
	if len(keys) != 4 { // two kinds: the plain id, and one for each of the two sessions
		t.Fatalf("keys of a review: %v", keys)
	}
}

// memberStates puts each session of every to-do in the state states names ("" for the others: working).
func memberStates(s *Service, f *fakeHub, states map[string]string) {
	byMachine := map[string][]proto.Session{"server": {{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle}}}
	for _, t := range s.todosOf(context.Background(), "*") {
		for _, a := range t.Agents {
			c := proto.Session{SessionID: a.SessionID, MachineID: a.MachineID, Cwd: a.Cwd, Agent: "claude", Status: proto.StatusWorking, State: proto.StateWorking, UpdatedAt: time.Now()}
			if states[a.SessionID] == proto.StateIdle {
				c.Status, c.State, c.LastText = proto.StatusDone, proto.StateUnread, "done: "+a.SessionID
			}
			byMachine[a.MachineID] = append(byMachine[a.MachineID], c)
		}
	}
	for machine, list := range byMachine {
		f.setSessions(machine, list...)
	}
}

// memberReport is report_to_supervisor from the Agent machine/session.
func memberReport(t *testing.T, s *Service, machine, session, kind, text string) {
	t.Helper()
	memberReportPR(t, s, machine, session, kind, text, "")
}

// memberReportPR is memberReport naming the pull request the Agent delivered (report_to_supervisor's pr; "": none).
func memberReportPR(t *testing.T, s *Service, machine, session, kind, text, pr string) {
	t.Helper()
	args := map[string]any{"kind": kind, "text": text}
	if pr != "" {
		args["pr"] = pr
	}
	raw, _ := json.Marshal(args)
	if _, err := s.reportToSupervisor(context.Background(), machine, session, raw, time.Now()); err != nil {
		t.Fatalf("report: %v", err)
	}
}

// The to-do waits for review when its last working member has finished; a member that reports done while another works
// has its part marked done, its report is its own, and nothing of the to-do is asked for review yet.
func TestTheReviewIsRaisedOnlyWhenTheLastMemberFinished(t *testing.T) {
	s, f, todo := memberRequest(t)
	ctx := context.Background()
	m := joinMember(t, s, f, todo, map[string]any{"title": "web side"})
	holdDigests(s)
	s.taskWorking(ctx, "box", firstAgent)
	s.taskWorking(ctx, "mac", m.SessionID)
	// The first Agent finishes while the second still works.
	memberStates(s, f, map[string]string{firstAgent: proto.StateIdle})
	memberReport(t, s, "box", firstAgent, upReportDone, "the app side is done")
	s.taskTurnEnded(ctx, "box", firstAgent)
	cur := todoNow(s, todo.ID)
	if st := cur.ReviewState(); st != "" {
		t.Fatalf("the to-do waits for review (%q) while a member works", st)
	}
	if a := cur.Agents[0].Assignment; a == nil || a.State != membership.StateDone || a.Title == "" {
		t.Fatalf("the first member's part: %+v", a)
	}
	if b, ok := s.briefOfTodo(todo.ID); ok && len(b.Log) > 0 {
		for _, e := range b.Log {
			if e.Kind == briefEventCompletion {
				t.Fatalf("a completion was recorded for the to-do: %+v", e)
			}
		}
	}
	for _, id := range waitingSignalIDs(s) {
		if strings.Contains(id, "worker_input:done") {
			t.Fatalf("done produced a second input wake: %s", id)
		}
	}
	// The second finishes: now it waits for review.
	memberStates(s, f, map[string]string{firstAgent: proto.StateIdle, m.SessionID: proto.StateIdle})
	memberReport(t, s, "mac", m.SessionID, upReportDone, "the web side is done")
	s.taskTurnEnded(ctx, "mac", m.SessionID)
	waitFor(t, "the review", func() bool { return todoNow(s, todo.ID).Supervision.State == reviewPending })
	if a := todoNow(s, todo.ID).Agents[len(cur.Agents)-1].Assignment; a == nil || a.State != membership.StateDone {
		t.Fatalf("the second member's part: %+v", a)
	}
}

// A message about a to-do with several working members needs the member named: unnamed, it is refused with the members
// and nothing is done; named, it goes to that member alone and puts its part back to work.
func TestAnUnnamedMessageToATwoMemberTodoIsRefusedWithTheMemberList(t *testing.T) {
	s, f, todo := memberRequest(t)
	ctx := context.Background()
	m := joinMember(t, s, f, todo, map[string]any{"title": "web side"})
	told := len(deliveredTo(f, m.SessionID)) // what it was told when it joined
	memberStates(s, f, map[string]string{firstAgent: proto.StateIdle, m.SessionID: proto.StateIdle})
	memberReport(t, s, "mac", m.SessionID, upReportDone, "the web side is done")
	rework := withTodo(todo.ID, reworkArgs("the screenshots are missing"))
	raw, _ := json.Marshal(rework)
	_, err := s.runTool(ctx, "server", "conv1", "task_review", raw)
	if err == nil || !strings.Contains(err.Error(), "name the one it is for") || !strings.Contains(err.Error(), "members: ") ||
		!strings.Contains(err.Error(), m.SessionID+" (web side, done)") || !strings.Contains(err.Error(), firstAgent+" (") {
		t.Fatalf("an unnamed rework: %v", err)
	}
	if v := todoNow(s, todo.ID).Supervision; v.Round != 0 || len(v.Reviews) != 0 || len(deliveredTo(f, firstAgent))+len(deliveredTo(f, m.SessionID)) != told {
		t.Fatalf("something was done: %+v", v)
	}
	rework["rework"].(map[string]any)["member"] = m.SessionID
	raw, _ = json.Marshal(rework)
	if res, err := s.runTool(ctx, "server", "conv1", "task_review", raw); err != nil || !strings.Contains(res, "Rework round 1") {
		t.Fatalf("a named rework: %q %v", res, err)
	}
	waitFor(t, "the message", func() bool { return len(deliveredTo(f, m.SessionID)) == told+1 })
	if got := deliveredTo(f, firstAgent); len(got) != 0 {
		t.Fatalf("the other member was told: %q", got)
	}
	if a := todoNow(s, todo.ID).Agents[1].Assignment; a == nil || a.State != membership.StateWorking || a.Round != 1 {
		t.Fatalf("the member's part after its rework: %+v", a)
	}
	// One member keeps working as before: no name needed.
	s2, f2, todo2 := memberRequest(t)
	_ = f2
	memberStates(s2, f2, map[string]string{firstAgent: proto.StateIdle})
	rework["todo_id"] = todo2.ID
	delete(rework["rework"].(map[string]any), "member")
	raw, _ = json.Marshal(rework)
	if res, err := s2.runTool(ctx, "server", "conv1", "task_review", raw); err != nil || !strings.Contains(res, "Rework round 1") {
		t.Fatalf("a single member: %q %v", res, err)
	}
}

// task_plan with todo_id and agent has an Agent that runs on no task join the Agents at work on a to-do the main
// conversation supervises: it becomes a member with that part, is told it first, and the others are left alone.
func TestANamedAgentJoinsTheAgentsAtWorkAsAMember(t *testing.T) {
	s, f, todo := memberRequest(t)
	memberStates(s, f, map[string]string{firstAgent: proto.StateWorking})
	f.setSessions("mac", proto.Session{SessionID: "helper-00001", MachineID: "mac", Cwd: "/code/web", Agent: "claude", Title: "helper",
		Status: proto.StatusIdle, State: proto.StateIdle, UpdatedAt: time.Now()})
	res, err := giveTask(t, s, "conv1", "helper-00001", "take the web side", map[string]any{"title": "web side", "machine": "mac", "todo_id": todo.ID, "done_when": []string{"#2"}})
	if err != nil || !strings.Contains(res, "todo "+todo.ID) || !strings.Contains(res, "joins the Agents at work on it") {
		t.Fatalf("%q %v", res, err)
	}
	cur := todoNow(s, todo.ID)
	if len(todoWorkingMembers(cur)) != 2 || len(s.todosOf(context.Background(), "*")) != 1 {
		t.Fatalf("members: %+v", cur.Agents)
	}
	a := cur.Agents[1].Assignment
	if cur.Agents[1].SessionID != "helper-00001" || a == nil || a.Title != "web side" || a.ExpectMinutes != 0 || len(a.Criteria) != 1 || a.Criteria[0] != "浅色 / 深色截图贴进 PR" {
		t.Fatalf("the new member: %+v", cur.Agents[1])
	}
	got := deliveredTo(f, "helper-00001")
	if len(got) != 1 || !strings.HasPrefix(got[0], "(Persona: you join to-do "+todo.ID) || !strings.HasSuffix(got[0], "take the web side") || !strings.Contains(got[0], "  2. 浅色 / 深色截图贴进 PR") {
		t.Fatalf("what the member was told: %q", got)
	}
	if got := deliveredTo(f, firstAgent); len(got) != 0 {
		t.Fatalf("the first Agent was told: %q", got)
	}
	// The plan's card is the Agent that joined; it binds none of the to-do's own start.
	if p := planNaming(t, s, "helper-00001"); p.TodoID != "" || p.Error != "" || len(p.StartedAgents) != 1 || p.StartedAgents[0].Session != "helper-00001" {
		t.Fatalf("the plan's task: %+v", p)
	}
	// A criterion the to-do does not have is refused before anything is sent.
	f.setSessions("mac", proto.Session{SessionID: "helper-00002", MachineID: "mac", Cwd: "/code/web", Agent: "claude", Status: proto.StatusIdle, State: proto.StateIdle, UpdatedAt: time.Now()})
	if _, err := giveTask(t, s, "conv1", "helper-00002", "x", map[string]any{"title": "more", "machine": "mac", "todo_id": todo.ID, "done_when": []string{"7"}}); err == nil || !strings.Contains(err.Error(), "none of the to-do's") || !strings.Contains(err.Error(), `1. "PR 合并到 master"`) {
		t.Fatalf("an unknown criterion: %v", err)
	}
	if got := deliveredTo(f, "helper-00002"); len(got) != 0 || len(todoWorkingMembers(todoNow(s, todo.ID))) != 2 {
		t.Fatalf("something went: %q", got)
	}
	// It joins at once and under the to-do's own plan, so what only a task of its own can have is not taken.
	for field, value := range map[string]any{"after": []string{todo.ID}, "supersedes": todo.ID, "on_done": "wake", "related_to": []string{todo.ID}, "phase": "verify", "supervisor": true} {
		task := map[string]any{"title": "more", "machine": "mac", "todo_id": todo.ID, field: value}
		if _, err := giveTask(t, s, "conv1", "helper-00002", "x", task); err == nil || !strings.Contains(err.Error(), "joins the Agents at work") || len(deliveredTo(f, "helper-00002")) != 0 {
			t.Fatalf("%s: %v", field, err)
		}
	}
	// One that its message does not reach leaves the to-do again. The planner reads why at once, and the plan's card says it.
	failSends(f, errors.New("dialog_open"))
	if res, err := giveTask(t, s, "conv1", "helper-00002", "x", map[string]any{"title": "more", "machine": "mac", "todo_id": todo.ID}); err != nil || !strings.Contains(res, "more on mac: dispatch failed: dialog_open") {
		t.Fatalf("%q %v", res, err)
	}
	if p := planNaming(t, s, "helper-00002"); p.Error == "" || len(p.StartedAgents) != 0 || len(todoWorkingMembers(todoNow(s, todo.ID))) != 2 {
		t.Fatalf("the plan's task: %+v", p)
	}
}

// The part of a joining Agent that cannot come back goes to a new one, and the plan's card names that one.
func TestAJoiningAgentThatCannotComeBackIsReplaced(t *testing.T) {
	s, f, todo := memberRequest(t)
	memberStates(s, f, map[string]string{firstAgent: proto.StateWorking})
	gone := stoppedBoxAgent("helper-00001")
	gone.MachineID, gone.Cwd = "mac", "/code/web"
	f.setSessions("mac", gone)
	f.answerNode(DeviceSessionStart, func(_ string, raw json.RawMessage) (any, error) {
		if strings.Contains(string(raw), "resume_session_id") {
			return nil, &rpc.Error{Code: proto.CodeWorkdirGone, Message: "its folder is gone"}
		}
		return map[string]any{"session": proto.Session{SessionID: "fresh001", MachineID: "mac", Cwd: "/code/web", Agent: "claude"}}, nil
	})
	if _, err := giveTask(t, s, "conv1", "helper-00001", "take the web side", map[string]any{"title": "web side", "machine": "mac", "todo_id": todo.ID}); err != nil {
		t.Fatal(err)
	}
	members := todoWorkingMembers(todoNow(s, todo.ID))
	if len(members) != 2 || members[0].Session != firstAgent || members[1].Session == "helper-00001" {
		t.Fatalf("members: %+v", members)
	}
	plans, err := s.planExecutionHistory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for p := range plans.Plans {
		for _, task := range p.Tasks {
			if task.Title == "web side" && (task.Agent != nil || task.NewAgent == "" || task.Error != "" || len(task.StartedAgents) != 1 || task.StartedAgents[0].Session != members[1].Session) {
				t.Fatalf("the plan's task: %+v", task)
			}
		}
	}
}

// planNaming is the planned task that named Agent sid.
func planNaming(t *testing.T, s *Service, sid string) PlanTask {
	t.Helper()
	plans, err := s.planExecutionHistory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for p := range plans.Plans {
		for _, task := range p.Tasks {
			if task.Agent != nil && task.Agent.Session == sid {
				return task
			}
		}
	}
	t.Fatalf("no plan names %s", sid)
	return PlanTask{}
}

// supervisedRequest is autoRequest after the hub attached the supervisor Agent s2 to the request: the Agent s1 works on it,
// supervised by s2, with mac a second computer.
func supervisedRequest(t *testing.T) (*Service, *fakeHub, Todo, TodoAgent) {
	t.Helper()
	return supervisedRequestOn(t, nil)
}

// supervisedRequestOn is supervisedRequest with prep run on the fake hub before the review that attaches the supervisor.
func supervisedRequestOn(t *testing.T, prep func(*fakeHub)) (*Service, *fakeHub, Todo, TodoAgent) {
	t.Helper()
	s, f, todo := autoRequest(t)
	if prep != nil {
		prep(f)
	}
	reviewWaits(t, s, todo.ID)
	waitFor(t, "the supervisor Agent", func() bool { cur, _ := s.todoNow(todo.ID); return isMemberSupervised(cur) })
	f.setSessions("mac", proto.Session{SessionID: "m0", MachineID: "mac", Status: proto.StatusIdle})
	listAutoAgents(s, f)
	lead, _ := supervisorAgentOf(s, todo.ID)
	return s, f, todoNow(s, todo.ID), lead
}

// The supervisor Agent is never a member: the code that raises all_stopped, stalled and cardless_wait counts the Agents
// that work on the to-do, not the one that supervises them.

// The supervisor Agent is linked a moment before the ledger moves to it: in between, its first turn is no work of the
// to-do, and its end is no turn of it to settle, so a review waiting for the owner's Agents is not undone.
func TestTheSupervisorAgentsFirstTurnBeforeTheLedgerMovesIsNotTheWorkersTurn(t *testing.T) {
	s, f, todo := memberRequest(t)
	ctx := context.Background()
	reviewWaits(t, s, todo.ID)
	if err := s.linkTodoAgentWithSource(ctx, todo.ID, "server", "sup-00001", "supervisor", "/home", "claude", "", sourceLeader, ""); err != nil {
		t.Fatal(err)
	}
	cur := todoNow(s, todo.ID)
	if isMemberSupervised(cur) || !isTodoSupervisorTurn(cur, "server", "sup-00001") || isTodoSupervisorRow(cur, cur.Agents[0]) || !isTodoSupervisorRow(cur, cur.Agents[1]) {
		t.Fatalf("the link and the ledger are not in step yet, and the rows are read: %+v", cur.Agents)
	}
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle},
		proto.Session{SessionID: "sup-00001", MachineID: "server", Status: proto.StatusWorking, State: proto.StateWorking, UpdatedAt: time.Now()})
	s.taskWorking(ctx, "server", "sup-00001")
	if st := todoNow(s, todo.ID).Supervision.State; st != reviewPending {
		t.Fatalf("the supervisor's first turn reset the review: state %q", st)
	}
	if got := s.settleTurn(ctx, "server", "sup-00001", ""); got != settleRefused {
		t.Fatalf("the supervisor's turn end was settled as the worker's: %v", got)
	}
	if agents := s.taskAgents(ctx, cur); len(agents) != 1 || agents[0].SessionID != firstAgent {
		t.Fatalf("the to-do's Agents: %+v", agents)
	}
	// Losing the last worker changes membership, never the persisted leader role.
	lone := todoNow(s, todo.ID)
	lone.Agents = lone.Agents[1:]
	if supervisesMembers(lone) || !isTodoSupervisorTurn(lone, "server", "sup-00001") || !isTodoSupervisorRow(lone, lone.Agents[0]) {
		t.Fatal("the last worker left and the supervisor lost its role")
	}
}

// One scenario end to end: two members on two computers work one to-do, each reports its part, the to-do waits for review
// once the last has finished, and one acceptance of its one ledger closes it.
func TestTwoMembersOnTwoComputersOneLedgerOneAcceptance(t *testing.T) {
	s, f, todo := memberRequest(t)
	ctx := context.Background()
	m := joinMember(t, s, f, todo, map[string]any{"title": "web side", "done_when": []string{"2"}})
	s.taskWorking(ctx, "box", firstAgent)
	s.taskWorking(ctx, "mac", m.SessionID)
	if got := len(s.todosOf(ctx, "*")); got != 1 {
		t.Fatalf("%d to-dos", got)
	}
	memberStates(s, f, map[string]string{firstAgent: proto.StateIdle})
	memberReport(t, s, "box", firstAgent, upReportDone, "the app side is done: PR merged")
	s.taskTurnEnded(ctx, "box", firstAgent)
	if st := todoNow(s, todo.ID).Supervision.State; st != "" {
		t.Fatalf("review asked with a member at work: %q", st)
	}
	memberStates(s, f, map[string]string{firstAgent: proto.StateIdle, m.SessionID: proto.StateIdle})
	memberReport(t, s, "mac", m.SessionID, upReportDone, "the web side is done: screenshots in the PR")
	s.taskTurnEnded(ctx, "mac", m.SessionID)
	waitFor(t, "the review", func() bool { return todoNow(s, todo.ID).Supervision.State == reviewPending })
	for _, a := range todoWorkingMembers(todoNow(s, todo.ID)) {
		if a := a.Assignment; a == nil || a.State != membership.StateDone {
			t.Fatalf("a member's part is not done: %+v", a)
		}
	}
	raw, _ := json.Marshal(withTodo(todo.ID, acceptArgs(todoNow(s, todo.ID))))
	res, err := s.runTool(ctx, "server", "conv1", "task_review", raw)
	if err != nil || !strings.Contains(res, "accepted and closed") {
		t.Fatalf("acceptance: %q %v", res, err)
	}
	done := todoNow(s, todo.ID)
	if done.DoneAt == nil || done.Supervision.State != reviewAccepted || len(done.Supervision.Reviews) != 1 || len(todoWorkingMembers(done)) != 2 {
		t.Fatalf("the closed to-do: %+v / %+v", done, done.Supervision)
	}
	if got := len(s.todosOf(ctx, "*")); got != 1 {
		t.Fatalf("%d to-dos at the end", got)
	}
}

// The estimate clock is per member: a member with an estimate of its own is due at it, and is moved later on its own when
// it made progress lately, else its supervisor hears it with the member's session; one with none keeps the to-do's.

// A supervisor Agent addresses the members of a to-do it supervises by session: unnamed, a message to a to-do with
// several is refused with them; a named one reaches that member alone.
func TestASupervisorAgentNamesTheMemberItWritesTo(t *testing.T) {
	s, f, todo, lead := supervisedRequest(t)
	ctx := context.Background()
	m := joinMemberBySupervisor(t, s, f, lead, todo)
	listAutoAgents(s, f)
	send := func(extra map[string]any) proto.ToolResult {
		args := map[string]any{"todo_id": todo.ID, "text": "please rebase"}
		for k, v := range extra {
			args[k] = v
		}
		raw, _ := json.Marshal(args)
		return s.mcpCall(ctx, lead.MachineID, lead.SessionID, "agent_send", raw, false)
	}
	res := send(nil)
	if !res.IsError || !strings.Contains(res.Content[0].Text, "name the one it is for") || !strings.Contains(res.Content[0].Text, m.SessionID+" (web side, working)") {
		t.Fatalf("unnamed: %+v", res)
	}
	read, _ := json.Marshal(map[string]any{"todo_id": todo.ID})
	if res := s.mcpCall(ctx, lead.MachineID, lead.SessionID, "agent_read", read, false); !res.IsError || !strings.Contains(res.Content[0].Text, "members: ") {
		t.Fatalf("an unnamed read: %+v", res)
	}
	if got := deliveredTo(f, m.SessionID); len(got) != 0 {
		t.Fatalf("something was sent: %q", got)
	}
	if res := send(map[string]any{"session_id": m.SessionID}); res.IsError {
		t.Fatalf("named: %+v", res)
	}
	waitFor(t, "the message", func() bool { return len(deliveredTo(f, m.SessionID)) == 1 })
	if got := deliveredTo(f, "s1"); len(got) != 0 {
		t.Fatalf("the other member was told: %q", got)
	}
}

// joinMemberBySupervisor has an idle Agent on mac join the to-do the supervisor Agent supervises, as a member ("web side").
func joinMemberBySupervisor(t *testing.T, s *Service, f *fakeHub, lead TodoAgent, todo Todo) TodoAgent {
	t.Helper()
	ctx := context.Background()
	id := idleHelper(s, f, todo)
	am, ok := s.device(ctx, "mac")
	if !ok {
		t.Fatal("no computer mac")
	}
	c := proto.Session{SessionID: id, MachineID: "mac", Cwd: "/code/web", Agent: "claude", Title: "web side"}
	if _, _, err := s.memberJoin(ctx, leaderRef(lead.MachineID, lead.SessionID), todo.ID, am, c, "web side", nil, 0); err != nil {
		t.Fatalf("join: %v", err)
	}
	cur := todoNow(s, todo.ID)
	return cur.Agents[len(cur.Agents)-1]
}

// Every kind of supervision signal has a scope: a new kind has to say whether it is about one Agent's session or the to-do.
func TestEverySignalKindHasAScope(t *testing.T) {
	kinds := taskleader.Kinds
	if len(kinds) != len(membership.Kinds()) {
		t.Fatalf("%d kinds are routed, %d have a scope", len(kinds), len(membership.Kinds()))
	}
	for _, kind := range kinds {
		if _, ok := membership.ScopeOf(kind); !ok {
			t.Errorf("signal kind %s has no scope in membership", kind)
		}
	}
	// The kinds a signal names a session for are the ones that are session-bound where they are raised.
	for _, kind := range []string{sigWorkerInput, sigWorkerStopped, sigWorkerFault} {
		if !membership.SessionBound(kind) {
			t.Errorf("%s is about one Agent's session", kind)
		}
	}
}

// The assignment is optional in the contract: a row with none reads as before, one with a part carries it.
func TestTheAssignmentIsAnOptionalFieldOfTheAgentRow(t *testing.T) {
	plain, _ := json.Marshal(TodoAgent{MachineID: "box", SessionID: "s1"})
	if strings.Contains(string(plain), "assignment") {
		t.Fatalf("a row with no part: %s", plain)
	}
	with, _ := json.Marshal(TodoAgent{MachineID: "mac", SessionID: "s2", Assignment: &membership.Assignment{Title: "web", Criteria: []string{"a"}, ExpectMinutes: 20, State: membership.StateWorking}})
	if !strings.Contains(string(with), `"assignment":{"title":"web","criteria":["a"],"expect_minutes":20,"state":"working"}`) {
		t.Fatalf("a row with a part: %s", with)
	}
	var back TodoAgent
	if err := json.Unmarshal([]byte(`{"machine_id":"m","session_id":"s","future":1}`), &back); err != nil || back.Assignment != nil {
		t.Fatalf("an old row: %+v %v", back, err)
	}
}

// settledRequest is supervisedRequest with the review undone: the worker s1 and the supervisor Agent work.
func settledRequest(t *testing.T) (*Service, *fakeHub, Todo, TodoAgent) {
	t.Helper()
	s, f, todo, lead := supervisedRequest(t)
	if _, _, err := s.updateSupervision(context.Background(), todo.ID, func(v *Supervision) bool { v.State = ""; return true }); err != nil {
		t.Fatal(err)
	}
	holdDigests(s)
	memberStates(s, f, nil)
	return s, f, todoNow(s, todo.ID), lead
}

// A to-do with a supervisor Agent settles when its workers stop: the supervisor's row is no Agent to wait for.
func TestATodoWithASupervisorAgentSettlesWhenItsWorkerFinishes(t *testing.T) {
	s, f, todo, _ := settledRequest(t)
	ctx := context.Background()
	s.taskWorking(ctx, "box", "s1")
	memberStates(s, f, map[string]string{"s1": proto.StateIdle})
	s.taskTurnEnded(ctx, "box", "s1")
	waitFor(t, "the review", func() bool { return todoNow(s, todo.ID).Supervision.State == reviewPending })
	if !slices.Contains(waitingSignalIDs(s), todo.ID+"|worker_stopped#s1") {
		t.Fatalf("no review is raised: %v", waitingSignalIDs(s))
	}
}

func TestTwoWorkersAndASupervisorAgentSettleOnlyWhenTheSecondFinishes(t *testing.T) {
	s, f, todo, lead := settledRequest(t)
	ctx := context.Background()
	m := joinMemberBySupervisor(t, s, f, lead, todo)
	memberStates(s, f, nil)
	s.taskWorking(ctx, "box", "s1")
	s.taskWorking(ctx, "mac", m.SessionID)
	memberStates(s, f, map[string]string{"s1": proto.StateIdle})
	s.taskTurnEnded(ctx, "box", "s1")
	if st := todoNow(s, todo.ID).Supervision.State; st != "" {
		t.Fatalf("review after the first: %q", st)
	}
	memberStates(s, f, map[string]string{"s1": proto.StateIdle, m.SessionID: proto.StateIdle})
	s.taskTurnEnded(ctx, "mac", m.SessionID)
	waitFor(t, "the review", func() bool { return todoNow(s, todo.ID).Supervision.State == reviewPending })
	waitFor(t, "the review signal", func() bool {
		return slices.ContainsFunc(waitingSignalIDs(s), func(id string) bool { return strings.HasPrefix(id, todo.ID+"|worker_stopped#") })
	})
}

func TestTheSupervisorAgentsOwnTurnEndNeverSettlesTheTodo(t *testing.T) {
	s, f, todo, lead := settledRequest(t)
	ctx := context.Background()
	s.taskWorking(ctx, "box", "s1")
	memberStates(s, f, map[string]string{lead.SessionID: proto.StateIdle})
	if got := s.settleTurn(ctx, lead.MachineID, lead.SessionID, ""); got != settleRefused {
		t.Fatalf("settle: %v", got)
	}
	if st := todoNow(s, todo.ID).Supervision.State; st != "" {
		t.Fatalf("state %q", st)
	}
}

// An Agent sent to a to-do whose supervisor Agent supervises the to-do's own Agents joins them as a member under that
// one supervisor: no to-do of its own beneath it, no second supervisor.
func TestANamedAgentJoinsAMemberSupervisedTodoAsAMember(t *testing.T) {
	s, f, todo, lead := supervisedRequest(t)
	ctx := context.Background()
	id := idleHelper(s, f, todo)
	memberStates(s, f, map[string]string{"s1": proto.StateWorking})
	res, err := giveTask(t, s, "conv1", id, "take the web side", map[string]any{"machine": "mac", "todo_id": todo.ID, "title": "web side"})
	if err != nil || !strings.Contains(res, "joins the Agents at work on it") {
		t.Fatalf("%q %v", res, err)
	}
	cur := todoNow(s, todo.ID)
	if !isMemberSupervised(cur) || len(todoWorkingMembers(cur)) != 2 || len(s.todosOf(ctx, "*")) != 1 {
		t.Fatalf("after the join: member supervised %v, %d members, %d to-dos", isMemberSupervised(cur), len(todoWorkingMembers(cur)), len(s.todosOf(ctx, "*")))
	}
	if now, ok := supervisorAgentOf(s, todo.ID); !ok || now.SessionID != lead.SessionID {
		t.Fatalf("the supervisor Agent changed: %+v", now)
	}
	joined := cur.Agents[len(cur.Agents)-1]
	if joined.SessionID != id || joined.Source != "manual" || joined.Assignment == nil || joined.Assignment.Title != "web side" {
		t.Fatalf("the new member: %+v", joined)
	}
	if got := deliveredTo(f, id); len(got) != 1 || !strings.HasPrefix(got[0], "(Persona: you join to-do "+todo.ID) {
		t.Fatalf("what the member was told: %q", got)
	}
}
