package roomagent_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomagent"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// readChats are the rooms as a list of sessions meets them: every call reads the store, and, as the real ones do, they
// say when what a chat reads changed.
type readChats struct {
	roomagent.Rooms
	d             *roomagent.Domain
	reads, loaded int
	stored        map[string]string // conversation → chat
	closed        map[string]bool
	mine          map[string]string // chat → what its assistant is at
	// names is run when a conversation no chat names yet is told of: the chat may name it just then.
	names func(session string)
}

func (c *readChats) Conversations(context.Context) (map[string]string, error) {
	c.reads++
	c.loaded++
	return maps.Clone(c.stored), nil
}

func (c *readChats) Doing(session, doing string) {
	doing, _, _ = strings.Cut(doing, ":")
	c.reads++
	room := c.stored[session]
	switch {
	case room == "":
		if c.names != nil {
			c.names(session)
		}
	case c.mine[room] != doing:
		c.mine[room] = doing
		c.d.Changed()
	}
}

func (c *readChats) Free(session string) {
	c.reads++
	if room := c.stored[session]; room != "" && c.mine[room] != "" {
		c.mine[room] = ""
		c.d.Changed()
	}
}

func (c *readChats) List(context.Context) ([]rooms.Room, error) {
	c.reads++
	var out []rooms.Room
	for session, room := range c.stored {
		state := assistantwire.RoomStateOpen
		if c.closed[room] {
			state = assistantwire.RoomStateClosed
		}
		out = append(out, rooms.Room{ID: room, Session: session, State: state})
	}
	return out, nil
}

func (c *readChats) Read(context.Context, string, int64) (rooms.Page, error) {
	c.reads++
	return rooms.Page{}, nil
}

// readDecisions are the owner's cards: the chats whose questions wait.
type readDecisions struct {
	roomagent.Decisions
	reads   int
	waiting map[string]bool
	// reading is run once while the waiting chats are being read: they may change just then.
	reading func()
}

func (f *readDecisions) Held(context.Context) ([]roomagent.Held, error) {
	f.reads++
	return nil, nil
}

func (f *readDecisions) asked(context.Context) (map[string]bool, error) {
	f.reads++
	read := maps.Clone(f.waiting)
	if then := f.reading; then != nil {
		f.reading = nil
		then()
	}
	return read, nil
}

// seenConversations are the conversations on the computers; busy makes each one at work.
type seenConversations struct {
	roomagent.Conversations
	busy bool
}

func (c *seenConversations) Look(_ context.Context, session string) roomagent.Seen {
	return roomagent.Seen{Known: session == "chat1", Busy: c.busy}
}

func (c *seenConversations) Start(_ context.Context, id string, _ roomagent.Message) (string, error) {
	return id, nil
}

func (c *seenConversations) Row(context.Context, string) (proto.Session, bool) {
	return proto.Session{}, false
}

