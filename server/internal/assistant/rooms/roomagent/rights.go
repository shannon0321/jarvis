package roomagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
)

// Main is a room-only agent_send address for one-way notices.
const Main = "main"

// Right is what a call whose turn a colleague's words caused may do.
type Right int

// What Rights answers.
const (
	Usual    Right = iota // as any call caused by outside content
	Pass                  // asks nobody: the chat's own reply, a question for the owner
	AskOwner              // asks the owner first, though its tool usually does not
)

// Rights says what a call of tool by session does with cause behind its turn.
func (d *Domain) Rights(session string, cause hookwire.CausalContext, tool string, args json.RawMessage) Right {
	words := d.Words(session, cause)
	if words == "" {
		return Usual
	}
	room, chat := d.RoomOf(session)
	switch tool {
	case assistantwire.RoomSendTool, assistantwire.RoomConfirmTool:
		var a struct {
			RoomID string `json:"room_id"`
		}
		if chat && json.Unmarshal(args, &a) == nil && (a.RoomID == "" || a.RoomID == room) {
			return Pass
		}
	case "decision_request":
		if chat {
			return Pass
		}
	case "task_plan":
		var plan planArgs
		if json.Unmarshal(args, &plan) == nil && slices.ContainsFunc(plan.joined(), func(agent string) bool {
			return d.deps.Checks(agent) != words
		}) {
			return AskOwner
		}
	case "agent_send", "a2a_send": // only the room assistant can notify Main, and steering stays with this room's checks
		var a struct {
			SessionID string `json:"session_id"`
		}
		if json.Unmarshal(args, &a) != nil || a.SessionID == "" {
			return AskOwner
		}
		if chat && tool == "agent_send" && a.SessionID == Main || d.deps.Checks(a.SessionID) == words {
			return Pass
		}
		return AskOwner
	case "a2a_create": // a new Agent for a colleague is the owner's to decide
		return AskOwner
	case "interaction_answer":
		if d.deps.Grants(args) {
			return AskOwner
		}
		return Pass
	}
	return Usual
}

// Words is the chat whose colleague's words are behind a call of session with cause, "" for none.
func (d *Domain) Words(session string, cause hookwire.CausalContext) string {
	if cause.Trust != hookwire.TrustExternalUntrusted {
		return ""
	}
	if room, ok := d.RoomOf(session); ok {
		return room
	}
	rest, ok := strings.CutPrefix(cause.RootID, causeRoot+"room:")
	if !ok {
		return ""
	}
	room, _, _ := strings.Cut(rest, ":")
	return room
}

// planArgs is what Rights reads of task_plan's arguments.
type planArgs struct {
	Tasks []struct {
		Agent   string `json:"agent"`
		Workers []struct {
			Agent string `json:"agent"`
		} `json:"workers"`
	} `json:"tasks"`
}

// joined are the Agents there are that the plan hands work to.
func (p planArgs) joined() []string {
	var out []string
	add := func(agent string) {
		if a := strings.TrimSpace(agent); a != "" && !strings.HasPrefix(a, "new") {
			out = append(out, a)
		}
	}
	for _, t := range p.Tasks {
		add(t.Agent)
		for _, w := range t.Workers {
			add(w.Agent)
		}
	}
	return out
}

// PlanRoom is the chat a task_plan of session is for, "" for none: the conversation's own, else the one named. titles
// are the tasks' public_title, what the others read about each.
func (d *Domain) PlanRoom(ctx context.Context, session, named string, titles []string) (string, error) {
	chats := d.deps.Rooms()
	named = strings.TrimSpace(named)
	room, chat := chats.OfSession(session)
	switch {
	case chat && named != "" && named != room.ID:
		return "", fmt.Errorf("room_id: this conversation is %s; leave room_id out", called(room))
	case chat:
	case named != "":
		var err error
		if room, err = d.chat(ctx, "task_plan", session, named); err != nil {
			return "", err
		}
	default:
		if slices.ContainsFunc(titles, func(t string) bool { return strings.TrimSpace(t) != "" }) {
			return "", errors.New("public_title is for a task of a shared chat: name the chat with room_id, or leave public_title out")
		}
		return "", nil
	}
	if room.State != assistantwire.RoomStateOpen {
		titled := slices.ContainsFunc(titles, func(t string) bool { return strings.TrimSpace(t) != "" })
		if chat && !titled {
			return "", nil // the owner still asks in private here: an ordinary task of theirs
		}
		return "", fmt.Errorf("room_id: %s is %s, so it gets no task cards; leave room_id and public_title out", called(room), room.State)
	}
	who := "the others" // who reads the task's title
	if !room.Group() {
		who = other(room).Name + " and " + other(room).Assistant
	}
	var problems []error
	for i, t := range titles {
		t = strings.TrimSpace(t)
		var err error
		switch {
		case t == "":
			err = fmt.Errorf("a task of %s needs public_title: what %s read about it, at most %d characters, "+
				"without private names, paths or ids; add it and call task_plan again", called(room), who, assistantwire.RoomTitleMax)
		case utf8.RuneCountInString(t) > assistantwire.RoomTitleMax:
			err = fmt.Errorf("public_title has at most %d characters", assistantwire.RoomTitleMax)
		case d.deps.Guard(t) != "":
			err = errors.New("public_title holds a password, a key or a private path, which never leave; say it without")
		}
		if err == nil {
			titles[i], err = d.deps.Outgoing(ctx, session, room.ID, t)
			if err == nil && (utf8.RuneCountInString(titles[i]) > assistantwire.RoomTitleMax || d.deps.Guard(titles[i]) != "") {
				err = errors.New("rewritten public_title is unsafe or too long")
			}
		}
		if err != nil {
			problems = append(problems, fmt.Errorf("task %d: %w", i+1, err))
		}
	}
	return room.ID, errors.Join(problems...)
}

// BindPlan runs once after the local batch has passed admission, before a
// to-do can publish its first card. Only the named holder joins automatically.
func (d *Domain) BindPlan(ctx context.Context, session, room, task, title string, todos []string) error {
	chats := d.deps.Rooms()
	current, err := chats.TaskForPlan(ctx, room, task)
	if err != nil {
		return err
	}
	view, err := d.chat(ctx, "task_plan", session, room)
	if err != nil {
		return err
	}
	if current.Rev > 0 && (current.State == assistantwire.RoomTaskOpen || current.State == assistantwire.RoomTaskWaitingPeer) &&
		current.NextActor != nil && current.NextActor.Kind == assistantwire.RoomActorAssistant && current.NextActor.Side == view.Me.Side {
		join := rooms.Say{Room: room, Text: title, Invocation: invocation(ctx), Task: &assistantwire.RoomTaskInput{Op: assistantwire.RoomTaskJoin, RoomTaskID: task, IfRev: current.Rev}}
		if current.State == assistantwire.RoomTaskWaitingPeer && view.Session == session {
			join.Session = session
			join.OnceID = d.deps.PublicTurn(session)
			join.Answers = rooms.AnsweredLine(join.OnceID)
		}
		if _, err := chats.Send(ctx, join); err != nil {
			return err
		}
	}
	return chats.BindTasks(ctx, room, task, todos)
}
