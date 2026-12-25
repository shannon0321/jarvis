package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/askroute"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/mcpserver"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// policyMain is the main conversation conv1 on server with a database, and persona_settings for tool_policy.
func policyMain(t *testing.T) (*Service, *fakeHub, func(string) proto.ToolResult) {
	t.Helper()
	s, f := newQuietServiceOn(t, todoTestDB(t))
	f.mu.Lock()
	f.hello.Locale = "en"
	f.mu.Unlock()
	return s, f, func(args string) proto.ToolResult {
		return s.mcpCall(context.Background(), "server", "conv1", "persona_settings", json.RawMessage(args), true)
	}
}

func setPolicy(doc string) string {
	return `{"action":"set","key":"tool_policy","value":` + doc + `}`
}

type policyRole struct {
	Role    string
	Added   []string
	Removed []string
}

type policyReport struct {
	Saved            bool   `json:"saved"`
	DryRun           bool   `json:"dry_run"`
	RequiresApproval bool   `json:"requires_approval"`
	Revision         int64  `json:"revision"`
	RevertToken      string `json:"revert_token"`
	Reasons          []struct {
		Role, Why, Tool, Selector string
	} `json:"reasons"`
	Roles    []policyRole                                 `json:"roles"`
	Warnings []struct{ Role, Why, Tool, Selector string } `json:"warnings"`
}

func policyReportOf(t *testing.T, res proto.ToolResult) policyReport {
	t.Helper()
	text := res.Content[0].Text
	var r policyReport
	if res.IsError || json.Unmarshal([]byte(text[strings.Index(text, "{"):]), &r) != nil {
		t.Fatalf("report: %s", text)
	}
	return r
}

// The effect classifier over the real role profiles: what gives a kind more, or asks less, needs the owner.
func TestToolPolicyEffectClassifier(t *testing.T) {
	_, _, tool := policyMain(t)
	// A narrowed policy in force, to judge changes back from.
	start := `{"version":1,"roles":{"worker":{"deny":["a2a_create"]},"main":{"ask":["machine_exec"]}}}`
	if r := policyReportOf(t, tool(setPolicy(start))); !r.Saved || r.Revision != 1 {
		t.Fatalf("narrowing: %+v", r)
	}
	// with adds roles to start's.
	with := func(roles string) string {
		return `{"version":1,"roles":{"worker":{"deny":["a2a_create"]},"main":{"ask":["machine_exec"]},` + roles + `}}`
	}
	for _, tc := range []struct {
		name, doc string
		why       []string // "role why tool-or-selector", nil: saved at once
		removed   string   // a tool a role loses
	}{
		{"deny more", with(`"scheduled":{"deny":["agent_send"]}`), nil, "agent_send"},
		{"lazy and eager", with(`"supervisor":{"lazy":["knowledge_read"],"eager":["machines_list"]}`), nil, ""},
		{"ask more", with(`"assistant":{"ask":["tag:write"]}`), nil, ""},
		{"deny the floor", with(`"supervisor":{"deny":["report_to_supervisor","task_review"]}`), nil, ""},
		{"deny for guests", with(`"guest":{"deny":["tag:write"]}`), nil, ""},
		{"an assistant tool past a supervisor's scope", with(`"supervisor":{"allow":["todo_create"]}`), nil, ""},
		{"allow a tool", with(`"supervisor":{"allow":["a2a_read"]}`), []string{"supervisor gains a2a_read"}, ""},
		{"allow a worker a to-do", `{"version":1,"roles":{"main":{"ask":["machine_exec"]},"worker":{"deny":["a2a_create"],"allow":["todo_create"]}}}`,
			[]string{"worker gains todo_create"}, ""},
		{"a source for later", with(`"scheduled":{"allow":["source:demo"]}`), []string{"scheduled reaches_later allow source:demo"}, ""},
		{"a name no tool has", with(`"scheduled":{"allow":["demo_tool"]}`), []string{"scheduled reaches_later allow demo_tool"}, ""},
		{"drop a deny", `{"version":1,"roles":{"main":{"ask":["machine_exec"]}}}`, []string{"worker gains a2a_create"}, ""},
		{"drop an ask", `{"version":1,"roles":{"worker":{"deny":["a2a_create"]}}}`, []string{"main asks_less machine_exec"}, ""},
	} {
		r := policyReportOf(t, tool(strings.Replace(setPolicy(tc.doc), `"action":"set"`, `"action":"set","dry_run":true`, 1)))
		var why []string
		for _, reason := range r.Reasons {
			why = append(why, reason.Role+" "+reason.Why+" "+reason.Tool+reason.Selector)
		}
		if !r.DryRun || r.RequiresApproval != (tc.why != nil) || !slices.Equal(why, tc.why) {
			t.Errorf("%s: requires %v, %v; want %v", tc.name, r.RequiresApproval, why, tc.why)
		}
		if tc.removed != "" && !slices.ContainsFunc(r.Roles, func(role policyRole) bool { return slices.Contains(role.Removed, tc.removed) }) {
			t.Errorf("%s: %s not reported removed: %+v", tc.name, tc.removed, r.Roles)
		}
	}
	// Floor tools and unknown names are warned of; a removed tool that the standing instructions name is too.
	r := policyReportOf(t, tool(`{"action":"set","dry_run":true,"key":"tool_policy","value":{"version":1,"roles":{"main":{"deny":["persona_settings","agent_send","todo_gett"]}}}}`))
	var warned []string
	for _, w := range r.Warnings {
		warned = append(warned, w.Why+" "+w.Tool+w.Selector)
	}
	if !slices.Contains(warned, "floor_tool deny persona_settings") || !slices.Contains(warned, "unknown_tool deny todo_gett") ||
		!slices.Contains(warned, "named_in_rules agent_send") {
		t.Errorf("warnings %v", warned)
	}
	// The dry runs saved nothing and raised no card.
	if out := tool(`{"action":"get","key":"tool_policy"}`).Content[0].Text; !strings.Contains(out, `"revision":1`) || strings.Contains(out, "pending") {
		t.Errorf("after dry runs: %s", out)
	}
	// Refused before anything is weighed.
	for _, bad := range []string{`{"version":1,"roles":{"main":{"deny":["tag:wrtie"]}}}`, `{"version":1,"roles":{"main":{"deny":["a b"]}}}`, `"x"`} {
		if res := tool(setPolicy(bad)); !res.IsError {
			t.Errorf("%s was taken: %s", bad, res.Content[0].Text)
		}
	}
}

