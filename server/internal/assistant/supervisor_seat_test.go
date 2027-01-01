package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/decisions"
	"github.com/shannon0321/jarvis/server/internal/assistant/hookengine"
	"github.com/shannon0321/jarvis/server/internal/assistant/taskleader"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/extwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// seatRequest is a request made by hand, with its own criteria, and one dispatched subtask per name, its Agent at work on box.
func seatRequest(t *testing.T, st Store, names ...string) (*Service, *fakeHub, Todo, []Todo) {
	t.Helper()
	s, f := newQuietServiceOn(t, st)
	f.mu.Lock()
	f.devices = []Device{{ID: "server", Name: "server", Online: true, Reachable: true}, {ID: "box", Name: "box", Online: true, Reachable: true}}
	f.mu.Unlock()
	root, err := s.createTodo(t.Context(), "Release checklist", "Track the release", "", "")
	if err != nil {
		t.Fatal(err)
	}
	var parts []Todo
	for _, name := range names {
		parts = append(parts, planWithTool(t, s, f, part(root.ID, name, nil)))
	}
	return s, f, todoNow(s, root.ID), parts
}

func part(parent, name string, more map[string]any) map[string]any {
	task := map[string]any{"title": name, "prompt": "Do " + name, "machine": "box", "cwd": "/code/" + name, "part_of": parent, "done_when": []string{name + " done"}}
	for k, v := range more {
		task[k] = v
	}
	return task
}

