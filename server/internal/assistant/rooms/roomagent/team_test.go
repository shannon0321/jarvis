package roomagent_test

import (
	"context"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomagent"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// oneChat is a chat with Bob, of the Billing team, whose conversation is "chat".
type oneChat struct {
	roomagent.Rooms
	page rooms.Page
}

func (oneChat) room() rooms.Room {
	return rooms.Room{ID: "room_x", State: assistantwire.RoomStateOpen, Me: assistantwire.RoomPerson{Name: "Alice", Assistant: "Friday"},
		Others: []assistantwire.RoomPerson{{Name: "Bob", Assistant: "Kira", Team: "Billing"}}}
}

func (c oneChat) OfSession(_ context.Context, session string) (rooms.Room, bool, error) {
	return c.room(), session == "chat", nil
}

func (c oneChat) Read(context.Context, string, int64) (rooms.Page, error) {
	c.page.Room = c.room()
	return c.page, nil
}

func (c oneChat) List(context.Context) ([]rooms.Room, error) { return []rooms.Room{c.room()}, nil }

// room_read says the colleague's team beside their name, in the chat and in the list.
func TestRoomReadSaysTheTeam(t *testing.T) {
	d := roomagent.New(roomagent.Dependencies{Rooms: func() roomagent.Rooms { return oneChat{} }})
	for session, want := range map[string]string{
		"chat": "Chat room_x with Bob (Billing) and Bob's assistant Kira: open.",
		"main": "- room_x: Bob (Billing) and Kira, open",
	} {
		out, err := d.Tool(t.Context(), session, assistantwire.RoomReadTool, nil)
		if err != nil || !strings.Contains(out, want) {
			t.Errorf("%s: %q %v, want %q", session, out, err, want)
		}
	}
}

func TestRoomReadShowsEachAnswerOnceAcrossPageBoundaries(t *testing.T) {
	t.Parallel()
	first := rooms.LineOf{ID: "line_a", Seq: 3, Name: "Kira", Text: "Same answer", Kind: assistantwire.RoomKindSaid}
	second := rooms.LineOf{ID: "line_b", Seq: 5, Name: "Otto", Text: first.Text, Kind: assistantwire.RoomKindSaid}
	call := rooms.LineOf{ID: "line_call", Seq: 2, Text: "Check", Kind: assistantwire.RoomKindSaid, Replies: []rooms.LineOf{first, second}}
	chat := oneChat{page: rooms.Page{More: true, Lines: []rooms.LineOf{call, first}}}
	d := roomagent.New(roomagent.Dependencies{Rooms: func() roomagent.Rooms { return chat }})
	out, err := d.Tool(t.Context(), "chat", assistantwire.RoomReadTool, []byte(`{"after":1}`))
	if err != nil || strings.Count(out, first.Text) != 2 || strings.Count(out, "[#3 ") != 1 ||
		!strings.Contains(out, "line_a [#3 ") || !strings.Contains(out, "line_b [#5 ") ||
		!strings.Contains(out, "First answer from each requested side\nSee #3") || !strings.Contains(out, "room_read with after 3.") {
		t.Fatalf("answer references and page cursor: %q %v", out, err)
	}
}

func TestRoomReadSkipsLegacyControlsAndAdvances(t *testing.T) {
	t.Parallel()
	chat := oneChat{page: rooms.Page{More: true, Lines: []rooms.LineOf{
		{Seq: 2, Kind: assistantwire.RoomKindEvent, What: assistantwire.RoomStopped},
		{Seq: 3, Kind: assistantwire.RoomKindContinue},
	}}}
	d := roomagent.New(roomagent.Dependencies{Rooms: func() roomagent.Rooms { return chat }})
	out, err := d.Tool(t.Context(), "chat", assistantwire.RoomReadTool, []byte(`{"after":1}`))
	if err != nil || !strings.Contains(out, "No lines after #1.") || !strings.Contains(out, "room_read with after 3.") {
		t.Fatalf("legacy page: %q %v", out, err)
	}
}
