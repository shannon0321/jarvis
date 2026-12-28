package roomagent

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// What the colleague sees of the assistant is one word; the steps are the owner's alone. While it waits for the owner,
// on a card of its own or a question or held words of the chat, it is asking, a turn or not.

// TurnEnded says that session's turn ended: a chat's conversation is free for what waited.
func (d *Domain) TurnEnded(session string) {
	room, ok := d.RoomOf(session)
	if !ok {
		return
	}
	d.deps.Rooms().Free(session) // which ends what it was at
	if at := d.at(context.Background(), room, session, nil); at != "" {
		d.say(session, at)
	}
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
		at := d.at(ctx, room, c.SessionID, c)
		d.say(c.SessionID, at)
		if !d.deps.Card(c.SessionID) && working(c) == "" && !c.Starting && d.waits(c.SessionID) {
			d.wait(c.SessionID, false) // once: Tell notes it again if the conversation is busy
			d.deps.Rooms().Free(c.SessionID)
			d.say(c.SessionID, at)
		}
	}
}

// WaitsChanged says that a card opened or closed, or a question or held words did: every chat is told anew.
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
	if d.deps.Card(session) || d.questioned(ctx, room) {
		return assistantwire.RoomAsking
	}
	if c == nil {
		return ""
	}
	return working(c)
}

// questioned says that a question or held words of chat room wait for the owner, read once after they change.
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
