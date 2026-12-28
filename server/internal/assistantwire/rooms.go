package assistantwire

import (
	"encoding/json"
	"time"
)

// Chats shared with a colleague (assistant/rooms). A chat is a room: two installations each keep a copy of its lines,
// and one of them, the host, gives every line its number.

// The owner's routes of the shared chats.
const (
	RoomCreateRoute = "POST /api/v1/rooms"
	RoomJoinRoute   = "POST /api/v1/rooms/join"
	RoomAgreeRoute  = "POST /api/v1/rooms/{id}/agree"
	RoomLeaveRoute  = "POST /api/v1/rooms/{id}/leave"
	RoomLinesRoute  = "GET /api/v1/rooms/{id}/lines"
	RoomSayRoute    = "POST /api/v1/rooms/{id}/lines"
	RoomLineRoute   = "POST /api/v1/rooms/{id}/lines/{line}"
	RoomPatchRoute  = "PATCH /api/v1/rooms/{id}"
	RoomPhotoRoute  = "GET /api/v1/rooms/{id}/photos/{hash}"
)

// RoomSyncRoute is the colleague's hub's call to the host's (RoomSync in, RoomSync out), opened only by a scoped
// credential holding extwire.A2ARoomPrefix + the room's id.
const RoomSyncRoute = "POST /api/v1/a2a/rooms/{room_id}/sync"

func init() {
	Routes = append(Routes, RoomCreateRoute, RoomJoinRoute, RoomAgreeRoute, RoomLeaveRoute, RoomLinesRoute, RoomSayRoute,
		RoomLineRoute, RoomPatchRoute, RoomPhotoRoute, RoomSyncRoute)
}

// The codes of a shared chat's refusals, from this side's routes and from a colleague's hub.
const (
	CodeRoomInvitation  = "room_invitation"  // not an invitation, for another version, or our own
	CodeRoomAddress     = "room_address"     // nobody else can reach the address in it
	CodeRoomExpired     = "room_expired"     // the invitation is over: older than a day, or taken back
	CodeRoomTaken       = "room_taken"       // someone else took the invitation
	CodeRoomUnreachable = "room_unreachable" // the other side cannot be reached now; try again
	CodeRoomConnected   = "room_connected"   // already connected with this side
	CodeRoomKey         = "room_key"         // the proof of the link does not match
	CodeRoomClosed      = "room_closed"      // the chat is not open
	CodeRoomUnknown     = "room_unknown"     // no such chat, line or photo
	CodeRoomLineSent    = "room_line_sent"   // the line has left already
	CodeRoomLineSecret  = "room_line_secret" // a password, a key or a private path never leaves
	CodeRoomBusy        = "room_busy"        // the other side is called too often: later, and it is not away
	CodeRoomNames       = "room_names"       // the owner or the assistant has no name yet
)

// RoomVersion is the version of the exchange and of the invitation.
const RoomVersion = 1

// The limits of the exchange.
const (
	RoomTextMax   = 8000      // characters of a line's text
	RoomTitleMax  = 80        // characters of a card's title
	RoomCallLines = 100       // lines each way in one call
	RoomCallBytes = 256 << 10 // bytes of line bodies each way in one call
	RoomWaitMax   = 25        // seconds an answer may wait for news
)

// Line kinds. A side keeps a kind it does not know, which a newer version wrote.
const (
	RoomKindSaid  = "said"
	RoomKindTask  = "task"
	RoomKindEvent = "event"
)

// The states of a task card.
const (
	RoomCardWorking = "working"
	RoomCardWaiting = "waiting"
	RoomCardDone    = "done"
	RoomCardBlocked = "blocked"
	RoomCardGone    = "gone" // takes the card away
)

// What an event line says.
const (
	RoomConnected = "connected" // both owners agreed
	RoomStopped   = "stopped"   // the assistants stopped answering each other
)

// What a side's assistant is at.
const (
	RoomThinking = "thinking"
	RoomChecking = "checking"
	RoomWriting  = "writing"
	RoomAsking   = "asking"
)