// A policy narrows at once, widens only on the owner's card, and the calls it holds or refuses say so.
func TestToolPolicyCardsAndCalls(t *testing.T) {
	s, _, tool := policyMain(t)
	ctx := t.Context()
	owner := devicewire.WithOwnerAnswer(ctx)
	yes, no := true, false
	answer := func(want string, allow *bool) {
		t.Helper()
		waitFor(t, "a card", func() bool { return len(s.pendingInteractions()) == 1 })
		ix := s.pendingInteractions()[0]
		if want != "" && !strings.Contains(ix.Summary, want) {
			t.Fatalf("card %q does not say %q", ix.Summary, want)
		}
		if askroute.MainMayAnswer(ix) && ix.ToolName != "persona_settings" {
			t.Fatalf("the main conversation may answer for the owner: %+v", ix)
		}
		if err := s.resolveApproved(owner, ix.ID, proto.Resolution{Allow: allow}, nil); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the card gone", func() bool { return len(s.pendingInteractions()) == 0 })
	}
	call := func(machine, session, name, args string, assistant bool) proto.ToolResult {
		return s.mcpCall(ctx, machine, session, name, json.RawMessage(args), assistant)
	}

	// Narrowing is saved at once; running conversations list again.
	_, changed := s.mcpChanges.snapshot()
	r := policyReportOf(t, tool(setPolicy(`{"version":1,"roles":{"main":{"deny":["agent_archive"],"ask":["todo_list"]},"worker":{"deny":["a2a_create"]}}}`)))
	if !r.Saved || r.Revision != 1 || r.RevertToken == "" || len(s.pendingInteractions()) != 0 {
		t.Fatalf("narrowing: %+v", r)
	}
	select {
	case <-changed:
	default:
		t.Fatal("running conversations were not told")
	}
	if cursor := s.toolsCursor(ctx, "server", "conv1", true, "base"); !strings.HasSuffix(cursor, ":policy=1") {
		t.Fatalf("cursor %q", cursor)
	}
	// A denied tool says why, through both entry points.
	for _, res := range []proto.ToolResult{call("server", "conv1", "agent_archive", `{}`, true),
		s.Tool(ctx, ToolCall{Name: "agent_archive", MachineID: "server", SessionID: "conv1"}),
		call("box", "standalone-worker", "a2a_create", `{}`, false)} {
		if !res.IsError || !strings.HasSuffix(res.Content[0].Text, "is disabled by the owner's tool policy") {
			t.Fatalf("a denied call: %+v", res)
		}
	}
	if res := call("server", "conv1", "no_such_tool", `{}`, true); res.Content[0].Text != "unknown tool no_such_tool" {
		t.Fatalf("an unknown call: %s", res.Content[0].Text)
	}

	// A held call waits for the owner: refused without their yes, run with it.
	held := make(chan proto.ToolResult, 1)
	for _, tc := range []struct {
		allow *bool
		ran   bool
	}{{&no, false}, {&yes, true}} {
		go func() { held <- call("server", "conv1", "todo_list", `{}`, true) }()
		answer("Your tool policy asks you before todo_list runs.", tc.allow)
		res := <-held
		if res.IsError == tc.ran || !tc.ran && !strings.Contains(res.Content[0].Text, "did not allow") {
			t.Fatalf("allow %v: %+v", *tc.allow, res)
		}
	}

	// Widening waits on the card; the policy in force stays meanwhile.
	wide := `{"version":1,"roles":{"main":{"deny":["agent_archive"],"ask":["todo_list"]},"worker":{"deny":["a2a_create"],"allow":["todo_create"]}}}`
	widened := make(chan proto.ToolResult, 1)
	go func() { widened <- tool(setPolicy(wide)) }()
	waitFor(t, "a card", func() bool { return len(s.pendingInteractions()) == 1 })
	if res := call("box", "standalone-worker", "todo_create", `{"title":"Demo"}`, false); res.Content[0].Text != "unknown tool todo_create" {
		t.Fatalf("widened before the answer: %+v", res)
	}
	if out := tool(`{"action":"get","key":"tool_policy"}`).Content[0].Text; !strings.Contains(out, `"activation_state":"awaiting_approval"`) ||
		!strings.Contains(out, `"revision":1`) {
		t.Fatalf("while waiting: %s", out)
	}
	answer("Worker Agents: may now use todo_create.", &yes)
	res := <-widened
	if res.IsError || !strings.Contains(res.Content[0].Text, "The owner allowed it.") {
		t.Fatalf("approved: %+v", res)
	}
	approved := policyReportOf(t, res)
	// The grant lists and runs, under the assistant's ceilings.
	if !slices.ContainsFunc(s.sessionMCPTools(ctx, "box", "standalone-worker", false, false), func(t proto.Tool) bool { return t.Name == "todo_create" }) {
		t.Fatal("the granted tool is not listed")
	}
	if res := call("box", "standalone-worker", "todo_create", `{"title":"Demo"}`, false); res.IsError {
		t.Fatalf("the granted call: %s", res.Content[0].Text)
	}
	if !slices.ContainsFunc(s.openTodos(ctx, func(*Todo) bool { return true }), func(t Todo) bool { return t.Title == "Demo" }) {
		t.Fatal("the granted call made no to-do")
	}

	// Going back from there is narrower: saved at once.
	out := tool(`{"action":"revert","value":"` + approved.RevertToken + `"}`)
	if back := policyReportOf(t, out); !back.Saved || back.Revision != 3 {
		t.Fatalf("revert: %s", out.Content[0].Text)
	}
	if res := call("box", "standalone-worker", "todo_create", `{"title":"Demo"}`, false); res.Content[0].Text != "unknown tool todo_create" {
		t.Fatalf("after revert: %+v", res)
	}
	// Dropping every restriction is wider: a denial leaves the policy as it is.
	gone := make(chan proto.ToolResult, 1)
	go func() { gone <- tool(setPolicy(`{"version":1,"roles":{}}`)) }()
	answer("Main chat: may now use agent_archive.", &no)
	if res := <-gone; !strings.Contains(res.Content[0].Text, "declined") {
		t.Fatalf("denied: %+v", res)
	}
	if res := call("server", "conv1", "agent_archive", `{}`, true); !strings.HasSuffix(res.Content[0].Text, "is disabled by the owner's tool policy") {
		t.Fatalf("after the denial: %+v", res)
	}
}

