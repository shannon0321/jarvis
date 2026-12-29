package toolreg

import (
	"slices"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

type builtinProvider struct{ provider }

// BuiltinProviders registers fixed tools in their historical catalog order. Each domain uses the
// same call adapter for its tools, regardless of the runtime that discovered or invoked them.
func BuiltinProviders(invoke func(ToolManifest) Handler) []ToolProvider {
	specs := builtins()
	providers := make([]ToolProvider, 0, len(specs))
	for _, m := range specs {
		p := provider{manifests: []ToolManifest{m}}
		if invoke != nil {
			p.invoke = invoke(m)
		}
		providers = append(providers, builtinProvider{p})
	}
	return providers
}

// builtins are the manager's own tools. MutatesExternal is whether a call changes something (the owner's tool policy
// selects the others as tag:read).
func builtins() []ToolManifest {
	assistant := func(domain, channel, name string, mutates bool, tags ...string) ToolManifest {
		return ToolManifest{
			Name: name, SchemaName: name, Domain: domain, CapabilitiesTag: append([]string{"assistant", domain}, tags...),
			TargetChannel: channel, MutatesExternal: mutates,
		}
	}
	out := []ToolManifest{
		assistant("schedule", "schedule", "schedule_followup", true),
		assistant("schedule", "schedule", "schedule_update", true),
		assistant("schedule", "schedule", "schedule_state_set", true),
		assistant("schedule", "schedule", "schedule_cancel", true),
		assistant("schedule", "schedule", "list_followups", false),
		assistant("machines", "", "machines_list", false),
		assistant("machines", "", "machine_redeploy", true),
		assistant("machines", "", "machine_exec", true),
		assistant("agents", "", "agents_list", false),
		assistant("agents", "", "agent_read", false, "agents:scoped_read"),
		assistant("agents", "", "agent_send", true, "agents:scoped_send"),
		assistant("agents", "", "agent_archive", true),
		assistant("interactions", "supervision", "interaction_answer", true),
		assistant("interactions", "supervision", "ask_escalate", true),
		assistant("settings", "", "persona_settings", true),
		assistant("tasks", "supervision", "task_plan", true, "orchestration:plan"),
		assistant("tasks", "supervision", "task_review", true, "supervision:review"),
		assistant("todo", "", "todo_list", false, "todo:read"),
		assistant("todo", "", "todo_get", false, "todo:read"),
		assistant("todo", "", "todo_create", true, "todo:write"),
		assistant("todo", "", "todo_update", true, "todo:write"),
		{Name: prompts.ToolInfo, SchemaName: prompts.ToolInfo, Domain: "tooldocs",
			CapabilitiesTag: []string{"tooldocs"}, AllowWorkNode: true, MutatesExternal: false},
		{Name: "report_to_supervisor", SchemaName: "report_to_supervisor", Domain: "supervision", TargetChannel: "supervision",
			CapabilitiesTag: []string{"worker", "supervision:report"}, AllowWorkNode: true, MutatesExternal: true},
		// secret_store is called by the approved local CLI and deliberately has no MCP declaration.
		{Name: "secret_store", Domain: "secrets", CapabilitiesTag: []string{"secret"}, MutatesExternal: true},
		{Name: "session_rollover", SchemaName: "session_rollover", Domain: "rollover", CapabilitiesTag: []string{"rollover"}, MutatesExternal: true},
	}
	for _, name := range prompts.KnowledgeTools {
		out = append(out, ToolManifest{Name: name, SchemaName: name, Domain: "knowledge", CapabilitiesTag: []string{"knowledge"}, MutatesExternal: name == "knowledge_patch" || name == "knowledge_create"})
	}
	for _, name := range assistantwire.ConditionTools {
		out = append(out, ToolManifest{Name: name, SchemaName: name, Domain: "conditions", CapabilitiesTag: []string{"conditions"},
			MutatesExternal: name != "watch_list" && name != "lease_list"})
	}
	for _, name := range assistantwire.InboxTools {
		out = append(out, ToolManifest{Name: name, SchemaName: name, Domain: "inbox", CapabilitiesTag: []string{"inbox"},
			MutatesExternal: name == "inbox_mark"})
	}
	// The chats shared with a colleague: the assistant's own (its profile includes "rooms"), never an Agent's.
	for _, name := range assistantwire.RoomTools {
		out = append(out, ToolManifest{Name: name, SchemaName: name, Domain: "rooms", CapabilitiesTag: []string{"rooms"},
			MutatesExternal: name != assistantwire.RoomReadTool})
	}
	for _, name := range assistantwire.DecisionTools {
		out = append(out, ToolManifest{Name: name, SchemaName: name, Domain: "decisions", CapabilitiesTag: []string{"decisions"},
			MutatesExternal: name == "decision_complete"})
	}
	// The assistant's own (its profile includes "decisions:request"): never the workers' (they include "decisions") nor a
	// supervisor's (its list is explicit).
	for _, name := range assistantwire.DecisionRequestTools {
		out = append(out, ToolManifest{Name: name, SchemaName: name, Domain: "decisions", CapabilitiesTag: []string{"decisions:request"},
			MutatesExternal: true})
	}
	for _, name := range assistantwire.A2AToolNames {
		tags := []string{"a2a"}
		if name == "a2a_create" {
			tags = append(tags, "a2a:spawn")
		}
		out = append(out, ToolManifest{
			Name: name, Domain: "a2a", SchemaName: name, TargetChannel: "a2a", CapabilitiesTag: tags,
			MutatesExternal: name == "a2a_create" || name == "a2a_send",
		})
	}
	return out
}

var builtinNames = sync.OnceValue(func() map[string]bool {
	set := make(map[string]bool)
	for _, m := range builtins() {
		set[m.Name] = true
	}
	return set
})

// Builtin is whether name is one of the manager's own tools, not an extension's or an MCP source's.
func Builtin(name string) bool {
	return builtinNames()[name]
}

// AssistantNames are the tools only assistant conversations get; prompt checks read them.
func AssistantNames() []string {
	var names []string
	for _, m := range builtins() {
		if slices.Contains(m.CapabilitiesTag, "assistant") {
			names = append(names, m.Name)
		}
	}
	return names
}
