// Package a2awire is the Linux Foundation A2A protocol v1.0 (package lf.a2a.v1, specification/a2a.proto) as JSON:
// the Agent Card, messages, parts, tasks and artifacts, the JSON-RPC 2.0 and HTTP+JSON bindings' names, and the
// names Persona gives its own transports (Binding) and trust zones. Field names follow the proto's JSON mapping
// (lowerCamelCase); enums travel as their names (TASK_STATE_COMPLETED). Struct-valued fields (metadata, params,
// data) stay raw JSON so a value Persona does not model passes through unchanged.
package a2awire

import (
	"encoding/json"
	"strings"
)

// Version is the protocol version Persona speaks; VersionHeader carries it on every request.
const (
	Version          = "1.0"
	VersionHeader    = "A2A-Version"
	ExtensionsHeader = "A2A-Extensions"
	// WellKnownCardPath is where an agent publishes its public card.
	WellKnownCardPath = "/.well-known/agent-card.json"
	// ContentType is the HTTP+JSON binding's media type.
	ContentType = "application/a2a+json"
)

// The protocol bindings an AgentInterface names.
const (
	ProtocolJSONRPC  = "JSONRPC"
	ProtocolHTTPJSON = "HTTP+JSON"
	ProtocolGRPC     = "GRPC"
	// ProtocolPersonaRuntime names the interface of a Persona session projected as an Agent Card: it is reached
	// through the owner's own nodes, never over the network.
	ProtocolPersonaRuntime = "PERSONA-RUNTIME"
)

// The JSON-RPC 2.0 methods of the A2AService.
const (
	MethodSendMessage          = "SendMessage"
	MethodSendStreamingMessage = "SendStreamingMessage"
	MethodGetTask              = "GetTask"
	MethodListTasks            = "ListTasks"
	MethodCancelTask           = "CancelTask"
	MethodSubscribeToTask      = "SubscribeToTask"
	MethodGetExtendedAgentCard = "GetExtendedAgentCard"
)

// The HTTP+JSON binding's paths, relative to the interface url ({id} is a task id).
const (
	PathSendMessage          = "/message:send"
	PathSendStreamingMessage = "/message:stream"
	PathTasks                = "/tasks/"
	SuffixCancel             = ":cancel"
	PathExtendedAgentCard    = "/extendedAgentCard"
)

// The A2A errors' JSON-RPC codes.
const (
	CodeTaskNotFound                   = -32001
	CodeTaskNotCancelable              = -32002
	CodePushNotificationNotSupported   = -32003
	CodeUnsupportedOperation           = -32004
	CodeContentTypeNotSupported        = -32005
	CodeInvalidAgentResponse           = -32006
	CodeExtendedAgentCardNotConfigured = -32007
	CodeExtensionSupportRequired       = -32008
	CodeVersionNotSupported            = -32009
)

// TaskState is a task's lifecycle state.
type TaskState string

// The task states.
const (
	TaskStateUnspecified   TaskState = "TASK_STATE_UNSPECIFIED"
	TaskStateSubmitted     TaskState = "TASK_STATE_SUBMITTED"
	TaskStateWorking       TaskState = "TASK_STATE_WORKING"
	TaskStateCompleted     TaskState = "TASK_STATE_COMPLETED"
	TaskStateFailed        TaskState = "TASK_STATE_FAILED"
	TaskStateCanceled      TaskState = "TASK_STATE_CANCELED"
	TaskStateInputRequired TaskState = "TASK_STATE_INPUT_REQUIRED"
	TaskStateRejected      TaskState = "TASK_STATE_REJECTED"
	TaskStateAuthRequired  TaskState = "TASK_STATE_AUTH_REQUIRED"
)

// Terminal reports whether nothing moves a task out of state any more.
func (s TaskState) Terminal() bool {
	switch s {
	case TaskStateCompleted, TaskStateFailed, TaskStateCanceled, TaskStateRejected:
		return true
	}
	return false
}