// attach chooses a supervisor Agent for to-do id as Main does, and waits for the Agent.
func attach(t *testing.T, s *Service, f *fakeHub, id string) (string, TodoAgent) {
	t.Helper()
	said, err := runJSON(t, s, "conv1", "todo_update", map[string]any{"id": id, "supervisor": "agent"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the supervisor Agent", func() bool { _, ok := supervisorAgentOf(s, id); return ok })
	lead, _ := supervisorAgentOf(s, id)
	waitFor(t, "the parts under it", func() bool { return supervises(s, lead, id) })
	listAutoAgents(s, f)
	return said, lead
}

// supervises: every open part of request id is supervised by Agent lead.
func supervises(s *Service, lead TodoAgent, id string) bool {
	ref, any := leaderRef(lead.MachineID, lead.SessionID), false
	for _, t := range s.todosOf(context.Background(), "*") {
		if t.PartOf == id && t.DoneAt == nil {
			if supervisorOf(t) != ref {
				return false
			}
			any = true
		}
	}
	return any
}

// toWorkers is what was sent to the Agents of the parts since they started.
func toWorkers(f *fakeHub, parts []Todo) (out []string) {
	for _, p := range parts {
		out = append(out, sendsTo(f, p.Agents[0].MachineID, p.Agents[0].SessionID)...)
	}
	return out
}

func seatNotices(s *Service, conversation string) (out []string) {
	items, _, _ := s.feed(context.Background(), conversation, time.Time{})
	for _, item := range items {
		if item.Kind == feedNotice {
			out = append(out, string(item.Body))
		}
	}
	return out
}

func TestThirdOpenSubtaskChoosesOneSupervisorAndTheFourthSharesIt(t *testing.T) {
	s, f, root, _ := seatRequest(t, todoTestDB(t), "page", "tests")
	if todoNow(s, root.ID).SupervisorChoice != "" || f.agentCount() != 2 {
		t.Fatal("two pieces triggered a supervisor")
	}
	planWithTool(t, s, f, part(root.ID, "docs", nil))
	requestTestIdle(t, s)
	lead, ok := supervisorAgentOf(s, root.ID)
	if !ok || todoNow(s, root.ID).SupervisorChoice != "agent" {
		t.Fatal("third piece did not attach a supervisor")
	}
	planWithTool(t, s, f, part(root.ID, "release", nil))
	s.reseat(t.Context(), "", "")
	requestTestIdle(t, s)
	if !supervises(s, lead, root.ID) || f.agentCount() != 5 || len(seatNotices(s, "conv1")) != 0 {
		t.Fatalf("expected four workers with one supervisor: %+v, %d starts", todoNow(s, root.ID), f.agentCount())
	}
}

// Main chose itself: nothing seats one by itself, however many subtasks are open.
func TestARequestMainKeepsGetsNoSupervisorByItself(t *testing.T) {
	s, f, root, _ := seatRequest(t, todoTestDB(t), "page", "tests")
	if _, err := runJSON(t, s, "conv1", "todo_update", map[string]any{"id": root.ID, "supervisor": "main"}); err != nil {
		t.Fatal(err)
	}
	planWithTool(t, s, f, part(root.ID, "docs", nil))
	planWithTool(t, s, f, part(root.ID, "release", nil))
	s.reseat(t.Context(), "", "")
	if _, ok := supervisorAgentOf(s, root.ID); ok || f.agentCount() != 4 || len(seatNotices(s, "conv1")) != 0 {
		t.Fatalf("a supervisor came anyway: %d agents, %q", f.agentCount(), seatNotices(s, "conv1"))
	}
}

// Attach, take back and attach again while the Agents work: each takes effect at once, whoever takes over hears where each
// subtask stands, the Agents at work get nothing and are not started again, and a supervisor let go counts for nothing.
func TestASupervisorIsAttachedTakenBackAndAttachedAgainUnderRunningAgents(t *testing.T) {
	s, f, root, parts := seatRequest(t, todoTestDB(t), "page", "tests")
	reviewWaits(t, s, parts[0].ID)
	waitFor(t, "the delivery in the main conversation", func() bool { return strings.Contains(strings.Join(f.noticesTo("conv1"), "\n"), parts[0].ID) })
	told := len(f.noticesTo("conv1"))

	said, lead := attach(t, s, f, root.ID)
	if !strings.Contains(said, "supervises 2 open to-dos") && !strings.Contains(said, "is starting for") {
		t.Fatalf("the answer: %s", said)
	}
	first := startsOf(f)[len(startsOf(f))-1]["prompt"].(string)
	if !strings.Contains(first, parts[0].ID+` "page" on box: delivered`) || !strings.Contains(first, parts[1].ID+` "tests"`) {
		t.Fatalf("the new supervisor is not told where each stands:\n%s", first)
	}
	if res := leadCall(s, lead, "task_review", reworkOneGap(parts[0].ID, "add the screenshot")); res.IsError {
		t.Fatalf("it cannot review what it took over: %s", resultText(res))
	}

	said, err := runJSON(t, s, "conv1", "todo_update", map[string]any{"id": root.ID, "supervisor": "main"})
	if err != nil || !strings.Contains(said, "You supervise "+root.ID) || !strings.Contains(said, parts[0].ID+` "page" on box: sent back (round 1)`) || !strings.Contains(said, parts[1].ID) {
		t.Fatalf("Main is not told where each stands: %s %v", said, err)
	}
	if _, seated := supervisorAgentOf(s, root.ID); seated || supervisorOf(todoNow(s, parts[0].ID)) != "conv1" || supervisorOf(todoNow(s, parts[1].ID)) != "conv1" {
		t.Fatal("not all of it came back")
	}
	for _, id := range []string{parts[0].ID, parts[1].ID} {
		if res := leadCall(s, lead, "task_review", acceptEveryCriterion(todoNow(s, id))); !res.IsError || todoNow(s, id).DoneAt != nil {
			t.Fatalf("a supervisor let go still reviews: %s", resultText(res))
		}
	}

	_, again := attach(t, s, f, root.ID)
	if again.SessionID == lead.SessionID {
		t.Fatal("the released Agent was taken again")
	}
	sent := toWorkers(f, parts)
	if len(sent) != 1 || !strings.Contains(sent[0], "add the screenshot") || f.agentCount() != 4 {
		t.Fatalf("the Agents at work were told or started again: %d agents, %q", f.agentCount(), sent)
	}
	if len(f.noticesTo("conv1")) > told+1 {
		t.Fatalf("Main was told the same things again: %q", f.noticesTo("conv1")[told:])
	}
}

func TestASupervisorAgentClosesAllUnreservedSubtasks(t *testing.T) {
	s, f, root, _ := seatRequest(t, todoTestDB(t))
	s.superviseTodo(t.Context(), root.ID, "conv1", []string{"The release is out"}, 0)
	ids := map[string]string{}
	for name, more := range map[string]map[string]any{
		"plain": nil, "merges": nil, "gate": nil, "judged": nil, "asked": nil, "questioned": nil,
	} {
		ids[name] = planWithTool(t, s, f, part(root.ID, name, more)).ID
	}
	// The dependent deployment starts as soon as its prerequisite closes.
	if _, err := runJSON(t, s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{
		part(root.ID, "deploy", map[string]any{"after": []string{ids["gate"]}})}}); err != nil {
		t.Fatal(err)
	}
	edit := s.todos.Edit()
	edit.Item(ids["judged"]).Priority = "high"
	edit.Close()
	// the owner decides something about "asked" for Main, and answers the supervisor's own question about "questioned"
	question := func(id string) decisions.AskRequest {
		return decisions.OpenQuestion(id, time.Now(), "Ship it?", "the owner's call", "1", []string{"yes", "no"})
	}
	decision := question(ids["asked"])
	decision.Key = "ship-asked"
	for _, ask := range []decisions.AskRequest{decision, question(ids["questioned"])} {
		if _, err := s.decisions.Ask(t.Context(), ask); err != nil {
			t.Fatal(err)
		}
	}
	_, lead := attach(t, s, f, root.ID)
	review := func(id string) string {
		t.Helper()
		workerReportedDone(t, s, id)
		res := leadCall(s, lead, "task_review", acceptEveryCriterion(todoNow(s, id)))
		if res.IsError {
			t.Fatalf("review: %s", resultText(res))
		}
		return resultText(res)
	}
	if res := leadCall(s, lead, "task_review", withTodo(ids["merges"], closeTaskArgs("unwanted", "not needed"))); !res.IsError || todoNow(s, ids["merges"]).DoneAt != nil {
		t.Fatalf("a supervisor cancelled: %s", resultText(res))
	}
	if said := review(ids["plain"]); todoNow(s, ids["plain"]).DoneAt == nil || !strings.Contains(said, "accepted and closed") {
		t.Fatalf("an ordinary subtask: %s", said)
	}
	for _, name := range []string{"merges", "gate"} {
		if said := review(ids[name]); todoNow(s, ids[name]).DoneAt == nil || !strings.Contains(said, "accepted and closed") {
			t.Fatalf("%s: %s", name, said)
		}
	}
	for name, why := range map[string]string{"judged": "the owner", "asked": "the owner"} {
		if said := review(ids[name]); todoNow(s, ids[name]).DoneAt != nil || !todoNow(s, ids[name]).AwaitingMain() || !strings.Contains(said, why) {
			t.Fatalf("%s: %s %+v", name, said, todoNow(s, ids[name]).Supervision)
		}
	}
	// its own question holds its acceptance back until the owner answered
	if res := leadCall(s, lead, "task_review", acceptEveryCriterion(todoNow(s, ids["questioned"]))); !res.IsError || todoNow(s, ids["questioned"]).AwaitingMain() ||
		todoNow(s, ids["questioned"]).DoneAt != nil || !strings.Contains(resultText(res), "waiting for the owner's answer") {
		t.Fatalf("accepted over its own open question: %s", resultText(res))
	}
	deploy := s.todosWhere(t.Context(), "*", func(t *Todo) bool { return t.Title == "deploy" })
	s.sweepAdmissionQueue(t.Context())
	requestTestIdle(t, s)
	if len(deploy) != 1 || len(todoNow(s, deploy[0].ID).Agents) != 1 {
		t.Fatalf("the accepted prerequisite did not release deployment: %+v", deploy)
	}
	// the request as a whole is Main's, once its subtasks are over
	for _, id := range []string{deploy[0].ID, ids["questioned"]} {
		if _, err := runJSON(t, s, "conv1", "task_review", withTodo(id, closeTaskArgs("unwanted", "not now"))); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"judged", "asked"} {
		if _, err := runJSON(t, s, "conv1", "task_review", acceptEveryCriterion(todoNow(s, ids[name]))); err != nil {
			t.Fatal(name, err)
		}
	}
	if said := review(root.ID); todoNow(s, root.ID).DoneAt != nil || !todoNow(s, root.ID).AwaitingMain() {
		t.Fatalf("the request: %s", said)
	}
}

func TestSupervisorSeatInheritsAcrossTopics(t *testing.T) {
	s, f, root, _ := seatRequest(t, todoTestDB(t))
	group := createRequestAndPiece(t, s, "conv1", "Visual polish", "", root.ID, nil)
	first := planWithTool(t, s, f, part(group.ID, "Layout", nil))
	// Reserve the launch through the read-only preflight to inspect the pending assignment.
	s.autoGate().Begin(root.ID)
	if out := pieceTool(t, s, "conv1", "todo_update", map[string]any{"id": root.ID, "supervisor": "agent"}); !strings.Contains(out, "1 open to-do") {
		t.Fatalf("choosing the root's supervisor omitted its grandchild: %s", out)
	}
	s.autoGate().End(root.ID, true)
	s.reseat(t.Context(), root.ID, "")
	waitFor(t, "root supervisor assigned to its grandchild", func() bool { return s.agentSupervised(todoNow(s, first.ID)) })
	lead, _ := supervisorAgentOf(s, root.ID)
	second := planWithTool(t, s, f, part(group.ID, "Contrast", map[string]any{"supervisor": true}))
	if s.seatOf(second) != root.ID || todoNow(s, group.ID).SupervisorChoice != "" {
		t.Fatal("explicit supervisor spawned a duplicate inside the topic")
	}
	listAutoAgents(s, f)
	workerReportedDone(t, s, first.ID)
	if res := leadCall(s, lead, "task_review", acceptEveryCriterion(todoNow(s, first.ID))); res.IsError || todoNow(s, first.ID).DoneAt == nil {
		t.Fatalf("root supervisor could not independently close its grandchild: %s", resultText(res))
	}
	if todoNow(s, second.ID).DoneAt != nil {
		t.Fatal("accepting a slice closed its sibling")
	}
	out := pieceTool(t, s, "conv1", "todo_update", map[string]any{"id": root.ID, "supervisor": "main"})
	if !strings.Contains(out, "Yours again") || !strings.Contains(out, second.ID) {
		t.Fatalf("reclaiming supervision omitted the remaining grandchild: %s", out)
	}
	pieceTool(t, s, "conv1", "todo_update", map[string]any{"id": root.ID, "supervisor": "agent"})
	attach(t, s, f, group.ID)
	if got := s.seatOf(todoNow(s, second.ID)); got != group.ID {
		t.Fatalf("topic seat: %q", got)
	}
	pieceTool(t, s, "conv1", "todo_update", map[string]any{"id": second.ID, "supervisor": "main"})
	if got := s.seatOf(todoNow(s, second.ID)); got != "" {
		t.Fatalf("slice's Main choice lost to %q", got)
	}
}

// A question of the supervisor Agent holds the subtask it is about, and no other.
func TestOneSubtasksQuestionHoldsNoOther(t *testing.T) {
	s, f, root, parts := seatRequest(t, todoTestDB(t), "page", "tests")
	_, lead := attach(t, s, f, root.ID)
	ask := leadCall(s, lead, "report_to_supervisor", map[string]any{"kind": "question", "text": "Which region?"})
	if !ask.IsError || !strings.Contains(resultText(ask), "say which one") {
		t.Fatalf("a question about several without saying which: %s", resultText(ask))
	}
	if res := leadCall(s, lead, "report_to_supervisor", map[string]any{"kind": "question", "text": "Which region?", "todo_id": parts[0].ID}); res.IsError {
		t.Fatal(resultText(res))
	}
	workerReportedDone(t, s, parts[1].ID)
	if res := leadCall(s, lead, "task_review", acceptEveryCriterion(todoNow(s, parts[1].ID))); res.IsError || todoNow(s, parts[1].ID).DoneAt == nil {
		t.Fatalf("the other subtask is held: %s", resultText(res))
	}
	if res := leadCall(s, lead, "task_review", acceptEveryCriterion(todoNow(s, parts[0].ID))); !res.IsError || todoNow(s, parts[0].ID).DoneAt != nil {
		t.Fatalf("the asked one was closed over its question: %s", resultText(res))
	}
}

// A supervisor Agent on one computer checks what its workers did on theirs, read only: no computer its workers are not on,
// and no configured write command.
func TestASupervisorsMachineExecReachesOnlyItsWorkersComputers(t *testing.T) {
	s, f, root, parts := seatRequest(t, todoTestDB(t), "page")
	_, lead := attach(t, s, f, root.ID)
	f.mu.Lock()
	f.devices = append(f.devices, Device{ID: "mac", Name: "mac", Online: true, Reachable: true}, Device{ID: "other", Name: "other", Online: true, Reachable: true})
	f.hello.Agents.EffectGate.Commands = []proto.EffectCommand{{Action: "push", Words: []string{"git", "push"}}}
	f.mu.Unlock()
	f.setSessions("mac")
	// a later subtask on another computer joins the same supervisor, which stays where it is
	elsewhere := planWithTool(t, s, f, part(root.ID, "site", map[string]any{"machine": "mac"}))
	waitFor(t, "the subtask on mac under it", func() bool { return supervises(s, lead, root.ID) })
	if lead.MachineID != "box" || todoNow(s, elsewhere.ID).Agents[0].MachineID != "mac" {
		t.Fatalf("not across computers: %s, %+v", lead.MachineID, todoNow(s, elsewhere.ID).Agents)
	}
	var asked []proto.MachineExecParams
	f.answerNode(proto.MethodMachineExec, func(_ string, raw json.RawMessage) (any, error) {
		var p proto.MachineExecParams
		_ = json.Unmarshal(raw, &p)
		asked = append(asked, p)
		return proto.MachineExecResult{Stdout: "ok\n"}, nil
	})
	run := func(machine, command string) proto.ToolResult {
		return leadCall(s, lead, "machine_exec", map[string]any{"machine": machine, "command": command})
	}
	if res := run("box", "git log -1"); res.IsError {
		t.Fatalf("its worker's computer: %s", resultText(res))
	}
	if res := run("mac", "git log -1"); res.IsError {
		t.Fatalf("another worker's computer: %s", resultText(res))
	}
	if res := run("box", "git push origin HEAD"); !res.IsError || !strings.Contains(resultText(res), "push") {
		t.Fatalf("a configured write command ran: %s", resultText(res))
	}
	if res := run("other", "uptime"); !res.IsError || !strings.Contains(resultText(res), "only the computers your workers are on") {
		t.Fatalf("a computer no worker is on: %s", resultText(res))
	}
	if len(asked) != 2 || !strings.HasPrefix(asked[0].Caller, "supervisor conversation "+lead.SessionID) {
		t.Fatalf("asked %+v", asked)
	}
	// its subtasks closed, their computers are no longer its to reach
	for _, id := range []string{parts[0].ID, elsewhere.ID} {
		workerReportedDone(t, s, id)
		if _, err := runJSON(t, s, "conv1", "task_review", acceptEveryCriterion(todoNow(s, id))); err != nil {
			t.Fatal(err)
		}
	}
	if res := run("mac", "git log -1"); !res.IsError || len(asked) != 2 {
		t.Fatalf("a computer of closed work: %s", resultText(res))
	}
}

// A choice saved just before a restart is completed by the watch's first pass after it, once.
func TestAChoiceACutOffManagerSavedIsCompletedAfterARestart(t *testing.T) {
	store := todoTestDB(t)
	s, f, root, parts := seatRequest(t, store, "page", "tests")
	requestTestIdle(t, s)
	if _, err := s.editTodo(t.Context(), root.ID, managerstore.TodoEdit{SupervisorChoice: new(string(taskleader.ByAgent))}); err != nil {
		t.Fatal(err)
	}
	next, g := newQuietServiceOn(t, store)
	g.mu.Lock()
	g.agents = f.agentCount()
	g.mu.Unlock()
	reloadTodos(t, next)
	listAutoAgents(next, g)
	for range 3 {
		next.reseat(t.Context(), "", "")
	}
	waitFor(t, "the supervisor Agent", func() bool { _, ok := supervisorAgentOf(next, root.ID); return ok })
	lead, _ := supervisorAgentOf(next, root.ID)
	waitFor(t, "the parts under it", func() bool { return supervises(next, lead, root.ID) })
	listAutoAgents(next, g)
	next.reseat(t.Context(), "", "")
	if len(startsOf(g)) != 1 || len(toWorkers(g, parts)) != 0 {
		t.Fatalf("%d starts, sent %q", len(startsOf(g)), toWorkers(g, parts))
	}
}

func TestReseatKeepsExistingSupervisorWithoutAStoredChoice(t *testing.T) {
	s, f, root, parts := seatRequest(t, todoTestDB(t), "page", "tests")
	_, lead := attach(t, s, f, root.ID)
	edit := s.todos.Edit()
	edit.Item(root.ID).SupervisorChoice = ""
	edit.Close()
	s.reseat(t.Context(), "", "")
	for _, part := range parts {
		if got := supervisorOf(todoNow(s, part.ID)); got != leaderRef(lead.MachineID, lead.SessionID) {
			t.Fatalf("supervisor changed to %q", got)
		}
	}
}

func TestCancellingARequestLeavesItsSubtasks(t *testing.T) {
	s, f := newQuietServiceOn(t, todoTestDB(t))
	f.mu.Lock()
	f.devices = []Device{{ID: "server", Name: "server", Online: true, Reachable: true}, {ID: "box", Name: "box", Online: true, Reachable: true}}
	f.mu.Unlock()
	root, err := s.createTodo(t.Context(), "Release checklist", "Track the release", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	var parts []Todo
	for _, name := range []string{"page", "tests", "docs", "release"} {
		parts = append(parts, planWithTool(t, s, f, part(root.ID, name, nil)))
	}
	_, lead := attach(t, s, f, root.ID)
	legacy, err := s.createTodo(t.Context(), "Old way", "A leader's own worker", "", "")
	if err != nil {
		t.Fatal(err)
	}
	s.superviseTodo(t.Context(), legacy.ID, leaderRef(lead.MachineID, lead.SessionID), []string{"done"}, 0)
	if err := s.linkTodoAgentWithSource(t.Context(), legacy.ID, "box", "w9", "old", "/code/old", "claude", "", sourceWorker, root.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := runJSON(t, s, "conv1", "task_review", withTodo(root.ID, closeTaskArgs("unwanted", "replaced by another plan"))); err != nil {
		t.Fatal(err)
	}
	s.rehomeLeaderlessWorkers(t.Context())
	s.reseat(t.Context(), "", "")
	for _, p := range parts {
		if cur := todoNow(s, p.ID); cur.DoneAt != nil || supervisorOf(cur) != "conv1" {
			t.Fatalf("subtask %s of a cancelled request: done %v, supervised by %q", cur.Title, cur.DoneAt, supervisorOf(cur))
		}
	}
	if cur := todoNow(s, legacy.ID); cur.DoneAt != nil || cur.Cancelled() || supervisorOf(cur) != "conv1" {
		t.Fatalf("the leader's worker should await Main: %+v", cur)
	}
}

// What the owner is still asked about stays open: a supervisor Agent's accept closes no subtask whose Agent is paused for
// them, or waits with a secret or a form, which no other hold counts. A card held for the supervisor is its own to judge.
func TestASupervisorAgentLeavesOpenWhatTheOwnerIsAsked(t *testing.T) {
	s, f, root, parts := seatRequest(t, todoTestDB(t), "paused", "secret", "form")
	_, lead := attach(t, s, f, root.ID)
	agent := func(i int) TodoAgent { a, _ := workerAgent(todoNow(s, parts[i].ID)); return a }
	paused := agent(0)
	if _, _, err := s.updateSupervision(t.Context(), parts[0].ID, func(v *Supervision) bool {
		return v.Control.SetExecution(assistantwire.ExecutionPause{Machine: paused.MachineID, Session: paused.SessionID, At: time.Now().UTC(), Count: 500, Limit: 500})
	}); err != nil {
		t.Fatal(err)
	}
	card := func(i int, id string, edit func(*proto.Interaction)) {
		a := agent(i)
		ix := proto.Interaction{ID: id, MachineID: a.MachineID, SessionID: a.SessionID, Kind: proto.IxQuestion, CreatedAt: time.Now()}
		edit(&ix)
		s.fleet.mu.Lock()
		if s.fleet.interactions == nil {
			s.fleet.interactions = map[string]*pending{}
		}
		s.fleet.interactions[id] = &pending{ix: ix}
		s.fleet.mu.Unlock()
	}
	card(1, "ix_secret", func(ix *proto.Interaction) { ix.Secret = true })
	card(2, "ix_form", func(ix *proto.Interaction) { ix.Fields = []proto.Field{{Key: "region"}} })
	for i := range parts {
		workerReportedDone(t, s, parts[i].ID)
		res := leadCall(s, lead, "task_review", acceptEveryCriterion(todoNow(s, parts[i].ID)))
		if cur := todoNow(s, parts[i].ID); res.IsError || cur.DoneAt != nil || !cur.AwaitingMain() {
			t.Fatalf("%s: %s %+v", parts[i].Title, resultText(res), cur.Supervision)
		}
	}
}

// A request somebody still asks about does not close by itself when its last subtask does: the question would be
// withdrawn unanswered.
func TestARequestAskedAboutDoesNotCloseByItself(t *testing.T) {
	s, f, root, parts := seatRequest(t, todoTestDB(t), "page", "tests")
	_, lead := attach(t, s, f, root.ID)
	if res := leadCall(s, lead, "report_to_supervisor", map[string]any{"kind": "question", "todo_id": root.ID, "text": "Ship both together or one by one?"}); res.IsError {
		t.Fatal(resultText(res))
	}
	for _, p := range parts {
		workerReportedDone(t, s, p.ID)
		if res := leadCall(s, lead, "task_review", acceptEveryCriterion(todoNow(s, p.ID))); res.IsError || todoNow(s, p.ID).DoneAt == nil {
			t.Fatal(resultText(res))
		}
	}
	s.todos.closeoutNow = func() time.Time { return time.Now().Add(time.Hour) }
	closedByItself := func() bool {
		s.sweepParentCloseout(t.Context())
		return todoNow(s, root.ID).DoneAt != nil
	}
	if closedByItself() {
		t.Fatal("closed over the supervisor's question")
	}
	if res := s.mcpCall(t.Context(), "server", "conv1", "decision_request", mustJSON(map[string]any{"todo_id": root.ID, "question": "Ship together?", "recommend": "one by one", "options": []string{"together", "one by one"}}), true); res.IsError {
		t.Fatal(resultText(res))
	}
	if open, _ := s.decisions.OpenFor(t.Context(), root.ID); !open || closedByItself() {
		t.Fatalf("closed over the owner's question (open %v)", open)
	}
}

// Subtasks that go back to two conversations are told to each of them: one notice does not replace the other.
func TestASupervisorGoneTellsEveryConversationItsSubtasks(t *testing.T) {
	s, f, root, parts := seatRequest(t, todoTestDB(t), "page", "tests")
	_, lead := attach(t, s, f, root.ID)
	if _, _, err := s.updateSupervision(t.Context(), parts[1].ID, func(v *Supervision) bool { v.Above = "conv2"; return true }); err != nil {
		t.Fatal(err)
	}
	s.supervise.digestMu.Lock() // as supervisorGone runs from a digest
	defer s.supervise.digestMu.Unlock()
	s.supervisorGone(t.Context(), leaderRef(lead.MachineID, lead.SessionID), false)
	told := map[string]bool{}
	waitFor(t, "a notice for each", func() bool {
		s.supervise.mu.Lock()
		defer s.supervise.mu.Unlock()
		for _, g := range s.supervise.Pending {
			if g.FaultKind == "session_gone" {
				told[g.To] = true
			}
		}
		return told["conv1"] && told["conv2"]
	})
}

func TestASupervisorsMachinesListIsDeferredReadOnlyAndExcludesWorkMachines(t *testing.T) {
	s, f := newQuietServiceOn(t, todoTestDB(t))
	devs := &resourceDevs{
		fleetDevs: newFleetDevs(),
		machines:  map[string]*proto.Machine{"box": {ID: "box"}, "mac": {ID: "mac", Error: "connection lost"}},
	}
	devs.add("server", "server")
	devs.add("box", "box")
	s.devs = devs
	s.controls = &controlsExt{controls: map[string]extwire.MachineControl{
		"box": {ComputerUse: "on", Driver: "native", Browser: true, Reported: true, ScreenSharing: true},
	}}
	f.mu.Lock()
	f.devices = []Device{
		{ID: "server", Name: "server", Online: true, Reachable: true},
		{ID: "box", Name: "box", Online: true, Reachable: true},
		{ID: "mac", Name: "Mac Mini", Online: false, Reachable: false},
		{ID: "corp-box", Name: "Work Laptop", Online: true, Reachable: true},
	}
	f.hello.Assistant.WorkMachines = []string{"corp-box"}
	f.mu.Unlock()
	root, err := s.createTodo(t.Context(), "Release checklist", "Track the release", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.linkTodoAgentWithSource(t.Context(), root.ID, "box", "sup-1", "supervisor", "/code/app", "claude", "", sourceLeader, ""); err != nil {
		t.Fatal(err)
	}
	lead := TodoAgent{MachineID: "box", SessionID: "sup-1", Source: sourceLeader}

	var found *proto.Tool
	for _, tool := range s.sessionMCPTools(t.Context(), lead.MachineID, lead.SessionID, false, false) {
		if tool.Name == "machines_list" {
			tc := tool
			found = &tc
			break
		}
	}
	if found == nil || !found.DeferLoading {
		t.Fatalf("supervisor catalog machines_list = %+v, want deferred tool", found)
	}

	res := leadCall(s, lead, "machines_list", map[string]any{})
	if res.IsError {
		t.Fatalf("supervisor machines_list failed: %s", resultText(res))
	}
	var payload struct {
		Machines []struct {
			ID       string `json:"id"`
			State    string `json:"state"`
			Controls any    `json:"controls"`
		} `json:"machines"`
	}
	if err := json.Unmarshal([]byte(resultText(res)), &payload); err != nil {
		t.Fatalf("decode machines_list: %v\n%s", err, resultText(res))
	}
	seen := map[string]string{}
	for _, m := range payload.Machines {
		seen[m.ID] = m.State
		if m.Controls != nil {
			t.Errorf("supervisor machines_list exposed controls on %s", m.ID)
		}
	}
	if seen["box"] != "online" || seen["mac"] != "offline" {
		t.Fatalf("supervisor machines_list missing online/offline personal machines: %+v", seen)
	}
	if _, leaked := seen["corp-box"]; leaked {
		t.Fatalf("supervisor machines_list leaked work machine corp-box: %+v", seen)
	}
}

// A subtask supervised by a goal's supervisor Agent carries no SourceLeader row of its own in t.Agents, only
// t.Supervision.Supervisor = leaderRef. External task notifications still use that supervisor.
func TestSubtaskRouteResolvesItsAssignedSupervisor(t *testing.T) {
	s, f, root, parts := seatRequest(t, todoTestDB(t), "backend")
	_, lead := attach(t, s, f, root.ID)
	sub := todoNow(s, parts[0].ID)
	if _, direct := todoSupervisorAgent(sub); direct {
		t.Fatalf("precondition: expected subtask to carry leaderRef on Supervision.Supervisor, not a SourceLeader row: %+v", sub.Agents)
	}
	f.setSessions(lead.MachineID,
		proto.Session{MachineID: lead.MachineID, SessionID: lead.SessionID, Status: proto.StatusIdle},
		proto.Session{MachineID: sub.Agents[0].MachineID, SessionID: sub.Agents[0].SessionID, Status: proto.StatusIdle},
	)
	route, err := (decisionsHost{s}).TodoRoute(t.Context(), sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if route.Supervisor == nil || route.Supervisor.ID != lead.SessionID {
		t.Fatalf("TodoRoute(%s).Supervisor = %+v, want %s/%s (Worker=%+v)", sub.ID, route.Supervisor, lead.MachineID, lead.SessionID, route.Worker)
	}
}

func TestSupervisorPreflightRejectsBeforeWriting(t *testing.T) {
	ctx := t.Context()
	s, f, root, _ := seatRequest(t, todoTestDB(t), "build", "check")
	f.mu.Lock()
	f.zshrc = map[string][]proto.Launcher{"box": {{Name: "claude", Source: "path"}}}
	f.mu.Unlock()
	saveTiers(t, s, map[string]ModelTier{"supervisor": {Launcher: "not-installed"}})
	before := len(s.todosOf(ctx, "*"))
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"todo_update", map[string]any{"id": root.ID, "supervisor": "agent", "notes": "must not save"}},
		{"task_plan", map[string]any{"tasks": []any{part(root.ID, "third", nil)}}},
		{"task_plan", map[string]any{"supervisor": true, "tasks": []any{part("", "single", nil)}}},
	} {
		if _, err := runJSON(t, s, "conv1", tc.tool, tc.args); err == nil || !strings.Contains(err.Error(), "supervisor Agent") {
			t.Fatalf("%s: expected supervisor preflight refusal, got %v", tc.tool, err)
		}
		if got := todoNow(s, root.ID); got.SupervisorChoice != "" || got.Notes != root.Notes || len(s.todosOf(ctx, "*")) != before || len(f.started()) != 2 {
			t.Fatalf("%s wrote before validation", tc.tool)
		}
	}
}

func TestPlanGroupChoosesOnceAndReportsMainsDirectCount(t *testing.T) {
	for _, tc := range []struct {
		name, choice string
		explicit     *bool
	}{
		{"default", "agent", nil}, {"opt in", "agent", new(true)}, {"keep", "main", new(false)},
	} {
		run := func(t *testing.T) {
			ctx := t.Context()
			s, f := supervisorDispatchService(t)
			root := createRequestAndPiece(t, s, "", "Release checklist", "Track the release", "", nil)
			var tasks []map[string]any
			for _, name := range []string{"build", "check", "publish"} {
				task := part("", name, nil)
				delete(task, "part_of")
				tasks = append(tasks, task)
			}
			args := map[string]any{"part_of": root.ID, "group": "Packaging", "tasks": tasks}
			if tc.explicit != nil {
				args["supervisor"] = *tc.explicit
			}
			// The first worker can start a supervisor that takes over one piece at a time.
			// Capture the queued receipt before any worker binds.
			start := holdSessionStarts(f)
			receipt, err := runJSON(t, s, "conv1", "task_plan", args)
			close(start)
			if err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			group := mustTodo(t, s, "Packaging")
			if group.SupervisorChoice != tc.choice || todoNow(s, root.ID).SupervisorChoice != "" {
				t.Fatalf("wrong seat: %s", receipt)
			}
			if strings.Count(receipt, "Main directly supervises") != 1 ||
				!strings.Contains(receipt, "Main directly supervises 3 open") || strings.Contains(receipt, "supervise this task") {
				t.Fatalf("queued group: %s", receipt)
			}
			if tc.choice == "main" {
				if !strings.Contains(receipt, "You check this group") {
					t.Fatal(receipt)
				}
				pieceTool(t, s, "conv1", "task_plan", map[string]any{"tasks": []any{part(group.ID, "later", nil)}})
				synctest.Wait()
				listAutoAgents(s, f)
				s.reseat(ctx, "", "")
				synctest.Wait()
				later := mustTodo(t, s, "later")
				if len(later.Agents) != 1 || supervisorOf(later) != "conv1" || f.agentCount() != 4 || todoNow(s, group.ID).SupervisorChoice != "main" {
					t.Fatal("lost explicit Main choice")
				}
			} else {
				if strings.Count(strings.ToLower(receipt), "supervisor agent") != 1 || !strings.Contains(receipt, "One supervisor Agent is pending") {
					t.Fatal(receipt)
				}
				lead, ok := supervisorAgentOf(s, group.ID)
				if !ok || !supervises(s, lead, group.ID) || f.agentCount() != 4 {
					t.Fatalf("group supervisor missing: %s", receipt)
				}
				confirmed, _ := s.planReceipts(ctx, "conv1", planOf(t, s, "conv1"), nil, nil)
				if confirmed.Shared() != "agent" || confirmed.MainOpen == nil || *confirmed.MainOpen != 0 {
					t.Fatalf("after handoff: %+v", confirmed)
				}
			}
		}
		t.Run(tc.name, func(t *testing.T) { synctest.Test(t, run) })
	}
}

func TestNoSweepOrAncestorOverrideAtThreeOpenPieces(t *testing.T) {
	s, f, root, _ := seatRequest(t, todoTestDB(t))
	choose(t, s, root.ID, taskleader.ByMain)
	group := createRequestAndPiece(t, s, "conv1", "Topic", "", root.ID, nil)
	for _, name := range []string{"build", "check", "publish"} {
		planWithTool(t, s, f, part(group.ID, name, nil))
	}
	choose(t, s, root.ID, taskleader.Follow)
	s.reseat(t.Context(), "", "")
	requestTestIdle(t, s)
	if f.agentCount() != 3 || todoNow(s, group.ID).SupervisorChoice != "" {
		t.Fatal("ancestor choice or call-time boundary ignored")
	}
}

func TestOnlyMainDefaultsToGroupSupervision(t *testing.T) {
	ctx := t.Context()
	s, f, _, _ := seatRequest(t, todoTestDB(t))
	root, err := s.createTodo(ctx, "Side request", "", "side", "")
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := runJSON(t, s, "side", "task_plan", map[string]any{"tasks": []any{part(root.ID, "a", nil), part(root.ID, "b", nil), part(root.ID, "c", nil)}})
	if err != nil {
		t.Fatal(err)
	}
	requestTestIdle(t, s)
	if todoNow(s, root.ID).SupervisorChoice != "" || f.agentCount() != 3 || strings.Contains(receipt, "Main directly supervises") {
		t.Fatalf("a side conversation chose a supervisor or saw Main's load: %s", receipt)
	}
}

// Both calls resolve a missing parent. Hold the later admission at TaskPlanned
// until the other call has published the first two pieces and its choice.
func TestConcurrentPlanBatchesShareTheAdmittedSeat(t *testing.T) {
	for _, tc := range []struct {
		name, group   string
		keep, invalid bool
	}{
		{name: "group keeps Main", group: "Packaging", keep: true},
		{name: "group reaches three", group: "Packaging"},
		{name: "goal reaches three"},
		{name: "group fails preflight", group: "Packaging", invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f := newQuietServiceOn(t, todoTestDB(t))
			if tc.invalid {
				f.mu.Lock()
				f.zshrc = map[string][]proto.Launcher{"box": {{Name: "claude", Source: "path"}}}
				f.mu.Unlock()
				saveTiers(t, s, map[string]ModelTier{"supervisor": {Launcher: "not-installed"}})
			}
			planned, resume := make(chan struct{}), make(chan struct{})
			var held atomic.Bool
			s.lifecycleHooks = hookengine.New(hookengine.Dependencies{Rules: func(_ context.Context, in hookwire.Invocation) []hookwire.RuleConfig {
				if in.Event == hookwire.TaskPlanned && held.CompareAndSwap(false, true) {
					close(planned)
					<-resume
				}
				return nil
			}})
			batch := func(titles ...string) map[string]any {
				var tasks []map[string]any
				for _, title := range titles {
					task := batchTask(title)
					task["machine"] = "box"
					tasks = append(tasks, task)
				}
				args := map[string]any{"part_of": "Release", "tasks": tasks}
				if tc.group != "" {
					args["group"] = tc.group
				}
				return args
			}
			first, later := batch("Build", "Check"), batch("Publish")
			if tc.keep {
				first["supervisor"] = false
				later = batch("Publish", "Report", "Archive")
			}
			done := make(chan error, 1)
			go func() {
				_, err := runJSON(t, s, "conv1", "task_plan", later)
				done <- err
			}()
			select {
			case <-planned:
			case err := <-done:
				t.Fatalf("call did not reach TaskPlanned: %v", err)
			}
			_, firstErr := runJSON(t, s, "conv1", "task_plan", first)
			close(resume)
			err := <-done
			requestTestIdle(t, s)
			if firstErr != nil {
				t.Fatal(firstErr)
			}
			reloadTodos(t, s)
			seat := mustTodo(t, s, "Release")
			if tc.group != "" {
				seat = mustTodo(t, s, tc.group)
			}
			lead, active := supervisorAgentOf(s, seat.ID)
			if tc.invalid {
				if err == nil || !strings.Contains(err.Error(), "supervisor Agent") || !strings.Contains(err.Error(), "written=false") {
					t.Errorf("expected supervisor preflight refusal, got %v", err)
				}
				plans, readErr := s.conversationPlans(t.Context(), "conv1")
				pieces := s.openSupervisedParts(t.Context(), seat.ID)
				if readErr != nil || len(plans) != 1 || len(pieces) != 2 || seat.SupervisorChoice != "" || f.agentCount() != 2 {
					t.Fatalf("plans=%d (%v) pieces=%d choice=%q starts=%d", len(plans), readErr, len(pieces), seat.SupervisorChoice, f.agentCount())
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.keep {
				if seat.SupervisorChoice != "main" || active || f.agentCount() != 5 {
					t.Fatalf("lost opt-out: choice=%q starts=%d", seat.SupervisorChoice, f.agentCount())
				}
			} else if seat.SupervisorChoice != "agent" || !active || !supervises(s, lead, seat.ID) || f.agentCount() != 4 {
				t.Fatalf("expected three workers with one supervisor: choice=%q starts=%d", seat.SupervisorChoice, f.agentCount())
			}
		})
	}
}

func TestMixedGroupKeepsPairedWorkersAndExcludesReusedPersonalWork(t *testing.T) {
	s, _, _ := dispatchProfile(t)
	parts := []Todo{{ID: "personal"}, {ID: "build"}, {ID: "check"}, {ID: "publish"}}
	planned := []PlanTask{
		{ReuseTodo: "personal", ReservedTodoID: "unused", Tier: "simple"},
		{ReservedTodoID: "build", Tier: "project"},
		{ReservedTodoID: "check", Tier: "project"},
		{ReservedTodoID: "publish", Tier: "project"},
	}
	got := s.seatCandidates(t.Context(), Todo{ID: "group"}, parts, planned)
	if len(got) != 3 || got[0].ID != "build" || got[1].ID != "check" || got[2].ID != "publish" {
		t.Fatalf("paired supervisor's candidates: %+v", got)
	}
}

type failedSupervisorHandoffStore struct{ *managerstore.Store }

func (st failedSupervisorHandoffStore) EditTodo(ctx context.Context, id string, e managerstore.TodoEdit, at time.Time) (*managerstore.TodoRow, error) {
	if e.SupervisorChoice != nil && *e.SupervisorChoice == "main" {
		return nil, managerstore.ErrTodoChanged
	}
	return st.Store.EditTodo(ctx, id, e, at)
}

func TestSupervisorHandoffWriteFailureKeepsCooldown(t *testing.T) {
	s, f, todo := newSupervisedServiceOn(t, failedSupervisorHandoffStore{todoTestDB(t)})
	wantSupervisors(t, s)
	listAutoAgents(s, f)
	f.mu.Lock()
	f.failStart = proto.RefuseWork(proto.WorkErrorInvalidArguments, errors.New("invalid selection"))
	f.mu.Unlock()
	s.reseat(t.Context(), todo.ID, "")
	requestTestIdle(t, s)
	if !s.autoGate().Cooling(todo.ID) || todoNow(s, todo.ID).SupervisorChoice != "agent" || len(f.notices()) != 0 {
		t.Fatal("an uncommitted handoff released the cooldown or notified Main")
	}
}
