// Package peera2a is Persona's external A2A collaboration: the owner's registry of external collaborating Agents
// (peers), the tasks Persona delegates to them under persona.a2a.v1, and the callbacks that report on them.
//
// A task is posted to the peer's endpoint (HTTP push). The peer answers at once (200 with a final or needs_input
// state) or accepts it (202) and reports later at POST /api/v1/a2a/callbacks/{task_id} with a scoped credential that
// holds a2a.callback. Every request crosses the outbound red line first (internal/dlp: a credential blocks it as
// blocked_dlp and nothing leaves), a repeated idempotency key finds the task made before and is never sent again, and
// each peer has a sliding-window budget. A state a peer reports reaches where the task was asked for (its callback
// ref: a to-do, a decision, an Inbox item or a conversation) once per change. No model is called here and no external
// system is named: a peer is whatever the owner registered.
package peera2a

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// Protocol names the delegation protocol on every request, answer and callback.
const Protocol = assistantwire.PeerA2AProtocol

// The states of a delegated task.
const (
	StatePending    = "pending"     // stored; being posted to the peer (again after a failed attempt)
	StateAccepted   = "accepted"    // the peer took it and reports later
	StateNeedsInput = "needs_input" // the peer needs more from Persona
	StateCompleted  = "completed"
	StateFailed     = "failed"
	StateCancelled  = "cancelled"
	StateBlockedDLP = "blocked_dlp" // the outbound red line refused it; it never left
)

// States lists every state, in the order the web app's filter shows them.
var States = []string{StatePending, StateAccepted, StateNeedsInput, StateCompleted, StateFailed, StateCancelled,
	StateBlockedDLP}

// transitions is the whole state machine; every move raises the task's epoch.
//
//	pending     → accepted | needs_input | completed | failed | cancelled
//	accepted    → accepted | needs_input | completed | failed | cancelled
//	needs_input → accepted | needs_input | completed | failed | cancelled
//
// completed, failed, cancelled and blocked_dlp are final.
var transitions = map[string][]string{
	StatePending:    {StateAccepted, StateNeedsInput, StateCompleted, StateFailed, StateCancelled},
	StateAccepted:   {StateAccepted, StateNeedsInput, StateCompleted, StateFailed, StateCancelled},
	StateNeedsInput: {StateAccepted, StateNeedsInput, StateCompleted, StateFailed, StateCancelled},
}

// CanTransition reports whether a task may move from one state to another.
func CanTransition(from, to string) bool { return slices.Contains(transitions[from], to) }

// Final reports whether nothing moves a task out of state any more.
func Final(state string) bool { return slices.Contains(States, state) && len(transitions[state]) == 0 }

// routable: a state the task's callback ref is told about.
func routable(state string) bool {
	return state == StateNeedsInput || state == StateCompleted || state == StateFailed || state == StateCancelled
}

// The intents a request may carry.
const (
	IntentSendMessage   = "send_message"
	IntentRemindReview  = "remind_review"
	IntentQueryContext  = "query_context"
	IntentRecallMessage = "recall_message"
	IntentCustom        = "custom"
)

// Intents lists every intent.
var Intents = []string{IntentSendMessage, IntentRemindReview, IntentQueryContext, IntentRecallMessage, IntentCustom}

// The kinds of place a task's news goes back to.
const (
	RefTodo         = "todo"
	RefDecision     = "decision"
	RefInbox        = "inbox"
	RefConversation = "conversation"
)

// RefKinds lists every callback ref kind.
var RefKinds = []string{RefTodo, RefDecision, RefInbox, RefConversation}

// MainConversation is the conversation ref id of the owner's main conversation.
const MainConversation = "main"

// Where a task came from.
const (
	OriginOwnerUI   = "owner_ui"
	OriginAssistant = "assistant"
	OriginAgent     = "agent"
)

// CallbackRef is where a task's news goes back to: a to-do, a decision, an Inbox item, or a conversation
// ("main", or "<machine_id>/<session_id>").
type CallbackRef struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// Constraints are what the peer is asked to keep to.
type Constraints struct {
	AutonomousSend bool `json:"autonomous_send"`
	AllowBroadcast bool `json:"allow_broadcast"`
}