// Interrupted reports whether the task waits for its client: more input, or authentication.
func (s TaskState) Interrupted() bool {
	return s == TaskStateInputRequired || s == TaskStateAuthRequired
}

// Known reports whether s is one of the states above (an unknown one is a newer agent's).
func (s TaskState) Known() bool {
	switch s {
	case TaskStateUnspecified, TaskStateSubmitted, TaskStateWorking, TaskStateCompleted, TaskStateFailed,
		TaskStateCanceled, TaskStateInputRequired, TaskStateRejected, TaskStateAuthRequired:
		return true
	}
	return false
}

// Role is who wrote a message.
type Role string

// The roles.
const (
	RoleUnspecified Role = "ROLE_UNSPECIFIED"
	RoleUser        Role = "ROLE_USER"
	RoleAgent       Role = "ROLE_AGENT"
)

// Part is one piece of content: exactly one of Text, Raw, URL or Data is set.
type Part struct {
	Text      *string         `json:"text,omitempty"`
	Raw       []byte          `json:"raw,omitempty"`
	URL       *string         `json:"url,omitempty"`
	Data      json.RawMessage `json:"data,omitempty"`
	Metadata  json.RawMessage `json:"metadata,omitempty"`
	Filename  string          `json:"filename,omitempty"`
	MediaType string          `json:"mediaType,omitempty"`
}

// The kinds of part.
const (
	PartText = "text"
	PartRaw  = "raw"
	PartURL  = "url"
	PartData = "data"
)

// Kind is which content the part carries ("" for none).
func (p Part) Kind() string {
	switch {
	case p.Text != nil:
		return PartText
	case p.Raw != nil:
		return PartRaw
	case p.URL != nil:
		return PartURL
	case len(p.Data) > 0:
		return PartData
	}
	return ""
}

// TextPart is a text part.
func TextPart(s string) Part { return Part{Text: &s} }

// DataPart is a structured data part.
func DataPart(raw json.RawMessage) Part { return Part{Data: raw} }

// URLPart is a part that points at a file.
func URLPart(u, mediaType string) Part { return Part{URL: &u, MediaType: mediaType} }

// Message is one turn between a client and an agent.
type Message struct {
	MessageID        string          `json:"messageId"`
	ContextID        string          `json:"contextId,omitempty"`
	TaskID           string          `json:"taskId,omitempty"`
	Role             Role            `json:"role"`
	Parts            []Part          `json:"parts"`
	Metadata         json.RawMessage `json:"metadata,omitempty"`
	Extensions       []string        `json:"extensions,omitempty"`
	ReferenceTaskIDs []string        `json:"referenceTaskIds,omitempty"`
}

// TaskStatusSnapshot is a task's state at a moment, with the agent's message about it.
type TaskStatusSnapshot struct {
	State     TaskState `json:"state"`
	Message   *Message  `json:"message,omitempty"`
	Timestamp string    `json:"timestamp,omitempty"`
}

// Artifact is an output of a task.
type Artifact struct {
	ArtifactID  string          `json:"artifactId"`
	Name        string          `json:"name,omitempty"`
	Description string          `json:"description,omitempty"`
	Parts       []Part          `json:"parts"`
	Metadata    json.RawMessage `json:"metadata,omitempty"`
	Extensions  []string        `json:"extensions,omitempty"`
}

// Task is the unit of work an agent tracks.
type Task struct {
	ID        string             `json:"id"`
	ContextID string             `json:"contextId,omitempty"`
	Status    TaskStatusSnapshot `json:"status"`
	Artifacts []Artifact         `json:"artifacts,omitempty"`
	History   []Message          `json:"history,omitempty"`
	Metadata  json.RawMessage    `json:"metadata,omitempty"`
}

// TaskStatusUpdateEvent streams a task's new status.
type TaskStatusUpdateEvent struct {
	TaskID    string             `json:"taskId"`
	ContextID string             `json:"contextId"`
	Status    TaskStatusSnapshot `json:"status"`
	Metadata  json.RawMessage    `json:"metadata,omitempty"`
}

