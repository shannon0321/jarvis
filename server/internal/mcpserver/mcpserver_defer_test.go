package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/toolpriority"
)

func TestToolsListLeavesDeferredAssistantToolsBehindPersonaCall(t *testing.T) {
	t.Setenv("PERSONA_ASSISTANT", "1")
	fakeNode(t, func(int) ([]byte, error) {
		return []byte(`{"tools":[{"name":"ask_user","description":"ask"},{"name":"model_profiles","description":"move","defer_loading":true}]}`), nil
	})
	res, rerr := handle(context.Background(), "test", listRequest())
	if rerr != nil {
		t.Fatal(rerr)
	}
	tools := res.(map[string]any)["tools"].([]declaration)
	if len(tools) != 2 {
		t.Fatalf("tools = %+v", tools)
	}
	if !tools[0].Meta["anthropic/alwaysLoad"] {
		t.Fatalf("a tool not deferred lacks alwaysLoad metadata: %+v", tools[0])
	}
	if tools[1].Name != "persona_call" {
		t.Fatalf("expected only the core tool and the gateway: %+v", tools)
	}
}

func TestAllHarnessesExposeDeferredNamesOnTurn1(t *testing.T) {
	tools := []proto.Tool{{Name: "core_tool"}, {Name: "task_plan", DeferLoading: true},
		{Name: "a2a_send", DeferLoading: true}, {Name: "a2a_read", DeferLoading: true}}
	for i := range 36 {
		tools = append(tools, proto.Tool{Name: fmt.Sprintf("android_action_%02d", i), DeferLoading: true})
	}
	for _, harness := range []string{"agy", "codex", "claude"} {
		t.Run(harness, func(t *testing.T) {
			listed := clientList(t, tools, true, harness == "agy")
			if names := toolNames(listed); !slices.Equal(names, []string{"core_tool", prompts.PersonaCall}) {
				t.Fatalf("first tools/list = %v", names)
			}
			gateway := listed[1]
			if !strings.HasSuffix(gateway.Description, "More: a2a_{read,send}, android_* (36), task_plan.") {
				t.Fatalf("the gateway does not index the deferred tools: %q", gateway.Description)
			}
			if harness == "agy" && !gateway.Meta[agyAlwaysLoad] || harness == "claude" && !gateway.Meta[claudeAlwaysLoad] {
				t.Fatalf("the gateway is deferred on %s: %v", harness, gateway.Meta)
			}
		})
	}
}

func TestPersonaCallSummaryKeepsAbbreviationsAndSearchableTerms(t *testing.T) {
	t.Parallel()
	for description, want := range map[string]string{
		"Read a value, i.e. its exact text. Skip the rest.": "Read a value, i.e. its exact text.",
		"Ask Dr. Example about it? Then wait.":              "Ask Dr. Example about it?",
		"Read it (e.g. a note). Show the source.":           "Read it (e.g. a note).",
		"Summarize\n without a full stop":                   "Summarize without a full stop",
	} {
		if got := toolSummary(firstSentence(description)); got != want {
			t.Errorf("summary of %q = %q, want %q", description, got, want)
		}
	}
	spec := prompts.Tool("task_review")
	snapshot := toolSnapshot{Tools: []declaration{{Name: spec.Name, Description: spec.Description}}}
	got, _ := json.Marshal(progressivePage(snapshot, nil, "30m close", ""))
	if !strings.Contains(string(got), `name\":\"task_review`) {
		t.Fatalf("catalog search lost the part after the abbreviation: %s", got)
	}
}