// The Manager's list, relayed as the node does, is what personad mcp declares to Claude and Antigravity.
func TestToolPolicyReachesTheClient(t *testing.T) {
	s, f, tool := policyMain(t)
	ctx := t.Context()
	root := startTaskLeader(t, s, f)
	if r := policyReportOf(t, tool(setPolicy(`{"version":1,"roles":{
		"main":{"deny":["agent_archive","source:demo"],"lazy":["agent_read"],"eager":["schedule_followup"]},
		"scheduled":{"deny":["schedule_state_set"]},
		"supervisor":{"deny":["machine_exec","report_to_supervisor"]}}}`))); !r.Saved {
		t.Fatalf("%+v", r)
	}
	relay := func(machine, session string, assistant bool) proto.MCPToolsSnapshot {
		t.Helper()
		sent, err := json.Marshal(s.sessionMCPToolsSince(ctx, machine, session, assistant, false, ""))
		if err != nil {
			t.Fatal(err)
		}
		var got proto.MCPToolsSnapshot
		if err := json.Unmarshal(sent, &got); err != nil || got.Error != "" {
			t.Fatalf("%v %s", err, got.Error)
		}
		return got
	}
	main := relay("server", "conv1", true)
	if !slices.Contains(main.Disabled, "agent_archive") {
		t.Fatalf("disabled %v", main.Disabled)
	}
	for _, agy := range []bool{false, true} {
		declared := mcpserver.Declared(main, agy)
		if slices.Contains(declared, "agent_archive") || slices.Contains(declared, "agent_read") || !slices.Contains(declared, "schedule_followup") {
			t.Errorf("agy %v: %v", agy, declared)
		}
		if i := slices.Index(declared, "persona_settings"); i < 0 || agy && i != 0 || !slices.Contains(declared, "persona_call") {
			t.Errorf("agy %v: the floor moved: %v", agy, declared)
		}
	}
	// A patrol takes its own entry, not the main chat's.
	s.originSet(ctx, "server", "patrol", OriginTask, "patrol", "")
	patrol := relay("server", "patrol", true)
	if !slices.Equal(patrol.Disabled, []string{"schedule_state_set"}) || slices.Contains(mcpserver.Declared(patrol, false), "schedule_state_set") {
		t.Errorf("patrol: disabled %v", patrol.Disabled)
	}
	sup := relay("box", root.Agents[0].SessionID, false)
	declared := mcpserver.Declared(sup, true)
	if slices.Contains(declared, "machine_exec") || !slices.Contains(sup.Disabled, "machine_exec") || !slices.Contains(declared, "report_to_supervisor") {
		t.Errorf("supervisor: declared %v, disabled %v", declared, sup.Disabled)
	}
	// The plugin registration list takes the same rules.
	for _, listed := range s.runtimeLeaderTools(ctx, "box", root.Agents[0].SessionID, false) {
		if listed.Name == "machine_exec" {
			t.Error("the runtime registers a denied tool")
		}
	}
}

