package assistantwire

import (
	"encoding/json"
	"time"
)

// Chats shared with colleagues (assistant/rooms). A chat is a room: every installation in it keeps a copy of its lines,
// and one of them, the host, gives every line its number. A chat of two is also the link between its installations; a
// group, a room with a name and more people, has no link of its own and travels over its host's links with each member.

// The owner's routes of the shared chats.
const (
	RoomCreateRoute     = "POST /api/v1/rooms"
	RoomJoinRoute       = "POST /api/v1/rooms/join"
	RoomAgreeRoute      = "POST /api/v1/rooms/{id}/agree"
	RoomLeaveRoute      = "POST /api/v1/rooms/{id}/leave"
	RoomLinesRoute      = "GET /api/v1/rooms/{id}/lines"
	RoomTasksRoute      = "GET /api/v1/rooms/{id}/tasks"
	RoomTaskRoute       = "GET /api/v1/rooms/{id}/tasks/{task}"
	RoomSayRoute        = "POST /api/v1/rooms/{id}/lines"
	RoomLineRoute       = "POST /api/v1/rooms/{id}/lines/{line}"
	RoomPatchRoute      = "PATCH /api/v1/rooms/{id}"
	RoomUploadRoute     = "POST /api/v1/rooms/{id}/attachments"
	RoomAttachmentRoute = "GET /api/v1/rooms/{id}/lines/{line}/attachments/{index}"
	RoomPhotoRoute      = "GET /api/v1/rooms/{id}/photos/{hash}"
	RoomGroupsRoute     = "POST /api/v1/rooms/groups" // RoomGroupCreate, answered by RoomJoined
)

// RoomSyncRoute is the colleague's hub's call to the host's (RoomSync in, RoomSync out), opened only by a scoped
// credential holding extwire.A2ARoomPrefix + the room's id.
const RoomSyncRoute = "POST /api/v1/a2a/rooms/{room_id}/sync"

func init() {
	Routes = append(Routes, RoomCreateRoute, RoomJoinRoute, RoomAgreeRoute, RoomLeaveRoute, RoomLinesRoute,
		RoomTasksRoute, RoomTaskRoute, RoomSayRoute, RoomLineRoute, RoomPatchRoute, RoomUploadRoute, RoomAttachmentRoute, RoomPhotoRoute, RoomGroupsRoute, RoomSyncRoute)
}

// The codes of a shared chat's refusals, from this side's routes and from a colleague's hub.
const (
	CodeRoomTasksUnavailable = "room_tasks_unavailable"
	CodeRoomTaskConflict     = "room_task_conflict"

	CodeRoomInvitation  = "room_invitation"  // not an invitation, for another version, or our own
	CodeRoomAddress     = "room_address"     // nobody else can reach the address in it
	CodeRoomExpired     = "room_expired"     // the invitation is over: older than a day, or taken back
	CodeRoomTaken       = "room_taken"       // someone else took the invitation
	CodeRoomUnreachable = "room_unreachable" // the other side cannot be reached now; try again
	CodeRoomConnected   = "room_connected"   // already connected with this side
	CodeRoomKey         = "room_key"         // the proof of the link does not match
	CodeRoomMode        = "room_permission_mode"
	CodeRoomModePending = "room_permission_mode_pending"
	CodeRoomClosed      = "room_closed"      // the chat is not open
	CodeRoomUnknown     = "room_unknown"     // no such chat, line or photo
	CodeRoomLineSent    = "room_line_sent"   // the line has left already
	CodeRoomLineSecret  = "room_line_secret" // a password, a key or a private path never leaves
	CodeRoomBusy        = "room_busy"        // the other side is called too often: later, and it is not away
	CodeRoomNames       = "room_names"       // the owner or the assistant has no name yet
	CodeRoomName        = "room_name"        // a group's name is empty or too long
	CodeRoomPeople      = "room_people"      // not 2 to 19 others connected with this side whose versions know groups
)

// RoomVersion is the version of the exchange and of the invitation.
const RoomVersion = 1

