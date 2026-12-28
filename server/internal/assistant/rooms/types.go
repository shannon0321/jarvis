package rooms

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
)

// Store is the rooms in the manager's database (db/roomstore). A compound change is one transaction: a line gets its
// number with its insert, the room's rev grows with what changes a page, and a held line is released only from the
// states the caller names.
type Store interface {
	// Side is this side's id: propose is kept the first time.
	Side(ctx context.Context, propose string) (string, error)
	Rooms(ctx context.Context) ([]roomstore.Room, error)
	Room(ctx context.Context, id string) (roomstore.Room, bool, error)
	// Create adds a room and its people; false when the id is taken.
	Create(ctx context.Context, r roomstore.Room) (bool, error)
	// Join adds the other side to a room that has none yet; false when it has one.
	Join(ctx context.Context, room string, p roomstore.Person) (bool, error)
	SetProfile(ctx context.Context, room, side string, profile json.RawMessage) (bool, error)
	// Agree notes that side's owner said the words are the same; false when noted before.
	Agree(ctx context.Context, room, side string, at time.Time) (bool, error)
	Close(ctx context.Context, room, by string, at time.Time) (bool, error)
	// Remove marks a closed room as the owner removed it and drops its lines.
	Remove(ctx context.Context, room string, at time.Time) error
	Delete(ctx context.Context, room string) error
	SetLink(ctx context.Context, room, side, sealed string) error
	SetSession(ctx context.Context, room, session string) error
	SetHeard(ctx context.Context, room string, seq int64) error
	SetSeen(ctx context.Context, room string, seq int64) (bool, error)
	SetMuted(ctx context.Context, room string, muted bool) (bool, error)

	// Write adds a line of this side once, by its id, and numbers it when number (the host does). It answers the line as
	// kept and whether it was new.
	Write(ctx context.Context, l roomstore.Line, number bool) (roomstore.Line, bool, error)
	// Receive keeps the lines a member sent and numbers them (the host), answering those it did not have.
	Receive(ctx context.Context, room string, lines []roomstore.Line) ([]roomstore.Line, error)
	// Follow keeps the numbered lines the host sent (a member): of side's own lines only the number, of the others'
	// the whole line. It answers those it did not have.
	Follow(ctx context.Context, room, side string, lines []roomstore.Line) ([]roomstore.Line, error)
	// Release lets a line held for one of from go, numbering it when number; decided marks the body.
	Release(ctx context.Context, id string, number, decided bool, from ...string) (roomstore.Line, bool, error)
	// Hold keeps back a line in its five seconds for held.
	Hold(ctx context.Context, id, held string) (bool, error)
	// TakeBack removes a line that has no number; keep leaves a mark of one that may have arrived (roomstore.HeldTaken).
	TakeBack(ctx context.Context, id string, keep bool) (bool, error)
	Line(ctx context.Context, id string) (roomstore.Line, bool, error)
	// Last is the number of the room's last numbered line, 0 for none.
	Last(ctx context.Context, room string) (int64, error)
	// After is up to limit numbered lines after seq, oldest first.
	After(ctx context.Context, room string, seq int64, limit int) ([]roomstore.Line, error)
	// Unsent is side's lines that have no number and are not held, in the order they were written.
	Unsent(ctx context.Context, room, side string, limit int) ([]roomstore.Line, error)
	// Page is up to limit numbered lines before a number (0: the newest) and, when before is 0, the unnumbered ones, oldest
	// first; more says there are older ones.
	Page(ctx context.Context, room string, before int64, limit int) (lines []roomstore.Line, more bool, err error)
	// Talk is the newest n said and event lines that are in the room for good (numbered, or ours and not held), oldest
	// first.
	Talk(ctx context.Context, room string, n int) ([]roomstore.Line, error)
	// Waiting are the lines of every room that are in their five seconds.
	Waiting(ctx context.Context) ([]roomstore.Line, error)
	// Cards is the newest line of each task card.
	Cards(ctx context.Context, room string) ([]roomstore.Line, error)
	// WriteCard writes our to-do's card line when its title or state differ from what the card says.
	WriteCard(ctx context.Context, l roomstore.Line, number bool) (roomstore.Line, bool, error)
	// Unread is how many said lines side's owner did not write after seen, and when the room's newest line was written.
	Unread(ctx context.Context, room, side string, seen int64) (int, time.Time, error)
}

// Sealer seals a link's key and credential with the manager's secret key.
type Sealer interface {
	Seal(plain string) (string, error)
	Open(sealed string) (string, error)
}

// Clock is the rooms' time.
type Clock interface {
	Now() time.Time
	After(time.Duration) <-chan time.Time
}

