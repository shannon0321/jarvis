package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/sessioncap"
	"github.com/shannon0321/jarvis/server/internal/assistant/toolreg"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/toolpriority"
)

// The kinds of conversation and the role each has.
var disclosureKinds = []struct {
	role      sessioncap.Role
	kind      sessioncap.Kind
	assistant bool
}{
	{sessioncap.Main, sessioncap.KindMain, true},
	{sessioncap.Assistant, sessioncap.KindAssistant, true},
	{sessioncap.Assistant, sessioncap.KindScheduled, true},
	{sessioncap.Supervisor, sessioncap.KindSupervisor, false},
	{sessioncap.Worker, sessioncap.KindWorker, false},
}

// managerList is a conversation's tool list as the Manager sends it: its role's tools with knowledge mounted, then
// extra, disclosed by its kind's table (all: assistant.load_all_tools).
func managerList(role sessioncap.Role, kind sessioncap.Kind, all bool, extra ...proto.Tool) []proto.Tool {
	registry := toolreg.New(toolreg.BuiltinProviders(nil)...)
	tools := append(registry.Catalog(toolreg.Session{Policy: sessioncap.Builtin(role, nil), Knowledge: true}, nil), extra...)
	names := make([]string, len(tools))
	for i, tool := range tools {
		names[i] = tool.Name
	}
	return toolreg.MarkLoading(registry, tools, toolreg.Loading{Ranks: sessioncap.CoreRanks(role, kind, names), All: all})
}

// clientList is what personad mcp lists of the node's tools.
func clientList(t *testing.T, tools []proto.Tool, assistant, agy bool) []declaration {
	t.Helper()
	fakeNode(t, func(int) ([]byte, error) {
		return json.Marshal(proto.MCPToolsSnapshot{Tools: tools, Assistant: new(assistant)})
	})
	ctx := t.Context()
	if agy {
		ctx = context.WithValue(ctx, agyGatewayKey{}, func() (string, error) { return "test-ticket", nil })
	}
	return progressiveList(t, &progressiveCatalog{}, ctx)
}

// bigTool is a demo tool of about n bytes.
func bigTool(name string, rank, n int) proto.Tool {
	return proto.Tool{Name: name, Description: "A demo tool.", CoreRank: rank, Exposure: proto.ExposureEager,
		InputSchema: json.RawMessage(fmt.Sprintf(`{"type":"object","description":%q}`, strings.Repeat("x", n)))}
}

// The floor is always declared to Antigravity, with persona_call, however much the Manager declares up front: it ranks
// first, so the 18,800 bytes run out on the others, which wait behind persona_call, named in its description.
func TestAgyFloorAlwaysFits(t *testing.T) {
	var extra []proto.Tool
	for i := range 50 {
		extra = append(extra, bigTool(fmt.Sprintf("demo_tool_%02d", i), 0, 3000))
	}
	floor := map[sessioncap.Kind][]string{sessioncap.KindMain: {"persona_settings"},
		sessioncap.KindSupervisor: {"task_review", "report_to_supervisor", "ask_escalate", "interaction_answer"},
		sessioncap.KindWorker:     {"report_to_supervisor"}}
	// A command gate's tool, which the node adds to the Manager's list and which goes first.
	gate := proto.Tool{Name: "demo_cli", Description: "Run demo.", InputSchema: json.RawMessage(`{"type":"object"}`), Shell: []string{"demo"}}
	for _, tc := range disclosureKinds {
		t.Run(string(tc.kind), func(t *testing.T) {
			tools := append(managerList(tc.role, tc.kind, true, extra...), gate) // every one declared up front
			listed := clientList(t, tools, tc.assistant, true)
			names := toolNames(listed)
			if wire, _ := json.Marshal(listed); len(wire) > toolpriority.AgyDeclareBytes {
				t.Fatalf("%d bytes declared", len(wire))
			}
			gateway := listed[len(listed)-1]
			if gateway.Name != prompts.PersonaCall {
				t.Fatalf("no persona_call: %v", names)
			}
			var overflow []string
			demo := 0
			for _, tool := range tools {
				if !slices.Contains(names, tool.Name) {
					overflow = append(overflow, tool.Name)
					if strings.HasPrefix(tool.Name, "demo_tool_") {
						demo++
					}
				}
			}
			if demo < 40 || !strings.Contains(gateway.Description, fmt.Sprintf("demo_* (%d)", demo)) {
				t.Fatalf("the gateway does not index the %d overflowing demo tools: %q", demo, gateway.Description)
			}
			if want := strings.Join(formatDeferredEntries(nil, overflow), ", ") + "."; !strings.HasSuffix(gateway.Description, want) {
				t.Fatalf("incorrect overflow index: %q, want %q", gateway.Description, want)
			}
			for _, name := range floor[tc.kind] {
				i := slices.Index(names, name)
				if i < 0 || listed[i].Description != findTool(toolSnapshot{Tools: declarationsOf(tools)}, name).Description {
					t.Errorf("floor tool %s is not declared whole: %v", name, names)
				}
			}
		})
	}
}