// Why a line of ours has not left.
const (
	RoomHeldFiveSeconds  = "five_seconds"  // the owner may still take it back
	RoomHeldForAssistant = "for_assistant" // it reads as meant for the assistant
	RoomHeldPrivate      = "private"       // it reads as private
	RoomHeldSecret       = "secret"        // it holds a password, a key or a private path
	RoomHeldOwner        = "owner"         // the assistant asked the owner to release these words
)

// The states of a room on a page.
const (
	RoomStateInvited   = "invited"
	RoomStateComparing = "comparing"
	RoomStateOpen      = "open"
	RoomStateClosed    = "closed"
)

// RoomSync is one side's half of an exchange: what it has, and what the other may lack. The caller sends one and the
// host answers with its own; both halves mean the same in both directions.
type RoomSync struct {
	V int `json:"v"` // RoomVersion
	// Key is the caller's proof, in every call after the handshake.
	Key string `json:"key,omitempty"`
	// Hello is the handshake only.
	Hello *RoomHello `json:"hello,omitempty"`
	// Me is the side's profile: when it changed, and in the first exchange after a start.
	Me     *RoomProfile `json:"me,omitempty"`
	Agreed bool         `json:"agreed,omitempty"` // this side's owner said that the words are the same
	Closed bool         `json:"closed,omitempty"` // this side ended the connection: the last word
	Rooms  []RoomFrame  `json:"rooms,omitempty"`
	// Wait (the caller's) is how many seconds the answer may wait for news, 0 to RoomWaitMax.
	Wait int `json:"wait,omitempty"`
}

// RoomHello is one step of the handshake: the caller commits to a nonce, the host answers with its own, then the
// caller shows its nonce.
type RoomHello struct {
	Commit string `json:"commit,omitempty"` // hex SHA-256 of the caller's nonce
	Nonce  string `json:"nonce,omitempty"`  // 32 random bytes, hex
	Side   string `json:"side,omitempty"`
}

// RoomProfile is what a colleague sees of a side.
type RoomProfile struct {
	Name      string `json:"name"`
	Assistant string `json:"assistant"`
	Hue       string `json:"hue"`
	Look      string `json:"look,omitempty"`  // one of the eight faces; "" is the butler
	Photo     string `json:"photo,omitempty"` // a JPEG data URL
}

// RoomFrame is one room's part of an exchange.
type RoomFrame struct {
	ID   string `json:"id"`
	Have int64  `json:"have"` // the last numbered line this side has
	// Lines are, from the host, the numbered lines the other lacks and, from a member, its own that have no number yet.
	Lines []RoomLine `json:"lines,omitempty"`
	Now   string     `json:"now,omitempty"` // RoomThinking…: what this side's assistant is at
}

// RoomLine is one entry of a room. Its writer gives it its id, so a line that comes twice is the same line.
type RoomLine struct {
	ID        string          `json:"id"`
	Seq       int64           `json:"seq,omitempty"`
	Kind      string          `json:"kind"`
	Side      string          `json:"side"`
	Assistant bool            `json:"assistant,omitempty"` // the side's assistant wrote it
	At        time.Time       `json:"at"`
	Body      json.RawMessage `json:"body"` // RoomSaidBody, RoomTaskBody or RoomEventBody, by Kind
}

// RoomSaidBody is the body of a said line.
type RoomSaidBody struct {
	Text    string `json:"text"`
	Decided bool   `json:"decided,omitempty"` // the owner's press released or caused it
}

// RoomTaskBody is the body of a task line: the newest line of a card is the card.
type RoomTaskBody struct {
	Card  string `json:"card"`
	Title string `json:"title"`
	State string `json:"state"` // RoomCard…
}

// RoomEventBody is the body of an event line, written by the host.
type RoomEventBody struct {
	What string `json:"what"` // RoomConnected, RoomStopped
}

// RoomInvitation is what an invitation's text carries: how to reach the host, and the credential that opens the room.
type RoomInvitation struct {
	V          int      `json:"v"`
	Addresses  []string `json:"u"`           // the host's hub, in the order to try them: at most four
	Pin        string   `json:"p,omitempty"` // the key of the hub's certificate (link.Pin)
	Room       string   `json:"r"`
	Credential string   `json:"t"`
	Manager    string   `json:"m,omitempty"` // the host's assistant on its hub
}