// A catalog entry's summary is short whatever the harness: its first clause or its words within 40 characters. The
// search still reads the whole first sentence.
func TestPersonaCallSummariesAreShortAndSearchStillFindsTheRest(t *testing.T) {
	t.Parallel()
	for description, want := range map[string]string{
		"List the Agent sessions you can message: live ones and those active in the last 24 hours.": "List the Agent sessions you can message",
		"Archive a coding agent's session (from agents_list) when the user asks.":                   "Archive a coding agent's session",
		"Read the page this conversation's browser tab shows on one of the user's computers.":       "Read the page this conversation's…",
		"读取这个任务的完整说明、验收标准和每条标准附带的证据与核验记录，然后根据这些材料决定下一步应该怎么推进。":                                      "读取这个任务的完整说明、验收标准和每条标准附带的证据与核验记录",
	} {
		if got := toolSummary(firstSentence(description)); got != want {
			t.Errorf("summary of %q = %q, want %q", description, got, want)
		}
	}
	var tools []declaration
	for _, name := range []string{"a2a_sessions", "agent_archive", "browser_run", "browser_look", "schedule_followup",
		"computer_state", "persona_settings", "task_review", "todo_get", "agents_list"} { // the longest first sentences
		spec := prompts.Tool(name)
		if n := len([]rune(toolSummary(spec.Description))); n > summaryRunes {
			t.Errorf("%s: summary of %d characters", name, n)
		}
		tools = append(tools, declaration{Name: spec.Name, Description: spec.Description})
	}
	got, _ := json.Marshal(progressivePage(toolSnapshot{Tools: tools}, nil, "tidy agents_list", ""))
	if !strings.Contains(string(got), `name\":\"agent_archive`) {
		t.Fatalf("a word past the summary no longer finds its tool: %s", got)
	}
}

// listedTools are the declarations tools/list answers for the node's tools JSON.
func listedTools(t *testing.T, nodeTools string) []declaration {
	t.Helper()
	fakeNode(t, func(int) ([]byte, error) { return []byte(`{"tools":` + nodeTools + `}`), nil })
	res, rerr := handle(context.Background(), "test", listRequest())
	if rerr != nil {
		t.Fatal(rerr)
	}
	return res.(map[string]any)["tools"].([]declaration)
}

// The list follows the manager's choice: a command gate's tool the node adds, then the core tools by their rank, then the
// others in the order they came. A runtime that can declare only so many takes them in this order. The ranks stay here:
// the client reads nothing but Claude's own mark. With an older manager no tool has a rank and the order is its own.
func TestToolsListOrdersTheManagersCoreToolsFirst(t *testing.T) {
	t.Setenv("PERSONA_ASSISTANT", "1")
	always := map[string]bool{"anthropic/alwaysLoad": true}
	gate := `{"name":"chat_api","description":"Run ex","shell":["ex","scripts/ex.sh"]}`
	for _, tc := range []struct {
		name, tools string
		want        []string
	}{
		{"load_all_tools off", `[{"name":"other"},{"name":"ask_user","core_rank":21},{"name":"agent_read","core_rank":1},` +
			`{"name":"model_profiles","defer_loading":true},` + gate + `]`, []string{"chat_api", "agent_read", "ask_user", "other", "persona_call"}},
		{"load_all_tools on", `[{"name":"model_profiles","fill":true},{"name":"agent_read","core_rank":1},` + gate + `]`,
			[]string{"chat_api", "agent_read", "model_profiles"}},
		{"an older manager", `[{"name":"agent_read"},{"name":"model_profiles","defer_loading":true},` + gate + `]`,
			[]string{"agent_read", "chat_api", "persona_call"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := listedTools(t, tc.tools)
			if !slices.Equal(toolNames(got), tc.want) {
				t.Fatalf("listed %v, want %v", toolNames(got), tc.want)
			}
			for _, tool := range got {
				if !maps.Equal(tool.Meta, always) {
					t.Errorf("%s: _meta %v, want %v", tool.Name, tool.Meta, always)
				}
			}
		})
	}
	t.Setenv("PERSONA_ASSISTANT", "0")
	// An agent's ranked tools load up front, its others do not; an older node passes the rank and drops the exposure.
	got := listedTools(t, `[{"name":"model_profiles"},{"name":"watch_list","defer_loading":true},{"name":"report_to_supervisor","core_rank":1}]`)
	if !slices.Equal(toolNames(got), []string{"report_to_supervisor", "model_profiles", "persona_call"}) ||
		!maps.Equal(got[0].Meta, always) || got[1].Meta != nil {
		t.Fatalf("an agent's declared list: %v, _meta %v %v", toolNames(got), got[0].Meta, got[1].Meta)
	}
}

