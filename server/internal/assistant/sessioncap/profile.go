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
		IncludeTags: []string{"knowledge", "tooldocs"},
		AllowTools:  slices.Concat(assistantwire.ManagedSupervisorTools(), []string{prompts.ToolInfo, "machine_exec", "machines_list"}, assistantwire.ConditionTools, assistantwire.DecisionTools),
		SchemaOverrides: map[string]json.RawMessage{
			"agent_read":           json.RawMessage(`"leader_agent_read"`),
			"ask_escalate":         json.RawMessage(`"leader_ask_escalate"`), // A supervisor reports to Main and retains the card.
			"task_review":          json.RawMessage(`"leader_task_review"`),  // nor is closing a task unmet, or granting more rework rounds
			"agent_send":           json.RawMessage(`"leader_agent_send"`),
			"report_to_supervisor": json.RawMessage(`"leader_report_to_supervisor"`),
			"machine_exec":         json.RawMessage(`"leader_machine_exec"`),
			"task_plan":            json.RawMessage(`"leader_task_plan"`),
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
		return RoleCapabilityProfile{ID: role, IncludeTags: []string{"assistant", "knowledge", "tooldocs", "extension:assistant", "extension:shared", "secret", "conditions", "decisions", "decisions:request", "inbox", "a2a", "rooms"}}
	case Supervisor:
		return SupervisorProfile()
	case Worker:
		on := true
		return RoleCapabilityProfile{ID: role, IncludeTags: []string{"worker", "knowledge", "tooldocs", "extension:shared", "a2a", "secret", "conditions", "decisions"},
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
		tools = append(tools, proto.Tool{Name: name, Description: spec.Description, InputSchema: spec.InputSchema})
	}
	return tools
}

// Policy layers the owner's tool policy and explicitly selected custom profiles over the verified built-in role.
// The built-in profile and the owner's policy are the authority ceiling, and restrictions inherited from any parent
// still apply.
type Policy struct {
	kind    Kind
	base    RoleCapabilityProfile
	layers  []RoleCapabilityProfile
	guest   []string
	owner   *KindPolicy
	skipped error
}

// Skipped says which role profiles could not be applied and so were left out, nil when all were.
func (p Policy) Skipped() error { return p.skipped }

func Builtin(role Role, guest []string) Policy {
	return Policy{kind: Kind(role), base: builtin(role), guest: guest}
}

// Under lays the owner's tool policy for the conversation's kind over the profile.
func (p Policy) Under(owner *KindPolicy) Policy { p.owner = owner; return p }

// Owner is what the owner's tool policy says of this conversation, nil when nothing.
func (p Policy) Owner() *KindPolicy { return p.owner }

// ReadAccess binds receipts to the effective role and its restrictions.
func (p Policy) ReadAccess() any {
	if p.owner != nil && p.owner.under != nil {
		return []any{p.base.ID, p.layers, p.guest, p.owner, p.owner.under}
	}
	if p.owner != nil {
		return []any{p.base.ID, p.layers, p.guest, p.owner}
	}
	return []any{p.base.ID, p.layers, p.guest}
}

func (p Policy) Role() Role      { return p.base.ID }
func (p Policy) Custom() bool    { return len(p.layers) > 0 }
func (p Policy) Order() []string { return p.base.AllowTools }

// Widens: the owner's tool policy allows something beyond the role.
func (p Policy) Widens() bool { return p.owner.widens() }

// Disabled: the owner's tool policy, and nothing else, keeps name from this conversation.
func (p Policy) Disabled(name string, tags []string, workNode bool) bool {
	if p.owner.eligible(name, tags) >= 0 {
		return false
	}
	_, _, kept := p.Select(name, tags, workNode)
	_, _, without := p.Under(nil).Select(name, tags, workNode)
	return !kept && without
}

// Asks: a call of name waits for the owner's card first. A floor tool never does: the control plane must not stall.
func (p Policy) Asks(name string, tags []string) bool {
	if onFloor(p.base.ID, name) {
		return false
	}
	switch p.owner.Approval(name, tags) {
	case ApprovalAsk:
		return true
	case ApprovalAllowExec:
		return false
	default:
		return slices.Contains(tags, "mcp") && !slices.Contains(tags, "tag:read")
	}
}

// grants says the owner's policy may add a tool to this role: a role there is, off a work computer the role may not be
// on, and for a supervisor only scoped planning among the assistant's own tools.
func (p Policy) grants(tags []string, workNode bool) bool {
	return p.base.ID != "" && !(workNode && p.base.AllowOnWorkNode != nil && !*p.base.AllowOnWorkNode) &&
		!(p.base.ID == Supervisor && slices.Contains(tags, "assistant") && !slices.Contains(tags, "orchestration:plan"))
}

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

// ForKind distinguishes a shared chat from another assistant conversation.
func (p Policy) ForKind(k Kind) Policy { p.kind = k; return p }

// Select is base + the owner's allow − deny ∪ floor, then the custom layers, under the ceilings: a guest's grant and
// a work computer hold whatever the owner allows.
func (p Policy) Select(name string, tags []string, workNode bool) (template string, schema json.RawMessage, allowed bool) {
	if !p.kind.Allows(name) {
		return "", nil, false
	}
	own := p.base.selected(name, tags, workNode)
	verdict := p.owner.eligible(name, tags)
	if slices.Contains(tags, "mcp") {
		builtin := slices.Contains(tags, "source_builtin") && p.base.ID != Guest && p.grants(tags, workNode)
		if !builtin && !p.owner.admitsBrokered(name, tags) {
			return "", nil, false
		}
		own = builtin
	}
	if p.base.ID == Guest && !p.guestMay(name, tags) || !own && (verdict <= 0 || !p.grants(tags, workNode)) {
		return "", nil, false
	}
	if override := p.base.SchemaOverrides[name]; len(override) > 0 {
		_ = json.Unmarshal(override, &template)
	}
	if own && onFloor(p.base.ID, name) {
		return template, nil, true
	}
	if verdict < 0 {
		return "", nil, false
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

// guestMay: a guest keeps to its grant. A role derived from guest has none from elsewhere: its allow lists are it.
func (p Policy) guestMay(name string, tags []string) bool {
	if p.owner != nil && p.owner.Extends == KindGuest {
		return closeness(p.owner.Allow, name, tags) > 0
	}
	return slices.Contains(p.guest, name)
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

func InboxRole(role string) bool { return role == "inbox:worker" || role == "inbox:read_only" }

// InboxWorker keeps the owner's Worker restrictions and limits this session to the items
// the Inbox assigned it, knowledge reads, and an explicit report.
func (p Policy) InboxWorker(readOnly bool) Policy {
	allowed := []string{"knowledge_read", "knowledge_search", "tool_info", "report_to_supervisor", "inbox_get"}
	if !readOnly {
		allowed = append(allowed, "inbox_mark")
	}
	p.base.AllowTools = allowed
	p.base.IncludeTags = nil
	p.layers = append(p.layers, RoleCapabilityProfile{AllowTools: allowed})
	return p
}
