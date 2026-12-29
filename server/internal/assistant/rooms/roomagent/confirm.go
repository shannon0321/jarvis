package roomagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// room_confirm: our assistant's question to people of a chat, or our side's answer to one that asks us.

// The card slots of held words: a chat has at most one card waiting in each.
const (
	askSlot    = "ask"
	answerSlot = "answer/" // and the question's line
)

type confirmArgs struct {
	RoomID string `json:"room_id"`
	Ask    *struct {
		Question string   `json:"question"`
		IfYes    string   `json:"if_yes"`
		People   []string `json:"people"`
		Hours    int      `json:"hours"`
	} `json:"ask"`
	Answer *struct {
		Ask  string `json:"ask"`
		Yes  *bool  `json:"yes"`
		Note string `json:"note"`
	} `json:"answer"`
	ShowFirst bool `json:"show_first"`
}

func (d *Domain) confirm(ctx context.Context, session string, args json.RawMessage) (string, error) {
	var in confirmArgs
	if err := decode(assistantwire.RoomConfirmTool, args, &in); err != nil {
		return "", err
	}
	if (in.Ask == nil) == (in.Answer == nil) {
		return "", errors.New("room_confirm: give exactly one of ask and answer")
	}
	if in.Answer != nil && (strings.TrimSpace(in.Answer.Ask) == "" || in.Answer.Yes == nil) {
		return "", errors.New("room_confirm: answer needs ask, the question's line id, and yes: true or false")
	}
	room, err := d.chat(ctx, assistantwire.RoomConfirmTool, session, in.RoomID)
	if err != nil {
		return "", err
	}
	if room.State != assistantwire.RoomStateOpen {
		return "", fmt.Errorf("room_confirm: %s is %s, so nothing can be asked there", called(room), room.State)
	}
	if !room.CanAsk {
		return "", fmt.Errorf("room_confirm: %s's installation takes no questions yet; ask in words with room_send", other(room).Name)
	}
	var people []string
	if in.Ask != nil {
		if people, err = sides(room, in.Ask.People); err != nil {
			return "", err
		}
	}
	// The words leave: each is put to the owner's rules before it does.
	texts := []*string{}
	if in.Ask != nil {
		texts = append(texts, &in.Ask.Question, &in.Ask.IfYes)
	} else {
		texts = append(texts, &in.Answer.Note)
	}
	for _, text := range texts {
		if *text = strings.TrimSpace(*text); *text != "" {
			if *text, err = d.deps.Outgoing(ctx, session, room.ID, *text); err != nil {
				return "", err
			}
		}
	}
	chats := d.deps.Rooms()
	chats.Doing(session, assistantwire.RoomWriting)
	var c rooms.Confirm
	slot := askSlot
	if in.Ask != nil {
		c, err = chats.Ask(ctx, rooms.Asking{Room: room.ID, Question: in.Ask.Question, IfYes: in.Ask.IfYes, People: people,
			Hours: in.Ask.Hours, ShowFirst: in.ShowFirst})
	} else {
		slot = answerSlot + in.Answer.Ask
		c, err = chats.Answer(ctx, rooms.Answering{Room: room.ID, Ask: in.Answer.Ask, Yes: *in.Answer.Yes, Note: in.Answer.Note,
			Person: d.deps.Decided(session), ShowFirst: in.ShowFirst})
	}
	switch rooms.CodeOf(err) {
	case assistantwire.CodeRoomLineSecret:
		return "", errors.New("room_confirm: these words hold a password, a key or a private path, which never leave; say it without them")
	case assistantwire.CodeRoomClosed:
		return "", fmt.Errorf("room_confirm: %s is not open any more", called(room))
	case assistantwire.CodeRoomUnknown:
		if in.Answer != nil {
			return "", fmt.Errorf("room_confirm: there is no question %q in this chat; room_read shows the open ones", in.Answer.Ask)
		}
	}
	if err != nil {
		return "", fmt.Errorf("room_confirm: %w", err)
	}
	closed := c.Line == ""
	out := prompts.RoomConfirmed{Asked: in.Ask != nil, Closed: closed, Held: in.ShowFirst && !closed, Away: c.Away,
		Stopped: c.Stopped, Question: d.question(ctx, room, c.Question)}
	if out.Held {
		out.Replaced = d.takeBack(ctx, room.ID, slot)
		if err := d.ask(ctx, room, c.Line, d.cardWords(ctx, c.Question, in), slot); err != nil {
			if drop := chats.Drop(ctx, c.Line); drop != nil {
				d.deps.Logf("rooms: drop %s: %v", c.Line, drop)
			}
			return "", fmt.Errorf("room_confirm: the card for your owner could not be made (%w); nothing was sent, try again", err)
		}
	}
	return prompts.RenderRoomConfirmed(out), nil
}

