package inboxingest

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/extwire"
)

// The kinds of conversation a channel message may come from.
var channelKinds = []string{"im_dm", "im_group", "im_topic", "email", "webhook"}

// addressees are the roles a channel message may address (addressed_to).
var addressees = []string{"owner", "assistant", "both", "cc"}

var trustLevels = []string{assistantwire.TrustOwnerVerified, assistantwire.TrustExternalUntrusted, assistantwire.TrustSystem}

const (
	maxChannelMetaBytes = 24 << 10
	maxMentions         = 100
	maxAttachments      = 20
)

// channelMeta is the "channel" object an ingested item's metadata carries: where the message came from, as the
// adapter described it.
type channelMeta struct {
	AdapterID    string                             `json:"adapter_id"`
	AccountID    string                             `json:"account_id,omitempty"`
	ChannelKind  string                             `json:"channel_kind,omitempty"`
	ExternalID   string                             `json:"external_id"`
	Conversation *assistantwire.ChannelConversation `json:"conversation,omitempty"`
	Mentions     json.RawMessage                    `json:"mentions,omitempty"`
	Quote        json.RawMessage                    `json:"quote,omitempty"`
	Attachments  json.RawMessage                    `json:"attachments,omitempty"`
	CanReply     bool                               `json:"can_reply"`
	ReplyTarget  json.RawMessage                    `json:"reply_target,omitempty"`
	AddressedTo  string                             `json:"addressed_to,omitempty"`
	TrustLevel   string                             `json:"trust_level"`
}

func shortID(name, v string) error {
	if utf8.RuneCountInString(v) > maxExternalIDLen || hasControlRune(v) || strings.TrimSpace(v) != v {
		return badReq("invalid_channel", name+" must be at most 256 characters without control characters or surrounding spaces")
	}
	return nil
}

func jsonOf(name string, raw json.RawMessage, open byte, maxItems int) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	if trimmed[0] != open || !json.Valid(trimmed) {
		kind := "an object"
		if open == '[' {
			kind = "an array"
		}
		return nil, badReq("invalid_channel", name+" must be "+kind)
	}
	if maxItems > 0 {
		var items []json.RawMessage
		if json.Unmarshal(trimmed, &items) != nil || len(items) > maxItems {
			return nil, badReq("invalid_channel", fmt.Sprintf("%s holds at most %d entries", name, maxItems))
		}
	}
	var b bytes.Buffer
	_ = json.Compact(&b, trimmed)
	return b.Bytes(), nil
}

// normalizeChannel checks the optional channel fields. Without adapter_id none of them may be given.
func normalizeChannel(req Request, externalID string) (*channelMeta, error) {
	if req.AdapterID == "" {
		if req.AccountID != "" || req.ChannelKind != "" || req.Conversation != nil || len(req.Mentions) > 0 || len(req.Quote) > 0 ||
			len(req.Attachments) > 0 || req.CanReply != nil || len(req.ReplyTarget) > 0 || req.TrustLevel != "" || req.AddressedTo != "" {
			return nil, badReq("invalid_channel", "the channel fields need adapter_id")
		}
		return nil, nil
	}
	if !extwire.ValidAdapterID(req.AdapterID) {
		return nil, badReq("invalid_channel", "adapter_id must be 1-64 lower-case letters, digits, dots, underscores or hyphens")
	}
	m := &channelMeta{AdapterID: req.AdapterID, AccountID: req.AccountID, ChannelKind: req.ChannelKind, ExternalID: externalID,
		TrustLevel: req.TrustLevel, CanReply: req.CanReply == nil || *req.CanReply}
	if slices.Contains(addressees, req.AddressedTo) {
		m.AddressedTo = req.AddressedTo
	}
	if m.TrustLevel == "" {
		m.TrustLevel = assistantwire.TrustExternalUntrusted
	}
	if !slices.Contains(trustLevels, m.TrustLevel) {
		return nil, badReq("invalid_channel", "trust_level must be owner_verified, external_untrusted or system")
	}
	if m.ChannelKind != "" && !slices.Contains(channelKinds, m.ChannelKind) {
		return nil, badReq("invalid_channel", "channel_kind must be one of "+strings.Join(channelKinds, ", "))
	}
	if err := shortID("account_id", m.AccountID); err != nil {
		return nil, err
	}
	if c := req.Conversation; c != nil {
		if c.ID == "" {
			return nil, badReq("invalid_channel", "conversation.id is required with a conversation")
		}
		for name, v := range map[string]string{"conversation.id": c.ID, "conversation.name": c.Name, "conversation.thread_id": c.ThreadID,
			"conversation.root_message_id": c.RootMessageID, "conversation.parent_message_id": c.ParentMessageID} {
			if err := shortID(name, v); err != nil {
				return nil, err
			}
		}
		if len(c.URL) > maxURLLen || hasControlRune(c.URL) {
			return nil, badReq("invalid_channel", "conversation.url must be at most 2048 characters")
		}
		conv := *c
		m.Conversation = &conv
	}
	var err error
	if m.Mentions, err = jsonOf("mentions", req.Mentions, '[', maxMentions); err != nil {
		return nil, err
	}
	if m.Attachments, err = jsonOf("attachments", req.Attachments, '[', maxAttachments); err != nil {
		return nil, err
	}
	if m.Quote, err = jsonOf("quote", req.Quote, '{', 0); err != nil {
		return nil, err
	}
	if m.ReplyTarget, err = jsonOf("reply_target", req.ReplyTarget, '{', 0); err != nil {
		return nil, err
	}
	if raw, _ := json.Marshal(m); len(raw) > maxChannelMetaBytes {
		return nil, badReq("invalid_channel", "the channel fields must be at most 24 KiB together")
	}
	return m, nil
}

// addChannel records a channel message's channel in the item's metadata and context.
func addChannel(n *normalized) error {
	m := n.channel
	if m == nil {
		return nil
	}
	merged, err := jsonv2.Marshal(struct {
		Channel *channelMeta   `json:"channel"`
		Other   jsontext.Value `json:",embed"`
	}{Channel: m, Other: jsontext.Value(n.spec.Metadata)}, json.DefaultOptionsV1())
	if err != nil {
		return badReq("invalid_metadata", "metadata must be a valid JSON object")
	}
	n.spec.Metadata = merged
	var b strings.Builder
	b.WriteString(n.spec.Context)
	fmt.Fprintf(&b, "\n\nChannel: %s", m.AdapterID)
	if m.Conversation != nil {
		fmt.Fprintf(&b, " / %s", m.Conversation.ID)
		if m.Conversation.Name != "" {
			fmt.Fprintf(&b, " (%s)", m.Conversation.Name)
		}
	}
	fmt.Fprintf(&b, "\nTrust: %s", m.TrustLevel)
	n.spec.Context = clipRunes(b.String(), maxContextRunes)
	return nil
}