// answerOrNoCard runs call and returns its answer, failing on any card it raises.
func answerOrNoCard(t *testing.T, s *Service, call func() proto.ToolResult) proto.ToolResult {
	t.Helper()
	done := make(chan proto.ToolResult, 1)
	go func() { done <- call() }()
	waitFor(t, "an answer", func() bool { return len(done) == 1 || len(s.pendingInteractions()) > 0 })
	if cards := s.pendingInteractions(); len(cards) != 0 {
		t.Fatalf("a card for a call that is refused anyway: %+v", cards)
	}
	return <-done
}

// onCard waits for call's one card, about tool (any when ""), answers it and returns the call's answer.
func onCard(t *testing.T, s *Service, tool string, allow bool, call func() proto.ToolResult) proto.ToolResult {
	t.Helper()
	done := make(chan proto.ToolResult, 1)
	go func() { done <- call() }()
	waitFor(t, "a card", func() bool { return len(s.pendingInteractions()) == 1 })
	ix := s.pendingInteractions()[0]
	if tool != "" && ix.ToolName != tool {
		t.Fatalf("card for %q, want %q", ix.ToolName, tool)
	}
	if err := s.resolveApproved(devicewire.WithOwnerAnswer(t.Context()), ix.ID, proto.Resolution{Allow: &allow}, nil); err != nil {
		t.Fatal(err)
	}
	return <-done
}