// The limits of the exchange.
const (
	RoomTextMax         = 8000    // characters of a line's text
	RoomTitleMax        = 80      // characters of a card's title
	RoomAttachmentBytes = 8 << 20 // decoded files of a line
	RoomSyncBaseBytes   = 1 << 20 // the entire exchange except base64 file data
	RoomSyncBytes       = RoomSyncBaseBytes + 4*((RoomAttachmentBytes+2)/3)
	RoomCallLines       = 100       // lines each way in one call
	RoomCallBytes       = 256 << 10 // bytes of line bodies each way in one call
	RoomWaitMax         = 25        // seconds an answer may wait for news

	RoomNameMax      = 80 // characters of a group's name
	RoomGroupMin     = 3  // people of a group, its host included
	RoomGroupMax     = 20
	RoomGroupsMax    = 100       // groups two sides take part in together
	RoomProfileBytes = 256 << 10 // bytes of profiles in one call
	RoomQuestionMax  = 280       // characters of a question,
	RoomIfYesMax     = 160       // of what holds when everybody says yes,
	RoomNoteMax      = 200       // and of an answer's note
)

// Line kinds. A side keeps a kind it does not know, which a newer version wrote.
const (
	RoomKindContinue = "continue"
	RoomKindSaid     = "said"
	RoomKindTask     = "task"
	RoomKindRoomTask = "room_task"
	RoomKindEvent    = "event"
	RoomKindAsk      = "ask"    // a question an assistant asks for a yes or a no from some
	RoomKindAnswer   = "answer" // one side's answer to it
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
	RoomStopped   = "stopped"   // historical pause from an older host
	RoomStarted   = "started"   // a group's first line
	RoomLeft      = "left"      // a side is out of a group
	RoomAskClosed = "closed"    // a question is over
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
	Key         string `json:"key,omitempty"`
	RoomTasksV1 bool   `json:"room_tasks_v1,omitempty"`
	// Hello is the handshake only.
	Hello *RoomHello `json:"hello,omitempty"`
	// Me is the side's profile: when it changed, and in the first exchange after a start.
	Me     *RoomProfile `json:"me,omitempty"`
	Groups bool         `json:"groups,omitempty"` // in every half: this side takes part in groups
	Agreed bool         `json:"agreed,omitempty"` // this side's owner said that the words are the same
	Closed bool         `json:"closed,omitempty"` // this side ended the connection: the last word
	// Rooms are the link's own room and, between sides that know groups, each group that one of them hosts and both
	// are in.
	Rooms []RoomFrame `json:"rooms,omitempty"`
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
	Attachments    bool   `json:"attachments,omitempty"`
	Calls          bool   `json:"calls,omitempty"`
	Name           string `json:"name"`
	Assistant      string `json:"assistant"`
	Hue            string `json:"hue"`
	Look           string `json:"look,omitempty"` // one of the eight faces; "" is the butler
	Photo          string `json:"photo,omitempty"`
	AssistantPhoto string `json:"assistant_photo,omitempty"` // a JPEG data URL
	Team           string `json:"team,omitempty"`            // the person's
	// At is when its side changed it, Unix milliseconds of that side's clock: an older one never replaces a newer one.
	At int64 `json:"at,omitempty"`
}

// RoomFrame is one room's part of an exchange.
type RoomFrame struct {
	// A non-nil cursor advertises support, including before the first reaction.
	ReactionHave *int64         `json:"reaction_have,omitempty"`
	Reactions    []RoomReaction `json:"reactions,omitempty"`
	TasksReady   bool           `json:"tasks_ready,omitempty"` // set only by this room’s host
	ID           string         `json:"id"`
	Have         int64          `json:"have"` // the last numbered line this side has
	// Lines are, from the host, the numbered lines the other lacks and, from a member, its own that have no number yet.
	Lines []RoomLine `json:"lines,omitempty"`
	Now   string     `json:"now,omitempty"` // RoomThinking…: what this side's assistant is at
	// Group (a group host's) is what of the group the member was not told yet.
	Group *RoomGroup `json:"group,omitempty"`
	// Others (a group host's) are what the other members' assistants are at.
	Others []RoomNow `json:"others,omitempty"`
	// Left, from a member: its owner left the group. From the host: the member is out, or the group is over.
	Left bool `json:"left,omitempty"`
}

