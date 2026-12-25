package assistantwire

import (
	"encoding/json"
	"time"
)

// InboxMessagesPath and InboxMessagesRoute expose the standardized external
// HTTP message ingestion endpoint, relayed automatically to the manager.
const (
	InboxMessagesPath  = "/api/v1/inbox/messages"
	InboxMessagesRoute = "POST " + InboxMessagesPath
)

func init() {
	InboxRoutes = append(InboxRoutes, InboxMessagesRoute)
}

// The trust levels an inbound channel message may declare.
const (
	TrustOwnerVerified     = "owner_verified"
	TrustExternalUntrusted = "external_untrusted"
	TrustSystem            = "system"
)

// ChannelConversation is the external conversation an inbound channel message came from.
type ChannelConversation struct {
	ID              string `json:"id"`
	Name            string `json:"name,omitempty"`
	ThreadID        string `json:"thread_id,omitempty"`
	RootMessageID   string `json:"root_message_id,omitempty"`
	ParentMessageID string `json:"parent_message_id,omitempty"`
	URL             string `json:"url,omitempty"`
}

// InboxHTTPItem is the normalized input for the Inbox row in an HTTP ingestion transaction.
type InboxHTTPItem struct {
	ID            string
	Last          string
	Source        string
	ExternalID    string
	SenderDisplay string
	SenderDetail  string
	Title         string
	Preview       string
	Body          string
	Context       string
	URL           string
	Metadata      json.RawMessage
	Timestamp     time.Time
	ArrivedAt     time.Time

	// The channel a push names: AdapterID only when the credential was verified to speak for it, the rest as that
	// adapter said (none without one). ClaimedTrust grants nothing.
	AdapterID    string
	ChannelKind  string
	Conversation *ChannelConversation
	AddressedTo  string
	ClaimedTrust string
}
