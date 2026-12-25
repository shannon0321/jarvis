// Package hookwire defines the versioned lifecycle hook protocol.
package hookwire

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/sdk/go/wire"
	"github.com/shannon0321/jarvis/server/internal/extwire"
)

const SchemaVersion = "persona.hook.v1"

const (
	NodeRelayV1 = "node_lifecycle_hooks_v1"
	MethodRules = "hooks.rules_v1"
	MethodCall  = "hooks.call_v1"
	MethodEmit  = "hooks.emit_v1"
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
)

type Invocation struct {
	SchemaVersion string          `json:"schema_version"`
	InvocationID  string          `json:"invocation_id"`
	Plane         Plane           `json:"plane"`
	Event         Event           `json:"event"`
	Timestamp     time.Time       `json:"timestamp"`
	Session       SessionContext  `json:"session"`
	Payload       json.RawMessage `json:"payload"`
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
	ID       string        `json:"id"`
	Event    Event         `json:"event"`
	Priority int           `json:"priority,omitempty"`
	Match    Matcher       `json:"match,omitempty"`
	Handler  HandlerConfig `json:"handler"`
}

type HandlerType string

const (
	Declarative HandlerType = "declarative"
	Command     HandlerType = "command"
	HTTP        HandlerType = "http"
	Extension   HandlerType = "extension"
)

type HandlerConfig struct {
	Type HandlerType `json:"type"`
	Decision
	Command        []string      `json:"command,omitempty"`
	URL            string        `json:"url,omitempty"`
	SecretRef      string        `json:"secret_ref,omitempty"`
	ExtensionID    string        `json:"extension_id,omitempty"`
	ContributionID string        `json:"contribution_id,omitempty"`
	Method         string        `json:"method,omitempty"`
	TimeoutMS      int           `json:"timeout_ms,omitempty"`
	FailurePolicy  FailurePolicy `json:"failure_policy,omitempty"`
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
