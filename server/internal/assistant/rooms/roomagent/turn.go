package roomagent

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// causeRoot begins the root of a turn that a colleague's words caused; Rights reads it wherever that turn's effects
// go, an Agent's included.
const causeRoot = "shared-chat:"

// Tell is rooms.Dependencies.Tell: it brings the chat's new lines into its conversation, opening one when there is
// none or the one there was is gone. rooms.ErrBusy while the conversation is at work.
func (d *Domain) Tell(ctx context.Context, t rooms.Turn) (string, error) {
	conversations := d.deps.Conversations
	session := t.Session
	if session != "" {
		switch seen := conversations.Look(ctx, session); {
		case seen.Gone && !d.justOpened(session):
			session = ""
		case seen.Busy:
			d.wait(session, true)
			return "", rooms.ErrBusy
		}
		d.wait(t.Session, false)
	}
	opening := session == ""
	m, err := d.message(ctx, t, opening)
	if err != nil {
		return "", err
	}
	if !opening {
		return session, conversations.Send(ctx, session, m)
	}
	id := conversationID(t.Room.Me.Side, t.Room.ID, t.Session)
	d.remember(id, t.Room.ID) // before it starts: its first list of tools is a chat's
	if seen := conversations.Look(ctx, id); seen.Known {
		// A start whose answer was lost: the conversation is there, so the lines go into it.
		if seen.Busy {
			return "", rooms.ErrBusy
		}
		return id, conversations.Send(ctx, id, m)
	}
	got, err := conversations.Start(ctx, id, m)
	if err != nil {
		return "", err
	}
	d.remember(got, t.Room.ID)
	return got, nil
}

// conversationID is the id a chat's conversation starts under: the same for a retry of the same opening, another one
// after a conversation that is gone. side is ours: the other installation has the same chat and must not get the id.
func conversationID(side, room, previous string) string {
	sum := sha256.Sum256([]byte("shared-chat-conversation\x00" + side + "\x00" + room + "\x00" + previous))
	b := sum[:16]
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80 // a UUID, as Claude Code takes a session's id
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// message is the turn as the conversation reads it, and whose turn it is.
func (d *Domain) message(ctx context.Context, t rooms.Turn, opening bool) (Message, error) {
	with := other(t.Room)
	title := i18n.T(d.deps.Lang(ctx), "assistant-roomagent.conversation_title", i18n.Args{"name": i18n.Verbatim(with.Name)})
	turn := prompts.RoomTurn{RoomPeople: people(t.Room), ID: t.OnceID, Title: title, Room: t.Room.ID, Opening: opening, Left: t.Earlier}
	outside := false // a colleague's words are in the message
	if opening {
		page, err := d.deps.Rooms().Read(ctx, t.Room.ID, 0)
		if err != nil {
			return Message{}, err
		}
		turn.Left = turn.Left || page.Earlier // the page leaves out older lines of a long chat
		for _, l := range page.Lines {
			if l.Held != "" || l.Kind == assistantwire.RoomKindEvent ||
				slices.ContainsFunc(t.Lines, func(n rooms.LineOf) bool { return n.ID == l.ID }) {
				continue
			}
			turn.Before = append(turn.Before, d.line(ctx, t.Room, l))
			outside = outside || !l.Mine
		}
	}
	for _, l := range t.Lines {
		turn.Lines = append(turn.Lines, d.line(ctx, t.Room, l))
		outside = outside || !l.Mine
	}
	for _, w := range d.deps.Todos.Waiting(ctx, t.Room.ID) {
		turn.Waiting = append(turn.Waiting, prompts.RoomTodo{ID: w.ID, Title: w.Title})
	}
	m := Message{Text: prompts.RenderRoomTurn(turn), Title: title, OnceID: t.OnceID,
		Source: proto.MessageSource{Kind: proto.SourceRoom, Title: with.Name, TurnID: t.OnceID,
			Origin: proto.MessageOrigin{Kind: "room", Transport: "relay", Visibility: "internal", Notify: "silent"}}}
	switch {
	case t.Owner != nil && !outside:
		m.Owner = t.Owner
	case outside || len(t.Lines) > 0:
		m.Cause = hookwire.CausalContext{RootID: causeRoot + t.OnceID, Trust: hookwire.TrustExternalUntrusted}
	}
	return m, nil
}

// people are the chat's four names.
func people(r rooms.Room) prompts.RoomPeople {
	with := other(r)
	return prompts.RoomPeople{Owner: r.Me.Name, Assistant: r.Me.Assistant, Other: with.Name, OtherAssistant: with.Assistant}
}

// line is l of chat r as a prompt shows it.
func (d *Domain) line(ctx context.Context, r rooms.Room, l rooms.LineOf) prompts.RoomLine {
	out := prompts.RoomLine{Seq: l.Seq, At: l.At.In(d.deps.Location(ctx)).Format("01-02 15:04"), Name: l.Name, Mine: l.Mine,
		Assistant: l.Assistant, Waiting: l.Held == assistantwire.RoomHeldOwner}
	if l.Mine {
		out.Person = r.Me.Name
	} else {
		out.Person = other(r).Name
	}
	if l.Kind == assistantwire.RoomKindTask {
		out.Card, out.Title, out.State = true, l.Title, l.State
		return out
	}
	out.Text = prompts.RoomText(l.Text)
	return out
}
