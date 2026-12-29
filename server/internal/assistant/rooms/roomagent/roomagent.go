// Package roomagent is the owner's assistant in a chat shared with a colleague (assistant/rooms): the conversation that
// reads and answers it, the tools it does that with, the cards of the chat's tasks, the words it holds back for the
// owner, what the colleague sees it doing, the push of a colleague's line and the look at the owner's own.
//
// What a colleague's side writes is never the owner's: whatever it starts runs as outside content, and Rights names the
// calls that then ask the owner first.
package roomagent

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Rooms is what the assistant does with the chats (assistant/rooms.Domain).
type Rooms interface {
	OfSession(session string) (rooms.Room, bool)
	// Conversations are the chats' conversations, conversation → chat.
	Conversations(ctx context.Context) (map[string]string, error)
	List(ctx context.Context) ([]rooms.Room, error)
	Read(ctx context.Context, room string, after int64) (rooms.Page, error)
	Send(ctx context.Context, in rooms.Say) (rooms.Said, error)
	Ask(ctx context.Context, in rooms.Asking) (rooms.Confirm, error)
	// Pending reports that the words of line still wait for the owner and would count when sent.
	Pending(ctx context.Context, line string) (bool, error)
	Free(session string)
	Doing(session, doing string)
	Task(ctx context.Context, c rooms.Card) error
	Release(ctx context.Context, line string) error
	Drop(ctx context.Context, line string) error
}

// Seen is what is there under a conversation's id.
type Seen struct {
	Known bool // the conversation is there, to be sent to
	Gone  bool // it was deleted, or its computer lists its conversations without it
	Busy  bool // a turn of it runs, or it waits for the owner
}

// Message is what goes into a chat's conversation.
type Message struct {
	Text   string
	Title  string // a new conversation's name
	OnceID string // the same message keeps it, so that a retry is not typed twice
	Source proto.MessageSource
	// Owner is set when the turn the message starts is the owner's: every new line is their own. Otherwise Cause says
	// that a colleague's words are behind it; a zero Cause is Persona's own message, about nothing anyone said.
	Owner *rooms.OwnerLine
	Cause hookwire.CausalContext
}

// Conversations are the assistant's conversations.
type Conversations interface {
	Look(ctx context.Context, session string) Seen
	// Start opens a conversation under id with its first message and answers the id it runs under (a CLI may pick its
	// own).
	Start(ctx context.Context, id string, m Message) (string, error)
	Send(ctx context.Context, session string, m Message) error
	// Row is the conversation's entry in its computer's list.
	Row(ctx context.Context, session string) (proto.Session, bool)
}

// Tracked is a to-do that waits for a colleague's answer in a chat.
type Tracked struct {
	Room, Title string
	Assistant   string // the colleague's assistant, who is to answer
	Chat        string // the chat's conversation, "" before there is one
	Caller      string // the conversation that asked
	Asked       string // the words it sent
}

// Waiting is an open to-do of a chat that waits for an answer there.
type Waiting struct{ ID, Title string }

// Todos are the to-dos of the chats.
type Todos interface {
	Track(ctx context.Context, t Tracked) (string, error)
	Waiting(ctx context.Context, room string) []Waiting
	// Cards are the cards the chats' to-dos read as now; false while the to-dos are not read.
	Cards(ctx context.Context) ([]rooms.Card, bool)
}

// Held is the owner's card for words the assistant held back.
type Held struct {
	Room, Line, Text  string
	Slot              string   // what the words are: a new card takes the place of the chat's waiting one of its slot
	Title, Send, Keep string   // the card's words, in the owner's language
	Readers           []string // who reads the chat
}

// Decisions are the owner's cards.
type Decisions interface {
	Ask(ctx context.Context, h Held) error
	// Held are the cards that still wait for the owner; only their Room and Line are read.
	Held(ctx context.Context) ([]Held, error)
	Withdraw(ctx context.Context, h Held) error
}

