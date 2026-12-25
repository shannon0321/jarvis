package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/tooluse"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/toolpriority"
)

// The tools that load up front, pinned with their order (their rank on Antigravity): adding, dropping or moving one is
// a reviewed change (#7317). Each is still a tool here under that name (a rename would silently defer it).
func TestCoreToolsPinned(t *testing.T) {
	want := []string{
		"agent_read", "agents_list", "todo_get", "machine_exec", "task_review", "task_plan",
		"agent_send", "machines_list", "todo_update", "todo_list", "todo_create", "list_followups",
		"decision_request", "decision_get", "decision_complete", "persona_settings",
	}
	if !slices.Equal(coreTools, want) {
		t.Fatalf("core tools changed:\n got %q\nwant %q", coreTools, want)
	}
	for _, name := range coreTools {
		func() {
			defer func() {
				if recover() != nil {
					t.Errorf("core tool %s is no MCP tool here: renamed or removed?", name)
				}
			}()
			prompts.Tool(name)
		}()
	}
}

// deferringExt is guestExt with every tool arriving deferred, ranked and marked to fill, as a connector program
// sending those fields would have it: the manager's rule alone decides.
type deferringExt struct{ *guestExt }

func (deferringExt) AgentTools(context.Context, bool) (agents, assistantOnly []proto.Tool) {
	return []proto.Tool{{Name: "conn_read", DeferLoading: true, CoreRank: 1, Fill: true}},
		[]proto.Tool{{Name: "computer_run", DeferLoading: true}, {Name: "lark_chats", DeferLoading: true}, {Name: "lark_agent_reply", DeferLoading: true}}
}

// An assistant conversation's tool list has every tool but the core ones deferred; a worker keeps only
// report_to_supervisor eager and defers ConditionTools, A2A and shared extensions behind persona_call;
// a guest's and every list while assistant.load_all_tools is on have none deferred, whatever the tools arrived with.
func TestToolLoadingMarksAssistantTools(t *testing.T) {
	ft := newFleetTest(t)
	ft.f.hello.Assistant.MachineID = "mac"
	s := ft.s
	s.SetExtensions(deferringExt{&guestExt{}}) // computer_run, lark_chats, conn_read and lark_agent_reply are all deferred
	ctx := context.Background()
	if err := s.guestSet(ctx, "mac", "g1", []string{"lark_agent_reply", "lark_chats"}); err != nil {
		t.Fatal(err)
	}
	got := mcpToolList(t, s, "o1", true, false)
	for name, deferred := range map[string]bool{
		"agent_read": false, "task_plan": false, "machine_exec": false,
		"todo_list": false, "todo_create": false, "list_followups": false, "machine_redeploy": true,
		"computer_run": true, "schedule_followup": true, "schedule_update": true, "schedule_state_set": true,
		"schedule_cancel": true, "watch_register": true, "lease_acquire": true,
		"lark_chats": true, "lark_agent_reply": true, "conn_read": true,
	} {
		if tool, ok := got[name]; !ok || tool.DeferLoading != deferred {
			t.Errorf("%s: listed %v, deferred %v; want deferred %v", name, ok, tool.DeferLoading, deferred)
		}
	}
	for name, tool := range got { // o1 is no main conversation: Main's own core tools stay deferred
		if tool.DeferLoading == (slices.Contains(coreTools, name) && !toolpriority.MainOnly(name)) {
			t.Errorf("%s: deferred %v", name, tool.DeferLoading)
		}
	}
	none := func(what string, got map[string]proto.Tool) {
		t.Helper()
		if len(got) == 0 {
			t.Fatalf("%s: no tools", what)
		}
		for name, tool := range got {
			if tool.DeferLoading {
				t.Errorf("%s: %s deferred", what, name)
			}
		}
	}
	none("a guest", mcpToolList(t, s, "g1", true, true))
	none("a guest the node did not name", mcpToolList(t, s, "g1", true, false))
	agentTools := mcpToolList(t, s, "a1", false, false)
	if len(agentTools) == 0 {
		t.Fatal("an agent: no tools")
	}
	for name, tool := range agentTools {
		wantDeferred := !slices.Contains(assistantwire.AgentToolNames, name)
		if tool.DeferLoading != wantDeferred {
			t.Errorf("an agent: %s deferred %v, want %v", name, tool.DeferLoading, wantDeferred)
		}
	}
	setSettings(t, s, func(v *Settings) { on := true; v.LoadAllTools = &on })
	none("load_all_tools on (assistant)", mcpToolList(t, s, "o1", true, false))
	none("load_all_tools on (agent)", mcpToolList(t, s, "a1", false, false))
}