// unlistedExt is a connector with one tool that no list carries and that is called by name
// (connector.Manifest.Unlisted).
type unlistedExt struct {
	leanBudgetExt
	ran int // read after the call's answer
}

func (*unlistedExt) AgentTools(context.Context, bool) (agents, assistantOnly []proto.Tool) {
	return nil, nil
}

func (*unlistedExt) ConnectorTool(name string) bool { return name == "demo_unlisted" }

func (e *unlistedExt) CallTool(_ context.Context, _, _, name string, _ json.RawMessage, _ bool) (proto.ToolResult, bool) {
	if name != "demo_unlisted" {
		return proto.ToolResult{}, false
	}
	e.ran++
	return proto.TextResult("ran", false), true
}

// A connector's unlisted tool is under the owner's tool policy like a listed one: asked about by its tags, refused as
// disabled when denied, and never asked about where it cannot run.
func TestToolPolicyHoldsUnlistedTools(t *testing.T) {
	s, f, tool := policyMain(t)
	ext := &unlistedExt{}
	s.SetExtensions(ext)
	root := startTaskLeader(t, s, f)
	f.mu.Lock()
	f.hello.Assistant.WorkMachines = []string{"work-box"}
	f.mu.Unlock()
	const asking = `"main":{"ask":["tag:write"]},"supervisor":{"ask":["tag:write"]}`
	if r := policyReportOf(t, tool(setPolicy(`{"version":1,"roles":{`+asking+`,"worker":{"ask":["tag:extension","demo_typo"]}}}`))); !r.Saved {
		t.Fatalf("%+v", r)
	}
	call := func(machine, session, name string, assistant bool) func() proto.ToolResult {
		return func() proto.ToolResult {
			return s.mcpCall(context.Background(), machine, session, name, json.RawMessage(`{}`), assistant)
		}
	}
	for _, caller := range []func() proto.ToolResult{call("server", "conv1", "demo_unlisted", true), call("box", "standalone-worker", "demo_unlisted", false)} {
		ran := ext.ran
		if res := onCard(t, s, "demo_unlisted", false, caller); !res.IsError || ext.ran != ran {
			t.Fatalf("denied on the card: %+v, ran %d", res, ext.ran-ran)
		}
		if res := onCard(t, s, "demo_unlisted", true, caller); res.IsError || ext.ran != ran+1 {
			t.Fatalf("allowed on the card: %+v, ran %d", res, ext.ran-ran)
		}
	}
	ran := ext.ran
	for _, tc := range []struct {
		call func() proto.ToolResult
		want string
	}{
		// A name nothing offers, a supervisor without extension tools, a work computer.
		{call("box", "standalone-worker", "demo_typo", false), "unknown tool demo_typo"},
		{call("box", root.Agents[0].SessionID, "demo_unlisted", false), "unknown tool demo_unlisted"},
		{call("work-box", "standalone-worker", "demo_unlisted", false), i18n.T(i18n.En, "assistant-privacy.tool_denied")},
	} {
		if res := answerOrNoCard(t, s, tc.call); !res.IsError || res.Content[0].Text != tc.want {
			t.Fatalf("got %+v, want %q", res, tc.want)
		}
	}
	if r := policyReportOf(t, tool(setPolicy(`{"version":1,"roles":{`+asking+`,"worker":{"ask":["tag:extension","demo_typo"],"deny":["tag:write"]}}}`))); !r.Saved {
		t.Fatalf("%+v", r)
	}
	if res := answerOrNoCard(t, s, call("box", "standalone-worker", "demo_unlisted", false)); res.Content[0].Text != "demo_unlisted is disabled by the owner's tool policy" || ext.ran != ran {
		t.Fatalf("a denied unlisted tool: %+v", res)
	}
}