// Peer is one registered external collaborating Agent as the API shows it; its token is never shown.
type Peer struct {
	Managed       bool       `json:"managed,omitempty"`
	ID            string     `json:"id"`
	Name          string     `json:"name"`
	Description   string     `json:"description,omitempty"`
	EndpointURL   string     `json:"endpoint_url"`
	CardURL       string     `json:"card_url,omitempty"`
	Capabilities  []string   `json:"capabilities"`
	HasAuthToken  bool       `json:"has_auth_token"`
	Enabled       bool       `json:"enabled"`
	MaxPerHour    int        `json:"max_per_hour,omitempty"`
	CardCheckedAt *time.Time `json:"card_checked_at,omitempty"`
	CardError     string     `json:"card_error,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
	// A2A v1.0 (v1_types.go): how Persona reaches the peer and what its card says, checked.
	Binding         string              `json:"binding"`
	TrustZone       string              `json:"trust_zone"`
	EgressPolicy    string              `json:"egress_policy"`
	InterfaceURL    string              `json:"interface_url,omitempty"`
	ProtocolBinding string              `json:"protocol_binding,omitempty"`
	Skills          []SkillSummary      `json:"skills,omitempty"`
	SecuritySchemes []SchemeSummary     `json:"security_schemes,omitempty"`
	Credentials     []CredentialSummary `json:"credentials,omitempty"`
	JWS             *JWSSummary         `json:"jws,omitempty"`
	CardSHA256      string              `json:"card_sha256,omitempty"`
	ApprovedSHA256  string              `json:"approved_sha256,omitempty"`
	Review          *ReviewSummary      `json:"review,omitempty"`
	Lease           *LeaseSummary       `json:"lease,omitempty"`
}

// PeerRequest registers a peer (POST) or changes one (PUT: fields left out keep their value; auth_token "" removes
// the token).
type PeerRequest struct {
	ID           string    `json:"id,omitempty"`
	Name         *string   `json:"name,omitempty"`
	Description  *string   `json:"description,omitempty"`
	EndpointURL  *string   `json:"endpoint_url,omitempty"`
	CardURL      *string   `json:"card_url,omitempty"`
	Capabilities *[]string `json:"capabilities,omitempty"`
	AuthToken    *string   `json:"auth_token,omitempty"`
	Enabled      *bool     `json:"enabled,omitempty"`
	MaxPerHour   *int      `json:"max_per_hour,omitempty"`
	// A2A v1.0, on registration only: the binding (default persona-push-v1), the trust zone, the egress policy and the
	// card signature policy; for a standard agent the card hash the owner saw (a card changed since is refused).
	Binding          string  `json:"binding,omitempty"`
	TrustZone        *string `json:"trust_zone,omitempty"`
	EgressPolicy     *string `json:"egress_policy,omitempty"`
	JWSMode          *string `json:"jws_mode,omitempty"`
	PinnedThumbprint *string `json:"pinned_thumbprint,omitempty"`
	ApprovedSHA256   string  `json:"approved_sha256,omitempty"`
}

// Task is one delegated task as the API, the tools and the web app show it.
type Task struct {
	ID             string          `json:"task_id"`
	IdempotencyKey string          `json:"idempotency_key"`
	Epoch          int64           `json:"epoch"`
	PeerID         string          `json:"peer_id"`
	Intent         string          `json:"intent"`
	Instruction    string          `json:"instruction"`
	Input          json.RawMessage `json:"input"`
	Constraints    Constraints     `json:"constraints"`
	CallbackRef    CallbackRef     `json:"callback_ref"`
	OriginKind     string          `json:"origin_kind"`
	MachineID      string          `json:"machine_id,omitempty"`
	SessionID      string          `json:"session_id,omitempty"`
	State          string          `json:"state"`
	ExternalTaskID string          `json:"external_task_id,omitempty"`
	Summary        string          `json:"summary,omitempty"`
	Output         json.RawMessage `json:"output,omitempty"`
	Error          string          `json:"error,omitempty"`
	PolicyRule     string          `json:"policy_rule,omitempty"`
	Attempt        int64           `json:"attempt"`
	NextAttemptAt  *time.Time      `json:"next_attempt_at,omitempty"`
	RouteTarget    string          `json:"route_target,omitempty"`
	RoutedAt       *time.Time      `json:"routed_at,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
	FinishedAt     *time.Time      `json:"finished_at,omitempty"`
	// A2A v1.0: the binding, the agent's own state name (TASK_STATE_…), its context, the skill aimed at and how many
	// artifacts the task has.
	Binding       string `json:"binding,omitempty"`
	A2AState      string `json:"a2a_state,omitempty"`
	ContextID     string `json:"context_id,omitempty"`
	SkillHint     string `json:"skill_hint,omitempty"`
	ArtifactCount int    `json:"artifact_count,omitempty"`
}