func TestAgyDefersWorkerA2AAndConditionsBehindPersonaCall(t *testing.T) {
	t.Parallel()
	var snapshot toolSnapshot
	all := slices.Concat([]string{"report_to_supervisor"}, assistantwire.ConditionTools, assistantwire.A2AToolNames)
	for _, name := range all {
		tool := prompts.Tool(name)
		snapshot.Tools = append(snapshot.Tools, declaration{
			Name: tool.Name, Description: tool.Description, InputSchema: tool.InputSchema, deferred: name != "report_to_supervisor",
		})
	}
	catalog := &progressiveCatalog{}
	listed, exposed := catalog.declarations(snapshot, true)
	want := []string{"report_to_supervisor", prompts.PersonaCall}
	if !exposed || !reflect.DeepEqual(toolNames(listed), want) {
		t.Fatalf("AGY worker visible declarations = %v (exposed=%v), want %v", toolNames(listed), exposed, want)
	}
	for _, tool := range listed {
		if !tool.Meta["antigravity/alwaysLoad"] {
			t.Fatalf("AGY worker declaration lacked alwaysLoad: %+v", tool)
		}
	}
	wire, err := json.Marshal(listed)
	if err != nil || len(wire) > 3200 {
		t.Fatalf("AGY worker wire size = %d bytes (err=%v), want <= 3200", len(wire), err)
	}
	t.Logf("AGY worker eager declarations: %d tools, %d bytes", len(listed), len(wire))
	// Under budget pressure an oversized eager tool is deferred, named by persona_call, while report_to_supervisor and
	// persona_call stay declared.
	snapshot.Tools = append([]declaration{{
		Name:        "oversized",
		Description: "Oversized tool.",
		InputSchema: map[string]any{"type": "object", "description": strings.Repeat("x", toolpriority.AgyDeclareBytes)},
	}}, snapshot.Tools...)
	listed, exposed = (&progressiveCatalog{}).declarations(snapshot, true) // another connection, packed afresh
	if !exposed || !reflect.DeepEqual(toolNames(listed), want) {
		t.Fatalf("AGY worker declarations under budget pressure = %v (exposed=%v), want %v", toolNames(listed), exposed, want)
	}
	if gateway := listed[len(listed)-1].Description; !strings.Contains(gateway, ", oversized, ") {
		t.Fatalf("the gateway does not name the deferred tool: %q", gateway)
	}
}

func TestAgyDefersSupervisorConditionsBehindPersonaCall(t *testing.T) {
	t.Parallel()
	supCore := assistantwire.ManagedSupervisorTools()
	var snapshot toolSnapshot
	overrides := map[string]string{
		"agent_read":           "leader_agent_read",
		"agent_send":           "leader_agent_send",
		"ask_escalate":         "leader_ask_escalate",
		"report_to_supervisor": "leader_report_to_supervisor",
		"machine_exec":         "leader_machine_exec",
	}
	for _, name := range slices.Concat(supCore, []string{"machine_exec"}, assistantwire.ConditionTools) {
		tmpl := name
		if alias, ok := overrides[name]; ok {
			tmpl = alias
		}
		spec := prompts.Tool(tmpl)
		snapshot.Tools = append(snapshot.Tools, declaration{
			Name: name, Description: spec.Description, InputSchema: spec.InputSchema, deferred: !slices.Contains(supCore, name),
		})
	}
	listed, exposed := (&progressiveCatalog{}).declarations(snapshot, true)
	want := append(slices.Clone(supCore), prompts.PersonaCall)
	if !exposed || !reflect.DeepEqual(toolNames(listed), want) {
		t.Fatalf("AGY supervisor declarations = %v (exposed=%v), want %v", toolNames(listed), exposed, want)
	}
	for _, tool := range listed {
		if !tool.Meta["antigravity/alwaysLoad"] {
			t.Errorf("supervisor declaration %s lacked alwaysLoad", tool.Name)
		}
	}
	wire, err := json.Marshal(listed)
	if err != nil || len(wire) > 7800 {
		t.Fatalf("AGY supervisor wire size = %d bytes (err=%v), want <= 7800", len(wire), err)
	}
	t.Logf("AGY supervisor eager declarations: %d tools, %d bytes", len(listed), len(wire))
}

