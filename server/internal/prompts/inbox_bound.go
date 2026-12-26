package prompts

import (
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

var boundEventCloseRe = lazyre.New(`(?i)</\s*persona-untrusted-inbox-event\s*>`)

// BoundInboxMessage is an Inbox item bound_todo sends to a to-do's agent: somebody else's words, in a fence and an
// envelope that say so, so neither the model nor transcripts take them for the owner's.
type BoundInboxMessage struct {
	ID, ItemID, Source, Title, Author, URL, Match, TodoID, Content string
}

// RenderBoundInboxMessage is that message.
func RenderBoundInboxMessage(m BoundInboxMessage) string {
	return boundEnvelope(m, boundEvent(m))
}

// BoundInboxFallback tells the conversation that supervises a to-do about an item its agent could not take.
type BoundInboxFallback struct {
	BoundInboxMessage
	Task, Reason string
}

// RenderBoundInboxFallback is that message.
func RenderBoundInboxFallback(m BoundInboxFallback) string {
	return boundEnvelope(m.BoundInboxMessage, render("inbox/bound_todo_fallback", map[string]any{
		"Task": boundLine(m.Task), "TodoID": boundLine(m.TodoID), "URL": boundLine(m.URL), "Reason": boundLine(m.Reason),
		"Event": boundEvent(m.BoundInboxMessage),
	}))
}

// boundEvent is the fenced event: nothing in it can close the fence or open a context block of Persona's.
func boundEvent(m BoundInboxMessage) string {
	return render("inbox/bound_todo", BoundInboxMessage{ItemID: boundLine(m.ItemID), Source: boundLine(m.Source),
		Title: boundLine(m.Title), Author: boundLine(m.Author), URL: boundLine(m.URL), Match: boundLine(m.Match),
		TodoID: boundLine(m.TodoID), Content: boundEventCloseRe.ReplaceAllString(sanitizeUntrustedExternalText(m.Content),
			`<\/persona-untrusted-inbox-event>`)})
}

func boundLine(s string) string {
	return boundEventCloseRe.ReplaceAllString(sanitizeUntrustedExternalLine(s), `<\/persona-untrusted-inbox-event>`)
}

// boundEnvelope is the Inbox envelope every external message goes in (renderInboxMessage).
func boundEnvelope(m BoundInboxMessage, body string) string {
	source, title := sanitizeUntrustedExternalLine(m.Source), sanitizeUntrustedExternalLine(m.Title)
	if title != "" {
		title = source + " · " + title
	} else {
		title = source
	}
	return FormatPersonaEnvelope(proto.PersonaEnvelope{V: 1, ID: m.ID, Channel: proto.EnvelopeChannelInbox,
		Kind: "external_message", Title: clipRunes(title, 100),
		Args: map[string]string{"inbox_item_id": sanitizeUntrustedExternalLine(m.ItemID), "source": source}}, body)
}