func declarationsOf(tools []proto.Tool) []declaration {
	out := make([]declaration, len(tools))
	for i, tool := range tools {
		out[i] = declaration{Name: tool.Name, Description: tool.Description, InputSchema: tool.InputSchema}
	}
	return out
}

// Antigravity takes each kind's table from the top. Every kind reads knowledge up front; Main declares the floor and
// what it calls most, a patrol every tool it starts with.
func TestAgyDeclaresEachKindsTableFromTheTop(t *testing.T) {
	declared := map[sessioncap.Kind][]string{}
	for _, tc := range disclosureKinds {
		listed := clientList(t, managerList(tc.role, tc.kind, false), tc.assistant, true)
		if wire, _ := json.Marshal(listed); len(wire) > toolpriority.AgyDeclareBytes {
			t.Fatalf("%s: %d bytes declared", tc.kind, len(wire))
		}
		declared[tc.kind] = toolNames(listed)
		for _, name := range []string{"knowledge_search", "knowledge_read", prompts.PersonaCall} {
			if !slices.Contains(declared[tc.kind], name) {
				t.Errorf("%s does not declare %s: %v", tc.kind, name, declared[tc.kind])
			}
		}
	}
	if want := []string{"persona_settings", "knowledge_search", "knowledge_read", "agent_read", "todo_get", "agent_archive",
		"task_review", "agent_send", "agents_list", "machine_exec", "task_plan", "knowledge_patch", "list_followups",
		prompts.PersonaCall}; !slices.Equal(declared[sessioncap.KindMain], want) {
		t.Errorf("main declares %v, want %v", declared[sessioncap.KindMain], want)
	}
	if want := []string{"agents_list", "agent_read", "agent_send", "agent_archive", "todo_get", "task_review",
		"schedule_state_set", "knowledge_search", "knowledge_read", prompts.PersonaCall}; !slices.Equal(declared[sessioncap.KindScheduled], want) {
		t.Errorf("a patrol declares %v, want %v", declared[sessioncap.KindScheduled], want)
	}
}

