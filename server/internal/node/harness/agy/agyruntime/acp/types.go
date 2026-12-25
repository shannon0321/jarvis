package acp

import "encoding/json"

// Method names this client sends or serves.
const (
	MethodInitialize        = "initialize"
	MethodAuthenticate      = "authenticate"
	MethodSessionNew        = "session/new"
	MethodSessionLoad       = "session/load"
	MethodSessionResume     = "session/resume"
	MethodSessionFork       = "session/fork"
	MethodSessionClose      = "session/close"
	MethodSessionList       = "session/list"
	MethodSessionPrompt     = "session/prompt"
	MethodSessionCancel     = "session/cancel"
	MethodSessionSetMode    = "session/set_mode"
	MethodSessionSetModel   = "session/set_model"
	MethodSessionSetOption  = "session/set_config_option"
	MethodSessionUpdate     = "session/update"
	MethodRequestPermission = "session/request_permission"
	MethodElicitationCreate = "elicitation/create"
	MethodElicitationDone   = "elicitation/complete"
)

// ProtocolVersion is the ACP major version this client speaks.
const ProtocolVersion = 1

type Implementation struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type InitializeRequest struct {
	ProtocolVersion    int                `json:"protocolVersion"`
	ClientCapabilities ClientCapabilities `json:"clientCapabilities"`
	ClientInfo         Implementation     `json:"clientInfo"`
}

// ClientCapabilities advertises only form elicitation: the agent keeps its own
// file system and terminal tools.
type ClientCapabilities struct {
	Elicitation *ElicitationCapabilities `json:"elicitation,omitempty"`
}

type ElicitationCapabilities struct {
	Form *struct{} `json:"form,omitempty"`
}

type InitializeResponse struct {
	ProtocolVersion   int               `json:"protocolVersion"`
	AgentCapabilities AgentCapabilities `json:"agentCapabilities"`
	AgentInfo         Implementation    `json:"agentInfo"`
	AuthMethods       []AuthMethod      `json:"authMethods"`
}

type AgentCapabilities struct {
	LoadSession         bool                       `json:"loadSession"`
	PromptCapabilities  PromptCapabilities         `json:"promptCapabilities"`
	SessionCapabilities map[string]json.RawMessage `json:"sessionCapabilities"`
	Meta                json.RawMessage            `json:"_meta,omitempty"`
}

// Supports reports a session capability advertised by the agent.
func (c AgentCapabilities) Supports(name string) bool {
	_, ok := c.SessionCapabilities[name]
	return ok
}

type PromptCapabilities struct {
	Image           bool `json:"image"`
	EmbeddedContext bool `json:"embeddedContext"`
}

type AuthMethod struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type AuthenticateRequest struct {
	MethodID string `json:"methodId"`
}

// McpServer is a stdio MCP server configuration.
type McpServer struct {
	Name    string        `json:"name"`
	Command string        `json:"command"`
	Args    []string      `json:"args"`
	Env     []EnvVariable `json:"env"`
}

type EnvVariable struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type NewSessionRequest struct {
	Cwd        string          `json:"cwd"`
	McpServers []McpServer     `json:"mcpServers"`
	Meta       json.RawMessage `json:"_meta,omitempty"`
}

// SessionRequest addresses an existing session for load, resume and fork.
type SessionRequest struct {
	SessionID  string          `json:"sessionId"`
	Cwd        string          `json:"cwd"`
	McpServers []McpServer     `json:"mcpServers"`
	Meta       json.RawMessage `json:"_meta,omitempty"`
}

// SessionState is the reply to new, load, resume and fork.
type SessionState struct {
	SessionID     string          `json:"sessionId,omitempty"`
	Modes         *ModeState      `json:"modes,omitempty"`
	Models        *ModelState     `json:"models,omitempty"`
	ConfigOptions []ConfigOption  `json:"configOptions,omitempty"`
	Meta          json.RawMessage `json:"_meta,omitempty"`
}

type ModeState struct {
	CurrentModeID  string `json:"currentModeId"`
	AvailableModes []Mode `json:"availableModes"`
}

type Mode struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type ModelState struct {
	CurrentModelID  string      `json:"currentModelId"`
	AvailableModels []ModelInfo `json:"availableModels"`
}

