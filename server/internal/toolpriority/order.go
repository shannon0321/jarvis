// Package toolpriority orders tools already authorized by the Manager.
package toolpriority

import "slices"

// Main is the assistant conversation's static core list, the most called first. The planning tools at its end are
// the ones a main conversation reaches for after every compaction or new context; declaring them up front saves the
// persona_call load round they cost otherwise. The MainOnly tools after them are core for the main conversation alone.
func Main() []string {
	return []string{"agent_read", "agents_list", "todo_get", "machine_exec", "task_review", "task_plan", "agent_send", "machines_list", "todo_update",
		"todo_list", "todo_create", "list_followups", "decision_request", "decision_get", "decision_complete", "persona_settings"}
}

func Rank(name string) int { return slices.Index(Main(), name) + 1 }

func Lazy(name string) bool { return name == "machine_redeploy" }

// Planning tools stay core under adaptive ranking whatever their counts in the window: a quiet month must not push
// them back behind persona_call. Like Direct, it never grants a tool.
func Planning(name string) bool {
	switch name {
	case "task_plan", "todo_list", "todo_create", "list_followups":
		return true
	}
	return false
}

// MainOnly tools are core for the main conversation alone, whatever their counts in the window: the owner's decisions
// and Persona's settings are its own work there, and elsewhere they stay behind persona_call. It never grants a tool.
func MainOnly(name string) bool {
	switch name {
	case "decision_request", "decision_get", "decision_complete", "persona_settings":
		return true
	}
	return false
}

// Direct applies to the role's own list. It never grants a tool.
func Direct(name string) bool {
	switch name {
	case "agents_list", "machines_list", "todo_update", "task_review", "interaction_answer", "ask_escalate", "report_to_supervisor":
		return true
	}
	return false
}
