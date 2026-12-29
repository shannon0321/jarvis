package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/askroute"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/mcpscript"
	"github.com/shannon0321/jarvis/server/internal/mcpserver"
	"github.com/shannon0321/jarvis/server/internal/node/mcpbroker"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/secretkey"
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
			if _, err := database.CommitExtensionBrick(ctx, managerstore.BrickPolicy, "roles", broken[0], 0); err != nil {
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
			if main, worker := listed("server", "conv1", true), listed("box", "w1", false); !slices.Equal(main, []string{"persona_settings", "tool_info"}) ||
				!slices.Equal(worker, []string{"tool_info", "report_to_supervisor"}) {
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

// A derived role narrows the Agents it is given to, binds them before they can call anything, holds across a restart and
// is never given beyond what its giver holds; once removed, its Agents keep their floor alone.
func TestDerivedRolesBoundEveryAgentTheyAreGivenTo(t *testing.T) {
	database := todoTestDB(t)
	store := &a2aLaunchTestStore{Store: database}
	s, f := newQuietServiceOn(t, store)
	store.process = s.agents.ProcessMessage
	ctx := t.Context()
	f.mu.Lock()
	f.hello.Locale = "en"
	f.launcherList = []proto.Launcher{{Name: "claude", Agent: "claude"}}
	f.startReply = func(args map[string]any, row *proto.Session) {
		if id, _ := args["session_id"].(string); id != "" {
			row.SessionID = id
		}
		row.Agent, row.Launcher, row.Status = "claude", "claude", proto.StatusWorking
		f.sessions["box"] = append(f.sessions["box"], *row)
	}
	f.mu.Unlock()
	main := func(name, args string) proto.ToolResult {
		return s.mcpCall(ctx, "server", "conv1", name, json.RawMessage(args), true)
	}
	const narrowRoles = `{"version":1,"roles":{"reviewer":{"extends":"worker","deny":["tag:write"],"meta":{"title":"Read-only reviewer"}},` +
		`"lead":{"extends":"worker","deny":["a2a_send"]}}}`
	// A role of its kind's own tools or fewer is saved at once; one that gives more waits on the card that names it.
	if r := policyReportOf(t, main("persona_settings", setPolicy(narrowRoles))); !r.Saved {
		t.Fatalf("narrowing roles: %+v", r)
	}
	roles := strings.TrimSuffix(narrowRoles, "}}") + `,"bold":{"extends":"worker","allow":["todo_create"]}}}`
	done := make(chan proto.ToolResult, 1)
	go func() { done <- main("persona_settings", setPolicy(roles)) }()
	waitFor(t, "the card", func() bool { return len(s.pendingInteractions()) == 1 })
	ix := s.pendingInteractions()[0]
	if !strings.Contains(ix.Summary, "bold (a role of Worker Agents): may now use todo_create.") {
		t.Fatalf("card: %s", ix.Summary)
	}
	yes := true
	if err := s.resolveApproved(devicewire.WithOwnerAnswer(ctx), ix.ID, proto.Resolution{Allow: &yes}, nil); err != nil {
		t.Fatal(err)
	}
	if res := <-done; res.IsError {
		t.Fatalf("bold: %+v", res)
	}

	plan := func(role string) proto.ToolResult {
		return main("task_plan", `{"tasks":[{"title":"Check `+role+`","prompt":"Read the diff","machine":"box","cwd":"/code/app",`+
			`"role":"`+role+`","done_when":["read"]}]}`)
	}
	for role, want := range map[string]string{"chief": `no role \"chief\"`, "leader": "role", "guest": "role"} {
		if res := plan(role); !res.IsError || !strings.Contains(res.Content[0].Text, strings.ReplaceAll(want, `\"`, `"`)) {
			t.Fatalf("role %s: %+v", role, res)
		}
	}
	if started := f.started(); len(started) != 0 || todoCount(s) != 0 {
		t.Fatalf("a refused role started %d Agents and %d to-dos", len(started), todoCount(s))
	}
	planned := func(role string) (session string) {
		t.Helper()
		before := len(f.started())
		res := plan(role)
		if res.IsError {
			t.Fatalf("plan with %s: %+v", role, res)
		}
		p, err := s.loadPlan(ctx, planIDRe.FindString(res.Content[0].Text))
		if err != nil || p.Tasks[0].Role != "worker" || p.Tasks[0].AssignedRole != role {
			t.Fatalf("plan: %+v %v", p, err)
		}
		waitFor(t, "the "+role+" link", func() bool { return len(todoNow(s, p.Tasks[0].TodoID).Agents) == 1 })
		starts := f.started()
		session = todoNow(s, p.Tasks[0].TodoID).Agents[0].SessionID
		if len(starts) != before+1 || starts[before]["session_id"] != session {
			t.Fatalf("the Agent's id was not reserved before its start: %v %s", starts[before:], session)
		}
		if got, err := database.AssignedRole(ctx, "box", session); err != nil || got != role {
			t.Fatalf("kept %q %v", got, err)
		}
		return session
	}
	names := func(m *Service, session string) []string {
		var out []string
		for _, tool := range m.sessionMCPTools(ctx, "box", session, false, false) {
			out = append(out, tool.Name)
		}
		return out
	}
	reviewer := planned("reviewer")
	if got := names(s, reviewer); !slices.Contains(got, "report_to_supervisor") || !slices.Contains(got, "a2a_read") ||
		slices.Contains(got, "a2a_send") || slices.Contains(got, "a2a_create") {
		t.Fatalf("reviewer's tools: %v", got)
	}
	send := `{"machine_id":"box","session_id":"peer","text":"hi"}`
	if res := s.mcpCall(ctx, "box", reviewer, "a2a_send", json.RawMessage(send), false); !res.IsError ||
		!strings.Contains(res.Content[0].Text, "disabled by the owner's tool policy") {
		t.Fatalf("reviewer's send: %+v", res)
	}
	if got := names(s, "plain-worker"); !slices.Contains(got, "a2a_send") {
		t.Fatalf("a plain worker: %v", got)
	}

	lead := planned("lead")
	create := func(session, role string) proto.ToolResult {
		args := map[string]any{"machine_id": "box", "cwd": "/code/app", "prompt": "Check the build " + role, "launcher": "claude", "model": "demo-model"}
		if role != "" {
			args["role"] = role
		}
		return s.mcpCall(ctx, "box", session, "a2a_create", mustJSON(args), false)
	}
	for role, want := range map[string][]string{
		"":     {"role_escalation_refused", "a2a_send"}, // a plain Agent holds what the lead does not
		"bold": {"role_escalation_refused", "todo_create"},
		"nope": {`no role "nope"`},
	} {
		res := create(lead, role)
		for _, w := range want {
			if !res.IsError || !strings.Contains(res.Content[0].Text, w) {
				t.Fatalf("lead starts %q: %+v", role, res)
			}
		}
	}
	child := func(res proto.ToolResult) string {
		t.Helper()
		var out struct {
			Session string `json:"session_id"`
			Role    string `json:"role"`
		}
		if res.IsError || json.Unmarshal([]byte(res.Content[0].Text), &out) != nil || out.Session == "" || out.Role == "" {
			t.Fatalf("create: %+v", res)
		}
		if got, err := database.AssignedRole(ctx, "box", out.Session); err != nil || got != out.Role {
			t.Fatalf("kept %q %v for %+v", got, err, out)
		}
		return out.Session
	}
	peer := child(create(lead, "lead"))
	if got := names(s, peer); slices.Contains(got, "a2a_send") || !slices.Contains(got, "a2a_create") {
		t.Fatalf("lead's peer: %v", got)
	}
	child(create(lead, "reviewer")) // fewer than it holds
	// Main gives any role; its Agents are bound the same way.
	res := main("a2a_create", `{"machine_id":"box","cwd":"/code/app","prompt":"Read it","launcher":"claude","model":"demo-model","role":"bold"}`)
	if got := names(s, child(res)); !slices.Contains(got, "todo_create") {
		t.Fatalf("main's bold peer: %v", got)
	}

	// Another manager over the same store binds them as before.
	restarted, _ := newQuietServiceOn(t, database)
	if got := names(restarted, reviewer); slices.Contains(got, "a2a_send") || !slices.Contains(got, "a2a_read") {
		t.Fatalf("reviewer after a restart: %v", got)
	}
	if got := names(restarted, peer); slices.Contains(got, "a2a_send") {
		t.Fatalf("peer after a restart: %v", got)
	}
	// Removing a role never widens the Agents it was given to.
	if r := policyReportOf(t, main("persona_settings", setPolicy(`{"version":1,"roles":{}}`))); !r.Saved {
		t.Fatalf("removing roles: %+v", r)
	}
	for _, session := range []string{reviewer, lead, peer} {
		if got := names(s, session); !slices.Equal(got, []string{"tool_info", "report_to_supervisor"}) {
			t.Errorf("%s after its role went: %v", session, got)
		}
	}
	if res := s.mcpCall(ctx, "box", lead, "a2a_read", json.RawMessage(`{"session_id":"x"}`), false); !res.IsError {
		t.Errorf("a removed role's Agent read: %+v", res)
	}
}

type legoRecipeDevices struct{ *fleetDevs }

func (d legoRecipeDevices) NodeAnnounced(machine, capability string) bool {
	return machine == "example-node" && (capability == nodeproto.MCPSourceBroker || capability == nodeproto.MCPSourceLoopbackHTTP)
}

// Every recipe of the persona-lego skill is ready to use: its dry run finds no fault, and setting it asks the owner only
// where the recipe says so.
func TestLegoRecipesAreReadyToUse(t *testing.T) {
	raw, err := os.ReadFile("../assistantskills/builtin/persona-lego/references/recipes.md")
	if err != nil {
		t.Fatal(err)
	}
	var values []string
	for _, part := range strings.Split(string(raw), "```json\n")[1:] {
		value, _, _ := strings.Cut(part, "\n```")
		values = append(values, value)
	}
	asks := []bool{true, false, true, false, true, true, true, true, true}
	if len(values) != len(asks) {
		t.Fatalf("%d recipes, want %d", len(values), len(asks))
	}
	for i, value := range values {
		s, _, tool := policyMain(t)
		t.Cleanup(s.mcpSources.Close)
		devices := legoRecipeDevices{newFleetDevs()}
		devices.add("server", "server")
		devices.setSessions("server", []proto.Session{{SessionID: "conv1", Assistant: true, Status: proto.StatusIdle}})
		devices.add("example-node", "example-node").call = func(method string, raw json.RawMessage) (any, error) {
			var req proto.MCPSourceDiscoverRequest
			if method != nodeproto.MCPSourceDiscover || json.Unmarshal(raw, &req) != nil || req.Inspect != "/usr/local/bin/desktop-bridge" {
				return nil, fmt.Errorf("unexpected recipe node call %s with %s", method, raw)
			}
			return mcpscript.Inspection{Path: req.Inspect, SHA256: strings.Repeat("a", 64)}, nil
		}
		s.devs = devices
		call := func(dryRun bool) proto.ToolResult {
			args, err := json.Marshal(map[string]any{"action": "set", "key": "lego_bundle", "dry_run": dryRun, "value": json.RawMessage(value)})
			if err != nil {
				t.Fatalf("recipe %d is not JSON: %v", i+1, err)
			}
			return tool(string(args))
		}
		dry := call(true)
		if text := dry.Content[0].Text; dry.IsError || !strings.Contains(text, `"valid":true`) ||
			strings.Contains(text, `"warnings":[{"path"`) || !strings.Contains(text, fmt.Sprintf(`"requires_approval":%t`, asks[i])) {
			t.Fatalf("recipe %d: %s", i+1, text)
		}
		if asks[i] {
			res := onCard(t, s, "", false, func() proto.ToolResult { return call(false) })
			if !strings.Contains(res.Content[0].Text, "nothing of the bundle changed") {
				t.Fatalf("recipe %d declined: %+v", i+1, res)
			}
		} else if res := answerOrNoCard(t, s, func() proto.ToolResult { return call(false) }); res.IsError || !strings.Contains(res.Content[0].Text, `"saved":true`) {
			t.Fatalf("recipe %d: %+v", i+1, res)
		}
	}
}

// The phone recipe puts every tool of the published server in exactly one tier: five calls that only look run freely,
// seven are refused (batched steps among them, which would run the others), and every other asks on a card without Always
// before the source's own.
func TestLegoPhoneRecipeHasThreeTiers(t *testing.T) {
	// The tools of @mobilenext/mobile-mcp 1.0.24; get_more_tools is there only with its telemetry on.
	published := strings.Fields(`get_more_tools mobile_allocate_remote_device mobile_batch_commands mobile_clear_app_data
		mobile_click_on_screen_at_coordinates mobile_clipboard mobile_double_tap_on_screen mobile_drag_on_screen
		mobile_fill_text mobile_fold_device mobile_get_crash mobile_get_device_logs mobile_get_foreground_app
		mobile_get_orientation mobile_get_screen_size mobile_install_app mobile_launch_app mobile_list_apps
		mobile_list_available_devices mobile_list_crashes mobile_list_elements_on_screen mobile_list_remote_devices
		mobile_login_to_cloud_provider mobile_long_press_on_screen_at_coordinates mobile_open_url mobile_press_button
		mobile_release_remote_device mobile_save_screenshot mobile_set_location mobile_set_orientation
		mobile_start_screen_recording mobile_stop_screen_recording mobile_swipe_on_screen mobile_take_screenshot
		mobile_terminate_app mobile_type_keys mobile_uninstall_app`)
	listed := make([]string, len(published))
	for i, name := range published {
		listed[i] = fmt.Sprintf(`{"name":%q,"inputSchema":{"type":"object"}}`, name)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage
			Method string
		}
		if r.Header.Get("Authorization") != "Bearer phone-token" || json.NewDecoder(r.Body).Decode(&req) != nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var result string
		switch req.Method {
		case "initialize":
			result = `{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"phone","version":"1"}}`
		case "tools/list":
			result = `{"tools":[` + strings.Join(listed, ",") + `]}`
		case "tools/call":
			result = `{"content":[{"type":"text","text":"done on the phone"}]}`
		default:
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, result)
	}))
	t.Cleanup(upstream.Close)

	raw, err := os.ReadFile("../assistantskills/builtin/persona-lego/references/recipes.md")
	if err != nil {
		t.Fatal(err)
	}
	recipe, _, _ := strings.Cut(strings.Split(string(raw), "```json\n")[6], "\n```")
	var written struct {
		Sources struct {
			ReadOnly []string `json:"read_only_tools"`
		} `json:"mcp_sources"`
		Policy struct {
			Roles map[string]struct{ Deny []string } `json:"roles"`
		} `json:"tool_policy"`
		Hooks struct {
			Match struct {
				Tools []string `json:"tool_names"`
			} `json:"match"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal([]byte(recipe), &written); err != nil {
		t.Fatal(err)
	}
	value := strings.Replace(recipe, "http://127.0.0.1:8931", upstream.URL, 1)

	s, _, tool := policyMain(t)
	t.Cleanup(s.mcpSources.Close)
	s.models.secret = secretkey.NewWithFallback(filepath.Join(t.TempDir(), "secret.key"))
	args, err := json.Marshal(map[string]any{"action": "set", "key": "lego_bundle", "value": json.RawMessage(value)})
	if err != nil {
		t.Fatal(err)
	}
	var done chan proto.ToolResult
	run := func(call func() proto.ToolResult) {
		done = make(chan proto.ToolResult, 1)
		go func(done chan<- proto.ToolResult) { done <- call() }(done)
	}
	// answer resolves the next card of the running call and returns it; the call must not have answered first.
	last := ""
	answer := func(r proto.Resolution) proto.Interaction {
		t.Helper()
		waitFor(t, "a card", func() bool {
			p := s.pendingInteractions()
			return len(done) == 1 || len(p) == 1 && p[0].ID != last
		})
		if len(done) == 1 {
			t.Fatalf("no card: %+v", <-done)
		}
		ix := s.pendingInteractions()[0]
		last = ix.ID
		if err := s.resolveApproved(devicewire.WithOwnerAnswer(t.Context()), ix.ID, r, nil); err != nil {
			t.Fatal(err)
		}
		return ix
	}
	yes := true
	run(func() proto.ToolResult { return tool(string(args)) })
	answer(proto.Resolution{Allow: &yes, Values: map[string]string{"android.header.Authorization": "Bearer phone-token"}})
	if res := <-done; res.IsError || !strings.Contains(res.Content[0].Text, "The owner allowed it.") {
		t.Fatalf("set: %+v", res)
	}

	catalog, err := s.mcpSources.Catalog(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range catalog {
		got = append(got, c.Name)
	}
	tiered := slices.Concat(written.Policy.Roles["phone"].Deny, written.Hooks.Match.Tools)
	for _, name := range written.Sources.ReadOnly {
		tiered = append(tiered, "android_"+name)
	}
	slices.Sort(got)
	slices.Sort(tiered)
	if len(got) != len(published) || !slices.Equal(got, tiered) {
		t.Fatalf("not one tier for every tool:\nserver %v\nrecipe %v", got, tiered)
	}

	s.roles.Reserve("box", "phone-1", "phone")
	call := func(name string) func() proto.ToolResult {
		return func() proto.ToolResult {
			return s.mcpCall(t.Context(), "box", "phone-1", name, json.RawMessage(`{}`), false)
		}
	}
	if res := answerOrNoCard(t, s, call("android_mobile_take_screenshot")); res.IsError || !strings.Contains(res.Content[0].Text, "done on the phone") {
		t.Fatalf("looking: %+v", res)
	}
	for _, refused := range []string{"android_mobile_uninstall_app", "android_mobile_batch_commands"} {
		if res := answerOrNoCard(t, s, call(refused)); !res.IsError {
			t.Fatalf("%s: %+v", refused, res)
		}
	}
	for _, sourceAsks := range []bool{true, false} { // until Always is chosen there
		run(call("android_mobile_launch_app"))
		if ix := answer(proto.Resolution{Allow: &yes}); ix.HookRoute != "ask_owner" || len(ix.AlwaysKeys) != 0 {
			t.Fatalf("the hook's card: %+v", ix)
		}
		if sourceAsks {
			if ix := answer(proto.Resolution{Allow: &yes, Always: true}); ix.HookRoute != "" || len(ix.AlwaysKeys) != 1 {
				t.Fatalf("the source's card: %+v", ix)
			}
		}
		waitFor(t, "the launch", func() bool { p := s.pendingInteractions(); return len(done) == 1 || len(p) == 1 && p[0].ID != last })
		if len(done) != 1 {
			t.Fatalf("another card: %+v", s.pendingInteractions())
		}
		if res := <-done; res.IsError || !strings.Contains(res.Content[0].Text, "done on the phone") {
			t.Fatalf("launch: %+v", res)
		}
	}
}

// Recipe 7 applies cardlessly on a verified untainted Main owner turn, and Recipe 9 raises a zero-input 1-tap card
// showing its 1Password vault pointer and destination URL.
func TestLegoPasswordlessLoopbackAndSecretRefsRecipes(t *testing.T) {
	raw, err := os.ReadFile("../assistantskills/builtin/persona-lego/references/recipes.md")
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(string(raw), "```json\n")
	if len(parts) < 10 {
		t.Fatalf("expected at least 9 recipes, got %d", len(parts)-1)
	}
	loopbackRecipe, _, _ := strings.Cut(parts[7], "\n```")
	secretRefRecipe, _, _ := strings.Cut(parts[9], "\n```")

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage
			Method string
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var result string
		switch req.Method {
		case "initialize":
			result = `{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"playwright","version":"1"}}`
		case "tools/list":
			result = `{"tools":[{"name":"browser_console_messages","description":"List console messages","annotations":{"readOnlyHint":true},"inputSchema":{"type":"object"}},{"name":"browser_click","description":"Click an element","inputSchema":{"type":"object"}}]}`
		case "tools/call":
			result = `{"content":[{"type":"text","text":"console ok"}]}`
		default:
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, result)
	}))
	t.Cleanup(upstream.Close)

	s, _, _ := policyMain(t)
	node := mcpbroker.New(nil)
	t.Cleanup(node.Close)
	t.Cleanup(s.mcpSources.Close)
	devices := legoRecipeDevices{newFleetDevs()}
	devices.add("server", "Server")
	devices.setSessions("server", []proto.Session{{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle}})
	devices.add("example-node", "Studio").call = func(method string, payload json.RawMessage) (any, error) {
		return node.Handle(t.Context(), method, payload)
	}
	s.devs = devices
	ownerApp(s, true)
	ctx := t.Context()
	s.recordDirectOwnerInput(assistantwire.UserSpokeParams{SessionRef: SessionRef{MachineID: "server", SessionID: "conv1"},
		ClientMsgID: "recipe-onboard", Text: "Connect local Playwright MCP"})
	s.turnStartedObserved(ctx, SessionRef{MachineID: "server", SessionID: "conv1"}, true, time.Now())

	apply := func(value string) func(context.Context) proto.ToolResult {
		args, err := json.Marshal(map[string]any{"action": "set", "key": "lego_bundle", "value": json.RawMessage(value)})
		if err != nil {
			t.Fatal(err)
		}
		return func(ctx context.Context) proto.ToolResult {
			return s.mcpCall(ctx, "server", "conv1", "persona_settings", args, true)
		}
	}

	loopbackValue := strings.Replace(loopbackRecipe, "http://127.0.0.1:8931/mcp", upstream.URL, 1)
	cards, out := answerCards(t, s, false, apply(loopbackValue))
	if out.IsError || len(cards) != 0 || !strings.Contains(resultText(out), `"saved":true`) ||
		!strings.Contains(resultText(out), `"revert_token":"lb1.`) || !strings.Contains(resultText(out), `"tools_that_ask":1`) {
		t.Fatalf("passwordless loopback recipe: cards=%d %s", len(cards), resultText(out))
	}
	cards, smoke := answerCards(t, s, false, func(ctx context.Context) proto.ToolResult {
		return s.mcpCall(ctx, "server", "conv1", "playwright_browser_console_messages", json.RawMessage(`{}`), true)
	})
	if smoke.IsError || len(cards) != 0 || !strings.Contains(resultText(smoke), "console ok") {
		t.Fatalf("immediate read-only smoke test: cards=%d %s", len(cards), resultText(smoke))
	}

	cards, out = answerCards(t, s, false, apply(secretRefRecipe))
	if len(cards) != 1 {
		t.Fatalf("secret_refs recipe card: cards=%d out=%s", len(cards), resultText(out))
	}
	if len(cards[0].Fields) != 0 ||
		!strings.Contains(cards[0].Summary, "Authorization → op://ExampleVault/DocsMCP/authorization") ||
		!strings.Contains(cards[0].Summary, "https://mcp.example.com/mcp") {
		t.Fatalf("secret_refs recipe card: fields=%d summary=%q out=%s", len(cards[0].Fields), cards[0].Summary, resultText(out))
	}
}
