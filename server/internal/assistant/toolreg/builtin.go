package toolreg

import (
	"github.com/shannon0321/jarvis/server/internal/toolpriority"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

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
		providers = append(providers, p)
	}
	return providers
}

func builtins() []ToolManifest {
	assistant := func(domain, channel, name string, guide, mutates bool, tags ...string) ToolManifest {
		return ToolManifest{
			Name: name, SchemaName: name, Domain: domain, CapabilitiesTag: append([]string{"assistant", domain}, tags...),
			TargetChannel: channel, CoreRankHint: toolpriority.Rank(name), WorkGuide: guide && !toolpriority.Direct(name), MutatesExternal: mutates,
		}
	}
	out := []ToolManifest{
		assistant("schedule", "schedule", "schedule_followup", false, true),
		assistant("schedule", "schedule", "schedule_update", false, true),
		assistant("schedule", "schedule", "schedule_state_set", false, false),
		assistant("schedule", "schedule", "schedule_cancel", false, false),
		assistant("schedule", "schedule", "list_followups", false, false),
		assistant("machines", "", "machines_list", true, false),
		assistant("machines", "", "machine_redeploy", false, true),
		assistant("machines", "", "machine_exec", false, true),
		assistant("agents", "", "agents_list", false, false),
		assistant("agents", "", "agent_read", true, false, "agents:scoped_read"),
		assistant("agents", "", "agent_send", true, true, "agents:scoped_send"),
		assistant("agents", "", "agent_archive", true, true),
		assistant("interactions", "supervision", "interaction_answer", false, true),
		assistant("interactions", "supervision", "ask_escalate", false, true),
		assistant("settings", "", "persona_settings", false, true),
		assistant("tasks", "supervision", "task_plan", true, true, "orchestration:plan"),
		assistant("tasks", "supervision", "task_review", true, true, "supervision:review"),
		assistant("todo", "", "todo_list", true, false, "todo:read"),
		assistant("todo", "", "todo_get", true, false, "todo:read"),
		assistant("todo", "", "todo_create", true, false, "todo:write"),
		assistant("todo", "", "todo_update", true, false, "todo:write"),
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
		out = append(out, ToolManifest{Name: name, SchemaName: name, Domain: "conditions", CapabilitiesTag: []string{"conditions"}})
	}
	for _, name := range assistantwire.InboxTools {
		out = append(out, ToolManifest{Name: name, SchemaName: name, Domain: "inbox", CapabilitiesTag: []string{"inbox"}})
	}
	for _, name := range assistantwire.DecisionTools {
		out = append(out, ToolManifest{Name: name, SchemaName: name, Domain: "decisions", CapabilitiesTag: []string{"decisions"},
			CoreRankHint: toolpriority.Rank(name), MutatesExternal: name == "decision_complete"})
	}
	// The assistant's own (its profile includes "decisions:request"): never the workers' (they include "decisions") nor a
	// supervisor's (its list is explicit).
	for _, name := range assistantwire.DecisionRequestTools {
		out = append(out, ToolManifest{Name: name, SchemaName: name, Domain: "decisions", CapabilitiesTag: []string{"decisions:request"},
			CoreRankHint: toolpriority.Rank(name)})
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

// AssistantNames and CoreNames also feed existing prompt checks and adaptive ranking.
func AssistantNames() []string {
	var names []string
	for _, m := range builtins() {
		if slices.Contains(m.CapabilitiesTag, "assistant") {
			names = append(names, m.Name)
		}
	}
	return names
}

func CoreNames() []string {
	specs := builtins()
	slices.SortFunc(specs, func(a, b ToolManifest) int { return a.CoreRankHint - b.CoreRankHint })
	var names []string
	for _, m := range specs {
		if m.CoreRankHint > 0 {
			names = append(names, m.Name)
		}
	}
	return names
}
