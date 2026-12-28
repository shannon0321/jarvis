package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/decisions"
	"github.com/shannon0321/jarvis/server/internal/assistant/taskleader"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/extwire"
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

// Nobody chose a supervisor: from the fourth open subtask on the request gets one by itself, says so once, and takes all
// of them over, with no word to the Agents at work and none started again.
func TestAFourthOpenSubtaskSeatsASupervisorAgentByItself(t *testing.T) {
	s, f, root, parts := seatRequest(t, todoTestDB(t), "page", "tests", "docs")
	if _, ok := supervisorAgentOf(s, root.ID); ok || todoNow(s, root.ID).SupervisorChoice != "" || len(seatNotices(s, "conv1")) != 0 {
		t.Fatal("three open subtasks seated a supervisor")
	}
	answer, err := runJSON(t, s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{part(root.ID, "release", nil)}})
	if err != nil || !strings.Contains(answer, "A supervisor Agent was chosen automatically") {
		t.Fatalf("the plan's answer does not say: %q %v", answer, err)
	}
	waitFor(t, "the supervisor Agent", func() bool { _, ok := supervisorAgentOf(s, root.ID); return ok })
	lead, _ := supervisorAgentOf(s, root.ID)
	waitFor(t, "the four under it", func() bool { return supervises(s, lead, root.ID) })
	// the fourth Agent starts in the background, beside the supervisor
	waitFor(t, "the four workers and the supervisor", func() bool { return f.agentCount() == 5 })
	listAutoAgents(s, f)
	if got := seatNotices(s, "conv1"); len(got) != 1 || !strings.Contains(got[0], "Release checklist") {
		t.Fatalf("the notice: %q", got)
	}
	s.reseat(t.Context(), "", "")
	all := s.todosWhere(t.Context(), "*", func(t *Todo) bool { return t.PartOf == root.ID })
	if len(seatNotices(s, "conv1")) != 1 || len(all) != 4 || f.agentCount() != 5 || len(toWorkers(f, parts)) != 0 {
		t.Fatalf("said again, or an Agent was told or started: %q, %d parts, %d agents, %q", seatNotices(s, "conv1"), len(all), f.agentCount(), toWorkers(f, parts))
	}
}