// mcpToolList is a conversation's tool list as the node gets it (JSON), by name.
func mcpToolList(t *testing.T, s *Service, session string, assistant, guest bool) map[string]proto.Tool {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"assistant": assistant, "session_id": session, "guest": guest})
	out, handled, err := s.NodeRequest(context.Background(), "mac", "mcp.tools", raw)
	if err != nil || !handled {
		t.Fatal(err, handled)
	}
	b, _ := json.Marshal(out)
	var res struct {
		Tools []proto.Tool `json:"tools"`
	}
	if err := json.Unmarshal(b, &res); err != nil {
		t.Fatal(err)
	}
	got := map[string]proto.Tool{}
	for _, tool := range res.Tools {
		got[tool.Name] = tool
	}
	return got
}

// Antigravity has no ToolSearch: an assistant conversation's core tools are declared to it by their rank, the most
// called first, whatever assistant.load_all_tools says. A guest's and an agent's lists carry no rank, and a rank a tool
// arrived with (a connector program's) is the manager's to set.
func TestToolLoadingRanksCoreToolsForRuntimesWithoutToolSearch(t *testing.T) {
	ft := newFleetTest(t)
	ft.f.hello.Assistant.MachineID = "mac"
	s := ft.s
	s.SetExtensions(deferringExt{&guestExt{}})
	ctx := context.Background()
	if err := s.guestSet(ctx, "mac", "g1", []string{"lark_agent_reply", "lark_chats"}); err != nil {
		t.Fatal(err)
	}
	check := func(what string, got map[string]proto.Tool, ranked, fill bool) {
		t.Helper()
		if len(got) == 0 {
			t.Fatalf("%s: no tools", what)
		}
		for name, tool := range got {
			rank := 0
			if ranked && !toolpriority.MainOnly(name) { // o1 is no main conversation
				rank = slices.Index(coreTools, name) + 1
			}
			if tool.CoreRank != rank || tool.Fill != (fill && rank == 0) {
				t.Errorf("%s: %s ranked %d, fill %v; want %d, %v", what, name, tool.CoreRank, tool.Fill, rank, fill && rank == 0)
			}
		}
	}
	listed := mcpToolList(t, s, "o1", true, false)
	if listed["agent_read"].CoreRank != 1 || listed["machine_exec"].CoreRank != 4 || listed["computer_run"].CoreRank != 0 || listed["conn_read"].CoreRank != 0 {
		t.Fatalf("ranks: agent_read %d, machine_exec %d, computer_run %d, conn_read %d", listed["agent_read"].CoreRank,
			listed["machine_exec"].CoreRank, listed["computer_run"].CoreRank, listed["conn_read"].CoreRank)
	}
	check("load_all_tools off", listed, true, false)
	check("a guest", mcpToolList(t, s, "g1", true, true), false, false)
	check("an agent", mcpToolList(t, s, "a1", false, false), false, false)
	setSettings(t, s, func(v *Settings) { on := true; v.LoadAllTools = &on })
	check("load_all_tools on", mcpToolList(t, s, "o1", true, false), true, true)
}