// A month of Main's calls in the shape of the record (synthetic counts) goes through persona_call no more often with
// the static table than with the adaptive ranking it replaced, whose declared core on Antigravity is retired.
func TestStaticMainTableSendsNoMoreCallsThroughPersonaCall(t *testing.T) {
	calls := map[string]int{"agent_read": 600, "todo_get": 400, "task_review": 300, "agent_archive": 300,
		"agent_send": 300, "agents_list": 200, "machine_exec": 150, "task_plan": 150, "persona_settings": 60,
		"decision_request": 50, "schedule_state_set": 50, "todo_list": 50, "todo_update": 40, "machines_list": 40,
		"knowledge_read": 30, "knowledge_search": 20, "decision_get": 20, "schedule_followup": 10,
		"machine_redeploy": 10, "list_followups": 10, "knowledge_patch": 10, "todo_create": 5, "knowledge_create": 5}
	retired := []string{"knowledge_search", "knowledge_read", "knowledge_patch", "knowledge_create", "agent_read",
		"todo_get", "task_review", "task_plan", "agent_send", "todo_list", "agents_list", "machines_list",
		"todo_create", "list_followups"}
	main := managerList(sessioncap.Main, sessioncap.KindMain, false)
	through := func(declared []string) (n int) {
		for name, count := range calls {
			if !slices.Contains(declared, name) {
				n += count
			}
		}
		return n
	}
	before, after := through(retired), through(toolNames(clientList(t, main, true, true)))
	if after > before {
		t.Errorf("through persona_call: %d with the table, %d with the retired ranking", after, before)
	}
	t.Logf("through persona_call on Antigravity: %d, was %d", after, before)
	// A runtime without the byte budget still declares everything the retired static list did.
	claude := toolNames(clientList(t, main, true, false))
	for _, name := range []string{"agent_read", "agents_list", "todo_get", "machine_exec", "task_review", "task_plan",
		"agent_send", "machines_list", "todo_update", "todo_list", "todo_create", "list_followups",
		"decision_request", "decision_get", "decision_complete", "persona_settings"} {
		if !slices.Contains(claude, name) {
			t.Errorf("Claude no longer declares %s", name)
		}
	}
}

// An older personad mcp reads no exposure and declared knowledge whatever the Manager said: with the Manager's
// defer_loading and ranks it declares what the Manager chose and leaves the rest behind persona_call.
func TestOlderPersonadMcpFollowsTheManagersDisclosure(t *testing.T) {
	for _, tc := range disclosureKinds {
		sent, err := json.Marshal(managerList(tc.role, tc.kind, false))
		if err != nil {
			t.Fatal(err)
		}
		var got []struct { // proto.Tool before Exposure
			Name         string          `json:"name"`
			Description  string          `json:"description"`
			InputSchema  json.RawMessage `json:"input_schema"`
			DeferLoading bool            `json:"defer_loading"`
			CoreRank     int             `json:"core_rank"`
		}
		if err := json.Unmarshal(sent, &got); err != nil {
			t.Fatal(err)
		}
		snapshot := toolSnapshot{Progressive: tc.assistant}
		var want []string
		for _, tool := range got {
			knowledge := tool.Name != "knowledge_scan" && strings.HasPrefix(tool.Name, "knowledge_")
			d := declaration{Name: tool.Name, Description: tool.Description, InputSchema: tool.InputSchema,
				deferred: !knowledge && tool.DeferLoading}
			if tc.assistant && tool.CoreRank > 0 {
				d.rank = tool.CoreRank + 1
			}
			snapshot.Tools = append(snapshot.Tools, d)
			if !tool.DeferLoading || knowledge {
				want = append(want, tool.Name)
			}
		}
		for _, agy := range []bool{false, true} {
			listed, _ := (&progressiveCatalog{}).declarations(snapshot, agy)
			names := toolNames(listed)
			if !agy && !slices.Equal(slices.Sorted(slices.Values(names)), slices.Sorted(slices.Values(append(want, prompts.PersonaCall)))) {
				t.Errorf("%s: an older server declares %v, the Manager chose %v", tc.kind, names, want)
			}
			for _, name := range names {
				if name != prompts.PersonaCall && !slices.Contains(want, name) {
					t.Errorf("%s (agy %v): deferred %s declared", tc.kind, agy, name)
				}
			}
		}
	}
}