// The owner is asked only about a call the ceilings every assistant call passes let through, whichever way it goes.
func TestToolPolicyAsksOnlyPastTheCeilings(t *testing.T) {
	s, _, tool := policyMain(t)
	res := onCard(t, s, "persona_settings", true, func() proto.ToolResult {
		return tool(setPolicy(`{"version":1,"roles":{"main":{"ask":["task_plan"]},"worker":{"allow":["task_plan"],"ask":["task_plan"]}}}`))
	})
	if res.IsError {
		t.Fatalf("%+v", res)
	}
	putGuard(t, s, DispatchGuard{Enabled: true, Targets: []DispatchGuardTarget{
		{MachineID: "server", SessionID: "conv1", Deny: []string{"task_plan"}},
		{MachineID: "box", SessionID: "standalone-worker", Deny: []string{"task_plan"}},
	}})
	for _, tc := range []struct {
		machine, session string
		assistant        bool
	}{{"server", "conv1", true}, {"box", "standalone-worker", false}} {
		res := answerOrNoCard(t, s, func() proto.ToolResult {
			return s.mcpCall(context.Background(), tc.machine, tc.session, "task_plan", json.RawMessage(`{}`), tc.assistant)
		})
		if !res.IsError || !strings.Contains(res.Content[0].Text, dispatchGuardRefusalText) {
			t.Fatalf("%s: %+v", tc.session, res)
		}
	}
}

// A stored policy that cannot be applied, met at the start, leaves only the floor, and the main conversation repairs
// it on the owner's card. Met later, the last good one stays.
func TestAToolPolicyThatCannotBeAppliedLeavesOnlyTheFloor(t *testing.T) {
	const kept = `{"version":1,"roles":{"worker":{"deny":["a2a_create"]}}}`
	const tamper = `UPDATE extension_bricks SET body = '{"version":1,"roles":{}}'`
	for name, broken := range map[string][]string{
		"changed under its digest": {kept, tamper},
		"a newer build's":          {`{"version":1,"newer_field":true}`},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			database := todoTestDB(t)
			if _, err := database.CommitExtensionBrick(ctx, db.BrickPolicy, "roles", broken[0], 0); err != nil {
				t.Fatal(err)
			}
			for _, change := range broken[1:] {
				if _, err := database.Exec(ctx, change); err != nil {
					t.Fatal(err)
				}
			}
			s, f := newQuietServiceOn(t, database)
			f.mu.Lock()
			f.hello.Locale = "en"
			f.mu.Unlock()
			tool := func(args string) proto.ToolResult {
				return s.mcpCall(context.Background(), "server", "conv1", "persona_settings", json.RawMessage(args), true)
			}
			listed := func(machine, session string, assistant bool) []string {
				return guardNamesOf(s.sessionMCPTools(ctx, machine, session, assistant, false))
			}
			if main, worker := listed("server", "conv1", true), listed("box", "w1", false); !slices.Equal(main, []string{"persona_settings"}) ||
				!slices.Equal(worker, []string{"report_to_supervisor"}) {
				t.Fatalf("at the start: main %v, worker %v", main, worker)
			}
			if res := s.mcpCall(ctx, "box", "w1", "a2a_create", json.RawMessage(`{}`), false); res.Content[0].Text != "a2a_create is disabled by the owner's tool policy" {
				t.Fatalf("%+v", res)
			}
			if out := tool(`{"action":"get","key":"tool_policy"}`).Content[0].Text; !strings.Contains(out, `"error"`) ||
				!strings.Contains(out, `"in_force":{"version":1,"roles":{"assistant":{"deny":["tag:read","tag:write"]}`) {
				t.Fatalf("get does not say what applies: %s", out)
			}
			if res := onCard(t, s, "persona_settings", true, func() proto.ToolResult { return tool(setPolicy(kept)) }); res.IsError {
				t.Fatalf("repair: %+v", res)
			}
			repaired := func(when string) {
				t.Helper()
				if worker := listed("box", "w1", false); slices.Contains(worker, "a2a_create") || !slices.Contains(worker, "a2a_read") {
					t.Fatalf("%s: worker %v", when, worker)
				}
			}
			repaired("after the repair")
			if _, err := database.Exec(ctx, tamper); err != nil {
				t.Fatal(err)
			}
			repaired("tampered again")
			// Setting what is in force saves it again, and needs no card.
			if r := policyReportOf(t, answerOrNoCard(t, s, func() proto.ToolResult { return tool(setPolicy(kept)) })); !r.Saved {
				t.Fatalf("%+v", r)
			}
			if out := tool(`{"action":"get","key":"tool_policy"}`).Content[0].Text; strings.Contains(out, `"error"`) || !strings.Contains(out, `"activation_state":"active"`) {
				t.Fatalf("after saving it again: %s", out)
			}
		})
	}
}