// Dependencies are what the manager gives the rooms. No lock is held while one of them is called.
type Dependencies struct {
	Store func() Store // nil: no database
	// Me is this side's profile as a colleague sees it.
	Me func(context.Context) (assistantwire.RoomProfile, error)
	// Call is one call to a colleague's hub. Its error is a Failure: a code other than unreachable ends the link.
	Call func(context.Context, Link, assistantwire.RoomSync) (assistantwire.RoomSync, error)
	// Tell puts a turn into the room's conversation, making one when the turn has none, and answers its session.
	// ErrBusy: asked again after Free.
	Tell func(context.Context, Turn) (session string, err error)
	// Judge is the look at the owner's line before it leaves; its context ends when the line leaves anyway.
	Judge func(context.Context, Draft) Slip
	// Guard is the red line over every text that leaves: the rule that refuses it, or "".
	Guard func(text string) (rule string)
	// Notify tells the owner of a line a colleague wrote themselves.
	Notify func(context.Context, Room, assistantwire.RoomLine)
	// Revoke ends the hub's credential of the link of a room this side hosts. It is called until it succeeds.
	Revoke func(ctx context.Context, room string) error
	// Changed says that the rows read differently.
	Changed func()
	// Where is the computer our conversation session runs on.
	Where func(ctx context.Context, session string) (machine string)
	// Manager is this assistant's id on its hub, which an invitation names.
	Manager string
	Sealer  Sealer
	Clock   Clock     // nil: the wall clock
	Random  io.Reader // nil: crypto/rand
	// Spawn runs work that outlives the call that starts it; nil: a goroutine that Run waits for.
	Spawn func(func())
	Logf  func(string, ...any)
}

// Link is how this side reaches the host's hub: what the invitation carried.
type Link struct {
	Addresses  []string // the host's hub, in the order to try them
	Pin        string   // the key of its certificate (link.Pin), "" when only the system's word counts
	Manager    string   // the assistant on it, "" for its default
	Room       string   // the room of the link, in the call's path
	Credential string   // the bearer token that opens that room's route
}

// ErrBusy is Tell's answer while the room's conversation is busy.
var ErrBusy = errors.New("rooms: the conversation is busy")

// errNameless is a profile without the owner's or the assistant's name.
var errNameless = errors.New("the owner or the assistant has no name")

// Failure is a refusal with one of the contract's codes (assistantwire.CodeRoom…): the domain's own, or what Call made
// of the colleague's hub's answer.
type Failure struct {
	Code  string
	Err   error         // what happened, for the log
	After time.Duration // not to be tried again sooner than this; 0: as after any failure
}

// Fail is a Failure with code.
func Fail(code string, err error) error { return &Failure{Code: code, Err: err} }

func (f *Failure) Error() string {
	if f.Err == nil {
		return f.Code
	}
	return f.Code + ": " + f.Err.Error()
}

func (f *Failure) Unwrap() error { return f.Err }

// CodeOf is the code err carries, "" when it carries none.
func CodeOf(err error) string {
	var f *Failure
	if errors.As(err, &f) {
		return f.Code
	}
	return ""
}

// Room is a shared chat as this side knows it.
type Room struct {
	ID      string
	State   string // assistantwire.RoomState…
	Me      assistantwire.RoomPerson
	Others  []assistantwire.RoomPerson // the colleague; none while the invitation waits
	Session string                     // our assistant's conversation, "" before there is one
	Unread  int
	At      time.Time // the last line, else when it opened
}

// LineOf is one line with who wrote it, as the assistant reads it.
type LineOf struct {
	ID        string
	Seq       int64 // 0: it has no number yet
	Kind      string
	Side      string
	Name      string // the writer's: the person's, or their assistant's
	Assistant bool   // an assistant wrote it
	Mine      bool   // our side's
	At        time.Time
	Held      string // why it has not left (assistantwire.RoomHeld…)
	Text      string // a said line
	Decided   bool   // a said line the owner's press released or caused
	Card      string // a task line, with Title and State
	Title     string
	State     string
	What      string // an event line
}

// Turn is what the assistant is told in a room's conversation.
type Turn struct {
	Room    Room
	Session string // our conversation for this chat; "": make one
	OnceID  string // the same turn keeps it, so that a retry is not typed twice
	// Lines are the lines it has not read but its own, oldest first; none only when the conversation is being made.
	Lines   []LineOf
	Earlier bool // older unread lines, or the end of a long one, were left out: Read has them
	// Owner is set when every one of Lines is the owner's own words: then the turn is the owner's. Otherwise a
	// colleague's words caused it.
	Owner *OwnerLine
}

// OwnerLine is the newest of the owner's own lines of a turn.
type OwnerLine struct {
	ID   string
	Text string
}

// Draft is the owner's line on its way out, with the lines before it.
type Draft struct {
	Room   Room
	Text   string
	Before []LineOf // oldest first, at most ten
}

// Slip is what the look at the owner's line found.
type Slip string

const (
	Fine         Slip = ""
	ForAssistant Slip = assistantwire.RoomHeldForAssistant
	Private      Slip = assistantwire.RoomHeldPrivate
)

// Page is what room_read answers: who is there, the cards and the lines.
type Page struct {
	Room    Room
	Lines   []LineOf // oldest first; our own that have not left last
	Cards   []LineOf // the newest line of every card that is not gone
	Earlier bool     // without a number asked for: there are older lines than these
	More    bool     // with one: newer lines were left out; read again after the last Seq
}

// Say is the assistant's line.
type Say struct {
	Room, Text string
	Decided    bool // the owner's answer to a decision started this turn
	ShowFirst  bool // held for the owner until Release or Drop
}

// Said is what came of a Say.
type Said struct {
	Line string // its id: Release and Drop name it
	Seq  int64  // 0 until the host numbered it
	Held string // assistantwire.RoomHeldOwner while it waits for the owner
	Away bool   // the other side cannot be reached now: it goes when they are back
}

// Card is a to-do of a room, as everybody may see it.
type Card struct {
	Room, Todo, Title, State string
}