// Query matches are paged by bytes, and a long catalog with no matches is named by source.
func TestPersonaCallListsByBytes(t *testing.T) {
	page := func(s toolSnapshot, query, cursor string) catalogPage {
		t.Helper()
		result := progressivePage(s, nil, query, cursor)
		body := result["content"].([]map[string]any)[0]["text"].(string)
		if len(body) > catalogPageBytes {
			t.Fatalf("%q %q: a page of %d bytes", query, cursor, len(body))
		}
		var p catalogPage
		if err := json.Unmarshal([]byte(body), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	var many toolSnapshot
	for _, source := range []string{"demo", "ci", "wiki", "crm"} {
		for i := range 30 {
			many.Tools = append(many.Tools, declaration{Name: fmt.Sprintf("%s_item_%02d", source, i),
				Description: "Read one item of the tracker."})
		}
	}
	if p := page(many, "crm", ""); len(p.Tools) != 30 || p.NextCursor != "" {
		t.Fatalf("one source: %d entries, next %q", len(p.Tools), p.NextCursor)
	}
	seen, cursor, pages := map[string]bool{}, "", 0
	for {
		p := page(many, "item", cursor)
		for _, entry := range p.Tools {
			seen[entry.Name] = true
		}
		pages++
		if cursor = p.NextCursor; cursor == "" {
			break
		}
	}
	if len(seen) != 120 || pages != 2 {
		t.Fatalf("a query's matches: %d of 120 in %d pages", len(seen), pages)
	}
	var huge toolSnapshot
	for i := range 700 {
		huge.Tools = append(huge.Tools, declaration{Name: fmt.Sprintf("demo_item_%03d", i)})
	}
	if p := page(huge, "zzz", ""); p.Available != nil || !slices.Equal(p.Sources, []catalogSource{{"demo", 700}}) {
		t.Fatalf("no match in a long catalog: %+v", p.Sources)
	}
}

func TestAgyPersonaCallDescriptionTracksHiddenTools(t *testing.T) {
	tools := []proto.Tool{bigTool("demo_a", 1, 6000), bigTool("demo_b", 2, 6000), bigTool("demo_c", 3, 6000),
		bigTool("demo_d", 4, 6000), {Name: "hidden_tool", DeferLoading: true}}
	fakeNode(t, func(int) ([]byte, error) {
		return json.Marshal(proto.MCPToolsSnapshot{Tools: tools, Assistant: new(true)})
	})
	ctx := context.WithValue(t.Context(), agyGatewayKey{}, func() (string, error) { return "test-ticket", nil })
	var c progressiveCatalog
	snapshot := func() toolSnapshot {
		t.Helper()
		s, err := listToolsOnce(ctx, toolSnapshot{})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	description := func(s toolSnapshot) string {
		declared, _ := c.declarations(s, true)
		return declared[len(declared)-1].Description
	}
	before := snapshot()
	gateway := description(before)
	if !strings.HasSuffix(gateway, "More: demo_{c,d}, hidden_tool.") {
		t.Fatalf("the gateway does not name what did not fit: %q", gateway)
	}
	if c.changed(before, snapshot(), true) {
		t.Fatal("the same catalog refreshed the client")
	}
	tools[2].CoreRank, tools[3].CoreRank = tools[3].CoreRank, tools[2].CoreRank
	slices.Reverse(tools)
	if out, failed := progressiveText(t, &c, ctx, `{"load":["hidden_tool"]}`); failed || !strings.Contains(out, `"name":"hidden_tool"`) {
		t.Fatalf("load: %s", out)
	}
	same := snapshot()
	if got := description(same); got != gateway || c.changed(before, same, true) {
		t.Fatalf("reordering or loading hidden tools changed the wire list: %q", got)
	}
	tools = append(tools, bigTool("demo_e", 5, 6000), proto.Tool{Name: "task_plan", DeferLoading: true})
	after := snapshot()
	if got := description(after); !strings.HasSuffix(got, "More: demo_{c,d,e}, hidden_tool, task_plan.") || !c.changed(same, after, true) {
		t.Fatalf("the gateway did not refresh after hidden tools were added: %q", got)
	}
	tools = tools[:len(tools)-2]
	if restored := snapshot(); description(restored) != gateway || !c.changed(after, restored, true) {
		t.Fatal("the gateway did not refresh after hidden tools were revoked")
	}
}