// RoomGroup is what a group's host tells a member about it: all of it when it is new to them, after that what changed.
type RoomGroup struct {
	Name   string       `json:"name"`
	Sides  []string     `json:"sides"`            // everybody in it now, the host first: always the complete list
	People []RoomMember `json:"people,omitempty"` // the profiles the member was not told as they are now
}

// RoomMember is one side of a group with its profile.
type RoomMember struct {
	Side string `json:"side"`
	RoomProfile
}

// RoomFile carries bytes only on the upload and the authenticated exchange.
type RoomFile struct {
	Name string `json:"name"`
	Data []byte `json:"data"`
}

// RoomAttachment is the descriptor in a page, in the same order as the files.
type RoomAttachment struct {
	Name string `json:"name"`
	Mime string `json:"mime"`
	Size int    `json:"size"`
}

// RoomLine is one entry of a room. Its writer gives it its id, so a line that comes twice is the same line.
type RoomLine struct {
	Attachments []RoomFile      `json:"attachments,omitempty"`
	ReplyTo     string          `json:"reply_to,omitempty"` // A numbered message in this room.
	ID          string          `json:"id"`
	Seq         int64           `json:"seq,omitempty"`
	Kind        string          `json:"kind"`
	Side        string          `json:"side"`
	Assistant   bool            `json:"assistant,omitempty"` // the side's assistant wrote it
	At          time.Time       `json:"at"`
	Body        json.RawMessage `json:"body"` // RoomSaidBody, RoomTaskBody, RoomTaskAction, RoomEventBody, RoomAskBody or RoomAnswerBody, by Kind
}

// RoomContinue identifies the pause acknowledged by an older client.
type RoomContinue struct {
	Pause string `json:"pause"`
}

// RoomSaidBody is the body of a said line.
type RoomSaidBody struct {
	Outcome     string           `json:"outcome,omitempty"`
	RoomTaskID  string           `json:"room_task_id,omitempty"`
	Attachments []RoomAttachment `json:"attachments,omitempty"`
	Answers     string           `json:"answers,omitempty"`
	Text        string           `json:"text"`
	Decided     bool             `json:"decided,omitempty"` // the owner's answer caused it
}

// RoomTaskBody is the body of a task line: the newest line of a card is the card.
type RoomTaskBody struct {
	Card  string `json:"card"`
	Title string `json:"title"`
	State string `json:"state"` // RoomCard…
}

// RoomTaskInput is the task argument of room_send. Text comes from the
// enclosing send. Routing, answer receipts and worker snapshots are server-owned.
type RoomTaskInput struct {
	Op           string         `json:"op"`
	RoomTaskID   string         `json:"room_task_id,omitempty"`
	IfRev        int64          `json:"if_rev,omitempty"`
	IfUpdatedSeq int64          `json:"if_updated_seq,omitempty"`
	Title        string         `json:"title,omitempty"`
	Goal         string         `json:"goal,omitempty"`
	Acceptance   string         `json:"acceptance,omitempty"`
	HumanReply   string         `json:"human_reply,omitempty"`
	StepID       string         `json:"step_id,omitempty"`
	Links        []RoomTaskLink `json:"links,omitempty"`
}

// RoomTaskAction is one public move. The line envelope supplies its writer and order.
type RoomTaskAction struct {
	Op           string         `json:"op"`
	RoomTaskID   string         `json:"room_task_id"`
	Answers      string         `json:"answers,omitempty"`
	Text         string         `json:"text,omitempty"`
	Links        []RoomTaskLink `json:"links,omitempty"`
	IfRev        int64          `json:"if_rev,omitempty"`
	IfUpdatedSeq int64          `json:"if_updated_seq,omitempty"`
	Title        string         `json:"title,omitempty"`
	Goal         string         `json:"goal,omitempty"`
	Acceptance   string         `json:"acceptance,omitempty"`
	To           *RoomTaskActor `json:"to,omitempty"`
	HumanReply   string         `json:"human_reply,omitempty"`
	StepID       string         `json:"step_id,omitempty"` // update about the writer's own step
	Step         *RoomTaskStep  `json:"step,omitempty"`
}

