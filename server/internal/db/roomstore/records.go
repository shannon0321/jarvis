// Package roomstore is the shared chats (assistant/rooms) in a manager's database: the rooms, their people and their
// lines.
package roomstore

import (
	"encoding/json"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// HeldTaken marks a line the owner took back that may already have reached the host: no page or reader shows it, and it
// comes back if the host numbers it after all. The other values of a line's Held are assistantwire.RoomHeld….
const HeldTaken = "taken"

// Room is a shared chat with its people.
type Room struct {
	ID             string
	Name           string // a group's; "" for a chat of two
	Host           string // the side that numbers the lines
	Session        string // our assistant's conversation for this chat, "" before there is one
	Rev            int64  // grows with every change of a line or of a person
	Pending        string // Call whose answer has yet to be published.
	Heard          int64  // the last line our assistant has read
	Seen           int64  // the last line the owner has read
	Muted          bool
	PermissionMode string // This owner's choice for the local assistant. Empty asks before commands.
	Created        time.Time
	Closed         *time.Time
	ClosedBy       string     // the side that ended it
	Removed        *time.Time // when the owner removed it: it is shown nowhere and goes once its link has ended
	People         []Person
}

// Person is one side of a room.
type Person struct {
	ReactionHave int64 // peer changes committed through this revision
	Side         string
	Profile      json.RawMessage // assistantwire.RoomProfile
	Agreed       *time.Time      // when its owner said that the words are the same
	Link         string          // our link to them, sealed; "" on our own row
	Left         *time.Time      // out of a group; the row stays, because old lines show who wrote them
	Groups       bool            // on a link: their version takes part in groups
}

// Line is one entry of a room.
type Line struct {
	// Local exchange state. Only the root stop receipt and pending origin are stored.
	Task        *assistantwire.RoomTaskSummary
	Chain       string
	Origin      string // Session awaiting a numbered proposal verdict.
	Stopped     bool
	EvidenceSeq int64
	Repeated    bool

	CollectReplyTo bool // Write only. Collect the quoted call with this publication.

	Files     []assistantwire.RoomFile // Insert only. Reads load bytes separately from the page.
	ReplyTo   string                   // A previous public message in this room.
	Call      string                   // The public request behind this side’s completed check.
	Names     json.RawMessage          // Local names at release, only for lines containing an address.
	Collected bool                     // This side handled a call or the replies to its own call.
	Limited   bool                     // A local request written under the limited-call policy.
	ID        string
	Room      string
	Seq       int64 // 0: it has no number yet
	Kind      string
	Side      string
	Assistant bool
	Body      json.RawMessage
	Held      string // why it has not left
	Todo      string // our own to-do behind a card
	At        time.Time
}
