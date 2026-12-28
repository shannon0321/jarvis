package prompts

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The text of the chats shared with a colleague (assistant/rooms/roomagent).

// roomEnvelope is the envelope kind and state of what Persona brings into a chat's conversation; it says that the text
// is Persona's, so that nothing reads it as the owner's words.
const roomEnvelope = "room"

// RoomPeople are who a chat is between, by name.
type RoomPeople struct {
	Owner, Assistant      string
	Other, OtherAssistant string
}

// RoomLine is one line of a chat: who wrote it, and what, or a task card. Text is the words split into lines, which
// are quoted, so that nobody can fake a line of Persona's.
type RoomLine struct {
	Seq       int64 // 0: it has no number yet
	At        string
	Name      string // the writer's: the person's, or their assistant's
	Person    string // the person whose side wrote it
	Mine      bool   // our side's
	Assistant bool   // an assistant wrote it
	Waiting   bool   // ours, held for the owner
	Text      []string
	Card      bool
	Title     string
	State     string
}

// RoomText splits a line's words for RoomLine.Text.
func RoomText(words string) []string {
	return strings.Split(strings.ReplaceAll(words, "\r\n", "\n"), "\n")
}

// RoomTodo is an open to-do of a chat that waits for an answer there.
type RoomTodo struct{ ID, Title string }

// RoomTurn is the message that opens a chat's conversation (Opening) or brings it the chat's new lines.
type RoomTurn struct {
	RoomPeople
	ID      string // the envelope's
	Title   string // the envelope's: the chat by name, for a person
	Room    string
	Opening bool
	// Before are lines the conversation has read before, given to one that starts anew.
	Before  []RoomLine
	Lines   []RoomLine
	Left    bool // older new lines, or the end of a long one, were left out
	Waiting []RoomTodo
}

// RenderRoomTurn is that message.
func RenderRoomTurn(d RoomTurn) string {
	return FormatPersonaEnvelope(proto.PersonaEnvelope{ID: d.ID, Channel: proto.EnvelopeChannelSystem, Kind: roomEnvelope,
		State: roomEnvelope, Title: d.Title}, render("rooms/turn", d))
}

// RoomRead is what room_read answers about one chat.
type RoomRead struct {
	RoomPeople
	Room  string
	State string
	Cards []RoomLine
	Lines []RoomLine
	After int64 // what was asked for
	Left  bool  // older lines were left out
	More  bool  // newer ones were left out
	Next  int64 // read on after this
}

// RenderRoomRead is that answer.
func RenderRoomRead(d RoomRead) string { return render("rooms/read", d) }

// RoomListed is one chat of room_read's list.
type RoomListed struct {
	ID, Other, OtherAssistant, State string
	Unread                           int
}

// RenderRoomList is room_read without a chat.
func RenderRoomList(owner string, rooms []RoomListed) string {
	return render("rooms/list", struct {
		Owner string
		Rooms []RoomListed
	}{owner, rooms})
}

// RoomSent is room_send's answer.
type RoomSent struct {
	Other, OtherAssistant string
	Seq                   int64
	Away                  bool
	Held, Replaced        bool
	Todo, TrackError      string
}

// RenderRoomSent is that answer.
func RenderRoomSent(d RoomSent) string { return render("rooms/sent", d) }

// RenderRoomLook asks a small model whether the owner's line on its way out was meant for the chat.
func RenderRoomLook(d RoomPeople) string { return render("rooms/look", d) }

// RenderRoomDraft is the line it judges, with the lines before it.
func RenderRoomDraft(owner string, before []RoomLine, words string) string {
	return render("rooms/draft", struct {
		Owner  string
		Before []RoomLine
		Text   []string
	}{owner, before, RoomText(words)})
}
