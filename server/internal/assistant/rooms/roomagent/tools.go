package roomagent

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// trackMax is the longest title a to-do that waits for an answer takes.
const trackMax = 200

// Tool runs room_read, room_send or room_confirm for conversation session.
func (d *Domain) Tool(ctx context.Context, session, name string, args json.RawMessage) (string, error) {
	switch name {
	case assistantwire.RoomReadTool:
		return d.read(ctx, session, args)
	case assistantwire.RoomSendTool:
		return d.send(ctx, session, args)
	case assistantwire.RoomConfirmTool:
		return d.confirm(ctx, session, args)
	}
	return "", fmt.Errorf("unknown tool %q", name)
}

// decode reads a tool's arguments, refusing one it does not have.
func decode(name string, args json.RawMessage, into any) error {
	if len(bytes.TrimSpace(args)) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// chat is the chat a call is about: the one it names, else the conversation's own.
func (d *Domain) chat(ctx context.Context, tool, session, given string) (rooms.Room, error) {
	chats := d.deps.Rooms()
	given = strings.TrimSpace(given)
	own, mine, err := chats.OfSession(ctx, session)
	if err != nil {
		return rooms.Room{}, err
	}
	switch {
	case given == "" && mine:
		return own, nil
	case given == "" && tool == assistantwire.RoomReadTool:
		return rooms.Room{}, nil
	case given == "":
		return rooms.Room{}, fmt.Errorf("%s: name the chat with room_id; call room_read without room_id to list the chats", tool)
	case mine && given == own.ID:
		return own, nil
	}
	list, err := chats.List(ctx)
	if err != nil {
		return rooms.Room{}, fmt.Errorf("%s: %w", tool, err)
	}
	if i := slices.IndexFunc(list, func(r rooms.Room) bool { return r.ID == given }); i >= 0 {
		return list[i], nil
	}
	return rooms.Room{}, fmt.Errorf("%s: there is no shared chat %q; call room_read without room_id to list them", tool, given)
}

func (d *Domain) read(ctx context.Context, session string, args json.RawMessage) (string, error) {
	var in struct {
		RoomID string `json:"room_id"`
		After  int64  `json:"after"`
	}
	if err := decode(assistantwire.RoomReadTool, args, &in); err != nil {
		return "", err
	}
	chats := d.deps.Rooms()
	if in.After < 0 {
		return "", errors.New("room_read: after is a line number, 0 or more")
	}
	room, err := d.chat(ctx, assistantwire.RoomReadTool, session, in.RoomID)
	if err != nil {
		return "", err
	}
	if room.ID == "" {
		return d.list(ctx)
	}
	page, err := chats.Read(ctx, room.ID, in.After)
	if err != nil {
		return "", fmt.Errorf("room_read: %w", err)
	}
	out := prompts.RoomRead{RoomPeople: people(page.Room), Room: room.ID, State: page.Room.State, After: in.After,
		Left: page.Earlier, More: page.More}
	for _, q := range page.Questions {
		out.Questions = append(out.Questions, d.question(ctx, page.Room, q))
	}
	for _, c := range page.Cards {
		out.Cards = append(out.Cards, d.line(ctx, c))
	}
	for _, l := range page.Lines {
		out.Next = max(out.Next, l.Seq)
		if l.Kind == assistantwire.RoomKindEvent || l.Kind == assistantwire.RoomKindContinue {
			continue
		}
		out.Lines = append(out.Lines, d.line(ctx, l))
	}
	if d.deps.Observe != nil {
		d.deps.Observe(ctx, session, room.ID, page.Cursor, "")
	}
	return prompts.RenderRoomRead(out), nil
}

func (d *Domain) list(ctx context.Context) (string, error) {
	list, err := d.deps.Rooms().List(ctx)
	if err != nil {
		return "", fmt.Errorf("room_read: %w", err)
	}
	owner := ""
	out := make([]prompts.RoomListed, 0, len(list))
	for _, r := range list {
		owner = r.Me.Name
		row := prompts.RoomListed{ID: r.ID, State: r.State, Unread: r.Unread, Group: r.Name}
		if r.Group() {
			for _, p := range r.Others {
				row.Members = append(row.Members, p.Name)
			}
		} else {
			with := other(r)
			row.Other, row.OtherAssistant, row.OtherTeam = with.Name, with.Assistant, with.Team
		}
		out = append(out, row)
	}
	return prompts.RenderRoomList(owner, out), nil
}

func (d *Domain) send(ctx context.Context, session string, args json.RawMessage) (string, error) {
	var in struct {
		RoomID  string `json:"room_id"`
		Text    string `json:"text"`
		Track   string `json:"track"`
		ReplyTo string `json:"reply_to"`
	}
	if err := decode(assistantwire.RoomSendTool, args, &in); err != nil {
		return "", err
	}
	room, err := d.chat(ctx, assistantwire.RoomSendTool, session, in.RoomID)
	if err != nil {
		return "", err
	}
	with := other(room)
	if room.State != assistantwire.RoomStateOpen {
		return "", fmt.Errorf("room_send: %s is %s, so nothing can be sent there", called(room), room.State)
	}
	text := strings.TrimSpace(in.Text)
	track := strings.TrimSpace(in.Track)
	switch {
	case text == "":
		return "", errors.New("room_send: text is empty")
	case utf8.RuneCountInString(text) > assistantwire.RoomTextMax:
		return "", fmt.Errorf("room_send: text has at most %d characters; send it shorter", assistantwire.RoomTextMax)
	case utf8.RuneCountInString(track) > trackMax:
		return "", fmt.Errorf("room_send: track has at most %d characters", trackMax)
	}
	if text, err = d.deps.Outgoing(ctx, session, room.ID, text); err != nil {
		return "", err
	}
	chats := d.deps.Rooms()
	d.say(session, assistantwire.RoomWriting)
	// An explicit reply and the automatic final answer address the same public input.
	say := rooms.Say{Room: room.ID, Session: session, Text: text, ReplyTo: in.ReplyTo, Decided: d.deps.Decided(session)}
	if id := d.deps.PublicTurn(session); id != "" && room.Session == session {
		say.OnceID, say.Answers = id, rooms.AnsweredLine(id)
	}
	said, err := chats.Send(ctx, say)
	switch rooms.CodeOf(err) {
	case assistantwire.CodeRoomLineSecret:
		return "", errors.New("room_send: these words hold a password, a key or a private path, which never leave; send them without it")
	case assistantwire.CodeRoomClosed:
		return "", fmt.Errorf("room_send: %s is not open any more", called(room))
	}
	if err != nil {
		return "", fmt.Errorf("room_send: %w", err)
	}
	if said.Repeated {
		return "", errors.New("room_send: this call already has its reply")
	}
	if d.deps.Observe != nil {
		d.deps.Observe(ctx, session, room.ID, said.Cursor, said.Line)
	}
	out := prompts.RoomSent{Other: with.Name, OtherAssistant: with.Assistant, Seq: said.Seq, Away: said.Away,
		Group: room.Group()}
	for _, m := range said.Wakes {
		out.Wakes = append(out.Wakes, m.Name)
	}
	if track != "" {
		answers := with.Assistant // who is to answer
		if room.Group() {
			answers = cmp.Or(strings.Join(out.Wakes, ", "), room.Name)
		}
		id, err := d.deps.Todos.Track(ctx, Tracked{Room: room.ID, Title: track, Assistant: answers, Chat: room.Session,
			Caller: session, Asked: text})
		if err != nil {
			out.TrackError = i18n.English(err) // the line has left: it is not undone
		} else {
			out.Todo = id
		}
	}
	return prompts.RenderRoomSent(out), nil
}
