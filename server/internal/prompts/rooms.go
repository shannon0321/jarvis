package prompts

import (
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The text of the chats shared with a colleague (assistant/rooms/roomagent).

// roomEnvelope is the envelope kind and state of what Persona brings into a chat's conversation; it says that the text
// is Persona's, so that nothing reads it as the owner's words.
const roomEnvelope = "room"

// RoomSilent opts out of a final post only as the entire final text.
const RoomSilent = "[silent]"

// RoomPeople are who a chat is between, by name: two, or a group's.
type RoomPeople struct {
	Owner, Assistant      string
	Other, OtherAssistant string // a chat of two
	OtherTeam             string // "" when they said none
	Group                 string // a group's name, "" for a chat of two
	Members               []RoomMember
	Unlinked              []string // the members' people Owner has no chat of their own with
}

// RoomMember is one of a group besides the owner's side.
type RoomMember struct{ Name, Assistant, Team string }

// RoomLine is one line of a chat: who wrote it, and what, or a task card. Text is the words split into lines, which
// are quoted, so that nobody can fake a line of Persona's.
type RoomLine struct {
	Outcome, RoomTaskID string
	Repeated, Stopped   bool
	Replies             []RoomLine
	ID                  string
	Seq                 int64 // 0: it has no number yet
	At                  string
	Name                string // the writer's: the person's, or their assistant's
	Person              string // the person whose side wrote it
	Mine                bool   // our side's
	Assistant           bool   // an assistant wrote it
	Ask                 bool   // a question
	Text                []string
	Card                bool
	Title               string
	State               string
}

// RoomText splits a line's words for RoomLine.Text.
func RoomText(words string) []string {
	return strings.Split(strings.ReplaceAll(words, "\r\n", "\n"), "\n")
}

// RoomQuestion is a question of a chat with what holds of it now. By, ByAssistant and every reply name who.
type RoomQuestion struct {
	ID              string // its line, which room_confirm answers
	By, ByAssistant string
	Mine            bool // our side asked
	Waits           bool // it asks our side, which has not answered
	Over, Agreed    bool
	Until           string
	Text, IfYes     []string // split as RoomLine.Text
	Answers         []RoomReply
	Missing         []string // whom it asked and who has not answered
	MissesMe        bool     // our side is among them, when it was not asked in this turn
}

// RoomReply is one side's answer: its person's own, or their assistant's.
type RoomReply struct {
	Name, Assistant   string
	Mine, Person, Yes bool
	Note              []string
}

// RoomTodo is an open to-do of a chat that waits for an answer there.
type RoomTodo struct{ ID, Title string }

// RoomTurn is the message that opens a chat's conversation (Opening) or brings it the chat's new lines.
type RoomTurn struct {
	TasksReady bool
	Task       string
	Silent     string
	RoomPeople
	ID       string // the envelope's
	Title    string // the envelope's: the chat by name, for a person
	Room     string
	Opening  bool
	Call     RoomLine
	Quote    *RoomLine
	Returned bool
	Lines    []RoomLine
	Left     bool
	Ended    []RoomQuestion
	Waiting  []RoomTodo
}

// RenderRoomTurn is that message.
func RenderRoomTurn(d RoomTurn) string {
	d.Silent = RoomSilent
	return FormatPersonaEnvelope(proto.PersonaEnvelope{ID: d.ID, Channel: proto.EnvelopeChannelSystem, Kind: roomEnvelope,
		State: roomEnvelope, Title: d.Title}, render("rooms/turn", d))
}

// RenderRoomNotice quotes a room assistant's update for Main without opening a reply channel.
func RenderRoomNotice(room, text string, hop, maxHops int) string {
	return render("rooms/notice", struct {
		Room         string
		Lines        []string
		Hop, MaxHops int
	}{room, RoomText(text), hop, maxHops})
}

// RenderRoomCheck gives Main a read cursor without copying any peer input into supervision.
func RenderRoomCheck(room string, after int64, note string) string {
	return render("rooms/check", struct {
		Room  string
		After int64
		Note  string
	}{room, after, note})
}

// RoomRead is what room_read answers about one chat.
type RoomRead struct {
	TasksReady bool
	Tasks      string
	RoomPeople
	Room      string
	State     string
	Questions []RoomQuestion // the open ones
	Cards     []RoomLine
	Lines     []RoomLine
	After     int64 // what was asked for
	Left      bool  // older lines were left out
	More      bool  // newer ones were left out
	Next      int64 // read on after this
}

// HasLine lets a first-answer summary point to the chronological copy on this page.
func (d RoomRead) HasLine(id string) bool {
	return slices.ContainsFunc(d.Lines, func(l RoomLine) bool { return l.ID == id })
}

// RenderRoomTasks quotes a projection from this installation's numbered history.
func RenderRoomTasks(ready bool, data string) string {
	return render("rooms/tasks", struct {
		Ready bool
		Data  string
	}{ready, data})
}

// RenderRoomConflict reconciles a losing local proposal without a public reply.
func RenderRoomConflict(room, line string) string {
	return render("rooms/conflict", struct{ Room, Line string }{room, line})
}

// RenderRoomTracked points a private supervisor at the recorded answer.
func RenderRoomTracked(room, call string) string {
	return render("rooms/tracked", struct{ Room, Call string }{room, call})
}

// RenderRoomMention tells Main how to use a shared chat address from the composer.
func RenderRoomMention() string { return render("rooms/mention", nil) }

// RenderRoomRead is that answer.
func RenderRoomRead(d RoomRead) string { return render("rooms/read", d) }

// RoomListed is one chat of room_read's list.
type RoomListed struct {
	ID, Other, OtherAssistant, State string
	OtherTeam                        string
	Group                            string   // a group's name
	Members                          []string // its people besides the owner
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
	Line, Status, RoomTaskID, Actor, Snapshot string
	Rev                                       int64
	Other, OtherAssistant                     string
	Seq                                       int64
	Away                                      bool
	Todo, TrackError                          string
	Group                                     bool
	Wakes                                     []string // in a group, whose assistants read it now, by the names it used
}

// RenderRoomSent is that answer.
func RenderRoomSent(d RoomSent) string { return render("rooms/sent", d) }

// RoomConfirmed is room_confirm's answer: what holds now of the question.
type RoomConfirmed struct {
	Away     bool
	Question RoomQuestion
}

// RenderRoomConfirmed is that answer.
func RenderRoomConfirmed(d RoomConfirmed) string { return render("rooms/confirmed", d) }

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

// RoomAudience marks a private owner message or intermediate work.
func RoomAudience(text string, private bool) string {
	return render("rooms/audience", struct{ Private bool }{private}) + "\n" + text
}

// RoomResult is the completion of a check the assistant started on a call.
type RoomResult struct {
	Title, Note string
}

func RenderRoomResult(r RoomResult) string { return render("rooms/result", r) }
