// Package hookwire defines the versioned lifecycle hook protocol.
package hookwire

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/sdk/go/wire"
	"github.com/shannon0321/jarvis/server/internal/extwire"
)

const SchemaVersion = "persona.hook.v1"

const (
	NodeRelayV1 = "node_lifecycle_hooks_v1"
	// ManagerMCPHooksV1, among the manager's node features: the manager runs PreToolCall and PostToolCall for calls of
	// Persona's own tools, so a node runs only its built-in gates for them.
	ManagerMCPHooksV1 = "manager_mcp_hooks_v1"
	MethodRules       = "hooks.rules_v1"
	MethodCall        = "hooks.call_v1"
	MethodEmit        = "hooks.emit_v1"
)

// ContinueLimit is how many times hooks may keep one turn going before it ends, saying so.
const ContinueLimit = 3

// HookEnv is set on a hook's command: a call to Persona's tools from a process that carries it is refused with
// HookRefusal, so a hook cannot start work that runs the hook again.
const (
	HookEnv     = "PERSONA_HOOK"
	HookRefusal = "A hook command may not call Persona's tools (PERSONA_HOOK=1): nothing ran."
)

type Plane string

const (
	Node    Plane = wire.LifecycleHookPlaneNode
	Manager Plane = wire.LifecycleHookPlaneManager
)

type Event string

const (
	SessionStart         Event = wire.LifecycleHookEventSessionStart
	UserInputSubmit      Event = wire.LifecycleHookEventUserInputSubmit
	TurnStart            Event = wire.LifecycleHookEventTurnStart
	PreToolCall          Event = wire.LifecycleHookEventPreToolCall
	PostToolCall         Event = wire.LifecycleHookEventPostToolCall
	InteractionRequested Event = wire.LifecycleHookEventInteractionRequested
	TurnEnd              Event = wire.LifecycleHookEventTurnEnd
	SessionIdle          Event = wire.LifecycleHookEventSessionIdle
	TaskPlanned          Event = wire.LifecycleHookEventTaskPlanned
	TaskSignalRaised     Event = wire.LifecycleHookEventTaskSignalRaised
	TaskReviewed         Event = wire.LifecycleHookEventTaskReviewed
	OwnerEscalated       Event = wire.LifecycleHookEventOwnerEscalated
	// InboxReceived is a new version of an item on its way into the Inbox, its payload the item as a rule sees it.
	InboxReceived Event = wire.LifecycleHookEventInboxReceived
	// ChannelReceived is the owner's message from a chat app on its way into a conversation, ChannelSend a message to a
	// chat app on its way out. Their payload is ChannelPayload.
	ChannelReceived Event = wire.LifecycleHookEventChannelReceived
	ChannelSend     Event = wire.LifecycleHookEventChannelSend
)

// Channel says whether the event is a chat channel's.
func (e Event) Channel() bool { return e == ChannelReceived || e == ChannelSend }

// ChannelPayload is the payload of ChannelReceived and ChannelSend, with secrets left out of its text and chat.
type ChannelPayload struct {
	ChannelID   string `json:"channel_id"`
	ChannelKind string `json:"channel_kind"`          // im or mention
	Kind        string `json:"kind,omitempty"`        // ChannelSend's: answer, note, ask or push
	Chat        string `json:"chat,omitempty"`        // ChannelReceived's: the chat a mention channel was asked in
	Text        string `json:"text"`                  // the message, all of it before it is split into parts
	Attachments int    `json:"attachments,omitempty"` // ChannelReceived's: the pictures and files that came with it
}

// ChannelTransform is the one rule for a rewritten channel message, and returns its text: the whole payload again with
// nothing but another text. A message with words keeps some: deny refuses one.
func ChannelTransform(p ChannelPayload, raw json.RawMessage) (string, bool) {
	var next ChannelPayload
	if json.Unmarshal(raw, &next) != nil || strings.TrimSpace(next.Text) == "" && p.Text != "" {
		return "", false
	}
	text := next.Text
	next.Text = p.Text
	return text, next == p
}

// InboxFiling is the transform_payload of an InboxReceived rule: file the item, set its tier (action, fyi or noise),
// say why. A key left out leaves that as it is.
type InboxFiling struct {
	CooldownMS int    `json:"cooldown_ms,omitempty"`
	Archive    bool   `json:"archive,omitempty"`
	Tier       string `json:"tier,omitempty"`
	Note       string `json:"note,omitempty"`
}

