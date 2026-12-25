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
)

func init() {
	InboxRoutes = append(InboxRoutes, InboxFlowRoute, InboxFlowRunsRoute)
}

// Where an item came in (InboxEvent.IngestOrigin), as the manager attests it: never from a caller's JSON.
const (
	InboxFromConnector   = "connector"
	InboxFromHTTPAdapter = "http_adapter" // a push verified to speak for its adapter
	InboxFromHTTPPush    = "http_push"
)

// InboxPushSource prefixes a push's source in events and the ledger, so it never reads as a connector's id.
const InboxPushSource = "http:"

// InboxRuleDeliverToMain is the built-in consumer of a push's deliver_to_main.
const InboxRuleDeliverToMain = "builtin/deliver-to-main"

// The states of a delivery (InboxDeliverySummary.State).
const (
	InboxDeliveryPending   = "pending"
	InboxDeliveryRunning   = "running"
	InboxDeliveryDelivered = "delivered"
	InboxDeliveryFailed    = "failed"
	InboxDeliveryUncertain = "uncertain" // it may have gone out; never sent again by itself
	InboxDeliverySkipped   = "skipped"
)

// The reasons of a delivery that a declarative rule made (InboxDeliverySummary.Reason).
const (
	InboxReasonGateArchived = "gate_archived"
	InboxReasonGateRetiered = "gate_retiered"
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

// InboxFlowSnapshot (GET /api/v1/inbox/flow) is what became of the items that arrived since Since: each is counted in
// exactly one of the buckets, so they add up to Received.
type InboxFlowSnapshot struct {
	Since     time.Time `json:"since"`
	Received  int       `json:"received"`
	Muted     int       `json:"muted"`     // filed by a rule
	Waiting   int       `json:"waiting"`   // a delivery is owed or running
	Delivered int       `json:"delivered"` // delivered
	Attention int       `json:"attention"` // a delivery failed, or may or may not have gone out
	Unrouted  int       `json:"unrouted"`  // no rule took it
}

// InboxDeliverySummary is one rule's handling of one item version, as the ledger holds it.
type InboxDeliverySummary struct {
	RuleID     string     `json:"rule_id"`
	ItemID     string     `json:"item_id"`
	Version    string     `json:"version"`
	RunID      string     `json:"run_id,omitempty"`
	State      string     `json:"state"`
	Reason     string     `json:"reason,omitempty"`
	Outcome    string     `json:"outcome,omitempty"`
	Ref        string     `json:"ref,omitempty"` // session:<machine>/<session>, todo:<id>, …
	Error      string     `json:"error,omitempty"`
	NotBefore  time.Time  `json:"not_before"`
	CreatedAt  time.Time  `json:"created_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// InboxFlowRuns (GET /api/v1/inbox/flow/runs) are a rule's latest handlings, newest first.
type InboxFlowRuns struct {
	Runs []InboxDeliverySummary `json:"runs"`
}