// A list of sessions reads no database while nothing changed; what changes is still seen: a question and its answer, a
// card and its end, a chat that opens or closes, and all of it after a restart.
func TestAListOfSessionsReadsNothingWhileNothingChanged(t *testing.T) {
	chats := &readChats{stored: map[string]string{}, closed: map[string]bool{}, mine: map[string]string{}}
	decisions := &readDecisions{waiting: map[string]bool{}}
	cards := map[string]bool{}
	conversations := &seenConversations{}
	list := []proto.Session{{SessionID: "conv1", Status: proto.StatusWorking}} // no chat's
	for i := range 10 {
		session := fmt.Sprintf("chat%d", i)
		chats.stored[session] = fmt.Sprintf("room%d", i)
		list = append(list, proto.Session{SessionID: session, Status: proto.StatusIdle})
	}
	start := func() *roomagent.Domain {
		d := roomagent.New(roomagent.Dependencies{Rooms: func() roomagent.Rooms { return chats }, Conversations: conversations,
			Decisions: decisions, Todos: noTodos{}, Card: func(session string) bool { return cards[session] },
			PublicTurn: func(string) string { return "room:room3:line_000000000000000000000001" }, Asked: decisions.asked, Spawn: func(fn func()) { fn() }})
		chats.d = d
		return d
	}
	d := start()
	// settled are the reads of a hundred lists, after the three in which what changed reaches the chats: a chat told of
	// a change says so itself, and the next list asks each chat once more.
	settled := func() int {
		for range 3 {
			d.Listed(list)
		}
		before := chats.reads + decisions.reads
		for range 100 {
			d.Listed(list)
		}
		return chats.reads + decisions.reads - before
	}
	check := func(step, room, want string) {
		t.Helper()
		if n := settled(); n != 0 {
			t.Errorf("%s: %d reads", step, n)
		}
		if got := chats.mine[room]; got != want {
			t.Errorf("%s: %s is at %q, want %q", step, room, got, want)
		}
	}
	check("at rest", "room3", "")

	list[4].Status = proto.StatusWorking // chat3
	check("a turn runs", "room3", assistantwire.RoomThinking)
	chats.Doing("chat3", assistantwire.RoomWriting) // as room_send says it
	check("its reply went", "room3", assistantwire.RoomThinking)

	decisions.waiting["room3"] = true
	d.WaitsChanged()
	if got := chats.mine["room3"]; got != assistantwire.RoomAsking {
		t.Fatalf("a question waits, before any list: %q", got)
	}
	check("a question waits", "room3", assistantwire.RoomAsking)
	delete(decisions.waiting, "room3")
	d.WaitsChanged()
	check("it was answered", "room3", assistantwire.RoomThinking)

	cards["chat4"] = true
	d.WaitsChanged()
	check("a card opened", "room4", assistantwire.RoomAsking)
	delete(cards, "chat4")
	d.WaitsChanged()
	check("the card was answered", "room4", "")

	// A chat's conversation opens and is listed before the chat names it; the chat says when it does.
	session, err := d.Tell(t.Context(), rooms.Turn{Room: rooms.Room{ID: "room10", Me: assistantwire.RoomPerson{Side: "side_a"}},
		OnceID: "room:room10:0-0"})
	if err != nil {
		t.Fatal(err)
	}
	list = append(list, proto.Session{SessionID: session, Status: proto.StatusWorking})
	chats.names = func(named string) {
		chats.names = nil
		chats.stored[named] = "room10"
		d.Changed()
	}
	check("a chat opened", "room10", assistantwire.RoomThinking)

	chats.closed["room5"] = true
	d.Changed()
	check("a chat closed", "room5", "")

	// A question that is answered while the waiting ones are being read is not kept.
	decisions.waiting["room7"] = true
	decisions.reading = func() {
		delete(decisions.waiting, "room7")
		d.WaitsChanged()
	}
	d.WaitsChanged()
	check("answered while read", "room7", "")
	if chats.loaded != 1 {
		t.Errorf("the conversations were read %d times", chats.loaded)
	}

	decisions.waiting["room6"] = true
	d = start()
	clear(chats.mine) // as the rooms forget after a restart
	check("after a restart", "room6", assistantwire.RoomAsking)
	check("after a restart", "room3", assistantwire.RoomThinking)
}

// A chat that waited for its busy conversation is freed once when that is at nothing, not at every list.
func TestABusyChatIsFreedOnce(t *testing.T) {
	chats := &readChats{stored: map[string]string{"chat1": "room1"}, closed: map[string]bool{}, mine: map[string]string{}}
	decisions := &readDecisions{}
	conversations := &seenConversations{busy: true}
	d := roomagent.New(roomagent.Dependencies{Rooms: func() roomagent.Rooms { return chats }, Conversations: conversations,
		Decisions: decisions, Todos: noTodos{}, PublicTurn: func(string) string { return "room:room3:line_000000000000000000000001" }, Asked: decisions.asked, Spawn: func(fn func()) { fn() }})
	chats.d = d
	if _, err := d.Tell(t.Context(), rooms.Turn{Room: rooms.Room{ID: "room1"}, Session: "chat1"}); !errors.Is(err, rooms.ErrBusy) {
		t.Fatal(err)
	}
	conversations.busy = false
	list := []proto.Session{{SessionID: "chat1", Status: proto.StatusIdle}}
	d.Listed(list)
	d.Listed(list)
	before := chats.reads
	for range 100 {
		d.Listed(list)
	}
	if n := chats.reads - before; n != 0 {
		t.Fatalf("%d reads", n)
	}
}