// RoomRow is a shared chat on a page: the row of kind proto.RowsRoom.
type RoomRow struct {
	ID    string `json:"id"`
	State string `json:"state"` // RoomState…
	Me    string `json:"me"`    // my side
	// People are the room's sides, me first.
	People []RoomPerson `json:"people"`
	Words  []string     `json:"words,omitempty"`  // while comparing
	Agreed []string     `json:"agreed,omitempty"` // the sides whose owner said that the words are the same
	// ClosedBy is "me" or "them".
	ClosedBy  string      `json:"closed_by,omitempty"`
	ExpiresAt *time.Time  `json:"expires_at,omitempty"` // while invited
	Session   *SessionRef `json:"session,omitempty"`    // my assistant's conversation for this chat, once it is there
	Rev       int64       `json:"rev"`                  // the lines read differently when it grew
	At        time.Time   `json:"at"`                   // the last line, else when it opened
	Unread    int         `json:"unread"`               // lines of others after what I have seen
	Now       []RoomNow   `json:"now,omitempty"`
	AwaySince *time.Time  `json:"away_since,omitempty"` // the other side cannot be reached
	Muted     bool        `json:"muted,omitempty"`
}

// RoomPerson is one side as a page shows it. Photo is the hash of the picture, read at RoomPhotoRoute.
type RoomPerson struct {
	Side      string `json:"side"`
	Name      string `json:"name"`
	Assistant string `json:"assistant"`
	Hue       string `json:"hue"`
	Look      string `json:"look,omitempty"`
	Photo     string `json:"photo,omitempty"`
}

// RoomNow is what one side's assistant is at.
type RoomNow struct {
	Side  string `json:"side"`
	Doing string `json:"doing"`
}

// RoomLineView is a line as the owner's page reads it.
type RoomLineView struct {
	ID        string          `json:"id"`
	Seq       int64           `json:"seq,omitempty"`
	Kind      string          `json:"kind"`
	Side      string          `json:"side"`
	Assistant bool            `json:"assistant,omitempty"`
	At        time.Time       `json:"at"`
	Body      json.RawMessage `json:"body"`
	Held      string          `json:"held,omitempty"`      // RoomHeld…
	LeavesAt  *time.Time      `json:"leaves_at,omitempty"` // in its five seconds
	TodoID    string          `json:"todo_id,omitempty"`   // my own card
}

// RoomLines answers RoomLinesRoute: oldest first, my own lines that have not left last.
type RoomLines struct {
	Lines []RoomLineView `json:"lines"`
	More  bool           `json:"more"` // there are older ones
}

// RoomCreate is RoomCreateRoute's body: the page made the room's id, minted the credential for it at the hub, and
// says where this hub is reached, as GET /api/v1/endpoints tells: the page's own address first, then the hub's, with
// the pin of its certificate's key.
type RoomCreate struct {
	ID         string   `json:"id"`
	Credential string   `json:"credential"`
	Addresses  []string `json:"addresses"`
	Pin        string   `json:"pin,omitempty"`
}

// RoomInvitationText is the answer of RoomCreateRoute and the body of RoomJoinRoute: the text to send.
type RoomInvitationText struct {
	Invitation string `json:"invitation"`
}

// RoomJoined answers RoomJoinRoute.
type RoomJoined struct {
	ID string `json:"id"`
}

// RoomSay is the owner's line on RoomSayRoute: the page made its id, so a repeat is the same line.
type RoomSay struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// What RoomLineRoute does with a line that has not left.
const (
	RoomTakeBack = "take_back"
	RoomSendNow  = "send"
)

// RoomLineDo is RoomLineRoute's body.
type RoomLineDo struct {
	Do string `json:"do"`
}

// RoomPatch is RoomPatchRoute's body; a field left out stays as it is.
type RoomPatch struct {
	Seen  *int64 `json:"seen,omitempty"` // the last line the owner has read
	Muted *bool  `json:"muted,omitempty"`
}
