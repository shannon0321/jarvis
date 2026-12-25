package sessioncap

import (
	"encoding/json"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type Role string

const (
	Main       Role = "main"
	Assistant  Role = "assistant"
	Supervisor Role = "supervisor"
	Worker     Role = "worker"
	Guest      Role = "guest"
)

// RoleCapabilityProfile selects tools without changing the caller's underlying authority.
type RoleCapabilityProfile struct {
	ID               Role                       `json:"id"`
	Extends          Role                       `json:"extends,omitempty"`
	IncludeTags      []string                   `json:"include_tags,omitempty"`
	AllowTools       []string                   `json:"allow_tools,omitempty"`
	EagerTools       []string                   `json:"-"`
	DenyTools        []string                   `json:"deny_tools,omitempty"`
	SchemaOverrides  map[string]json.RawMessage `json:"schema_overrides,omitempty"`
	InteractionRoute InteractionRoute           `json:"interaction_routing,omitzero"`
	AllowOnWorkNode  *bool                      `json:"allow_on_work_node,omitempty"`
}

type InteractionRoute struct {
	OwnQuestions             string `json:"own_questions,omitempty"`
	WorkerQuestions          string `json:"worker_questions,omitempty"`
	EscalationTimeoutSeconds int    `json:"escalation_timeout_seconds,omitempty"`
}

const (
	OwnerDirect     = "owner_direct"
	SupervisorFirst = "supervisor_first"
)

type RoleToolProfile = RoleCapabilityProfile

func SupervisorProfile() RoleToolProfile {
	off := false
	return RoleToolProfile{
		ID:          Supervisor,
		IncludeTags: []string{"knowledge"},
		AllowTools:  slices.Concat(assistantwire.ManagedSupervisorTools(), []string{"machine_exec", "machines_list"}, assistantwire.ConditionTools, assistantwire.DecisionTools),
		EagerTools:  assistantwire.ManagedSupervisorTools(),
		SchemaOverrides: map[string]json.RawMessage{
			"agent_read":           json.RawMessage(`"leader_agent_read"`),
			"ask_escalate":         json.RawMessage(`"leader_ask_escalate"`), // Main's queueing of open questions is not theirs
			"agent_send":           json.RawMessage(`"leader_agent_send"`),
			"report_to_supervisor": json.RawMessage(`"leader_report_to_supervisor"`),
			"machine_exec":         json.RawMessage(`"leader_machine_exec"`),
		},
		AllowOnWorkNode:  &off,
		InteractionRoute: InteractionRoute{OwnQuestions: SupervisorFirst, WorkerQuestions: "self_first_then_main"},
	}
}

func builtin(role Role) RoleCapabilityProfile {
	switch role {
	case Main:
		p := builtin(Assistant)
		p.ID = Main
		p.IncludeTags = append(slices.Clone(p.IncludeTags), "rollover")
		p.SchemaOverrides = map[string]json.RawMessage{"persona_settings": json.RawMessage(`"main_persona_settings"`),
			// Only Main writes the owner's rules, so only its declarations carry their arguments.
			"knowledge_patch": json.RawMessage(`"main_knowledge_patch"`), "knowledge_create": json.RawMessage(`"main_knowledge_create"`)}
		return p
	case Assistant:
		return RoleCapabilityProfile{ID: role, IncludeTags: []string{"assistant", "knowledge", "extension:assistant", "extension:shared", "secret", "conditions", "decisions", "decisions:request", "inbox", "a2a"}}
	case Supervisor:
		return SupervisorProfile()
	case Worker:
		on := true
		return RoleCapabilityProfile{ID: role, IncludeTags: []string{"worker", "knowledge", "extension:shared", "a2a", "secret", "conditions", "decisions"},
			AllowOnWorkNode: &on}
	case Guest:
		return RoleCapabilityProfile{ID: role, IncludeTags: []string{"extension:guest"}}
	}
	return RoleCapabilityProfile{}
}

func (p RoleCapabilityProfile) Direct(name string) bool { return slices.Contains(p.AllowTools, name) }

func (p RoleCapabilityProfile) Tools() []proto.Tool {
	tools := make([]proto.Tool, 0, len(p.AllowTools))
	for _, name := range p.AllowTools {
		schema := name
		override := p.SchemaOverrides[name]
		if len(override) > 0 && override[0] == '"' {
			_ = json.Unmarshal(override, &schema)
		}
		spec := prompts.Tool(schema)
		if len(override) > 0 && override[0] == '{' {
			spec.InputSchema = override
		}
		deferLoading := len(p.EagerTools) > 0 && !slices.Contains(p.EagerTools, name)
		tools = append(tools, proto.Tool{Name: name, Description: spec.Description, InputSchema: spec.InputSchema, DeferLoading: deferLoading})
	}
	return tools
}

// RoleEager returns the eager-tool predicate for a non-assistant role. Authorized tools
// outside this set stay behind persona_call by default without changing role authority.
func RoleEager(role Role) func(string) bool {
	switch role {
	case Supervisor:
		eager := SupervisorProfile().EagerTools
		return func(name string) bool { return slices.Contains(eager, name) }
	case Worker:
		return func(name string) bool { return slices.Contains(assistantwire.AgentToolNames, name) }
	default:
		return nil
	}
}

// Policy layers explicitly selected custom profiles over the verified built-in role. The built-in
// profile is the authority ceiling, and restrictions inherited from any parent still apply.
type Policy struct {
	base    RoleCapabilityProfile
	layers  []RoleCapabilityProfile
	guest   []string
	skipped error
}

// Skipped says which role profiles could not be applied and so were left out, nil when all were.
func (p Policy) Skipped() error { return p.skipped }

func Builtin(role Role, guest []string) Policy { return Policy{base: builtin(role), guest: guest} }

// ReadAccess binds receipts to the effective role and its restrictions.
func (p Policy) ReadAccess() any { return []any{p.base.ID, p.layers, p.guest} }

func (p Policy) Role() Role      { return p.base.ID }
func (p Policy) Custom() bool    { return len(p.layers) > 0 }
func (p Policy) Order() []string { return p.base.AllowTools }

func (p Policy) QuestionRoute() string {
	for i := len(p.layers) - 1; i >= 0; i-- {
		route := p.layers[i].InteractionRoute.OwnQuestions
		if route == "" && p.Role() == Worker {
			route = p.layers[i].InteractionRoute.WorkerQuestions
		}
		if route == OwnerDirect || route == SupervisorFirst {
			return route
		}
	}
	return p.base.InteractionRoute.OwnQuestions
}

func (p Policy) Select(name string, tags []string, workNode bool) (template string, schema json.RawMessage, allowed bool) {
	if !p.base.selected(name, tags, workNode) || p.base.ID == Guest && !slices.Contains(p.guest, name) {
		return "", nil, false
	}
	if override := p.base.SchemaOverrides[name]; len(override) > 0 {
		_ = json.Unmarshal(override, &template)
	}
	if onFloor(p.base.ID, name) {
		return template, nil, true
	}
	for _, layer := range p.layers {
		if !layer.selected(name, tags, workNode) {
			return "", nil, false
		}
		if override := layer.SchemaOverrides[name]; len(override) > 0 {
			schema = override
		}
	}
	return template, schema, true
}

func (p RoleCapabilityProfile) selected(name string, tags []string, workNode bool) bool {
	if slices.Contains(p.DenyTools, name) || workNode && p.AllowOnWorkNode != nil && !*p.AllowOnWorkNode {
		return false
	}
	if p.Extends != "" && len(p.AllowTools) == 0 && len(p.IncludeTags) == 0 {
		return true
	}
	return p.Direct(name) || slices.ContainsFunc(tags, func(tag string) bool { return slices.Contains(p.IncludeTags, tag) })
}
