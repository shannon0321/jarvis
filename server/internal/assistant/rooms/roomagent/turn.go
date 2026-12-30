package roomagent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// causeRoot begins the root of a turn that a colleague's words caused; Rights reads it wherever that turn's effects
// go, an Agent's included.
const causeRoot = "shared-chat:"

const quoteRunes = 280

// Tell is rooms.Dependencies.Tell: it brings the chat's new lines into its conversation, opening one when there is
// none or the one there was is gone. rooms.ErrBusy while the conversation is at work.
func (d *Domain) Tell(ctx context.Context, t rooms.Turn) (string, error) {
	if t.Local != nil {
		if t.Local.Conflict != "" {
			return t.Session, d.deps.Todos.Conflict(t.Session, t.Room.ID, t.Local.Conflict)
		}
		return t.Session, d.deps.Todos.Answered(ctx, t.Room.ID, t.Local.Track, t.Call.ID)
	}
	conversations := d.deps.Conversations
	session := t.Session
	var seen Seen
	var err error
	if session != "" {
		seen, err = conversations.Look(ctx, session)
		if err != nil {
			return "", err
		}
		if d.sessionGone(session, seen) {
			session = ""
		}
	}
	opening := session == ""
	if opening {
		session = conversationID(t.Room.Me.Side, t.Room.ID, t.Session)
		if t.Bind != nil {
			if err := t.Bind(session, ""); err != nil {
				return "", err
			}
		}
		d.remember(session, t.Room.ID)
		seen, err = conversations.Look(ctx, session)
		if err != nil {
			return "", err
		}
	}
	if seen.Busy {
		return session, rooms.ErrBusy
	}
	m, err := d.message(ctx, t, opening)
	if err != nil {
		return "", err
	}
	if opening && seen.Row == nil {
		session, err = conversations.Start(ctx, session, m.Title)
		if err != nil {
			return "", err
		}
		d.remember(session, t.Room.ID)
	}
	if m.OnceID == "" {
		return session, nil
	}
	if t.Bind != nil {
		if err := t.Bind(session, m.OnceID); err != nil {
			return "", err
		}
	}
	return session, conversations.Send(ctx, session, m)
}

// CheckWait distinguishes a lost conversation from an unobserved one.
func (d *Domain) CheckWait(ctx context.Context, session string) error {
	seen, err := d.deps.Conversations.Look(ctx, session)
	if err != nil {
		return err
	}
	if d.sessionGone(session, seen) {
		return nil
	}
	if seen.Row == nil {
		return errUnavailable
	}
	if seen.Busy {
		return rooms.ErrBusy
	}
	return nil
}

func (d *Domain) sessionGone(session string, seen Seen) bool {
	return seen.Gone && !d.justOpened(session)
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
	name, title := t.Room.Name, t.Room.Name // a group's
	if !t.Room.Group() {
		name = other(t.Room).Name
		title = i18n.T(d.deps.Lang(ctx), "assistant-roomagent.conversation_title", i18n.Args{"name": i18n.Verbatim(name)})
	}
	if t.OnceID == "" {
		return Message{Title: title}, nil
	}
	turn := prompts.RoomTurn{RoomPeople: people(t.Room), ID: t.OnceID, Title: title, Room: t.Room.ID, Opening: opening || t.First, Left: t.Earlier}

	turn.Call = d.line(ctx, t.Call)
	turn.TasksReady = t.Room.TasksReady
	if t.Call.Task != nil {
		data, _ := json.Marshal(struct {
			*assistantwire.RoomTaskSummary
			Progress *assistantwire.RoomTaskAction `json:"latest_update,omitempty"`
			Links    []assistantwire.RoomTaskLink  `json:"request_links,omitempty"`
		}{t.Call.Task, t.Call.Progress, t.Call.Links})
		turn.Task = string(data)
	}
	if t.Quote != nil {
		quote := *t.Quote
		quote.Text = textfmt.Clip(quote.Text, quoteRunes)
		line := d.line(ctx, quote)
		turn.Quote = &line
	}
	turn.Returned = t.Returned
	for _, q := range t.Questions {
		turn.Ended = append(turn.Ended, d.question(ctx, t.Room, q))
	}
	for _, l := range t.Lines {
		turn.Lines = append(turn.Lines, d.line(ctx, l))
	}
	for _, w := range d.deps.Todos.Waiting(ctx, t.Room.ID) {
		turn.Waiting = append(turn.Waiting, prompts.RoomTodo{ID: w.ID, Title: w.Title})
	}
	text := prompts.RenderRoomTurn(turn)
	if t.Call.Kind == assistantwire.RoomKindTask {
		text = prompts.RenderRoomResult(prompts.RoomResult{Title: t.Call.Title, Note: t.Result})
	}
	m := Message{Files: t.Call.Files, Text: text, Title: title, OnceID: t.OnceID,
		Source: *RoomSource(name, t.OnceID)}
	if t.Owner != nil {
		m.Owner = t.Owner
	} else {
		m.Cause = ExternalCause(t.OnceID)
	}
	return m, nil
}

// people are the chat's names: the two of each side, or a group's.
func people(r rooms.Room) prompts.RoomPeople {
	out := prompts.RoomPeople{Owner: r.Me.Name, Assistant: r.Me.Assistant}
	if !r.Group() {
		with := other(r)
		out.Other, out.OtherAssistant, out.OtherTeam = with.Name, with.Assistant, with.Team
		return out
	}
	out.Group = r.Name
	for _, p := range r.Others {
		out.Members = append(out.Members, prompts.RoomMember{Name: p.Name, Assistant: p.Assistant, Team: p.Team})
		if slices.Contains(r.Unlinked, p.Side) {
			out.Unlinked = append(out.Unlinked, p.Name)
		}
	}
	return out
}

// when is a time as a prompt shows it.
func (d *Domain) when(ctx context.Context, t time.Time) string {
	return t.In(d.deps.Location(ctx)).Format("01-02 15:04")
}

// line is l as a prompt shows it.
func (d *Domain) line(ctx context.Context, l rooms.LineOf) prompts.RoomLine {
	out := prompts.RoomLine{ID: l.ID, Seq: l.Seq, At: d.when(ctx, l.At), Name: l.Name, Person: l.Person, Mine: l.Mine,
		Assistant: l.Assistant, Ask: l.Kind == assistantwire.RoomKindAsk, Outcome: l.Outcome, RoomTaskID: l.RoomTaskID, Repeated: l.RepeatedRequest, Stopped: l.Stopped}
	for _, reply := range l.Replies {
		out.Replies = append(out.Replies, d.line(ctx, reply))
	}
	if l.Kind == assistantwire.RoomKindTask {
		out.Card, out.Title, out.State = true, l.Title, l.State
		return out
	}
	out.Text = prompts.RoomText(l.Text)
	return out
}

// RoomSource binds a public response to the server-issued turn identity.
func RoomSource(name, id string) *proto.MessageSource {
	return &proto.MessageSource{Kind: proto.SourceRoom, Title: name, TurnID: id, Origin: proto.MessageOrigin{Kind: "room", Transport: "relay", Visibility: "internal", Notify: "silent"}}
}

// ExternalCause keeps replies and task results outside the owner's authority.
func ExternalCause(id string) hookwire.CausalContext {
	return hookwire.CausalContext{RootID: causeRoot + id, Trust: hookwire.TrustExternalUntrusted}
}
