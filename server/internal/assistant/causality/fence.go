package causality

import (
	"encoding/json"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
)

// Fence decides whether the final Manager invocation requires one live owner
// approval. Broker and extension effects come from the Manager's registry.
func Fence(c hookwire.CausalContext, name string, args json.RawMessage, mutates, ownerReachable bool) hookwire.Action {
	if c.Trust != hookwire.TrustExternalUntrusted {
		return hookwire.Pass
	}
	switch name {
	case "report_to_supervisor", "ask_escalate", "interaction_answer", "task_review", "persona_call",
		"task_plan", "agent_send", "a2a_send", "a2a_create", "todo_create", "todo_update":
		return hookwire.Pass
	case "persona_settings":
		var a struct{ Action string }
		if json.Unmarshal(args, &a) == nil {
			switch a.Action {
			case "list", "describe", "get":
				return hookwire.Pass
			}
		}
	case "machine_exec", "machine_redeploy", "channel_send":
	default:
		if !mutates {
			return hookwire.Pass
		}
	}
	if ownerReachable {
		return hookwire.AskOwner
	}
	return hookwire.Deny
}