func TestRoleLazyLoadingDiscoveryAndInvocationAcrossHarnesses(t *testing.T) {
	t.Setenv("HERDR_PANE_ID", "")
	t.Setenv("PERSONA_ASSISTANT", "0")
	t.Setenv("PERSONA_GUEST", "")
	t.Setenv("PERSONA_SESSION_ID", "sess-role-test")

	mainCore := []string{
		"agent_read", "agents_list", "todo_get", "machine_exec", "task_review", "task_plan",
		"agent_send", "machines_list", "todo_update", "todo_list", "todo_create", "list_followups",
	}
	mainDeferred := slices.Concat(
		[]string{"computer_run", "computer_state", "browser_look", "browser_run",
			"schedule_followup", "schedule_state_set", "schedule_cancel",
			"interaction_answer", "ask_escalate", "machine_redeploy", "persona_settings", "agent_archive"},
		assistantwire.ConditionTools,
	)
	var mainTools []proto.Tool
	for i, name := range mainCore {
		spec := prompts.Tool(name)
		mainTools = append(mainTools, proto.Tool{Name: name, Description: spec.Description, InputSchema: spec.InputSchema, CoreRank: i + 1})
	}
	for _, name := range mainDeferred {
		spec := prompts.Tool(name)
		mainTools = append(mainTools, proto.Tool{Name: name, Description: spec.Description, InputSchema: spec.InputSchema, DeferLoading: true})
	}

	supOverrides := map[string]string{
		"agent_read": "leader_agent_read", "agent_send": "leader_agent_send", "ask_escalate": "leader_ask_escalate",
		"report_to_supervisor": "leader_report_to_supervisor", "machine_exec": "leader_machine_exec",
	}
	var supTools []proto.Tool
	for _, name := range slices.Concat(assistantwire.ManagedSupervisorTools(), []string{"machine_exec"}, assistantwire.ConditionTools) {
		tmpl := name
		if alias, ok := supOverrides[name]; ok {
			tmpl = alias
		}
		spec := prompts.Tool(tmpl)
		supTools = append(supTools, proto.Tool{
			Name: name, Description: spec.Description, InputSchema: spec.InputSchema,
			DeferLoading: !slices.Contains(assistantwire.ManagedSupervisorTools(), name),
		})
	}

	var workerTools []proto.Tool
	for _, name := range slices.Concat([]string{"report_to_supervisor"}, assistantwire.ConditionTools, assistantwire.A2AToolNames) {
		spec := prompts.Tool(name)
		workerTools = append(workerTools, proto.Tool{
			Name: name, Description: spec.Description, InputSchema: spec.InputSchema,
			DeferLoading: name != "report_to_supervisor",
		})
	}

	type lazyCall struct {
		name string
		args string
	}
	roles := []struct {
		name         string
		assistant    bool
		tools        []proto.Tool
		mustEager    []string
		mustLazy     []string
		unauthorized []string
		invocations  []lazyCall
		maxAgyBytes  int
	}{
		{
			name:      "main",
			assistant: true,
			tools:     mainTools,
			mustEager: []string{"agents_list", "agent_read", "agent_send", "todo_get", "todo_update", "task_plan", "task_review", "machines_list", "machine_exec",
				"todo_list", "todo_create", "list_followups", prompts.PersonaCall},
			mustLazy: []string{"computer_run", "computer_state", "browser_look", "browser_run",
				"schedule_followup", "schedule_state_set", "schedule_cancel", "machine_redeploy",
				"watch_register", "watch_list", "watch_cancel", "lease_acquire", "lease_renew", "lease_release", "lease_list"},
			unauthorized: []string{"a2a_sessions", "a2a_send", "report_to_supervisor", "inbox_list", "inbox_get", "inbox_triage"},
			invocations: []lazyCall{
				{name: "computer_run", args: `{"action":"screenshot"}`},
				{name: "browser_look", args: `{}`},
				{name: "schedule_followup", args: `{"after_seconds":60,"prompt":"check"}`},
				{name: "machine_redeploy", args: `{"machine":"sample"}`},
				{name: "watch_register", args: `{"kind":"event","subject":"todo_id","subject_id":"todo_1","target":"done"}`},
				{name: "lease_acquire", args: `{"key":"repo:main","mode":"shared"}`},
			},
			maxAgyBytes: toolpriority.AgyDeclareBytes,
		},
		{
			name:         "supervisor",
			assistant:    false,
			tools:        supTools,
			mustEager:    append(slices.Clone(assistantwire.ManagedSupervisorTools()), prompts.PersonaCall),
			mustLazy:     slices.Concat([]string{"machine_exec"}, assistantwire.ConditionTools),
			unauthorized: []string{"task_plan", "todo_update", "a2a_create", "a2a_send", "computer_run"},
			invocations: []lazyCall{
				{name: "machine_exec", args: `{"machine":"sample","command":"git log -1"}`},
				{name: "watch_register", args: `{"kind":"event","subject":"todo_id","subject_id":"todo_1","target":"done"}`},
				{name: "lease_acquire", args: `{"key":"repo:main","mode":"exclusive"}`},
			},
			maxAgyBytes: 7800,
		},
		{
			name:         "worker",
			assistant:    false,
			tools:        workerTools,
			mustEager:    []string{"report_to_supervisor", prompts.PersonaCall},
			mustLazy:     slices.Concat(assistantwire.ConditionTools, assistantwire.A2AToolNames),
			unauthorized: []string{"task_plan", "task_review", "machine_exec", "inbox_list", "computer_run"},
			invocations: []lazyCall{
				{name: "watch_register", args: `{"kind":"event","subject":"todo_id","subject_id":"todo_1","target":"done"}`},
				{name: "lease_acquire", args: `{"key":"repo:main","mode":"shared"}`},
				{name: "a2a_sessions", args: `{"presets":true}`},
				{name: "a2a_send", args: `{"session_id":"peer-1","text":"ping"}`},
			},
			maxAgyBytes: 3200,
		},
	}

	for _, role := range roles {
		for _, mode := range []string{"codex", "claude", "agy"} {
			agy := mode == "agy"
			t.Run(role.name+"/"+mode, func(t *testing.T) {
				eager, lazy, invocations := role.mustEager, role.mustLazy, role.invocations
				var called []string
				saved := dialNode
				t.Cleanup(func() { dialNode = saved })
				dialNode = func(_ context.Context, req any) ([]byte, error) {
					wire := req.(map[string]any)
					if wire["kind"] == "mcp.tools" {
						return json.Marshal(proto.MCPToolsSnapshot{Tools: role.tools, Assistant: new(role.assistant)})
					}
					called = append(called, wire["name"].(string))
					return json.Marshal(proto.TextResult("ok:"+wire["name"].(string), false))
				}

				ctx := t.Context()
				if agy {
					ctx = context.WithValue(ctx, agyGatewayKey{}, func() (string, error) { return "test-ticket", nil })
				}
				notified := 0
				c := progressiveCatalog{notify: func() { notified++ }}

				initialized, rpcErr := c.handle(ctx, "test", request{Method: "initialize"})
				if rpcErr != nil {
					t.Fatal(rpcErr)
				}
				instructions, _ := initialized.(map[string]any)["instructions"].(string)
				want := "and call the tool directly"
				if agy {
					want = "{name, describe: true}"
				}
				if !strings.Contains(instructions, "persona_call {query}") || !strings.Contains(instructions, "{load: [name]}") || !strings.Contains(instructions, want) {
					t.Fatalf("initialize instructions = %q, want lookup and loading guidance including %q", instructions, want)
				}

				listed := progressiveList(t, &c, ctx)
				names := toolNames(listed)
				wire, err := json.Marshal(listed)
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("%s (%s): %d eager tools, %d wire bytes: %v", role.name, mode, len(listed), len(wire), names)
				if len(listed) != len(eager) {
					t.Errorf("eager declarations = %v, want exactly %v", names, eager)
				}

				for _, want := range eager {
					if !slices.Contains(names, want) {
						t.Errorf("missing eager tool %s in %v", want, names)
					}
				}
				for _, name := range lazy {
					if slices.Contains(names, name) {
						t.Errorf("lazy tool %s leaked into eager declarations: %v", name, names)
					}
				}
				if agy {
					if len(wire) > role.maxAgyBytes {
						t.Errorf("AGY wire bytes %d > limit %d", len(wire), role.maxAgyBytes)
					}
					for _, tool := range listed {
						if strings.Contains(tool.Description, "Full rules: persona_call") {
							t.Errorf("AGY eager tool %s was unexpectedly compacted under budget", tool.Name)
						}
					}
				}

				// 1. Discover every lazy tool via persona_call {query}.
				for _, name := range lazy {
					out, failed := progressiveText(t, &c, ctx, `{"query":"`+name+`"}`)
					if failed || !strings.Contains(out, `"name":"`+name+`"`) || !strings.Contains(out, `"loaded":false`) {
						t.Fatalf("discover %s: failed=%v out=%s", name, failed, out)
					}
				}
				// 2. Describe, load, and invoke representative lazy tools from every deferred family via persona_call.
				wantCalled := make([]string, 0, len(invocations))
				for idx, inv := range invocations {
					desc, failed := progressiveText(t, &c, ctx, `{"name":"`+inv.name+`","describe":true}`)
					if failed || !strings.Contains(desc, `"name":"`+inv.name+`"`) || !strings.Contains(desc, `"inputSchema"`) {
						t.Fatalf("describe %s: failed=%v out=%s", inv.name, failed, desc)
					}
					loadOut, failed := progressiveText(t, &c, ctx, `{"load":["`+inv.name+`"]}`)
					if failed {
						t.Fatalf("load %s failed: %s", inv.name, loadOut)
					}
					if agy {
						if notified != 0 || !strings.Contains(loadOut, `"inputSchema"`) {
							t.Fatalf("AGY load should return schema without notify: notified=%d out=%s", notified, loadOut)
						}
					} else {
						if notified != idx+1 || !strings.Contains(loadOut, "Loaded: "+inv.name) {
							t.Fatalf("standard load should notify and reveal tool: notified=%d out=%s", notified, loadOut)
						}
						if after := toolNames(progressiveList(t, &c, ctx)); !slices.Contains(after, inv.name) {
							t.Fatalf("standard load did not reveal %s in tools/list: %v", inv.name, after)
						}
					}
					invOut, failed := progressiveText(t, &c, ctx, `{"name":"`+inv.name+`","arguments":`+inv.args+`}`)
					wantCalled = append(wantCalled, inv.name)
					if failed || invOut != "ok:"+inv.name || !slices.Equal(called, wantCalled) {
						t.Fatalf("invoke %s: failed=%v out=%q called=%v want=%v", inv.name, failed, invOut, called, wantCalled)
					}
				}
				// 3. Unauthorized tools cannot be described, loaded, or invoked via persona_call.
				for _, forbidden := range role.unauthorized {
					if out, failed := progressiveText(t, &c, ctx, `{"name":"`+forbidden+`","describe":true}`); !failed {
						t.Errorf("unauthorized describe %s succeeded: %s", forbidden, out)
					}
					if out, failed := progressiveText(t, &c, ctx, `{"load":["`+forbidden+`"]}`); !failed {
						t.Errorf("unauthorized load %s succeeded: %s", forbidden, out)
					}
					if out, failed := progressiveText(t, &c, ctx, `{"name":"`+forbidden+`","arguments":{}}`); !failed {
						t.Errorf("unauthorized invoke %s succeeded: %s", forbidden, out)
					}
				}
				if len(called) != len(wantCalled) {
					t.Fatalf("unauthorized call reached node: got=%v want=%v", called, wantCalled)
				}
			})
		}
	}
}