type ModelInfo struct {
	ModelID     string          `json:"modelId"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Meta        json.RawMessage `json:"_meta,omitempty"`
}

// ConfigOption is a single-value selector the agent offers for a session.
type ConfigOption struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Description  string          `json:"description,omitempty"`
	Category     string          `json:"category,omitempty"`
	Type         string          `json:"type,omitempty"`
	CurrentValue json.RawMessage `json:"currentValue,omitempty"`
	Options      json.RawMessage `json:"options,omitempty"`
	Meta         json.RawMessage `json:"_meta,omitempty"`
}

// ConfigValue is one selectable value of a ConfigOption.
type ConfigValue struct {
	Value       string          `json:"value"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Meta        json.RawMessage `json:"_meta,omitempty"`
}

type configGroup struct {
	Group   string        `json:"group"`
	Name    string        `json:"name"`
	Options []ConfigValue `json:"options"`
}

// Values flattens the option's values, grouped or not.
func (o ConfigOption) Values() []ConfigValue {
	var flat []ConfigValue
	if json.Unmarshal(o.Options, &flat) == nil && (len(flat) == 0 || flat[0].Value != "") {
		return flat
	}
	var groups []configGroup
	if json.Unmarshal(o.Options, &groups) != nil {
		return nil
	}
	flat = nil
	for _, g := range groups {
		flat = append(flat, g.Options...)
	}
	return flat
}

// Current is the option's selected value as text.
func (o ConfigOption) Current() string {
	var value string
	if json.Unmarshal(o.CurrentValue, &value) == nil {
		return value
	}
	return string(o.CurrentValue)
}

type ListSessionsRequest struct {
	Cwd    string `json:"cwd,omitempty"`
	Cursor string `json:"cursor,omitempty"`
}

type ListSessionsResponse struct {
	Sessions   []SessionInfo `json:"sessions"`
	NextCursor string        `json:"nextCursor,omitempty"`
}

type SessionInfo struct {
	SessionID string          `json:"sessionId"`
	Cwd       string          `json:"cwd"`
	Title     string          `json:"title,omitempty"`
	UpdatedAt string          `json:"updatedAt,omitempty"`
	Meta      json.RawMessage `json:"_meta,omitempty"`
}

type SessionID struct {
	SessionID string `json:"sessionId"`
}

type SetModeRequest struct {
	SessionID string `json:"sessionId"`
	ModeID    string `json:"modeId"`
}

type SetModelRequest struct {
	SessionID string `json:"sessionId"`
	ModelID   string `json:"modelId"`
}

type SetConfigOptionRequest struct {
	SessionID string `json:"sessionId"`
	ConfigID  string `json:"configId"`
	Value     string `json:"value"`
}

type SetConfigOptionResponse struct {
	ConfigOptions []ConfigOption `json:"configOptions"`
}

// ContentBlock is a prompt or message block: text, image or embedded resource.
type ContentBlock struct {
	Type     string          `json:"type"`
	Text     string          `json:"text,omitempty"`
	Data     string          `json:"data,omitempty"`
	MimeType string          `json:"mimeType,omitempty"`
	URI      string          `json:"uri,omitempty"`
	Resource json.RawMessage `json:"resource,omitempty"`
	Meta     json.RawMessage `json:"_meta,omitempty"`
}

func Text(text string) ContentBlock { return ContentBlock{Type: "text", Text: text} }

func Image(mime, data string) ContentBlock {
	return ContentBlock{Type: "image", MimeType: mime, Data: data}
}

type PromptRequest struct {
	SessionID string          `json:"sessionId"`
	Prompt    []ContentBlock  `json:"prompt"`
	Meta      json.RawMessage `json:"_meta,omitempty"`
}

// Stop reasons of a prompt turn.
const (
	StopEndTurn   = "end_turn"
	StopMaxTokens = "max_tokens"
	StopMaxTurns  = "max_turn_requests"
	StopRefusal   = "refusal"
	StopCancelled = "cancelled"
)

type PromptResponse struct {
	StopReason string          `json:"stopReason"`
	Usage      *Usage          `json:"usage,omitempty"`
	Meta       json.RawMessage `json:"_meta,omitempty"`
}

