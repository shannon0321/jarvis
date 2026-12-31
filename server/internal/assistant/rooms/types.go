package rooms

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
)

// Store is the rooms in the manager's database (db/roomstore). A compound change is one transaction: a line gets its
// number with its insert, the room's rev grows with what changes a page, and a held line is released only from the
// states the caller names.
type Store interface {
	ApplyReactions(ctx context.Context, room, peer string, changes []assistantwire.RoomReaction) (bool, error)
	ReactionChanges(ctx context.Context, room, me, them string, host bool, after, through int64, limit int) ([]assistantwire.RoomReaction, error)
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
	// SetGroups notes whether the side of a link takes part in groups.
	SetGroups(ctx context.Context, room, side string, groups bool) (bool, error)
	// Depart records a departure and the numbered membership event together.
	Depart(ctx context.Context, side string, event roomstore.Line) (bool, error)
	// Meet keeps a side of a group as its host told of it; an empty profile changes none.
	Meet(ctx context.Context, room string, p roomstore.Person) (bool, error)
	// Questions are a room's ask and answer lines and closed and left events, numbered ones first, then ours without a
	// number.
	Questions(ctx context.Context, room string) ([]roomstore.Line, error)
	// Tasks are the task lines that are in the room for good, in their order.
	Tasks(ctx context.Context, room string) ([]roomstore.Line, error)
	SetLink(ctx context.Context, room, side, sealed string) error
	SetSeen(ctx context.Context, room string, seq int64) (bool, error)
	SetPermissionMode(ctx context.Context, room, mode string) error
	SetMuted(ctx context.Context, room string, muted bool) (bool, error)

	// Write adds a line of this side once, by its id, and numbers it when number (the host does). It answers the line as
	// kept and whether it was new.
	Write(ctx context.Context, l roomstore.Line, number bool) (roomstore.Line, bool, error)
	// Receive keeps the lines a member sent and numbers them (the host), answering those it did not have.
	Receive(ctx context.Context, room string, lines []roomstore.Line) ([]roomstore.Line, error)
	// Follow keeps the numbered lines the host sent (a member): of side's own lines only the number, of the others'
	// the whole line. It answers those it did not have.
	Follow(ctx context.Context, room, side string, lines []roomstore.Line) ([]roomstore.Line, error)
	// Release lets a line held for one of from go, numbering it when number.
	Release(ctx context.Context, id string, number bool, from ...string) (roomstore.Line, bool, error)
	// Hold keeps back a line in its five seconds for held.
	Hold(ctx context.Context, id, held string) (bool, error)
	// TakeBack removes a line that has no number; keep leaves a mark of one that may have arrived (roomstore.HeldTaken).
	TakeBack(ctx context.Context, id string, keep bool) (bool, error)
	Line(ctx context.Context, id string) (roomstore.Line, bool, error)
	Attachment(ctx context.Context, room, line string, index int) ([]byte, error)
	// Last is the number of the room's last numbered line, 0 for none.
	Last(ctx context.Context, room string) (int64, error)
	PeerMessagesAfter(ctx context.Context, room, side string, seq int64) (roomstore.PeerMessages, error)
	// Covered advances only through contiguous numbered history.
	Covered(ctx context.Context, room string, after int64) (int64, error)
	Outgoing(ctx context.Context, room, member string, after int64, tasks bool, anchors []string) ([]roomstore.Line, error)
	PendingSteps(ctx context.Context, room string) (bool, error)
	NumberSteps(ctx context.Context, room string, rev int64, anchors []string) (bool, error)
	// PageAfter returns numbered page lines after seq, excluding answers.
	PageAfter(ctx context.Context, room string, seq int64, limit int) ([]roomstore.Line, error)
	// Page is up to limit numbered lines before a number (0: the newest) and, when before is 0, the unnumbered ones, oldest
	// first, answers left out; more says there are older ones.
	Page(ctx context.Context, room string, before int64, limit int, anchors ...string) (lines []roomstore.Line, more bool, err error)
	// Talk returns pending dialogue, or the last n lines of context when n is positive.
	Talk(ctx context.Context, room string, n int) ([]roomstore.Line, error)
	SetSession(ctx context.Context, room, session string) error
	Admit(ctx context.Context, room, session string, heard int64, collected, pending string) error
	Published(ctx context.Context, room, id string) error
	// Waiting are the lines of every room that are in their five seconds.
	Waiting(ctx context.Context) ([]roomstore.Line, error)
	// Cards is the newest line of each task card.
	Cards(ctx context.Context, room string) ([]roomstore.Line, error)
	LocalSteps(ctx context.Context, room string) (map[string]string, error)
	TaskLog(ctx context.Context, room, task string, through int64) ([]roomstore.Line, error)
	BindSteps(ctx context.Context, room, task string, rev int64, bindings []roomstore.Binding) error
	StopExchange(ctx context.Context, room, root string, stop bool) error
	DropReservations(ctx context.Context, room, task string, todos []string) error
	PendingJoins(ctx context.Context, room string) ([]string, error)
	UnsettledProposals(ctx context.Context, room, me string) ([]roomstore.Line, error)
	SettleProposal(ctx context.Context, room, line string) error
	// WriteCard writes our to-do's card line when its title or state differ from what the card says.
	WriteCard(ctx context.Context, l roomstore.Line, number, ready bool, check roomstore.StepCheck) (roomstore.Line, bool, error)
	// Unread is how many said and ask lines side's owner did not write after seen, and when the newest line was written.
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
	Tell        func(context.Context, Turn) (session string, err error)
	IsMain      func(context.Context, string) bool
	CheckWait   func(context.Context, string) error
	Unresolved  func(context.Context, string)
	Finish      func(ctx context.Context, session, room, pending, answers string, owner, posted bool) error
	CheckResult func(todo string) string
	// Judge is the look at the owner's line before it leaves; its context ends when the line leaves anyway.
	Judge func(context.Context, Draft) Slip
	// Guard is the red line over every text that leaves: the rule that refuses it, or "".
	Guard func(text string) (rule string)
	// Notify tells the owner of a line a colleague wrote themselves.
	Notify func(context.Context, Room, assistantwire.RoomLine)
	// Revoke ends the hub's credential of the link of a room this side hosts. It is called until it succeeds.
	Revoke func(ctx context.Context, room string) error
	// Changed says that the rows read differently.
	Changed          func()
	ReactionsChanged func()

	ApplyPermissionMode func(ctx context.Context, session string) error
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

// ErrIncomplete is an idle input still missing its terminal transcript.
var ErrIncomplete = errors.New("rooms: incomplete transcript")

// ErrRunning is one that has said nothing yet, while a command it launched still runs and can bring the reply.
var ErrRunning = fmt.Errorf("%w: a command of it still runs", ErrIncomplete)

// Terminal is the evidence that can change the outcome of an idle input.
type Terminal struct {
	Revision              int64
	Updated, Completed    time.Time
	Status, Failure, Kind string
	Interrupted, Missing  bool
}

// errNameless is a profile without the owner's or the assistant's name.
var errNameless = errors.New("the owner or the assistant has no name")

// Failure is a refusal with one of the contract's codes (assistantwire.CodeRoom…): the domain's own, or what Call made
// of the colleague's hub's answer.
type Failure struct {
	Task  *assistantwire.RoomTaskSummary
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
	TasksReady bool

	ID    string
	Name  string // a group's; "" for a chat of two
	State string // assistantwire.RoomState…
	Me    assistantwire.RoomPerson
	// Others are the colleagues in it now, in the host's order; none while an invitation waits.
	Others []assistantwire.RoomPerson
	// Unlinked are the sides of a group that our owner has no open chat of their own with.
	Unlinked []string
	// CanAsk: a question can be asked here. In a chat of two the other side's version takes questions; a group is made
	// only of sides whose versions do.
	CanAsk  bool
	Session string // our assistant's conversation, "" before there is one
	Unread  int
	At      time.Time // the last line, else when it opened
}

// Group reports that the room is a group.
func (r Room) Group() bool { return r.Name != "" }

// FileRef identifies an immutable, released line. It survives a change of execution computer.
type FileRef struct {
	Room string `json:"room"`
	Line string `json:"line"`
}

// Attachment is read on demand for the computer that takes the turn.
type Attachment struct {
	assistantwire.RoomAttachment
	Data []byte
}

// LineOf is one line with who wrote it, as the assistant reads it.
type LineOf struct {
	Progress                 *assistantwire.RoomTaskAction
	Links                    []assistantwire.RoomTaskLink
	Task                     *assistantwire.RoomTaskSummary
	Outcome, RoomTaskID      string
	RepeatedRequest, Stopped bool
	Replies                  []LineOf

	Files     *FileRef
	ReplyTo   string
	ID        string
	Seq       int64 // 0: it has no number yet
	Kind      string
	Side      string
	Name      string // the writer's: the person's, or their assistant's
	Person    string // the name of the person whose side it is
	Assistant bool   // an assistant wrote it
	Mine      bool   // our side's
	At        time.Time
	Text      string // a said line, or the question of an ask line
	Card      string // a task line, with Title and State
	Title     string
	State     string
	What      string // an event line
}

// LocalReceipt identifies a private review or proposal conflict. Neither
// requests an automatic public response.
type LocalReceipt struct{ Track, Conflict string }

// Turn is what the assistant is told in a room's conversation.
type Turn struct {
	// Bind moves the armed wait to a replacement before lookup, then reserves
	// the delivery before the runtime can call a tool.
	Bind      func(session, delivery string) error
	Local     *LocalReceipt
	Room      Room
	Session   string // our conversation for this chat; "": make one
	OnceID    string // the same turn keeps it, so that a retry is not typed twice
	Result    string
	Call      LineOf  // The addressed line, or the question or call whose result has arrived.
	Quote     *LineOf // The public message quoted by the call, even outside the unread lines.
	First     bool
	Returned  bool
	Answers   string
	Lines     []LineOf // Background on a call, answers on a return.
	Earlier   bool
	Questions []Question
	Owner     *OwnerLine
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
	Cursor    int64 // highest numbered line covered by this read
	Tasks     assistantwire.RoomTaskList
	Room      Room
	Lines     []LineOf   // oldest first; our own that have not left last
	Cards     []LineOf   // the newest line of every card that is not gone
	Questions []Question // the open ones, oldest first
	Earlier   bool       // without a number asked for: there are older lines than these
	More      bool       // with one: newer lines were left out; read again after the last Seq
}

// Say is the assistant's line.
type Say struct {
	Task                *assistantwire.RoomTaskInput
	Outcome, RoomTaskID string
	Invocation, Track   string // Local tool occurrence and private waiting to-do.
	ReplyTo             string
	Room, Text, Session string
	OnceID, Answers     string
	Decided             bool // the owner's answer to a decision started this turn
}

// Said is what came of a Say.
type Said struct {
	Cursor   int64 // last observed sequence when posting, even before the host assigns a number
	Task     *assistantwire.RoomTaskSummary
	Repeated bool // this public call already has a reply
	Line     string
	Seq      int64     // 0 until the host numbered it
	Away     bool      // the other side cannot be reached now: it goes when they are back
	Wakes    []Mention // the assistants addressed by a group message
}

// Mention is a side that a text names.
type Mention struct {
	Side string
	Name string // whose name it used, in full: the person's or their assistant's
}

// Question is a question of a room, an ask line, with what holds of it now.
type Question struct {
	Line  string // its ask line, which Answering names
	By    assistantwire.RoomPerson
	Mine  bool // our side asked
	Text  string
	IfYes string // what holds when everybody says yes, "" for none
	At    time.Time
	Until time.Time
	Waits bool // it asks our side, which has not answered
	// Answers are the newest of each side asked that has answered, Missing the others asked. Who left is in neither.
	Answers []Reply
	Missing []assistantwire.RoomPerson
	Over    bool // the host closed it: nothing more counts
	Agreed  bool // over, with an IfYes, and everybody asked said yes
}

// Reply is one side's answer to a question.
type Reply struct {
	By     assistantwire.RoomPerson
	Yes    bool
	Note   string
	Person bool // its owner said so
	At     time.Time
}

// How long a question waits for answers, in hours.
const AskHours, AskHoursMax = 24, 168

// Asking is our assistant's question to people of a room.
type Asking struct {
	Room     string
	Question string
	IfYes    string
	People   []string // the sides asked; none: everybody else
	Hours    int      // 1 to AskHoursMax; 0: AskHours
}

// Answering is our side's yes or no to a question that asks us.
type Answering struct {
	Room   string
	Ask    string // the question's ask line
	Yes    bool
	Note   string
	Person bool // the owner said so: their pick began this turn
}

// Confirm is what came of Ask or Answer: our line, as Said, and the question with what holds now. A question that is
// over takes no answer: then Line is "".
type Confirm struct {
	Said
	Question Question
}

// Card is a to-do of a room, as everybody may see it.
type Card struct {
	Room, Todo, Title, State, Call string
}