// TaskArtifactUpdateEvent streams an artifact, whole or a chunk of one (Append adds to the artifact so far).
type TaskArtifactUpdateEvent struct {
	TaskID    string          `json:"taskId"`
	ContextID string          `json:"contextId"`
	Artifact  Artifact        `json:"artifact"`
	Append    bool            `json:"append,omitempty"`
	LastChunk bool            `json:"lastChunk,omitempty"`
	Metadata  json.RawMessage `json:"metadata,omitempty"`
}

// SendMessageConfiguration asks how a send is answered.
type SendMessageConfiguration struct {
	AcceptedOutputModes        []string        `json:"acceptedOutputModes,omitempty"`
	TaskPushNotificationConfig json.RawMessage `json:"taskPushNotificationConfig,omitempty"`
	HistoryLength              *int32          `json:"historyLength,omitempty"`
	ReturnImmediately          bool            `json:"returnImmediately,omitempty"`
}

// SendMessageRequest is SendMessage's and SendStreamingMessage's request.
type SendMessageRequest struct {
	Tenant        string                    `json:"tenant,omitempty"`
	Message       Message                   `json:"message"`
	Configuration *SendMessageConfiguration `json:"configuration,omitempty"`
	Metadata      json.RawMessage           `json:"metadata,omitempty"`
}

// SendMessageResponse is SendMessage's answer: a task or a direct message.
type SendMessageResponse struct {
	Task    *Task    `json:"task,omitempty"`
	Message *Message `json:"message,omitempty"`
}

// StreamResponse is one event of a stream.
type StreamResponse struct {
	Task           *Task                    `json:"task,omitempty"`
	Message        *Message                 `json:"message,omitempty"`
	StatusUpdate   *TaskStatusUpdateEvent   `json:"statusUpdate,omitempty"`
	ArtifactUpdate *TaskArtifactUpdateEvent `json:"artifactUpdate,omitempty"`
}

// GetTaskRequest reads a task.
type GetTaskRequest struct {
	Tenant        string `json:"tenant,omitempty"`
	ID            string `json:"id"`
	HistoryLength *int32 `json:"historyLength,omitempty"`
}

