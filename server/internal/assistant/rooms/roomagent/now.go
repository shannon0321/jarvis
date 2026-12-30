package roomagent

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

// TurnEnded releases the room queue. The queue drains the persisted
// response before it can admit another call, including after restart.
func (d *Domain) TurnEnded(session string) {
	if _, ok := d.RoomOf(session); ok {
		d.deps.Rooms().Free(session)
	}
}

// Finish publishes only the terminal answer of the admitted room input.
// An idle inventory may precede the transcript on the wire.
func (d *Domain) Finish(ctx context.Context, session, room, line, answers string, posted bool) error {
	row, known := d.deps.Conversations.Row(ctx, session)
	if !known {
		return errors.New("room session unavailable")
	}
	id := rooms.DeliveryID(room, line, answers)
	reply, err := d.readReply(ctx, session, id)
	if err != nil {
		return err
	}
	if reply.latest && !d.idle(&row) {
		d.deps.Rebind(session, id)
		return rooms.ErrBusy
	}
	if posted || reply.stopped {
		return nil
	}
	if reply.latest {
		if reply.toolAt.After(row.UpdatedAt) {
			return rooms.ErrBusy
		}
		// A terminal row can be the only outcome. It must postdate this input.
		if !reply.inputAt.IsZero() && row.UpdatedAt.After(reply.inputAt) {
			if row.TurnInterrupted || row.Status == proto.StatusInterrupted || row.TurnErrorKind == proto.TurnErrorStopped {
				return nil
			}
			reply.failed = reply.failed || row.TurnError != ""
		}
		if reply.awaiting && !reply.failed {
			return rooms.ErrBusy
		}
	}
	if reply.failed || utf8.RuneCountInString(reply.text) > assistantwire.RoomTextMax {
		reply.text = ""
	}
	if reply.text == prompts.RoomSilent {
		return nil
	}
	return d.publish(ctx, session, room, id, answers, reply.text)
}

type reply struct {
	text                              string
	inputAt, toolAt                   time.Time
	latest, stopped, failed, awaiting bool
}

// readReply walks toward older input until it finds the admitted delivery.
// A later private message cannot supply either the answer or its outcome.
func (d *Domain) readReply(ctx context.Context, session, id string) (reply, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	before := 0
	for {
		items, more, err := d.deps.Page(ctx, session, before)
		if err != nil {
			return reply{}, err
		}
		if found, ok := finalText(items, id); ok {
			found.latest = found.latest && before == 0
			return found, nil
		}
		if !more || len(items) == 0 || items[0].Seq <= 0 || before > 0 && items[0].Seq >= before {
			return reply{}, errors.New("room input not yet visible")
		}
		before = items[0].Seq
	}
}

func finalText(items []proto.Item, id string) (reply, bool) {
	var out reply
	matched := false
	for _, it := range items {
		if it.Role == "user" && it.Kind == proto.KindText && !it.Queued && !it.Wake {
			if matched {
				return out, true
			}
			source := prompts.ItemSource(it)
			matched = source != nil && source.Kind == proto.SourceRoom && source.TurnID == id
			if matched {
				out.inputAt, out.awaiting = it.TS, it.TurnEndedAt == nil
			}
			continue
		}
		if !matched {
			continue
		}
		switch {
		case turnmodel.IsInterruptedNotice(it):
			out.stopped = true
		// API and quota notices can precede a retry. Only a runtime failure
		// ends the turn on its own, regardless of the notice's display severity.
		case it.Kind == proto.KindNotice && turnmodel.HasNoticeCode(it, proto.NoticeCodeRuntimeError) && !turnmodel.IsTranscriptUnlinked(it):
			out.failed, out.awaiting, out.toolAt = true, false, time.Time{}
		case it.Role == "assistant" && it.Kind == proto.KindToolUse:
			out.text, out.awaiting, out.toolAt = "", true, it.TS
		case it.Role == "assistant" && !it.Narration && (it.Kind == proto.KindText || it.Kind == ""):
			out.text, out.failed = strings.TrimSpace(it.Text), it.IsError
			out.awaiting, out.toolAt = out.text == "", time.Time{}
		}
		if it.TurnEndedAt != nil || it.Kind == proto.KindTurnDuration {
			out.awaiting, out.toolAt = false, time.Time{}
		}
	}
	out.latest = true
	return out, matched
}

