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

// The Manager's list under an owner's tool policy, relayed by the node as it is: the client declares what the policy
// says to Claude and Antigravity, keeps the floor, and says why a disabled tool is not there. An older client, which
// reads no disabled list, only says it is unavailable.
func TestPersonaCallSaysTheOwnerDisabledATool(t *testing.T) {
	registry := toolreg.New(toolreg.BuiltinProviders(nil)...)
	policy := sessioncap.Builtin(sessioncap.Main, nil).Under(&sessioncap.KindPolicy{
		Deny: []string{"agent_archive", "persona_settings"}, Lazy: []string{"agent_read"}, Eager: []string{"schedule_followup"}})
	session := toolreg.Session{Policy: policy, Knowledge: true}
	tools := registry.Catalog(session, nil)
	names := make([]string, len(tools))
	for i, tool := range tools {
		names[i] = tool.Name
	}
	ranks, chosen := policy.Ranks(sessioncap.KindMain, names, registry.Tags)
	tools = toolreg.MarkLoading(tools, toolreg.Loading{Ranks: ranks, Chosen: chosen})
	manager := proto.MCPToolsSnapshot{Tools: tools, Assistant: new(true), Disabled: registry.DisabledNames(session)}
	if !slices.Equal(manager.Disabled, []string{"agent_archive"}) {
		t.Fatalf("disabled %v", manager.Disabled)
	}
	for _, older := range []bool{false, true} {
		for _, agy := range []bool{false, true} {
			fakeNode(t, func(int) ([]byte, error) {
				relayed := manager
				if older {
					relayed.Disabled = nil
				}
				return json.Marshal(relayed)
			})
			ctx := t.Context()
			if agy {
				ctx = context.WithValue(ctx, agyGatewayKey{}, func() (string, error) { return "test-ticket", nil })
			}
			var c progressiveCatalog
			declared := toolNames(progressiveList(t, &c, ctx))
			if slices.Contains(declared, "agent_archive") || slices.Contains(declared, "agent_read") ||
				!slices.Contains(declared, "persona_settings") || !slices.Contains(declared, "schedule_followup") {
				t.Fatalf("older %v agy %v: declared %v", older, agy, declared)
			}
			if agy && declared[0] != "persona_settings" || !slices.Contains(declared, prompts.PersonaCall) {
				t.Fatalf("older %v agy %v: the floor moved: %v", older, agy, declared)
			}
			want := "agent_archive is disabled by the owner's tool policy"
			if older {
				want = "This tool is unavailable in the current session: agent_archive"
			}
			if out, isErr := progressiveText(t, &c, ctx, `{"name":"agent_archive","arguments":{}}`); !isErr || out != want {
				t.Errorf("older %v agy %v: persona_call says %q", older, agy, out)
			}
			out, _ := progressiveText(t, &c, ctx, `{"load":["agent_archive","agent_read"]}`)
			if older != !strings.Contains(out, "disabled by the owner's tool policy") || !strings.Contains(out, "agent_read") {
				t.Errorf("older %v agy %v: load says %q", older, agy, out)
			}
		}
	}
}

// An owner who puts fifty large tools up front still leaves the floor declared to Antigravity: it ranks first.
func TestAgyFloorFitsUnderAnEagerPolicy(t *testing.T) {
	registry := toolreg.New(toolreg.BuiltinProviders(nil)...)
	var extra []proto.Tool
	for i := range 50 {
		extra = append(extra, bigTool(fmt.Sprintf("demo_tool_%02d", i), 0, 3000))
	}
	for _, kind := range []sessioncap.Kind{sessioncap.KindMain, sessioncap.KindSupervisor, sessioncap.KindWorker} {
		var names []string
		tags := func(name string) []string {
			if strings.HasPrefix(name, "demo_tool_") {
				return []string{"source:demo"}
			}
			return registry.Tags(name)
		}
		policy := sessioncap.Builtin(kind.Role(), nil).Under(&sessioncap.KindPolicy{Eager: []string{"source:demo"}, Lazy: []string{"tag:read"}})
		tools := append(registry.Catalog(toolreg.Session{Policy: policy, Knowledge: true}, nil), extra...)
		for _, tool := range tools {
			names = append(names, tool.Name)
		}
		ranks, chosen := policy.Ranks(kind, names, tags)
		tools = toolreg.MarkLoading(tools, toolreg.Loading{Ranks: ranks, Chosen: chosen})
		declared := Declared(proto.MCPToolsSnapshot{Tools: tools, Assistant: new(kind == sessioncap.KindMain)}, true)
		floor := map[sessioncap.Kind][]string{sessioncap.KindMain: {"persona_settings", "tool_info"},
			sessioncap.KindSupervisor: {"task_review", "report_to_supervisor", "ask_escalate", "interaction_answer", "tool_info"},
			sessioncap.KindWorker:     {"report_to_supervisor", "tool_info"}}[kind]
		if len(declared) < len(floor) || !slices.Equal(declared[:len(floor)], floor) || !slices.Contains(declared, prompts.PersonaCall) ||
			!slices.ContainsFunc(tools, func(t proto.Tool) bool { return !t.DeferLoading && !slices.Contains(declared, t.Name) }) {
			t.Fatalf("%s: %v", kind, declared)
		}
		if body, _ := json.Marshal(clientList(t, tools, kind == sessioncap.KindMain, true)); len(body) > toolpriority.AgyDeclareBytes {
			t.Fatalf("%s: %d bytes", kind, len(body))
		}
	}
}