type Usage struct {
	TotalTokens       int64 `json:"totalTokens"`
	InputTokens       int64 `json:"inputTokens"`
	OutputTokens      int64 `json:"outputTokens"`
	ThoughtTokens     int64 `json:"thoughtTokens,omitempty"`
	CachedReadTokens  int64 `json:"cachedReadTokens,omitempty"`
	CachedWriteTokens int64 `json:"cachedWriteTokens,omitempty"`
}

// Session update kinds.
const (
	UpdateUserChunk      = "user_message_chunk"
	UpdateAgentChunk     = "agent_message_chunk"
	UpdateThoughtChunk   = "agent_thought_chunk"
	UpdateToolCall       = "tool_call"
	UpdateToolCallUpdate = "tool_call_update"
	UpdatePlan           = "plan"
	UpdateCommands       = "available_commands_update"
	UpdateCurrentMode    = "current_mode_update"
	UpdateConfigOptions  = "config_option_update"
	UpdateSessionInfo    = "session_info_update"
	UpdateUsage          = "usage_update"
)

type SessionNotification struct {
	SessionID string          `json:"sessionId"`
	Update    SessionUpdate   `json:"update"`
	Meta      json.RawMessage `json:"_meta,omitempty"`
}

// SessionUpdate holds the fields of every update kind; Kind selects the ones
// that apply. Raw keeps the native payload for diagnostics.
type SessionUpdate struct {
	Kind string `json:"sessionUpdate"`

	// Chunks.
	Content   json.RawMessage `json:"content,omitempty"`
	MessageID string          `json:"messageId,omitempty"`

	// Tool calls.
	ToolCallID string          `json:"toolCallId,omitempty"`
	Title      *string         `json:"title,omitempty"`
	Name       string          `json:"name,omitempty"`
	ToolKind   string          `json:"kind,omitempty"`
	Status     string          `json:"status,omitempty"`
	Locations  json.RawMessage `json:"locations,omitempty"`
	RawInput   json.RawMessage `json:"rawInput,omitempty"`
	RawOutput  json.RawMessage `json:"rawOutput,omitempty"`

	// Plan.
	Entries []PlanUpdateEntry `json:"entries,omitempty"`

	// Mode, options and commands.
	CurrentModeID     string          `json:"currentModeId,omitempty"`
	ConfigOptions     []ConfigOption  `json:"configOptions,omitempty"`
	AvailableCommands json.RawMessage `json:"availableCommands,omitempty"`

	// Session information.
	UpdatedAt string `json:"updatedAt,omitempty"`

	// Context usage.
	Used int64 `json:"used,omitempty"`
	Size int64 `json:"size,omitempty"`

	Meta json.RawMessage `json:"_meta,omitempty"`
	Raw  json.RawMessage `json:"-"`
}

func (u *SessionUpdate) UnmarshalJSON(raw []byte) error {
	type plain SessionUpdate
	var decoded plain
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return err
	}
	*u = SessionUpdate(decoded)
	u.Raw = append(json.RawMessage(nil), raw...)
	return nil
}

// Chunk is the content block of a message or thought chunk.
func (u SessionUpdate) Chunk() (ContentBlock, bool) {
	var block ContentBlock
	if len(u.Content) == 0 || u.Content[0] != '{' || json.Unmarshal(u.Content, &block) != nil {
		return ContentBlock{}, false
	}
	return block, true
}

// ToolContent is the content list of a tool call or tool call update.
func (u SessionUpdate) ToolContent() []ToolCallContent {
	var content []ToolCallContent
	if len(u.Content) == 0 || u.Content[0] != '[' || json.Unmarshal(u.Content, &content) != nil {
		return nil
	}
	return content
}

// PlanUpdateEntry is an entry in an ACP session/update plan notification.
type PlanUpdateEntry struct {
	Content  string `json:"content"`
	Priority string `json:"priority"`
	Status   string `json:"status"`
}

