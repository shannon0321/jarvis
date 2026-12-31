package assistantwire

import (
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/shannon0321/jarvis/server/internal/connectorwire"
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

// The built-in consumers: a push's deliver_to_main, the owner's "Send to Main", and bound_todo, which sends an item to
// the open to-do bound to it.
const (
	InboxRuleDeliverToMain = "builtin/deliver-to-main"
	InboxRuleOwnerSend     = "builtin/owner-send"
	InboxRuleBoundTodo     = "builtin/bound-todo"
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
	InboxReasonUnbound      = "unbound" // no open to-do was bound to it when its bound_todo send came up
	CodeInboxRateLimited    = "rate_limited"
)

// What became of a version bound_todo sent to a to-do (InboxTodoForward.Status).
const (
	InboxForwardSent     = "forwarded"
	InboxForwardQueued   = "queued"
	InboxForwardResumed  = "resumed"
	InboxForwardFallback = "fallback" // handed to the conversation that supervises the to-do
	InboxForwardFailed   = "failed"   // nothing took it: it did not go
)

// InboxTodoForward notes on an item what became of the version bound_todo sent to a to-do.
type InboxTodoForward struct {
	TodoID       string    `json:"todo_id"`
	TodoTitle    string    `json:"todo_title,omitempty"`
	CanonicalURL string    `json:"canonical_url,omitempty"`
	MatchKind    string    `json:"match_kind,omitempty"` // pull_request | issue
	Status       string    `json:"status"`
	MachineID    string    `json:"machine_id,omitempty"`
	SessionID    string    `json:"session_id,omitempty"`
	Reason       string    `json:"reason,omitempty"`
	ForwardedAt  time.Time `json:"forwarded_at"`
	Last         string    `json:"last,omitempty"` // internal bookkeeping, omitted from listed()
}

// InboxBoundItem is an open item as bound_todo reads it: the event of the version it holds, and what names the to-do it
// belongs to.
type InboxBoundItem struct {
	Event InboxEvent `json:"event"`
	// Last is the item's newest entry, "" for one that never changes.
	Last string `json:"last,omitempty"`
	// TodoID is the to-do the item is linked to. ThreadPage is the page of a GitHub discussion whose new messages go to
	// that to-do's worker too: "" for any other item, a bot's, one Persona replied to, and a version the item already
	// held when the manager read it.
	TodoID     string `json:"todo_id,omitempty"`
	ThreadPage string `json:"thread_page,omitempty"`
	// Links are the source's own pages of the item and Thread a GitHub item's owner/repo#N. The title, preview, body
	// and context may name pull requests and issues too.
	Links   []string `json:"links,omitempty"`
	Thread  string   `json:"thread,omitempty"`
	Title   string   `json:"title,omitempty"`
	Preview string   `json:"preview,omitempty"`
	Body    string   `json:"body,omitempty"`
	Context string   `json:"context,omitempty"`
	// Who wrote it, to leave out the owner's own words. Own: Persona posted it, or the owner answered or sent it.
	Sender  string              `json:"sender,omitempty"`
	Account string              `json:"account,omitempty"`
	Mail    *InboxBoundMail     `json:"mail,omitempty"`
	Tags    []connectorwire.Tag `json:"tags,omitempty"`
	Own     bool                `json:"own,omitempty"`
	// Sent is what became of the version last sent to a to-do.
	Sent *InboxTodoForward `json:"sent,omitempty"`
}

// InboxBoundMail is a mail item's message and author.
type InboxBoundMail struct {
	MessageID  string `json:"message_id,omitempty"`
	Author     string `json:"author,omitempty"`
	AuthorName string `json:"author_name,omitempty"`
}

// InboxItemVersion names what an item holds: it changes when something new comes into it (last).
func InboxItemVersion(id, last string) string {
	sum := sha256.Sum256([]byte(id + "\x00" + last))
	return hex.EncodeToString(sum[:8])
}

// InboxEvent is a new version of an item, as a consumer rule sees it.
type InboxEvent struct {
	// DeliveryID addresses a single version in the specialist's Inbox tools.
	DeliveryID   string `json:"delivery_id,omitempty"`
	Tier         string `json:"tier,omitempty"`
	ItemID       string `json:"item_id"`
	Version      string `json:"version"`
	IngestOrigin string `json:"ingest_origin"`
	// Source is a connector's id, or InboxPushSource followed by a push's source.
	Source    string `json:"source"`
	AdapterID string `json:"adapter_id,omitempty"`
	// ThreadKey names the conversation, namespaced by where it came in.
	ThreadKey string `json:"thread_key"`
	// Trust is the legacy hook field. ClaimedTrust is what a push said of itself and grants no permissions.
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

// AddressedTo authorizes the receiving specialist both during admission and after acknowledgement.
func (r InboxDeliverySummary) AddressedTo(ref string) bool {
	return r.Ref == ref && (r.State == InboxDeliveryRunning || r.State == InboxDeliveryDelivered)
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