func (d *Domain) publish(ctx context.Context, session, room, id, line, text string) error {
	chats := d.deps.Rooms()
	view, ok := chats.OfSession(session)
	if !ok || view.State != assistantwire.RoomStateOpen {
		return nil
	}
	if strings.TrimSpace(text) == "" {
		text = i18n.T(d.deps.Lang(ctx), "assistant-roomagent.failed", i18n.Args{"name": i18n.Verbatim(view.Me.Assistant)})
	}
	text, err := d.deps.Outgoing(ctx, session, room, text)
	if err != nil {
		// A policy refusal settles this delivery.
		d.deps.Logf("rooms: %s: outgoing reply refused", room)
		return nil
	}
	_, err = chats.Send(ctx, rooms.Say{Room: room, Text: text, OnceID: id, Answers: line, Outcome: view.FinalOutcome(text)})
	switch rooms.CodeOf(err) {
	case assistantwire.CodeRoomLineSecret, assistantwire.CodeRoomTaskConflict:
		return nil // A permanent refusal must not stall the next call.
	}
	return err
}

// Changed invalidates the activity reported for each chat.
func (d *Domain) Changed() {
	d.mu.Lock()
	d.changes++
	clear(d.told)
	d.mu.Unlock()
}

// Listed tells each chat what its conversation on a computer's list is at. A chat that waits for a conversation that is
// at nothing now is freed here too: a turn the owner stopped ends with no TurnEnded. While nothing changes it reads no
// database: lists come several times a second, and everything every page shows waits behind them.
func (d *Domain) Listed(list []proto.Session) {
	ctx := context.Background()
	for i := range list {
		c := &list[i]
		room, ok := d.RoomOf(c.SessionID)
		if !ok {
			continue
		}
		d.say(c.SessionID, d.at(ctx, room, c.SessionID, c))
		if d.idle(c) {
			d.deps.Rooms().Idle(room, c.SessionID)
		}
	}
}

func (d *Domain) idle(c *proto.Session) bool {
	return working(c) == "" && !c.Starting && !d.deps.Card(c.SessionID)
}

// WaitsChanged says that a card opened or closed, or a question did: every chat is told anew.
func (d *Domain) WaitsChanged() {
	d.mu.Lock()
	d.questions = nil
	d.questionsAt++
	d.mu.Unlock()
	d.run(&d.nows, d.showAll)
}

func (d *Domain) showAll(ctx context.Context) {
	list, err := d.deps.Rooms().List(ctx)
	if err != nil {
		d.deps.Logf("rooms: %v", err)
		return
	}
	for _, r := range list {
		if r.Session == "" || r.State != assistantwire.RoomStateOpen {
			continue
		}
		var row *proto.Session
		if c, ok := d.deps.Conversations.Row(ctx, r.Session); ok {
			row = &c
		}
		d.say(r.Session, d.at(ctx, r.ID, r.Session, row))
	}
}

// say tells the chat of conversation session what it is at, unless it was told that since the chats last changed.
func (d *Domain) say(session, doing string) {
	if doing != "" {
		id := d.deps.PublicTurn(session)
		if id == "" {
			return
		}
		line := rooms.AnsweredLine(id)
		if line != "" {
			doing += ":" + line
		}
	}
	d.telling.Lock()
	defer d.telling.Unlock()
	d.mu.Lock()
	last, told := d.told[session]
	changes := d.changes
	d.mu.Unlock()
	if told && last == doing {
		return
	}
	d.deps.Rooms().Doing(session, doing)
	d.mu.Lock()
	defer d.mu.Unlock()
	if changes == d.changes {
		d.told[session] = doing
	}
}

// at is what the conversation session of chat room is at, c its row in its computer's list, nil for none.
func (d *Domain) at(ctx context.Context, room, session string, c *proto.Session) string {
	if d.deps.PublicTurn(session) == "" {
		return ""
	}
	if d.deps.Card(session) || d.questioned(ctx, room) {
		return assistantwire.RoomAsking
	}
	if c == nil {
		return ""
	}
	return working(c)
}

// questioned says that a question of chat room waits for the owner, read once after they change.
func (d *Domain) questioned(ctx context.Context, room string) bool {
	d.mu.Lock()
	chats, at := d.questions, d.questionsAt
	d.mu.Unlock()
	if chats == nil {
		read, err := d.deps.Asked(ctx)
		if err != nil {
			d.deps.Logf("rooms: %v", err)
			return false
		}
		if chats = read; chats == nil {
			chats = map[string]bool{}
		}
		d.mu.Lock()
		if at == d.questionsAt {
			d.questions = chats
		}
		d.mu.Unlock()
	}
	return chats[room]
}

// working is what c's turn is at, "" when none runs.
func working(c *proto.Session) string {
	switch {
	case c.Status == proto.StatusBlocked:
		return assistantwire.RoomAsking
	case c.Status != proto.StatusWorking:
		return ""
	case c.Facets != nil && c.Facets.TurnPhase == proto.TurnPhaseExecuting:
		return assistantwire.RoomChecking
	}
	return assistantwire.RoomThinking
}