// cardWords are what a held question or answer reads on its card, in the owner's language.
func (d *Domain) cardWords(ctx context.Context, q rooms.Question, in confirmArgs) string {
	lang := d.deps.Lang(ctx)
	if in.Ask != nil {
		var names []string
		for _, p := range q.Missing { // nobody has answered a question that has not left
			names = append(names, p.Name)
		}
		out := i18n.T(lang, "assistant-roomagent.release_ask", i18n.Args{
			"names": i18n.Verbatim(strings.Join(names, i18n.T(lang, "assistant-roomagent.list_separator"))), "question": i18n.Verbatim(q.Text)})
		if q.IfYes != "" {
			out += "\n" + i18n.T(lang, "assistant-roomagent.release_if_yes", i18n.Args{"words": i18n.Verbatim(q.IfYes)})
		}
		return out
	}
	key := "assistant-roomagent.release_no"
	if *in.Answer.Yes {
		key = "assistant-roomagent.release_yes"
	}
	out := i18n.T(lang, key, i18n.Args{"question": i18n.Verbatim(q.Text)})
	if in.Answer.Note != "" {
		out += "\n" + in.Answer.Note
	}
	return out
}

// sides are the people a call names, each by their name or their assistant's; none named is nobody in particular.
func sides(room rooms.Room, names []string) ([]string, error) {
	var out []string
	for _, name := range names {
		name = strings.TrimSpace(name)
		found := exactly(room.Others, name)
		if len(found) == 0 {
			for _, m := range rooms.Named(name, room.Others) {
				found = append(found, m.Side)
			}
		}
		if len(found) != 1 {
			roll := make([]string, len(room.Others))
			for i, p := range room.Others {
				roll[i] = p.Name + " (assistant " + p.Assistant + ")"
			}
			which := "nobody here"
			if len(found) > 1 {
				which = "more than one here"
			}
			return nil, fmt.Errorf("room_confirm: %q is %s; name people or their assistants among: %s", name, which, strings.Join(roll, ", "))
		}
		out = append(out, found[0])
	}
	return out, nil
}

// exactly are the sides whose person or assistant is called name, in any case.
func exactly(people []assistantwire.RoomPerson, name string) []string {
	var out []string
	for _, p := range people {
		if strings.EqualFold(p.Name, name) || strings.EqualFold(p.Assistant, name) {
			out = append(out, p.Side)
		}
	}
	return out
}

// question is q of chat r as a prompt shows it.
func (d *Domain) question(ctx context.Context, r rooms.Room, q rooms.Question) prompts.RoomQuestion {
	out := prompts.RoomQuestion{ID: q.Line, By: q.By.Name, ByAssistant: q.By.Assistant, Mine: q.Mine, Waits: q.Waits, Over: q.Over,
		Agreed: q.Agreed, Until: d.when(ctx, q.Until), Text: prompts.RoomText(q.Text)}
	if q.IfYes != "" {
		out.IfYes = prompts.RoomText(q.IfYes)
	}
	for _, a := range q.Answers {
		reply := prompts.RoomReply{Name: a.By.Name, Assistant: a.By.Assistant, Mine: a.By.Side == r.Me.Side, Person: a.Person, Yes: a.Yes}
		if a.Note != "" {
			reply.Note = prompts.RoomText(a.Note)
		}
		out.Answers = append(out.Answers, reply)
	}
	for _, p := range q.Missing {
		switch {
		case p.Side != r.Me.Side:
			out.Missing = append(out.Missing, p.Name)
		case !q.Waits:
			out.MissesMe = true
		}
	}
	return out
}
