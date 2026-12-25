package mcpserver

import (
	"encoding/json"
	"fmt"
	"net"
	"reflect"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/jsonsubset"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/toolpriority"
)

func TestAgyDeclarationsProjectNestedEnumsAndReservePersonaCall(t *testing.T) {
	t.Parallel()
	core := declaration{
		Name:        "core_tool",
		Description: strings.Repeat("summary ", 7000),
		rank:        1,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"ready":{"type":"boolean","enum":[true,false]},"mode":{"type":"string","enum":["plan","edit"]}},"required":["mode"]}`),
	}
	got, exposed := agyDeclarations([]declaration{core}, true, true, nil)
	if len(got) != 2 || !exposed || !reflect.DeepEqual(got[1], agyDeclaration(progressiveDeclaration())) {
		t.Fatalf("canonical gateway missing from %d declarations", len(got))
	}
	schema, err := json.Marshal(got[0].InputSchema)
	if err != nil || strings.Contains(string(schema), "true,false") || !strings.Contains(string(schema), `"enum":["plan","edit"]`) {
		t.Fatalf("unexpected projected schema: %s, %v", schema, err)
	}
	if !strings.Contains(got[0].Description, "persona_call") {
		t.Fatal("compact tool does not point to the full description")
	}
}

func TestAgyEnforcesTheBudgetEvenWithoutRanks(t *testing.T) {
	t.Parallel()
	input := json.RawMessage(fmt.Sprintf(`{"type":"object","description":%q}`, strings.Repeat("x", (toolpriority.AgyDeclareBytes-2500)/3)))
	var tools []declaration
	for i := range 6 {
		tools = append(tools, declaration{Name: fmt.Sprintf("example_%d", i), Description: "An example tool.", InputSchema: input})
	}
	small, exposed := agyDeclarations(tools[:2], false, false, nil)
	if exposed || len(small) != 2 {
		t.Fatal("a worker whose tools fit received a gateway")
	}
	got, exposed := agyDeclarations(tools, false, false, nil)
	body, err := json.Marshal(got)
	if err != nil || len(body) > toolpriority.AgyDeclareBytes || !exposed || len(got) != 4 || got[3].Name != "persona_call" {
		t.Fatalf("overflow produced %d bytes and %d declarations (gateway %v, error %v)", len(body), len(got), exposed, err)
	}
	for _, tool := range got {
		if !tool.Meta["antigravity/alwaysLoad"] {
			t.Errorf("%s would be offered through the lazy caller", tool.Name)
		}
	}
}

func TestAgyKeepsExplicitlyLoadedWorkflowToolsTyped(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, valid, invalid, path string
	}{
		{"task_plan",
			`{"tasks":[{"title":"Check","prompt":"Check the sample.","machine":"example","done_when":["Report the result"],"resources":[{"key":"sample","mode":"shared"}]}]}`,
			`{"tasks":[false]}`, "$.tasks[0]"},
		{"todo_create", `{"title":"Check","related_to":["todo_example"]}`, `{"title":"Check","related_to":[false]}`, "$.related_to[0]"},
		{"todo_update", `{"id":"todo_example","checks":[{"criterion":1,"kind":"http"}]}`, `{"id":"todo_example","checks":[false]}`, "$.checks[0]"},
		{"machine_exec", `{"machine":"example","command":"echo ok"}`, `{"machine":false,"command":"echo ok"}`, "$.machine"},
	}
	schedule := prompts.Tool("schedule_followup")
	snapshot := toolSnapshot{
		Progressive: true,
		Tools: []declaration{
			{Name: "oversized_core", Description: "A large core tool.", rank: 1,
				InputSchema: json.RawMessage(fmt.Sprintf(`{"type":"object","description":%q}`, strings.Repeat("x", toolpriority.AgyDeclareBytes)))},
			{Name: "deferred_tool", Description: "A deferred tool.", InputSchema: json.RawMessage(`{"type":"object"}`), deferred: true},
			{Name: schedule.Name, Description: schedule.Description, InputSchema: schedule.InputSchema, deferred: true},
			{Name: "small_other", Description: "Another tool.",
				InputSchema: json.RawMessage(`{"type":"object"}`)},
		},
	}
	for _, tc := range cases {
		tool := prompts.Tool(tc.name)

		snapshot.Tools = append(snapshot.Tools, declaration{
			Name: tool.Name, Description: tool.Description, InputSchema: tool.InputSchema,
		})
	}
	got, exposed := (&progressiveCatalog{}).declarations(snapshot, true)
	// A list of an older Manager, which ranks nothing: task_plan is a core task tool and goes first, then the essential
	// todo_update, then todo_create and machine_exec of its core list ahead of the other; oversized_core cannot fit
	// even cut short, so it is deferred and named.
	want := []string{"task_plan", "todo_update", "todo_create", "machine_exec", "small_other", "persona_call"}
	if !exposed || !reflect.DeepEqual(toolNames(got), want) {
		t.Fatalf("expected the priority tools (without schedule_followup), an unranked tool and the gateway, got %v", toolNames(got))
	}
	if gateway := got[len(got)-1].Description; !strings.HasSuffix(gateway, "call them here by name: oversized_core.") {
		t.Fatalf("the gateway does not name the deferred tool: %q", gateway)
	}
	wire, err := json.Marshal(got)
	if err != nil || len(wire) > toolpriority.AgyDeclareBytes {
		t.Fatalf("declarations: %d bytes, %v", len(wire), err)
	}
	for _, tool := range got {
		if !tool.Meta["antigravity/alwaysLoad"] {
			t.Errorf("%s would be offered through the lazy caller", tool.Name)
		}
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(findTool(toolSnapshot{Tools: got}, tc.name).InputSchema)
			if err != nil {
				t.Fatal(err)
			}
			schema, err := jsonsubset.Compile(raw)
			if err != nil {
				t.Fatal(err)
			}
			valid, err := jsonsubset.Decode([]byte(tc.valid))
			if err != nil {
				t.Fatal(err)
			}
			if problem := jsonsubset.Validate(schema, valid); problem != "" {
				t.Errorf("valid arguments were rejected: %s", problem)
			}
			invalid, err := jsonsubset.Decode([]byte(tc.invalid))
			if err != nil {
				t.Fatal(err)
			}
			if problem := jsonsubset.Validate(schema, invalid); !strings.HasPrefix(problem, tc.path+":") {
				t.Errorf("invalid arguments should fail at %s, got %q", tc.path, problem)
			}
		})
	}
}

func TestAgyGatewayServesEagerDeclarationsOverStdio(t *testing.T) {
	t.Setenv("PERSONA_ASSISTANT", "0")
	tool := prompts.Tool("task_plan")
	fakeNode(t, func(int) ([]byte, error) {
		return json.Marshal(proto.MCPToolsSnapshot{Assistant: new(true), Tools: []proto.Tool{
			{Name: tool.Name, Description: tool.Description, InputSchema: tool.InputSchema, CoreRank: 1},
		}})
	})
	server, client := net.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- ServeAgy(t.Context(), "test", server, server, func() (string, error) { return "test-ticket", nil })
	}()
	t.Cleanup(func() {
		_ = client.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
		_ = server.Close()
	})
	if err := json.NewEncoder(client).Encode(request{JSONRPC: "2.0", ID: json.RawMessage("1"), Method: "tools/list"}); err != nil {
		t.Fatal(err)
	}
	var reply struct {
		Result struct {
			Tools []struct {
				Name string
				Meta map[string]bool `json:"_meta"`
			}
		}
		Error *rpcError
	}
	if err := json.NewDecoder(client).Decode(&reply); err != nil {
		t.Fatal(err)
	}
	tools := reply.Result.Tools
	if reply.Error != nil || len(tools) != 2 || tools[0].Name != "task_plan" || tools[1].Name != prompts.PersonaCall {
		t.Fatalf("unexpected AGY tools/list response: %+v", reply)
	}
	for _, tool := range tools {
		if !tool.Meta["antigravity/alwaysLoad"] {
			t.Errorf("%s lacks the AGY eager marker", tool.Name)
		}
	}
}

func TestAgyAgentsListIsEagerWithItsFiltersUnderBudgetPressure(t *testing.T) {
	t.Parallel()
	agents := prompts.Tool("agents_list")
	tools := []declaration{
		{
			Name: "busy_core", Description: "A large declaration.", rank: 1,
			InputSchema: json.RawMessage(fmt.Sprintf(`{"type":"object","description":%q}`, strings.Repeat("x", toolpriority.AgyDeclareBytes-1000))),
		},
		{Name: agents.Name, Description: agents.Description, InputSchema: agents.InputSchema, rank: 2},
	}
	got, _ := agyDeclarations(tools, true, true, nil)
	wire, err := json.Marshal(got)
	if err != nil || len(wire) > toolpriority.AgyDeclareBytes {
		t.Fatalf("declarations: %d bytes, %v", len(wire), err)
	}
	if got[0].Name != "agents_list" || !got[0].Meta["antigravity/alwaysLoad"] {
		t.Fatalf("agents_list not eager: %v", toolNames(got))
	}
	props := got[0].InputSchema.(map[string]any)["properties"].(map[string]any)
	for _, name := range []string{"machine", "query", "state", "kind"} {
		if _, ok := props[name]; !ok {
			t.Errorf("agents_list omitted parameter %q", name)
		}
	}
	t.Logf("budget pressure left %d declarations in %d of %d bytes", len(got), len(wire), toolpriority.AgyDeclareBytes)
}

func TestScopedReadsFitBothCatalogProjections(t *testing.T) {
	t.Parallel()
	names := []string{"machines_list", "machine_exec", "agents_list", "agent_read", "agent_send", "task_plan", "task_review", "todo_get", "todo_update"}
	s := toolSnapshot{Progressive: true}
	for _, name := range append(names, "schedule_followup") {
		tool := prompts.Tool(name)
		s.Tools = append(s.Tools, declaration{Name: name, Description: tool.Description, InputSchema: tool.InputSchema, deferred: name == "schedule_followup"})
	}
	for _, bounded := range []bool{false, true} {
		got, ok := (&progressiveCatalog{}).declarations(s, bounded)
		if !ok || !reflect.DeepEqual(toolNames(got), append(names, "persona_call")) {
			t.Fatalf("catalog lost a core tool: %v", toolNames(got))
		}
		wire, err := json.Marshal(got)
		if err != nil || bounded && len(wire) > toolpriority.AgyDeclareBytes {
			t.Fatalf("%d bytes: %v", len(wire), err)
		}
		t.Logf("bounded=%t bytes=%d", bounded, len(wire))
	}
}

// A call in Antigravity's spelling of a Persona tool reaches the tool it names, through tools/call and persona_call;
// an unknown name keeps failing.
func TestAgySpelledToolNamesResolveOnTheCallPath(t *testing.T) {
	t.Parallel()
	for spelled, want := range map[string]string{"mcp_persona_agent_send": "agent_send", "mcp_persona_0a1b2c3d_todo_get": "todo_get",
		"agent_send": "agent_send", "mcp_persona_": "mcp_persona_", "mcp__persona__todo_get": "mcp__persona__todo_get"} {
		name, args := spelled, json.RawMessage(nil)
		if err := checkCallParams(&name, &args); err != nil || name != want {
			t.Errorf("%s: called %q (%v), want %q", spelled, name, err, want)
		}
	}
	spec := prompts.Tool("todo_get")
	snapshot := toolSnapshot{Tools: []declaration{{Name: spec.Name, Description: spec.Description, InputSchema: spec.InputSchema}}}
	loaded := (&progressiveCatalog{}).load(snapshot, []string{"mcp_persona_todo_get", "mcp_persona_nope"}, true)
	text, _ := json.Marshal(loaded)
	if !strings.Contains(string(text), `\"name\":\"todo_get\"`) || !strings.Contains(string(text), `\"unknown\":[\"nope\"]`) {
		t.Fatalf("load in Antigravity's spelling: %s", text)
	}
}