// Event is one recorded change of a task.
type Event struct {
	Seq        int64     `json:"seq"`
	Source     string    `json:"source"` // dispatch | callback | owner | persona
	State      string    `json:"state"`
	Summary    string    `json:"summary,omitempty"`
	Error      string    `json:"error,omitempty"`
	HTTPStatus int       `json:"http_status,omitempty"`
	At         time.Time `json:"at"`
}

// Detail is a task with its events.
type Detail struct {
	Task
	Events    []Event        `json:"events"`
	Artifacts []ArtifactView `json:"artifacts,omitempty"`
}

// Origin is who delegates a task; it never comes from a request body.
type Origin struct {
	Kind      string
	MachineID string
	SessionID string
	// TodoID is the open to-do of the calling Agent: its callback ref when the call names none.
	TodoID string
}

// DelegateRequest delegates a task to a peer.
type DelegateRequest struct {
	PeerID         string          `json:"peer_id"`
	Intent         string          `json:"intent,omitempty"`
	Instruction    string          `json:"instruction"`
	Input          json.RawMessage `json:"input,omitempty"`
	CallbackRef    *CallbackRef    `json:"callback_ref,omitempty"`
	IdempotencyKey string          `json:"idempotency_key,omitempty"`
	// SkillHint is the skill of the peer's card the task is for (A2A v1.0 message metadata.skillHint).
	SkillHint string `json:"skill_hint,omitempty"`
}

// Envelope is the request Persona posts to a peer's endpoint.
type Envelope struct {
	Protocol       string          `json:"protocol"`
	TaskID         string          `json:"task_id"`
	PeerID         string          `json:"peer_id"`
	IdempotencyKey string          `json:"idempotency_key"`
	Intent         string          `json:"intent"`
	Instruction    string          `json:"instruction"`
	Input          json.RawMessage `json:"input"`
	Constraints    Constraints     `json:"constraints"`
	Callback       EnvelopeReturn  `json:"callback"`
	CreatedAt      string          `json:"created_at"`
}

// EnvelopeReturn is where and for what the peer reports back.
type EnvelopeReturn struct {
	URL string      `json:"url"`
	Ref CallbackRef `json:"ref"`
}

// Report is a peer's word on a task: its answer to the post (200 or 202) or a callback.
type Report struct {
	Protocol       string          `json:"protocol"`
	TaskID         string          `json:"task_id"`
	IdempotencyKey string          `json:"idempotency_key,omitempty"`
	State          string          `json:"state"`
	Summary        string          `json:"summary,omitempty"`
	Output         json.RawMessage `json:"output,omitempty"`
	Error          string          `json:"error,omitempty"`
	ExternalTaskID string          `json:"external_task_id,omitempty"`
}

// Card is what a peer says about itself at its card_url.
type Card struct {
	Protocol     string          `json:"protocol"`
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Description  string          `json:"description"`
	Capabilities json.RawMessage `json:"capabilities"`
}

// Error is a domain error with an HTTP status and a stable code a client can branch on.
type Error struct {
	Status int
	Code   string
	Err    error
}

func (e *Error) Error() string { return e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

func newError(status int, code, msg string) *Error {
	return &Error{Status: status, Code: code, Err: errors.New(msg)}
}

// Stable error codes.
const (
	CodeInvalid             = "a2a_invalid"
	CodeNotFound            = "a2a_not_found"
	CodePeerUnknown         = "a2a_peer_unknown"
	CodePeerDisabled        = "a2a_peer_disabled"
	CodePeerExists          = "a2a_peer_exists"
	CodeIdempotencyConflict = "a2a_idempotency_conflict"
	CodeWrongState          = "a2a_wrong_state"
	CodeRateLimited         = "a2a_rate_limited"
	CodeForbidden           = "a2a_forbidden"
	CodeUnavailable         = "a2a_unavailable"
	CodeCardFailed          = "a2a_card_failed"
	CodeRefused             = "a2a_refused" // the owner's rule (A2AReceived) refused a report
)

func badRequest(msg string) *Error { return newError(http.StatusBadRequest, CodeInvalid, msg) }

var (
	errNotFound    = newError(http.StatusNotFound, CodeNotFound, "no such delegated task")
	errPeerUnknown = newError(http.StatusNotFound, CodePeerUnknown, "no such peer is registered")
	errUnavailable = newError(http.StatusServiceUnavailable, CodeUnavailable, "the external A2A store is unavailable")
)
