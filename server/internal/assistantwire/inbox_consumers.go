package assistantwire

import (
	"crypto/sha256"
	"encoding/hex"
	"time"
)

// The Inbox consumers (assistant/inboxconsumers): what handles an item's new version, the ledger of each handling
// and the flow the owner reads it as.
const (
	InboxFlowRoute     = "GET /api/v1/inbox/flow"
	InboxFlowRunsRoute = "GET /api/v1/inbox/flow/runs"
	// InboxItemDeliverRoute is the owner's "Send to Main": the item's current version goes once.
	InboxItemDeliverRoute = "POST /api/v1/inbox/items/{id}/deliver"
	// InboxRunRetryRoute sends a failed or uncertain run again, under the same run_id.
	InboxRunRetryRoute   = "POST /api/v1/inbox/runs/{run_id}/retry"
	InboxRulePauseRoute  = "POST /api/v1/inbox/rules/pause"
	InboxRuleResumeRoute = "POST /api/v1/inbox/rules/resume"
)

func init() {
	InboxRoutes = append(InboxRoutes, InboxFlowRoute, InboxFlowRunsRoute, InboxItemDeliverRoute, InboxRunRetryRoute,
		InboxRulePauseRoute, InboxRuleResumeRoute)
}

// Where an item came in (InboxEvent.IngestOrigin), as the manager attests it: never from a caller's JSON.
const (
	InboxFromConnector   = "connector"
	InboxFromHTTPAdapter = "http_adapter" // a push verified to speak for its adapter
	InboxFromHTTPPush    = "http_push"
)

// InboxPushSource prefixes a push's source in events and the ledger, so it never reads as a connector's id.
const InboxPushSource = "http:"

// The built-in consumers: a push's deliver_to_main, and the owner's "Send to Main".
const (
	InboxRuleDeliverToMain = "builtin/deliver-to-main"
	InboxRuleOwnerSend     = "builtin/owner-send"
)

// The states of a delivery (InboxDeliverySummary.State).
const (
	InboxDeliveryPending   = "pending"
	InboxDeliveryRunning   = "running"
	InboxDeliveryDelivered = "delivered"
	InboxDeliveryFailed    = "failed"
	InboxDeliveryUncertain = "uncertain" // it may have gone out; never sent again by itself
	InboxDeliverySkipped   = "skipped"
)

// The reasons of a delivery that a declarative rule made, or that was not made (InboxDeliverySummary.Reason).
const (
	InboxReasonGateArchived = "gate_archived"
	InboxReasonGateRetiered = "gate_retiered"
	InboxReasonFiled        = "filed" // the item was gone when its delivery came up
	InboxReasonSuperseded   = "superseded"
	CodeInboxRateLimited    = "rate_limited"
)

// InboxItemVersion names what an item holds: it changes when something new comes into it (last).
func InboxItemVersion(id, last string) string {
	sum := sha256.Sum256([]byte(id + "\x00" + last))
	return hex.EncodeToString(sum[:8])
}

// InboxEvent is a new version of an item, as a consumer rule sees it.
type InboxEvent struct {
	ItemID       string `json:"item_id"`
	Version      string `json:"version"`
	IngestOrigin string `json:"ingest_origin"`
	// Source is a connector's id, or InboxPushSource followed by a push's source.
	Source    string `json:"source"`
	AdapterID string `json:"adapter_id,omitempty"`
	// ThreadKey names the conversation, namespaced by where it came in.
	ThreadKey string `json:"thread_key"`
	// Trust is always TrustExternalUntrusted; ClaimedTrust is what a push said of itself and grants nothing.
	Trust        string               `json:"trust"`
	ClaimedTrust string               `json:"claimed_trust,omitempty"`
	Kind         string               `json:"kind,omitempty"`
	ChannelKind  string               `json:"channel_kind,omitempty"`
	Conversation *ChannelConversation `json:"conversation,omitempty"`
	Sender       string               `json:"sender,omitempty"`
	AddressedTo  string               `json:"addressed_to,omitempty"`
	Title        string               `json:"title"`
	Text         string               `json:"text,omitempty"`
	URL          string               `json:"url,omitempty"`
	ArrivedAt    time.Time            `json:"arrived_at"`
}

// InboxInvocationPayload is passed to an InboxReceived observe handler.
type InboxInvocationPayload struct {
	BatchKey     string       `json:"batch_key"`
	Items        []InboxEvent `json:"items"`
	OmittedCount int          `json:"omitted_count,omitempty"`
}

// InboxFlowSnapshot (GET /api/v1/inbox/flow) is what became of the items that arrived since Since: each is counted in
// exactly one of the buckets, so they add up to Received.
type InboxFlowSnapshot struct {
	Since       time.Time `json:"since"`
	Received    int       `json:"received"`
	Muted       int       `json:"muted"`     // filed by a rule
	Waiting     int       `json:"waiting"`   // a delivery is owed or running
	Delivered   int       `json:"delivered"` // delivered
	Attention   int       `json:"attention"` // a delivery failed, or may or may not have gone out
	Unrouted    int       `json:"unrouted"`  // no rule took it
	PausedRules int       `json:"paused_rules,omitempty"`
}

// InboxDeliverySummary is one rule's handling of one item version, as the ledger holds it.
type InboxDeliverySummary struct {
	RuleID       string     `json:"rule_id"`
	ItemID       string     `json:"item_id"`
	Version      string     `json:"version"`
	RunID        string     `json:"run_id,omitempty"`
	State        string     `json:"state"`
	Reason       string     `json:"reason,omitempty"`
	Outcome      string     `json:"outcome,omitempty"`
	Ref          string     `json:"ref,omitempty"` // session:<machine>/<session>, todo:<id>, …
	Error        string     `json:"error,omitempty"`
	NotBefore    time.Time  `json:"not_before"`
	CreatedAt    time.Time  `json:"created_at"`
	FinishedAt   *time.Time `json:"finished_at,omitempty"`
	OmittedCount int        `json:"omitted_count,omitempty"`
}

type InboxRulePause struct {
	RuleID string `json:"rule_id"`
}

// InboxFlowRuns (GET /api/v1/inbox/flow/runs) are a rule's latest handlings, newest first; also a retried run's rows.
type InboxFlowRuns struct {
	Runs []InboxDeliverySummary `json:"runs"`
}

// InboxFlowSummary is the consumers in a line, on the Inbox's listing while a rule runs or is paused.
type InboxFlowSummary struct {
	ActiveRules int `json:"active_rules"`
	PausedRules int `json:"paused_rules"`
	Attention   int `json:"attention"` // items whose delivery failed or may not have arrived (InboxFlowSnapshot)
}
