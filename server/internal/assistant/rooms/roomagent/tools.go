package roomagent

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/mcpwait"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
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
		RoomID     string `json:"room_id"`
		LineID     string `json:"line_id"`
		After      int64  `json:"after"`
		Before     int64  `json:"before"`
		Tasks      string `json:"tasks"`
		RoomTaskID string `json:"room_task_id"`
	}
	if err := decode(assistantwire.RoomReadTool, args, &in); err != nil {
		return "", err
	}
	chats := d.deps.Rooms()
	switch {
	case in.LineID != "" && (in.Tasks != "" || in.RoomTaskID != "" || in.After != 0 || in.Before != 0):
		return "", errors.New("room_read: use line_id alone to reconcile a local task action")
	case in.After < 0 || in.Before < 0:
		return "", errors.New("room_read: cursors must be nonnegative")
	case in.Tasks != "" && in.Tasks != "recent" && in.Tasks != "active" && in.Tasks != "waiting":
		return "", errors.New("room_read: tasks must be active, waiting or recent")
	case in.Tasks != "" && (in.RoomTaskID != "" || in.After != 0) || in.Tasks == "" && in.Before != 0:
		return "", errors.New("room_read: use tasks with before or room_task_id with after")
	}
	room, err := d.chat(ctx, assistantwire.RoomReadTool, session, in.RoomID)
	if err != nil {
		return "", err
	}
	if room.ID == "" {
		if in.Tasks != "" || in.RoomTaskID != "" || in.LineID != "" {
			return "", errors.New("room_read: name the chat with room_id")
		}
		return d.list(ctx)
	}
	if in.LineID != "" {
		said, err := chats.TaskVerdict(ctx, room.ID, in.LineID)
		if err != nil {
			return sendError(room, err, said)
		}
		return prompts.RenderRoomSent(acknowledgement(room, said)), nil
	}
	if in.Tasks != "" {
		page, err := chats.TaskList(ctx, room.ID, in.Tasks, in.Before)
		if err != nil {
			return "", err
		}
		return prompts.RenderRoomTasks(room.TasksReady, publicJSON(page)), nil
	}
	if in.RoomTaskID != "" {
		page, err := chats.ReadTask(ctx, room.ID, in.RoomTaskID, in.After)
		if err != nil {
			return "", err
		}
		return prompts.RenderRoomTasks(room.TasksReady, publicJSON(page)), nil
	}
	page, err := chats.Read(ctx, room.ID, in.After)
	if err != nil {
		return "", fmt.Errorf("room_read: %w", err)
	}
	out := prompts.RoomRead{RoomPeople: people(page.Room), Room: room.ID, State: page.Room.State, After: in.After,
		Left: page.Earlier, More: page.More, TasksReady: page.Room.TasksReady, Tasks: activeSummaries(page.Tasks)}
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

// Check each public field as it leaves the outgoing hooks, including task details.
func (d *Domain) outgoing(ctx context.Context, session, room, text string) (string, error) {
	out, err := d.deps.Outgoing(ctx, session, room, text)
	if err != nil {
		return "", err
	}
	if _, echoed := textfmt.CutPromptEcho(out); echoed {
		return "", errors.New("private prompt in room message")
	}
	return out, nil
}

func (d *Domain) send(ctx context.Context, session string, args json.RawMessage) (string, error) {
	var in struct {
		RoomID     string                       `json:"room_id"`
		Text       string                       `json:"text"`
		Track      string                       `json:"track"`
		ReplyTo    string                       `json:"reply_to"`
		Outcome    string                       `json:"outcome"`
		RoomTaskID string                       `json:"room_task_id"`
		Task       *assistantwire.RoomTaskInput `json:"task"`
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
	case in.Task != nil && (in.Outcome != "" || in.RoomTaskID != "" || in.Track != ""):
		return "", errors.New("room_send: task excludes outcome, room_task_id outside task, and track")
	case in.Task != nil && (in.Task.Op == assistantwire.RoomTaskStepOp || !(assistantwire.RoomTaskAction{Op: in.Task.Op}).Known()):
		return "", errors.New("room_send: choose an authored task action")
	case in.Outcome != "" && in.Outcome != assistantwire.RoomOutcomeConclusion && in.Outcome != assistantwire.RoomOutcomeMessage:
		return "", errors.New("room_send: outcome must be conclusion or message")
	case text == "":
		return "", errors.New("room_send: text is empty")
	case utf8.RuneCountInString(text) > assistantwire.RoomTextMax:
		return "", fmt.Errorf("room_send: text has at most %d characters; send it shorter", assistantwire.RoomTextMax)
	case utf8.RuneCountInString(track) > trackMax:
		return "", fmt.Errorf("room_send: track has at most %d characters", trackMax)
	}
	if text, err = d.outgoing(ctx, session, room.ID, text); err != nil {
		return "", err
	}
	chats := d.deps.Rooms()
	d.say(session, assistantwire.RoomWriting)
	if in.Task != nil {
		if err := d.outgoingTask(ctx, session, room.ID, in.Task); err != nil {
			return "", err
		}
	}
	// Each tool occurrence has its own receipt. The unsuffixed delivery ID
	// remains reserved for the terminal transcript entry.
	say := rooms.Say{Room: room.ID, Session: session, Text: text, ReplyTo: in.ReplyTo, Decided: d.deps.Decided(session),
		Invocation: invocation(ctx), Outcome: in.Outcome, RoomTaskID: in.RoomTaskID, Task: in.Task}
	if track != "" {
		key := sha256.Sum256([]byte(room.ID + "\x00" + session + "\x00" + say.Invocation))
		say.Track = fmt.Sprintf("todo_%x", key[:8])
	}
	if id := d.deps.PublicTurn(session); id != "" && room.Session == session {
		say.OnceID, say.Answers = id, rooms.AnsweredLine(id)
	}
	said, err := chats.Send(ctx, say)
	if err != nil {
		return sendError(room, err, said)
	}
	if d.deps.Observe != nil {
		d.deps.Observe(ctx, session, room.ID, said.Cursor, said.Line)
	}
	out := acknowledgement(room, said)
	if in.RoomTaskID != "" {
		out.RoomTaskID = in.RoomTaskID
	}
	if track != "" {
		answers := with.Assistant // who is to answer
		if room.Group() {
			answers = cmp.Or(strings.Join(out.Wakes, ", "), room.Name)
		}
		id, err := d.deps.Todos.Track(ctx, Tracked{ID: say.Track, Call: said.Line, Room: room.ID, Title: track, Assistant: answers, Chat: room.Session,
			Caller: session, Asked: text})
		if err != nil {
			out.TrackError = i18n.English(err) // the line has left: it is not undone
		} else {
			out.Todo = id
		}
	}
	return prompts.RenderRoomSent(out), nil
}