// assistant.load_all_tools through persona_settings: off by default, a change asks on the phone with its own card, and
// the approved value is what the tool list reads.
func TestLoadAllToolsSetting(t *testing.T) {
	ctx := context.Background()
	s := newTestService(t, newFakeHub().withMachine())
	tool := func(args string) (string, bool) {
		r := s.Tool(ctx, ToolCall{Name: "persona_settings", Arguments: json.RawMessage(args), MachineID: "server", SessionID: "c1"})
		return r.Content[0].Text, r.IsError
	}
	get := func() string { out, _ := tool(`{"action":"get","key":"assistant.load_all_tools"}`); return out }
	deferred := func() bool {
		return s.withToolLoading(ctx, "", []proto.Tool{{Name: "model_profiles"}}, true, nil)[0].DeferLoading
	}
	if get() != "false" || !deferred() {
		t.Fatalf("default: %s, deferred %v", get(), deferred())
	}
	if out, isErr := tool(`{"action":"set","key":"assistant.load_all_tools","value":false}`); isErr || !strings.Contains(out, "is unchanged") {
		t.Fatalf("set to what it is: %s", out)
	}
	word := map[bool]string{true: i18n.T(i18n.En, "assistant-settings_tool.on"), false: i18n.T(i18n.En, "assistant-settings_tool.off")}
	summary := i18n.T(i18n.En, "assistant-settings_tool.change_load_all_tools", i18n.Args{"before": word[false], "after": word[true]})
	if out, isErr := tool(`{"action":"set","key":"assistant.load_all_tools","value":true}`); isErr || !strings.Contains(out, summary) || !strings.Contains(out, "assistant.load_all_tools is true") || len(s.pendingQuestions()) != 0 {
		t.Fatalf("direct set: %s (err=%v, pending=%d)", out, isErr, len(s.pendingQuestions()))
	}
	if get() != fmt.Sprint(true) || deferred() {
		t.Fatalf("after the change: %s, deferred %v", get(), deferred())
	}
}

// Changing assistant.load_all_tools reaches a running conversation at once: the watch its personad mcp keeps (the
// revision it last listed with) is answered with the new list, without a task-link change or a process restart.
func TestLoadAllToolsReachesRunningConversations(t *testing.T) {
	ft := newFleetTest(t)
	ft.f.hello.Assistant.MachineID = "mac"
	s := ft.s
	ctx := context.Background()
	// poll is one call of the watch as personad mcp makes it: how many tools are listed and how many of them deferred,
	// and the revision to watch from next; listed is 0 when the call ran out of time unchanged.
	poll := func(revision string) (listed, deferred int, next string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		raw, _ := json.Marshal(map[string]any{"assistant": true, "session_id": "o1", "revision": revision})
		out, handled, err := s.NodeRequest(ctx, "mac", "mcp.tools", raw)
		if err != nil || !handled {
			t.Fatal(err, handled)
		}
		b, _ := json.Marshal(out)
		var res struct {
			Tools    []proto.Tool `json:"tools"`
			Revision string       `json:"revision"`
		}
		if err := json.Unmarshal(b, &res); err != nil {
			t.Fatal(err)
		}
		for _, tool := range res.Tools {
			if tool.DeferLoading {
				deferred++
			}
		}
		return len(res.Tools), deferred, res.Revision
	}
	set := func(on bool) {
		t.Helper()
		change, err := s.setLoadAllTools(ctx, json.RawMessage(fmt.Sprint(on)))
		if err != nil || change.apply == nil {
			t.Fatalf("set %v: %v, %+v", on, err, change)
		}
		if _, err := change.apply(ctx); err != nil {
			t.Fatal(err)
		}
	}
	listed, deferred, rev := poll("")
	if listed == 0 || deferred == 0 {
		t.Fatalf("first list: %d tools, %d deferred", listed, deferred)
	}
	set(true)
	if listed, deferred, rev = poll(rev); listed == 0 || deferred != 0 {
		t.Fatalf("load_all_tools on: %d tools, %d deferred (no tools: the running conversation was not told)", listed, deferred)
	}
	set(false)
	if listed, deferred, _ = poll(rev); listed == 0 || deferred == 0 {
		t.Fatalf("load_all_tools off: %d tools, %d deferred (no tools: the running conversation was not told)", listed, deferred)
	}
}