// Model is a small model's answer.
type Model interface {
	Complete(ctx context.Context, system, user string, maxTokens int) (string, error)
}

// Clock is the package's time.
type Clock interface {
	Now() time.Time
	After(time.Duration) <-chan time.Time
}

// Dependencies are what the manager gives the package.
type Dependencies struct {
	Rooms         func() Rooms
	Conversations Conversations
	// A reconnect restores only an input verified in the running transcript.
	PublicTurn func(session string) string
	Page       func(ctx context.Context, session string, before int) ([]proto.Item, bool, error)
	Rebind     func(session, id string)

	Todos     Todos
	Decisions Decisions
	// Outgoing puts the words session is about to send into a chat to the owner's rules (A2ASend) and answers what to
	// send.
	Outgoing func(ctx context.Context, session, room, text string) (string, error)
	// Guard is the red line over text that leaves: the rule that refuses it, or "".
	Guard func(text string) (rule string)
	// Decided says that the owner's answer to a decision started session's turn.
	Decided func(session string) bool
	// Card says that session's conversation waits for the owner on a card of its own. Every list of sessions asks it,
	// so it reads memory only.
	Card func(session string) bool
	// Asked are the chats whose question or held words wait for the owner; read again only after WaitsChanged.
	Asked func(ctx context.Context) (map[string]bool, error)
	// Checks is the chat whose check agent works on, named by a to-do or a session: a to-do of the chat that declares
	// no irreversible action; "" for none.
	Checks func(agent string) string
	// Grants says that an interaction_answer call lets something run.
	Grants func(args json.RawMessage) bool
	Model  func() Model
	Push   func(context.Context, assistantwire.Notification)
	// Machine is the computer a conversation runs on.
	Machine  func(ctx context.Context, session string) string
	Lang     func(context.Context) i18n.Lang
	Location func(context.Context) *time.Location
	Clock    Clock // nil: the wall clock
	// Spawn runs work that outlives the call that starts it; nil: a goroutine.
	Spawn func(func())
	Logf  func(string, ...any)
}

// Domain is the assistant's side of the shared chats of one manager.
type Domain struct {
	deps Dependencies

	mu sync.Mutex
	// chats is conversation → its chat, as stored when first asked for; nil until then. A conversation's chat never
	// changes, and one opened since is in opened.
	chats map[string]string
	// questions are the chats whose question or held words wait for the owner, nil until read after a change of them,
	// which questionsAt counts.
	questions   map[string]bool
	questionsAt int
	// told is what the chat of each conversation was told it is at since the chats last changed, which changes counts.
	// telling orders the tellers, so that what is noted is what the chat has.
	told    map[string]string
	changes int
	telling sync.Mutex
	// opened are the conversations opened since the start, noted before they are stored.
	opened map[string]openedChat
	// waiting are the conversations that were busy when their chat had lines for them.
	waiting map[string]bool
	cards   work
	held    work
	nows    work
	asked   int          // the cards asked for, so that "none waits" is not noted over a new one
	quiet   bool         // no card waits
	gone    []rooms.Card // cards to take out
	// written are the cards as last written, by to-do; the cards' writer alone touches it.
	written map[string]rooms.Card
}

// openedChat is a conversation opened for a chat, and when.
type openedChat struct {
	room string
	at   time.Time
}

// settles is how long a conversation just opened may be missing from its computer's list without being taken for gone.
const settles = time.Minute

// work is one background job that is never run twice at once: a call while it runs has it run once more.
type work struct{ running, again bool }

type wallClock struct{}