func sendError(room rooms.Room, err error, said rooms.Said) (string, error) {
	switch rooms.CodeOf(err) {
	case assistantwire.CodeRoomTaskConflict:
		var conflict *rooms.Failure
		errors.As(err, &conflict)
		return prompts.RenderRoomSent(prompts.RoomSent{Status: "conflict", Line: said.Line, Snapshot: publicJSON(conflict.Task)}), nil
	case assistantwire.CodeRoomLineSecret:
		return "", errors.New("room_send: these words hold a password, a key or a private path, which never leave; send them without it")
	case assistantwire.CodeRoomClosed:
		return "", fmt.Errorf("room_send: %s is not open any more", called(room))
	}
	return "", fmt.Errorf("room_send: %w", err)
}

func acknowledgement(room rooms.Room, said rooms.Said) prompts.RoomSent {
	with := other(room)
	out := prompts.RoomSent{Other: with.Name, OtherAssistant: with.Assistant, Seq: said.Seq, Away: said.Away,
		Group: room.Group(), Line: said.Line, Status: "applied"}
	if said.Seq == 0 {
		out.Status = "pending"
	}
	if said.Task != nil {
		out.RoomTaskID = said.Task.RoomTaskID
		out.Rev = said.Task.Rev
		out.Actor = publicJSON(said.Task.NextActor)
	}
	for _, m := range said.Wakes {
		out.Wakes = append(out.Wakes, m.Name)
	}
	return out
}

// invocation uses the MCP correlator. Each call from a client without
// correlators is a separate publication even when its words are identical.
func invocation(ctx context.Context) string {
	if id := mcpwait.CallFrom(ctx); id != "" {
		return id
	}
	return identity.NewUUID()
}

func (d *Domain) outgoingTask(ctx context.Context, session, room string, task *assistantwire.RoomTaskInput) error {
	fields := []*string{&task.Title, &task.Goal, &task.Acceptance}
	for i := range task.Links {
		fields = append(fields, &task.Links[i].Label, &task.Links[i].URL)
	}
	for _, field := range fields {
		if *field == "" {
			continue
		}
		out, err := d.outgoing(ctx, session, room, *field)
		if err != nil {
			return err
		}
		*field = out
	}
	return nil
}

// Only the public wire projections are quoted in tool responses.
func publicJSON[T assistantwire.RoomTaskList | rooms.TaskRead | *assistantwire.RoomTaskSummary | *assistantwire.RoomTaskActor](v T) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// activeSummaries keeps the reducer's page boundaries, including ties.
// Steps, evidence and longer instructions are available through detail.
func activeSummaries(page assistantwire.RoomTaskList) string {
	type summary struct {
		ID      string                       `json:"room_task_id"`
		Title   string                       `json:"title"`
		State   string                       `json:"state"`
		Next    *assistantwire.RoomTaskActor `json:"next_actor"`
		Rev     int64                        `json:"rev"`
		Updated int64                        `json:"updated_seq"`
	}
	data := struct {
		assistantwire.RoomTaskPage
		Tasks []summary `json:"tasks"`
	}{page.RoomTaskPage, make([]summary, 0, len(page.Tasks))}
	for _, t := range page.Tasks {
		data.Tasks = append(data.Tasks, summary{t.RoomTaskID, t.Title, t.State, t.NextActor, t.Rev, t.UpdatedSeq})
	}
	b, _ := json.Marshal(data)
	return string(b)
}