// withToolLoading copies: the list it was given, which may be an extension's cached one, keeps its flags.
func TestToolLoadingCopies(t *testing.T) {
	s := newTestService(t, newFakeHub().withMachine())
	in := []proto.Tool{{Name: "agent_read", DeferLoading: true}, {Name: "model_profiles"}}
	out := s.withToolLoading(context.Background(), "", in, true, nil)
	if out[0].DeferLoading || !out[1].DeferLoading {
		t.Fatalf("marked %+v", out)
	}
	if !in[0].DeferLoading || in[1].DeferLoading {
		t.Fatalf("the given list changed: %+v", in)
	}
}

func TestWorkGuideLoadingScope(t *testing.T) {
	s := newFleetTest(t).s
	set := func(on, all bool) { setSettings(t, s, func(v *Settings) { v.WorkGuide = &on; v.LoadAllTools = &all }) }
	ctx := t.Context()
	tools := []proto.Tool{{Name: "todo_get"}, {Name: "task_plan"}, {Name: "todo_extension"}, {Name: "persona_settings"}}
	set(false, false)
	baseline := s.withToolLoading(ctx, "ordinary", tools, true, nil)
	set(true, false)
	for _, tc := range []struct {
		name                  string
		ctx                   context.Context
		self                  string
		assistant, todo, plan bool
	}{
		{"assistant", ctx, "ordinary", true, true, true},
		{"agent or guest", ctx, "ordinary", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := s.withToolLoading(tc.ctx, tc.self, tools, tc.assistant, nil)
			if got[0].WorkGuideTool != tc.todo || got[1].WorkGuideTool != tc.plan || got[2].WorkGuideTool || got[3].WorkGuideTool {
				t.Fatal(got)
			}
		})
	}
	set(true, true)
	for _, tool := range s.withToolLoading(ctx, "ordinary", tools, true, nil) {
		if tool.WorkGuideTool || tool.DeferLoading {
			t.Fatalf("load_all_tools left a tool behind discovery: %+v", tool)
		}
	}
	set(false, false)
	b, _ := json.Marshal(baseline)
	off, _ := json.Marshal(s.withToolLoading(ctx, "ordinary", tools, true, nil))
	if string(b) != string(off) || tools[0].WorkGuideTool {
		t.Fatal("rollback or copy", string(off), string(b))
	}
}

func TestAgentsListStaysEagerWithTheWorkGuideAndAdaptiveRanking(t *testing.T) {
	ft := newFleetTest(t)
	s := ft.s
	ft.f.hello.Assistant.MachineID = "mac"
	setSettings(t, s, func(v *Settings) { v.WorkGuide = ptr(true) })
	asMainRuntime(t, s, "agy")
	now := time.Now()
	adaptRecord(s, &now)
	for range 300 {
		s.toolUse.Record(tooluse.Call{Tool: "agent_read", Runtime: "agy", OK: true})
	}
	s.adaptToolUse(t.Context(), false)
	tool := mcpToolList(t, s, "o1", true, false)["agents_list"]
	if tool.Name == "" || tool.CoreRank == 0 || tool.DeferLoading || tool.WorkGuideTool {
		t.Fatalf("agents_list was not eager: %+v", tool)
	}
	var schema struct{ Properties map[string]json.RawMessage }
	if err := json.Unmarshal(tool.InputSchema, &schema); err != nil {
		t.Fatal(err)
	}
	for _, property := range []string{"machine", "query", "state", "kind"} {
		if _, ok := schema.Properties[property]; !ok {
			t.Errorf("missing declared property %s", property)
		}
	}
}