// Main chose itself: nothing seats one by itself, however many subtasks are open.
func TestARequestMainKeepsGetsNoSupervisorByItself(t *testing.T) {
	s, f, root, _ := seatRequest(t, todoTestDB(t), "page", "tests", "docs")
	if _, err := runJSON(t, s, "conv1", "todo_update", map[string]any{"id": root.ID, "supervisor": "main"}); err != nil {
		t.Fatal(err)
	}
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

// What the supervisor Agent accepts it closes, but for what an irreversible action or the owner hangs on, and the request
// as a whole: those stay open for Main, and nothing they hold back starts.
func TestASupervisorAgentClosesOnlyOrdinarySubtasks(t *testing.T) {
	s, f, root, _ := seatRequest(t, todoTestDB(t))
	s.superviseTodo(t.Context(), root.ID, "conv1", []string{"The release is out"}, 0)
	ids := map[string]string{}
	for name, more := range map[string]map[string]any{
		"plain": nil, "merges": {"effects": []string{"merge"}}, "gate": nil, "judged": nil, "asked": nil, "questioned": nil,
	} {
		ids[name] = planWithTool(t, s, f, part(root.ID, name, more)).ID
	}
	// a deployment waits for "gate": once it closes, an irreversible action may start
	if _, err := runJSON(t, s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{
		part(root.ID, "deploy", map[string]any{"effects": []string{"deploy-production"}, "after": []string{ids["gate"]}})}}); err != nil {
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
	for name, why := range map[string]string{"merges": "it declared merge", "gate": "may start", "judged": "the owner", "asked": "the owner"} {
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
	if len(deploy) != 1 || len(deploy[0].Agents) != 0 {
		t.Fatalf("the deployment started on the supervisor's word: %+v", deploy)
	}
	// the request as a whole is Main's, once its subtasks are over
	for _, id := range []string{deploy[0].ID, ids["questioned"]} {
		if _, err := runJSON(t, s, "conv1", "task_review", withTodo(id, closeTaskArgs("unwanted", "not now"))); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"merges", "gate", "judged", "asked"} {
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
	if out := pieceTool(t, s, "conv1", "todo_update", map[string]any{"id": root.ID, "supervisor": "agent"}); !strings.Contains(out, "1 open to-do") {
		t.Fatalf("choosing the root's supervisor omitted its grandchild: %s", out)
	}
	waitFor(t, "root supervisor assigned to its grandchild", func() bool { return s.agentSupervised(todoNow(s, first.ID)) })
	lead, _ := supervisorAgentOf(s, root.ID)
	second := planWithTool(t, s, f, part(group.ID, "Contrast", map[string]any{"supervisor": true}))
	if s.seatOf(second) != root.ID || todoNow(s, group.ID).SupervisorChoice != "" {
		t.Fatal("explicit supervisor spawned a duplicate inside the topic")
	}
	listAutoAgents(s, f)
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
	if res := leadCall(s, lead, "task_review", acceptEveryCriterion(todoNow(s, parts[1].ID))); res.IsError || todoNow(s, parts[1].ID).DoneAt == nil {
		t.Fatalf("the other subtask is held: %s", resultText(res))
	}
	if res := leadCall(s, lead, "task_review", acceptEveryCriterion(todoNow(s, parts[0].ID))); !res.IsError || todoNow(s, parts[0].ID).DoneAt != nil {
		t.Fatalf("the asked one was closed over its question: %s", resultText(res))
	}
}

// A supervisor Agent on one computer checks what its workers did on theirs, read only: no computer its workers are not on,
// and no command the effect gate holds.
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
		t.Fatalf("an effect command ran: %s", resultText(res))
	}
	if res := run("other", "uptime"); !res.IsError || !strings.Contains(resultText(res), "only the computers your workers are on") {
		t.Fatalf("a computer no worker is on: %s", resultText(res))
	}
	if len(asked) != 2 || !strings.HasPrefix(asked[0].Caller, "supervisor conversation "+lead.SessionID) {
		t.Fatalf("asked %+v", asked)
	}
	// its subtasks closed, their computers are no longer its to reach
	for _, id := range []string{parts[0].ID, elsewhere.ID} {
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
	if _, err := s.editTodo(t.Context(), root.ID, db.TodoEdit{SupervisorChoice: new(string(taskleader.ByAgent))}); err != nil {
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

// A supervisor Agent seated by itself changes nothing of what cancelling its request does: the subtasks stay, as under a
// conversation. Only a worker a task leader dispatched itself (linked by Via) goes with the request.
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
	waitFor(t, "the supervisor Agent", func() bool { _, ok := supervisorAgentOf(s, root.ID); return ok })
	lead, _ := supervisorAgentOf(s, root.ID)
	waitFor(t, "the four under it", func() bool { return supervises(s, lead, root.ID) })
	waitFor(t, "the workers", func() bool { return f.agentCount() == 5 })
	listAutoAgents(s, f)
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
	if cur := todoNow(s, legacy.ID); !cur.Cancelled() {
		t.Fatalf("the leader's own worker was left: %+v", cur)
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
	if _, err := runJSON(t, s, "conv1", "ask_escalate", map[string]any{"todo_id": root.ID, "reason": "release order is the owner's call", "recommend": "one by one", "options": []string{"together", "one by one"}}); err != nil {
		t.Fatal(err)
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
// t.Supervision.Supervisor = leaderRef. TodoRoute must still resolve that supervisor Agent so owner answers go
// to the supervisor rather than directly to the worker.
func TestOwnerAnswerToSubtaskSupervisorsQuestionGoesToSupervisorNotWorker(t *testing.T) {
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
