package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/autosupervise"
	"github.com/shannon0321/jarvis/server/internal/assistant/bricks"
	"github.com/shannon0321/jarvis/server/internal/assistant/taskleader"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const scopedSupervisorPolicy = `{"version":1,"roles":{"supervisor":{"allow":["task_plan","todo_create"]}}}`

func seatDispatchSupervisor(t *testing.T, s *Service, f *fakeHub, parent string) (Todo, TodoAgent) {
	t.Helper()
	ctx := t.Context()
	root := createRequestAndPiece(t, s, "request-origin", "Check the release", "", parent, nil)
	if _, err := s.editTodo(ctx, root.ID, managerstore.TodoEdit{SupervisorChoice: new(string(taskleader.ByAgent))}); err != nil {
		t.Fatal(err)
	}
	const session = "supervisor"
	if err := s.linkTodoAgentWithSource(ctx, root.ID, "box", session, root.Title, "/code/review", "claude", "", sourceLeader, ""); err != nil {
		t.Fatal(err)
	}
	f.setSessions("box", proto.Session{SessionID: session, MachineID: "box", Cwd: "/code/review",
		Agent: "claude", Status: proto.StatusIdle, UpdatedAt: time.Now()})
	root, lead, ok := s.leaderTask(ctx, "box", session)
	if !ok {
		t.Fatal("supervisor is not active")
	}
	if _, _, err := s.updateSupervision(ctx, root.ID, func(v *Supervision) bool {
		v.Supervise(leaderRef(lead.MachineID, lead.SessionID), autosupervise.Auto, "conv1")
		v.DoneWhen = []string{"The checks pass"}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	return todoNow(s, root.ID), lead
}

func enableSupervisorDispatch(t *testing.T, s *Service, settings func(string) proto.ToolResult) {
	t.Helper()
	res := onCard(t, s, "persona_settings", true, func() proto.ToolResult {
		return settings(setPolicy(scopedSupervisorPolicy))
	})
	if res.IsError {
		t.Fatal(resultText(res))
	}
}

func supervisorPlanArgs(title string) map[string]any {
	return briefTask(map[string]any{"title": title, "cwd": "/code/" + title,
		"done_when": []string{"The check passes"}})
}

func TestScopedSupervisorDispatch(t *testing.T) {
	s, f, settings := policyMain(t)
	ctx := t.Context()
	root, lead := seatDispatchSupervisor(t, s, f, "")
	const title = "Verify packaging index"
	foreign := createRequestAndPiece(t, s, "conv1", title, "", "", nil)
	args := supervisorPlanArgs(title)
	catalog := func() []proto.Tool { return s.sessionMCPTools(ctx, lead.MachineID, lead.SessionID, false, false) }
	if toolListed(catalog(), "task_plan") || !leadCall(s, lead, "task_plan", args).IsError {
		t.Fatal("a default supervisor can discover or call task_plan")
	}
	const mainHint = "and dispatch new ones in their tree"
	if strings.Contains(s.standingRules(ctx, "server", false), mainHint) {
		t.Fatal("Main's rules advertise unauthorized supervisor dispatch")
	}
	eager := func(tools []proto.Tool) []proto.Tool {
		return slices.DeleteFunc(tools, func(tool proto.Tool) bool { return tool.DeferLoading })
	}
	before := eager(catalog())
	enableSupervisorDispatch(t, s, settings)
	tools := catalog()
	i := slices.IndexFunc(tools, func(tool proto.Tool) bool { return tool.Name == "task_plan" })
	if i < 0 || !tools[i].DeferLoading || tools[i].CoreRank != 0 ||
		!strings.Contains(tools[i].Description, "supervised request") || !reflect.DeepEqual(before, eager(slices.Clone(tools))) {
		t.Fatal("an approved allow must expose the scoped schema with no eager change")
	}
	if !strings.Contains(s.standingRules(ctx, "server", false), mainHint) {
		t.Fatal("Main's rules lost authorized supervisor dispatch")
	}
	if texts := s.standingTexts(ctx, "supervisor"); !slices.ContainsFunc(texts, func(text bricks.Text) bool {
		return strings.Contains(text.Body, "Dispatch subtasks via persona_call(task_plan)")
	}) {
		t.Fatal("tool policy warnings omit authorized supervisor dispatch")
	}
	for _, field := range []string{"related_to", "attachments", "supersedes", "supervisor", "effects", "phase"} {
		if strings.Contains(string(tools[i].InputSchema), `"`+field+`"`) {
			t.Errorf("scoped schema advertises %s", field)
		}
	}
	if toolListed(tools, "todo_create") || !leadCall(s, lead, "todo_create", map[string]any{"title": "Outside"}).IsError {
		t.Fatal("an unrelated assistant tool passed the supervisor ceiling")
	}

	result := leadCall(s, lead, "task_plan", args)
	child := scopedDispatchChild(t, s, result, root, lead, root.ID)
	if strings.Contains(resultText(result), foreign.ID) {
		t.Fatal("the scoped plan disclosed a duplicate from another tree")
	}
	p, err := s.loadPlan(ctx, child.PlanID)
	if err != nil {
		t.Fatal(err)
	}
	if p.Conversation != "conv1" {
		t.Fatalf("plan conversation = %q, want conv1 above row origin %q", p.Conversation, root.Origin)
	}
	waitFor(t, "the worker link", func() bool { return len(todoNow(s, child.ID).Agents) == 1 })
	child = todoNow(s, child.ID)
	worker := child.Agents[0]
	if worker.Source == sourceLeader || toolListed(s.sessionMCPTools(ctx, worker.MachineID, worker.SessionID, false, false), "task_plan") ||
		!leadCall(s, worker, "task_plan", args).IsError || s.workerRefusal(ctx, worker.MachineID, worker.SessionID) == nil {
		t.Fatal("the dispatched worker gained planning authority")
	}
	const workerReport = "The verification target is offline"
	if res := leadCall(s, worker, "report_to_supervisor", map[string]any{"kind": "blocked", "text": workerReport}); res.IsError {
		t.Fatal(resultText(res))
	}
	waitFor(t, "the supervisor to receive the worker report", func() bool {
		return slices.ContainsFunc(sendsTo(f, lead.MachineID, lead.SessionID), func(text string) bool {
			return strings.Contains(text, workerReport)
		})
	})
	if slices.ContainsFunc(f.notices(), func(text string) bool { return strings.Contains(text, workerReport) }) {
		t.Fatal("the worker report also reached Main")
	}

	groupArgs := supervisorPlanArgs("follow-up")
	groupArgs["group"] = "Verification"
	groupResult := leadCall(s, lead, "task_plan", groupArgs)
	if groupResult.IsError {
		t.Fatal(resultText(groupResult))
	}
	grouped := todoNow(s, workReceipt(t, "task_plan", groupResult).TodoIDs[0])
	group := todoNow(s, grouped.PartOf)
	if group.PartOf != root.ID || group.Origin != root.Origin || group.Title != "Verification" {
		t.Fatalf("group escaped the request: %+v", group)
	}
	scopedDispatchChild(t, s, groupResult, root, lead, group.ID)

	reusable := createRequestAndPiece(t, s, root.Origin, "Existing piece", "", group.ID, nil)
	reuseArgs := briefTask(map[string]any{"title": reusable.Title, "cwd": "/code/existing", "todo_id": reusable.ID})
	reused := scopedDispatchChild(t, s, leadCall(s, lead, "task_plan", reuseArgs), root, lead, group.ID)
	if reused.ID != reusable.ID {
		t.Fatalf("wanted to reuse %s, got %s", reusable.ID, reused.ID)
	}
	for _, id := range []string{child.ID, grouped.ID, reused.ID} {
		waitFor(t, "the worker link", func() bool { return len(todoNow(s, id).Agents) == 1 })
		if res := leadCall(s, lead, "task_review", acceptEveryCriterion(todoNow(s, id))); res.IsError {
			t.Fatal(resultText(res))
		}
	}
	if res := leadCall(s, lead, "task_review", acceptEveryCriterion(todoNow(s, root.ID))); res.IsError {
		t.Fatal(resultText(res))
	}
	if cur := todoNow(s, root.ID); cur.DoneAt != nil || !cur.AwaitingMain() {
		t.Fatal("the supervisor must submit the root's acceptance to Main")
	}
}

func scopedDispatchChild(t *testing.T, s *Service, res proto.ToolResult, root Todo, lead TodoAgent, parent string) Todo {
	t.Helper()
	if res.IsError {
		t.Fatal(resultText(res))
	}
	receipt := workReceipt(t, "task_plan", res)
	if len(receipt.TodoIDs) != 1 {
		t.Fatalf("expected one dispatched to-do: %s", resultText(res))
	}
	child := todoNow(s, receipt.TodoIDs[0])
	if child.PartOf != parent || child.Origin != root.Origin || supervisorOf(child) != leaderRef(lead.MachineID, lead.SessionID) {
		t.Fatalf("wrong dispatch lineage: %+v supervisor=%s", child, supervisorOf(child))
	}
	return child
}

func TestScopedSupervisorDispatchRefusesWithoutWrites(t *testing.T) {
	s, f, settings := policyMain(t)
	ctx := t.Context()
	other := createRequestAndPiece(t, s, "conv1", "Other request", "", "", nil)
	root, lead := seatDispatchSupervisor(t, s, f, other.ID)
	piece := createRequestAndPiece(t, s, root.Origin, "Open piece", "", root.ID, nil)
	closed := createRequestAndPiece(t, s, root.Origin, "Closed piece", "", root.ID, nil)
	if _, err := s.editTodo(ctx, closed.ID, managerstore.TodoEdit{Done: new(true)}); err != nil {
		t.Fatal(err)
	}
	enableSupervisorDispatch(t, s, settings)
	setDispatchTiers(t, s, f)
	before := len(s.todosOf(ctx, "*"))
	for _, tc := range []struct {
		name, problem string
		parent        string
		group         string
		fields        map[string]any
	}{
		{name: "foreign parent", parent: other.ID, problem: "part_of"},
		{name: "parent title", parent: root.Title, problem: "todo_ ID"},
		{name: "title with group", parent: "New goal", group: "Topic", problem: "todo_ ID"},
		{name: "closed parent", parent: closed.ID, problem: "is closed"},
		{name: "leaf parent cannot redirect", parent: piece.ID, problem: "nest at most"},
		{name: "group under group", group: "Another topic", problem: "group requires"},
		{name: "foreign reuse", fields: map[string]any{"todo_id": other.ID}, problem: "todo_id"},
		{name: "foreign prerequisite", fields: map[string]any{"after": []string{other.ID}}, problem: "after"},
		{name: "supersedes", fields: map[string]any{"supersedes": piece.ID}, problem: "require Main"},
		{name: "related", fields: map[string]any{"related_to": []string{piece.ID}}, problem: "require Main"},
		{name: "attachments", fields: map[string]any{"attachments": []int{1}}, problem: "require Main"},
		{name: "supervisor", fields: map[string]any{"supervisor": true}, problem: "workers only"},
		{name: "incompatible supervisor", fields: map[string]any{"tier": "project"}, problem: "requires a different supervisor"},
		{name: "qualified model", fields: map[string]any{"model": "project-relay/worker-example"}, problem: "requires a different supervisor"},
		{name: "leader", fields: map[string]any{"role": "leader"}, problem: "workers only"},
		{name: "effects with omitted phase", fields: map[string]any{"effects": []string{"merge"}}, problem: "effects"},
		{name: "effects in verify phase", fields: map[string]any{"phase": "verify", "effects": []string{"merge"}}, problem: "effects"},
		{name: "effect phase alone", fields: map[string]any{"phase": "effect"}, problem: "phase: effect"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := briefTask(tc.fields)
			if tc.parent != "" {
				args["part_of"] = tc.parent
			}
			if tc.group != "" {
				args["group"] = tc.group
			}
			res := leadCall(s, lead, "task_plan", args)
			if !res.IsError || !strings.Contains(resultText(res), tc.problem) || !strings.Contains(resultText(res), "written=false") {
				t.Fatalf("expected a pre-dispatch refusal mentioning %q, got %s", tc.problem, resultText(res))
			}
			if n := len(s.todosOf(ctx, "*")); n != before || f.agentCount() != 0 {
				t.Fatalf("refused plan changed the ledger: %d to-dos, %d starts", n, f.agentCount())
			}
		})
	}
	setSettings(t, s, func(v *Settings) {
		v.DispatchPolicy = &DispatchPolicy{Rules: []DispatchRule{{ConversationClass: dispatchClassOther,
			Deny: []string{"task_plan"}, Message: "Dispatch is closed for this class."}}}
	})
	if res := leadCall(s, lead, "task_plan", supervisorPlanArgs("guarded")); !res.IsError ||
		!strings.Contains(resultText(res), "Dispatch is closed for this class.") {
		t.Fatalf("scoped planning skipped the dispatch policy: %s", resultText(res))
	}
}

func TestScopedSupervisorDispatchKeepsPersonalWorkOffDedicatedLaunchers(t *testing.T) {
	s, f, settings := policyMain(t)
	root, lead := seatDispatchSupervisor(t, s, f, "")
	enableSupervisorDispatch(t, s, settings)
	paired := setDispatchTiers(t, s, f)["supervisor-project"]
	row := boxAgent(lead.SessionID)
	row.Launcher, row.Model, row.Effort = paired.Launcher, paired.Model, paired.Effort
	f.setSessions("box", row)
	args := briefTask(map[string]any{"tier": "simple"})
	if res := leadCall(s, lead, "task_plan", args); !res.IsError || !strings.Contains(resultText(res), "requires a different supervisor") || f.agentCount() != 0 {
		t.Fatalf("scoped dispatch crossed profiles: %s", resultText(res))
	}
	args["part_of"] = root.ID
	res, err := runResult(t, s, "conv1", "task_plan", args)
	if err != nil {
		t.Fatal(err)
	}
	id := workReceipt(t, "task_plan", res).TodoIDs[0]
	if supervisorOf(todoNow(s, id)) != "conv1" {
		t.Fatal("the dedicated supervisor took over a personal task")
	}
	checkPlanSupervisor(t, resultText(res), id, "You supervise this task")
}

func TestScopedSupervisorDispatchSeatBoundary(t *testing.T) {
	s, f, settings := policyMain(t)
	ctx := t.Context()
	root, lead := seatDispatchSupervisor(t, s, f, "")
	mainGroup := createRequestAndPiece(t, s, root.Origin, "Main's topic", "", root.ID, nil)
	agentGroup := createRequestAndPiece(t, s, root.Origin, "Another supervisor's topic", "", root.ID, nil)
	transferred := createRequestAndPiece(t, s, root.Origin, "Reassigned task", "", root.ID, nil)
	for id, choice := range map[string]taskleader.Choice{mainGroup.ID: taskleader.ByMain, agentGroup.ID: taskleader.ByAgent} {
		if _, err := s.editTodo(ctx, id, managerstore.TodoEdit{SupervisorChoice: new(string(choice))}); err != nil {
			t.Fatal(err)
		}
	}
	const originalCriterion = "Keep the existing criterion"
	if err := s.superviseTodo(ctx, transferred.ID, "conv1", []string{originalCriterion}, 0); err != nil {
		t.Fatal(err)
	}
	enableSupervisorDispatch(t, s, settings)
	before := len(s.todosOf(ctx, "*"))
	for name, args := range map[string]map[string]any{
		"Main parent":         {"tasks": supervisorPlanArgs("check")["tasks"], "part_of": mainGroup.ID},
		"child seat parent":   {"tasks": supervisorPlanArgs("check")["tasks"], "part_of": agentGroup.ID},
		"existing Main group": {"tasks": supervisorPlanArgs("check")["tasks"], "group": mainGroup.Title},
		"Main reuse":          briefTask(map[string]any{"todo_id": transferred.ID}),
		"root reuse":          briefTask(map[string]any{"todo_id": root.ID}),
	} {
		t.Run(name, func(t *testing.T) {
			res := leadCall(s, lead, "task_plan", args)
			if !res.IsError || !strings.Contains(resultText(res), "written=false") {
				t.Fatalf("the supervisor crossed its seat boundary: %s", resultText(res))
			}
		})
	}
	scoped := &supervisorPlan{root: root.ID, caller: leaderRef(lead.MachineID, lead.SessionID)}
	if err := s.supervisePlanTask(ctx, transferred.ID, scoped.caller, &PlanTask{ReuseTodo: transferred.ID}, scoped); !errors.Is(err, errLeaderScope) {
		t.Fatalf("supervision write ignored the current assignment: %v", err)
	}
	if cur := todoNow(s, transferred.ID); supervisorOf(cur) != "conv1" || !slices.Equal(cur.Supervision.DoneWhen, []string{originalCriterion}) {
		t.Fatal("a refused takeover changed Main's task")
	}
	if len(s.todosOf(ctx, "*")) != before || f.agentCount() != 0 {
		t.Fatal("a refused plan made to-dos or started an agent")
	}
}

func TestScopedSupervisorDispatchTaint(t *testing.T) {
	s, f, settings := policyMain(t)
	root, lead := seatDispatchSupervisor(t, s, f, "")
	enableSupervisorDispatch(t, s, settings)
	taint(t, s, lead.MachineID, lead.SessionID)
	f.mu.Lock()
	f.startReply = func(args map[string]any, row *proto.Session) {
		if reserved, _ := args["session_id"].(string); reserved != "" {
			row.SessionID = reserved
		}
	}
	f.mu.Unlock()
	raw, err := json.Marshal(supervisorPlanArgs("check"))
	if err != nil {
		t.Fatal(err)
	}
	call := func(ctx context.Context) proto.ToolResult {
		return s.mcpCall(ctx, lead.MachineID, lead.SessionID, "task_plan", raw, false)
	}
	putGuard(t, s, DispatchGuard{Enabled: true, Targets: []DispatchGuardTarget{{MachineID: lead.MachineID,
		SessionID: lead.SessionID, Deny: []string{"task_plan"}}}})
	if toolListed(s.sessionMCPTools(t.Context(), lead.MachineID, lead.SessionID, false, false), "task_plan") {
		t.Fatal("dispatch guard did not hide scoped task_plan")
	}
	cards, refused := answerCards(t, s, false, call)
	if len(cards) != 0 || !refused.IsError || !strings.Contains(resultText(refused), dispatchGuardRefusalText) {
		t.Fatalf("scope bypassed the dispatch guard or asked approval first: %s", resultText(refused))
	}
	putGuard(t, s, DispatchGuard{})
	before := len(s.todosOf(t.Context(), "*"))
	// A supervisor cannot obtain a live owner grant through a raw card.
	cards, refused = answerCards(t, s, true, call)
	if len(cards) != 0 || !refused.IsError || !strings.Contains(resultText(refused), "report_to_supervisor") || len(s.todosOf(t.Context(), "*")) != before {
		t.Fatalf("untrusted dispatch escaped supervision: %s", resultText(refused))
	}
	// An already verified call must still propagate its untrusted origin.
	approved := causalToolCheck{s.canonical(lead.MachineID), lead.SessionID, "task_plan", string(raw)}
	res := call(context.WithValue(t.Context(), causalToolCheckKey{}, approved))
	child := scopedDispatchChild(t, s, res, root, lead, root.ID)
	waitFor(t, "the tainted worker link", func() bool { return len(todoNow(s, child.ID).Agents) == 1 })
	agent := todoNow(s, child.ID).Agents[0]
	cause, err := s.causal.ForToolCall(t.Context(), agent.MachineID, agent.SessionID)
	if err != nil || cause.Trust != hookwire.TrustExternalUntrusted || cause.RootID != "demo" || cause.DispatchGen != 1 {
		t.Fatalf("the worker lost the untrusted input: %+v, %v", cause, err)
	}

	cards, denied := answerCards(t, s, false, call)
	if !denied.IsError || len(cards) != 0 {
		t.Fatalf("same call reused the owner's earlier approval: %s", resultText(denied))
	}
	ownerApp(s, false)
	offline := call(t.Context())
	if !offline.IsError || !strings.Contains(resultText(offline), "requires live owner approval") ||
		len(s.pendingInteractions()) != 0 || len(s.todosOf(t.Context(), "*")) != before+1 {
		t.Fatalf("offline taint fence let the call through or left a card: %s", resultText(offline))
	}
}