// CancelTaskRequest asks an agent to stop a task.
type CancelTaskRequest struct {
	Tenant   string          `json:"tenant,omitempty"`
	ID       string          `json:"id"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
}

// GetExtendedAgentCardRequest reads the card an authenticated client sees.
type GetExtendedAgentCardRequest struct {
	Tenant string `json:"tenant,omitempty"`
}

// AgentCard is what an agent says about itself.
type AgentCard struct {
	Name                 string                    `json:"name"`
	Description          string                    `json:"description"`
	SupportedInterfaces  []AgentInterface          `json:"supportedInterfaces"`
	Provider             *AgentProvider            `json:"provider,omitempty"`
	Version              string                    `json:"version"`
	DocumentationURL     *string                   `json:"documentationUrl,omitempty"`
	Capabilities         AgentCapabilities         `json:"capabilities"`
	SecuritySchemes      map[string]SecurityScheme `json:"securitySchemes,omitempty"`
	SecurityRequirements []SecurityRequirement     `json:"securityRequirements,omitempty"`
	DefaultInputModes    []string                  `json:"defaultInputModes"`
	DefaultOutputModes   []string                  `json:"defaultOutputModes"`
	Skills               []AgentSkill              `json:"skills"`
	Signatures           []AgentCardSignature      `json:"signatures,omitempty"`
	IconURL              *string                   `json:"iconUrl,omitempty"`
}

// AgentInterface is one address an agent answers at, and how.
type AgentInterface struct {
	URL             string `json:"url"`
	ProtocolBinding string `json:"protocolBinding"`
	Tenant          string `json:"tenant,omitempty"`
	ProtocolVersion string `json:"protocolVersion"`
}

// AgentProvider is who runs an agent.
type AgentProvider struct {
	URL          string `json:"url"`
	Organization string `json:"organization"`
}

// AgentCapabilities are the optional features an agent supports.
type AgentCapabilities struct {
	Streaming         *bool            `json:"streaming,omitempty"`
	PushNotifications *bool            `json:"pushNotifications,omitempty"`
	Extensions        []AgentExtension `json:"extensions,omitempty"`
	ExtendedAgentCard *bool            `json:"extendedAgentCard,omitempty"`
}

// AgentExtension is a protocol extension an agent supports.
type AgentExtension struct {
	URI         string          `json:"uri,omitempty"`
	Description string          `json:"description,omitempty"`
	Required    bool            `json:"required,omitempty"`
	Params      json.RawMessage `json:"params,omitempty"`
}

// AgentSkill is one thing an agent can do.
type AgentSkill struct {
	ID                   string                `json:"id"`
	Name                 string                `json:"name"`
	Description          string                `json:"description"`
	Tags                 []string              `json:"tags"`
	Examples             []string              `json:"examples,omitempty"`
	InputModes           []string              `json:"inputModes,omitempty"`
	OutputModes          []string              `json:"outputModes,omitempty"`
	SecurityRequirements []SecurityRequirement `json:"securityRequirements,omitempty"`
}

// AgentCardSignature is a JWS (RFC 7515, JSON serialization with a detached payload) over the card's RFC 8785
// canonical form without its signatures.
type AgentCardSignature struct {
	Protected string          `json:"protected"`
	Signature string          `json:"signature"`
	Header    json.RawMessage `json:"header,omitempty"`
}

// SecurityRequirement names the schemes (all of them) a request must satisfy, with the scopes of each.
type SecurityRequirement struct {
	Schemes map[string]StringList `json:"schemes"`
}

// StringList is a list of strings.
type StringList struct {
	List []string `json:"list"`
}

// SecurityScheme is one way to authenticate: exactly one field is set.
type SecurityScheme struct {
	APIKey        *APIKeySecurityScheme        `json:"apiKeySecurityScheme,omitempty"`
	HTTPAuth      *HTTPAuthSecurityScheme      `json:"httpAuthSecurityScheme,omitempty"`
	OAuth2        *OAuth2SecurityScheme        `json:"oauth2SecurityScheme,omitempty"`
	OpenIDConnect *OpenIDConnectSecurityScheme `json:"openIdConnectSecurityScheme,omitempty"`
	MTLS          *MutualTLSSecurityScheme     `json:"mtlsSecurityScheme,omitempty"`
}

// The kinds of security scheme.
const (
	SchemeAPIKey        = "apiKey"
	SchemeHTTPAuth      = "httpAuth"
	SchemeOAuth2        = "oauth2"
	SchemeOpenIDConnect = "openIdConnect"
	SchemeMTLS          = "mtls"
)

// Kind is which scheme s is ("" for none).
func (s SecurityScheme) Kind() string {
	switch {
	case s.APIKey != nil:
		return SchemeAPIKey
	case s.HTTPAuth != nil:
		return SchemeHTTPAuth
	case s.OAuth2 != nil:
		return SchemeOAuth2
	case s.OpenIDConnect != nil:
		return SchemeOpenIDConnect
	case s.MTLS != nil:
		return SchemeMTLS
	}
	return ""
}

// APIKeySecurityScheme is a key in a header, a cookie or the query.
type APIKeySecurityScheme struct {
	Description string `json:"description,omitempty"`
	Location    string `json:"location"`
	Name        string `json:"name"`
}

// The places an API key goes.
const (
	APIKeyHeader = "header"
	APIKeyCookie = "cookie"
	APIKeyQuery  = "query"
)

// HTTPAuthSecurityScheme is HTTP authentication (RFC 7235): Bearer or Basic.
type HTTPAuthSecurityScheme struct {
	Description  string `json:"description,omitempty"`
	Scheme       string `json:"scheme"`
	BearerFormat string `json:"bearerFormat,omitempty"`
}

// IsBearer and IsBasic compare the scheme name case-insensitively, as RFC 7235 does.
func (s HTTPAuthSecurityScheme) IsBearer() bool { return strings.EqualFold(s.Scheme, "bearer") }

// IsBasic reports whether the scheme is HTTP Basic.
func (s HTTPAuthSecurityScheme) IsBasic() bool { return strings.EqualFold(s.Scheme, "basic") }

// OAuth2SecurityScheme is OAuth 2.0 with one flow.
type OAuth2SecurityScheme struct {
	Description       string     `json:"description,omitempty"`
	Flows             OAuthFlows `json:"flows"`
	OAuth2MetadataURL string     `json:"oauth2MetadataUrl,omitempty"`
}

// OAuthFlows holds exactly one flow. Implicit and Password are deprecated: Persona never runs them and keeps them
// raw only to recognise and refuse them.
type OAuthFlows struct {
	AuthorizationCode *AuthorizationCodeOAuthFlow `json:"authorizationCode,omitempty"`
	ClientCredentials *ClientCredentialsOAuthFlow `json:"clientCredentials,omitempty"`
	Implicit          json.RawMessage             `json:"implicit,omitempty"`
	Password          json.RawMessage             `json:"password,omitempty"`
	DeviceCode        *DeviceCodeOAuthFlow        `json:"deviceCode,omitempty"`
}

// The OAuth flows' names.
const (
	FlowAuthorizationCode = "authorizationCode"
	FlowClientCredentials = "clientCredentials"
	FlowImplicit          = "implicit"
	FlowPassword          = "password"
	FlowDeviceCode        = "deviceCode"
)

// Flow is the name of the flow f holds ("" for none).
func (f OAuthFlows) Flow() string {
	switch {
	case f.ClientCredentials != nil:
		return FlowClientCredentials
	case f.AuthorizationCode != nil:
		return FlowAuthorizationCode
	case f.DeviceCode != nil:
		return FlowDeviceCode
	case len(f.Implicit) > 0:
		return FlowImplicit
	case len(f.Password) > 0:
		return FlowPassword
	}
	return ""
}

// ClientCredentialsOAuthFlow is the machine-to-machine flow Persona runs.
type ClientCredentialsOAuthFlow struct {
	TokenURL   string            `json:"tokenUrl"`
	RefreshURL string            `json:"refreshUrl,omitempty"`
	Scopes     map[string]string `json:"scopes"`
}

// AuthorizationCodeOAuthFlow is the browser flow (Persona does not run it in phase 1).
type AuthorizationCodeOAuthFlow struct {
	AuthorizationURL string            `json:"authorizationUrl"`
	TokenURL         string            `json:"tokenUrl"`
	RefreshURL       string            `json:"refreshUrl,omitempty"`
	Scopes           map[string]string `json:"scopes"`
	PKCERequired     bool              `json:"pkceRequired,omitempty"`
}

// DeviceCodeOAuthFlow is RFC 8628's flow (Persona does not run it in phase 1).
type DeviceCodeOAuthFlow struct {
	DeviceAuthorizationURL string            `json:"deviceAuthorizationUrl"`
	TokenURL               string            `json:"tokenUrl"`
	RefreshURL             string            `json:"refreshUrl,omitempty"`
	Scopes                 map[string]string `json:"scopes"`
}

// OpenIDConnectSecurityScheme is OpenID Connect discovery.
type OpenIDConnectSecurityScheme struct {
	Description      string `json:"description,omitempty"`
	OpenIDConnectURL string `json:"openIdConnectUrl"`
}

// MutualTLSSecurityScheme is client certificate authentication.
type MutualTLSSecurityScheme struct {
	Description string `json:"description,omitempty"`
}

// JSONRPCVersion is the version every JSON-RPC message names.
const JSONRPCVersion = "2.0"

// JSONRPCRequest is a JSON-RPC 2.0 request.
type JSONRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// JSONRPCResponse is a JSON-RPC 2.0 response: Result or Error.
type JSONRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *JSONRPCError   `json:"error,omitempty"`
}

// JSONRPCError is a JSON-RPC 2.0 error.
type JSONRPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}