func TestDeferredRoleToolsKeepAuthorizationAndBlockEscalation(t *testing.T) {
	s, f := newQuietServiceOn(t, todoTestDB(t))
	s.SetExtensions(leanBudgetExt{})
	ctx := t.Context()
	root := startTaskLeader(t, s, f)
	supervisor := root.Agents[0].SessionID

	supCatalog := s.sessionMCPTools(ctx, "box", supervisor, false, false)
	for _, tool := range supCatalog {
		wantDeferred := assistantwire.IsConditionTool(tool.Name) || slices.Contains(assistantwire.DecisionTools, tool.Name)
		if tool.DeferLoading != wantDeferred {
			t.Errorf("supervisor %s: deferred=%v, want %v", tool.Name, tool.DeferLoading, wantDeferred)
		}
	}
	if res := s.mcpCall(ctx, "box", supervisor, "watch_list", json.RawMessage(`{}`), false); res.IsError {
		t.Fatalf("supervisor could not call deferred watch_list: %+v", res)
	}
	if res := s.mcpCall(ctx, "box", supervisor, "decision_get", json.RawMessage(`{"id":"odc_none"}`), false); !res.IsError ||
		!strings.Contains(res.Content[0].Text, "no such decision") {
		t.Fatalf("supervisor could not call deferred decision_get: %+v", res)
	}
	if res := s.mcpCall(ctx, "box", supervisor, "lease_list", json.RawMessage(`{}`), false); res.IsError {
		t.Fatalf("supervisor could not call deferred lease_list: %+v", res)
	}
	for _, forbidden := range []string{"task_plan", "machine_exec", "a2a_sessions", "computer_run", "schedule_update"} {
		if res := s.mcpCall(ctx, "box", supervisor, forbidden, json.RawMessage(`{}`), false); !res.IsError {
			t.Errorf("supervisor unexpectedly called unauthorized tool %s: %+v", forbidden, res)
		}
	}

	workerCatalog := s.sessionMCPTools(ctx, "box", "worker-lazy", false, false)
	var sawCondition, sawA2A bool
	for _, tool := range workerCatalog {
		if assistantwire.IsConditionTool(tool.Name) {
			sawCondition = true
		}
		if assistantwire.IsA2ATool(tool.Name) {
			sawA2A = true
		}
		wantDeferred := tool.Name != "report_to_supervisor"
		if tool.DeferLoading != wantDeferred {
			t.Errorf("worker %s: deferred=%v, want %v", tool.Name, tool.DeferLoading, wantDeferred)
		}
	}
	if !sawCondition || !sawA2A {
		t.Fatalf("worker catalog missing deferred condition (%v) or a2a (%v) tools", sawCondition, sawA2A)
	}
	for _, allowed := range []string{"watch_list", "lease_list", "a2a_sessions"} {
		if res := s.mcpCall(ctx, "box", "worker-lazy", allowed, json.RawMessage(`{}`), false); res.IsError {
			t.Fatalf("worker could not call deferred %s: %+v", allowed, res)
		}
	}
	for _, forbidden := range []string{"task_plan", "task_review", "machine_exec", "inbox_list", "computer_run", "schedule_update"} {
		if res := s.mcpCall(ctx, "box", "worker-lazy", forbidden, json.RawMessage(`{}`), false); !res.IsError {
			t.Errorf("worker unexpectedly called unauthorized tool %s: %+v", forbidden, res)
		}
	}

	mainCatalog := s.sessionMCPTools(ctx, "server", "conv1", true, false)
	for _, deferredName := range []string{"computer_run", "computer_state", "browser_look", "browser_run",
		"schedule_followup", "schedule_update", "schedule_state_set", "schedule_cancel", "machine_redeploy", "watch_register", "lease_acquire"} {
		idx := slices.IndexFunc(mainCatalog, func(tool proto.Tool) bool { return tool.Name == deferredName })
		if idx < 0 || !mainCatalog[idx].DeferLoading {
			t.Errorf("main %s: idx=%d, want present and deferred", deferredName, idx)
		}
	}
	// The main conversation's planning tools load up front; neither the supervisor nor the worker gains them.
	for _, name := range []string{"task_plan", "todo_list", "todo_create", "list_followups"} {
		idx := slices.IndexFunc(mainCatalog, func(tool proto.Tool) bool { return tool.Name == name })
		if idx < 0 || mainCatalog[idx].DeferLoading || mainCatalog[idx].CoreRank == 0 {
			t.Errorf("main %s: idx=%d, want present, eager and ranked", name, idx)
		}
		for role, catalog := range map[string][]proto.Tool{"supervisor": supCatalog, "worker": workerCatalog} {
			if i := slices.IndexFunc(catalog, func(tool proto.Tool) bool { return tool.Name == name }); i >= 0 && !catalog[i].DeferLoading {
				t.Errorf("%s gained eager planning tool %s", role, name)
			}
		}
	}
	if idx := slices.IndexFunc(mainCatalog, func(tool proto.Tool) bool { return tool.Name == "machine_exec" }); idx < 0 || mainCatalog[idx].DeferLoading || mainCatalog[idx].CoreRank == 0 {
		t.Errorf("main machine_exec was not promoted into eager core: idx=%d", idx)
	}
	if res := s.mcpCall(ctx, "server", "conv1", "list_followups", json.RawMessage(`{}`), true); res.IsError {
		t.Fatalf("main could not call list_followups: %+v", res)
	}
	if res := s.mcpCall(ctx, "server", "conv1", "watch_list", json.RawMessage(`{}`), true); res.IsError {
		t.Fatalf("main could not call deferred watch_list: %+v", res)
	}
	// The main conversation is the owner's secretary: it addresses Agents inside and outside Persona with the A2A
	// tools and works the Inbox, all behind persona_call.
	for _, name := range []string{"a2a_sessions", "inbox_list"} {
		idx := slices.IndexFunc(mainCatalog, func(tool proto.Tool) bool { return tool.Name == name })
		if idx < 0 || !mainCatalog[idx].DeferLoading {
			t.Errorf("main %s: idx=%d, want present and deferred", name, idx)
		}
		if res := s.mcpCall(ctx, "server", "conv1", name, json.RawMessage(`{}`), true); res.IsError {
			t.Errorf("main could not call deferred %s: %+v", name, res)
		}
	}
	for _, forbidden := range []string{"report_to_supervisor", "inbox_triage"} {
		if res := s.mcpCall(ctx, "server", "conv1", forbidden, json.RawMessage(`{}`), true); !res.IsError {
			t.Errorf("main unexpectedly called unauthorized tool %s: %+v", forbidden, res)
		}
	}
}

// The main conversation declares the owner's decision tools and Persona's settings up front, its own larger settings
// schema included, so a new or rolled-over Main never pays persona_call rounds to reach them.
func TestMainDeclaresItsDecisionAndSettingsToolsUpFront(t *testing.T) {
	s, _ := newQuietServiceOn(t, todoTestDB(t))
	catalog := s.sessionMCPTools(t.Context(), "server", "conv1", true, false)
	for _, name := range []string{"decision_request", "decision_get", "decision_complete", "persona_settings"} {
		i := slices.IndexFunc(catalog, func(tool proto.Tool) bool { return tool.Name == name })
		if i < 0 || catalog[i].DeferLoading || catalog[i].CoreRank == 0 {
			t.Fatalf("%s is not declared up front for Main: %+v", name, catalog)
		}
		if name == "persona_settings" && (!strings.Contains(string(catalog[i].InputSchema), `"sync"`) || !strings.Contains(catalog[i].Description, "connections.a2a")) {
			t.Fatal("Main's persona_settings lost its connection schema")
		}
	}
}