const (
	RoomOutcomeConclusion = "conclusion"
	RoomOutcomeMessage    = "message"

	RoomTaskCreate    = "create"
	RoomTaskJoin      = "join"
	RoomTaskHandoff   = "handoff"
	RoomTaskWaitHuman = "wait_human"
	RoomTaskBlock     = "block"
	RoomTaskCancel    = "cancel"
	RoomTaskDone      = "done"
	RoomTaskUpdate    = "update"
	RoomTaskStepOp    = "step"

	RoomTaskOpen         = "open"
	RoomTaskInProgress   = "in_progress"
	RoomTaskWaitingPeer  = "waiting_peer"
	RoomTaskWaitingHuman = "waiting_human"
	RoomTaskBlocked      = "blocked"
	RoomTaskCancelled    = "cancelled"
	RoomStepWithdrawn    = "withdrawn"
	RoomActorAssistant   = "assistant"
	RoomActorHuman       = "human"
)

// Known reports whether this version can apply the move. An unknown move makes the task read-only.
func (a RoomTaskAction) Known() bool {
	switch a.Op {
	case RoomTaskCreate, RoomTaskJoin, RoomTaskHandoff, RoomTaskWaitHuman, RoomTaskBlock, RoomTaskCancel, RoomTaskDone, RoomTaskUpdate, RoomTaskStepOp:
		return true
	}
	return false
}

type RoomTaskActor struct {
	Side string `json:"side"`
	Kind string `json:"kind"`
}

type RoomTaskLink struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

// MarshalJSON projects only public step fields, even when a caller supplies
// an owner-enriched step. A federated action never carries a private binding.
func (a RoomTaskAction) MarshalJSON() ([]byte, error) {
	type action RoomTaskAction
	if s := a.Step; s != nil {
		a.Step = &RoomTaskStep{StepID: s.StepID, Version: s.Version, PublicTitle: s.PublicTitle, State: s.State}
	}
	return json.Marshal(action(a))
}

type RoomTaskStep struct {
	LocalTodoID string `json:"local_todo_id,omitempty"`
	StepID      string `json:"step_id"`
	Version     int64  `json:"version"`
	PublicTitle string `json:"public_title"`
	State       string `json:"state"` // RoomCardWorking, Waiting, Blocked, Done or RoomStepWithdrawn
}

type RoomTaskStepView struct {
	RoomTaskStep
	Side       string `json:"side"`
	UpdatedSeq int64  `json:"updated_seq"`
}

// RoomTaskSummary is the Manager's projection at the create anchor and in the room task list.
type RoomTaskSummary struct {
	// Local owner view only.
	SyncStatus       string `json:"sync_status,omitempty"`
	LastSyncedAt     string `json:"last_synced_at,omitempty"`
	DeliveryError    string `json:"delivery_error,omitempty"`
	ExchangeLineID   string `json:"exchange_line_id,omitempty"`
	ExchangeRepeated bool   `json:"exchange_repeated,omitempty"`
	ExchangeStopped  bool   `json:"exchange_stopped,omitempty"`

	RoomTaskID  string             `json:"room_task_id"`
	CreatorSide string             `json:"creator_side"`
	Title       string             `json:"title"`
	Goal        string             `json:"goal"`
	Acceptance  string             `json:"acceptance"`
	State       string             `json:"state"`
	NextActor   *RoomTaskActor     `json:"next_actor,omitempty"`
	NextAction  string             `json:"next_action,omitempty"`
	Rev         int64              `json:"rev"`
	UpdatedSeq  int64              `json:"updated_seq"`
	Steps       []RoomTaskStepView `json:"steps"`
	Result      string             `json:"result,omitempty"`
	ReadOnly    bool               `json:"read_only,omitempty"`
}

// RoomTaskPage uses an exclusive cursor, before for lists and after for history.
type RoomTaskPage struct {
	AsOfSeq  int64 `json:"as_of_seq"`
	Next     int64 `json:"next,omitempty"`
	More     bool  `json:"more"`
	Complete bool  `json:"complete"`
}

type RoomTaskList struct {
	RoomTaskPage
	Tasks []RoomTaskSummary `json:"tasks"`
}

type RoomTaskDetail struct {
	RoomTaskPage
	Task    RoomTaskSummary `json:"task"`
	History []RoomLine      `json:"history"`
}

