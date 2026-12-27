package sessioncap

import "slices"

// floor is what a role keeps whatever role is layered over it: the tools it reports, escalates, answers and changes
// settings with. A layer neither takes them away, on a work computer either, nor rewrites their arguments. The
// built-in profile still decides whether the role has them at all.
var floor = map[Role][]string{
	Main:       {"persona_settings", "tool_info"},
	Assistant:  {"tool_info"},
	Supervisor: {"task_review", "report_to_supervisor", "ask_escalate", "interaction_answer", "tool_info"},
	Worker:     {"report_to_supervisor", "tool_info"},
}

func onFloor(role Role, name string) bool { return slices.Contains(floor[role], name) }

// Floor says whether name is a tool of the role's floor: no policy takes it away or asks about it, and no user hook
// holds it back.
func (p Policy) Floor(name string) bool { return onFloor(p.base.ID, name) }