func (wallClock) Now() time.Time                         { return time.Now() }
func (wallClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// New makes the package; it has no loop of its own, and works when it is told of something.
func New(d Dependencies) *Domain {
	if d.Clock == nil {
		d.Clock = wallClock{}
	}
	if d.Spawn == nil {
		d.Spawn = func(fn func()) { go fn() }
	}
	if d.Logf == nil {
		d.Logf = func(string, ...any) {}
	}
	if d.Location == nil {
		d.Location = func(context.Context) *time.Location { return time.UTC }
	}
	if d.Lang == nil {
		d.Lang = func(context.Context) i18n.Lang { return i18n.Default }
	}
	if d.PublicTurn == nil {
		d.PublicTurn = func(string) string { return "" }
	}
	if d.Card == nil {
		d.Card = func(string) bool { return false }
	}
	if d.Asked == nil {
		d.Asked = func(context.Context) (map[string]bool, error) { return nil, nil }
	}
	if d.Checks == nil {
		d.Checks = func(string) string { return "" }
	}
	if d.Grants == nil {
		d.Grants = func(json.RawMessage) bool { return true }
	}
	if d.Decided == nil {
		d.Decided = func(string) bool { return false }
	}
	if d.Guard == nil {
		d.Guard = func(string) string { return "" }
	}
	return &Domain{deps: d, opened: map[string]openedChat{}, waiting: map[string]bool{}, written: map[string]rooms.Card{},
		told: map[string]string{}}
}

// run does w's job in the background, once at a time.
func (d *Domain) run(w *work, job func(context.Context)) {
	d.mu.Lock()
	if w.running {
		w.again = true
		d.mu.Unlock()
		return
	}
	w.running = true
	d.mu.Unlock()
	d.deps.Spawn(func() {
		for {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			job(ctx)
			cancel()
			d.mu.Lock()
			if !w.again {
				w.running = false
				d.mu.Unlock()
				return
			}
			w.again = false
			d.mu.Unlock()
		}
	})
}

// RoomOf is the chat whose conversation session is. The stored ones are read once: a list of a computer's sessions asks
// about every one.
func (d *Domain) RoomOf(session string) (string, bool) {
	if session == "" {
		return "", false
	}
	d.mu.Lock()
	c, ok := d.opened[session]
	chats := d.chats
	d.mu.Unlock()
	if ok {
		return c.room, true
	}
	if chats == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		stored, err := d.deps.Rooms().Conversations(ctx)
		if err != nil {
			d.deps.Logf("rooms: %v", err)
			return "", false
		}
		d.mu.Lock()
		d.chats, chats = stored, stored
		d.mu.Unlock()
	}
	room, ok := chats[session] // a stored map is read only
	return room, ok
}

// remember notes that session is room's conversation, opened now.
func (d *Domain) remember(session, room string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if session != "" {
		d.opened[session] = openedChat{room, d.deps.Clock.Now()}
	}
}

// wait notes whether session's chat waits for it to be free.
func (d *Domain) wait(session string, on bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if on {
		d.waiting[session] = true
	} else {
		delete(d.waiting, session)
	}
}

func (d *Domain) waits(session string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.waiting[session]
}

// justOpened: session was opened moments ago.
func (d *Domain) justOpened(session string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	c, ok := d.opened[session]
	return ok && d.deps.Clock.Now().Sub(c.at) < settles
}

// called is how a tool's answer names a chat.
func called(r rooms.Room) string {
	if r.Group() {
		return "the group “" + r.Name + "”"
	}
	return "the chat with " + other(r).Name
}

// other is the colleague of a chat of two, a zero value before there is one.
func other(r rooms.Room) assistantwire.RoomPerson {
	if len(r.Others) == 0 {
		return assistantwire.RoomPerson{}
	}
	return r.Others[0]
}

// readers is who reads a chat besides the owner, as the fingerprint of a card compares it.
func readers(r rooms.Room) []string {
	out := []string{}
	for _, p := range r.Others {
		out = append(out, readerKey(p))
	}
	return out
}

func readerKey(p assistantwire.RoomPerson) string {
	b, _ := json.Marshal([]string{p.Side, p.Name, p.Assistant})
	return string(b)
}