// RoomEventBody is the body of an event line, written by the host.
type RoomEventBody struct {
	What string `json:"what"`           // RoomConnected, RoomStopped, RoomStarted, RoomLeft, RoomAskClosed
	Side string `json:"side,omitempty"` // RoomLeft: who
	Ask  string `json:"ask,omitempty"`  // RoomAskClosed: the ask line
}

// RoomAskBody is the body of an ask line.
type RoomAskBody struct {
	Question string    `json:"question"`
	IfYes    string    `json:"if_yes,omitempty"` // what holds when everybody says yes
	People   []string  `json:"people"`           // the sides asked, never the asker's
	Until    time.Time `json:"until"`
}

// RoomAnswerBody is the body of an answer line: one side's answer to an ask line.
type RoomAnswerBody struct {
	Ask    string `json:"ask"` // the ask line
	Yes    bool   `json:"yes"`
	Note   string `json:"note,omitempty"`
	Person bool   `json:"person,omitempty"` // the side's owner said so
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

// RoomPrompt is an unanswered question for this owner, including older pages.
type RoomPrompt struct {
	Line  string    `json:"line"`
	Text  string    `json:"text"`
	IfYes string    `json:"if_yes,omitempty"`
	At    time.Time `json:"at"`
}

// RoomRow is a shared chat on a page: the row of kind proto.RowsRoom.
type RoomRow struct {
	TasksReady  bool         `json:"tasks_ready,omitempty"`
	ActiveTasks int          `json:"active_tasks,omitempty"`
	Attachments bool         `json:"attachments,omitempty"`
	Calls       bool         `json:"calls,omitempty"`
	Prompts     []RoomPrompt `json:"prompts,omitempty"`
	Paused      string       `json:"paused,omitempty"` // only older managers advertise a pause
	// Local to the owner. Only an open room advertises a default and accepts changes.
	PermissionMode        string `json:"permission_mode,omitempty"`
	DefaultPermissionMode string `json:"default_permission_mode,omitempty"`
	ID                    string `json:"id"`
	Name                  string `json:"name,omitempty"` // a group's; a chat of two has none
	State                 string `json:"state"`          // RoomState…
	Me                    string `json:"me"`             // my side
	Host                  string `json:"host"`           // the side that keeps the room
	// People are the room's sides, me first and then in the host's order; who left a group stays.
	People []RoomPerson `json:"people"`
	Words  []string     `json:"words,omitempty"`  // while comparing
	Agreed []string     `json:"agreed,omitempty"` // the sides whose owner said that the words are the same
	// ClosedBy is "me" or "them".
	ClosedBy    string      `json:"closed_by,omitempty"`
	ExpiresAt   *time.Time  `json:"expires_at,omitempty"` // while invited
	Session     *SessionRef `json:"session,omitempty"`    // my assistant's conversation for this chat, once it is there
	Rev         int64       `json:"rev"`                  // the lines read differently when it grew
	At          time.Time   `json:"at"`                   // the last line, else when it opened
	LastReadSeq int64       `json:"last_read_seq"`
	Unread      int         `json:"unread"` // lines of others after what I have seen
	Now         []RoomNow   `json:"now,omitempty"`
	AwaySince   *time.Time  `json:"away_since,omitempty"` // the other side cannot be reached
	Muted       bool        `json:"muted,omitempty"`
	Groups      bool        `json:"groups,omitempty"` // a chat of two: the other side's version knows groups
}

// RoomPerson is one side as a page shows it. Both photos are content hashes read at RoomPhotoRoute.
type RoomPerson struct {
	HumanMention   string `json:"human_mention,omitempty"` // Complete address to insert for this person.
	Calls          bool   `json:"calls,omitempty"`
	Away           bool   `json:"away,omitempty"`
	Side           string `json:"side"`
	Name           string `json:"name"`
	Assistant      string `json:"assistant"`
	Hue            string `json:"hue"`
	Look           string `json:"look,omitempty"`
	Photo          string `json:"photo,omitempty"`
	AssistantPhoto string `json:"assistant_photo,omitempty"`
	Team           string `json:"team,omitempty"`
	Left           bool   `json:"left,omitempty"` // out of the group
}

// RoomNow is what one side's assistant is at.
type RoomNow struct {
	Answers string `json:"answers,omitempty"`
	Side    string `json:"side"`
	Doing   string `json:"doing"`
}

// RoomLineView is a line as the owner's page reads it.
type RoomLineView struct {
	ExchangeRepeated bool  `json:"exchange_repeated,omitempty"`
	ExchangeStopped  *bool `json:"exchange_stopped,omitempty"` // nil for a line without local call controls.

	RoomTask      *RoomTaskSummary `json:"room_task,omitempty"`
	ReplyTo       string           `json:"reply_to,omitempty"`
	HumanMentions []string         `json:"human_mentions,omitempty"` // Side IDs of the people addressed at release.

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
	Ask       *RoomAskState   `json:"ask,omitempty"`       // on an ask line: what holds of its question
}

// RoomAskState is what holds of a question. The page gets no answer lines: the answers come here.
type RoomAskState struct {
	Answers []RoomAskAnswer `json:"answers"` // the newest of each side asked that has answered
	Missing []string        `json:"missing"` // the sides asked that have not
	Over    bool            `json:"over"`
	Agreed  bool            `json:"agreed"` // over, with something that holds if yes, and everybody asked said yes
}

// RoomAskAnswer is one side's answer to a question.
type RoomAskAnswer struct {
	Side   string    `json:"side"`
	Yes    bool      `json:"yes"`
	Note   string    `json:"note,omitempty"`
	Person bool      `json:"person,omitempty"` // its owner said so
	At     time.Time `json:"at"`
}

// RoomLines answers RoomLinesRoute: oldest first, my own lines that have not left last.
type RoomLines struct {
	Lines []RoomLineView `json:"lines"`
	More  bool           `json:"more"` // there are older ones
	// Top, on the newest page of a group, is what was agreed last: there while one of its cards is open or it was
	// agreed in the last 24 hours.
	Top *RoomTop `json:"top,omitempty"`
}

// RoomTop is what was agreed last, with the cards that came of it.
type RoomTop struct {
	Ask   string        `json:"ask"`   // the ask line
	Text  string        `json:"text"`  // what holds
	At    time.Time     `json:"at"`    // when it was agreed
	Cards []RoomTopCard `json:"cards"` // open now, oldest first: begun after the question, or still open
	Done  int           `json:"done"`
	All   int           `json:"all"`
}

// RoomTopCard is a card under what was agreed.
type RoomTopCard struct {
	Card  string `json:"card"`
	Title string `json:"title"`
	State string `json:"state"` // RoomCard…
	Side  string `json:"side"`
}

// RoomGroupCreate is RoomGroupsRoute's body: the page made the group's id, so a repeat is the same group.
type RoomGroupCreate struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	People []string `json:"people"` // the sides of the others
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

// RoomJoined answers RoomJoinRoute and RoomGroupsRoute.
type RoomJoined struct {
	ID string `json:"id"`
}

// RoomSay is the owner's line on RoomSayRoute: the page made its id, so a repeat is the same line.
type RoomSay struct {
	RoomTaskID  string     `json:"room_task_id,omitempty"`
	Attachments []RoomFile `json:"attachments,omitempty"`
	ReplyTo     string     `json:"reply_to,omitempty"`
	ID          string     `json:"id"`
	Text        string     `json:"text"`
}

// Owner actions on a room line.
const (
	RoomYes            = "yes"
	RoomStopExchange   = "stop_exchange"
	RoomResumeExchange = "resume_exchange"
	RoomNo             = "no"
	RoomProceed        = "continue"
	RoomTakeBack       = "take_back"
	RoomSendNow        = "send"
)

// RoomLineDo is RoomLineRoute's body.
type RoomLineDo struct {
	Do string `json:"do"`
}

// RoomPatch is RoomPatchRoute's body; a field left out stays as it is.
type RoomPatch struct {
	PermissionMode *string `json:"permission_mode,omitempty"` // empty restores inheritance
	Seen           *int64  `json:"seen,omitempty"`            // the last line the owner has read
	Muted          *bool   `json:"muted,omitempty"`
}
