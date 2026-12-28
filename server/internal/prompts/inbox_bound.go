package prompts

import "github.com/shannon0321/jarvis/server/internal/proto"

// BoundInboxMessage is an Inbox item bound_todo sends to a to-do's agent with its source.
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
		"Task": sanitizeInboxLine(m.Task), "TodoID": sanitizeInboxLine(m.TodoID), "URL": sanitizeInboxLine(m.URL), "Reason": sanitizeInboxLine(m.Reason),
		"Event": boundEvent(m.BoundInboxMessage),
	}))
}

func boundEvent(m BoundInboxMessage) string {
	return render("inbox/bound_todo", BoundInboxMessage{ItemID: sanitizeInboxLine(m.ItemID), Source: sanitizeInboxLine(m.Source),
		Title: sanitizeInboxLine(m.Title), Author: sanitizeInboxLine(m.Author), URL: sanitizeInboxLine(m.URL), Match: sanitizeInboxLine(m.Match),
		TodoID: sanitizeInboxLine(m.TodoID), Content: escapePersonaTags(m.Content)})
}

// boundEnvelope is the Inbox envelope every external message goes in (renderInboxMessage).
func boundEnvelope(m BoundInboxMessage, body string) string {
	source, title := sanitizeInboxLine(m.Source), sanitizeInboxLine(m.Title)
	if title != "" {
		title = source + " · " + title
	} else {
		title = source
	}
	return FormatPersonaEnvelope(proto.PersonaEnvelope{V: 1, ID: m.ID, Channel: proto.EnvelopeChannelInbox,
		Kind: "external_message", Title: clipRunes(title, 100),
		Args: map[string]string{"inbox_item_id": sanitizeInboxLine(m.ItemID), "source": source}}, body)
}
