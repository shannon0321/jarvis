package prompts

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

var personaContextTag = lazyre.New(`(?i)<\s*(/?)\s*persona-(context|envelope)\b`)

// ExternalInboxMessage is an Inbox item delivered in a canonical Persona envelope.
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
	Instructions string
	ReadOnly     bool
}

func escapePersonaTags(s string) string {
	return personaContextTag.ReplaceAllString(s, `<${1}persona_${2}`)
}

func sanitizeInboxLine(s string) string {
	s = strings.NewReplacer("\r", " ", "\n", " ").Replace(strings.TrimSpace(s))
	return escapePersonaTags(s)
}

// RenderExternalInboxMessage renders a message sent to Main by an HTTP Inbox caller.
func RenderExternalInboxMessage(m ExternalInboxMessage) string {
	return renderInboxMessage("inbox/external_message", m)
}

// RenderOwnerSentInboxMessage renders an Inbox item the owner sent to the main
// conversation ("Send to Main"), in the same envelope: the words are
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
		ItemID:       sanitizeInboxLine(m.ItemID),
		Source:       sanitizeInboxLine(m.Source),
		ExternalID:   sanitizeInboxLine(m.ExternalID),
		Sender:       sanitizeInboxLine(m.Sender),
		Title:        sanitizeInboxLine(m.Title),
		Timestamp:    sanitizeInboxLine(m.Timestamp),
		Metadata:     sanitizeInboxLine(m.Metadata),
		Content:      escapePersonaTags(strings.TrimSpace(m.Content)),
		OmittedCount: m.OmittedCount,
		Instructions: escapePersonaTags(m.Instructions),
		ReadOnly:     m.ReadOnly,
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

func RenderInboxTriage(m ExternalInboxMessage) string { return renderInboxMessage("inbox/triage", m) }
func RenderInboxEscalation(m ExternalInboxMessage) string {
	return renderInboxMessage("inbox/escalation", m)
}
