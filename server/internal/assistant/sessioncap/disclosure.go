package sessioncap

import "slices"

// Kind is what the disclosure table is keyed by: what sort of conversation lists its tools. It says what that
// conversation declares up front, never what it may call, which the role decides.
type Kind string

const (
	KindMain       Kind = "main"
	KindAssistant  Kind = "assistant"
	KindScheduled  Kind = "scheduled" // a run of a scheduled task, in a conversation of the assistant's
	KindRoom       Kind = "room"      // the assistant's conversation of a chat shared with a colleague
	KindSupervisor Kind = "supervisor"
	KindWorker     Kind = "worker"
	KindGuest      Kind = "guest"
)

// mainUpFront keeps Main's most-used tools within Antigravity's declaration budget alongside the floor and persona_call.
var mainUpFront = []string{"agent_read", "todo_get", "task_review", "agent_send", "task_plan", "agents_list", "machine_exec",
	"decision_request", "todo_list", "machines_list", "knowledge_read", "knowledge_search"}

// upFront is the disclosure table: what each kind of conversation declares after its floor, in that order. Every
// other tool it may call waits behind persona_call. A guest declares all it was granted.
var upFront = map[Kind][]string{
	KindMain: mainUpFront,
	// The owner's decisions are Main's own work: a side conversation loads them when it needs them.
	KindAssistant: slices.DeleteFunc(slices.Clone(mainUpFront), func(name string) bool {
		return name == "decision_request"
	}),
	// A patrol's tools, so that no run loads them one by one.
	KindScheduled: {"agents_list", "agent_read", "agent_send", "agent_archive", "todo_get", "task_review",
		"schedule_state_set", "knowledge_search", "knowledge_read"},
	KindSupervisor: {"agent_read", "agent_send", "todo_get", "knowledge_search", "knowledge_read"},
	// A shared chat's: what it reads and says there with, and what it needs to check something for a colleague.
	KindRoom: {"room_read", "room_send", "room_confirm", "task_plan", "task_review", "agent_send", "agent_read", "todo_get",
		"knowledge_search", "knowledge_read", "decision_request", "machines_list"},
	KindWorker: {"knowledge_search", "knowledge_read"},
}

// CoreRanks ranks the tools among names that a conversation of role and kind declares up front, from 1: the role's
// floor first, then the kind's table in its order. A guest's are all of names, in theirs.
func CoreRanks(role Role, kind Kind, names []string) map[string]int {
	ranks, _ := Policy{base: RoleCapabilityProfile{ID: role}}.Ranks(kind, names, nil)
	return ranks
}

// Ranks are CoreRanks with the owner's tool policy over the table: the floor, the tools it names eager in its order,
// the kind's table without those it keeps behind persona_call, then those its source: and tag: selectors name eager.
// chosen says which way the owner decided (true up front, false behind persona_call), the floor aside. tags are what a
// selector matches a name by; nil while the policy says nothing.
func (p Policy) Ranks(kind Kind, names []string, tags func(string) []string) (ranks map[string]int, chosen map[string]bool) {
	role := p.base.ID
	var named, selected []string
	if tags != nil {
		chosen = map[string]bool{}
		for _, name := range names {
			labels := tags(name)
			if verdict := p.owner.disclosed(name, labels); verdict != 0 && !onFloor(role, name) {
				chosen[name] = verdict > 0
			} else if slices.Contains(labels, "mcp") {
				chosen[name] = false
			}
		}
		for k := p.owner; k != nil; k = k.under {
			for _, name := range k.Eager {
				if chosen[name] {
					named = append(named, name)
				}
			}
		}
		for _, name := range names {
			if chosen[name] {
				selected = append(selected, name)
			}
		}
	}
	table := upFront[kind]
	if kind == KindGuest {
		table = names
	}
	order := slices.Concat(floor[role], named, table, selected)
	ranks = make(map[string]int, len(order))
	for _, name := range order {
		if up, decided := chosen[name]; decided && !up {
			continue
		}
		if ranks[name] == 0 && slices.Contains(names, name) {
			ranks[name] = len(ranks) + 1
		}
	}
	return ranks, chosen
}