// ToolCallContent is one content entry of a tool call: a content block, a
// diff, a terminal or a session reference.
type ToolCallContent struct {
	Type      string          `json:"type"`
	Content   *ContentBlock   `json:"content,omitempty"`
	Path      string          `json:"path,omitempty"`
	OldText   *string         `json:"oldText,omitempty"`
	NewText   string          `json:"newText,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
	Meta      json.RawMessage `json:"_meta,omitempty"`
}

// Tool call statuses.
const (
	ToolPending    = "pending"
	ToolInProgress = "in_progress"
	ToolCompleted  = "completed"
	ToolFailed     = "failed"
)

// ToolCallRef is the tool call a permission request is about.
type ToolCallRef struct {
	ToolCallID string          `json:"toolCallId"`
	Title      string          `json:"title,omitempty"`
	Name       string          `json:"name,omitempty"`
	Kind       string          `json:"kind,omitempty"`
	Status     string          `json:"status,omitempty"`
	Content    json.RawMessage `json:"content,omitempty"`
	Locations  json.RawMessage `json:"locations,omitempty"`
	RawInput   json.RawMessage `json:"rawInput,omitempty"`
	Meta       json.RawMessage `json:"_meta,omitempty"`
}

type RequestPermissionRequest struct {
	SessionID string             `json:"sessionId"`
	ToolCall  ToolCallRef        `json:"toolCall"`
	Options   []PermissionOption `json:"options"`
	Meta      json.RawMessage    `json:"_meta,omitempty"`
}

// Permission option kinds.
const (
	AllowOnce    = "allow_once"
	AllowAlways  = "allow_always"
	RejectOnce   = "reject_once"
	RejectAlways = "reject_always"
)

type PermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

type PermissionOutcome struct {
	Outcome  string `json:"outcome"`
	OptionID string `json:"optionId,omitempty"`
}

type RequestPermissionResponse struct {
	Outcome PermissionOutcome `json:"outcome"`
}

// Selected answers a permission request with one of its options.
func Selected(optionID string) RequestPermissionResponse {
	return RequestPermissionResponse{Outcome: PermissionOutcome{Outcome: "selected", OptionID: optionID}}
}

// Cancelled answers a permission request whose turn was cancelled.
func Cancelled() RequestPermissionResponse {
	return RequestPermissionResponse{Outcome: PermissionOutcome{Outcome: "cancelled"}}
}

// ElicitationRequest asks for structured input through a form.
type ElicitationRequest struct {
	SessionID       string          `json:"sessionId,omitempty"`
	ToolCallID      string          `json:"toolCallId,omitempty"`
	Mode            string          `json:"mode,omitempty"`
	Message         string          `json:"message"`
	RequestedSchema FormSchema      `json:"requestedSchema"`
	Meta            json.RawMessage `json:"_meta,omitempty"`
}

type FormSchema struct {
	Title      string                  `json:"title,omitempty"`
	Properties map[string]FormProperty `json:"properties"`
	Required   []string                `json:"required,omitempty"`
	Order      []string                `json:"-"`
}

// UnmarshalJSON keeps the order in which the agent listed the fields.
func (s *FormSchema) UnmarshalJSON(raw []byte) error {
	type plain FormSchema
	var decoded plain
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return err
	}
	var ordered struct {
		Properties orderedKeys `json:"properties"`
	}
	_ = json.Unmarshal(raw, &ordered)
	*s = FormSchema(decoded)
	s.Order = ordered.Properties
	return nil
}

type FormProperty struct {
	Type        string          `json:"type"`
	Title       string          `json:"title,omitempty"`
	Description string          `json:"description,omitempty"`
	Enum        []string        `json:"enum,omitempty"`
	OneOf       []FormChoice    `json:"oneOf,omitempty"`
	AnyOf       []FormChoice    `json:"anyOf,omitempty"`
	Items       *FormProperty   `json:"items,omitempty"`
	Default     json.RawMessage `json:"default,omitempty"`
	Meta        json.RawMessage `json:"_meta,omitempty"`
}

type FormChoice struct {
	Const string `json:"const"`
	Title string `json:"title,omitempty"`
}

// Choices are the selectable values of a single- or multi-select field.
func (p FormProperty) Choices() []FormChoice {
	if p.Type == "array" && p.Items != nil {
		return p.Items.Choices()
	}
	choices := append(append([]FormChoice(nil), p.OneOf...), p.AnyOf...)
	for _, value := range p.Enum {
		choices = append(choices, FormChoice{Const: value})
	}
	return choices
}

// Elicitation actions.
const (
	ElicitAccept  = "accept"
	ElicitDecline = "decline"
	ElicitCancel  = "cancel"
)

type ElicitationResponse struct {
	Action  string         `json:"action"`
	Content map[string]any `json:"content,omitempty"`
}
