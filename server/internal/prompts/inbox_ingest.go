package prompts

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

var (
	externalMsgTagRe     = lazyre.New(`(?i)<\s*(/?)\s*persona-untrusted-external-message\b`)
	externalContextTagRe = lazyre.New(`(?i)<\s*(/?)\s*persona-(context|envelope)\b`)
)

// ExternalInboxMessage is an external HTTP-ingested message delivered to the
// main conversation inside a canonical inbox envelope and untrusted-data fence.
type ExternalInboxMessage struct {
	Language     string
	ID           string
	ItemID       string
	Source       string
	ExternalID   string
	Sender       string
	Title        string
	Timestamp    string
	Metadata     string
	Content      string
	OmittedCount int
}

func sanitizeUntrustedExternalText(s string) string {
	s = externalMsgTagRe.ReplaceAllString(s, `<${1}persona_untrusted_external_message`)
	s = externalContextTagRe.ReplaceAllString(s, `<${1}persona_${2}`)
	return s
}

func sanitizeUntrustedExternalLine(s string) string {
	s = strings.NewReplacer("\r", " ", "\n", " ").Replace(strings.TrimSpace(s))
	return sanitizeUntrustedExternalText(s)
}

// RenderExternalInboxMessage renders an external HTTP inbox message wrapped in
// a canonical Persona envelope (channel "inbox", kind "external_message") and
// an untrusted-content fence so neither the model nor transcripts mistake it
// for owner-authored instructions.
func RenderExternalInboxMessage(m ExternalInboxMessage) string {
	return renderInboxMessage("inbox/external_message", m)
}

// RenderOwnerSentInboxMessage renders an Inbox item the owner sent to the main
// conversation ("Send to Main"), in the same envelope and fence: the words are
// still the sender's, only the sending is the owner's.
func RenderOwnerSentInboxMessage(m ExternalInboxMessage) string {
	return renderInboxMessage("inbox/owner_send", m)
}

func RenderObservedInboxBatch(m ExternalInboxMessage) string {
	return renderInboxMessage("inbox/observe", m)
}

func renderInboxMessage(name string, m ExternalInboxMessage) string {
	safe := ExternalInboxMessage{
		Language:     m.Language,
		ID:           m.ID,
		ItemID:       sanitizeUntrustedExternalLine(m.ItemID),
		Source:       sanitizeUntrustedExternalLine(m.Source),
		ExternalID:   sanitizeUntrustedExternalLine(m.ExternalID),
		Sender:       sanitizeUntrustedExternalLine(m.Sender),
		Title:        sanitizeUntrustedExternalLine(m.Title),
		Timestamp:    sanitizeUntrustedExternalLine(m.Timestamp),
		Metadata:     sanitizeUntrustedExternalLine(m.Metadata),
		Content:      sanitizeUntrustedExternalText(strings.TrimSpace(m.Content)),
		OmittedCount: m.OmittedCount,
	}
	envelopeTitle := safe.Source
	if safe.Title != "" {
		envelopeTitle = safe.Source + " · " + safe.Title
	}
	body := render(name, safe)
	return FormatPersonaEnvelope(proto.PersonaEnvelope{
		V:       1,
		ID:      m.ID,
		Channel: proto.EnvelopeChannelInbox,
		Kind:    "external_message",
		Title:   clipRunes(envelopeTitle, 100),
		Args: map[string]string{
			"inbox_item_id": safe.ItemID,
			"source":        safe.Source,
		},
	}, body)
}