type Invocation struct {
	SchemaVersion string          `json:"schema_version"`
	InvocationID  string          `json:"invocation_id"`
	Plane         Plane           `json:"plane"`
	Event         Event           `json:"event"`
	Timestamp     time.Time       `json:"timestamp"`
	Session       SessionContext  `json:"session"`
	Causal        CausalContext   `json:"causal,omitzero"`
	Payload       json.RawMessage `json:"payload"`
}

// Trust is where the work that raised an invocation comes from.
type Trust string

const (
	TrustOwner             Trust = "owner"
	TrustInternal          Trust = "internal"
	TrustExternalUntrusted Trust = "external_untrusted"
)

// CausalContext ties an invocation to the work that raised it. DispatchGen is 0 for the owner's own work and 1 for work
// that automation created from it.
type CausalContext struct {
	RootID      string `json:"root_id,omitempty"`
	DispatchGen int    `json:"dispatch_gen"`
	Trust       Trust  `json:"trust,omitempty"`
}

type SessionContext struct {
	MachineID string `json:"machine_id,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	Role      string `json:"role,omitempty"`
	Harness   string `json:"harness,omitempty"`
	Cwd       string `json:"cwd,omitempty"`
	RepoRoot  string `json:"repo_root,omitempty"`
	Branch    string `json:"branch,omitempty"`
	TodoID    string `json:"todo_id,omitempty"`
}

type Action string

const (
	Pass             Action = "pass"
	Deny             Action = "deny"
	AskOwner         Action = "ask_owner"
	AskSupervisor    Action = "ask_supervisor"
	ContinueTurn     Action = "continue_turn"
	Suppress         Action = "suppress"
	TransformPayload Action = "transform_payload"
	InjectContext    Action = "inject_context"
	EmitMessages     Action = "emit_messages"
)

type Decision struct {
	Action           Action          `json:"action"`
	Reason           string          `json:"reason,omitempty"`
	TransformPayload json.RawMessage `json:"transform_payload,omitempty"`
	InjectContext    []Context       `json:"inject_context,omitempty"`
	EmitMessages     []Message       `json:"emit_messages,omitempty"`
}

type Context struct {
	Kind  string `json:"kind,omitempty"`
	Title string `json:"title,omitempty"`
	Text  string `json:"text"`
}

func WithContext(text string, contexts []Context) string {
	for _, context := range contexts {
		if hint := strings.TrimSpace(context.Text); hint != "" {
			text += "\n\n" + hint
		}
	}
	return text
}

type Message struct {
	Channel  string `json:"channel"`
	Kind     string `json:"kind"`
	Severity string `json:"severity,omitempty"`
	Summary  string `json:"summary"`
}

// RulesRequest and CallRequest carry the node's own hook work to its manager.
type RulesRequest struct {
	SessionID string `json:"session_id"`
	Event     Event  `json:"event"`
}

type CallRequest struct {
	SessionID      string     `json:"session_id"`
	ExtensionID    string     `json:"extension_id"`
	ContributionID string     `json:"contribution_id,omitempty"`
	Invocation     Invocation `json:"invocation"`
}

type Emission struct {
	SessionID string         `json:"session_id"`
	Session   SessionContext `json:"session"`
	Messages  []Message      `json:"messages"`
}

type Contribution struct {
	ID            string        `json:"id"`
	Event         Event         `json:"event"`
	Plane         Plane         `json:"plane,omitempty"`
	Priority      int           `json:"priority,omitempty"`
	Match         Matcher       `json:"match,omitempty"`
	TimeoutMS     int           `json:"timeout_ms,omitempty"`
	FailurePolicy FailurePolicy `json:"failure_policy,omitempty"`
}

func (e Event) Plane() Plane {
	return Plane(extwire.LifecycleHookPlane(string(e)))
}

type Matcher = wire.LifecycleHookMatcher

type RuleConfig struct {
	ID       string          `json:"id"`
	Event    Event           `json:"event"`
	Mode     Mode            `json:"mode,omitempty"`
	Enabled  *bool           `json:"enabled,omitempty"`
	Priority int             `json:"priority,omitempty"`
	Match    Matcher         `json:"match,omitempty"`
	Handler  HandlerConfig   `json:"handler"`
	Meta     *Meta           `json:"meta,omitempty"`
	Coalesce *CoalesceConfig `json:"coalesce,omitempty"`
	Limits   *RuleLimits     `json:"limits,omitempty"`
}

type CoalesceConfig struct {
	By       string `json:"by"`
	WindowMS int    `json:"window_ms,omitempty"`
	Cron     string `json:"cron,omitempty"`
	MaxBatch int    `json:"max_batch,omitempty"`
}

func (c *CoalesceConfig) BatchSize() int {
	switch {
	case c == nil:
		return 1
	case c.MaxBatch > 0:
		return c.MaxBatch
	default:
		return 20
	}
}

type RuleLimits struct {
	MaxRunsPerHour int `json:"max_runs_per_hour,omitempty"`
	MaxConcurrent  int `json:"max_concurrent,omitempty"`
}

// EffectiveLimits serializes sends to a shared session in claim order.
func (r RuleConfig) EffectiveLimits() RuleLimits {
	l := r.Limits
	out := RuleLimits{MaxRunsPerHour: 30, MaxConcurrent: 2}
	if l != nil {
		if l.MaxRunsPerHour > 0 {
			out.MaxRunsPerHour = l.MaxRunsPerHour
		}
		if l.MaxConcurrent > 0 {
			out.MaxConcurrent = l.MaxConcurrent
		}
	}
	if t := r.Handler.Target; t != nil && t.ReuseKey != "" {
		out.MaxConcurrent = 1
	}
	return out
}

type AgentTargetConfig struct {
	Kind     string `json:"kind"`
	Machine  string `json:"machine,omitempty"`
	Cwd      string `json:"cwd,omitempty"`
	Launcher string `json:"launcher,omitempty"`
	Tier     string `json:"tier,omitempty"`
	Model    string `json:"model,omitempty"`
	Effort   string `json:"effort,omitempty"`
	Role     string `json:"role,omitempty"`
	ReuseKey string `json:"reuse_key,omitempty"`
	Title    string `json:"title,omitempty"`
	Prompt   string `json:"prompt,omitempty"`
}

// Mode says whether a rule decides what happens (gate, the default) or only watches (observe).
type Mode string

const (
	ModeGate    Mode = "gate"
	ModeObserve Mode = "observe"
)

// Meta describes a rule to its owner; nothing is decided by it.
type Meta struct {
	Title   string `json:"title,omitempty"`
	Summary string `json:"summary,omitempty"`
	Author  string `json:"author,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// Off says the rule is disabled.
func (r RuleConfig) Off() bool { return r.Enabled != nil && !*r.Enabled }

// Observes says the rule only watches: by its mode, or because its event only watches.
func (r RuleConfig) Observes() bool { return r.Mode == ModeObserve || r.Event.ObserveOnly() }

// ObserveOnly says whether rules only hear of the event: none decides, holds back or rewrites what happens, whatever its
// mode says, and nothing waits for it.
func (e Event) ObserveOnly() bool { return e == SessionStart || e == PreCompact || e == NodeUpgrade }

type HandlerType string

const (
	Declarative HandlerType = "declarative"
	Command     HandlerType = "command"
	HTTP        HandlerType = "http"
	Extension   HandlerType = "extension"
	Agent       HandlerType = "agent"
)

type HandlerConfig struct {
	Type HandlerType `json:"type"`
	Decision
	Command        []string           `json:"command,omitempty"`
	URL            string             `json:"url,omitempty"`
	SecretRef      string             `json:"secret_ref,omitempty"`
	ExtensionID    string             `json:"extension_id,omitempty"`
	ContributionID string             `json:"contribution_id,omitempty"`
	Method         string             `json:"method,omitempty"`
	TimeoutMS      int                `json:"timeout_ms,omitempty"`
	FailurePolicy  FailurePolicy      `json:"failure_policy,omitempty"`
	Target         *AgentTargetConfig `json:"target,omitempty"`
	Settle         string             `json:"settle,omitempty"`
}

type FailurePolicy string

const (
	FailOpen     FailurePolicy = wire.LifecycleHookFailureFailOpen
	FailClosed   FailurePolicy = wire.LifecycleHookFailureFailClosed
	FailAskOwner FailurePolicy = wire.LifecycleHookFailureAskOwner
)

// ToolPayload is the normalized payload for tool events. RawToolName preserves the harness name.
type ToolPayload struct {
	TurnID      string          `json:"turn_id,omitempty"`
	ToolUseID   string          `json:"tool_use_id,omitempty"`
	ToolKind    string          `json:"tool_kind,omitempty"`
	ToolName    string          `json:"tool_name"`
	RawToolName string          `json:"raw_tool_name,omitempty"`
	ToolInput   json.RawMessage `json:"tool_input"`
	ToolResult  json.RawMessage `json:"tool_result,omitempty"`
}

// ValidToolTransform is the one rule for a rewritten tool call: the same call, with a new input object.
func ValidToolTransform(tool ToolPayload, raw json.RawMessage) bool {
	var updated ToolPayload
	if json.Unmarshal(raw, &updated) != nil || updated.ToolName != tool.ToolName || updated.RawToolName != tool.RawToolName ||
		updated.ToolKind != tool.ToolKind || updated.ToolUseID != tool.ToolUseID || updated.TurnID != tool.TurnID ||
		!bytes.Equal(updated.ToolResult, tool.ToolResult) {
		return false
	}
	var input map[string]json.RawMessage
	if json.Unmarshal(updated.ToolInput, &input) != nil || input == nil {
		return false
	}
	if tool.ToolName == "Bash" {
		var command string
		return json.Unmarshal(input["command"], &command) == nil && command != ""
	}
	return true
}

// PreCompact is a conversation about to be compacted, NodeUpgrade a step of a computer's Persona update. Both, and
// SessionStart, only watch (Event.ObserveOnly).
const (
	PreCompact  Event = wire.LifecycleHookEventPreCompact
	NodeUpgrade Event = wire.LifecycleHookEventNodeUpgrade
)

// PreCompactPayload is PreCompact's payload. Trigger is manual (/compact, or Persona's compact of a conversation), auto
// (the CLI's own) or before_send (Persona compacts a nearly full Agent before a message goes in).
type PreCompactPayload struct {
	Trigger string `json:"trigger"`
}

// NodeUpgradePayload is NodeUpgrade's payload: a step of a computer's update as the manager kept it, the computer in the
// invocation's session. State is queued, succeeded or failed; a queued step's Phase is waiting_idle, transferring,
// restarting, pending_reload (staged, waiting for its host) or confirming. Error has its credentials left out.
type NodeUpgradePayload struct {
	State   string `json:"state"`
	Phase   string `json:"phase,omitempty"`
	Version string `json:"version"`
	Error   string `json:"error,omitempty"`
}

// A2ASend is a message or a task one of the owner's Agents is about to send, to one of the owner's sessions or to a
// registered Agent; A2AReceived is one that reached its session, or a registered Agent's report on its way in. Their
// payload is A2APayload.
const (
	A2ASend     Event = wire.LifecycleHookEventA2ASend
	A2AReceived Event = wire.LifecycleHookEventA2AReceived
)

// A2A says whether the event is an exchange between Agents.
func (e Event) A2A() bool { return e == A2ASend || e == A2AReceived }

// The kinds of the other side of an exchange (A2APayload.PeerKind).
const (
	PeerInternal = wire.LifecycleHookPeerKindInternal // one of the owner's own sessions
	PeerExternal = wire.LifecycleHookPeerKindExternal // a registered Agent
)

// A2APayload is the payload of A2ASend and A2AReceived: the other side of the exchange and what is said.
type A2APayload struct {
	PeerKind string `json:"peer_kind"`
	// PeerID is the other session's session_id, or the registered Agent's id; PeerMachineID is the session's computer.
	PeerID        string `json:"peer_id"`
	PeerMachineID string `json:"peer_machine_id,omitempty"`
	Intent        string `json:"intent,omitempty"` // a task's for a registered Agent
	// Text is the words, the one part a rule may rewrite.
	Text string `json:"text"`
	// OtherText is what goes or came with the words, such as a task's input or a report's artifacts: a rule reads it
	// and may not change it.
	OtherText []string `json:"other_text,omitempty"`
}

// A2ATransform is the one rule for a rewritten exchange, and returns its words: the whole payload again with nothing
// but another text, so that no rule redirects a send or changes what it came with. An exchange with words keeps some:
// deny holds one back.
func A2ATransform(p A2APayload, raw json.RawMessage) (string, bool) {
	var next A2APayload
	if json.Unmarshal(raw, &next) != nil || strings.TrimSpace(next.Text) == "" && p.Text != "" {
		return "", false
	}
	return next.Text, next.PeerKind == p.PeerKind && next.PeerID == p.PeerID && next.PeerMachineID == p.PeerMachineID &&
		next.Intent == p.Intent && slices.Equal(next.OtherText, p.OtherText)
}
